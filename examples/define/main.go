// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"

	"github.com/leviantech/fluxo"
)

type WeatherIn struct {
	City string `json:"city" form:"city" validate:"required,min=2" jsonschema:"City name"`
}

type WeatherOut struct {
	City        string `json:"city"`
	TempC       int    `json:"temp_c"`
	RequestedBy string `json:"requested_by"`
	RequestID   string `json:"request_id,omitempty"`
}

type User struct {
	ID   string
	Name string
}

type requestIDKey struct{}

var temperatures = map[string]int{"Jakarta": 31, "Bandung": 24, "Oslo": 3}

// getWeather is written once, with no HTTP in it. It is served over REST below
// and called directly in main.
var getWeather = fluxo.Define("get_weather", "Current weather in a city",
	func(ctx context.Context, in WeatherIn) (WeatherOut, error) {
		temp, ok := temperatures[in.City]
		if !ok {
			return WeatherOut{}, fluxo.NotFound("unknown city: " + in.City)
		}

		requestedBy := "anonymous"
		if user, ok := fluxo.AuthenticatedUser[*User](ctx); ok {
			requestedBy = user.Name
		}
		requestID, _ := ctx.Value(requestIDKey{}).(string)

		return WeatherOut{City: in.City, TempC: temp, RequestedBy: requestedBy, RequestID: requestID}, nil
	})

type AuthHeader struct {
	Token     string `header:"X-Token" validate:"required"`
	RequestID string `header:"X-Request-Id"`
}

// Auth puts the user and the request ID on the request's context.Context,
// where getWeather reads them.
func Auth(ctx *fluxo.Context, req AuthHeader) error {
	if req.Token != "secret" {
		return fluxo.Unauthorized("invalid token. Hint: send X-Token: secret")
	}
	ctx.SetAuthenticatedUser(&User{ID: "u_1", Name: "Ada"})
	ctx.SetContextValue(requestIDKey{}, req.RequestID)
	return nil
}

func main() {
	// Call runs the function directly: validate tags are checked, no HTTP involved.
	out, err := getWeather.Call(context.Background(), WeatherIn{City: "Jakarta"})
	fmt.Printf("Call(Jakarta) -> %+v, err=%v\n", out, err)
	_, err = getWeather.Call(context.Background(), WeatherIn{City: ""})
	fmt.Printf("Call(\"\")      -> err=%v\n", err)

	app := fluxo.New().WithSwagger("Fluxo Define Demo", "1.0.0")

	// Serve exposes the same function over HTTP: JSON body on POST, query on GET.
	app.POST("/weather", fluxo.Middleware(Auth), fluxo.Serve(getWeather))
	app.GET("/weather", fluxo.Middleware(Auth), fluxo.Serve(getWeather))

	// Mount a plain http.Handler. The prefix is not stripped, so the mux sees
	// the full path /legacy/ping.
	legacy := http.NewServeMux()
	legacy.HandleFunc("/legacy/ping", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "pong")
	})
	app.Mount("/legacy", legacy)

	fmt.Println("\n🚀 Fluxo Define demo starting on :8080")
	fmt.Println(`  curl -X POST http://localhost:8080/weather -H "X-Token: secret" -H "Content-Type: application/json" -d '{"city":"Jakarta"}'`)
	fmt.Println(`  curl "http://localhost:8080/weather?city=Oslo" -H "X-Token: secret" -H "X-Request-Id: r-1"`)
	fmt.Println(`  curl http://localhost:8080/legacy/ping`)
	fmt.Println("  GET /docs - Swagger UI")

	if err := app.Start(":8080"); err != nil {
		log.Fatal("Failed to start server:", err)
	}
}
