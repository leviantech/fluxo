// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"reflect"
	"sync"

	"github.com/gin-gonic/gin"
)

type HandlerFunc[Req any, Res any] func(ctx *Context, req Req) (Res, error)

type MiddlewareFunc[Req any] func(ctx *Context, req Req) error

// handlerTypes is what a typed handler contributes to the OpenAPI document.
// res is nil for a middleware.
type handlerTypes struct {
	req reflect.Type
	res reflect.Type
	ct  string
}

func newHandlerTypes(req, res reflect.Type) *handlerTypes {
	cts := detectContentTypes(req)
	return &handlerTypes{req: req, res: res, ct: cts[len(cts)-1]}
}

// typedHandlerCode holds the code addresses of the handlers made by this
// package. An address identifies the code but not the handler: instantiations
// of a generic function with types of the same shape share it. So it only
// tells that a handler can be asked for its types.
var typedHandlerCode sync.Map

func registerTypedHandler(h gin.HandlerFunc) {
	typedHandlerCode.Store(reflect.ValueOf(h).Pointer(), struct{}{})
}

// typesQuestionKey is set on a context without a request to ask a typed
// handler for its types instead of running it.
type typesQuestionKey struct{}

// lookupHandlerTypes returns the types of h, or nil when h is not a typed
// handler; such an h is not called.
func lookupHandlerTypes(h gin.HandlerFunc) *handlerTypes {
	if _, typed := typedHandlerCode.Load(reflect.ValueOf(h).Pointer()); !typed {
		return nil
	}
	var answer *handlerTypes
	c := &gin.Context{}
	c.Set(typesQuestionKey{}, &answer)
	h(c)
	return answer
}

// asked answers lookupHandlerTypes and reports whether c came from it. Every
// typed handler calls it first and returns when it is true.
func (t *handlerTypes) asked(c *gin.Context) bool {
	return c.Request == nil && t.answer(c)
}

func (t *handlerTypes) answer(c *gin.Context) bool {
	v, ok := c.Get(typesQuestionKey{})
	if ok {
		*v.(**handlerTypes) = t
	}
	return ok
}

// Handle creates a type-safe handler using gin's native functionality with automatic content-type detection
func Handle[Req any, Res any](fn HandlerFunc[Req, Res]) gin.HandlerFunc {
	var reqZero Req
	var resZero Res
	types := newHandlerTypes(reflect.TypeOf(reqZero), reflect.TypeOf(resZero))

	handler := func(ctx *gin.Context) {
		if types.asked(ctx) {
			return
		}
		req, err := bindRequest[Req](ctx, settingsOf(ctx).strictJSON)
		if err != nil {
			respondError(ctx, err)
			return
		}

		// Call the handler function
		res, err := fn(&Context{Context: ctx}, req)
		if err != nil {
			respondError(ctx, err)
			return
		}

		// Return success response, with the status the handler set
		respond(ctx, res)
	}

	registerTypedHandler(handler)
	return handler
}

// Middleware creates a type-safe middleware using gin's native functionality with automatic content-type detection
func Middleware[Req any](fn MiddlewareFunc[Req]) gin.HandlerFunc {
	var reqZero Req
	types := newHandlerTypes(reflect.TypeOf(reqZero), nil)

	handler := func(ctx *gin.Context) {
		if types.asked(ctx) {
			return
		}
		req, err := bindRequest[Req](ctx, false)
		if err != nil {
			respondError(ctx, err)
			ctx.Abort()
			return
		}

		// Call the middleware function
		err = fn(&Context{Context: ctx}, req)
		if err != nil {
			respondError(ctx, err)
			ctx.Abort()
			return
		}

		ctx.Next()
	}

	registerTypedHandler(handler)
	return handler
}

// detectContentTypes returns the content types to document for a request body
// of type reqType, from the fields that bindBody would fill.
func detectContentTypes(reqType reflect.Type) []string {
	use := bodyUseOf(reqType)
	switch {
	case use.file:
		return []string{"multipart/form-data"}
	case use.form && use.json:
		return []string{"application/x-www-form-urlencoded", "application/json"}
	case use.form:
		return []string{"application/x-www-form-urlencoded"}
	}
	return []string{"application/json"}
}
