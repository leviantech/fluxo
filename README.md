<p align="center">
  <img src="fluxo_img.png" alt="Fluxo Logo" width="100"/>
</p>

<p align="center">
  <strong>A fast, type-safe Go REST API framework inspired by FastAPI (Python)</strong>
</p>

<p align="center">
  <a href="https://codecov.io/github/leviantech/fluxo" ><img src="https://codecov.io/github/leviantech/fluxo/branch/main/graph/badge.svg?token=XTZCAHII2A"/></a>
  <a href="#"><img src="https://img.shields.io/badge/Go-%3E%3D1.25-00ADD8?style=flat-square&logo=go" alt="Go Version"></a>
  <a href="#"><img src="https://img.shields.io/badge/License-MIT-blue?style=flat-square" alt="License"></a>
  <a href="#"><img src="https://img.shields.io/badge/Built%20on-Gin-00ADD8?style=flat-square&logo=go" alt="Built on Gin"></a>
</p>

---

## 📖 Table of Contents
- [Key Features](#key-features)
- [Install](#install)
- [Quick Start](#quick-start)
- [Binding Sources](#binding-sources)
- [Content-Type Automatic Detection](#contenttype-automatic-detection)
- [Validation](#validation)
- [Server-Sent Events (SSE)](#server-sent-events-sse)
- [Gin Integration & Middleware](#gin-integration--middleware)
- [Automatic Swagger/OpenAPI](#automatic-swaggeropenapi)
- [Performance & Ecosystem](#performance--ecosystem)
- [Why Fluxo?](#why-fluxo)
- [License](#license)

Fluxo focuses on developer productivity: type‑safe generic handlers, automatic binding (JSON, query, path, form, multipart), built‑in validation, and automatic Swagger/OpenAPI—without boilerplate. Built on top of **gin** for maximum performance and ecosystem compatibility. Inspired by FastAPI (Python) for fast development, type‑first design, and automatic interactive docs.

## Key Features
- **Type‑safe generic handlers**: `Handle` (automatic content-type detection)
- **Automatic binding** from multiple sources: `json`, `query`, `path`, `form`, `multipart`
- **Built‑in validation** via `go-playground/validator`
- **Server‑Sent Events (SSE)** streaming with automatic client‑disconnect detection
- **Automatic Swagger/OpenAPI** generation with `WithSwagger(title, version)`
- **Full gin integration** - native gin.Context and middleware support
- **Route groups** with shared middleware
- **Zero configuration**, no code generation
- **Production-ready** with gin's battle-tested HTTP engine

## Install
```bash
go get github.com/leviantech/fluxo
```

## Quick Start
```go
package main

import (
    "github.com/gin-gonic/gin"
    "github.com/leviantech/fluxo"
)

type CreateUserReq struct {
    Email string `json:"email" validate:"required,email"`
    Name  string `json:"name"  validate:"required,min=2"`
    Age   int    `json:"age"   validate:"min=18,max=120"`
}

type CreateUserRes struct {
    ID    string `json:"id"`
    Email string `json:"email"`
    Name  string `json:"name"`
    Age   int    `json:"age"`
}

func CreateUser(ctx *gin.Context, req CreateUserReq) (CreateUserRes, error) {
    return CreateUserRes{ID: "user_123", Email: req.Email, Name: req.Name, Age: req.Age}, nil
}

func main() {
    app := fluxo.New().WithSwagger("User API", "1.0.0")
    app.POST("/users", fluxo.Handle(CreateUser))
    app.Start(":8080")
}
```

## Binding Sources
- JSON body: `json:"..."`
- Query string: `form:"..."` (gin convention)
- Path params: `uri:"..."` (gin native)
- Form & Multipart: `form:"..."`

Example with query + path:
```go
type SearchRequest struct {
    Query string `form:"q" validate:"required"`     // Query parameter
    Limit int    `form:"limit" validate:"max=100"`  // Query parameter  
    ID    string `uri:"id" validate:"required"`     // Path parameter
}
```

## Content‑Type Automatic Detection
The unified `Handle` function automatically detects content-type and binds accordingly:

```go
// JSON (application/json) - default
app.POST("/users", fluxo.Handle(CreateUser))

// Form (application/x-www-form-urlencoded) - auto-detected
type LoginReq struct {
    Username string `form:"username" validate:"required"`
    Password string `form:"password" validate:"required"`
}
type LoginRes struct { Token string `json:"token"` }
app.POST("/login", fluxo.Handle(func(ctx *gin.Context, req LoginReq) (LoginRes, error) {
    return LoginRes{Token: "ok"}, nil
}))

// Multipart (multipart/form-data) with file upload - auto-detected
// Single file: *multipart.FileHeader; Multiple files: []*multipart.FileHeader
type UploadReq struct {
    Title string                   `form:"title" validate:"required"`
    File  *multipart.FileHeader    `form:"file"`
    Files []*multipart.FileHeader  `form:"files"`
}
type UploadRes struct { URL string `json:"url"` }
app.POST("/upload", fluxo.Handle(func(ctx *gin.Context, req UploadReq) (UploadRes, error) {
    return UploadRes{URL: "https://example.com/file"}, nil
}))
```

## Validation
- Use `validate:"..."` tags (e.g. `required`, `email`, `min`, `max`, `len`).
- Validation errors return HTTP 400 with formatted messages.

## Server-Sent Events (SSE)
Push real-time updates over a persistent HTTP connection with `HandleSSE`. It
performs the same automatic binding and validation as `Handle`, then upgrades
the response to a `text/event-stream` that stays open until the handler returns
or the client disconnects.

```go
type StreamRequest struct {
    Topic string `form:"topic" validate:"required"` // Query parameter
}

func StreamHandler(ctx *fluxo.Context, req StreamRequest, stream *fluxo.SSEStream) error {
    for i := 1; ; i++ {
        select {
        case <-stream.Done():
            return nil // Client disconnected, stop cleanly
        case <-time.After(time.Second):
            if err := stream.Send("tick", gin.H{"topic": req.Topic, "count": i}); err != nil {
                return err
            }
        }
    }
}

app.GET("/events", fluxo.HandleSSE(StreamHandler))
```

- `stream.Send(event, data)` – encodes `data` as JSON and pushes an event.
- `stream.SendRaw(event, raw)` – pushes a raw string; multi-line data is split into multiple `data:` fields.
- `stream.Comment(text)` / `stream.Ping()` – keep-alive comments that clients ignore.
- `stream.Done()` – closed when the client disconnects or the stream closes; `select` on it to stop long-running loops.
- Errors returned after the stream is established are pushed as an `error` event instead of a JSON status response.

```bash
curl -N "http://localhost:8080/events?topic=news"
```

## Gin Integration & Middleware
Fluxo is built on top of **gin**, giving you access to gin's powerful ecosystem:

```go
app := fluxo.New()

// Add gin middleware
app.Use(gin.Logger())
app.Use(gin.Recovery())

// Route groups with middleware
admin := app.Group("/admin", gin.BasicAuth(gin.Accounts{
    "admin": "password",
}))
admin.GET("/dashboard", fluxo.Handle(adminHandler))

// Access gin.Context directly in handlers
func MyHandler(ctx *gin.Context, req MyRequest) (MyResponse, error) {
    // Use any gin.Context method
    clientIP := ctx.ClientIP()
    userAgent := ctx.GetHeader("User-Agent")
    
    return MyResponse{Message: "Hello from gin!"}, nil
}
```

## Automatic Swagger/OpenAPI
- Enable with `app.WithSwagger("Title", "Version")`
- UI: `http://localhost:8080/docs`
- Spec: `http://localhost:8080/openapi.json`
- **Smart Content-Type Detection**: Automatically detects JSON, Form, and Multipart content types
- **Proper Parameter Documentation**: GET requests show query/path parameters, POST requests show request bodies
- **Full Validation Rules**: All `validate:"..."` tags are documented in the schema
- **Complete OpenAPI 3.0 Specification**: Generated automatically from your Go structs

### Swagger Parameter Examples

**GET with Query Parameters:**
```go
type SearchRequest struct {
    Query string `form:"q" validate:"required"`     // Shows as query param
    Limit int    `form:"limit" validate:"max=100"` // Shows as optional query param
    Page  int    `form:"page"`                     // Shows as optional query param
}
```

**GET with Path Parameters:**
```go
type GetUserRequest struct {
    ID string `uri:"id" validate:"required"` // Shows as required path parameter
}
```

**POST with Form Data:**
```go
type LoginRequest struct {
    Username string `form:"username" validate:"required"` // Documented in requestBody
    Password string `form:"password" validate:"required"` // Documented in requestBody
}
```

## Performance & Ecosystem
Built on **gin** - one of the fastest Go web frameworks:
- **High performance** HTTP router
- **Battle-tested** in production environments
- **Rich middleware ecosystem** - CORS, rate limiting, authentication, etc.
- **JSON serialization** with optimized libraries
- **Memory efficient** with sync.Pool

## Why Fluxo?
- **Type-safe** handlers with Go generics
- **Zero boilerplate** - automatic binding and validation
- **One handler style** across all content-types (JSON, Form, Multipart) with automatic detection
- **Always-in-sync** API documentation
- **Gin-powered** for maximum performance and ecosystem compatibility
- **Production-ready** with built-in error handling and logging

## License
MIT — see `LICENSE`.
