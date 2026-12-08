// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxomcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/leviantech/fluxo"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// connect links a client to srv.SDK() over in-memory transports and closes
// both sessions when the test ends.
func connect(t *testing.T, srv *Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ss, err := srv.SDK().Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.0"}, nil)
	cs, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		_ = ss.Close()
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		_ = ss.Close()
	})
	return cs
}

// textOf joins the text content of res.
func textOf(res *mcp.CallToolResult) string {
	if res == nil {
		return ""
	}
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

type wIn struct {
	City string `json:"city" validate:"required,min=2" jsonschema:"City name"`
}
type wOut struct {
	TempC int `json:"temp_c"`
}

func weather(calls *int) *fluxo.Func[wIn, wOut] {
	return fluxo.Define("get_weather", "Current weather in a city",
		func(_ context.Context, in wIn) (wOut, error) {
			*calls++
			if in.City == "boom" {
				return wOut{}, errors.New("upstream down")
			}
			return wOut{TempC: 30}, nil
		})
}

func TestAdd_ToolIsListedWithItsSchema(t *testing.T) {
	var n int
	srv := NewServer("catalog", "1.0.0")
	Add(srv, weather(&n))
	res, err := connect(t, srv).ListTools(context.Background(), nil)
	if err != nil || len(res.Tools) != 1 {
		t.Fatalf("%v %v", res, err)
	}
	tool := res.Tools[0]
	schema, _ := json.Marshal(tool.InputSchema)
	if tool.Name != "get_weather" || tool.Description != "Current weather in a city" ||
		!strings.Contains(string(schema), `"city"`) || !strings.Contains(string(schema), "City name") {
		t.Fatalf("%+v %s", tool, schema)
	}
}

func TestAdd_CallReturnsTheOutput(t *testing.T) {
	var n int
	srv := NewServer("catalog", "1.0.0")
	Add(srv, weather(&n))
	res, err := connect(t, srv).CallTool(context.Background(),
		&mcp.CallToolParams{Name: "get_weather", Arguments: map[string]any{"city": "Jakarta"}})
	if err != nil || res.IsError || !strings.Contains(textOf(res), `"temp_c":30`) || n != 1 {
		t.Fatalf("%v %+v calls=%d", err, res, n)
	}
}

func TestAdd_ValidationFailureIsAToolError(t *testing.T) {
	var n int
	srv := NewServer("catalog", "1.0.0")
	Add(srv, weather(&n))
	// "J" satisfies the JSON schema (a string) but not validate:"min=2",
	// so this exercises Fluxo's validation, not the SDK's.
	res, err := connect(t, srv).CallTool(context.Background(),
		&mcp.CallToolParams{Name: "get_weather", Arguments: map[string]any{"city": "J"}})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), "Validation failed") ||
		strings.Contains(textOf(res), "HTTP 400") || n != 0 {
		t.Fatalf("%v %+v calls=%d", err, res, n)
	}
}

// A fluxo.HTTPError is reported by its message alone, without the HTTP status.
func TestAdd_HTTPErrorIsReportedByItsMessage(t *testing.T) {
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxo.Define("find_city", "Finds a city",
		func(context.Context, struct{}) (wOut, error) { return wOut{}, fluxo.NotFound("no such city") }))
	res, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: "find_city"})
	if err != nil || !res.IsError || textOf(res) != "no such city" {
		t.Fatalf("%v %+v text=%q", err, res, textOf(res))
	}
}

// A *fluxo.HTTPError pointer is reported by its message alone, like a value.
func TestAdd_HTTPErrorPointerIsReportedByItsMessage(t *testing.T) {
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxo.Define("find_city", "Finds a city",
		func(context.Context, struct{}) (wOut, error) {
			return wOut{}, &fluxo.HTTPError{Status: 404, Message: "no such city"}
		}))
	res, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: "find_city"})
	if err != nil || !res.IsError || textOf(res) != "no such city" {
		t.Fatalf("%v %+v text=%q", err, res, textOf(res))
	}
}

// An error that wraps a fluxo.HTTPError keeps its full text: the wrapper text
// was written on purpose.
func TestAdd_ErrorWrappingHTTPErrorKeepsItsFullText(t *testing.T) {
	wrapped := fmt.Errorf("lookup: %w", fluxo.NotFound("no such city"))
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxo.Define("find_city", "Finds a city",
		func(context.Context, struct{}) (wOut, error) { return wOut{}, wrapped }))
	res, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: "find_city"})
	if err != nil || !res.IsError || textOf(res) != wrapped.Error() {
		t.Fatalf("%v %+v text=%q, want %q", err, res, textOf(res), wrapped.Error())
	}
}

// A *jsonrpc.Error returned by a function is a tool error, not a protocol error.
func TestAdd_JSONRPCErrorIsAToolError(t *testing.T) {
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxo.Define("rpc_fail", "Returns a JSON-RPC error",
		func(context.Context, struct{}) (wOut, error) {
			return wOut{}, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "backend refused"}
		}))
	res, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: "rpc_fail"})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), "backend refused") {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestAdd_FunctionErrorIsAToolError(t *testing.T) {
	var n int
	srv := NewServer("catalog", "1.0.0")
	Add(srv, weather(&n))
	res, err := connect(t, srv).CallTool(context.Background(),
		&mcp.CallToolParams{Name: "get_weather", Arguments: map[string]any{"city": "boom"}})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), "upstream down") {
		t.Fatalf("%v %+v", err, res)
	}
}

// quotaError is a typed error a function may return wrapped.
type quotaError struct{ tenant string }

func (e *quotaError) Error() string { return "quota exceeded for " + e.tenant }

// Protects: the tool error the SDK records keeps the function's error
// reachable with errors.Is and errors.As (here from a server middleware
// reading CallToolResult.GetError), while the client sees its text.
func TestAdd_ToolErrorKeepsTheFunctionErrorReachable(t *testing.T) {
	cause := &quotaError{tenant: "acme"}
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxo.Define("find_city", "Finds a city",
		func(context.Context, struct{}) (wOut, error) { return wOut{}, fmt.Errorf("lookup: %w", cause) }))
	seen := make(chan error, 1)
	srv.SDK().AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if r, ok := res.(*mcp.CallToolResult); ok {
				seen <- r.GetError()
			}
			return res, err
		}
	})
	res, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: "find_city"})
	if err != nil || !res.IsError || textOf(res) != "lookup: quota exceeded for acme" {
		t.Fatalf("%v %+v text=%q", err, res, textOf(res))
	}
	var got error
	select {
	case got = <-seen:
	default:
		t.Fatal("the middleware saw no tool result")
	}
	var qe *quotaError
	if !errors.Is(got, cause) || !errors.As(got, &qe) || qe != cause {
		t.Fatalf("middleware saw %#v", got)
	}
}

func TestSDK_ReturnsTheUnderlyingServer(t *testing.T) {
	if NewServer("catalog", "1.0.0").SDK() == nil {
		t.Fatal("nil SDK server")
	}
}

// Add panics with a "fluxomcp: Add" prefix on a duplicate name and on an input
// type the SDK cannot serve as a tool (a non-object schema).
func TestAdd_PanicsOnDuplicateOrUnusableFunction(t *testing.T) {
	var n int
	bare := fluxo.Define("bare", "Takes a bare string",
		func(_ context.Context, s string) (string, error) { return s, nil })
	cases := map[string]func(*Server){
		`fluxomcp: Add "get_weather"`: func(s *Server) { Add(s, weather(&n)); Add(s, weather(&n)) },
		`fluxomcp: Add "bare"`:        func(s *Server) { Add(s, bare) },
	}
	for prefix, fn := range cases {
		func() {
			defer func() {
				if msg := fmt.Sprint(recover()); !strings.HasPrefix(msg, prefix) {
					t.Fatalf("recovered %q, want prefix %q", msg, prefix)
				}
			}()
			fn(NewServer("catalog", "1.0.0"))
		}()
	}
}

// A panic inside a function becomes a tool error and the server keeps serving.
func TestAdd_PanicInFunctionIsAToolError(t *testing.T) {
	captureLog(t)
	var n int
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxo.Define("explode", "Always panics",
		func(context.Context, struct{}) (map[string]any, error) { panic("kaboom") }))
	Add(srv, weather(&n))
	cs := connect(t, srv)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "explode"})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), "kaboom") {
		t.Fatalf("%v %+v", err, res)
	}
	res, err = cs.CallTool(context.Background(),
		&mcp.CallToolParams{Name: "get_weather", Arguments: map[string]any{"city": "Jakarta"}})
	if err != nil || res.IsError {
		t.Fatalf("server did not survive the panic: %v %+v", err, res)
	}
}

// Protects: a panic in a tool is logged with its stack on the server, while
// the client gets a stack-free text.
func TestAdd_PanicIsLoggedWithItsStack(t *testing.T) {
	logs := captureLog(t)
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxo.Define("explode", "Always panics",
		func(context.Context, struct{}) (map[string]any, error) { panic("kaboom") }))
	res, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: "explode"})
	if err != nil || !res.IsError || textOf(res) != `tool "explode" panicked: kaboom` {
		t.Fatalf("%v %+v text=%q", err, res, textOf(res))
	}
	got := logs.String()
	if !strings.Contains(got, `fluxomcp: tool "explode" panicked: kaboom`) ||
		!strings.Contains(got, "goroutine ") || !strings.Contains(got, "server_test.go") {
		t.Fatalf("log does not carry the panic and its stack:\n%s", got)
	}
}

// Protects: an error whose Error method panics, here a typed-nil
// *fluxo.HTTPError, is a tool error with a fixed text instead of a panic
// outside every recover, which would end the process.
func TestAdd_TypedNilHTTPErrorIsAToolError(t *testing.T) {
	var n int
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxo.Define("typed_nil", "Returns a typed-nil error",
		func(context.Context, struct{}) (wOut, error) {
			var he *fluxo.HTTPError
			return wOut{}, he
		}))
	Add(srv, weather(&n))
	cs := connect(t, srv)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "typed_nil"})
	if err != nil || !res.IsError || textOf(res) != "tool returned a nil *fluxo.HTTPError as its error" {
		t.Fatalf("%v %+v text=%q", err, res, textOf(res))
	}
	res, err = cs.CallTool(context.Background(),
		&mcp.CallToolParams{Name: "get_weather", Arguments: map[string]any{"city": "Jakarta"}})
	if err != nil || res.IsError {
		t.Fatalf("server did not survive: %v %+v", err, res)
	}
}

// panickyError is an error whose Error method always panics.
type panickyError struct{}

func (panickyError) Error() string { panic("no text") }

// Protects: any other error whose Error method panics is a tool error too.
func TestAdd_ErrorWithPanickingErrorMethodIsAToolError(t *testing.T) {
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxo.Define("bad_error", "Returns a broken error",
		func(context.Context, struct{}) (wOut, error) { return wOut{}, panickyError{} }))
	res, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: "bad_error"})
	if err != nil || !res.IsError || textOf(res) != "the tool's error has no text: its Error method panicked: no text" {
		t.Fatalf("%v %+v text=%q", err, res, textOf(res))
	}
}

// Protects: Add with a nil function panics with the package's message.
func TestAdd_NilFunctionPanics(t *testing.T) {
	defer func() {
		if msg := fmt.Sprint(recover()); !strings.HasPrefix(msg, "fluxomcp: Add: ") {
			t.Fatalf("recovered %q", msg)
		}
	}()
	Add[wIn, wOut](NewServer("catalog", "1.0.0"), nil)
}

type ptrWIn struct {
	City string `json:"city" validate:"required,min=2"`
}

// Protects: a pointer-to-struct input is served with the struct's schema and
// validated through it.
func TestAdd_PointerToStructInput(t *testing.T) {
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxo.Define("ptr_city", "Echo a city",
		func(_ context.Context, in *ptrWIn) (ptrWIn, error) { return *in, nil }))
	cs := connect(t, srv)
	res, err := cs.CallTool(context.Background(),
		&mcp.CallToolParams{Name: "ptr_city", Arguments: map[string]any{"city": "Jakarta"}})
	if err != nil || res.IsError || !strings.Contains(textOf(res), `"city":"Jakarta"`) {
		t.Fatalf("%v %+v", err, res)
	}
	res, err = cs.CallTool(context.Background(),
		&mcp.CallToolParams{Name: "ptr_city", Arguments: map[string]any{"city": "J"}})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), "Validation failed") {
		t.Fatalf("%v %+v", err, res)
	}
}
