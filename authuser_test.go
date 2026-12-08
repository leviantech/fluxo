// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxo

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// Protects: the authenticated user can be put on a plain context.Context, and
// a nil user stores "no user", hiding one set earlier.
func TestWithAuthenticatedUser_PlainContext(t *testing.T) {
	ctx := WithAuthenticatedUser(context.Background(), cvUser{ID: "u1"})
	if u, ok := AuthenticatedUser[cvUser](ctx); !ok || u.ID != "u1" {
		t.Fatalf("got %+v, %v", u, ok)
	}
	if _, ok := AuthenticatedUser[*cvUser](ctx); ok {
		t.Fatal("type mismatch reported as found")
	}

	ctx = WithAuthenticatedUser(ctx, nil)
	if u, ok := AuthenticatedUser[cvUser](ctx); ok {
		t.Fatalf("nil user: got %+v", u)
	}
	if u, ok := AuthenticatedUser[any](ctx); ok {
		t.Fatalf("nil user as any: got %v", u)
	}
}

// Protects: SetContextValue and SetAuthenticatedUser on a Context without a
// request do not panic; the user still lands in Gin's key map.
func TestSetContextValue_NilRequestIsNoOp(t *testing.T) {
	gc, _ := gin.CreateTestContext(httptest.NewRecorder())
	c := &Context{Context: gc}
	c.SetContextValue(cvKey{}, "tenant-1")
	c.SetAuthenticatedUser(cvUser{ID: "u1"})
	if c.Request != nil {
		t.Fatalf("request was created: %v", c.Request)
	}
	var u cvUser
	if err := c.GetAuthenticatedUser(&u); err != nil || u.ID != "u1" {
		t.Fatalf("GetAuthenticatedUser: %+v, %v", u, err)
	}
}
