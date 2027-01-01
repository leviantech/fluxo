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
- [Errors and Status Codes](#errors-and-status-codes)
- [Defined Functions](#defined-functions)
- [Agents (`fluxoagent`)](#agents-fluxoagent)
- [MCP Server (`fluxomcp`)](#mcp-server-fluxomcp)
- [Retrieval (`fluxorag`)](#retrieval-fluxorag)
- [Server-Sent Events (SSE)](#server-sent-events-sse)
- [Gin Integration & Middleware](#gin-integration--middleware)
- [Context Values](#context-values)
- [Mounting an http.Handler](#mounting-an-httphandler)
- [Automatic Swagger/OpenAPI](#automatic-swaggeropenapi)
- [Upgrading to v0.5.0](#upgrading-to-v050)
- [Performance & Ecosystem](#performance--ecosystem)
- [Why Fluxo?](#why-fluxo)
- [License](#license)

Fluxo focuses on developer productivity: type‑safe generic handlers, automatic binding (JSON, query, path, form, multipart), built‑in validation, and automatic Swagger/OpenAPI—without boilerplate. Built on top of **gin** for maximum performance and ecosystem compatibility. Inspired by FastAPI (Python) for fast development, type‑first design, and automatic interactive docs.

## Key Features
- **Type‑safe generic handlers**: `Handle` (automatic content-type detection)
- **Automatic binding** from multiple sources: `json`, `query`, `path`, `form`, `multipart`, `header`
- **Built‑in validation** via `go-playground/validator`
- **Define once, serve three ways**: a function defined once with `Define` is a REST endpoint, an agent tool and an MCP tool
- **Retrieval as a tool**: plug your own search into an agent with `fluxorag`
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

func CreateUser(ctx *fluxo.Context, req CreateUserReq) (CreateUserRes, error) {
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
- Headers: `header:"..."`

Only a field with the matching tag is filled from the query string, the path,
a form or a header. A field without a binding tag is filled from a JSON body only.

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
app.POST("/login", fluxo.Handle(func(ctx *fluxo.Context, req LoginReq) (LoginRes, error) {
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
app.POST("/upload", fluxo.Handle(func(ctx *fluxo.Context, req UploadReq) (UploadRes, error) {
    return UploadRes{URL: "https://example.com/file"}, nil
}))
```

JSON body rules:
- Anything after the JSON value is answered with 400.
- A request type with nothing to read from the body (`struct{}`, or only `uri` and `header` fields) leaves the body unread.
- A form sent to a type without `form` tags is answered with 415.
- An empty body is accepted. `fluxo.New().WithStrictJSON()` answers 400 to an empty body when the type has JSON fields, and to keys the type does not have. `Middleware` is not strict, since it may read only part of the body.
- `fluxo.New().WithMaxBodyBytes(64 << 10)` limits bodies on every route; a larger one is answered with 413. There is no limit by default.

## Validation
- Use `validate:"..."` tags (e.g. `required`, `email`, `min`, `max`, `len`).
- Validation errors return HTTP 400 with formatted messages.
- A request type that is a pointer to a struct is validated as well; an empty request or a JSON `null` body is validated as an empty struct.

## Errors and Status Codes
A success is sent with 200, or with the status the handler set:

```go
func CreateUser(ctx *fluxo.Context, req CreateUserReq) (User, error) {
    user, err := store.Create(ctx.Request.Context(), req.Name)
    if err != nil {
        return User{}, err
    }
    ctx.Status(http.StatusCreated)
    return user, nil
}
```

If the handler writes a response itself, Fluxo adds nothing to it.

| Error | Response |
|---|---|
| Request that cannot be read or is invalid (`*fluxo.BindError`) | 400, 413 or 415 `{"error": "<message>"}` |
| `fluxo.HTTPError`, also when wrapped with `%w` | its status, `{"status": ..., "message": "..."}` |
| Any other error, also a result that cannot be encoded as JSON | 500 `{"error": "Internal server error"}`; the text goes to `slog` only |

`WithErrorHandler` replaces all of this, including the logging, with one function:

```go
app := fluxo.New().WithErrorHandler(func(ctx *fluxo.Context, err error) (int, any) {
    var bindErr *fluxo.BindError
    switch {
    case errors.As(err, &bindErr):
        return bindErr.Status, gin.H{"code": "bad_request"}
    case errors.Is(err, ErrNoPlayer):
        return http.StatusUnauthorized, gin.H{"code": "login_required"}
    }
    slog.Error("request failed", "path", ctx.Request.URL.Path, "err", err)
    return http.StatusInternalServerError, gin.H{"code": "server_error"}
})
```

## Defined Functions
A function written once with `Define` is free of any transport: it takes a
`context.Context` and a typed input and returns a typed output. Serve it as a
REST endpoint with `Serve`, or call it directly with `Call`. The agent
([`fluxoagent`](#agents-fluxoagent)) and MCP ([`fluxomcp`](#mcp-server-fluxomcp))
modules build on `Define` to turn the same function into a tool.

```go
type WeatherIn struct {
    City string `json:"city" form:"city" validate:"required,min=2" jsonschema:"City name"`
}

type WeatherOut struct {
    City  string `json:"city"`
    TempC int    `json:"temp_c"`
}

var getWeather = fluxo.Define("get_weather", "Current weather in a city",
    func(ctx context.Context, in WeatherIn) (WeatherOut, error) {
        temp, ok := temperatures[in.City]
        if !ok {
            return WeatherOut{}, fluxo.NotFound("unknown city: " + in.City)
        }
        return WeatherOut{City: in.City, TempC: temp}, nil
    })

// Over HTTP: JSON body on POST, query string on GET
app.POST("/weather", fluxo.Serve(getWeather))
app.GET("/weather", fluxo.Serve(getWeather))

// Directly: validates, then runs
out, err := getWeather.Call(ctx, WeatherIn{City: "Jakarta"})
```

Struct tags on the input:
- `json` – field name in a JSON body.
- `form` – field name in the query string or a form body.
- `validate` – validation rules, checked by both `Serve` and `Call`.
- `jsonschema` – a description of the field for when the function is used as a tool. The core package does not read it.

When the function is used as a tool (agent or MCP), its arguments are first
checked against a JSON schema inferred from the struct: a field is required
unless its `json` tag has `omitempty` or `omitzero`, whatever its `validate` tag
says, and an argument the struct has no field for is rejected.

Rules:
- The name must match `^[A-Za-z_][A-Za-z0-9_-]{0,63}$` and the description must not be empty; `Define` panics otherwise (or if the function is nil). `Name()` and `Description()` return them.
- `Serve` behaves like `Handle`: errors, status codes and `WithErrorHandler` work as described in [Errors and Status Codes](#errors-and-status-codes), and the types appear in OpenAPI. The function receives the request's `context.Context` (see [Context Values](#context-values)). An input that is not a struct or a pointer to one, such as `map[string]any`, is bound from the body only.
- `Call` validates the input (messages in English) and, if it is invalid, returns an `HTTPError` with status 400 without running the function. Errors from the function are returned unchanged. A pointer-to-struct input is validated too, and a nil pointer is rejected.

Use `Handle` instead when the handler needs `*fluxo.Context`, for example to read
the raw request or write response headers; a defined function only sees a
`context.Context`.

See [`examples/define`](examples/define/main.go) for a runnable version.

## Agents (`fluxoagent`)
The `agent` module gives defined functions to an LLM agent as tools and serves
the agent as a streaming chat endpoint. It is built on Google's
[Agent Development Kit (ADK) for Go](https://github.com/google/adk-go) and uses
ADK's own types for models, sessions, tools and toolsets. It is a separate Go
module and requires Go 1.26.6 or later, because ADK does. The module is at v0:
its API may still change, in particular when ADK's does.

```bash
go get github.com/leviantech/fluxo/agent
```

The full guide is the module's own [README](agent/README.md); its [Install](agent/README.md#install) section says which core release it requires and how to keep the ADK version in step.

`ToolOf` turns a function into a tool, `New` builds the agent, and `Chat` serves
it. The same `getWeather` stays a REST endpoint:

```go
package main

import (
    "context"
    "log"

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

var temperatures = map[string]int{"Jakarta": 31, "Oslo": 3}

var getWeather = fluxo.Define("get_weather", "Current weather in a city",
    func(ctx context.Context, in WeatherIn) (WeatherOut, error) {
        temp, ok := temperatures[in.City]
        if !ok {
            return WeatherOut{}, fluxo.NotFound("unknown city: " + in.City)
        }
        return WeatherOut{City: in.City, TempC: temp}, nil
    })

func main() {
    // Reads the API key from GOOGLE_API_KEY or GEMINI_API_KEY.
    llm, err := gemini.NewModel(context.Background(), "gemini-2.5-flash", nil)
    if err != nil {
        log.Fatal(err)
    }

    a, err := fluxoagent.New(fluxoagent.Config{
        Name:        "weather",
        Description: "Answers questions about the weather",
        Model:       llm,
        Instruction: "You are a weather assistant. Use get_weather for current temperatures.",
        Tools:       []fluxoagent.Tool{fluxoagent.ToolOf(getWeather)},
    })
    if err != nil {
        log.Fatal(err)
    }

    app := fluxo.New().WithSwagger("Weather", "1.0.0")
    app.POST("/weather", fluxo.Serve(getWeather)) // REST
    app.POST("/chat", fluxoagent.Chat(a))         // agent
    log.Fatal(app.Start(":8080"))
}
```

```bash
curl -N -X POST http://localhost:8080/chat -H "Content-Type: application/json" \
  -d '{"message":"How warm is it in Oslo?"}'
```

As shown, `/chat` has no authentication and every caller runs as the same
user; read [Sessions](#sessions) before exposing it.

`Chat` takes a `ChatRequest` body (`{"message": "...", "session_id": "..."}`;
a missing message is a plain 400 JSON response) and answers with Server-Sent
Events, each carrying JSON:

| Event | Payload | Meaning |
|---|---|---|
| `session` | `{"session_id":"<id>","new":true}` | First event: the session the run uses, and whether it was just created |
| `delta` | `{"text":"<chunk>"}` | A piece of the reply text |
| `tool_call` | `{"name":"<tool>","arguments":{...}}` | The model called a tool |
| `tool_result` | `{"name":"<tool>","result":{...}}` | What the tool returned; a tool error is `{"error":"<message>"}` |
| `done` | `{}` | Last event of a run that finished |
| `error` | `{"message":"<client-safe message>"}` | Last event of a run that failed |

Every run ends with exactly one `done` or `error`; a run that fails before it
has a session (for example, `WithUserID` returned `""`) sends only the `error`
event.

- **Errors**: an `error` event's message is client-safe: the `Message` of a `fluxo.HTTPError` the error is or wraps, otherwise the fixed `fluxoagent.GenericErrorMessage`. The full error goes to the function set with `WithErrorHandler`; the default writes it with the standard `log` package and skips cancelled requests and client faults (an `HTTPError` with a status below 500, such as the 400 of a blank message).
- **Tool events**: by default `tool_call` carries the arguments the model passed and `tool_result` what the tool returned, including the text of an error it returned, so whatever a tool returns is visible to the caller of the endpoint. A panic in a tool passed through `Config.ADKTools` reaches `tool_result` with ADK's stack trace. `WithEventFilter` drops or rewrites `delta`, `tool_call` and `tool_result` events before they are sent (`session`, `done` and `error` are always sent):
  ```go
  fluxoagent.Chat(a, fluxoagent.WithEventFilter(func(e fluxoagent.Event) (fluxoagent.Event, bool) {
      return e, e.Kind != fluxoagent.KindToolCall && e.Kind != fluxoagent.KindToolResult
  }))
  ```
- **Tool errors and panics**: an error a tool returns goes back to the model as the tool's result, not as a failed run, so the model can react to it. An `HTTPError` is reported by its `Message` alone; any other error, including one that wraps an `HTTPError`, by its full text. A panic in a tool made with `ToolOf` is reported the same way, as `tool "<name>" panicked: <value>` without a stack trace, and logged with its stack through the standard `log` package.
- **Tools are checked at startup**: `New` returns an error when two tools share a name or a function cannot be a tool (its input must be a struct, a map, or a pointer to one of those).

### Sessions
A client starts a conversation by omitting `session_id` and continues it by
sending back the id of the latest `session` event. Session ids are generated by
the server and unguessable: `Chat`, `Stream` and `Ask` never create a session
under an id the caller supplies. An empty or unknown id, or one that belongs to
another user, starts a new session with a fresh id, reported with `"new": true`.

Sessions belong to a user. Without `WithUserID` every request runs as
`fluxoagent.AnonymousUserID`, so the session id is the only thing separating one
caller's conversation from another's. When the app has users, set `WithUserID`
(a function that returns `""` fails the request instead of falling back to
anonymous):

```go
app.POST("/chat", fluxo.Middleware(Auth), fluxoagent.Chat(a,
    fluxoagent.WithUserID(func(c *fluxo.Context) string {
        user, _ := fluxo.AuthenticatedUser[*User](c.Request.Context())
        if user == nil {
            return ""
        }
        return user.ID
    }),
))
```

Sessions are kept in memory by default. That service is for development: its
sessions are lost on restart, not shared between instances, and never trimmed,
so every conversation `Chat` starts stays in memory for the life of the
process. Set `Config.Sessions` to another ADK `session.Service` for production.

If a run ends abnormally while a tool call is in flight (it fails, the client
disconnects, or the consumer of `Stream` stops early), the call is recorded in
the session as answered with `{"error":"the tool call was interrupted"}`, so the
next turn of that session works and the model knows the call did not complete.
The consumer waits for this, a few seconds at most. It is best effort: if the
session service fails while recording it, the failure is logged. A run that
finishes normally is never repaired, and neither are calls that wait for an
answer by design: those of long-running tools, and a delegation to an ADK task
agent (in an agent given to `Wrap`) once the task has started, which ADK resumes
on the next turn. A process that dies during a tool call still leaves the call
unanswered; some model providers then reject the session's next turn, and the
client needs a new session.

### Calling the agent from your own code
`Stream`, `Ask` and `NewSession` run the agent without HTTP, for example from a
usecase. Each call without a session id is a one-shot conversation, and a
one-shot `Ask` leaves no session behind; a multi-turn conversation starts with
`NewSession`:

```go
id, err := a.NewSession(ctx, userID)
reply, err := a.Ask(ctx, userID, id, "How warm is it in Oslo?")   // text of the final reply
reply, err = a.Ask(ctx, userID, id, "And in Jakarta?")             // same conversation

for e := range a.Stream(ctx, userID, id, "Which one is warmer?") {
    switch e.Kind {
    case fluxoagent.KindDelta:
        fmt.Print(e.Text)
    case fluxoagent.KindError:
        log.Print(e.Err) // the full error; e.Payload() is the client-safe form
    }
}
```

`Ask` returns the full error of a failed run. To stream from your own handler,
pass the events to `Forward`, which writes them as `Chat` does. `Forward` sends
only the client-safe form of an error, so read `Event.Err` on the way through,
and handle `Forward`'s own error instead of returning it: `HandleSSE` would send
it to the client as an error event of its own. `Chat` does both for you.

```go
app.POST("/support", fluxo.HandleSSE(func(c *fluxo.Context, req fluxoagent.ChatRequest, s *fluxo.SSEStream) error {
    events := a.Stream(c.Request.Context(), userIDOf(c), req.SessionID, req.Message)
    logged := func(yield func(fluxoagent.Event) bool) {
        for e := range events {
            if e.Kind == fluxoagent.KindError {
                log.Printf("support: %v", e.Err) // the full error, server-side only
            }
            if !yield(e) {
                return
            }
        }
    }
    if err := fluxoagent.Forward(s, logged); err != nil {
        log.Printf("support: sending to the client: %v", err)
        _ = s.Send(string(fluxoagent.KindError), fluxoagent.Event{Kind: fluxoagent.KindError}.Payload()) // GenericErrorMessage
    }
    return nil
}))
```

### Two kinds of context
An agent run has two places to put per-request data, and they are not
interchangeable:

| | Go `context.Context` | Model context |
|---|---|---|
| Set with | middleware (`SetContextValue`, `SetAuthenticatedUser`), or the `ctx` passed to `Stream` / `Ask` (`fluxo.WithAuthenticatedUser` puts the user on it) | `WithModelContext` (`Stream` / `Ask`), `WithModelContextFunc` (`Chat`) |
| Read by | tool code | the instruction's `{key}` placeholders, and so the model |
| Seen by the model | no | yes, and it can repeat it |
| Lifetime | the request | stored in the session; stays for later turns until overwritten |
| Use for | identity, tenant, anything that must not be forged | the user's name, role, locale |

Never put secrets in model context. A `{key}` the instruction uses that is not
in the model context or the session ends the run with an `error` event before
the model is called; write `{key?}` for an optional value. Keys with ADK's
`user:`, `app:` and `temp:` prefixes are kept per user, per agent, or only for
the run, instead of per session (under the anonymous user, `user:` keys are
shared by every caller).

Any identifier in braces in the instruction is a placeholder, even one meant
literally: `{{city}}` is not an escape, so an instruction that shows `{city}` as
an example fails every run, with an error that does not name the key. (An
identifier starts with a letter or an underscore, and goes on with letters,
digits and underscores, optionally after one of the prefixes above.)
`{artifact.notes}` is a placeholder too: ADK loads that artifact for it, and
since the agent's runner has no artifact service, every run fails, even with a
trailing `?`. Braces around anything else, such as `{"city": "Oslo"}` or
`{1st}`, are left alone. For a prompt that needs literal braces, build the agent
with ADK's `llmagent.Config` `InstructionProvider`, which does no substitution,
and run it with `Wrap`.

```go
a, err := fluxoagent.New(fluxoagent.Config{
    // ...
    Instruction: "You are a weather assistant talking to {user_name}.",
})

app.POST("/chat", fluxo.Middleware(Auth), fluxoagent.Chat(a,
    fluxoagent.WithModelContextFunc(func(c *fluxo.Context) map[string]any {
        if user, ok := fluxo.AuthenticatedUser[*User](c.Request.Context()); ok {
            return map[string]any{"user_name": user.Name} // for the model
        }
        return map[string]any{"user_name": "a guest"}
    }),
))

// In a tool: identity comes from the Go context, never from the model
user, ok := fluxo.AuthenticatedUser[*User](ctx)
```

### Going further with ADK
- `Config.ADKTools` takes tools built with ADK directly; `Config.Toolsets` takes ADK toolsets, for example tools of a remote MCP server through ADK's `mcptoolset`:
  ```go
  remote, err := mcptoolset.New(mcptoolset.Config{Endpoint: "https://tools.example.com/mcp"})
  a, err := fluxoagent.New(fluxoagent.Config{ /* ... */ Toolsets: []tool.Toolset{remote}})
  ```
- `fluxoagent.Wrap(adkAgent)` runs an agent built with ADK itself (a workflow agent, or an LLM agent with options `Config` lacks) with the same `Stream`, `Ask` and `Chat`. Build a root LLM agent you pass to `Wrap` with `Mode: llmagent.ModeChat`, as `New` already does; otherwise ADK sets the mode itself on the first runs without synchronization, a data race if those runs arrive concurrently.
- `a.ADK()` returns the underlying ADK agent and runner.

See [`agent/examples/chat`](agent/examples/chat/main.go) for a runnable version.
The example adds demo bearer-token authentication to `/chat`, so a request to it
needs `-H "Authorization: Bearer demo-token-ada"` on top of the `curl` above.

## MCP Server (`fluxomcp`)
The `mcp` module serves defined functions as tools of a
[Model Context Protocol](https://modelcontextprotocol.io) server, built on the
official [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk). It is a
separate Go module and, like the core, requires Go 1.25.12 or later. The module
is at v0: its API may still change, in particular when the MCP SDK's does.

```bash
go get github.com/leviantech/fluxo/mcp
```

The full guide is the module's own [README](mcp/README.md); its [Install](mcp/README.md#install) section says which core release it requires and how to keep the MCP SDK version in step.

`NewServer` creates the server, `Add` registers a function, and `Mount` serves
it over streamable HTTP next to the REST routes. With `getWeather` from above:

```go
srv := fluxomcp.NewServer("weather", "1.0.0")
fluxomcp.Add(srv, getWeather)

app := fluxo.New()
app.POST("/weather", fluxo.Serve(getWeather))     // REST
app.Mount("/mcp", srv.Handler(), bearer(token))   // MCP, behind your auth middleware
app.Start(":8080")
```

For clients that start the server as a subprocess, serve it over standard input
and output instead:

```go
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
defer stop()
if err := srv.RunStdio(ctx); err != nil && ctx.Err() == nil {
    log.Fatal(err)
}
```

Nothing else in the process may write to standard output while `RunStdio` runs.

- **Auth** is whatever middleware you put on the mount (`bearer` above is any gin middleware); `Handler` itself applies none. The middleware guards every path below the mount as well. The SDK rejects requests that arrive on a localhost address with a non-localhost `Host` header, as protection against DNS rebinding.
- **Per-call data**: the SDK runs every call of an MCP session under the context of the HTTP request that opened the session, not that of the call. So values that middleware puts on the request context reach a tool as they were on that opening request, never as they are on the current call, and anything that must follow the caller belongs in `WithContextFunc`. It runs on every call and builds the tool's context from the call's HTTP headers (`extra.Header`) and bearer-token info (`extra.TokenInfo`, set when the handler is wrapped with the SDK's `auth.RequireBearerToken`); both are nil over stdio. Returning an error fails the call without running the function.
- **Identity**: the server clears the authenticated user from the tool's context before the context function runs, so `fluxo.AuthenticatedUser` reports `false` in a tool unless the context function sets the user with `fluxo.WithAuthenticatedUser`. Take identity from an authenticated source, not from a header the client chooses:
  ```go
  srv := fluxomcp.NewServer("weather", "1.0.0", fluxomcp.WithContextFunc(
      func(ctx context.Context, extra *mcp.RequestExtra) (context.Context, error) {
          if extra.TokenInfo == nil {
              return nil, errors.New("not authenticated")
          }
          user, err := lookupUser(ctx, extra.TokenInfo.UserID)
          if err != nil {
              return nil, err
          }
          return fluxo.WithAuthenticatedUser(ctx, user), nil
      }))
  app.Mount("/mcp", auth.RequireBearerToken(verifyToken, nil)(srv.Handler()))
  ```
  The tool then reads the user as it does over REST: `fluxo.AuthenticatedUser[*User](ctx)`.
- **Failures are tool error results**, never protocol errors: invalid arguments, a validation failure, a context-function error, an error the function returns and a panic all reach the client as a result with `isError` set and the error's text. If the error is a `fluxo.HTTPError` itself, the text is its `Message` alone; any other error, including one that wraps an `HTTPError`, sends its full `Error()` text, so write errors a client may read. A panic is sent as `tool "<name>" panicked: <value>`, without a stack trace, and logged with its stack through the standard `log` package.
- **Startup checks**: `Add` panics on a nil function, a duplicate tool name, or when the SDK rejects the function, for example because its input is not a struct, a map, or a pointer to one of those (MCP needs an object schema).
- **Transport defaults**: `Handler` uses the SDK's default options. Sessions are stateful and held in the process's memory, so several instances behind a load balancer need sticky routing; idle sessions are never closed; and no cross-origin protection is applied. For other settings, build the handler from the SDK directly; the tools added with `Add` are on `srv.SDK()`:
  ```go
  h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv.SDK() },
      &mcp.StreamableHTTPOptions{SessionTimeout: 30 * time.Minute})
  app.Mount("/mcp", http.NewCrossOriginProtection().Handler(h), bearer(token))
  ```
- **Scope**: tools only, server side only. `srv.SDK()` returns the underlying SDK server for anything not wrapped (resources, prompts, other transports); to call MCP servers from an agent, see `Config.Toolsets` above.

See [`mcp/examples/server`](mcp/examples/server/main.go) for a runnable version.

## Retrieval (`fluxorag`)
The retrieval pipeline of an application (ingestion, chunking, embeddings, the
vector store) stays the application's own. Package `fluxorag`, part of the core
module from v0.4.0 (`import fluxorag "github.com/leviantech/fluxo/rag"`), only
connects that existing search to an agent: implement `Retrieve` over your
store, and `Define` makes it an agent tool, an MCP tool and a REST endpoint.
Retrieval is a tool the model decides to call, not a search run on every
message.

```go
search := fluxorag.Define("search_docs", "Search the product documentation",
    fluxorag.RetrieverFunc(func(ctx context.Context, q fluxorag.Query) ([]fluxorag.Document, error) {
        user, ok := fluxo.AuthenticatedUser[*User](ctx)
        if !ok {
            return nil, fluxo.Unauthorized("sign in to search")
        }
        return store.Search(ctx, user.TenantID, q.Text, q.Limit) // your own search
    }))

tools := []fluxoagent.Tool{fluxoagent.ToolOf(search)} // agent: pass in fluxoagent.Config.Tools
fluxomcp.Add(srv, search)                              // MCP
app.GET("/search", fluxo.Serve(search))                // REST
```

The function trims the query (a blank one is a 400), sets the limit (5 by
default, at most 20) and passes the request's context to `Retrieve`.

- **Identity**: the model writes the `Query`, so it carries only what to search for and how many results. Who is asking, and every access filter, comes from the `context.Context`, as with `fluxo.AuthenticatedUser` above.
- **Errors**: a `fluxo.HTTPError` from `Retrieve`, by value or by pointer, wrapped or not, reaches the caller as it is, so it can answer 403 on purpose. Any other error is logged (`fluxorag: <name>: <err>` by default, or passed to `WithErrorHandler`) and the caller gets 503 `search is temporarily unavailable`, so no backend detail reaches a response or the model. A panic in `Retrieve` is handled the same way: recovered, given to the error handler with its stack, and answered with the same 503.

The full guide is the package's [README](rag/README.md); see
[`examples/rag`](examples/rag/main.go) for a runnable version.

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
- Errors returned after the stream is established are pushed as an `error` event instead of a JSON status response. An `HTTPError` is sent as it is; any other error is logged and sent as `{"message":"Internal server error"}`. With `WithErrorHandler`, the body it returns is sent.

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

// Access gin.Context directly in handlers (*fluxo.Context embeds *gin.Context)
func MyHandler(ctx *fluxo.Context, req MyRequest) (MyResponse, error) {
    // Use any gin.Context method
    clientIP := ctx.ClientIP()
    userAgent := ctx.GetHeader("User-Agent")
    
    return MyResponse{Message: "Hello from gin!"}, nil
}
```

## Context Values
Middleware can hand values to later handlers and to defined functions through
the request's `context.Context`:
- `ctx.SetContextValue(key, value)` puts a value on the request context, for handlers that run after it; read it with `Value(key)` on that `context.Context` (`ctx.Request.Context()` in a handler).
- `ctx.SetAuthenticatedUser(user)` stores the user for `GetAuthenticatedUser` and also on the request context, where `fluxo.AuthenticatedUser[T](ctx)` reads it from any `context.Context`. It reports `false` when no user is set or the user is not a `T`.
- `fluxo.WithAuthenticatedUser(ctx, user)` puts the user on a plain `context.Context`, where there is no request: an MCP context function, a worker that calls an agent, a test that calls a defined function with `Call`. A `nil` user means "no user".

```go
type requestIDKey struct{}

type AuthHeader struct {
    Token     string `header:"X-Token" validate:"required"`
    RequestID string `header:"X-Request-Id"`
}

func Auth(ctx *fluxo.Context, req AuthHeader) error {
    if req.Token != "secret" {
        return fluxo.Unauthorized("invalid token")
    }
    ctx.SetAuthenticatedUser(&User{ID: "u_1", Name: "Ada"})
    ctx.SetContextValue(requestIDKey{}, req.RequestID)
    return nil
}

app.GET("/weather", fluxo.Middleware(Auth), fluxo.Serve(getWeather))

// Inside getWeather (ctx is its context.Context)
user, ok := fluxo.AuthenticatedUser[*User](ctx)
requestID, _ := ctx.Value(requestIDKey{}).(string)
```

## Mounting an http.Handler
`app.Mount(path, h, middleware...)` serves any `http.Handler` for every HTTP
method on `path` and on every path below it, after the given gin middleware.

```go
legacy := http.NewServeMux()
legacy.HandleFunc("/legacy/ping", func(w http.ResponseWriter, r *http.Request) {
    fmt.Fprintln(w, "pong")
})
app.Mount("/legacy", legacy)
```

- The prefix is not stripped: `h` sees the full path (`/legacy/ping` above). Wrap it in `http.StripPrefix("/legacy", h)` if it expects paths relative to the mount point.
- `path` must start with `/`; a trailing `/` is ignored, and mounting at the root panics.
- A route registered on `path` or below it, before or after `Mount`, conflicts with the mount, and Gin panics as it does for any conflicting route.
- Mounted routes are not added to the OpenAPI document.

## Automatic Swagger/OpenAPI
- Enable with `app.WithSwagger("Title", "Version")`
- UI: `http://localhost:8080/docs`
- Spec: `http://localhost:8080/openapi.json`
- **Smart Content-Type Detection**: Automatically detects JSON, Form, and Multipart content types
- **Proper Parameter Documentation**: GET requests show query/path parameters, POST requests show request bodies
- **Full Validation Rules**: All `validate:"..."` tags are documented in the schema
- **Route Groups**: Typed routes registered on an `app.Group`, or on a group nested in it, are listed too. Parameters read by typed middleware of the group are not listed, and neither are routes registered before `WithSwagger`
- **SSE Routes**: `HandleSSE` routes are listed with their parameters and a `text/event-stream` 200 response; the shape of the events is not described
- **Shared Schemas**: Named structs are listed under `components.schemas` and referenced with `$ref`
- **Custom Encodings**: `time.Time` is a `date-time` string, a type with `MarshalText` a string, and a type with its own `MarshalJSON` is left unconstrained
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

## Upgrading to v0.5.0
These defaults changed; check them before upgrading:
- **500 responses** no longer contain the error text: `{"error":"Internal server error"}`. Find the text in the `slog` output. The `error` event of `HandleSSE` changed the same way.
- **A wrapped `HTTPError`** is answered with its own status instead of 500.
- **Fields without a tag** are no longer filled from the query string, path, headers or a form by their Go name. Add `form:"Name"`, `uri:"Name"` or `header:"Name"` where you relied on it, also for file fields.
- **Data after the JSON value** is answered with 400, and a form sent to a type without `form` tags with 415.
- **`ctx.Status(...)`** in a handler now sets the status of the success response; it used to be overwritten with 200. The same goes for `ctx.Redirect(...)` on a non-GET route. A handler that writes its own response no longer gets JSON appended to it.
- **A body the request type does not use** is not read, so invalid JSON in it no longer causes a 400.
- **`/openapi.json`** refers to named structs with `$ref` instead of repeating them.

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

Maintainers: releases are made with the Release workflow, see [`RELEASING.md`](RELEASING.md).
