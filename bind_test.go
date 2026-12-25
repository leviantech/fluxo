// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestValidateLang_EmptyLangMeansEnglish(t *testing.T) {
	type in struct {
		Name string `validate:"required"`
	}
	got, want := validateLang(&in{}, ""), validateLang(&in{}, "en")
	if got == nil || want == nil || got.Error() != want.Error() {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestValidateLang_UsesRegisteredTranslation(t *testing.T) {
	type in struct {
		Name string `validate:"required"`
	}
	RegisterTranslation("xx", "required", "%s wajib diisi")
	if err := validateLang(&in{}, "xx"); err == nil || !strings.Contains(err.Error(), "wajib diisi") {
		t.Fatalf("got %v", err)
	}
}

func TestBindRequest_ErrorTextIsTheResponseMessage(t *testing.T) {
	type in struct {
		Name  string `json:"name" validate:"required"`
		Age   int    `form:"age"`
		ID    int    `uri:"id"`
		Limit int    `header:"X-Limit"`
	}
	cases := []struct {
		method, target, body, prefix string
		ctype                        string             // Content-Type; JSON when empty and body is set
		setup                        func(*gin.Context) // optional extra request state
	}{
		{"POST", "/", `{`, "JSON binding failed: ", "", nil},
		{"POST", "/", `{"name":""}`, "Validation failed: ", "", nil},
		{"GET", "/?age=abc", ``, "Query binding failed: ", "", nil},
		{"POST", "/", `age=abc`, "Form binding failed: ", "application/x-www-form-urlencoded", nil},
		{"POST", "/", `not multipart`, "Multipart binding failed: ", "multipart/form-data; boundary=zzz", nil},
		{"GET", "/", ``, "Path binding failed: ", "", func(c *gin.Context) {
			c.Params = gin.Params{{Key: "id", Value: "abc"}}
		}},
		{"GET", "/", ``, "Header binding failed: ", "", func(c *gin.Context) {
			c.Request.Header.Set("X-Limit", "abc")
		}},
	}
	for _, tc := range cases {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
		switch {
		case tc.ctype != "":
			c.Request.Header.Set("Content-Type", tc.ctype)
		case tc.body != "":
			c.Request.Header.Set("Content-Type", "application/json")
		}
		if tc.setup != nil {
			tc.setup(c)
		}
		_, err := bindRequest[in](c, false)
		if err == nil || !strings.HasPrefix(err.Error(), tc.prefix) {
			t.Fatalf("%s %s: got %v, want prefix %q", tc.method, tc.target, err, tc.prefix)
		}
	}
}

func TestBindRequest_Success(t *testing.T) {
	type in struct {
		Name string `json:"name" validate:"required"`
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"a"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	got, err := bindRequest[in](c, false)
	if err != nil || got.Name != "a" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestBindRequest_PointerRequest(t *testing.T) {
	type in struct {
		Name string `json:"name" validate:"required"`
	}
	bind := func(body string) (*in, error) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		return bindRequest[*in](c, false)
	}

	got, err := bind(`{"name":"a"}`)
	if err != nil || got == nil || got.Name != "a" {
		t.Fatalf("valid: got %+v, %v", got, err)
	}
	if _, err := bind(`{"name":""}`); err == nil || !strings.HasPrefix(err.Error(), "Validation failed: ") {
		t.Fatalf("invalid: got %v", err)
	}
}

type ptrReq struct {
	A string `json:"a" form:"a" validate:"required"`
}
type ptrOptReq struct {
	A string `json:"a" form:"a"`
}

// serveNoPanic sends one request to app and fails the test, instead of
// killing the test binary, when the handler panics.
func serveNoPanic(t *testing.T, app *App, method, target, body string) (code int, resp string) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("%s %s %q panicked: %v", method, target, body, r)
		}
	}()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// Protects: a pointer-to-struct request type binds into a fresh struct, so an
// empty query, an empty body or a JSON null body gets the ordinary validation
// answer (or succeeds when nothing is required) instead of a panic in Gin.
func TestBindRequest_PointerRequestEmptyRequestsDoNotPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	echo := func(_ context.Context, in *ptrReq) (ptrOptReq, error) { return ptrOptReq{A: in.A}, nil }
	echoOpt := func(_ context.Context, in *ptrOptReq) (ptrOptReq, error) { return *in, nil }
	f := Define("ptr_req", "Echo a", echo)
	fOpt := Define("ptr_opt_req", "Echo a", echoOpt)

	app := New()
	for _, route := range []func(string, ...gin.HandlerFunc){app.GET, app.POST} {
		route("/handle", Handle(func(c *Context, in *ptrReq) (ptrOptReq, error) { return echo(c, in) }))
		route("/handle-opt", Handle(func(c *Context, in *ptrOptReq) (ptrOptReq, error) { return echoOpt(c, in) }))
		route("/serve", Serve(f))
		route("/serve-opt", Serve(fOpt))
	}

	const invalid = `{"error":"Validation failed: validation failed: A is required"}`
	for _, path := range []string{"/handle", "/serve"} {
		for _, rq := range [][2]string{{"GET", ""}, {"POST", ""}, {"POST", "null"}} {
			code, resp := serveNoPanic(t, app, rq[0], path, rq[1])
			if code != 400 || resp != invalid {
				t.Fatalf("%s %s %q: %d %s", rq[0], path, rq[1], code, resp)
			}
			code, resp = serveNoPanic(t, app, rq[0], path+"-opt", rq[1])
			if code != 200 || resp != `{"a":""}` {
				t.Fatalf("%s %s-opt %q: %d %s", rq[0], path, rq[1], code, resp)
			}
		}
		if code, resp := serveNoPanic(t, app, "GET", path+"?a=1", ""); code != 200 || resp != `{"a":"1"}` {
			t.Fatalf("GET %s?a=1: %d %s", path, code, resp)
		}
		if code, resp := serveNoPanic(t, app, "POST", path, `{"a":"2"}`); code != 200 || resp != `{"a":"2"}` {
			t.Fatalf("POST %s: %d %s", path, code, resp)
		}
	}
}

// Protects: an input that is not a struct (here a map) is bound from the body
// only, so Serve and Handle of such a function accept a JSON body and ignore
// the query string instead of failing query binding.
func TestBindRequest_NonStructInputBindsBodyOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	echo := Define("echo_map", "Echo the input",
		func(_ context.Context, in map[string]any) (map[string]any, error) { return in, nil })
	app := New()
	app.POST("/serve", Serve(echo))
	app.GET("/serve", Serve(echo))
	app.POST("/handle", Handle(func(_ *Context, in map[string]any) (map[string]any, error) { return in, nil }))

	for _, path := range []string{"/serve", "/handle"} {
		if code, resp := serveNoPanic(t, app, "POST", path+"?q=1", `{"x":1}`); code != 200 || resp != `{"x":1}` {
			t.Fatalf("POST %s: %d %s", path, code, resp)
		}
	}
	if code, resp := serveNoPanic(t, app, "GET", "/serve?q=1", ""); code != 200 || resp != `null` {
		t.Fatalf("GET /serve: %d %s", code, resp)
	}
	if code, resp := serveNoPanic(t, app, "POST", "/serve", `[1]`); code != 400 || !strings.HasPrefix(resp, `{"error":"JSON binding failed: `) {
		t.Fatalf("POST /serve [1]: %d %s", code, resp)
	}
}
