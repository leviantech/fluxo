// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"reflect"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/gin-gonic/gin/codec/json"
)

// bindRequest binds the request body (by content type, for non-GET/HEAD
// requests with a payload), then query, path and header parameters, and
// validates the result with validateValue in the Accept-Language language.
// A returned error is a *BindError. strict applies the checks of
// WithStrictJSON.
//
// When Req is a pointer to a struct, binding goes into a freshly allocated
// struct, so an empty request or a JSON null body leaves a zero struct to
// validate rather than a nil pointer. When Req is neither a struct nor a
// pointer to a struct (a map, a slice, a primitive), only the body is bound:
// query, path and header parameters have no fields to go into.
func bindRequest[Req any](ctx *gin.Context, strict bool) (Req, error) {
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

	if ctx.Request.Method != http.MethodGet && ctx.Request.Method != http.MethodHead {
		if err := bindBody(ctx, target, t, strict); err != nil {
			return req, err
		}
	}

	if isStruct {
		params := make(map[string][]string, len(ctx.Params))
		for _, p := range ctx.Params {
			params[p.Key] = []string{p.Value}
		}
		for _, from := range []struct {
			source BindSource
			tag    string
			values map[string][]string
		}{
			{BindQuery, "form", ctx.Request.URL.Query()},
			{BindPath, "uri", params},
			{BindHeader, "header", ctx.Request.Header},
		} {
			if err := bindStruct(target, from.tag, from.values, nil); err != nil {
				return req, newBindError(from.source, err)
			}
		}
	}

	if err := validateValue(&req, ctx.GetHeader("Accept-Language")); err != nil {
		return req, newBindError(BindValidation, err)
	}

	return req, nil
}

// bindBody binds the request body into target, a pointer. t is the request
// type. A struct type that takes nothing from the body leaves it unread, and
// only a struct with form tags takes a form.
func bindBody(ctx *gin.Context, target any, t reflect.Type, strict bool) error {
	use := bodyUseOf(t)
	if use.none() {
		return nil
	}
	if ctx.Request.ContentLength == 0 {
		return checkMissingBody(use, strict)
	}

	contentType := ctx.ContentType()
	source := BindJSON
	switch contentType {
	case gin.MIMEPOSTForm:
		source = BindForm
	case gin.MIMEMultipartPOSTForm:
		source = BindMultipart
	}
	if err := bodyLimitError(ctx); err != nil {
		return newBindError(source, err)
	}
	if source == BindJSON {
		return bindJSONBody(ctx, target, use, strict)
	}

	if !use.form {
		if t.Kind() == reflect.Interface {
			return nil // "no request": the handler may read the form itself
		}
		return &BindError{
			Status: http.StatusUnsupportedMediaType,
			Source: BindContentType,
			Err:    fmt.Errorf("Content-Type %s is not supported here, send JSON", contentType),
		}
	}
	if source == BindMultipart {
		if err := ctx.Request.ParseMultipartForm(multipartMemory); err != nil {
			return newBindError(source, err)
		}
		form := ctx.Request.MultipartForm
		if err := bindStruct(target, "form", form.Value, form.File); err != nil {
			return newBindError(source, err)
		}
		return nil
	}
	// Form holds the query too, so that binding tags are checked on both.
	if err := ctx.Request.ParseForm(); err != nil {
		return newBindError(source, err)
	}
	if err := bindStruct(target, "form", ctx.Request.Form, nil); err != nil {
		return newBindError(source, err)
	}
	return nil
}

// multipartMemory is how much of a multipart form is kept in memory, the rest
// going to temporary files; it is Gin's own value.
const multipartMemory = 32 << 20

func checkMissingBody(use bodyUse, strict bool) error {
	if strict && use.required {
		return newBindError(BindJSON, errors.New("request body is empty"))
	}
	return nil
}

// bindJSONBody decodes the body, which must hold exactly one JSON value. The
// bytes are kept under Gin's key so that several handlers can read them.
func bindJSONBody(ctx *gin.Context, target any, use bodyUse, strict bool) error {
	var body []byte
	if v, ok := ctx.Get(gin.BodyBytesKey); ok {
		body, _ = v.([]byte)
	}
	if body == nil {
		var err error
		if body, err = io.ReadAll(ctx.Request.Body); err != nil {
			return newBindError(BindJSON, err)
		}
		ctx.Set(gin.BodyBytesKey, body)
	}
	if len(body) == 0 {
		return checkMissingBody(use, strict)
	}

	dec := json.API.NewDecoder(bytes.NewReader(body))
	if binding.EnableDecoderUseNumber {
		dec.UseNumber()
	}
	if strict || binding.EnableDecoderDisallowUnknownFields {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(target); err != nil {
		return newBindError(BindJSON, err)
	}
	var rest any
	if err := dec.Decode(&rest); !errors.Is(err, io.EOF) {
		return newBindError(BindJSON, errors.New("unexpected data after the JSON value"))
	}
	if err := checkBindingTags(target); err != nil {
		return newBindError(BindJSON, err)
	}
	return nil
}

// bindStruct fills the fields of the struct target points to that carry tag.
func bindStruct(target any, tag string, values map[string][]string, files map[string][]*multipart.FileHeader) error {
	v := reflect.ValueOf(target).Elem()
	if _, err := bindFields(v, boundFields(v.Type(), tag), tag, values, files); err != nil {
		return err
	}
	return checkBindingTags(target)
}

// checkBindingTags validates Gin's own `binding` tags, as Gin does after each
// binding step.
func checkBindingTags(target any) error {
	if binding.Validator == nil {
		return nil
	}
	// The validator panics on a pointer to a nil pointer, such as a *[]T
	// request type left nil by a JSON null.
	if v := reflect.ValueOf(target).Elem(); v.Kind() == reflect.Pointer && v.IsNil() {
		return nil
	}
	return binding.Validator.ValidateStruct(target)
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
