package fluxo

import (
    "context"
    "encoding/json"
    "fmt"
    "net/http"
    "net/http/httptest"
    "net/netip"
    "reflect"
    "strings"
    "testing"
    "time"
    mimeMultipart "mime/multipart"

    "github.com/gin-gonic/gin"
)

func TestSwagger_Title_Description_UI(t *testing.T) {
    gin.SetMode(gin.TestMode)
    app := New().WithSwagger("Docs Title", "1.0.0", WithSwaggerDescription("Desc"), WithSwaggerPageTitle("Page Title"))
    app.POST("/users", Handle(func(ctx *Context, req struct{ Name string `json:"name"` }) (struct{ OK bool `json:"ok"` }, error) { return struct{ OK bool `json:"ok"` }{true}, nil }))

    w := httptest.NewRecorder()
    r := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
    app.ServeHTTP(w, r)
    if w.Code != http.StatusOK { t.Fatalf("status=%d", w.Code) }
    var m map[string]interface{}
    _ = json.Unmarshal(w.Body.Bytes(), &m)
    info := m["info"].(map[string]interface{})
    if info["title"].(string) != "Docs Title" { t.Fatalf("title") }
    if info["description"].(string) != "Desc" { t.Fatalf("desc") }

    w2 := httptest.NewRecorder()
    r2 := httptest.NewRequest(http.MethodGet, "/docs", nil)
    app.ServeHTTP(w2, r2)
    if w2.Code != http.StatusOK { t.Fatalf("status=%d", w2.Code) }
    if !strings.Contains(w2.Body.String(), "<title>Page Title</title>") { t.Fatalf("ui title") }
}

func TestSwagger_ContentTypes_Parameters(t *testing.T) {
    sg := NewSwaggerGenerator("t", "v")
    type S struct {
        A string `json:"a"`
        B string `form:"b"`
        F *mimeMultipart.FileHeader `form:"file"`
    }
    cts := detectContentTypes(reflect.TypeOf(S{}))
    // Must contain multipart/form-data
    found := false
    for _, ct := range cts { if ct == "multipart/form-data" { found = true; break } }
    if !found { t.Fatalf("missing multipart") }

    type P struct {
        ID string `uri:"id"`
        Q  int    `form:"q"`
    }
    params := sg.generateParameters(reflect.TypeOf(P{}), "/items/:id")
    if len(params) == 0 { t.Fatalf("no params") }
}

// resolve follows a $ref into sg's components.
func resolve(sg *SwaggerGenerator, s Schema) Schema {
	if s.Ref == "" {
		return s
	}
	return sg.spec.Components.Schemas[strings.TrimPrefix(s.Ref, "#/components/schemas/")]
}

func TestSwagger_NestedSlice(t *testing.T) {
	sg := NewSwaggerGenerator("t", "v")
	type Item struct {
		Name string `json:"name"`
	}
	type Res struct {
		Items []Item `json:"items"`
	}
	
	schema := resolve(sg, sg.generateSchema(reflect.TypeOf(Res{})))
	itemsSchema := schema.Properties["items"]
	if itemsSchema.Type != "array" {
		t.Fatalf("expected array, got %s", itemsSchema.Type)
	}
	
	if itemsSchema.Items == nil {
		t.Fatalf("expected items schema to be non-nil")
	}
	
	if item := resolve(sg, *itemsSchema.Items); item.Type != "object" || len(item.Properties) == 0 {
		t.Errorf("nested slice items have no properties, probably just generic object")
	}
}

func TestSwagger_GetSpec_GetJSON(t *testing.T) {
	sg := NewSwaggerGenerator("Test", "1.0")
	spec := sg.GetSpec()
	if spec.Info.Title != "Test" {
		t.Fatalf("expected Test, got %s", spec.Info.Title)
	}

	jsonBytes, err := sg.GetJSON()
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if len(jsonBytes) == 0 {
		t.Fatalf("expected non-empty JSON")
	}
}

func TestSwagger_SchemaTypes(t *testing.T) {
	sg := NewSwaggerGenerator("Test", "1.0")
	type AllTypes struct {
		Int     int     `json:"int"`
		Float   float64 `json:"float"`
		Bool    bool    `json:"bool"`
		Pointer *string `json:"pointer"`
	}

	schema := resolve(sg, sg.generateSchema(reflect.TypeOf(AllTypes{})))
	if schema.Properties["int"].Type != "integer" {
		t.Errorf("expected integer, got %s", schema.Properties["int"].Type)
	}
	if schema.Properties["float"].Type != "number" {
		t.Errorf("expected number, got %s", schema.Properties["float"].Type)
	}
	if schema.Properties["bool"].Type != "boolean" {
		t.Errorf("expected boolean, got %s", schema.Properties["bool"].Type)
	}
	if schema.Properties["pointer"].Type != "string" {
		t.Errorf("expected string for pointer, got %s", schema.Properties["pointer"].Type)
	}
}

func TestSwagger_UI_Handler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	
	t.Run("With_PageTitle", func(t *testing.T) {
		app := New().WithSwagger("Test", "1.0.0", WithSwaggerPageTitle("Custom Title"))
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/docs", nil)
		app.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("expected 200, got %d", w.Code)
		}
	})

	t.Run("Without_PageTitle", func(t *testing.T) {
		sg := NewSwaggerGenerator("Test", "1.0.0")
		// Manually trigger UIHandler
		handler := sg.UIHandler()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		handler(c)
		if w.Code != http.StatusOK {
			t.Errorf("expected 200, got %d", w.Code)
		}
	})
}

func TestSwagger_Internal_Helpers(t *testing.T) {
	t.Run("contains", func(t *testing.T) {
		if !contains([]string{"a", "b"}, "a") {
			t.Error("expected true")
		}
		if contains([]string{"a", "b"}, "c") {
			t.Error("expected false")
		}
	})
}

func TestSwagger_Schema_EdgeCases(t *testing.T) {
	sg := NewSwaggerGenerator("Test", "1.0.0")

	t.Run("Recursive_Schema", func(t *testing.T) {
		type Node struct {
			Name string `json:"name"`
			Next *Node  `json:"next"`
		}
		schema := resolve(sg, sg.generateSchema(reflect.TypeOf(Node{})))
		if schema.Type != "object" {
			t.Errorf("expected object, got %s", schema.Type)
		}
	})

	t.Run("Primitive_Types", func(t *testing.T) {
		types := []reflect.Type{
			reflect.TypeOf(""),
			reflect.TypeOf(1),
			reflect.TypeOf(1.1),
			reflect.TypeOf(true),
		}
		for _, rt := range types {
			schema := sg.generateSchema(rt)
			if schema.Type == "" {
				t.Errorf("expected type for %v", rt)
			}
		}
	})

	t.Run("Comprehensive_Struct", func(t *testing.T) {
		type ComplexReq struct {
			ID      int    `uri:"id" validate:"required"`
			Search  string `form:"q"`
			Token   string `header:"X-Token" validate:"required"`
			Data    struct {
				Value string `json:"value"`
			} `json:"data"`
			Tags    []string `json:"tags"`
			Active  bool     `json:"active"`
			Price   float64  `json:"price"`
		}
		sg.AddEndpoint("POST", "/test/:id", []reflect.Type{reflect.TypeOf(ComplexReq{})}, nil, "application/json")
		spec := sg.GetSpec()
		if _, ok := spec.Paths["/test/:id"]; !ok {
			t.Error("expected /test/:id in spec")
		}
	})

	t.Run("Non_Struct_Types", func(t *testing.T) {
		sg := NewSwaggerGenerator("Test", "1.0.0")
		cts := detectContentTypes(reflect.TypeOf(""))
		if len(cts) != 1 || cts[0] != "application/json" {
			t.Errorf("expected [application/json] for string, got %v", cts)
		}
		
		params := sg.generateParameters(reflect.TypeOf(1), "/test")
		if len(params) != 0 {
			t.Errorf("expected 0 params for int, got %d", len(params))
		}
	})

	t.Run("Empty_Tags", func(t *testing.T) {
		sg := NewSwaggerGenerator("Test", "1.0.0")
		type EmptyTags struct {
			ID    string `uri:",required"`
			Token string `header:",required"`
			Name  string `form:",required"`
			Query string `form:""`
		}
		params := sg.generateParameters(reflect.TypeOf(EmptyTags{}), "/test/:id")
		// None of these should be added because the names are empty
		if len(params) != 0 {
			t.Errorf("expected 0 params, got %d", len(params))
		}
	})

	t.Run("File_Upload_Schema", func(t *testing.T) {
		sg := NewSwaggerGenerator("Test", "1.0.0")
		type FileReq struct {
			Single *mimeMultipart.FileHeader   `form:"single"`
			Multi  []*mimeMultipart.FileHeader `form:"multi"`
		}
		schema := resolve(sg, sg.generateSchema(reflect.TypeOf(FileReq{})))
		if schema.Properties["single"].Type != "string" || schema.Properties["single"].Format != "binary" {
			t.Errorf("expected binary string for single, got %s:%s", schema.Properties["single"].Type, schema.Properties["single"].Format)
		}
		if schema.Properties["multi"].Type != "array" || schema.Properties["multi"].Items.Type != "string" || schema.Properties["multi"].Items.Format != "binary" {
			t.Errorf("expected array of binary strings for multi")
		}
	})

	t.Run("Validation_Tags_Format", func(t *testing.T) {
		sg := NewSwaggerGenerator("Test", "1.0.0")
		type ValidatedReq struct {
			Email string `json:"email" validate:"required,email"`
			Age   int    `json:"age" validate:"required"`
		}
		schema := resolve(sg, sg.generateSchema(reflect.TypeOf(ValidatedReq{})))
		if schema.Properties["email"].Format != "email" {
			t.Errorf("expected email format, got %s", schema.Properties["email"].Format)
		}
		foundEmail := false
		foundAge := false
		for _, req := range schema.Required {
			if req == "email" { foundEmail = true }
			if req == "age" { foundAge = true }
		}
		if !foundEmail || !foundAge {
			t.Errorf("expected email and age in required list, got %v", schema.Required)
		}
	})

	t.Run("Duplicate_Param_Source", func(t *testing.T) {
		sg := NewSwaggerGenerator("Test", "1.0.0")
		type DupReq struct {
			ID string `uri:"id" form:"id"`
		}
		params := sg.generateParameters(reflect.TypeOf(DupReq{}), "/test/:id")
		// Should only be in path, not in form
		if len(params) != 1 {
			t.Errorf("expected 1 param, got %d", len(params))
		}
		if params[0].In != "path" {
			t.Errorf("expected path param, got %s", params[0].In)
		}
	})
}

// fetchOpenAPISpec serves /openapi.json from app and decodes it.
func fetchOpenAPISpec(t *testing.T, app *App) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	app.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var spec map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil {
		t.Fatalf("spec is not JSON: %v", err)
	}
	return spec
}

// dig walks nested map[string]any values along keys and returns nil when a
// key is missing or a value on the way is not a map.
func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

type sseQ struct {
	Topic string `form:"topic" validate:"required"`
}
type sseHdr struct {
	Token string `header:"X-Token"`
}

func TestSwagger_SSERouteIsAnEventStream(t *testing.T) {
	app := New().WithSwagger("t", "1")
	app.GET("/events", HandleSSE(func(*Context, sseQ, *SSEStream) error { return nil }))
	spec := fetchOpenAPISpec(t, app)
	content, _ := dig(spec, "paths", "/events", "get", "responses", "200", "content").(map[string]any)
	if _, ok := content["text/event-stream"]; !ok || len(content) != 1 {
		t.Fatalf("200 content: %v", content)
	}
	if !strings.Contains(fmt.Sprint(dig(spec, "paths", "/events", "get", "parameters")), "topic") {
		t.Fatal("query parameter topic missing")
	}
}

// A typed Middleware before HandleSSE contributes its parameters without
// turning the route's 200 response back into JSON.
func TestSwagger_SSERouteWithTypedMiddleware(t *testing.T) {
	app := New().WithSwagger("t", "1")
	app.GET("/events",
		Middleware(func(*Context, sseHdr) error { return nil }),
		HandleSSE(func(*Context, sseQ, *SSEStream) error { return nil }))
	spec := fetchOpenAPISpec(t, app)
	params := fmt.Sprint(dig(spec, "paths", "/events", "get", "parameters"))
	if !strings.Contains(params, "X-Token") || !strings.Contains(params, "topic") {
		t.Fatalf("parameters: %s", params)
	}
	content, _ := dig(spec, "paths", "/events", "get", "responses", "200", "content").(map[string]any)
	if _, ok := content["text/event-stream"]; !ok {
		t.Fatalf("200 content: %v", content)
	}
}

func TestSwagger_JSONRouteStaysJSON(t *testing.T) {
	type itemRes struct {
		ID string `json:"id"`
	}
	app := New().WithSwagger("t", "1")
	app.GET("/events", HandleSSE(func(*Context, sseQ, *SSEStream) error { return nil }))
	app.GET("/items", Handle(func(*Context, sseQ) (itemRes, error) { return itemRes{}, nil }))
	spec := fetchOpenAPISpec(t, app)

	content, _ := dig(spec, "paths", "/items", "get", "responses", "200", "content").(map[string]any)
	if _, ok := content["application/json"]; !ok {
		t.Fatalf("JSON route 200 content lacks application/json: %v", content)
	}
	if _, ok := content["text/event-stream"]; ok {
		t.Fatalf("JSON route 200 content has text/event-stream: %v", content)
	}
	if got := dig(content, "application/json", "schema", "$ref"); got != "#/components/schemas/itemRes" {
		t.Fatalf("JSON route 200 schema $ref = %v", got)
	}
	if got := dig(spec, "components", "schemas", "itemRes", "properties", "id", "type"); got != "string" {
		t.Fatalf("JSON route 200 schema id type = %v, want string", got)
	}

	sse, _ := dig(spec, "paths", "/events", "get", "responses", "200", "content").(map[string]any)
	if _, ok := sse["text/event-stream"]; !ok {
		t.Fatalf("SSE route in the same app lost text/event-stream: %v", sse)
	}
}

// The SSE marker type must not leak into components.schemas, and the event
// stream response carries its own description and a string schema.
func TestSwagger_SSERouteResponseShape(t *testing.T) {
	app := New().WithSwagger("t", "1")
	app.GET("/events", HandleSSE(func(*Context, sseQ, *SSEStream) error { return nil }))
	spec := fetchOpenAPISpec(t, app)

	schemas, _ := dig(spec, "components", "schemas").(map[string]any)
	if _, ok := schemas["sseResponse"]; ok {
		t.Fatalf("components.schemas has sseResponse: %v", schemas)
	}
	if got := dig(spec, "paths", "/events", "get", "responses", "200", "description"); got != "Event stream" {
		t.Fatalf("200 description = %v, want Event stream", got)
	}
	if got := dig(spec, "paths", "/events", "get", "responses", "200", "content", "text/event-stream", "schema", "type"); got != "string" {
		t.Fatalf("200 text/event-stream schema type = %v, want string", got)
	}
}

type boxA struct {
	A string `json:"a"`
}
type boxB struct {
	B int `json:"b"`
}
type boxQ struct {
	Q string `header:"X-Q"`
}
type boxR struct {
	R string `header:"X-R"`
}

// Instantiations with types of the same shape share their code, so the code
// address does not tell their handlers apart.
func TestSwagger_HandlersInVariables(t *testing.T) {
	type okA struct {
		X string `json:"x"`
	}
	type okB struct {
		X string `json:"x"`
	}
	app := New().WithSwagger("t", "1")
	h1 := Handle(func(*Context, *boxA) (okA, error) { return okA{}, nil })
	h2 := Handle(func(*Context, *boxB) (okB, error) { return okB{}, nil })
	s1 := Serve(Define("s1", "d", func(context.Context, *boxA) (okA, error) { return okA{}, nil }))
	s2 := Serve(Define("s2", "d", func(context.Context, *boxB) (okB, error) { return okB{}, nil }))
	m1 := Middleware(func(*Context, *boxQ) error { return nil })
	m2 := Middleware(func(*Context, *boxR) error { return nil })
	e1 := HandleSSE(func(*Context, *boxQ, *SSEStream) error { return nil })
	e2 := HandleSSE(func(*Context, *boxR, *SSEStream) error { return nil })
	app.POST("/h1", m1, h1)
	app.POST("/h2", m2, h2)
	app.POST("/s1", s1)
	app.POST("/s2", s2)
	app.GET("/e1", e1)
	app.GET("/e2", e2)

	spec := fetchOpenAPISpec(t, app)
	for path, want := range map[string]string{"/h1": "boxA okA X-Q", "/s1": "boxA okA", "/h2": "boxB okB X-R", "/s2": "boxB okB"} {
		op := dig(spec, "paths", path, "post")
		got := []string{}
		for _, v := range []any{dig(op, "requestBody", "content"), dig(op, "responses", "200", "content")} {
			ref, _ := dig(v, "application/json", "schema", "$ref").(string)
			got = append(got, strings.TrimPrefix(ref, "#/components/schemas/"))
		}
		got = append(got, paramNames(op)...)
		if strings.Join(got, " ") != want {
			t.Errorf("%s: got %v, want %s", path, got, want)
		}
	}
	for path, want := range map[string]string{"/e1": "X-Q", "/e2": "X-R"} {
		if got := strings.Join(paramNames(dig(spec, "paths", path, "get")), " "); got != want {
			t.Errorf("%s: got %s, want %s", path, got, want)
		}
	}
}

// paramNames lists the parameters of an operation in their order.
func paramNames(op any) []string {
	params, _ := dig(op, "parameters").([]any)
	names := []string{}
	for _, p := range params {
		name, _ := dig(p, "name").(string)
		names = append(names, name)
	}
	return names
}

// operations lists the documented operations with their parameters, and for
// each body the schema it refers to.
func operations(spec map[string]any) map[string]string {
	out := map[string]string{}
	paths, _ := spec["paths"].(map[string]any)
	for path, item := range paths {
		for method, op := range item.(map[string]any) {
			parts := paramNames(op)
			parts = append(parts, refs(dig(op, "requestBody"))...)
			parts = append(parts, refs(dig(op, "responses"))...)
			out[method+" "+path] = strings.ReplaceAll(strings.Join(parts, " "), "#/components/schemas/", "")
		}
	}
	return out
}

func TestSwagger_Groups(t *testing.T) {
	type getIn struct {
		ID string `uri:"id"`
	}
	type item struct {
		Name string `json:"name"`
	}
	get := func() gin.HandlerFunc {
		return Handle(func(*Context, getIn) (item, error) { return item{}, nil })
	}
	header := Middleware(func(*Context, boxQ) error { return nil })
	inner := Middleware(func(*Context, *boxR) error { return nil })
	ran := 0
	plain := func(*gin.Context) { ran++ }

	app := New()
	before := app.Group("/before")
	before.GET("/:id", get())
	app.WithSwagger("t", "1")
	app.Use(plain, Middleware(func(*Context, sseHdr) error { return nil }))

	app.GET("/app/:id", header, get())
	v1 := app.Group("/v1", header)
	v1.Use(plain)
	v1.GET("/items/:id", get())
	v1.POST("/items", plain, Handle(func(*Context, *item) (item, error) { return item{}, nil }))
	v1.Any("/any", Handle(func(*Context, struct{}) (item, error) { return item{}, nil }))
	admin := v1.Group("/admin", inner)
	admin.DELETE("/items/:id", get())
	admin.GET("/events", HandleSSE(func(*Context, sseQ, *SSEStream) error { return nil }))
	before.GET("/after/:id", get())

	app.Group("/plain").GET("/", plain)
	app.Mount("/mounted", http.NotFoundHandler(), header)

	want := map[string]string{
		"get /app/:id":               "X-Q id item",
		"get /v1/items/:id":          "id item",
		"post /v1/items":             "item item",
		"get /v1/any":                "item",
		"post /v1/any":               "item",
		"put /v1/any":                "item",
		"patch /v1/any":              "item",
		"delete /v1/any":             "item",
		"delete /v1/admin/items/:id": "id item",
		"get /v1/admin/events":       "topic",
		"get /before/after/:id":      "id item",
	}
	if got := operations(fetchOpenAPISpec(t, app)); !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	if ran != 0 { // describing the routes must not run their handlers
		t.Fatalf("plain middleware ran %d times", ran)
	}
}

// Gin adds a missing leading slash, so a path may be known under two
// spellings.
func TestSwagger_RouteWithoutLeadingSlash(t *testing.T) {
	app := New().WithSwagger("t", "1")
	app.GET("items/", Handle(func(*Context, struct{}) (any, error) { return nil, nil }))
	if got := operations(fetchOpenAPISpec(t, app)); len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

type jsonByValue struct {
	Hidden int `json:"hidden"`
}

func (jsonByValue) MarshalJSON() ([]byte, error) { return []byte(`[1]`), nil }

type jsonByPointer struct {
	N int `json:"n"`
}

func (*jsonByPointer) MarshalJSON() ([]byte, error) { return []byte(`"n"`), nil }

type textLevel int

func (textLevel) MarshalText() ([]byte, error) { return []byte("high"), nil }

// redactedIn hides its fields when it is logged, but is read field by field.
type redactedIn struct {
	Password string `json:"password" form:"password"`
}

func (redactedIn) MarshalJSON() ([]byte, error) { return []byte(`"***"`), nil }

// customIn reads and writes a form of its own.
type customIn struct{ raw string }

func (customIn) MarshalJSON() ([]byte, error)  { return []byte(`"x"`), nil }
func (c *customIn) UnmarshalJSON(b []byte) error { c.raw = string(b); return nil }

// schemaJSON renders a schema the way the document does.
func schemaJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSwagger_CustomEncodings(t *testing.T) {
	type embedsTime struct {
		time.Time
		Extra string `json:"extra"`
	}
	const dateTime, text, anything = `{"format":"date-time","type":"string"}`, `{"type":"string"}`, `{}`
	type res struct {
		At       time.Time        `json:"at"`
		AtPtr    *time.Time       `json:"at_ptr"`
		Times    []time.Time      `json:"times"`
		Required time.Time        `json:"required" validate:"required"`
		Embeds   embedsTime       `json:"embeds"`
		Value    jsonByValue      `json:"value"`
		Raw      json.RawMessage  `json:"raw"`
		IP       netip.Addr       `json:"ip"`
		Level    textLevel        `json:"level"`
		Levels   []*textLevel     `json:"levels"`
		Ptr      *jsonByPointer   `json:"ptr"`
		Elems    []jsonByPointer  `json:"elems"`
		Plain    jsonByPointer    `json:"plain"`
	}
	app := New().WithSwagger("t", "1")
	app.GET("/", Handle(func(*Context, struct{}) (res, error) { return res{}, nil }))
	app.GET("/time", Handle(func(*Context, struct{}) (time.Time, error) { return time.Time{}, nil }))
	spec := fetchOpenAPISpec(t, app)
	props, _ := dig(spec, "components", "schemas", "res", "properties").(map[string]any)
	for name, want := range map[string]string{
		"at": dateTime, "at_ptr": dateTime, "times": `{"items":` + dateTime + `,"type":"array"}`,
		"required": `{"description":"Validation: required","format":"date-time","type":"string"}`,
		"embeds":   anything, "value": anything, "raw": anything,
		"ip": text, "level": text, "levels": `{"items":` + text + `,"type":"array"}`,
		// encoding/json calls a pointer method only where it can take the address.
		"ptr": anything, "elems": `{"items":{},"type":"array"}`,
		"plain": `{"$ref":"#/components/schemas/jsonByPointer"}`,
	} {
		if got := schemaJSON(t, props[name]); got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
	if got := schemaJSON(t, dig(spec, "paths", "/time", "get", "responses", "200", "content", "application/json", "schema")); got != dateTime {
		t.Errorf("result: %s", got)
	}
}

// Parameters and forms are bound by Gin, which ignores MarshalJSON and
// MarshalText but does parse times.
func TestSwagger_CustomEncodingsInParameters(t *testing.T) {
	type query struct {
		Level  textLevel   `form:"level"`
		Levels []textLevel `form:"levels"`
		Since  time.Time   `form:"since"`
		Day    *time.Time  `form:"day" time_format:"2006-01-02"`
		Days   []time.Time `form:"days"`
	}
	app := New().WithSwagger("t", "1")
	app.POST("/", Handle(func(*Context, query) (any, error) { return nil, nil }))
	spec := fetchOpenAPISpec(t, app)
	want := map[string]string{
		"level":  `{"format":"int64","type":"integer"}`,
		"levels": `{"items":{"format":"int64","type":"integer"},"type":"array"}`,
		"since":  `{"format":"date-time","type":"string"}`,
		"day":    `{"type":"string"}`,
		"days":   `{"items":{"format":"date-time","type":"string"},"type":"array"}`,
	}
	params, _ := dig(spec, "paths", "/", "post", "parameters").([]any)
	if len(params) != len(want) {
		t.Fatalf("parameters: %v", params)
	}
	for _, p := range params {
		name := dig(p, "name").(string)
		if got := schemaJSON(t, dig(p, "schema")); got != want[name] {
			t.Errorf("parameter %s: got %s, want %s", name, got, want[name])
		}
		if got := schemaJSON(t, dig(spec, "components", "schemas", "query", "properties", name)); got != want[name] {
			t.Errorf("form field %s: got %s, want %s", name, got, want[name])
		}
	}
}

// A request body is described by how it is read, not by how it is written.
func TestSwagger_CustomEncodingsInRequests(t *testing.T) {
	app := New().WithSwagger("t", "1")
	app.POST("/redacted", Handle(func(*Context, redactedIn) (any, error) { return nil, nil }))
	app.POST("/custom", Handle(func(*Context, customIn) (any, error) { return nil, nil }))
	app.POST("/any", Handle(func(*Context, any) (any, error) { return nil, nil }))
	spec := fetchOpenAPISpec(t, app)
	schema := func(path, ct string) string {
		return schemaJSON(t, dig(spec, "paths", path, "post", "requestBody", "content", ct, "schema"))
	}
	for _, ct := range []string{"application/json", gin.MIMEPOSTForm} {
		if got := schema("/redacted", ct); got != `{"$ref":"#/components/schemas/redactedIn"}` {
			t.Errorf("redacted, %s: %s", ct, got)
		}
	}
	if got := schema("/custom", "application/json"); got != `{}` {
		t.Errorf("custom: %s", got)
	}
	if got := schema("/any", "application/json"); got != `{"type":"object"}` {
		t.Errorf("any: %s", got)
	}
}
