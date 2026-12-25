// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/gin-gonic/gin/binding"
)

// Gin fills a field without a tag from a parameter named like the Go field,
// so a client could set fields the type never offered. The code here walks the
// request type itself and gives Gin only the fields that carry the tag.

// boundField is a field of a request type that takes a value from one source
// (the form, uri or header tag), or leads to nested fields that do.
type boundField struct {
	index      int
	key        string       // parameter name; empty when the field has no tag
	hasDefault bool         // the tag has a default= option
	holder     reflect.Type // struct with only this field, handed to Gin
	children   []boundField
}

type boundFieldsKey struct {
	t   reflect.Type
	tag string
}

var boundFieldsCache sync.Map // boundFieldsKey -> []boundField

// boundFields returns the fields of struct type t that tag binds.
func boundFields(t reflect.Type, tag string) []boundField {
	key := boundFieldsKey{t, tag}
	if v, ok := boundFieldsCache.Load(key); ok {
		return v.([]boundField)
	}
	fields := findBoundFields(t, tag, nil)
	boundFieldsCache.Store(key, fields)
	return fields
}

// findBoundFields does the walk. parents are the enclosing struct types; a
// type nested in itself is not entered again.
func findBoundFields(t reflect.Type, tag string, parents []reflect.Type) []boundField {
	if slices.Contains(parents, t) {
		return nil
	}
	parents = append(slices.Clone(parents), t)

	var fields []boundField
	for i := range t.NumField() {
		sf := t.Field(i)
		tagValue := sf.Tag.Get(tag)
		if tagValue == "-" {
			continue
		}
		elem := sf.Type
		for elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		embedded := sf.Anonymous && elem.Kind() == reflect.Struct
		if !sf.IsExported() && (!embedded || sf.Type.Kind() == reflect.Pointer) {
			continue
		}

		f := boundField{index: i}
		if tagValue != "" && !embedded {
			name, options, _ := strings.Cut(tagValue, ",")
			if name == "" {
				name = sf.Name
			}
			f.key = name
			for option := range strings.SplitSeq(options, ",") {
				if strings.HasPrefix(option, "default=") {
					f.hasDefault = true
				}
			}
			f.holder = reflect.StructOf([]reflect.StructField{{Name: sf.Name, Type: sf.Type, Tag: sf.Tag}})
		}
		if elem.Kind() == reflect.Struct {
			f.children = findBoundFields(elem, tag, parents)
		}
		if f.key != "" || len(f.children) > 0 {
			fields = append(fields, f)
		}
	}
	return fields
}

// bindFields fills fields of the struct v from values and, for a multipart
// form, files. It reports whether any field was set.
func bindFields(v reflect.Value, fields []boundField, tag string, values map[string][]string, files map[string][]*multipart.FileHeader) (bool, error) {
	anySet := false
	for _, f := range fields {
		set, err := bindField(v.Field(f.index), f, tag, values, files)
		if err != nil {
			return anySet, err
		}
		anySet = anySet || set
	}
	return anySet, nil
}

func bindField(v reflect.Value, f boundField, tag string, values map[string][]string, files map[string][]*multipart.FileHeader) (bool, error) {
	if f.key != "" {
		lookup := f.key
		if tag == "header" {
			lookup = textproto.CanonicalMIMEHeaderKey(lookup)
		}
		vals, hasValue := values[lookup]
		if fhs := files[f.key]; len(fhs) > 0 {
			return true, bindFiles(v, f.key, fhs)
		}
		if hasValue || f.hasDefault {
			one := map[string][]string{}
			if hasValue {
				one[f.key] = vals
			}
			holder := reflect.New(f.holder)
			holder.Elem().Field(0).Set(v)
			if err := binding.MapFormWithTag(holder.Interface(), one, tag); err != nil {
				return false, err
			}
			v.Set(holder.Elem().Field(0))
			return true, nil
		}
	}

	if len(f.children) == 0 {
		return false, nil
	}
	if v.Kind() != reflect.Pointer {
		return bindFields(v, f.children, tag, values, files)
	}
	nested := boundField{children: f.children}
	if !v.IsNil() {
		return bindField(v.Elem(), nested, tag, values, files)
	}
	p := reflect.New(v.Type().Elem())
	set, err := bindField(p.Elem(), nested, tag, values, files)
	if err == nil && set {
		v.Set(p)
	}
	return set, err
}

// bindFiles sets v, a file field, through Gin's multipart binding.
func bindFiles(v reflect.Value, key string, files []*multipart.FileHeader) error {
	holder := reflect.New(reflect.StructOf([]reflect.StructField{{
		Name: "File", Type: v.Type(), Tag: reflect.StructTag(fmt.Sprintf("form:%q", key)),
	}}))
	req := &http.Request{
		Form:          url.Values{}, // set, so Gin does not parse a body
		MultipartForm: &multipart.Form{File: map[string][]*multipart.FileHeader{key: files}},
	}
	if err := binding.FormMultipart.Bind(req, holder.Interface()); err != nil {
		return err
	}
	v.Set(holder.Elem().Field(0))
	return nil
}

// bodyUse tells what a request type takes from the request body.
type bodyUse struct {
	json bool // has fields for a JSON body
	form bool // has fields with a form tag, which a query string fills too
	file bool // has file fields with a form tag

	required bool // WithStrictJSON demands a body
}

func (u bodyUse) none() bool { return !u.json && !u.form }

var jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()

// bodyUseOf inspects t, a struct, a pointer to one, or any other type. Other
// types are read from a JSON body, which an interface type such as any does
// not require: handlers use it for "no request".
func bodyUseOf(t reflect.Type) bodyUse {
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return bodyUse{json: true, required: t != nil && t.Kind() != reflect.Interface}
	}
	hasJSON := hasJSONFields(t, nil)
	formFields := boundFields(t, "form")
	return bodyUse{json: hasJSON, form: len(formFields) > 0, file: hasFileFields(formFields), required: hasJSON}
}

func hasFileFields(fields []boundField) bool {
	for _, f := range fields {
		if f.key != "" {
			t := f.holder.Field(0).Type
			if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
				t = t.Elem()
			}
			if t.Kind() == reflect.Pointer {
				t = t.Elem()
			}
			if isFileHeader(t) {
				return true
			}
		}
		if hasFileFields(f.children) {
			return true
		}
	}
	return false
}

func hasBoundFields(t reflect.Type) bool {
	return len(boundFields(t, "form"))+len(boundFields(t, "uri"))+len(boundFields(t, "header")) > 0
}

// hasJSONFields reports whether struct type t has a field meant for a JSON
// body: one with a json tag, or without any binding tag.
func hasJSONFields(t reflect.Type, parents []reflect.Type) bool {
	if reflect.PointerTo(t).Implements(jsonUnmarshalerType) {
		return true
	}
	if slices.Contains(parents, t) {
		return false
	}
	parents = append(slices.Clone(parents), t)
	for i := range t.NumField() {
		sf := t.Field(i)
		tag := sf.Tag.Get("json")
		elem := sf.Type
		if elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		switch {
		case tag == "-":
		case tag == "" && sf.Anonymous && elem.Kind() == reflect.Struct:
			if hasJSONFields(elem, parents) {
				return true
			}
		case !sf.IsExported():
		case tag != "":
			return true
		case sf.Tag.Get("form") != "" || sf.Tag.Get("uri") != "" || sf.Tag.Get("header") != "":
		case elem.Kind() == reflect.Struct && hasBoundFields(elem):
			// A group of parameters, unless some of its fields are for JSON.
			if hasJSONFields(elem, parents) {
				return true
			}
		default:
			return true
		}
	}
	return false
}
