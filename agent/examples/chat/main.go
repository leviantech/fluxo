// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

// Command chat serves a Fluxo function over REST and gives it, as a tool, to
// a Gemini agent whose chat endpoint streams Server-Sent Events.
//
// Run it with a Gemini API key in the environment, as ADK's model/gemini
// package (through the genai client) expects:
//
//	export GOOGLE_API_KEY=...        # or GEMINI_API_KEY
//	export GEMINI_MODEL=gemini-2.5-flash   # optional; this is the default
//	go run ./examples/chat
//
// For Vertex AI instead, set GOOGLE_GENAI_USE_VERTEXAI=true with
// GOOGLE_CLOUD_PROJECT and GOOGLE_CLOUD_LOCATION.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/leviantech/fluxo"
	fluxoagent "github.com/leviantech/fluxo/agent"
	"google.golang.org/adk/v2/model/gemini"
)

type WeatherIn struct {
	City string `json:"city" form:"city" validate:"required,min=2" jsonschema:"City name"`
}

type WeatherOut struct {
	City  string `json:"city"`
	TempC int    `json:"temp_c"`
}

var temperatures = map[string]int{"Jakarta": 31, "Bandung": 24, "Oslo": 3}

// getWeather is written once: it is served over REST and used by the agent as
// a tool.
var getWeather = fluxo.Define("get_weather", "Current weather in a city",
	func(ctx context.Context, in WeatherIn) (WeatherOut, error) {
		temp, ok := temperatures[in.City]
		if !ok {
			return WeatherOut{}, fluxo.NotFound("unknown city: " + in.City)
		}
		return WeatherOut{City: in.City, TempC: temp}, nil
	})

// User is the identity the authentication middleware puts on the request.
type User struct {
	ID   string
	Name string
}

type AuthHeader struct {
	Authorization string `header:"Authorization" validate:"required"`
}

// demoUsers maps bearer tokens to users for this demo only.
var demoUsers = map[string]*User{
	"demo-token-ada": {ID: "u_ada", Name: "Ada"},
	"demo-token-lin": {ID: "u_lin", Name: "Lin"},
}

// Auth is a stand-in for real authentication: a real application verifies a
// session or a signed token here. Whatever it does, identity must come from
// that verification. A header the client chooses (such as an X-User-Name)
// must never be trusted as identity: it would let any caller act as any user,
// and anything put into the model context reaches the system instruction.
func Auth(ctx *fluxo.Context, req AuthHeader) error {
	user, ok := demoUsers[strings.TrimPrefix(req.Authorization, "Bearer ")]
	if !ok {
		return fluxo.Unauthorized("unknown token. Hint: send Authorization: Bearer demo-token-ada")
	}
	ctx.SetAuthenticatedUser(user)
	return nil
}

// currentUser returns the user Auth stored on the request.
func currentUser(c *fluxo.Context) (*User, bool) {
	return fluxo.AuthenticatedUser[*User](c.Request.Context())
}

func main() {
	ctx := context.Background()

	modelName := os.Getenv("GEMINI_MODEL")
	if modelName == "" {
		modelName = "gemini-2.5-flash"
	}
	llm, err := gemini.NewModel(ctx, modelName, nil)
	if err != nil {
		log.Fatalf("gemini: %v (set GOOGLE_API_KEY or GEMINI_API_KEY)", err)
	}

	a, err := fluxoagent.New(fluxoagent.Config{
		Name:        "weather",
		Description: "Answers questions about the weather",
		Model:       llm,
		Instruction: "You are a friendly weather assistant talking to {user_name}. Use get_weather for current temperatures.",
		Tools:       []fluxoagent.Tool{fluxoagent.ToolOf(getWeather)},
	})
	if err != nil {
		log.Fatal(err)
	}

	app := fluxo.New().WithSwagger("Fluxo Agent Chat Demo", "1.0.0")
	app.POST("/weather", fluxo.Serve(getWeather))
	// Both options read the user Auth authenticated, never the request
	// itself. WithUserID keeps each user's sessions and "user:" state apart;
	// an empty id (no authenticated user) ends the request with an error.
	app.POST("/chat", fluxo.Middleware(Auth), fluxoagent.Chat(a,
		fluxoagent.WithUserID(func(c *fluxo.Context) string {
			if u, ok := currentUser(c); ok {
				return u.ID
			}
			return ""
		}),
		fluxoagent.WithModelContextFunc(func(c *fluxo.Context) map[string]any {
			u, _ := currentUser(c)
			if u == nil {
				return nil
			}
			return map[string]any{"user_name": u.Name}
		}),
	))

	fmt.Println("Fluxo agent chat demo on :8080")
	fmt.Println(`  curl -N -X POST http://localhost:8080/chat -H "Content-Type: application/json" -H "Authorization: Bearer demo-token-ada" -d '{"message":"How warm is it in Oslo?"}'`)
	fmt.Println(`  curl -X POST http://localhost:8080/weather -H "Content-Type: application/json" -d '{"city":"Jakarta"}'`)
	fmt.Println("  GET /docs - Swagger UI")

	if err := app.Start(":8080"); err != nil {
		log.Fatal("Failed to start server:", err)
	}
}
