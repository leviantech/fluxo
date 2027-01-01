// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"encoding"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type OpenAPISpec struct {
	OpenAPI    string              `json:"openapi"`
	Info       OpenAPIInfo         `json:"info"`
	Paths      map[string]PathItem `json:"paths"`
	Components Components          `json:"components"`
}

type OpenAPIInfo struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

type PathItem struct {
	POST   *Operation `json:"post,omitempty"`
	GET    *Operation `json:"get,omitempty"`
	PUT    *Operation `json:"put,omitempty"`
	DELETE *Operation `json:"delete,omitempty"`
	PATCH  *Operation `json:"patch,omitempty"`
}

type Operation struct {
	Summary     string              `json:"summary,omitempty"`
	Description string              `json:"description,omitempty"`
	Parameters  []Parameter         `json:"parameters,omitempty"`
	RequestBody *RequestBody        `json:"requestBody,omitempty"`
	Responses   map[string]Response `json:"responses"`
}

type RequestBody struct {
	Description string               `json:"description,omitempty"`
	Content     map[string]MediaType `json:"content"`
	Required    bool                 `json:"required,omitempty"`
}

type Response struct {
	Description string               `json:"description"`
	Content     map[string]MediaType `json:"content,omitempty"`
}

type MediaType struct {
	Schema Schema `json:"schema"`
}

type Schema struct {
	Ref         string            `json:"$ref,omitempty"`
	AllOf       []Schema          `json:"allOf,omitempty"`
	Type        string            `json:"type,omitempty"`
	Properties  map[string]Schema `json:"properties,omitempty"`
	Required    []string          `json:"required,omitempty"`
	Items       *Schema           `json:"items,omitempty"`
	Format      string            `json:"format,omitempty"`
	Description string            `json:"description,omitempty"`
	Example     interface{}       `json:"example,omitempty"`
}

type Components struct {
	Schemas map[string]Schema `json:"schemas,omitempty"`
}

type Parameter struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required"`
	Schema      Schema `json:"schema"`
}

type SwaggerGenerator struct {
	spec        OpenAPISpec
	pageTitle   string
	schemaNames map[reflect.Type]string // component name of each named struct
	openSlices  []reflect.Type          // slice types being described
}

type SwaggerOption func(*SwaggerGenerator)

func WithSwaggerDescription(desc string) SwaggerOption {
	return func(sg *SwaggerGenerator) {
		sg.spec.Info.Description = desc
	}
}

func WithSwaggerPageTitle(title string) SwaggerOption {
	return func(sg *SwaggerGenerator) {
		sg.pageTitle = title
	}
}

func NewSwaggerGenerator(title, version string, opts ...SwaggerOption) *SwaggerGenerator {
	sg := &SwaggerGenerator{
		spec: OpenAPISpec{
			OpenAPI: "3.0.0",
			Info: OpenAPIInfo{
				Title:       title,
				Version:     version,
				Description: "Auto-generated API documentation",
			},
			Paths: make(map[string]PathItem),
			Components: Components{
				Schemas: make(map[string]Schema),
			},
		},
		pageTitle:   title,
		schemaNames: make(map[reflect.Type]string),
	}

	for _, opt := range opts {
		if opt != nil {
			opt(sg)
		}
	}
	return sg
}

// Generate returns the OpenAPI spec as a map (for JSON serialization). It
// works on a copy of sg, so it is safe for concurrent use and always returns
// the same document for the same handlers.
func (sg *SwaggerGenerator) Generate(handlers map[string]handlerInfo) map[string]interface{} {
	doc := &SwaggerGenerator{spec: sg.spec, schemaNames: maps.Clone(sg.schemaNames)}
	doc.spec.Paths = maps.Clone(sg.spec.Paths)
	doc.spec.Components.Schemas = maps.Clone(sg.spec.Components.Schemas)

	// Sorted, because the order decides which of two same-named types keeps
	// the short component name.
	for _, key := range slices.Sorted(maps.Keys(handlers)) {
		info := handlers[key]
		doc.AddEndpoint(info.method, info.path, info.reqTypes, info.resType, info.contentType)
	}

	// Convert to map for JSON serialization
	result := make(map[string]interface{})
	data, _ := json.Marshal(doc.spec)
	json.Unmarshal(data, &result)
	return result
}

// generateParameters creates OpenAPI parameters for both query and path parameters
func (sg *SwaggerGenerator) generateParameters(requestType reflect.Type, path string) []Parameter {
	if requestType != nil && requestType.Kind() == reflect.Pointer {
		requestType = requestType.Elem()
	}
	if requestType == nil || requestType.Kind() != reflect.Struct {
		return nil
	}

	var parameters []Parameter

	// Extract path parameters from the path string (e.g., :id -> id)
	pathParams := extractPathParameters(path)

	for i := 0; i < requestType.NumField(); i++ {
		field := requestType.Field(i)

		// Check for path parameters (uri tags in gin)
		if uriTag := field.Tag.Get("uri"); uriTag != "" && uriTag != "-" {
			paramName := strings.Split(uriTag, ",")[0]
			if paramName == "" {
				continue
			}

			param := Parameter{
				Name:     paramName,
				In:       "path",
				Required: true, // Path parameters are always required
				Schema:   sg.generateBoundSchema(field),
			}

			parameters = append(parameters, param)
			continue
		}

		// Check for header parameters
		if headerTag := field.Tag.Get("header"); headerTag != "" && headerTag != "-" {
			paramName := strings.Split(headerTag, ",")[0]
			if paramName == "" {
				continue
			}

			param := Parameter{
				Name:     paramName,
				In:       "header",
				Required: false,
				Schema:   sg.generateBoundSchema(field),
			}

			// Check if field is required based on validation tags
			if validateTag := field.Tag.Get("validate"); validateTag != "" {
				if strings.Contains(validateTag, "required") {
					param.Required = true
				}
			}

			parameters = append(parameters, param)
			continue
		}

		// Check for query parameters (form tags in gin)
		if formTag := field.Tag.Get("form"); formTag != "" && formTag != "-" {
			paramName := strings.Split(formTag, ",")[0]
			if paramName == "" {
				continue
			}

			// Skip if this is also a path parameter
			if contains(pathParams, paramName) {
				continue
			}

			param := Parameter{
				Name:     paramName,
				In:       "query",
				Required: false, // Query params are typically optional
				Schema:   sg.generateBoundSchema(field),
			}

			// Check if field is required based on validation tags
			if validateTag := field.Tag.Get("validate"); validateTag != "" {
				if strings.Contains(validateTag, "required") {
					param.Required = true
				}
			}

			parameters = append(parameters, param)
		}
	}

	return parameters
}

// extractPathParameters extracts parameter names from path like /users/:id -> [id]
func extractPathParameters(path string) []string {
	var params []string
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if strings.HasPrefix(part, ":") {
			paramName := strings.TrimPrefix(part, ":")
			params = append(params, paramName)
		}
	}
	return params
}

// contains checks if a string slice contains a specific string
func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

func (sg *SwaggerGenerator) AddEndpoint(method, path string, requestTypes []reflect.Type, responseType reflect.Type, contentType string) {
	var success Response
	if responseType == sseResponseType {
		success = Response{
			Description: "Event stream",
			Content: map[string]MediaType{
				"text/event-stream": {
					Schema: Schema{Type: "string"},
				},
			},
		}
	} else {
		success = Response{
			Description: "Success",
			Content: map[string]MediaType{
				"application/json": {
					Schema: sg.generateSchema(responseType),
				},
			},
		}
	}

	operation := &Operation{
		Summary: fmt.Sprintf("%s %s", method, path),
		Responses: map[string]Response{
			"200": success,
			"400": {
				Description: "Bad Request",
				Content: map[string]MediaType{
					"application/json": {
						Schema: Schema{
							Type: "object",
							Properties: map[string]Schema{
								"status":  {Type: "integer"},
								"message": {Type: "string"},
							},
						},
					},
				},
			},
		},
	}

	if len(requestTypes) > 0 {
		// All methods can have parameters (path or query)
		for _, rt := range requestTypes {
			operation.Parameters = append(operation.Parameters, sg.generateParameters(rt, path)...)
		}

		// Non-GET/HEAD methods can have a request body
		if method != "GET" && method != "HEAD" {
			operation.RequestBody = sg.generateRequestBody(requestTypes)
		}
	}

	pathItem, exists := sg.spec.Paths[path]
	if !exists {
		pathItem = PathItem{}
	}

	switch method {
	case "POST":
		pathItem.POST = operation
	case "GET":
		pathItem.GET = operation
	case "PUT":
		pathItem.PUT = operation
	case "DELETE":
		pathItem.DELETE = operation
	case "PATCH":
		pathItem.PATCH = operation
	}

	sg.spec.Paths[path] = pathItem
}

// generateRequestBody describes the body read by requestTypes, or returns nil
// when none of them reads it. Types reading the same content type are combined
// with allOf.
func (sg *SwaggerGenerator) generateRequestBody(requestTypes []reflect.Type) *RequestBody {
	content := make(map[string]MediaType)
	for _, rt := range requestTypes {
		if bodyUseOf(rt).none() {
			continue
		}
		for _, ct := range detectContentTypes(rt) {
			schema := sg.generateBodySchema(rt, ct)
			existing, exists := content[ct]
			switch {
			case !exists:
				content[ct] = MediaType{Schema: schema}
			case len(existing.Schema.AllOf) > 0:
				existing.Schema.AllOf = append(existing.Schema.AllOf, schema)
				content[ct] = existing
			default:
				content[ct] = MediaType{Schema: Schema{AllOf: []Schema{existing.Schema, schema}}}
			}
		}
	}
	if len(content) == 0 {
		return nil
	}
	return &RequestBody{Description: "Request body", Content: content, Required: true}
}

var (
	timeType            = reflect.TypeFor[time.Time]()
	jsonMarshalerType   = reflect.TypeFor[json.Marshaler]()
	textMarshalerType   = reflect.TypeFor[encoding.TextMarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
)

func isTime(t reflect.Type) bool {
	return t == timeType || t == reflect.PointerTo(timeType)
}

// generateSchema describes the JSON that encoding/json writes for t. A type
// with its own MarshalJSON may write anything.
func (sg *SwaggerGenerator) generateSchema(t reflect.Type) Schema {
	switch {
	case t == nil:
		return Schema{Type: "object"}
	case isTime(t):
		return Schema{Type: "string", Format: "date-time"}
	case t.Implements(jsonMarshalerType):
		return Schema{}
	case t.Implements(textMarshalerType):
		return Schema{Type: "string"}
	}
	return sg.describeType(t, sg.generateSchema)
}

// generateBodySchema describes the request type t as it is read from a body
// of content type ct. MarshalJSON alone, used for example to hide a password
// in logs, does not change that.
func (sg *SwaggerGenerator) generateBodySchema(t reflect.Type, ct string) Schema {
	if t == nil {
		return sg.generateSchema(t)
	}
	p := t
	if p.Kind() != reflect.Pointer {
		p = reflect.PointerTo(t)
	}
	if ct == "application/json" && (p.Implements(jsonUnmarshalerType) || p.Implements(textUnmarshalerType)) {
		return sg.generateSchema(p)
	}
	return sg.describeType(t, sg.generateSchema)
}

// generateBoundSchema describes a field that Gin fills from a parameter or a
// form. Gin parses times and otherwise goes by the kind of the field.
func (sg *SwaggerGenerator) generateBoundSchema(field reflect.StructField) Schema {
	var describe func(t reflect.Type) Schema
	describe = func(t reflect.Type) Schema {
		if !isTime(t) {
			return sg.describeType(t, describe)
		}
		if field.Tag.Get("time_format") != "" {
			return Schema{Type: "string"}
		}
		return Schema{Type: "string", Format: "date-time"}
	}
	return describe(field.Type)
}

// describeType describes t by its kind, using elem for the elements of a
// slice.
func (sg *SwaggerGenerator) describeType(t reflect.Type, elem func(reflect.Type) Schema) Schema {
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}

	if isFileHeader(t) {
		return Schema{Type: "string", Format: "binary"}
	}

	switch t.Kind() {
	case reflect.String:
		return Schema{Type: "string"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return Schema{Type: "integer", Format: "int64"}
	case reflect.Float32, reflect.Float64:
		return Schema{Type: "number", Format: "double"}
	case reflect.Bool:
		return Schema{Type: "boolean"}
	case reflect.Struct:
		return sg.generateStructSchema(t)
	case reflect.Slice:
		if slices.Contains(sg.openSlices, t) { // a slice of itself
			return Schema{Type: "array", Items: &Schema{}}
		}
		sg.openSlices = append(sg.openSlices, t)
		defer func() { sg.openSlices = sg.openSlices[:len(sg.openSlices)-1] }()
		it := t.Elem()
		if it.Kind() == reflect.Ptr {
			it = it.Elem()
		}
		if isFileHeader(it) {
			return Schema{Type: "array", Items: &Schema{Type: "string", Format: "binary"}}
		}
		if it.Kind() != reflect.Pointer {
			it = reflect.PointerTo(it) // an element is addressable, so its pointer methods count
		}
		itemSchema := elem(it)
		return Schema{Type: "array", Items: &itemSchema}
	default:
		return Schema{Type: "object"}
	}
}

func isFileHeader(t reflect.Type) bool {
	return t.PkgPath() == "mime/multipart" && t.Name() == "FileHeader"
}

// schemaNameDisallowed matches what a component name may not contain, such as
// the brackets in the name of a generic type.
var schemaNameDisallowed = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// newSchemaName returns an unused component name for t: its own name, then
// with its package, then with a number.
func (sg *SwaggerGenerator) newSchemaName(t reflect.Type) string {
	clean := func(s string) string {
		return strings.Trim(schemaNameDisallowed.ReplaceAllString(s, "_"), "_")
	}
	name := clean(t.Name())
	if name == "" { // no character allowed in a component name
		name = "Schema"
	}
	if _, taken := sg.spec.Components.Schemas[name]; !taken {
		return name
	}
	qualified := clean(path.Base(t.PkgPath()) + "." + t.Name())
	name = qualified
	for i := 2; ; i++ {
		if _, taken := sg.spec.Components.Schemas[name]; !taken {
			return name
		}
		name = fmt.Sprintf("%s_%d", qualified, i)
	}
}

// generateStructSchema adds the named struct t to the components, once, and
// returns a reference to it. An anonymous struct is described in place.
func (sg *SwaggerGenerator) generateStructSchema(t reflect.Type) Schema {
	if t.Name() == "" {
		return sg.describeStruct(t)
	}
	name, ok := sg.schemaNames[t]
	if !ok {
		name = sg.newSchemaName(t)
		// Registered before its fields are described: they may refer to t.
		sg.schemaNames[t] = name
		sg.spec.Components.Schemas[name] = Schema{}
		sg.spec.Components.Schemas[name] = sg.describeStruct(t)
	}
	return Schema{Ref: "#/components/schemas/" + name}
}

func (sg *SwaggerGenerator) describeStruct(t reflect.Type) Schema {
	schema := Schema{
		Type:       "object",
		Properties: make(map[string]Schema),
		Required:   []string{},
	}

	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)

		// Try to get field name from json tag first, then form tag
		fieldName := ""
		bound := false
		jsonTag := field.Tag.Get("json")
		formTag := field.Tag.Get("form")

		if jsonTag != "" && jsonTag != "-" {
			fieldName = strings.Split(jsonTag, ",")[0]
		} else if formTag != "" && formTag != "-" {
			fieldName = strings.Split(formTag, ",")[0]
			bound = true
		}

		if fieldName == "" {
			continue
		}

		var fieldSchema Schema
		if bound {
			fieldSchema = sg.generateBoundSchema(field)
		} else {
			fieldSchema = sg.generateSchema(field.Type)
		}

		// Add validation info
		if validateTag := field.Tag.Get("validate"); validateTag != "" {
			if fieldSchema.Ref != "" {
				// OpenAPI 3.0 ignores anything next to a $ref.
				fieldSchema = Schema{AllOf: []Schema{fieldSchema}}
			}
			fieldSchema.Description = "Validation: " + validateTag

			// Parse basic validation rules
			if strings.Contains(validateTag, "email") {
				fieldSchema.Format = "email"
			}
			if strings.Contains(validateTag, "required") {
				schema.Required = append(schema.Required, fieldName)
			}
		}

		schema.Properties[fieldName] = fieldSchema
	}

	return schema
}

func (sg *SwaggerGenerator) GetSpec() OpenAPISpec {
	return sg.spec
}

func (sg *SwaggerGenerator) GetJSON() ([]byte, error) {
	return json.MarshalIndent(sg.spec, "", "  ")
}

// serveSwaggerUI serves the Swagger UI using gin
func (sg *SwaggerGenerator) UIHandler() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ctx.Header("Content-Type", "text/html")
		title := sg.pageTitle
		if title == "" {
			title = sg.spec.Info.Title
		}
		ctx.String(http.StatusOK, fmt.Sprintf(swaggerUITemplate, title, "/openapi.json"))
	}
}

const swaggerUITemplate = `
<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <title>%s</title>
    <link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5.9.0/swagger-ui.css">
    <style>
        html { box-sizing: border-box; overflow: -moz-scrollbars-vertical; overflow-y: scroll; }
        *, *:before, *:after { box-sizing: inherit; }
        body { margin: 0; background: #fafafa; }
    </style>
</head>
<body>
    <div id="swagger-ui"></div>
    <script src="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5.9.0/swagger-ui-bundle.js"></script>
    <script src="https://cdn.jsdelivr.net/npm/swagger-ui-dist@5.9.0/swagger-ui-standalone-preset.js"></script>
    <script>
        window.onload = function() {
            window.ui = SwaggerUIBundle({
                url: "%s",
                dom_id: '#swagger-ui',
                deepLinking: true,
                presets: [
                    SwaggerUIBundle.presets.apis,
                    SwaggerUIStandalonePreset
                ],
                plugins: [
                    SwaggerUIBundle.plugins.DownloadUrl
                ],
                layout: "StandaloneLayout"
            });
        };
    </script>
</body>
</html>
`
