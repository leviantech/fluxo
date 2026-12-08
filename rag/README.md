# Fluxo Retrieval (`fluxorag`)

`github.com/leviantech/fluxo/rag` connects the search an application already
has to an agent. In an application built on [Fluxo](../README.md), the
retrieval pipeline (ingestion, chunking, embeddings, the vector store) is built
and maintained by the application's engineers. This package is only the
connection between that search and an agent: you implement one method,
`Retrieve`, over your store, and `fluxorag.Define` turns it into a
`fluxo.Define` function that is an [agent](../agent/README.md) tool, an
[MCP](../mcp/README.md) tool and a REST endpoint, one line each.

**What it is not**: it does not ingest, chunk, embed or store anything, and it
ships no vector store client. Retrieval is a tool the model decides to call;
it does not search automatically on every message.

The package is new and its API may still change. The godoc is the full
reference; this README is the guide.

## 📖 Table of Contents
- [Install](#install)
- [Quick Start](#quick-start)
- [Query and Document](#query-and-document)
- [Limits](#limits)
- [Identity and Access](#identity-and-access)
- [Errors](#errors)
- [Showing Sources](#showing-sources)
- [Custom Inputs](#custom-inputs)
- [Example](#example)
- [License](#license)

## Install
The package is part of the core module, `github.com/leviantech/fluxo`, and
adds no dependency to it. The package name is `fluxorag`:

```go
import fluxorag "github.com/leviantech/fluxo/rag"
```

`go get github.com/leviantech/fluxo` brings it in once a core release includes
it: a release later than v0.3.0, which does not exist yet. To try the package
from source before then, clone the repository, add a `replace` directive
pointing at the checkout to your `go.mod`, and run `go mod tidy`:

```text
replace github.com/leviantech/fluxo => /path/to/fluxo
```

To give the function to an agent or an MCP server you also need the
[`agent`](../agent/README.md#install) or [`mcp`](../mcp/README.md#install)
module, each with its own install steps.

## Quick Start
Implement `Retriever` over your own store (pgvector, Qdrant, Elasticsearch,
plain SQL: whatever the application already has), then wrap it with `Define`:

```go
type docSearch struct {
    store *Store // your own client
}

func (s docSearch) Retrieve(ctx context.Context, q fluxorag.Query) ([]fluxorag.Document, error) {
    user, ok := fluxo.AuthenticatedUser[*User](ctx)
    if !ok {
        return nil, fluxo.Unauthorized("sign in to search")
    }
    hits, err := s.store.Search(ctx, user.TenantID, q.Text, q.Limit)
    if err != nil {
        return nil, err // logged; the caller gets a 503
    }
    docs := make([]fluxorag.Document, len(hits))
    for i, h := range hits {
        docs[i] = fluxorag.Document{ID: h.ID, Title: h.Title, Source: h.URL, Content: h.Text, Score: h.Score}
    }
    return docs, nil
}

var search = fluxorag.Define("search_docs", "Search the product documentation", docSearch{store: store})
```

The result is a `*fluxo.Func[fluxorag.Query, fluxorag.Result]`, used like any
other defined function:

```go
tools := []fluxoagent.Tool{fluxoagent.ToolOf(search)} // agent: pass in fluxoagent.Config.Tools
fluxomcp.Add(srv, search)                              // MCP: a tool of srv
app.GET("/search", fluxo.Serve(search))                // REST
```

For a plain function instead of a type, use `fluxorag.RetrieverFunc`.

## Query and Document
`Query` is the input, what the caller (often a model) asks for:

| Field | JSON | Meaning |
|---|---|---|
| `Text` | `query`, required | What to search for. Trimmed before `Retrieve` runs. |
| `Limit` | `limit`, optional | Maximum number of documents; see [Limits](#limits). |

`Retrieve` returns `[]Document`, best first. Only `Content` is always present
in the JSON; the other fields are left out when empty:

| Field | JSON | Meaning |
|---|---|---|
| `ID` | `id` | Your identifier of the document or chunk |
| `Title` | `title` | A title to show with a citation |
| `Source` | `source` | Where it came from (a URL or path), for citations |
| `Content` | `content` | The text the model reads |
| `Score` | `score` | Your relevance score, passed through unchanged; see below |
| `Metadata` | `metadata` | Anything else, as `map[string]any` |

`Score` is your retriever's own value; the package passes it through and does
not define which direction is better, so say it in the tool's description
(for example "higher scores are better matches"). A score of exactly `0` is
left out of the JSON, like the other empty fields. A retriever whose best match
is a distance of `0` (pgvector's `<=>`, for example) should convert it to a
similarity, such as `1 - distance`, so the best match keeps its score.

The output is `Result{Documents: ...}`. `Documents` is never nil, so no match
encodes as `{"documents":[]}`. Documents are passed through in the order
`Retrieve` gave them; nothing is re-ranked.

## Limits
Before `Retrieve` runs, the function sets `q.Limit`:
- `0` or a negative value becomes the default limit, **5**;
- a value above the maximum limit, **20**, is lowered to 20.

If `Retrieve` returns more documents than `q.Limit`, the extra ones are cut.
Change the numbers with options:

```go
search := fluxorag.Define("search_docs", "Search the product documentation", docSearch{store: store},
    fluxorag.WithDefaultLimit(3), fluxorag.WithMaxLimit(10))
```

`Define` panics when either option is below 1. A default above the maximum is
lowered to the maximum.

## Identity and Access
`Query` is written by the caller, which for an agent tool is the model: it
holds only what to search for and how many results. It has no field for a
user or a tenant, and the tool's schema rejects arguments it does not know.
Who is asking, and every access filter that follows from it, comes from the
`context.Context` given to `Retrieve`, as in the quick start. How the user gets
there:
- **REST (`fluxo.Serve`)**: middleware calls `SetAuthenticatedUser`, which puts the user on the request's context.
- **Agent (`fluxoagent.Chat`)**: the same middleware on the chat route; a tool's context carries the values of the request's context. From Go, pass a context built with `fluxo.WithAuthenticatedUser` to `Stream` or `Ask`.
- **MCP**: the server clears the authenticated user before every call, so set it in `fluxomcp.WithContextFunc` with `fluxo.WithAuthenticatedUser`, from an authenticated source; see the [`fluxomcp` guide](../mcp/README.md#authentication-and-identity). The same goes for every other context value an access filter depends on (a tenant, or anything set per request with `SetContextValue` in REST): set it in `WithContextFunc` too, because an MCP session's context comes from the request that opened the session, not from each call.

## Errors
What the caller sees:
- A missing or empty `query` fails the schema or validation check (400 over REST); a query of only whitespace is rejected with 400 `query is required`. Either way `Retrieve` is not called.
- A `fluxo.HTTPError` returned by `Retrieve`, by value or by pointer, wrapped or not, is returned as that `HTTPError` value, so `Retrieve` can answer 401, 403 or 404 on purpose. REST sends its status and message; an agent or MCP client sees its message.
- Any other error is hidden behind `fluxo.NewHTTPError(503, fluxorag.UnavailableMessage)`: REST answers **503** with `search is temporarily unavailable`, an agent or MCP client sees that message, and no detail of the backend reaches a response or a model's context. An agent's model gets it as the tool's error result and can tell the user.
- A panic in `Retrieve` is handled like such an error: it is recovered, given to the error handler with its stack, and answered with the same 503.

> **Warning**: a passed-through `HTTPError` is published as written and is not
> logged, whatever its status. Never build one from a backend error's text:
> `return nil, fluxo.InternalServerError(err.Error())` would send that text to
> the caller. Return the plain error and let the package hide it.

The hidden error goes to the error handler, wrapped with the function's name
(`search_docs: <err>`, still reachable with `errors.Is` and `errors.As`); a
panic arrives as `search_docs: retriever panicked: <value>` followed by the
stack. The default handler logs it with the standard `log` package as
`fluxorag: search_docs: <err>`, and logs nothing when the error is caused by
`context.Canceled` or the request's context was cancelled. Replace it with
`WithErrorHandler`, which receives the request's context:

```go
search := fluxorag.Define("search_docs", "Search the product documentation", docSearch{store: store},
    fluxorag.WithErrorHandler(func(ctx context.Context, err error) {
        slog.ErrorContext(ctx, "search failed", "err", err)
    }))
```

## Showing Sources
When an agent calls the tool, the documents travel in the `tool_result` event
of `fluxoagent.Chat`'s stream:

```text
event: tool_result
data: {"name":"search_docs","result":{"documents":[{"id":"kb-1","title":"Refunds","source":"kb/refunds.md","content":"..."}]}}
```

A client can render citations from `source` and `title` next to the reply. To
keep documents away from the client, drop or rewrite those events with
`fluxoagent.WithEventFilter`; the model still receives them.

## Custom Inputs
`Query` has a fixed shape. For another input, such as a category the model may
choose, write the function with `fluxo.Define` and return `fluxorag.Result`:

```go
type SearchIn struct {
    Query    string `json:"query" form:"query" validate:"required" jsonschema:"What to search for"`
    Category string `json:"category,omitempty" form:"category" validate:"omitempty,oneof=billing shipping" jsonschema:"Only this category: billing or shipping"`
}

var searchByCategory = fluxo.Define("search_docs", "Search the help center",
    func(ctx context.Context, in SearchIn) (fluxorag.Result, error) {
        docs, err := retrieveInCategory(ctx, in.Category, in.Query)
        if err != nil {
            log.Printf("search_docs: %v", err)
            return fluxorag.Result{}, fluxo.NewHTTPError(503, fluxorag.UnavailableMessage)
        }
        return fluxorag.Result{Documents: docs}, nil
    })
```

Such a function gets none of the handling above: trimming, limits and the
hiding of errors are then up to you.

## Example
[`examples/rag`](../examples/rag/main.go) serves `search_docs` on `GET` and
`POST /search` over an in-memory handbook whose documents each belong to one
team; the retriever returns only the caller's team's documents. From the
repository root:

```bash
go run ./examples/rag
curl "http://localhost:8080/search?query=refund" -H "X-Token: ada-token"
curl "http://localhost:8080/search?query=refund" -H "X-Token: bob-token"
```

The two users get different documents for the same query.

## License
MIT — see [`LICENSE`](../LICENSE).
