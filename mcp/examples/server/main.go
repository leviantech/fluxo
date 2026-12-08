// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

// Command server serves two Fluxo functions over REST and as MCP tools.
//
// HTTP mode (default) serves REST at /weather and /convert and MCP at /mcp,
// guarded by a bearer token read from MCP_TOKEN:
//
//	MCP_TOKEN=dev-token go run .
//
// Stdio mode serves the same functions as MCP tools on standard input and
// output, for clients that start the server as a subprocess:
//
//	go run . -stdio
package main

import (
	"context"
	"crypto/subtle"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"

	"github.com/gin-gonic/gin"
	"github.com/leviantech/fluxo"
	fluxomcp "github.com/leviantech/fluxo/mcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type tenantKey struct{}

// tenantOf returns the tenant the context function stored, or "default" for
// REST and stdio calls, which carry no tenant.
func tenantOf(ctx context.Context) string {
	if t, ok := ctx.Value(tenantKey{}).(string); ok && t != "" {
		return t
	}
	return "default"
}

type WeatherIn struct {
	City string `json:"city" form:"city" validate:"required,min=2" jsonschema:"City name"`
}

type WeatherOut struct {
	City   string `json:"city"`
	TempC  int    `json:"temp_c"`
	Tenant string `json:"tenant"`
}

type ConvertIn struct {
	Celsius float64 `json:"celsius" form:"celsius" jsonschema:"Temperature in degrees Celsius"`
}

type ConvertOut struct {
	Fahrenheit float64 `json:"fahrenheit"`
}

var temperatures = map[string]int{"Jakarta": 31, "Bandung": 24, "Oslo": 3}

var getWeather = fluxo.Define("get_weather", "Current weather in a city",
	func(ctx context.Context, in WeatherIn) (WeatherOut, error) {
		temp, ok := temperatures[in.City]
		if !ok {
			return WeatherOut{}, fluxo.NotFound("unknown city: " + in.City)
		}
		return WeatherOut{City: in.City, TempC: temp, Tenant: tenantOf(ctx)}, nil
	})

var convert = fluxo.Define("celsius_to_fahrenheit", "Convert Celsius to Fahrenheit",
	func(_ context.Context, in ConvertIn) (ConvertOut, error) {
		return ConvertOut{Fahrenheit: in.Celsius*9/5 + 32}, nil
	})

// bearer rejects requests whose Authorization header is not "Bearer <token>".
func bearer(token string) gin.HandlerFunc {
	want := []byte("Bearer " + token)
	return func(c *gin.Context) {
		if subtle.ConstantTimeCompare([]byte(c.GetHeader("Authorization")), want) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing or invalid bearer token"})
		}
	}
}

func main() {
	stdio := flag.Bool("stdio", false, "serve MCP over standard input and output")
	addr := flag.String("addr", ":8080", "listen address in HTTP mode")
	flag.Parse()

	// The context function copies the X-Tenant header of an MCP call over HTTP
	// into the context the tool function receives. Over stdio there is no
	// header, so extra.Header is nil and Get returns "".
	//
	// Taking the tenant from a header the client chooses is for demonstration
	// only: a real server derives identity from an authenticated source (the
	// middleware on the mount, or extra.TokenInfo), never from such a header.
	srv := fluxomcp.NewServer("weather", "1.0.0", fluxomcp.WithContextFunc(
		func(ctx context.Context, extra *mcp.RequestExtra) (context.Context, error) {
			return context.WithValue(ctx, tenantKey{}, extra.Header.Get("X-Tenant")), nil
		}))
	fluxomcp.Add(srv, getWeather)
	fluxomcp.Add(srv, convert)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if *stdio {
		// Standard output carries the protocol; log goes to standard error.
		if err := srv.RunStdio(ctx); err != nil && ctx.Err() == nil {
			log.Fatal(err)
		}
		return
	}

	token := os.Getenv("MCP_TOKEN")
	if token == "" {
		log.Fatal("set MCP_TOKEN to the bearer token MCP clients must send")
	}

	app := fluxo.New()
	app.POST("/weather", fluxo.Serve(getWeather))
	app.GET("/weather", fluxo.Serve(getWeather))
	app.GET("/convert", fluxo.Serve(convert))
	app.Mount("/mcp", srv.Handler(), bearer(token))

	log.Printf("REST on %s/weather and %s/convert, MCP on %s/mcp", *addr, *addr, *addr)
	if err := app.Start(*addr); err != nil {
		log.Fatal(err)
	}
}
