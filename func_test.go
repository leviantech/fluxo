// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type dfIn struct {
	City string `json:"city" form:"city" validate:"required,min=2" jsonschema:"City name"`
}
type dfOut struct {
	TempC int `json:"temp_c"`
}
type dfKey struct{}

var dfCalls int

func dfWeather() *Func[dfIn, dfOut] {
	return Define("get_weather", "Current weather in a city",
		func(ctx context.Context, in dfIn) (dfOut, error) {
			dfCalls++
			switch in.City {
			case "boom":
				return dfOut{}, errors.New("upstream down")
			case "nope":
				return dfOut{}, NotFound("no such city")
			case "ctx":
				v, _ := ctx.Value(dfKey{}).(int)
				return dfOut{TempC: v}, nil
			}
			return dfOut{TempC: 30}, nil
		})
}

func TestFunc_NameAndDescription(t *testing.T) {
	f := dfWeather()
	if f.Name() != "get_weather" || f.Description() != "Current weather in a city" {
		t.Fatalf("%q %q", f.Name(), f.Description())
	}
}

func TestFunc_Call_ValidatesThenRuns(t *testing.T) {
	f := dfWeather()
	out, err := f.Call(context.Background(), dfIn{City: "Jakarta"})
	if err != nil || out.TempC != 30 {
		t.Fatalf("%+v %v", out, err)
	}
	dfCalls = 0
	_, err = f.Call(context.Background(), dfIn{City: "J"})
	var he HTTPError
	if !errors.As(err, &he) || he.Status != 400 || !strings.HasPrefix(he.Message, "Validation failed: ") {
		t.Fatalf("got %v", err)
	}
	if dfCalls != 0 {
		t.Fatal("function ran despite invalid input")
	}
}

func TestFunc_Call_PassesContext(t *testing.T) {
	ctx := context.WithValue(context.Background(), dfKey{}, 7)
	out, err := dfWeather().Call(ctx, dfIn{City: "ctx"})
	if err != nil || out.TempC != 7 {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestServe_Routes(t *testing.T) {
	app := New()
	app.Use(func(c *gin.Context) {
		(&Context{Context: c}).SetContextValue(dfKey{}, 9)
		c.Next()
	})
	app.POST("/weather", Serve(dfWeather()))
	app.GET("/weather", Serve(dfWeather()))

	cases := []struct {
		method, target, body string
		status               int
		contains             string
	}{
		{"POST", "/weather", `{"city":"Jakarta"}`, 200, `"temp_c":30`},
		{"GET", "/weather?city=Jakarta", ``, 200, `"temp_c":30`},
		{"POST", "/weather", `{"city":"ctx"}`, 200, `"temp_c":9`},
		{"POST", "/weather", `{"city":"J"}`, 400, `Validation failed`},
		{"POST", "/weather", `{"city":"nope"}`, 404, `no such city`},
		{"POST", "/weather", `{"city":"boom"}`, 500, `Internal server error: upstream down`},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.contains) {
			t.Fatalf("%s %s %s: %d %s", tc.method, tc.target, tc.body, w.Code, w.Body.String())
		}
	}
}

func TestServe_AppearsInOpenAPI(t *testing.T) {
	app := New().WithSwagger("Test", "1.0.0")
	app.POST("/weather", Serve(dfWeather()))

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
	paths, _ := spec["paths"].(map[string]any)
	weather, _ := paths["/weather"].(map[string]any)
	if _, ok := weather["post"]; !ok {
		t.Fatalf("paths[/weather][post] missing; paths=%v", paths)
	}
	body := w.Body.String()
	for _, want := range []string{`"city"`, `"temp_c"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("spec does not mention %s: %s", want, body)
		}
	}
}

// Call passes non-struct inputs straight through without validating them.
func TestFunc_Call_NonStructInput(t *testing.T) {
	echo := Define("echo", "Echo the input",
		func(_ context.Context, in map[string]any) (map[string]any, error) { return in, nil })
	out, err := echo.Call(context.Background(), map[string]any{"a": 1})
	if err != nil || out["a"] != 1 {
		t.Fatalf("%v %v", out, err)
	}
}

// Call validates the struct behind a pointer input and rejects a nil pointer
// without panicking or running the function.
func TestFunc_Call_PointerInput(t *testing.T) {
	f := Define("get_weather_ptr", "Current weather in a city",
		func(_ context.Context, in *dfIn) (dfOut, error) {
			dfCalls++
			return dfOut{TempC: len(in.City)}, nil
		})

	out, err := f.Call(context.Background(), &dfIn{City: "Jakarta"})
	if err != nil || out.TempC != 7 {
		t.Fatalf("valid: %+v %v", out, err)
	}

	for name, in := range map[string]*dfIn{"invalid": {City: "J"}, "nil": nil} {
		dfCalls = 0
		_, err := f.Call(context.Background(), in)
		var he HTTPError
		if !errors.As(err, &he) || he.Status != 400 || !strings.HasPrefix(he.Message, "Validation failed: ") {
			t.Fatalf("%s: got %v", name, err)
		}
		if dfCalls != 0 {
			t.Fatalf("%s: function ran despite invalid input", name)
		}
	}
}

// Define rejects names, descriptions and functions that cannot become tools.
func TestDefine_PanicsOnUnusableDefinition(t *testing.T) {
	ok := func(context.Context, dfIn) (dfOut, error) { return dfOut{}, nil }
	cases := map[string]func(){
		"empty name":        func() { Define("", "d", ok) },
		"name with space":   func() { Define("get weather", "d", ok) },
		"name too long":     func() { Define(strings.Repeat("a", 65), "d", ok) },
		"empty description": func() { Define("x", "", ok) },
		"nil function":      func() { Define[dfIn, dfOut]("x", "d", nil) },
	}
	for name, fn := range cases {
		func() {
			defer func() {
				msg := fmt.Sprint(recover())
				if !strings.HasPrefix(msg, "fluxo: Define") {
					t.Fatalf("%s: recovered %q", name, msg)
				}
			}()
			fn()
		}()
	}
}
