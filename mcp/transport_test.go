// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxomcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/leviantech/fluxo"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// headerTransport adds header to every request before sending it.
type headerTransport struct {
	header http.Header
	base   http.RoundTripper
}

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, vs := range h.header {
		for _, v := range vs {
			r.Header.Add(k, v)
		}
	}
	return h.base.RoundTrip(r)
}

// httpClient connects to the streamable HTTP endpoint at url, sending header
// with every request, and closes the session when the test ends.
func httpClient(t *testing.T, url string, header http.Header) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.0"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:   url,
		HTTPClient: &http.Client{Transport: headerTransport{header: header, base: http.DefaultTransport}},
	}
	cs, err := client.Connect(context.Background(), transport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

type tenantKey struct{}

func whoami(seen *any) *fluxo.Func[struct{}, map[string]any] {
	return fluxo.Define("whoami", "Report the tenant",
		func(ctx context.Context, _ struct{}) (map[string]any, error) {
			*seen = ctx.Value(tenantKey{})
			return map[string]any{}, nil
		})
}

func TestHandler_MountedInAFluxoApp(t *testing.T) {
	var n int
	srv := NewServer("catalog", "1.0.0")
	Add(srv, weather(&n))
	app := fluxo.New()
	app.Mount("/mcp", srv.Handler())
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close) // runs after httpClient's cleanup closes the session

	cs := httpClient(t, ts.URL+"/mcp", nil)
	res, err := cs.CallTool(context.Background(),
		&mcp.CallToolParams{Name: "get_weather", Arguments: map[string]any{"city": "Jakarta"}})
	if err != nil || res.IsError || !strings.Contains(textOf(res), `"temp_c":30`) {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestHandler_MountMiddlewareGuardsTheServer(t *testing.T) {
	var n int
	srv := NewServer("catalog", "1.0.0")
	Add(srv, weather(&n))
	app := fluxo.New()
	app.Mount("/mcp", srv.Handler(), func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer good" {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	})
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close) // runs after httpClient's cleanup closes the session

	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil)
	if _, err := client.Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp"}, nil); err == nil {
		t.Fatal("connected without credentials")
	}
	cs := httpClient(t, ts.URL+"/mcp", http.Header{"Authorization": {"Bearer good"}})
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("tool ran during the rejected attempt")
	}
}

// A path below the mount point is guarded by the mount's middleware just as
// the mount point itself is.
func TestHandler_MountMiddlewareGuardsSubPaths(t *testing.T) {
	var reached bool
	mcpHandler := NewServer("catalog", "1.0.0").Handler()
	app := fluxo.New()
	app.Mount("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		mcpHandler.ServeHTTP(w, r)
	}), func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer good" {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	})

	for _, path := range []string{"/mcp", "/mcp/sub"} {
		reached = false
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`)))
		if w.Code != http.StatusUnauthorized || reached {
			t.Fatalf("%s without credentials: status %d, handler reached %v", path, w.Code, reached)
		}

		reached = false
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		r.Header.Set("Authorization", "Bearer good")
		app.ServeHTTP(httptest.NewRecorder(), r)
		if !reached {
			t.Fatalf("%s with credentials: handler not reached", path)
		}
	}
}

func TestWithContextFunc_HeaderReachesTheTool(t *testing.T) {
	var seen any
	srv := NewServer("catalog", "1.0.0", WithContextFunc(
		func(ctx context.Context, extra *mcp.RequestExtra) (context.Context, error) {
			return context.WithValue(ctx, tenantKey{}, extra.Header.Get("X-Tenant")), nil
		}))
	Add(srv, whoami(&seen))
	app := fluxo.New()
	app.Mount("/mcp", srv.Handler())
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close) // runs after httpClient's cleanup closes the session

	cs := httpClient(t, ts.URL+"/mcp", http.Header{"X-Tenant": {"acme"}})
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "whoami"}); err != nil {
		t.Fatal(err)
	}
	if seen != "acme" {
		t.Fatalf("tool saw %v", seen)
	}
}

func TestWithContextFunc_ErrorIsAToolErrorAndSkipsTheFunction(t *testing.T) {
	var n int
	srv := NewServer("catalog", "1.0.0", WithContextFunc(
		func(context.Context, *mcp.RequestExtra) (context.Context, error) {
			return nil, errors.New("unknown tenant")
		}))
	Add(srv, weather(&n))
	res, err := connect(t, srv).CallTool(context.Background(),
		&mcp.CallToolParams{Name: "get_weather", Arguments: map[string]any{"city": "Jakarta"}})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), "unknown tenant") || n != 0 {
		t.Fatalf("%v %+v calls=%d", err, res, n)
	}
}

// A context function that returns a nil context without an error fails the
// call as a tool error instead of handing the function a nil context.
func TestWithContextFunc_NilContextIsAToolError(t *testing.T) {
	var n int
	srv := NewServer("catalog", "1.0.0", WithContextFunc(
		func(context.Context, *mcp.RequestExtra) (context.Context, error) { return nil, nil }))
	Add(srv, weather(&n))
	res, err := connect(t, srv).CallTool(context.Background(),
		&mcp.CallToolParams{Name: "get_weather", Arguments: map[string]any{"city": "Jakarta"}})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), "nil context") || n != 0 {
		t.Fatalf("%v %+v calls=%d", err, res, n)
	}
}

// A call that did not arrive over HTTP still gives the context function a
// non-nil extra whose Header can be read safely.
func TestWithContextFunc_NonHTTPCallHasInspectableExtra(t *testing.T) {
	var gotExtra bool
	var tenant string
	var seen any
	srv := NewServer("catalog", "1.0.0", WithContextFunc(
		func(ctx context.Context, extra *mcp.RequestExtra) (context.Context, error) {
			gotExtra = extra != nil
			tenant = extra.Header.Get("X-Tenant") // nil http.Header: Get returns ""
			return ctx, nil
		}))
	Add(srv, whoami(&seen))
	res, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: "whoami"})
	if err != nil || res.IsError || !gotExtra || tenant != "" {
		t.Fatalf("%v %+v extra=%v tenant=%q", err, res, gotExtra, tenant)
	}
}

func TestRunStdio_ReturnsWhenTheContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- NewServer("catalog", "1.0.0").RunStdio(ctx) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunStdio did not return")
	}
}

// userHeaderTransport sends the current value of user as the X-User header;
// the test changes it between calls of one MCP session.
type userHeaderTransport struct {
	mu   sync.Mutex
	user string
}

func (u *userHeaderTransport) set(user string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.user = user
}

func (u *userHeaderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	u.mu.Lock()
	user := u.user
	u.mu.Unlock()
	r = r.Clone(r.Context())
	r.Header.Set("X-User", user)
	return http.DefaultTransport.RoundTrip(r)
}

// whoUser reports the authenticated user its context carries, or "nobody".
var whoUser = fluxo.Define("who_user", "Report the authenticated user",
	func(ctx context.Context, _ struct{}) (map[string]string, error) {
		u, ok := fluxo.AuthenticatedUser[string](ctx)
		if !ok {
			u = "nobody"
		}
		return map[string]string{"user": u}, nil
	})

// Protects: over the streamable HTTP transport a tool never sees the user that
// mount middleware put on the request that opened the MCP session; it sees
// the user the context function derives from the current call, also when a
// later call on the same session comes from someone else.
func TestHandler_AuthenticatedUserComesOnlyFromTheContextFunc(t *testing.T) {
	serve := func(srv *Server) string {
		Add(srv, whoUser)
		app := fluxo.New()
		app.Mount("/mcp", srv.Handler(), func(c *gin.Context) {
			if u := c.GetHeader("X-User"); u != "" {
				(&fluxo.Context{Context: c}).SetAuthenticatedUser(u)
			}
			c.Next()
		})
		ts := httptest.NewServer(app)
		t.Cleanup(ts.Close) // runs after the client session is closed
		return ts.URL + "/mcp"
	}
	connectAs := func(url string, hdr *userHeaderTransport) *mcp.ClientSession {
		client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.0"}, nil)
		cs, err := client.Connect(context.Background(),
			&mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: hdr}}, nil)
		if err != nil {
			t.Fatalf("client connect: %v", err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}
	call := func(cs *mcp.ClientSession) string {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "who_user"})
		if err != nil || res.IsError {
			t.Fatalf("%v %+v", err, res)
		}
		return textOf(res)
	}

	plain := &userHeaderTransport{user: "alice"}
	cs := connectAs(serve(NewServer("catalog", "1.0.0")), plain)
	if got := call(cs); got != `{"user":"nobody"}` {
		t.Fatalf("without a context function the tool saw %s", got)
	}

	hdr := &userHeaderTransport{user: "alice"}
	cs = connectAs(serve(NewServer("catalog", "1.0.0", WithContextFunc(
		func(ctx context.Context, extra *mcp.RequestExtra) (context.Context, error) {
			if u := extra.Header.Get("X-User"); u != "" {
				ctx = fluxo.WithAuthenticatedUser(ctx, u)
			}
			return ctx, nil
		}))), hdr)
	if got := call(cs); got != `{"user":"alice"}` {
		t.Fatalf("first call: tool saw %s", got)
	}
	hdr.set("mallory")
	if got := call(cs); got != `{"user":"mallory"}` {
		t.Fatalf("second call on the same session: tool saw %s", got)
	}
}
