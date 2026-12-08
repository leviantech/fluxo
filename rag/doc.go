// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

// Package fluxorag connects an application's own search to an agent. It wraps
// a Retriever (the search the application already has: SQL, full-text, a
// vector store) into a function created with fluxo.Define, which can then be
// served over REST, given to an agent as a tool or exposed as an MCP tool.
// The package does not ingest, chunk, embed or store anything; that remains
// the application's job.
//
// Define a search function once and use it anywhere a Fluxo function fits:
//
//	search := fluxorag.Define("search_docs", "Search the product documentation",
//		fluxorag.RetrieverFunc(func(ctx context.Context, q fluxorag.Query) ([]fluxorag.Document, error) {
//			u, ok := fluxo.AuthenticatedUser[*User](ctx)
//			if !ok {
//				return nil, fluxo.Unauthorized("sign in to search")
//			}
//			return store.Search(ctx, u.TenantID, q.Text, q.Limit)
//		}))
//
//	tool := fluxoagent.ToolOf(search)       // a tool for an agent
//	fluxomcp.Add(srv, search)               // a tool of an MCP server
//	app.GET("/search", fluxo.Serve(search)) // a REST endpoint
//
// Identity: the Query is written by the caller, which for an agent tool is
// the model, so it carries only what to search for and how many results.
// Who is asking, and every access filter that follows from it, must come from
// the context.Context passed to the Retriever, for example with
// fluxo.AuthenticatedUser.
//
// Errors: a blank query is rejected with 400 before the Retriever runs. A
// fluxo.HTTPError returned by the Retriever, by value or by pointer, even
// wrapped, reaches the caller as it is. Any other error is passed to the
// error handler (by default, the standard logger) and the caller receives a
// 503 with UnavailableMessage, so no detail of the backend leaks into a
// response or a model's context. A panic in the Retriever is handled like
// such an error: it is recovered, given to the error handler with its stack,
// and answered with the same 503.
package fluxorag
