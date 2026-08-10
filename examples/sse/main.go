// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package main

import (
	"fmt"
	"log"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/leviantech/fluxo"
)

type StreamRequest struct {
	Topic string `form:"topic" validate:"required"` // Query parameter
}

func main() {
	app := fluxo.New().WithSwagger("Fluxo SSE Demo", "1.0.0")
	app.Use(gin.Logger())

	app.GET("/events", fluxo.HandleSSE(streamHandler))

	fmt.Println("🚀 Starting Fluxo SSE demo on :8080")
	fmt.Println("  curl -N 'http://localhost:8080/events?topic=news'")
	fmt.Println("  GET /docs - Swagger UI")
	fmt.Println("\n📝 The stream pushes a JSON event every second until the client disconnects.")

	if err := app.Start(":8080"); err != nil {
		log.Fatal("Failed to start server:", err)
	}
}

// streamHandler pushes a tick event every second until the client disconnects.
func streamHandler(ctx *fluxo.Context, req StreamRequest, stream *fluxo.SSEStream) error {
	for i := 1; ; i++ {
		select {
		case <-stream.Done():
			fmt.Printf("Client disconnected (topic: %s)\n", req.Topic)
			return nil
		case <-time.After(time.Second):
			if err := stream.Send("tick", gin.H{"topic": req.Topic, "count": i}); err != nil {
				return err
			}
		}
	}
}
