package fluxo

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestApp_Routes_Group_Middleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New().WithSwagger("Test", "1.0.0")

	app.Use(gin.Logger(), gin.Recovery())

	admin := app.Group("/admin", gin.BasicAuth(gin.Accounts{"admin": "password"}))
	admin.GET("/dashboard", Handle(func(ctx *Context, req interface{}) (gin.H, error) { return gin.H{"ok": true}, nil }))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/admin/dashboard", nil)
	app.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
}

func TestApp_Methods(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	handler := Handle(func(ctx *Context, req struct{}) (gin.H, error) {
		return gin.H{"ok": true}, nil
	})

	app.PUT("/put", handler)
	app.DELETE("/delete", handler)
	app.PATCH("/patch", handler)

	methods := []string{"PUT", "DELETE", "PATCH"}
	paths := []string{"/put", "/delete", "/patch"}

	for i, method := range methods {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, paths[i], nil)
		app.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d", method, w.Code)
		}
	}
}

func TestApp_Methods_WithSwagger(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New().WithSwagger("Test", "1.0.0")

	handler := Handle(func(ctx *Context, req struct{}) (gin.H, error) {
		return gin.H{"ok": true}, nil
	})

	app.PUT("/put", handler)
	app.DELETE("/delete", handler)
	app.PATCH("/patch", handler)

	// Verify they are in the spec
	spec := app.swagger.Generate(app.handlers)
	paths := spec["paths"].(map[string]interface{})
	if _, ok := paths["/put"]; !ok {
		t.Error("expected /put in swagger spec")
	}
	if _, ok := paths["/delete"]; !ok {
		t.Error("expected /delete in swagger spec")
	}
	if _, ok := paths["/patch"]; !ok {
		t.Error("expected /patch in swagger spec")
	}
}

func TestApp_Start(t *testing.T) {
	app := New()
	// Start in a goroutine on a random port
	go func() {
		_ = app.Start(":0")
	}()
	// Give it a moment to start
	time.Sleep(100 * time.Millisecond)
}

func TestSwagger_UI_Disabled_Panic(t *testing.T) {
	app := New()
	defer func() {
		if r := recover(); r == nil {
			t.Errorf("The code did not panic")
		}
	}()
	app.EnableSwaggerUI("/docs")
}

func TestApp_DuplicateReqType(t *testing.T) {
	type Req struct {
		Name string `json:"name"`
	}
	app := New()
	
	// Add a middleware and a handler that use the same request type
	mid := Middleware(func(ctx *Context, req Req) error {
		return nil
	})
	app.Use(mid)
	
	app.POST("/test", Handle(func(ctx *Context, req Req) (gin.H, error) {
		return gin.H{"ok": true}, nil
	}))

	// This should trigger the "found" logic in captureHandlerInfo
	// We don't need to check anything specific, just ensure it doesn't panic and covers the lines
}

// Protects: the exact path, its trailing-slash form and sub-paths reach h unchanged for any method; a sibling prefix does not.
func TestMount_ServesPathAndSubpathsForAllMethods(t *testing.T) {
	for _, mountAt := range []string{"/mcp", "/mcp/"} {
		var seen []string
		app := New()
		app.Mount(mountAt, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = append(seen, r.Method+" "+r.URL.Path)
		}))
		for _, rq := range []string{"GET /mcp", "POST /mcp", "GET /mcp/", "DELETE /mcp/a/b"} {
			m, p, _ := strings.Cut(rq, " ")
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(m, p, nil))
			if w.Code != 200 {
				t.Fatalf("mount %q, %s: status %d", mountAt, rq, w.Code)
			}
		}
		if want := []string{"GET /mcp", "POST /mcp", "GET /mcp/", "DELETE /mcp/a/b"}; !reflect.DeepEqual(seen, want) {
			t.Fatalf("mount %q: handler saw %v", mountAt, seen)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest("GET", "/mcpx", nil))
		if w.Code != 404 {
			t.Fatalf("mount %q: /mcpx gave %d", mountAt, w.Code)
		}
	}
}

func TestMount_MiddlewareRunsFirst(t *testing.T) {
	called := false
	app := New()
	app.Mount("/mcp",
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }),
		func(c *gin.Context) { c.AbortWithStatus(http.StatusUnauthorized) })
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("POST", "/mcp", nil))
	if w.Code != 401 || called {
		t.Fatalf("status %d, handler called %v", w.Code, called)
	}
}

// Protects: a middleware that calls c.Next lets the request through to the
// mounted handler, with what the middleware put on the request context.
func TestMount_PassingMiddlewareReachesHandler(t *testing.T) {
	type mountKey struct{}
	var got any
	app := New()
	app.Mount("/mcp",
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.Context().Value(mountKey{})
			w.WriteHeader(http.StatusAccepted)
		}),
		func(c *gin.Context) {
			(&Context{Context: c}).SetContextValue(mountKey{}, "from-middleware")
			c.Next()
		})
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("POST", "/mcp/sub", nil))
	if w.Code != http.StatusAccepted || got != "from-middleware" {
		t.Fatalf("status %d, handler saw %v", w.Code, got)
	}
}

func TestMount_RejectsRootAndRelativePaths(t *testing.T) {
	for _, p := range []string{"", "/", "mcp"} {
		func() {
			defer func() {
				if msg := fmt.Sprint(recover()); !strings.HasPrefix(msg, "fluxo: Mount") {
					t.Fatalf("path %q: recovered %q", p, msg)
				}
			}()
			New().Mount(p, http.NotFoundHandler())
		}()
	}
}
