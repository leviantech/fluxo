// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

type nameIn struct {
	Name string `json:"name"`
}

func echoName(_ *Context, in nameIn) (nameIn, error) { return in, nil }

type call struct {
	method, target, ctype, body string
	header                      http.Header
}

func (c call) do(h http.Handler) *httptest.ResponseRecorder {
	r := httptest.NewRequest(c.method, c.target, strings.NewReader(c.body))
	if c.ctype != "" {
		r.Header.Set("Content-Type", c.ctype)
	}
	for k, v := range c.header {
		r.Header[k] = v
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func expect(t *testing.T, w *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if w.Code != status || w.Body.String() != body {
		t.Fatalf("got %d %s\nwant %d %s", w.Code, w.Body.String(), status, body)
	}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// --- errors and status ---

func TestErrors_UnknownErrorIsLoggedNotSent(t *testing.T) {
	log := captureLog(t)
	app := New()
	app.GET("/x/:id", Handle(func(*Context, struct{}) (any, error) { return nil, errors.New("db secret") }))
	expect(t, call{method: "GET", target: "/x/1"}.do(app), 500, `{"error":"Internal server error"}`)
	if !strings.Contains(log.String(), "db secret") || !strings.Contains(log.String(), "route=/x/:id") {
		t.Fatalf("log: %s", log)
	}
}

func TestErrors_WrappedHTTPErrorKeepsStatus(t *testing.T) {
	wrapped := fmt.Errorf("loading user 7: %w", NotFound("no such user"))
	app := New()
	app.GET("/handle", Handle(func(*Context, struct{}) (any, error) { return nil, wrapped }))
	app.GET("/mw", Middleware(func(*Context, struct{}) error { return wrapped }), func(c *gin.Context) { t.Error("not aborted") })
	app.GET("/sse", HandleSSE(func(*Context, struct{}, *SSEStream) error { return wrapped }))

	const body = `{"status":404,"message":"no such user"}`
	expect(t, call{method: "GET", target: "/handle"}.do(app), 404, body)
	expect(t, call{method: "GET", target: "/mw"}.do(app), 404, body)
	expect(t, call{method: "GET", target: "/sse"}.do(app), 200, "event: error\ndata: "+body+"\n\n")
}

func TestErrors_PointerHTTPError(t *testing.T) {
	app := New()
	app.GET("/", Handle(func(*Context, struct{}) (any, error) { return nil, &HTTPError{Status: 404, Message: "n"} }))
	expect(t, call{method: "GET", target: "/"}.do(app), 404, `{"status":404,"message":"n"}`)
}

func TestErrors_CustomHandler(t *testing.T) {
	errTeapot := errors.New("teapot")
	custom := func(c *Context, err error) (int, any) {
		var bindErr *BindError
		switch {
		case errors.As(err, &bindErr):
			return bindErr.Status, gin.H{"code": "bad_" + strings.ToLower(string(bindErr.Source))}
		case errors.Is(err, errTeapot):
			return 418, gin.H{"code": "teapot"}
		case errors.Is(err, io.EOF):
			return 401, nil
		}
		return 0, gin.H{"code": "server"}
	}
	app := New().WithErrorHandler(custom)
	fail := func(err error) gin.HandlerFunc {
		return Handle(func(*Context, nameIn) (any, error) { return nil, err })
	}
	app.POST("/teapot", fail(fmt.Errorf("w: %w", errTeapot)))
	app.POST("/empty", fail(io.EOF))
	app.POST("/zero", fail(errors.New("x")))
	app.Group("/g").POST("/teapot", fail(errTeapot))
	app.GET("/sse", HandleSSE(func(*Context, struct{}, *SSEStream) error { return errTeapot }))

	expect(t, call{method: "POST", target: "/teapot"}.do(app), 418, `{"code":"teapot"}`)
	expect(t, call{method: "POST", target: "/g/teapot"}.do(app), 418, `{"code":"teapot"}`)
	expect(t, call{method: "POST", target: "/teapot", body: "{"}.do(app), 400, `{"code":"bad_json"}`)
	expect(t, call{method: "POST", target: "/empty"}.do(app), 401, "")
	expect(t, call{method: "POST", target: "/zero"}.do(app), 500, `{"code":"server"}`)
	expect(t, call{method: "GET", target: "/sse"}.do(app), 200, "event: error\ndata: {\"code\":\"teapot\"}\n\n")

	// Another App in the same process keeps the default.
	other := New()
	other.POST("/teapot", fail(BadRequest("no")))
	expect(t, call{method: "POST", target: "/teapot"}.do(other), 400, `{"status":400,"message":"no"}`)
}

func TestErrors_PlainGinEngine(t *testing.T) {
	r := gin.New()
	r.POST("/", Handle(func(*Context, nameIn) (any, error) { return nil, Forbidden("no") }))
	expect(t, call{method: "POST", target: "/", body: "{}"}.do(r), 403, `{"status":403,"message":"no"}`)
}

func TestStatus_SetByHandler(t *testing.T) {
	captureLog(t)
	app := New()
	status := func(n int, err error) gin.HandlerFunc {
		return Handle(func(c *Context, _ struct{}) (gin.H, error) { c.Status(n); return gin.H{"ok": true}, err })
	}
	app.GET("/201", status(201, nil))
	app.GET("/204", status(204, nil))
	app.GET("/503", status(503, nil))
	app.GET("/err", status(201, NotFound("n")))
	app.GET("/own", Handle(func(c *Context, _ struct{}) (any, error) { c.String(202, "mine"); return "x", nil }))
	app.GET("/own-err", Handle(func(c *Context, _ struct{}) (any, error) { c.String(202, "mine"); return "x", errors.New("late") }))
	app.GET("/abort", Handle(func(c *Context, _ struct{}) (any, error) { c.AbortWithStatus(403); return "x", nil }))

	for target, want := range map[string]struct {
		code int
		body string
	}{
		"/201": {201, `{"ok":true}`}, "/204": {204, ""}, "/503": {503, `{"ok":true}`},
		"/err": {404, `{"status":404,"message":"n"}`},
		"/own": {202, "mine"}, "/own-err": {202, "mine"}, "/abort": {403, ""},
	} {
		t.Run(target, func(t *testing.T) { expect(t, call{method: "GET", target: target}.do(app), want.code, want.body) })
	}
}

// unencodable cannot be turned into JSON.
var unencodable = map[string]any{"secret": func() {}}

func TestEncoding_FailureIsAnInternalError(t *testing.T) {
	log := captureLog(t)
	app := New()
	app.GET("/handle/:id", Handle(func(c *Context, _ struct{}) (any, error) {
		c.Status(http.StatusCreated)
		return unencodable, nil
	}))
	app.GET("/serve", Serve(Define("f", "d", func(context.Context, struct{}) (any, error) { return unencodable, nil })))
	for _, target := range []string{"/handle/1", "/serve"} {
		log.Reset()
		expect(t, call{method: "GET", target: target}.do(app), 500, `{"error":"Internal server error"}`)
		if got := log.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "unsupported type") {
			t.Fatalf("%s: log: %s", target, got)
		}
	}
}

func TestEncoding_FailureReachesTheErrorHandler(t *testing.T) {
	app := New().WithErrorHandler(func(_ *Context, err error) (int, any) {
		var typeErr *json.UnsupportedTypeError
		if !errors.As(err, &typeErr) {
			t.Errorf("got %v", err)
		}
		return 503, nil
	})
	app.Use(func(c *gin.Context) {
		c.Next()
		if len(c.Errors) > 0 { // a common way to answer errors in Gin
			c.String(500, "second answer")
		}
	})
	app.GET("/", Handle(func(*Context, struct{}) (any, error) { return unencodable, nil }))
	w := call{method: "GET", target: "/"}.do(app)
	expect(t, w, 503, "")
	if ct := w.Header().Get("Content-Type"); ct != "" {
		t.Fatalf("Content-Type %q on an empty body", ct)
	}
}

func TestEncoding_ErrorBodyFailure(t *testing.T) {
	log := captureLog(t)
	calls := 0
	app := New().WithErrorHandler(func(*Context, error) (int, any) { calls++; return 401, unencodable })
	app.GET("/error", Handle(func(*Context, struct{}) (any, error) { return nil, errors.New("x") }))
	app.GET("/result", Handle(func(*Context, struct{}) (any, error) { return unencodable, nil }))
	app.GET("/events", HandleSSE(func(*Context, struct{}, *SSEStream) error { return errors.New("x") }))
	for target, want := range map[string]struct {
		status int
		body   string
	}{
		"/error":  {500, `{"error":"Internal server error"}`},
		"/result": {500, `{"error":"Internal server error"}`},
		"/events": {200, "event: error\ndata: {\"message\":\"Internal server error\"}\n\n"},
	} {
		calls = 0
		log.Reset()
		expect(t, call{method: "GET", target: target}.do(app), want.status, want.body)
		if calls != 1 || !strings.Contains(log.String(), "unsupported type") {
			t.Fatalf("%s: %d calls, log: %s", target, calls, log)
		}
	}
}

// A status without a body never encodes the result.
func TestEncoding_NoBodyNoFailure(t *testing.T) {
	app := New()
	app.DELETE("/", Handle(func(c *Context, _ struct{}) (any, error) { c.Status(204); return unencodable, nil }))
	expect(t, call{method: "DELETE", target: "/"}.do(app), 204, "")
}

// A lost connection is not an encoding failure: the response has started.
func TestEncoding_WriteFailureIsNotAnswered(t *testing.T) {
	log := captureLog(t)
	app := New().WithErrorHandler(func(_ *Context, err error) (int, any) {
		t.Errorf("error handler called with %v", err)
		return 500, nil
	})
	app.GET("/", Handle(echoName))
	w := brokenWriter{httptest.NewRecorder()}
	app.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || log.Len() != 0 {
		t.Fatalf("status %d, log: %s", w.Code, log)
	}
}

type brokenWriter struct{ *httptest.ResponseRecorder }

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("connection reset") }

// --- body ---

func TestBody_TrailingData(t *testing.T) {
	app := New()
	app.POST("/", Handle(echoName))
	const bad = `{"error":"JSON binding failed: unexpected data after the JSON value"}`
	for body, want := range map[string]string{
		`{"name":"a"} junk`: bad, `{"name":"a"}{}`: bad, `{"name":"a"}}`: bad,
		"{\"name\":\"a\"} \n\t": `{"name":"a"}`, `{"name":"a"}`: `{"name":"a"}`, "": `{"name":""}`,
	} {
		code := 200
		if want == bad {
			code = 400
		}
		expect(t, call{method: "POST", target: "/", body: body}.do(app), code, want)
	}
}

func TestBody_ChunkedEmptyIsNoBody(t *testing.T) {
	send := func(app *App) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/", strings.NewReader(""))
		r.ContentLength = -1
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	app, strict := New(), New().WithStrictJSON()
	app.POST("/", Handle(echoName))
	strict.POST("/", Handle(echoName))
	expect(t, send(app), 200, `{"name":""}`)
	expect(t, send(strict), 400, `{"error":"JSON binding failed: request body is empty"}`)
}

func TestBody_StrictJSON(t *testing.T) {
	type authIn struct {
		Token string `header:"X-Token" validate:"required"`
	}
	type idIn struct {
		ID string `uri:"id"`
	}
	type partIn struct {
		Tenant string `json:"tenant"`
	}
	type fullIn struct {
		Tenant string `json:"tenant"`
		Name   string `json:"name"`
	}
	app := New().WithStrictJSON()
	app.POST("/name", Middleware(func(*Context, authIn) error { return nil }), Handle(echoName))
	app.POST("/done/:id", Handle(func(_ *Context, in idIn) (string, error) { return in.ID, nil }))
	app.POST("/any", Handle(func(*Context, any) (string, error) { return "ok", nil }))
	app.POST("/part", Middleware(func(*Context, partIn) error { return nil }),
		Handle(func(_ *Context, in fullIn) (fullIn, error) { return in, nil }))
	h := http.Header{"X-Token": {"t"}}

	expect(t, call{"POST", "/name", "", `{"name":"a"}`, h}.do(app), 200, `{"name":"a"}`)
	expect(t, call{"POST", "/name", "", "", h}.do(app), 400, `{"error":"JSON binding failed: request body is empty"}`)
	expect(t, call{"POST", "/name", "", `{"nama":"a"}`, h}.do(app), 400, `{"error":"JSON binding failed: json: unknown field \"nama\""}`)
	expect(t, call{method: "POST", target: "/done/7"}.do(app), 200, `"7"`)
	expect(t, call{method: "POST", target: "/any"}.do(app), 200, `"ok"`)
	expect(t, call{method: "POST", target: "/part", body: `{"tenant":"t","name":"n"}`}.do(app), 200, `{"tenant":"t","name":"n"}`)
}

// A type that takes nothing from the body does not read it, so a header check
// in a Middleware answers before a broken body does.
func TestBody_UnreadWhenTheTypeHasNoBodyFields(t *testing.T) {
	type authIn struct {
		Token string `header:"X-Token"`
	}
	app := New()
	app.POST("/none", Handle(func(*Context, struct{}) (string, error) { return "ok", nil }))
	app.POST("/auth", Middleware(func(_ *Context, in authIn) error {
		if in.Token != "t" {
			return Unauthorized("who")
		}
		return nil
	}), Handle(echoName))
	expect(t, call{method: "POST", target: "/none", body: "not json"}.do(app), 200, `"ok"`)
	expect(t, call{method: "POST", target: "/auth", body: "not json"}.do(app), 401, `{"status":401,"message":"who"}`)
	// Not even by the Go field name.
	expect(t, call{method: "POST", target: "/auth", body: `{"Token":"t"}`}.do(app), 401, `{"status":401,"message":"who"}`)
}

func TestBody_FormNeedsFormTags(t *testing.T) {
	type formIn struct {
		Name string `form:"name"`
	}
	app := New()
	app.POST("/json", Handle(echoName))
	app.POST("/form", Handle(func(_ *Context, in formIn) (string, error) { return in.Name, nil }))
	app.POST("/map", Handle(func(_ *Context, in map[string]string) (string, error) { return in["name"], nil }))
	const form = gin.MIMEPOSTForm
	expect(t, call{method: "POST", target: "/json", ctype: form, body: `{"name":"a"}`}.do(app), 415,
		`{"error":"Content-Type application/x-www-form-urlencoded is not supported here, send JSON"}`)
	expect(t, call{method: "POST", target: "/form", ctype: form, body: "name=a"}.do(app), 200, `"a"`)
	app.POST("/any", Handle(func(c *Context, _ any) (string, error) { return c.PostForm("name"), nil }))
	expect(t, call{method: "POST", target: "/any", ctype: form, body: "name=a"}.do(app), 200, `"a"`)
	// Gin panics when it binds a form into a nil map.
	if w := (call{method: "POST", target: "/map", ctype: form, body: "name=a"}).do(app); w.Code != 415 {
		t.Fatalf("map: %d %s", w.Code, w.Body)
	}
}

func TestBody_MaxBytes(t *testing.T) {
	type formIn struct {
		Name string `form:"name" json:"name"`
	}
	app := New().WithMaxBodyBytes(20)
	app.POST("/", Middleware(func(*Context, nameIn) error { return nil }), Handle(echoName))
	app.POST("/form", Handle(func(_ *Context, in formIn) (string, error) { return in.Name, nil }))
	long := strings.Repeat("a", 30)

	expect(t, call{method: "POST", target: "/", body: `{"name":"12345678"}`}.do(app), 200, `{"name":"12345678"}`)
	expect(t, call{method: "POST", target: "/", body: `{"name":"` + long + `"}`}.do(app), 413,
		`{"error":"JSON binding failed: http: request body too large"}`)
	expect(t, call{method: "POST", target: "/form", ctype: gin.MIMEPOSTForm, body: "name=" + long}.do(app), 413,
		`{"error":"Form binding failed: http: request body too large"}`)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("name", long)
	_ = mw.Close()
	if w := (call{method: "POST", target: "/form", ctype: mw.FormDataContentType(), body: buf.String()}).do(app); w.Code != 413 {
		t.Fatalf("multipart: %d %s", w.Code, w.Body)
	}

	// Over a real connection the server hangs up instead of reading on.
	srv := httptest.NewServer(app)
	defer srv.Close()
	resp, err := http.Post(srv.URL, "application/json", strings.NewReader(`{"name":"`+long+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 413 || !resp.Close {
		t.Fatalf("status %d, close %v", resp.StatusCode, resp.Close)
	}
}

// rawStatus sends only the head of a request and returns the status line of
// the answer, or an error when the server waits for the body.
func rawStatus(t *testing.T, h http.Handler, head string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() // before srv.Close, which waits for it
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.WriteString(conn, head); err != nil {
		t.Fatal(err)
	}
	return bufio.NewReader(conn).ReadString('\n')
}

// A response that does not need the body must not wait for it.
func TestBody_MaxBytesAnswersBeforeTheBody(t *testing.T) {
	app := New().WithMaxBodyBytes(1000)
	app.POST("/", Middleware(func(*Context, struct{}) error { return Unauthorized("no") }), Handle(echoName))
	for name, head := range map[string]string{
		"expect 100-continue":  "Expect: 100-continue\r\nContent-Length: 7\r\n\r\n",
		"large announced body": "Content-Length: 1000000\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			line, err := rawStatus(t, app, "POST / HTTP/1.1\r\nHost: x\r\n"+head)
			if err != nil || line != "HTTP/1.1 401 Unauthorized\r\n" {
				t.Fatalf("got %q, %v", line, err)
			}
		})
	}
}

// A handler that does read the body still gets it, after 100 Continue.
func TestBody_MaxBytesExpectContinue(t *testing.T) {
	app := New().WithMaxBodyBytes(1000)
	app.POST("/", Handle(echoName))
	line, err := rawStatus(t, app, "POST / HTTP/1.1\r\nHost: x\r\nExpect: 100-continue\r\nContent-Length: 7\r\n\r\n")
	if err != nil || line != "HTTP/1.1 100 Continue\r\n" {
		t.Fatalf("got %q, %v", line, err)
	}
}

// net/http removes the temporary files of a parsed form, which it looks for on
// the request it created.
func TestBody_MaxBytesRemovesUploadedFiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	countFiles := func() int {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	during := 0
	app := New().WithMaxBodyBytes(1 << 20)
	app.POST("/", func(c *gin.Context) {
		if err := c.Request.ParseMultipartForm(1); err != nil {
			t.Error(err)
		}
		during = countFiles()
	})

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("file", "a.txt")
	_, _ = part.Write(bytes.Repeat([]byte("a"), 1000))
	_ = mw.Close()
	srv := httptest.NewServer(app)
	resp, err := http.Post(srv.URL, mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	srv.Close() // waits until the request is finished
	if during == 0 || countFiles() != 0 {
		t.Fatalf("%d files during the request, %d after it", during, countFiles())
	}
}

// --- fields ---

type embeddedIn struct {
	Page int `form:"page"`
}
type nodeIn struct {
	Tag  string  `form:"tag" json:"tag"`
	Next *nodeIn `json:"next"`
}
type fieldsIn struct {
	embeddedIn
	Plain  string
	JSON   string            `json:"json"`
	Q      string            `form:"q"`
	Limit  int               `form:"limit,default=5"`
	Names  []string          `form:"names"`
	CSV    []int             `form:"csv" collection_format:"csv"`
	Ptr    *int              `form:"ptr"`
	M      map[string]string `form:"m"`
	Filter struct {
		Color string `form:"color"`
		Bare  string
	}
	Opt *struct {
		Size string `form:"size"`
	}
	ID  string `uri:"id"`
	Hdr string `header:"x-lower-case"`
	Off string `form:"-"`
}

func TestFields_OnlyTaggedFieldsBind(t *testing.T) {
	app := New()
	app.POST("/f/:id/:Plain", Handle(func(_ *Context, in fieldsIn) (map[string]any, error) {
		ptr, opt := 0, ""
		if in.Ptr != nil {
			ptr = *in.Ptr
		}
		if in.Opt != nil {
			opt = in.Opt.Size
		}
		return map[string]any{"plain": in.Plain, "json": in.JSON, "off": in.Off, "bare": in.Filter.Bare,
			"rest": fmt.Sprintln(in.Page, in.Q, in.Limit, in.Names, in.CSV, ptr, in.M, in.Filter.Color, in.ID, in.Hdr), "opt": opt}, nil
	}))
	h := http.Header{"X-Lower-Case": {"hh"}, "Plain": {"header"}, "Json": {"header"}, "Q": {"header"}}
	const rest = `"rest":"3 qq 5 [a b] [1 2] 9 map[k:v] red 7 hh\n"`
	q := url.Values{"page": {"3"}, "q": {"qq"}, "names": {"a", "b"}, "csv": {"1,2"}, "ptr": {"9"}, "m": {`{"k":"v"}`},
		"color": {"red"}, "size": {"big"}, "Plain": {"x"}, "JSON": {"x"}, "json": {"x"}, "Bare": {"x"}, "Off": {"x"}, "Hdr": {"x"}}.Encode()
	want := `{"bare":"","json":"","off":"","opt":"big","plain":"",` + rest + `}`

	expect(t, call{"POST", "/f/7/path?" + q, "", "", h}.do(app), 200, want)
	expect(t, call{"POST", "/f/7/path", gin.MIMEPOSTForm, q, h}.do(app), 200, want)
	expect(t, call{method: "POST", target: "/f/7/path", body: `{"Plain":"p","json":"j"}`}.do(app), 200,
		`{"bare":"","json":"j","off":"","opt":"","plain":"p","rest":"0  5 [] [] 0 map[]  7 \n"}`)
}

func TestFields_MultipartFiles(t *testing.T) {
	type in struct {
		Title    string                  `form:"title"`
		File     *multipart.FileHeader   `form:"file"`
		Files    []*multipart.FileHeader `form:"files"`
		Untagged *multipart.FileHeader
	}
	app := New()
	app.POST("/", Handle(func(_ *Context, in in) (string, error) {
		return fmt.Sprint(in.Title, in.File.Filename, len(in.Files), in.Untagged == nil), nil
	}))
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("title", "t")
	for _, f := range [][2]string{{"file", "one"}, {"files", "two"}, {"files", "three"}, {"Untagged", "four"}} {
		w, _ := mw.CreateFormFile(f[0], f[1])
		_, _ = w.Write([]byte("x"))
	}
	_ = mw.Close()
	expect(t, call{method: "POST", target: "/", ctype: mw.FormDataContentType(), body: buf.String()}.do(app), 200, `"tone2 true"`)
}

func TestFields_SelfReferencingType(t *testing.T) {
	app := New()
	app.POST("/", Handle(func(_ *Context, in nodeIn) (string, error) {
		return fmt.Sprint(in.Tag, in.Next != nil && in.Next.Tag == "b"), nil
	}))
	expect(t, call{method: "POST", target: "/?tag=q", body: `{"tag":"a","next":{"tag":"b"}}`}.do(app), 200, `"qtrue"`)
}

func TestFields_GinBindingTagsStillValidate(t *testing.T) {
	type in struct {
		Q string `form:"q" binding:"required"`
	}
	app := New()
	app.GET("/", Handle(func(_ *Context, in in) (string, error) { return in.Q, nil }))
	expect(t, call{method: "GET", target: "/?q=a"}.do(app), 200, `"a"`)
	if w := (call{method: "GET", target: "/"}).do(app); w.Code != 400 || !strings.Contains(w.Body.String(), "Query binding failed") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// --- OpenAPI ---

type genericRes[T any] struct {
	Items []T `json:"items"`
}

func TestSwagger_ConcurrentAndStable(t *testing.T) {
	app := New().WithSwagger("t", "1")
	app.POST("/a", Handle(echoName))
	app.POST("/b", Handle(func(_ *Context, in nodeIn) (genericRes[nameIn], error) { return genericRes[nameIn]{}, nil }))
	docs := make([]string, 50)
	var wg sync.WaitGroup
	for i := range docs {
		wg.Go(func() { docs[i] = call{method: "GET", target: "/openapi.json"}.do(app).Body.String() })
	}
	wg.Wait()
	for _, d := range docs {
		if d != docs[0] || d == "" {
			t.Fatalf("documents differ:\n%s\n%s", d, docs[0])
		}
	}
	var spec map[string]any
	if err := json.Unmarshal([]byte(docs[0]), &spec); err != nil {
		t.Fatal(err)
	}
	const ref = "#/components/schemas/"
	op := dig(spec, "paths", "/a", "post")
	in := dig(op, "requestBody", "content", "application/json", "schema", "$ref")
	out := dig(op, "responses", "200", "content", "application/json", "schema", "$ref")
	if in != ref+"nameIn" || out != in {
		t.Fatalf("request %v, response %v", in, out)
	}
	if got := dig(spec, "components", "schemas", "nodeIn", "properties", "next", "$ref"); got != ref+"nodeIn" {
		t.Fatalf("recursive ref %v", got)
	}
	for _, r := range refs(spec) {
		if dig(spec, "components", "schemas", strings.TrimPrefix(r, ref)) == nil || strings.ContainsAny(strings.TrimPrefix(r, ref), "/[]") {
			t.Errorf("dangling or invalid ref %q", r)
		}
	}
}

func refs(v any) (out []string) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if s, ok := x.(string); ok && k == "$ref" {
				out = append(out, s)
			}
			out = append(out, refs(x)...)
		}
	case []any:
		for _, x := range v {
			out = append(out, refs(x)...)
		}
	}
	return out
}

func TestSwagger_SameNameDifferentTypes(t *testing.T) {
	app := New().WithSwagger("t", "1")
	{
		type Item struct {
			A string `json:"a"`
		}
		app.POST("/a", Handle(func(_ *Context, in Item) (Item, error) { return in, nil }))
	}
	{
		type Item struct {
			B string `json:"b"`
		}
		app.POST("/b", Handle(func(_ *Context, in Item) (Item, error) { return in, nil }))
	}
	spec := fetchOpenAPISpec(t, app)
	for path, field := range map[string]string{"/a": "a", "/b": "b"} {
		ref, _ := dig(spec, "paths", path, "post", "requestBody", "content", "application/json", "schema", "$ref").(string)
		if dig(spec, "components", "schemas", strings.TrimPrefix(ref, "#/components/schemas/"), "properties", field) == nil {
			t.Errorf("%s: %s does not describe field %s", path, ref, field)
		}
	}
}

func TestSwagger_RequestBodyOnlyWhenRead(t *testing.T) {
	type part struct {
		Tenant string `json:"tenant"`
	}
	type idIn struct {
		ID string `uri:"id"`
	}
	app := New().WithSwagger("t", "1")
	app.POST("/x/:id", Handle(func(_ *Context, in idIn) (string, error) { return "", nil }))
	app.POST("/two", Middleware(func(*Context, part) error { return nil }), Handle(echoName))
	spec := fetchOpenAPISpec(t, app)
	if got := dig(spec, "paths", "/x/:id", "post", "requestBody"); got != nil {
		t.Fatalf("requestBody %v", got)
	}
	all, _ := dig(spec, "paths", "/two", "post", "requestBody", "content", "application/json", "schema", "allOf").([]any)
	if len(all) != 2 {
		t.Fatalf("allOf %v", all)
	}
}

// The documented content types are the ones the binder accepts.
func TestSwagger_ContentTypesMatchTheBinder(t *testing.T) {
	type untaggedFile struct {
		File *multipart.FileHeader
	}
	type taggedFiles struct {
		Files []*multipart.FileHeader `form:"files"`
	}
	type embedded struct{ embeddedIn }
	const jsonType, form, multi = "application/json", "application/x-www-form-urlencoded", "multipart/form-data"
	for _, tc := range []struct {
		in   any
		want string
	}{
		{untaggedFile{}, jsonType}, {taggedFiles{}, multi}, {embedded{}, form}, {&embeddedIn{}, form},
		{nameIn{}, jsonType}, {nodeIn{}, form + " " + jsonType}, {map[string]string{}, jsonType}, {nil, jsonType},
	} {
		if got := strings.Join(detectContentTypes(reflect.TypeOf(tc.in)), " "); got != tc.want {
			t.Errorf("%T: got %s, want %s", tc.in, got, tc.want)
		}
	}
}

// --- regressions found in review ---

type treeRes []treeRes

type 用户 struct {
	A string `json:"a"`
}

func TestSwagger_RecursiveSliceAndOddNames(t *testing.T) {
	app := New().WithSwagger("t", "1")
	app.GET("/tree", Handle(func(*Context, struct{}) (treeRes, error) { return nil, nil }))
	app.GET("/user", Handle(func(*Context, struct{}) (用户, error) { return 用户{}, nil }))
	app.GET("/ptr", Handle(func(*Context, *embeddedIn) (string, error) { return "", nil }))
	spec := fetchOpenAPISpec(t, app)
	if got := dig(spec, "paths", "/tree", "get", "responses", "200", "content", "application/json", "schema", "type"); got != "array" {
		t.Fatalf("tree: %v", got)
	}
	if got := dig(spec, "paths", "/user", "get", "responses", "200", "content", "application/json", "schema", "$ref"); got != "#/components/schemas/Schema" {
		t.Fatalf("user: %v", got)
	}
	if params, _ := dig(spec, "paths", "/ptr", "get", "parameters").([]any); len(params) != 0 {
		// embeddedIn has one query parameter.
		if dig(params[0], "name") != "page" {
			t.Fatalf("ptr: %v", params)
		}
	} else {
		t.Fatal("ptr: no parameters")
	}
}

// Gin checks its binding tags on the form and the query together.
func TestFields_BindingTagsSeeFormAndQuery(t *testing.T) {
	type in struct {
		Tenant string `form:"tenant" binding:"required"`
		Name   string `form:"name" binding:"required"`
	}
	app := New()
	app.POST("/", Handle(func(_ *Context, in in) (string, error) { return in.Tenant + in.Name, nil }))
	expect(t, call{method: "POST", target: "/?tenant=a", ctype: gin.MIMEPOSTForm, body: "name=b"}.do(app), 200, `"ab"`)
}

func TestBody_LimitHitInEarlierMiddleware(t *testing.T) {
	type in struct {
		Q string `form:"q"`
	}
	app := New().WithMaxBodyBytes(10)
	app.Use(func(c *gin.Context) { c.PostForm("x") })
	app.POST("/", Handle(func(_ *Context, in in) (string, error) { return in.Q, nil }))
	expect(t, call{method: "POST", target: "/", ctype: gin.MIMEPOSTForm, body: "q=1&pad=" + strings.Repeat("a", 100)}.do(app), 413,
		`{"error":"Form binding failed: http: request body too large"}`)
	expect(t, call{method: "POST", target: "/", ctype: gin.MIMEPOSTForm, body: "q=1"}.do(app), 200, `"1"`)
}

func TestStatus_RedirectHasNoJSONBody(t *testing.T) {
	app := New()
	app.POST("/", Handle(func(c *Context, _ struct{}) (any, error) { c.Redirect(303, "/x"); return nil, nil }))
	w := call{method: "POST", target: "/"}.do(app)
	expect(t, w, 303, "")
	if w.Header().Get("Location") != "/x" || w.Header().Get("Content-Type") != "" {
		t.Fatalf("header %v", w.Header())
	}
}

func TestBody_NullIntoPointerToSlice(t *testing.T) {
	app := New()
	app.POST("/", Handle(func(_ *Context, in *[]int) (bool, error) { return in == nil, nil }))
	expect(t, call{method: "POST", target: "/", body: "null"}.do(app), 200, "true")
}

func TestFields_PointerToPointerStruct(t *testing.T) {
	type in struct {
		P **embeddedIn
	}
	app := New()
	app.GET("/", Handle(func(_ *Context, in in) (int, error) {
		if in.P == nil {
			return 0, nil
		}
		return (*in.P).Page, nil
	}))
	expect(t, call{method: "GET", target: "/?page=4"}.do(app), 200, "4")
	expect(t, call{method: "GET", target: "/"}.do(app), 200, "0")
}

func TestBody_UnreadForNestedHeaderStruct(t *testing.T) {
	type in struct {
		Auth struct {
			T string `header:"X-T"`
		}
	}
	app := New()
	app.POST("/", Middleware(func(*Context, in) error { return Unauthorized("who") }), Handle(echoName))
	expect(t, call{method: "POST", target: "/", body: "{bad"}.do(app), 401, `{"status":401,"message":"who"}`)
}

type unmarshalIn struct{ v string }

func (u *unmarshalIn) UnmarshalJSON(b []byte) error { u.v = string(b); return nil }

type selfEmbedded struct {
	*selfEmbedded
	H string `header:"X-H"`
}

type innerJSON struct {
	Name string `json:"name"`
}

func TestBodyUse(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   any
		json bool
	}{
		{"custom unmarshaler", unmarshalIn{}, true},
		{"embeds itself", selfEmbedded{}, false},
		{"embedded JSON fields", struct{ innerJSON }{}, true},
		{"nothing for JSON", struct {
			A string `json:"-"`
			b string
			H string `header:"X-H"`
		}{}, false},
		{"group with a header and a JSON field", struct {
			Group struct {
				H    string `header:"X-H"`
				Name string `json:"name"`
			}
		}{}, true},
	} {
		if got := bodyUseOf(reflect.TypeOf(tc.in)).json; got != tc.json {
			t.Errorf("%s: json = %v, want %v", tc.name, got, tc.json)
		}
	}

	app := New()
	app.POST("/", Handle(func(_ *Context, in unmarshalIn) (string, error) { return in.v, nil }))
	expect(t, call{method: "POST", target: "/", body: `[1]`}.do(app), 200, `"[1]"`)
}

// A tag with options but no name uses the Go field name, as in Gin.
func TestFields_TagWithoutName(t *testing.T) {
	type in struct {
		Page int `form:",default=3"`
	}
	app := New()
	app.GET("/", Handle(func(_ *Context, in in) (int, error) { return in.Page, nil }))
	expect(t, call{method: "GET", target: "/"}.do(app), 200, "3")
	expect(t, call{method: "GET", target: "/?Page=8"}.do(app), 200, "8")
}

func TestFields_FileSentToAValueField(t *testing.T) {
	type in struct {
		Title string `form:"title"`
	}
	app := New()
	app.POST("/", Handle(func(_ *Context, in in) (string, error) { return in.Title, nil }))
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_, _ = mw.CreateFormFile("title", "a.txt")
	_ = mw.Close()
	w := call{method: "POST", target: "/", ctype: mw.FormDataContentType(), body: buf.String()}.do(app)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Multipart binding failed") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestBody_GinJSONSettings(t *testing.T) {
	type required struct {
		Name string `json:"name" binding:"required"`
	}
	app := New()
	app.POST("/any", Handle(func(_ *Context, in map[string]any) (string, error) { return fmt.Sprintf("%T", in["n"]), nil }))
	app.POST("/required", Handle(func(_ *Context, in required) (string, error) { return in.Name, nil }))
	send := func(path, body string) *httptest.ResponseRecorder {
		return call{method: "POST", target: path, body: body}.do(app)
	}

	expect(t, send("/any", `{"n":1}`), 200, `"float64"`)
	if w := send("/required", "{}"); w.Code != 400 || !strings.Contains(w.Body.String(), "JSON binding failed") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}

	validator := binding.Validator
	t.Cleanup(func() { binding.EnableDecoderUseNumber, binding.Validator = false, validator })
	binding.EnableDecoderUseNumber, binding.Validator = true, nil
	expect(t, send("/any", `{"n":1}`), 200, `"json.Number"`)
	expect(t, send("/required", "{}"), 200, `""`)
}

func TestErrors_BindErrorUnwraps(t *testing.T) {
	app := New().WithMaxBodyBytes(5).WithErrorHandler(func(c *Context, err error) (int, any) {
		var tooLarge *http.MaxBytesError
		if !errors.As(err, &tooLarge) || tooLarge.Limit != 5 {
			t.Errorf("no MaxBytesError in %v", err)
		}
		c.String(413, "own answer")
		return 500, gin.H{"not": "sent"}
	})
	app.POST("/", Handle(echoName))
	expect(t, call{method: "POST", target: "/", body: `{"name":"long"}`}.do(app), 413, "own answer")
}

func TestSwagger_CombinedTypes(t *testing.T) {
	type a struct {
		A string `json:"a"`
	}
	type b struct {
		B nameIn `json:"b" validate:"required"`
	}
	type embedded struct {
		Up struct {
			File *multipart.FileHeader `form:"file"`
		}
	}
	app := New().WithSwagger("t", "1")
	app.POST("/three", Middleware(func(*Context, a) error { return nil }),
		Middleware(func(*Context, b) error { return nil }), Handle(echoName))
	app.POST("/file", Handle(func(*Context, embedded) (string, error) { return "", nil }))
	spec := fetchOpenAPISpec(t, app)

	all, _ := dig(spec, "paths", "/three", "post", "requestBody", "content", "application/json", "schema", "allOf").([]any)
	if len(all) != 3 {
		t.Fatalf("allOf %v", all)
	}
	field := dig(spec, "components", "schemas", "b", "properties", "b")
	if ref, _ := dig(field, "allOf").([]any); len(ref) != 1 || dig(field, "description") != "Validation: required" {
		t.Fatalf("validated reference: %v", field)
	}
	if dig(spec, "paths", "/file", "post", "requestBody", "content", "multipart/form-data") == nil {
		t.Fatal("nested file field is not documented as multipart")
	}
}

func TestSwagger_ThreeTypesWithOneName(t *testing.T) {
	sg := NewSwaggerGenerator("t", "1")
	var got []string
	{
		type Item struct{ _ int }
		got = append(got, sg.generateSchema(reflect.TypeFor[Item]()).Ref)
	}
	{
		type Item struct{ _ string }
		got = append(got, sg.generateSchema(reflect.TypeFor[Item]()).Ref)
	}
	{
		type Item struct{ _ bool }
		got = append(got, sg.generateSchema(reflect.TypeFor[Item]()).Ref)
	}
	const ref = "#/components/schemas/"
	if want := []string{ref + "Item", ref + "fluxo.Item", ref + "fluxo.Item_2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
