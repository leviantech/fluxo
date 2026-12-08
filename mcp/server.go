// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxomcp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"sync"

	"github.com/leviantech/fluxo"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Server is an MCP server whose tools are Fluxo functions. Create one with
// NewServer and register functions with Add.
type Server struct {
	sdk         *mcp.Server
	contextFunc ContextFunc

	mu    sync.Mutex
	names map[string]struct{}
}

// ServerOption configures a Server in NewServer.
type ServerOption func(*Server)

// NewServer returns a Server that identifies itself to clients with name and
// version and has no tools yet.
func NewServer(name, version string, opts ...ServerOption) *Server {
	s := &Server{
		sdk:   mcp.NewServer(&mcp.Implementation{Name: name, Version: version}, nil),
		names: make(map[string]struct{}),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Add registers f as a tool named f.Name() and described by f.Description().
// It is a function rather than a method because Go methods cannot have type
// parameters.
//
// The tool's input schema is derived from In, so In must be a struct, a map
// or a pointer to a struct (MCP requires an object schema); property
// descriptions come from the `jsonschema` struct tag. Arguments are checked
// against that schema by the SDK, then the server's context function runs
// (see WithContextFunc), then f.Call validates them against their `validate`
// tags and runs the function. The function's context never carries the
// authenticated user of the HTTP request that opened the MCP session:
// fluxo.AuthenticatedUser reports false unless the context function sets the
// user (see ContextFunc).
//
// A schema or validation failure, a context function failure, an error
// returned by the function and a panic in either function are all reported to
// the client as a tool error result (IsError set, the error's text as
// content), never as a protocol error, whatever the error's type. If the
// error is a fluxo.HTTPError itself (value or pointer), including a
// validation failure, the text is its Message without the HTTP status; any
// other error's text, including that of an error wrapping an HTTPError, is
// its Error() text. An error whose Error method panics, such as a typed-nil
// *fluxo.HTTPError, is reported with a fixed text instead. A panic is
// reported as `tool "<name>" panicked: <value>`, without a stack trace, and
// logged with its stack through the standard log package, prefixed
// `fluxomcp: tool "<name>" panicked: `.
// On success the output is sent as structured content and as its JSON text.
//
// Add panics, with a message beginning "fluxomcp: Add", when f is nil, when
// a tool with the same name is already registered on srv, or when the SDK
// rejects the tool, for example because In does not yield an object schema.
func Add[In, Out any](srv *Server, f *fluxo.Func[In, Out]) {
	if f == nil {
		panic("fluxomcp: Add: function must not be nil")
	}
	name := f.Name()

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if _, dup := srv.names[name]; dup {
		panic(fmt.Sprintf("fluxomcp: Add %q: a tool with this name is already registered", name))
	}

	func() {
		defer func() {
			if r := recover(); r != nil {
				panic(fmt.Sprintf("fluxomcp: Add %q: %v", name, r))
			}
		}()
		mcp.AddTool(srv.sdk, &mcp.Tool{Name: name, Description: f.Description()}, handler(srv, f))
	}()
	srv.names[name] = struct{}{}
}

// handler adapts f to the SDK's typed tool handler. It hides the authenticated
// user of the session's opening request, then runs srv's context function, if
// any, before f. Every error it returns goes through asToolError, so the SDK
// reports it as a tool error result.
func handler[In, Out any](srv *Server, f *fluxo.Func[In, Out]) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (res *mcp.CallToolResult, out Out, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("fluxomcp: tool %q panicked: %v\n%s", f.Name(), r, debug.Stack())
				var zero Out
				res, out, err = nil, zero, fmt.Errorf("tool %q panicked: %v", f.Name(), r)
			}
			if err != nil {
				err = asToolError(err)
			}
		}()
		// Over streamable HTTP, ctx is the context of the request that opened
		// the MCP session, not of this call: its user may be someone else's.
		ctx = fluxo.WithAuthenticatedUser(ctx, nil)
		if srv.contextFunc != nil {
			extra := req.Extra
			if extra == nil {
				extra = &mcp.RequestExtra{}
			}
			ctx, err = srv.contextFunc(ctx, extra)
			if err != nil {
				return nil, out, err
			}
			if ctx == nil {
				return nil, out, errNilContext
			}
		}
		out, err = f.Call(ctx, in)
		return nil, out, err
	}
}

var errNilContext = errors.New("fluxomcp: context function returned a nil context")

// toolError carries the text a client sees for a failed tool call and keeps
// the original error reachable with errors.Is and errors.As.
type toolError struct {
	msg string
	err error
}

func (e *toolError) Error() string { return e.msg }
func (e *toolError) Unwrap() error { return e.err }

// asToolError wraps err so the SDK cannot mistake it for a protocol error (the
// SDK sends a returned *jsonrpc.Error as one), with the text of toolErrorText,
// computed once so the wrapper's Error method cannot panic.
func asToolError(err error) error {
	return &toolError{msg: toolErrorText(err), err: err}
}

// errNilHTTPErrorText is the text of a typed-nil *fluxo.HTTPError, whose Error
// method would dereference nil.
const errNilHTTPErrorText = "tool returned a nil *fluxo.HTTPError as its error"

// toolErrorText returns the text a client sees for err. It is the Message of
// err if err is a fluxo.HTTPError itself (value or non-nil pointer) with a
// non-empty Message: the call was never HTTP, so the status means nothing to
// the client. Otherwise it is err.Error(); an error that wraps an HTTPError
// keeps its full text, because its wrapper text was written on purpose. A
// typed-nil *fluxo.HTTPError gets a fixed text, and an Error method that
// panics is recovered here: the SDK calls Error outside any recover, on a
// goroutine whose panic would end the process.
func toolErrorText(err error) (msg string) {
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprintf("the tool's error has no text: its Error method panicked: %v", r)
		}
	}()
	switch e := err.(type) {
	case fluxo.HTTPError:
		msg = e.Message
	case *fluxo.HTTPError:
		if e == nil {
			return errNilHTTPErrorText
		}
		msg = e.Message
	}
	if msg == "" {
		msg = err.Error()
	}
	return msg
}

// SDK returns the underlying MCP SDK server, for transports and settings this
// package does not wrap. Tools added to it directly bypass the duplicate-name
// check of Add.
func (s *Server) SDK() *mcp.Server { return s.sdk }
