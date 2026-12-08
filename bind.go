// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

// bindRequest binds the request body (by content type, for non-GET/HEAD
// requests with a payload), then query, path and header parameters, and
// validates the result with validateValue in the Accept-Language language.
// The returned error's text is the complete message to send as the
// response's "error" field.
//
// When Req is a pointer to a struct, binding goes into a freshly allocated
// struct, so an empty request or a JSON null body leaves a zero struct to
// validate rather than a nil pointer. When Req is neither a struct nor a
// pointer to a struct (a map, a slice, a primitive), only the body is bound:
// query, path and header parameters have no fields to go into.
func bindRequest[Req any](ctx *gin.Context) (Req, error) {
	var req Req
	var target any = &req
	t := reflect.TypeFor[Req]()
	isStruct := t.Kind() == reflect.Struct
	if t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.Struct {
		p := reflect.New(t.Elem())
		reflect.ValueOf(&req).Elem().Set(p)
		target = p.Interface()
		isStruct = true
	}

	if ctx.Request.Method != http.MethodGet && ctx.Request.Method != http.MethodHead && ctx.Request.ContentLength != 0 {
		switch ctx.ContentType() {
		case gin.MIMEPOSTForm:
			if err := ctx.ShouldBind(target); err != nil {
				return req, fmt.Errorf("Form binding failed: %v", err)
			}
		case gin.MIMEMultipartPOSTForm:
			if err := ctx.ShouldBind(target); err != nil {
				return req, fmt.Errorf("Multipart binding failed: %v", err)
			}
		default:
			// JSON binding as default (use ShouldBindBodyWith to allow multiple reads)
			if err := ctx.ShouldBindBodyWith(target, binding.JSON); err != nil {
				return req, fmt.Errorf("JSON binding failed: %v", err)
			}
		}
	}

	if isStruct {
		if err := ctx.ShouldBindQuery(target); err != nil {
			return req, fmt.Errorf("Query binding failed: %v", err)
		}
		if err := ctx.ShouldBindUri(target); err != nil {
			return req, fmt.Errorf("Path binding failed: %v", err)
		}
		if err := ctx.ShouldBindHeader(target); err != nil {
			return req, fmt.Errorf("Header binding failed: %v", err)
		}
	}

	if err := validateValue(&req, ctx.GetHeader("Accept-Language")); err != nil {
		return req, fmt.Errorf("Validation failed: %v", err)
	}

	return req, nil
}

// validateValue validates *v against its `validate` tags, formatting messages
// in lang ("en" when empty). A struct T is validated as is; for a pointer to a
// struct the pointed-to struct is validated, and a nil pointer is a failure.
// Any other T (map, primitive, interface) is not validated and yields nil.
func validateValue[T any](v *T, lang string) error {
	t := reflect.TypeFor[T]()
	switch {
	case t.Kind() == reflect.Struct:
		return validateLang(v, lang)
	case t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.Struct:
		p := reflect.ValueOf(v).Elem()
		if p.IsNil() {
			return errors.New("input is required")
		}
		return validateLang(p.Interface(), lang)
	}
	return nil
}
