// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxorag

import (
	"context"
	"errors"
	"fmt"
	"log"
	"reflect"
	"runtime/debug"
	"strings"

	"github.com/leviantech/fluxo"
)

// Retriever is the application's own search. Retrieve returns the documents
// that match q, best first, at most q.Limit of them.
//
// q holds only what the caller asked for. Who is asking, and therefore which
// documents that caller may see, must be read from ctx (for example with
// fluxo.AuthenticatedUser), never from q: q is written by the caller, which
// for an agent tool is the model.
//
// An error of type fluxo.HTTPError, by value or by pointer, wrapped or not,
// reaches the caller as it is, without being logged. Any other error, and a
// panic, is hidden from the caller; see Define.
type Retriever interface {
	Retrieve(ctx context.Context, q Query) ([]Document, error)
}

// RetrieverFunc adapts an ordinary function to the Retriever interface.
type RetrieverFunc func(ctx context.Context, q Query) ([]Document, error)

// Retrieve calls f(ctx, q).
func (f RetrieverFunc) Retrieve(ctx context.Context, q Query) ([]Document, error) {
	return f(ctx, q)
}

// Query is the input of the function returned by Define: what the caller
// asks for. It carries no identity or access filter; those come from the
// context.Context given to the Retriever.
type Query struct {
	// Text is what to search for. The function trims it; a blank text is
	// rejected before the Retriever is called.
	Text string `json:"query" form:"query" validate:"required" jsonschema:"What to search for, in natural language"`
	// Limit is the maximum number of documents to return. Zero or less means
	// the default limit; a value above the maximum limit is lowered to it.
	Limit int `json:"limit,omitempty" form:"limit" jsonschema:"Maximum number of documents to return"`
}

// Document is one search result returned by a Retriever and passed to the
// caller unchanged. Only Content is always present in its JSON form.
type Document struct {
	ID      string `json:"id,omitempty"`
	Title   string `json:"title,omitempty"`
	Source  string `json:"source,omitempty"`
	Content string `json:"content"`
	// Score is the Retriever's own relevance value, passed through. A score
	// of exactly 0 is left out of the JSON. The package does not define
	// whether higher or lower is better: say it in the function's
	// description, and convert a distance whose best match is 0 into a
	// similarity.
	Score    float64        `json:"score,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// Result is the output of the function returned by Define. Documents is never
// nil, so it encodes as [] rather than null when nothing matched.
type Result struct {
	Documents []Document `json:"documents"`
}

// UnavailableMessage is the message of the error the caller receives when the
// Retriever fails with an error that is not a fluxo.HTTPError, or panics.
const UnavailableMessage = "search is temporarily unavailable"

const (
	defaultLimit = 5
	maxLimit     = 20
)

type config struct {
	defaultLimit int
	maxLimit     int
	onError      func(ctx context.Context, err error)
}

// Option configures Define.
type Option func(*config)

// WithDefaultLimit sets the limit used when a Query has no positive Limit.
// The default is 5. Define panics if n is below 1, and lowers n to the
// maximum limit if it is above it.
func WithDefaultLimit(n int) Option {
	return func(c *config) { c.defaultLimit = n }
}

// WithMaxLimit sets the largest number of documents a caller can ask for;
// a larger Limit is lowered to it. The default is 20. Define panics if n is
// below 1.
func WithMaxLimit(n int) Option {
	return func(c *config) { c.maxLimit = n }
}

// WithErrorHandler sets the function that receives the errors hidden from the
// caller: those returned by the Retriever that are not a fluxo.HTTPError, and
// a panic of the Retriever. It is called with the request's context and the
// error prefixed with the function's name ("<name>: <err>"), so the original
// error is still reachable with errors.Is and errors.As; a panic arrives as
// "<name>: retriever panicked: <value>" followed by the stack. The default
// handler logs the error with the standard logger as "fluxorag: <name>: <err>",
// except when the error is caused by context.Canceled or the request's
// context was cancelled, which it ignores. A nil fn keeps the default.
//
// fn runs synchronously, in the request's goroutine, before the caller gets
// its answer. It may be called from several goroutines at once, so it must be
// safe for concurrent use. It must not panic: a panic in fn is not recovered
// and propagates to the caller's transport.
func WithErrorHandler(fn func(ctx context.Context, err error)) Option {
	return func(c *config) {
		if fn != nil {
			c.onError = fn
		}
	}
}

func defaultErrorHandler(ctx context.Context, err error) {
	if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
		return
	}
	log.Printf("fluxorag: %v", err)
}

// Define returns a function named name, described by description, that
// searches with r. Serve it with fluxo.Serve, give it to an agent with
// fluxoagent.ToolOf, or add it to an MCP server with fluxomcp.Add.
//
// The function trims Query.Text and rejects a blank one with
// fluxo.BadRequest("query is required"); it replaces a Limit of zero or less
// with the default limit (5) and lowers one above the maximum (20) to the
// maximum, then calls r with the request's context and that query. The
// context is where r must find who is asking: access filters come from it,
// never from the Query, which the caller (often a model) writes.
//
// When r fails, its documents are dropped. A fluxo.HTTPError, by value or by
// pointer, even wrapped, is returned as the HTTPError value, so r can answer
// 403 or 404 on purpose; it is published as written and not logged, so never
// build one from a backend error's text. Any other error is passed to the
// error handler (see WithErrorHandler) and the caller receives
// fluxo.NewHTTPError(503, UnavailableMessage) instead, so no detail of the
// backend reaches it. A panic in r is handled like such an error: it is
// recovered, given to the error handler with its stack, and answered with the
// same 503. On success at most limit documents are returned, in the order r
// gave them.
//
// Define panics, with a message beginning "fluxorag: Define", when r is nil
// (or a nil pointer, func, map, slice or channel) or when a limit option is
// below 1. A default limit above the maximum is lowered to the maximum.
// An invalid name or an empty description panics in fluxo.Define.
func Define(name, description string, r Retriever, opts ...Option) *fluxo.Func[Query, Result] {
	cfg := config{defaultLimit: defaultLimit, maxLimit: maxLimit, onError: defaultErrorHandler}
	for _, opt := range opts {
		opt(&cfg)
	}
	if isNil(r) {
		panic(fmt.Sprintf("fluxorag: Define: %q: retriever must not be nil", name))
	}
	if cfg.defaultLimit < 1 {
		panic(fmt.Sprintf("fluxorag: Define: %q: default limit must be at least 1, got %d", name, cfg.defaultLimit))
	}
	if cfg.maxLimit < 1 {
		panic(fmt.Sprintf("fluxorag: Define: %q: maximum limit must be at least 1, got %d", name, cfg.maxLimit))
	}
	cfg.defaultLimit = min(cfg.defaultLimit, cfg.maxLimit)

	return fluxo.Define(name, description, func(ctx context.Context, q Query) (Result, error) {
		q.Text = strings.TrimSpace(q.Text)
		if q.Text == "" {
			return Result{}, fluxo.BadRequest("query is required")
		}
		if q.Limit <= 0 {
			q.Limit = cfg.defaultLimit
		}
		q.Limit = min(q.Limit, cfg.maxLimit)

		docs, err, panicErr := retrieve(ctx, name, r, q)
		if panicErr != nil {
			cfg.onError(ctx, panicErr)
			return Result{}, fluxo.NewHTTPError(503, UnavailableMessage)
		}
		if err != nil {
			var httpErr fluxo.HTTPError
			if errors.As(err, &httpErr) {
				return Result{}, httpErr
			}
			var httpErrPtr *fluxo.HTTPError
			if errors.As(err, &httpErrPtr) {
				if httpErrPtr != nil {
					return Result{}, *httpErrPtr
				}
				// A nil *fluxo.HTTPError panics in Error (value receiver),
				// so it is described here rather than formatted.
				err = errors.New("<nil *fluxo.HTTPError>")
			}
			cfg.onError(ctx, fmt.Errorf("%s: %w", name, err))
			return Result{}, fluxo.NewHTTPError(503, UnavailableMessage)
		}
		if len(docs) > q.Limit {
			docs = docs[:q.Limit:q.Limit]
		}
		if docs == nil {
			docs = []Document{}
		}
		return Result{Documents: docs}, nil
	})
}

// retrieve calls r.Retrieve. A panic in it is recovered and returned as
// panicErr, which carries the panic value and the stack of the panic.
func retrieve(ctx context.Context, name string, r Retriever, q Query) (docs []Document, err, panicErr error) {
	defer func() {
		if v := recover(); v != nil {
			docs, err = nil, nil
			panicErr = fmt.Errorf("%s: retriever panicked: %v\n%s", name, v, debug.Stack())
		}
	}()
	docs, err = r.Retrieve(ctx, q)
	return docs, err, nil
}

// isNil reports whether r is nil or holds a nil value of a nilable kind.
func isNil(r Retriever) bool {
	if r == nil {
		return true
	}
	v := reflect.ValueOf(r)
	k := v.Kind()
	nilable := k == reflect.Pointer || k == reflect.Func || k == reflect.Map ||
		k == reflect.Slice || k == reflect.Chan || k == reflect.Interface
	return nilable && v.IsNil()
}
