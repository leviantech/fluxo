# Fluxo Agents (`fluxoagent`)

`github.com/leviantech/fluxo/agent` gives functions written with
[Fluxo](../README.md)'s `fluxo.Define` to an LLM agent as tools, and runs that
agent: as a streaming chat endpoint (Server-Sent Events) on a Fluxo app, or from
your own Go code. It is built on Google's
[Agent Development Kit (ADK) for Go](https://github.com/google/adk-go) v2.3.0
and uses ADK's own types for models, sessions, tools and toolsets, so a model or
a session store that works with ADK works here.

The module is at v0: its API may still change, in particular when ADK's does.
The godoc is the full reference; this README is the guide.

## 📖 Table of Contents
- [Install](#install)
- [Quick Start](#quick-start)
- [The Event Stream](#the-event-stream)
- [Models](#models)
- [Tools](#tools)
- [Sessions and Users](#sessions-and-users)
- [Calling the Agent from Go](#calling-the-agent-from-go)
- [Two Kinds of Context](#two-kinds-of-context)
- [Errors and What Reaches the Client](#errors-and-what-reaches-the-client)
- [Going Further with ADK](#going-further-with-adk)
- [Example](#example)
- [See Also](#see-also)
- [License](#license)

## Install
The module requires Go 1.26.6 or later, because ADK does.

```bash
go get github.com/leviantech/fluxo/agent
```

It brings in the core module, `github.com/leviantech/fluxo`, and ADK. The
package name is `fluxoagent`.

`go get` needs a published version of this module: a tag `agent/vX.Y.Z` whose
`go.mod` requires a Fluxo core release that includes `fluxo.Define` (a release
later than v0.3.0). To try the module from source before such a version
exists, clone the repository, add `replace` directives pointing at the checkout
to your `go.mod`, and run `go mod tidy`:

```text
replace (
    github.com/leviantech/fluxo => /path/to/fluxo
    github.com/leviantech/fluxo/agent => /path/to/fluxo/agent
)
```

Once the module is in your `go.mod`, a program that also imports ADK packages
directly, such as `model/gemini` in the quick start below, gets them into its
own `go.mod` with `go mod tidy`, at the ADK version this module requires. If a
single `go mod tidy` adds both this module and such an import, it may pick the
newest ADK release instead; `go get google.golang.org/adk/v2@v2.3.0` sets it
back.

## Quick Start
Write the function once with `fluxo.Define`, turn it into a tool with `ToolOf`,
build the agent with `New`, and serve it with `Chat`. The same function stays a
REST endpoint through `fluxo.Serve`. The name given to `Define` becomes the
tool's name: it must match `^[A-Za-z_][A-Za-z0-9_-]{0,63}$`, and the
description must not be empty. `Define` panics otherwise, which for a
package-level function like this one happens when the program starts.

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

Run it with a Gemini API key in the environment and send a message:

```bash
export GOOGLE_API_KEY=...   # or GEMINI_API_KEY
go run .
```

```bash
curl -N -X POST http://localhost:8080/chat -H "Content-Type: application/json" \
  -d '{"message":"How warm is it in Oslo?"}'
```

As shown, `/chat` has no authentication and every caller runs as the same
user; read [Sessions and Users](#sessions-and-users) before exposing it.

The answer is a stream of events. The reply text, and how it is cut into
`delta` events, depend on the model; the rest looks like this:

```text
event: session
data: {"session_id":"3f9a0c1e5b7d4e2f8a6c0b1d2e3f4a5b","new":true}

event: tool_call
data: {"name":"get_weather","arguments":{"city":"Oslo"}}

event: tool_result
data: {"name":"get_weather","result":{"city":"Oslo","temp_c":3}}

event: delta
data: {"text":"It is 3 °C in Oslo"}

event: delta
data: {"text":" right now."}

event: done
data: {}
```

To continue the conversation, send the `session_id` back:

```bash
curl -N -X POST http://localhost:8080/chat -H "Content-Type: application/json" \
  -d '{"message":"And in Jakarta?","session_id":"3f9a0c1e5b7d4e2f8a6c0b1d2e3f4a5b"}'
```

`POST /weather` with `{"city":"Jakarta"}` still answers as a plain REST
endpoint, and with `WithSwagger` both routes appear at `/docs`: `/chat` with
`ChatRequest` as its body and a `text/event-stream` response.

## The Event Stream
`Chat` returns a Gin handler built on `fluxo.HandleSSE`. Its body is a
`ChatRequest`:

```json
{"message": "What's the weather in Oslo?", "session_id": "<optional>"}
```

The body is bound and validated like any Fluxo handler: a missing or empty
`message` is a plain 400 JSON response, sent before any stream is opened. Otherwise the
response is a stream of Server-Sent Events, each named after its kind and
carrying JSON:

| Event | Payload | Meaning |
|---|---|---|
| `session` | `{"session_id":"<id>","new":true}` | First event: the session the run uses, and whether it was just created |
| `delta` | `{"text":"<chunk>"}` | A piece of the reply text |
| `tool_call` | `{"name":"<tool>","arguments":{...}}` | The model called a tool |
| `tool_result` | `{"name":"<tool>","result":{...}}` | What the tool returned; a tool error is `{"error":"<message>"}` |
| `done` | `{}` | Last event of a run that finished |
| `error` | `{"message":"<client-safe message>"}` | Last event of a run that failed |

- Every stream ends with exactly one `done` or `error`, and nothing follows an `error`.
- A run that fails before it has a session sends only the `error` event: a message of only whitespace, an empty user id from `WithUserID`, or a failure of the session service.
- `delta`, `tool_call` and `tool_result` events interleave: the model may write some text, call tools, and then write the rest of its answer.
- The message of an `error` event never carries internal error text; see [Errors and What Reaches the Client](#errors-and-what-reaches-the-client).

**What a client does with `session_id`**: it starts a conversation by omitting
`session_id`, and continues it by sending back the id of the latest `session`
event. A client cannot choose its own id. An id that is unknown, expired, or
belongs to another user starts a new session with a fresh server-generated id,
reported with `"new":true`, so a client should always keep the id of the latest
`session` event rather than the one it sent.

## Models
`Config.Model` is any ADK `model.LLM` (package `google.golang.org/adk/v2/model`).
Among others, ADK ships implementations for Gemini and for OpenAI-compatible
endpoints.

### Gemini
`google.golang.org/adk/v2/model/gemini`:

```go
// A nil config reads the API key from GOOGLE_API_KEY or GEMINI_API_KEY
// (GOOGLE_API_KEY wins when both are set).
llm, err := gemini.NewModel(ctx, "gemini-2.5-flash", nil)
```

The third argument is a `*genai.ClientConfig` (package
`google.golang.org/genai`) for anything the environment does not set. For
Vertex AI instead of the Gemini API, set `GOOGLE_GENAI_USE_VERTEXAI=true` with
`GOOGLE_CLOUD_PROJECT` and `GOOGLE_CLOUD_LOCATION`; the client then uses
application default credentials.

### OpenAI-compatible endpoints
`google.golang.org/adk/v2/model/openaimodel`:

```go
llm, err := openaimodel.NewModel(ctx, os.Getenv("LLM_MODEL"), &openaimodel.ClientConfig{
    APIKey:  os.Getenv("LLM_API_KEY"),
    BaseURL: os.Getenv("LLM_BASE_URL"), // the API root, version included, for example ending in /v1
})
```

Read ADK's own documentation of this package before relying on it:
- It is marked **experimental**: its behavior may change, or it may be removed.
- It speaks the OpenAI **Responses API**: requests go to `responses` under the base URL, so `/v1/responses` for a base URL ending in `/v1`, as the client's default does. An endpoint that only offers Chat Completions (`/v1/chat/completions`) does not work with it.
- An empty `APIKey` or `BaseURL` falls back to `OPENAI_API_KEY` or `OPENAI_BASE_URL`, read by the `openai-go` client the package uses.
- `NewModel` fails only when the model name is empty. A wrong key or URL shows up on the first run, which ends with an `error` event.

After adding the import, run `go mod tidy` to record the `openai-go` dependency.

## Tools
`ToolOf(f)` turns a `*fluxo.Func[In, Out]` into a `Tool` with the function's
name and description; pass it in `Config.Tools`. The model sees a JSON schema
inferred from `In` and `Out`, built from the struct tags:

```go
type SearchIn struct {
    Query string `json:"query" validate:"required,min=3" jsonschema:"Words to search for"`
    Limit int    `json:"limit,omitempty" validate:"omitempty,max=50" jsonschema:"Maximum number of results, 10 if omitted"`
}
```

- `json` names the argument. An argument is **required** in the schema unless its `json` tag has `omitempty` or `omitzero`, whatever its `validate` tag says: above, the model must supply `query` and may leave out `limit`.
- An argument the struct has no field for is rejected, because a struct's schema allows no other properties.
- `jsonschema` is the field's description, which is how the model learns what to pass. A `jsonschema` tag that is empty or begins with `WORD=` cannot be turned into a schema; `New` then returns the error.
- `validate` is checked by `f.Call` before the function runs, the same rules `fluxo.Serve` applies over REST.
- `In` must be a struct, a map, or a pointer to one of those (ADK requires an object). `form`, `header` and `uri` tags only matter to `fluxo.Serve`.

Each call goes through `f.Call`: ADK first checks the arguments against the
schema, then `Call` validates them and runs the function. The function receives
ADK's tool context as its `context.Context`, which carries the values of the
context the run was started with (for `Chat`, the request's context).

**What the model sees when a tool fails**: an error is not a failed run. It
goes back to the model as the tool's result, `{"error":"<message>"}`, so the
model can react to it, for example by asking the user for a different city.
This covers a schema failure, a validation failure (`Validation failed: ...`)
and any error the function returns. If the error is a `fluxo.HTTPError` itself,
the message is its `Message` alone, without the `HTTP <status>: ` prefix; any
other error, including one that wraps an `HTTPError`, is sent with its full
`Error()` text. An error whose `Error` method panics, such as a typed-nil
`*fluxo.HTTPError`, is reported with a fixed text instead of ending the
process.

A **panic** in the function is recovered and reported to the model the same
way, as `tool "<name>" panicked: <value>`, without a stack trace. The panic
value and its stack are logged with the standard `log` package, prefixed
`fluxoagent: tool "<name>" panicked: `.

**Startup checks**: `ToolOf` never panics. A function that cannot be a tool
keeps its error in the `Tool`, and `New` returns it, prefixed with the
function's name. `New` also returns an error when `Name` or `Model` is missing,
when two entries of `Tools` and `ADKTools` share a name, or for a nil or zero
entry.

### ADK tools and toolsets
`Config.ADKTools` takes tools built with ADK directly, for example with
`functiontool`:

```go
now, err := functiontool.New(functiontool.Config{Name: "now", Description: "Current time in UTC"},
    func(ctx agent.Context, _ struct{}) (map[string]any, error) {
        return map[string]any{"utc": time.Now().UTC().Format(time.RFC3339)}, nil
    })
if err != nil {
    log.Fatal(err)
}

a, err := fluxoagent.New(fluxoagent.Config{
    // ...
    Tools:    []fluxoagent.Tool{fluxoagent.ToolOf(getWeather)},
    ADKTools: []tool.Tool{now},
})
```

These tools are not wrapped by `ToolOf` and keep ADK's own handling: an error
is reported with its full `Error()` text, even a `fluxo.HTTPError`, and a panic
is reported with its stack trace, which then also reaches the client in
`tool_result`.

`Config.Toolsets` takes ADK toolsets unchanged, for example the tools of a
remote MCP server through `google.golang.org/adk/v2/tool/mcptoolset`:

```go
remote, err := mcptoolset.New(mcptoolset.Config{
    Endpoint: os.Getenv("TOOLS_MCP_URL"),
    Auth:     auth.StaticToken(os.Getenv("TOOLS_MCP_TOKEN")), // for a server behind bearer authentication
})
if err != nil {
    log.Fatal(err)
}

a, err := fluxoagent.New(fluxoagent.Config{
    // ...
    Toolsets: []tool.Toolset{remote},
})
```

A remote server behind bearer authentication, as the samples of
[`fluxomcp`](../mcp/README.md) are, needs credentials on the toolset:
`mcptoolset.Config.Auth` takes an `auth.CredentialProvider` from
`google.golang.org/adk/v2/auth`, applied to every request the toolset sends.
`auth.StaticToken(token)` sends `Authorization: Bearer <token>`. `Auth` needs a
streamable HTTP transport, which `Endpoint` builds. Without authentication on
the server, leave `Auth` out.

ADK resolves a toolset's tools on each model call, so `New` cannot check their
names against `Tools` and `ADKTools`. A Fluxo MCP server built with `fluxomcp`
can be such a remote server.

### Retrieval (RAG)
To let the agent search your own documents, wrap the search you already have
with `fluxorag.Define` from the core module's `rag` package and pass the
result to `ToolOf` like any other function:

```go
search := fluxorag.Define("search_docs", "Search the product documentation",
    fluxorag.RetrieverFunc(func(ctx context.Context, q fluxorag.Query) ([]fluxorag.Document, error) {
        user, ok := fluxo.AuthenticatedUser[*User](ctx) // identity from the context, never from q
        if !ok {
            return nil, fluxo.Unauthorized("sign in to search")
        }
        return store.Search(ctx, user.TenantID, q.Text, q.Limit)
    }))

a, err := fluxoagent.New(fluxoagent.Config{
    // ...
    Tools: []fluxoagent.Tool{fluxoagent.ToolOf(search)},
})
```

This is retrieval as a tool: the model decides when to search, and the
documents it gets back appear in the `tool_result` event. ADK's conversation
memory (`memory.Service`) is a different thing. See the
[`fluxorag` guide](../rag/README.md) for limits, errors and citations.

## Sessions and Users
A session holds the history of one conversation. Session ids are generated by
the server (32 hex characters) and unguessable: `Chat`, `Stream` and `Ask`
never create a session under an id the caller supplies. An empty or unknown id,
or one that belongs to another user, starts a new session with a fresh id.

### Users
Sessions belong to a user: a session id is only continued for the user it was
created for. Without `WithUserID`, every `Chat` request runs as
`fluxoagent.AnonymousUserID` (`"anonymous"`), so all callers share one user: a
conversation is then kept apart from others only by its session id, and
model-context keys with the `user:` prefix are shared by every caller. When the
app has users, pass `WithUserID` with a function that reads the user your
authentication middleware stored. Below, `Auth` stands for that middleware: a
`fluxo.Middleware` function that verifies the caller and stores a `*User` with
`SetAuthenticatedUser`. [`examples/chat`](examples/chat/main.go) has a runnable
`Auth` and `User`, and the core README's
[Context Values](../README.md#context-values) explains how such values reach
handlers and functions.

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

If the function returns `""`, `Chat` treats it as a bug in the application's
authentication, not as an anonymous user: the response is a single `error`
event with `GenericErrorMessage`, the error handler receives the error, and the
model is not called. Take the id from what authentication verified, never from a
header or field the client chooses.

### Storage
`Config.Sessions` is the ADK `session.Service` that stores sessions. The
default, `session.InMemoryService()`, is for development: its sessions live in
the process's memory, are lost on restart, are not shared between instances,
and are never trimmed, so every conversation `Chat` starts stays in memory for
the life of the process. For production set another `session.Service`; ADK
ships one backed by a relational database (`session/database`) and one backed
by Vertex AI (`session/vertexai`).

A session id given to `Chat`, `Stream` or `Ask` is looked up with the service's
`Get`. ADK has no typed "not found" error, so any failure of that `Get` is read
as "unknown session" and a new session is started, except when the request's
context is already done, which ends the run with an error.

### Sessions from Go code
`NewSession(ctx, userID)` creates an empty session and returns its id. Each
`Stream` or `Ask` call without a session id is a one-shot conversation; a
multi-turn conversation calls `NewSession` once and passes the id to every call
(see [Calling the Agent from Go](#calling-the-agent-from-go)).

A one-shot `Ask`, one whose session id is empty or unknown, leaves no session
behind: `Ask` never returns the id of the session it had to create, so nobody
could continue it, and it deletes that session when the run ends (best effort).
A session passed in by id is never deleted. `Stream` reports the id in its
`session` event and does not delete anything.

### Runs interrupted during a tool call
When a run ends abnormally while a tool call is in flight (the run fails, the
client disconnects, the `ctx` is cancelled, or the consumer of `Stream` stops
early), the call is answered in the session with
`{"error":"the tool call was interrupted"}`, written the way ADK writes a tool's
response. The next turn of that session then works, and the model knows the
call did not complete; without the answer, model providers reject the history.
The consumer waits for this repair before `Stream` returns, a few seconds at
most, with a context detached from `ctx`'s cancellation. It is best effort: a
failure of the session service is logged with the standard `log` package, not
reported to the consumer.

Cases that remain:
- A run that ends with `done` is never repaired: what it leaves open, ADK left open on purpose.
- Calls of long-running tools are never answered by the repair, since they wait for an answer by design.
- A delegation to an ADK task agent (an `llmagent.ModeTask` sub-agent of an agent given to `Wrap`) is left open once the task has started, because ADK resumes the task on the next turn. A delegation cut off before its task started is answered like any other call.
- A process that dies during a tool call leaves the call unanswered. A model provider may then reject the session's next turn, and the client needs a new session.

## Calling the Agent from Go
`Stream`, `Ask` and `NewSession` run the agent without HTTP, for example from a
usecase, a worker or a test:

```go
func weatherChat(ctx context.Context, a *fluxoagent.Agent, userID string) error {
    id, err := a.NewSession(ctx, userID)
    if err != nil {
        return err
    }

    reply, err := a.Ask(ctx, userID, id, "How warm is it in Oslo?") // text of the final reply
    if err != nil {
        return err
    }
    fmt.Println(reply)

    reply, err = a.Ask(ctx, userID, id, "And in Jakarta?") // same conversation
    if err != nil {
        return err
    }
    fmt.Println(reply)

    for e := range a.Stream(ctx, userID, id, "Which one is warmer?") {
        switch e.Kind {
        case fluxoagent.KindDelta:
            fmt.Print(e.Text)
        case fluxoagent.KindError:
            return e.Err // the full error; e.Payload() is the client-safe form
        }
    }
    return nil
}
```

`Ask` returns the text of the model's last turn, the reply that follows the
last tool call, and the full error of a failed run. `Stream` returns an
`iter.Seq[fluxoagent.Event]` that yields what happens, as it happens:

| `Event.Kind` | Fields set |
|---|---|
| `KindSession` | `SessionID`, `NewSession` |
| `KindDelta` | `Text` |
| `KindToolCall` | `ToolName`, `Args` |
| `KindToolResult` | `ToolName`, `Result` |
| `KindDone` | none |
| `KindError` | `Err` |

- The kinds are the event names of the wire format, and `Event.Payload()` returns the JSON body `Chat` sends for an event.
- `Err` is the full error, for server-side use; it may contain internal details. `Payload()` is the client-safe form.
- The first event is `KindSession`, except for a blank or whitespace-only message (a single `KindError` whose error is `fluxo.BadRequest("message is required")`, without touching the session service or the model) or a failure to create the session. Exactly one `KindDone` or `KindError` is the last event.
- A model failure that ADK reports as an event rather than an error (a response with an error code, such as a safety block or a truncated answer) ends the run with a `KindError` whose error names the code and message; reply text of that response not yet sent is sent first.
- Values carried by `ctx` reach the tools, and cancelling `ctx` ends the run with a `KindError`. If the consumer stops iterating, the run stops: the model is not called again and no further tool runs.
- `Args` and `Result` are copies at the top level: changing their keys does not change the session history, but nested maps and slices are shared with it.

### Writing your own handler
`Forward(stream, events)` writes events to a `*fluxo.SSEStream` exactly as
`Chat` does, for an application that keeps the agent behind a usecase and
writes its own handler with `fluxo.HandleSSE`. Two things `Chat` does for you
then become yours:
- `Forward` sends each event's `Payload`, so the full error of an `error` event is not sent anywhere. Read `Event.Err` on the way through to log it.
- `Forward` returns an error when a `Send` fails (the client has gone, or an event's JSON cannot be encoded). Do not return that error from the `HandleSSE` function: `HandleSSE` would send it to the client as `{"message":"Stream error: <error text>"}`, which is not client-safe. Log it, send an `error` event with `GenericErrorMessage`, and return `nil`.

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

`Forward` returns `nil` after it has sent a `done` or an `error` event, and
stops reading there. When a `Send` fails it stops reading too, which stops a
run made by `Stream`.

## Two Kinds of Context
An agent run has two places to put per-request data, and they are not
interchangeable:

| | Go `context.Context` | Model context |
|---|---|---|
| Set with | middleware (`SetContextValue`, `SetAuthenticatedUser`), or the `ctx` passed to `Stream` / `Ask` (`fluxo.WithAuthenticatedUser` puts the user on it) | `WithModelContext` (`Stream` / `Ask`), `WithModelContextFunc` (`Chat`) |
| Read by | tool code | the instruction's `{key}` placeholders, and so the model |
| Seen by the model | no | yes, and it can repeat it |
| Lifetime | the request | stored in the session; stays for later turns until overwritten |
| Use for | identity, tenant, anything that must not be forged | the user's name, role, locale |

Model context fills the placeholders of `Config.Instruction` (`Auth` and `User`
are as in [Users](#users)):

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

From Go code, pass both explicitly:

```go
ctx = fluxo.WithAuthenticatedUser(ctx, user) // for tools; the model never sees it
reply, err := a.Ask(ctx, user.ID, sessionID, "What should I wear today?",
    fluxoagent.WithModelContext(map[string]any{"user_name": user.Name})) // for the model
```

Rules for model context:
- **Never put secrets in it**, nor anything that must not be forged, such as the identity tools act on. The model sees the values and can repeat them, and they are stored with the session.
- The values are written to the session state before the run, and stay for later turns of the same session until a later `WithModelContext` overwrites them. Keys with ADK's prefixes have their own scope: `user:` is shared by all sessions of the user, `app:` by all users of the agent, and `temp:` is discarded when the run ends. Under the anonymous user, `user:` keys are shared by every caller.
- A `{key}` the instruction uses that is neither in the model context nor in the session state ends the run with an `error` event before the model is called. The full error says to pass the key with `WithModelContext`; the client gets `GenericErrorMessage`. Write `{key?}` for an optional value.
- Several `WithModelContext` options merge, a later one winning for a key both set. A nil or empty map changes nothing.

**Literal braces**: any identifier in braces in the instruction is a
placeholder, even one meant literally. `{{city}}` is not an escape and is read
as `{city}`, so an instruction that shows `{city}` as an example fails every
run, with an error that does not name the key. (An identifier starts with a
letter or an underscore and goes on with letters, digits and underscores,
optionally after `user:`, `app:` or `temp:`.) `{artifact.notes}` is a
placeholder too: ADK loads that artifact for it, and since the runner `New`
builds has no artifact service, every run fails, even with a trailing `?`.
Braces around anything else, such as `{"city": "Oslo"}` or `{1st}`, are left
alone. For a prompt that needs literal braces, see
[Going Further with ADK](#going-further-with-adk).

## Errors and What Reaches the Client
**Error events are client-safe.** The message of an `error` event is the
`Message` of the `fluxo.HTTPError` the run's error is or wraps (a message you
meant for clients), and otherwise the fixed `fluxoagent.GenericErrorMessage`
(`"the agent could not complete the request"`). Internal error text, such as a
model provider or database error, never reaches the client.

**The full error goes to the error handler.** `WithErrorHandler` sets the
function `Chat` calls with it, at most once per request: with the run's error
before the `error` event is sent, or, if sending an event fails first, with
that failure (the stream then ends with an `error` event carrying
`GenericErrorMessage` if it still can).

```go
fluxoagent.Chat(a, fluxoagent.WithErrorHandler(func(c *fluxo.Context, err error) {
    if errors.Is(err, context.Canceled) {
        return // the client went away
    }
    slog.Error("chat failed", "path", c.FullPath(), "err", err)
}))
```

The handler receives every error, including `context.Canceled`. The default
writes the error with the standard `log` package as `fluxoagent: chat: <error>`,
and logs nothing when the error is `context.Canceled`, when the request's
context is already done, or when the error is a client's own fault: one that is
or wraps a `fluxo.HTTPError` with a status below 500, such as the 400 of a
whitespace-only message.

**Tool activity is visible to the client by default.** `tool_call` carries the
arguments the model passed, and `tool_result` what the tool returned, including
the text of an error it returned. A panic in a tool passed through
`Config.ADKTools` reaches `tool_result` with ADK's stack trace (tools made with
`ToolOf` report a panic without it). `WithEventFilter` sees every `delta`,
`tool_call` and `tool_result` event before it is sent, and sends the event it
returns in its place, or nothing when it reports `false`:

```go
fluxoagent.Chat(a, fluxoagent.WithEventFilter(func(e fluxoagent.Event) (fluxoagent.Event, bool) {
    switch e.Kind {
    case fluxoagent.KindToolCall:
        return e, false // hide the call
    case fluxoagent.KindToolResult:
        return fluxoagent.Event{Kind: e.Kind, ToolName: e.ToolName}, true // the tool's name only, result {}
    }
    return e, true
}))
```

`session`, `done` and `error` events never pass through the filter and are
always sent, so a stream still starts with `session` and ends with exactly one
`done` or `error`; an event the filter returns with one of those kinds is
dropped. The filter changes only what the client receives: the model and the
session history are unaffected.

## Going Further with ADK
- **`Wrap`** runs an agent built with ADK itself (a workflow agent, or an LLM agent with options `Config` lacks) with the same `Stream`, `Ask`, `NewSession` and `Chat`. The ADK app name is the agent's name, and `WithSessions` sets the session service (default: a new in-memory one). Build a root LLM agent you pass to `Wrap` with `Mode: llmagent.ModeChat`, as `New` does; otherwise ADK sets the mode itself on the agent's first runs without synchronization, a data race if those runs arrive concurrently. A `Tool` made by `ToolOf` is accepted only by `Config.Tools`; an agent built with ADK takes ADK tools.

  An instruction with literal braces needs this route: ADK's `InstructionProvider` does no substitution.
  ```go
  root, err := llmagent.New(llmagent.Config{
      Name:  "formatter",
      Model: llm,
      Mode:  llmagent.ModeChat,
      InstructionProvider: func(agent.ReadonlyContext) (string, error) {
          return "Answer in the form {city}: {temp_c} °C.", nil // sent as written
      },
  })
  if err != nil {
      log.Fatal(err)
  }
  a, err := fluxoagent.Wrap(root)
  ```
- **`New`** builds a chat-mode root agent (`llmagent.ModeChat`), so it can serve concurrent runs from the start. That suits a root agent or a chat sub-agent reached by transfer, but not a task or single-turn agent such as a workflow node; build one of those with ADK and use `Wrap`.
- **`a.ADK()`** returns the underlying ADK agent and runner, for anything this package does not cover. The runner's app name is the agent's name, and it uses the session service given to `New` or `Wrap`.
- **Toolsets** such as remote MCP servers go in `Config.Toolsets`; see [ADK tools and toolsets](#adk-tools-and-toolsets).

## Example
[`examples/chat`](examples/chat/main.go) serves `get_weather` over REST and
gives it to a Gemini agent whose `/chat` endpoint is behind a demo bearer-token
middleware. It uses `WithUserID` and `WithModelContextFunc` with the
authenticated user, and its instruction greets the user by name. From this
directory:

```bash
export GOOGLE_API_KEY=...              # or GEMINI_API_KEY
export GEMINI_MODEL=gemini-2.5-flash   # optional; this is the default
go run ./examples/chat
```

For Vertex AI instead, set `GOOGLE_GENAI_USE_VERTEXAI=true` with
`GOOGLE_CLOUD_PROJECT` and `GOOGLE_CLOUD_LOCATION`. The demo accepts two tokens,
`demo-token-ada` and `demo-token-lin`:

```bash
curl -N -X POST http://localhost:8080/chat -H "Content-Type: application/json" \
  -H "Authorization: Bearer demo-token-ada" -d '{"message":"How warm is it in Oslo?"}'
curl -X POST http://localhost:8080/weather -H "Content-Type: application/json" -d '{"city":"Jakarta"}'
```

Swagger UI is at `http://localhost:8080/docs`.

## See Also
- [Fluxo](../README.md): the core framework, `fluxo.Define`, `fluxo.Serve`, binding, validation, SSE and context values.
- [`fluxomcp`](../mcp/README.md): serve the same functions as tools of an MCP server.

## License
MIT — see [`LICENSE`](../LICENSE).
