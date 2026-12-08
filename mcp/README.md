# Fluxo MCP Server (`fluxomcp`)

`github.com/leviantech/fluxo/mcp` serves functions written with
[Fluxo](../README.md)'s `fluxo.Define` as tools of a
[Model Context Protocol](https://modelcontextprotocol.io) server, built on the
official [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) v1.7.0.
The server runs over streamable HTTP, mounted on a Fluxo app next to the REST
routes of the same functions, or over standard input and output for clients
that start it as a subprocess.

**Scope**: tools only, server side only. Resources, prompts and other SDK
features are reachable through `srv.SDK()`; to call MCP servers from an agent,
see the [`agent`](../agent/README.md) module.

The module is at v0: its API may still change, in particular when the MCP SDK's
does. The godoc is the full reference; this README is the guide.

## 📖 Table of Contents
- [Install](#install)
- [Quick Start](#quick-start)
- [Standard Input and Output](#standard-input-and-output)
- [Tools](#tools)
- [Errors](#errors)
- [Authentication and Identity](#authentication-and-identity)
- [Transport Defaults](#transport-defaults)
- [The Underlying SDK Server](#the-underlying-sdk-server)
- [Example](#example)
- [See Also](#see-also)
- [License](#license)

## Install
The module requires Go 1.25.12 or later, like the core.

```bash
go get github.com/leviantech/fluxo/mcp
```

It brings in the core module, `github.com/leviantech/fluxo`, and the MCP SDK.
The package name is `fluxomcp`.

`go get` needs a published version of this module: a tag `mcp/vX.Y.Z` whose
`go.mod` requires a Fluxo core release that includes `fluxo.Define` (a release
later than v0.3.0). To try the module from source before such a version
exists, clone the repository, add `replace` directives pointing at the checkout
to your `go.mod`, and run `go mod tidy`:

```text
replace (
    github.com/leviantech/fluxo => /path/to/fluxo
    github.com/leviantech/fluxo/mcp => /path/to/fluxo/mcp
)
```

Once the module is in your `go.mod`, a program that also imports MCP SDK
packages directly, such as the SDK's `auth` package in
[Authentication and Identity](#authentication-and-identity), gets them into its
own `go.mod` with `go mod tidy`, at the SDK version this module requires. If a
single `go mod tidy` adds both this module and such an import, it may pick the
newest SDK release instead; `go get github.com/modelcontextprotocol/go-sdk@v1.7.0`
sets it back.

## Quick Start
Write the function once with `fluxo.Define`, create the server with
`NewServer`, register the function with `Add`, and serve the server with
`Mount` next to the function's REST route. The name given to `Define` becomes
the tool's name: it must match `^[A-Za-z_][A-Za-z0-9_-]{0,63}$`, and the
description must not be empty. `Define` panics otherwise, which for a
package-level function like this one happens when the program starts.

```go
package main

import (
    "context"
    "crypto/subtle"
    "log"
    "net/http"
    "os"

    "github.com/gin-gonic/gin"
    "github.com/leviantech/fluxo"
    fluxomcp "github.com/leviantech/fluxo/mcp"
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
    token := os.Getenv("MCP_TOKEN")
    if token == "" {
        log.Fatal("set MCP_TOKEN to the bearer token MCP clients must send")
    }

    srv := fluxomcp.NewServer("weather", "1.0.0")
    fluxomcp.Add(srv, getWeather)

    app := fluxo.New()
    app.POST("/weather", fluxo.Serve(getWeather))   // REST
    app.Mount("/mcp", srv.Handler(), bearer(token)) // MCP, behind your auth middleware
    log.Fatal(app.Start(":8080"))
}
```

Run it with the token MCP clients must send:

```bash
MCP_TOKEN=dev-token go run .
```

Point an MCP client at `http://localhost:8080/mcp` with the header
`Authorization: Bearer dev-token`. To see the server answer without a client,
send the protocol's first request yourself:

```bash
curl -i -X POST http://localhost:8080/mcp \
  -H "Authorization: Bearer dev-token" \
  -H "Content-Type: application/json" \
  -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}'
```

The response carries an `Mcp-Session-Id` header, which a client sends on every
later request of the session, and an event whose data is the server's
`initialize` result, naming the server `weather` version `1.0.0`.

- `Handler` serves every request it receives regardless of path, so mount it under a prefix. `Mount` serves it for every HTTP method on `/mcp` and every path below it, after the middleware; see the core README's [Mounting an http.Handler](../README.md#mounting-an-httphandler).
- `Handler` applies no authentication: access control is the middleware on the mount (`bearer` above is any gin middleware). The middleware runs on every HTTP request, so it guards every call. See [Authentication and Identity](#authentication-and-identity) for what a tool can learn about the caller.
- The SDK rejects requests that arrive on a localhost address with a non-localhost `Host` header, as protection against DNS rebinding.

## Standard Input and Output
For clients that start the server as a subprocess, serve it with `RunStdio`
instead:

```go
func main() {
    srv := fluxomcp.NewServer("weather", "1.0.0")
    fluxomcp.Add(srv, getWeather)

    ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
    defer stop()
    if err := srv.RunStdio(ctx); err != nil && ctx.Err() == nil {
        log.Fatal(err)
    }
}
```

`RunStdio` reads the protocol from standard input and writes it to standard
output, as newline-delimited JSON, for one client per process. It runs until
the client disconnects or `ctx` is cancelled; when `ctx` is cancelled it closes
`os.Stdin` and returns `ctx.Err()`, which is why the sample ignores the error
then.

Nothing else in the process may write to standard output while `RunStdio`
runs: a stray `fmt.Println` corrupts the protocol. The standard `log` package
writes to standard error by default, so logging, including the panic logs of
this package, is safe as long as its output is not redirected to standard
output.

## Tools
`Add(srv, f)` registers a `*fluxo.Func[In, Out]` as a tool named `f.Name()` and
described by `f.Description()`. It is a function rather than a method because
Go methods cannot have type parameters.

The tool's input schema is derived from `In`, built from the struct tags:

```go
type SearchIn struct {
    Query string `json:"query" validate:"required,min=3" jsonschema:"Words to search for"`
    Limit int    `json:"limit,omitempty" validate:"omitempty,max=50" jsonschema:"Maximum number of results, 10 if omitted"`
}
```

- `json` names the argument. An argument is **required** in the schema unless its `json` tag has `omitempty` or `omitzero`, whatever its `validate` tag says: above, a client must send `query` and may leave out `limit`.
- An argument the struct has no field for is rejected, because a struct's schema allows no other properties.
- `jsonschema` is the property's description, which is how a model on the client side learns what to pass. A `jsonschema` tag that is empty or begins with `WORD=` cannot be turned into a schema, and `Add` panics.
- `validate` is checked by `f.Call`, the same rules `fluxo.Serve` applies over REST. `form`, `header` and `uri` tags only matter to `fluxo.Serve`.

Each call goes through these steps, and the first that fails ends the call with
a [tool error result](#errors):
1. The SDK checks the arguments against the input schema.
2. The server's context function runs, if one is set (see [Authentication and Identity](#authentication-and-identity)).
3. `f.Call` validates the arguments against their `validate` tags and runs the function.

On success the output is sent both as structured content and as its JSON text.

`Add` panics, with a message beginning `fluxomcp: Add`, when:
- `f` is nil;
- a tool with the same name is already registered on the server;
- the SDK rejects the tool, for example because `In` does not yield an object schema or a `jsonschema` tag is invalid. `In` must be a struct, a map, or a pointer to one of those, because MCP requires an object schema.

These are programming errors, caught when the server is built at startup.

A search function built with `fluxorag.Define` (package `rag` of the core
module) is such a function too: `fluxomcp.Add(srv, search)` makes the
application's own search an MCP tool that takes `query` and an optional
`limit` and returns the matching documents. See the
[`fluxorag` guide](../rag/README.md).

## Errors
Every failure of a call is reported to the client as a **tool error result**,
never as a protocol error, whatever the error's type: invalid arguments, a
validation failure, a context-function error, an error the function returns,
and a panic all reach the client as a result with `isError` set and the error's
text as content. A model on the client side sees the text and can react to it.

The text follows one rule:
- If the error is a `fluxo.HTTPError` itself (value or pointer), including a validation failure (`Validation failed: ...`), the text is its `Message` alone, without the HTTP status: the call was never HTTP.
- Any other error, including one that wraps an `HTTPError`, is sent with its full `Error()` text. Write errors a client may read: a database error returned as it is reaches the client as it is.
- An error whose `Error` method panics, such as a typed-nil `*fluxo.HTTPError`, is reported with a fixed text instead of ending the process.

The error stays reachable with `errors.Is` and `errors.As` in your own code;
only the text crosses the wire.

A **panic** in the function or in the context function is recovered. The
client gets `tool "<name>" panicked: <value>`, without a stack trace; the server
logs the panic value with its stack through the standard `log` package,
prefixed `fluxomcp: tool "<name>" panicked: `.

## Authentication and Identity
Authentication is the middleware on the mount: `Handler` applies none. What a
tool can learn about the caller follows from how the SDK runs calls.

**A tool sees the opening request's context.** Over streamable HTTP, the SDK
runs every call of an MCP session under the context of the HTTP request that
opened the session, not that of the call. Values that middleware stores on the
request context (with `SetContextValue`, for example) therefore reach a tool as
they were on that opening request, never as they are on the current call.

**The authenticated user is cleared.** Because the opening request's user may
be someone else's, the server removes the authenticated user from the tool's
context before every call: `fluxo.AuthenticatedUser` reports `false` in a tool,
even when the middleware called `SetAuthenticatedUser`, unless the context
function sets the user.

**Per-call identity comes from `WithContextFunc`.** The context function runs
on every call, after the schema check and before the Fluxo function, and
builds the context the function receives. It gets the call's own data in
`extra`, which is never nil:
- `extra.Header`: the HTTP headers of the call;
- `extra.TokenInfo`: the verified bearer token, set when the handler is wrapped with the SDK's `auth.RequireBearerToken`.

Both are nil for calls that did not arrive over HTTP (stdio). Store the
identity with `fluxo.WithAuthenticatedUser`, and take it from an authenticated
source, never from a header the client chooses:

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
fluxomcp.Add(srv, getWeather)

app.Mount("/mcp", auth.RequireBearerToken(verifyToken, nil)(srv.Handler()))
```

`lookupUser` stands for your own lookup of the user by id, and `verifyToken` is
an `auth.TokenVerifier`: it checks the token and returns an `*auth.TokenInfo`
with the user's id. The SDK rejects a `TokenInfo` without an
`Expiration` unless `auth.RequireBearerTokenOptions.AllowMissingExpiration` is
set. The tool then reads the user as it does over REST:

```go
user, ok := fluxo.AuthenticatedUser[*User](ctx)
```

If the context function returns an error, or a nil context, the call ends with
a tool error result carrying that error's text (or
`fluxomcp: context function returned a nil context`), and the Fluxo function
is not called. Any other per-call value, such as a tenant, belongs in the
context function as well.

## Transport Defaults
`Handler` serves the server over the MCP streamable HTTP transport with the
SDK's default options. That means:
- Sessions are stateful and held in this process's memory, so several instances behind a load balancer need sticky routing.
- Idle sessions are never closed (no session timeout).
- No cross-origin protection is applied.
- Each call of `Handler` returns a new handler with its own sessions, so call it once and mount the result.

For other settings, build the handler from the SDK directly. The tools added
with `Add` are on `srv.SDK()`, and the options are the SDK's
`mcp.StreamableHTTPOptions`:

```go
h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv.SDK() },
    &mcp.StreamableHTTPOptions{SessionTimeout: 30 * time.Minute})
app.Mount("/mcp", http.NewCrossOriginProtection().Handler(h), bearer(token))
```

This closes sessions idle for 30 minutes and rejects cross-origin browser
requests with the standard library's `http.CrossOriginProtection`. Among the
SDK's other options, `Stateless: true` serves each request without a session,
which needs no sticky routing but rules out requests from the server to the
client.

## The Underlying SDK Server
`srv.SDK()` returns the underlying `*mcp.Server`, for anything this package does
not wrap: resources, prompts, other transports and server settings. For
example, a prompt:

```go
srv.SDK().AddPrompt(&mcp.Prompt{Name: "forecast", Description: "Ask for a short forecast"},
    func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
        return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{
            {Role: "user", Content: &mcp.TextContent{Text: "Give a one-line forecast for Oslo."}},
        }}, nil
    })
```

Tools added to the SDK server directly are plain SDK tools: they bypass the
duplicate-name check of `Add`, the context function, the clearing of the
authenticated user and the error handling described above.

## Example
[`examples/server`](examples/server/main.go) serves two functions,
`get_weather` and `celsius_to_fahrenheit`, over REST (`/weather` and `/convert`)
and as MCP tools at `/mcp`, behind a bearer token read from `MCP_TOKEN`. Its
context function copies an `X-Tenant` header into the tool's context, for
demonstration only: a real server takes such values from an authenticated
source. From this directory:

```bash
MCP_TOKEN=dev-token go run ./examples/server              # HTTP on :8080
MCP_TOKEN=dev-token go run ./examples/server -addr :9090  # another address
go run ./examples/server -stdio                           # standard input and output
```

`curl "http://localhost:8080/weather?city=Oslo"` answers over REST; MCP clients
connect to `http://localhost:8080/mcp` with `Authorization: Bearer dev-token`.

## See Also
- [Fluxo](../README.md): the core framework, `fluxo.Define`, `fluxo.Serve`, binding, validation, context values and `Mount`.
- [`fluxoagent`](../agent/README.md): give the same functions to an LLM agent as tools. An agent built with it can also use a remote MCP server, such as one built with this module, through ADK's `mcptoolset` in `Config.Toolsets`.

## License
MIT — see [`LICENSE`](../LICENSE).
