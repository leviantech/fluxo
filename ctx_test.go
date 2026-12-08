package fluxo

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type user struct {
	ID string `json:"id"`
}

func assertPanic(t *testing.T, f func(), expected string) {
	t.Helper()

	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic but got none")
		}
		if r != expected {
			t.Fatalf("expected panic %v but got %v", expected, r)
		}
	}()

	f()
}

func TestAuthenticateUser(t *testing.T) {
	w := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(w)
	ctx := Context{ginCtx}
	ctx.SetAuthenticatedUser(user{ID: "123"})

	parsedUser := user{}
	err := ctx.GetAuthenticatedUser(&parsedUser)
	if err != nil {
		t.Errorf("expected no error, got %v", err)
	}

	if parsedUser.ID != "123" {
		t.Errorf("expected 123, got %s", parsedUser.ID)
	}

	invalidType := struct {
		ID int `json:"id"`
	}{}

	err = ctx.GetAuthenticatedUser(&invalidType)
	if err == nil {
		t.Errorf("expected error, got nil")
	}

	assertPanic(t, func() { ctx.GetAuthenticatedUser(invalidType) }, "target must be a pointer")
}

func TestContext_Lang(t *testing.T) {
	w := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(w)
	ctx := Context{ginCtx}

	// Default
	ginCtx.Request = httptest.NewRequest("GET", "/", nil)
	if ctx.Lang() != "en" {
		t.Fatalf("expected en, got %s", ctx.Lang())
	}

	// With header
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Accept-Language", "fr")
	ginCtx.Request = req
	if ctx.Lang() != "fr" {
		t.Fatalf("expected fr, got %s", ctx.Lang())
	}
}

func TestContext_GetAuthenticatedUser_NotFound(t *testing.T) {
	w := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(w)
	ctx := Context{ginCtx}

	var u user
	err := ctx.GetAuthenticatedUser(&u)
	if err == nil {
		t.Fatalf("expected error")
	}
}

type cvKey struct{}
type cvUser struct{ ID string }

func TestSetContextValue_ReachesLaterHandlers(t *testing.T) {
	app := New()
	app.Use(func(c *gin.Context) {
		(&Context{Context: c}).SetContextValue(cvKey{}, "tenant-1")
		c.Next()
	})
	app.GET("/v", Handle(func(ctx *Context, _ struct{}) (map[string]string, error) {
		v, _ := ctx.Request.Context().Value(cvKey{}).(string)
		return map[string]string{"v": v}, nil
	}))
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("GET", "/v", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"v":"tenant-1"`) {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestSetAuthenticatedUser_AlsoOnRequestContext(t *testing.T) {
	gc, _ := gin.CreateTestContext(httptest.NewRecorder())
	gc.Request = httptest.NewRequest("GET", "/", nil)
	c := &Context{Context: gc}
	c.SetAuthenticatedUser(cvUser{ID: "u1"})

	u, ok := AuthenticatedUser[cvUser](c.Request.Context())
	if !ok || u.ID != "u1" {
		t.Fatalf("got %+v, %v", u, ok)
	}
	var viaGin cvUser
	if err := c.GetAuthenticatedUser(&viaGin); err != nil || viaGin.ID != "u1" {
		t.Fatalf("GetAuthenticatedUser: %+v, %v", viaGin, err)
	}
}

// Protects: AuthenticatedUser reports false for an empty context and for a user of another type.
func TestAuthenticatedUser_AbsentOrWrongType(t *testing.T) {
	if _, ok := AuthenticatedUser[cvUser](context.Background()); ok {
		t.Fatal("found a user on an empty context")
	}
	gc, _ := gin.CreateTestContext(httptest.NewRecorder())
	gc.Request = httptest.NewRequest("GET", "/", nil)
	c := &Context{Context: gc}
	c.SetAuthenticatedUser("just-a-string")
	if _, ok := AuthenticatedUser[cvUser](c.Request.Context()); ok {
		t.Fatal("type mismatch reported as found")
	}
}
