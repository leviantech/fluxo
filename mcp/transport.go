// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxomcp

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ContextFunc builds the context a tool function receives from per-call data.
// extra is never nil; extra.Header and extra.TokenInfo are nil for calls that
// did not arrive over HTTP.
//
// Over the streamable HTTP transport the SDK runs every call of an MCP session
// under the context of the HTTP request that opened the session, not that of
// the call. Values that HTTP middleware stores on the request context
// therefore reach a tool function as they were on that opening request, never
// as they are on the current call. Per-call data arrives in extra instead
// (extra.Header, and extra.TokenInfo when the SDK's auth.RequireBearerToken
// guards the handler), so anything that must follow the caller, such as a
// tenant header or the caller's identity, belongs in a ContextFunc. Store the
// identity with fluxo.WithAuthenticatedUser: before the ContextFunc runs, the
// server clears the authenticated user from ctx, so fluxo.AuthenticatedUser
// reports false in a tool unless the ContextFunc sets it.
type ContextFunc func(ctx context.Context, extra *mcp.RequestExtra) (context.Context, error)

// WithContextFunc sets the function that runs on every tool call, after the
// SDK has checked the arguments against the tool's schema and before the
// Fluxo function is called. The function receives the context it returns.
// If fn returns an error, or a nil context, the call is reported as a tool
// error result with that error's text (or "fluxomcp: context function
// returned a nil context") and the Fluxo function is not called.
func WithContextFunc(fn ContextFunc) ServerOption {
	return func(s *Server) { s.contextFunc = fn }
}

// Handler returns an http.Handler that serves s over the MCP streamable HTTP
// transport with the SDK's default options. It handles every request it
// receives regardless of path, so mount it under a prefix, for example with
// (*fluxo.App).Mount("/mcp", srv.Handler(), middleware...).
//
// Handler applies no authentication: access control is whatever middleware
// sits in front of it, such as the middleware passed to Mount. The SDK rejects
// requests that arrive on a localhost address with a non-localhost Host
// header, as protection against DNS rebinding. Each call returns a new handler
// with its own sessions.
//
// The SDK's defaults mean: sessions are stateful and held in this process's
// memory, so several instances behind a load balancer need sticky routing;
// idle sessions are never closed; and no cross-origin protection is applied.
// For other settings build the handler from the SDK directly, for example
//
//	mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv.SDK() },
//		&mcp.StreamableHTTPOptions{SessionTimeout: 30 * time.Minute})
func (s *Server) Handler() http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.sdk }, nil)
}

// RunStdio serves s over standard input and output, one client per process,
// until the client disconnects or ctx is cancelled. When ctx is cancelled it
// closes os.Stdin and returns ctx.Err(). Nothing else in the process may write
// to standard output while it runs.
func (s *Server) RunStdio(ctx context.Context) error {
	return s.sdk.Run(ctx, &mcp.StdioTransport{})
}
