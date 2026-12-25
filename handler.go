// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"reflect"
	"sync"

	"github.com/gin-gonic/gin"
)

type typesPair struct {
	req reflect.Type
	res reflect.Type
	ct  string
}

type HandlerFunc[Req any, Res any] func(ctx *Context, req Req) (Res, error)

type MiddlewareFunc[Req any] func(ctx *Context, req Req) error

var handlerTypeRegistry sync.Map

func registerHandlerTypes(h gin.HandlerFunc, req, res reflect.Type, ct string) {
	handlerTypeRegistry.Store(reflect.ValueOf(h).Pointer(), typesPair{req: req, res: res, ct: ct})
}

func lookupHandlerTypes(h gin.HandlerFunc) (reflect.Type, reflect.Type, string, bool) {
	if v, ok := handlerTypeRegistry.Load(reflect.ValueOf(h).Pointer()); ok {
		p := v.(typesPair)
		return p.req, p.res, p.ct, true
	}
	return nil, nil, "", false
}

// Handle creates a type-safe handler using gin's native functionality with automatic content-type detection
func Handle[Req any, Res any](fn HandlerFunc[Req, Res]) gin.HandlerFunc {
	var reqZero Req
	var resZero Res
	reqType := reflect.TypeOf(reqZero)
	resType := reflect.TypeOf(resZero)

	handler := func(ctx *gin.Context) {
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

	// Determine content types based on struct tags
	contentTypes := detectContentTypes(reqType)

	// Register handler types for each detected content type
	for _, ct := range contentTypes {
		registerHandlerTypes(handler, reqType, resType, ct)
	}
	return handler
}

// Middleware creates a type-safe middleware using gin's native functionality with automatic content-type detection
func Middleware[Req any](fn MiddlewareFunc[Req]) gin.HandlerFunc {
	var reqZero Req
	reqType := reflect.TypeOf(reqZero)

	handler := func(ctx *gin.Context) {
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

	// Determine content types based on struct tags
	contentTypes := detectContentTypes(reqType)

	// Register middleware types for each detected content type (use nil for response type)
	for _, ct := range contentTypes {
		registerHandlerTypes(handler, reqType, nil, ct)
	}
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
