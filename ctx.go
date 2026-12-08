// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"context"
	"fmt"
	"reflect"

	"github.com/gin-gonic/gin"
)

const (
	authenticatedUserKey = "authenticated_user"
)

// authUserCtxKey keys the authenticated user on a request's context.Context.
type authUserCtxKey struct{}

type Context struct {
	*gin.Context
}

// SetContextValue replaces c.Request with a copy whose context carries value
// under key, so later handlers and functions receiving the request's
// context.Context can read it. It does nothing when c.Request is nil.
func (c *Context) SetContextValue(key, value any) {
	if c.Request == nil {
		return
	}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), key, value))
}

// SetAuthenticatedUser stores user in Gin's key map and on the request
// context, as WithAuthenticatedUser does; the request part is skipped when
// c.Request is nil.
func (c *Context) SetAuthenticatedUser(user any) {
	c.Set(authenticatedUserKey, user)
	if c.Request == nil {
		return
	}
	c.Request = c.Request.WithContext(WithAuthenticatedUser(c.Request.Context(), user))
}

// WithAuthenticatedUser returns a copy of ctx that carries user as the
// authenticated user read by AuthenticatedUser. Use it where there is no Gin
// context: an MCP context function, a background worker calling an agent, a
// unit test of a Func. A nil user stores "no user", so AuthenticatedUser then
// reports false even if ctx carried a user before.
func WithAuthenticatedUser(ctx context.Context, user any) context.Context {
	return context.WithValue(ctx, authUserCtxKey{}, user)
}

// AuthenticatedUser returns the user stored on ctx by SetAuthenticatedUser or
// WithAuthenticatedUser, reporting false when none is present or it is not of
// type T.
func AuthenticatedUser[T any](ctx context.Context) (T, bool) {
	user, ok := ctx.Value(authUserCtxKey{}).(T)
	return user, ok
}

func (c *Context) GetAuthenticatedUser(target any) error {
	v, exists := c.Get(authenticatedUserKey)
	if !exists {
		return fmt.Errorf("authenticated user not found")
	}

	targetVal := reflect.ValueOf(target)
	if targetVal.Kind() != reflect.Pointer {
		panic("target must be a pointer")
	}

	sourceVal := reflect.ValueOf(v)

	if sourceVal.Type().AssignableTo(targetVal.Elem().Type()) {
		targetVal.Elem().Set(sourceVal)
		return nil
	}

	return fmt.Errorf("authenticated user type mismatch")
}

func (c *Context) Lang() string {
	lang := c.GetHeader("Accept-Language")
	if lang == "" {
		return "en"
	}
	return lang
}
