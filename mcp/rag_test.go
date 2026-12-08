// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxomcp

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	fluxorag "github.com/leviantech/fluxo/rag"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// staticRetriever returns docs, or fails with err when err is not nil.
func staticRetriever(docs []fluxorag.Document, err error) fluxorag.RetrieverFunc {
	return func(context.Context, fluxorag.Query) ([]fluxorag.Document, error) { return docs, err }
}

// A function made with fluxorag.Define is an ordinary MCP tool: its schema
// requires only the query, a call returns the retriever's documents, and a
// backend failure reaches the client as the fixed unavailable message only.
func TestAdd_RetrievalFunction(t *testing.T) {
	docs := []fluxorag.Document{
		{ID: "kb-1", Title: "Refunds", Source: "kb/refunds.md", Content: "Refunds are issued within 14 days."},
		{ID: "kb-2", Title: "Returns", Source: "kb/returns.md", Content: "Items can be returned within 30 days."},
	}
	srv := NewServer("catalog", "1.0.0")
	Add(srv, fluxorag.Define("search_docs", "Search the documentation", staticRetriever(docs, nil)))
	cs := connect(t, srv)

	list, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "search_docs" {
		t.Fatalf("%v %v", list, err)
	}
	raw, _ := json.Marshal(list.Tools[0].InputSchema)
	var schema struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("schema %s: %v", raw, err)
	}
	_, hasQuery := schema.Properties["query"]
	_, hasLimit := schema.Properties["limit"]
	if !hasQuery || !hasLimit || len(schema.Properties) != 2 || !reflect.DeepEqual(schema.Required, []string{"query"}) {
		t.Fatalf("schema %s", raw)
	}

	res, err := cs.CallTool(context.Background(),
		&mcp.CallToolParams{Name: "search_docs", Arguments: map[string]any{"query": "refund"}})
	if err != nil || res.IsError {
		t.Fatalf("%v %+v", err, res)
	}
	var got fluxorag.Result
	if err := json.Unmarshal([]byte(textOf(res)), &got); err != nil || !reflect.DeepEqual(got.Documents, docs) {
		t.Fatalf("result %q: %v", textOf(res), err)
	}

	// A backend failure: the client sees the fixed message, the log the cause.
	logs := captureLog(t)
	broken := NewServer("catalog", "1.0.0")
	Add(broken, fluxorag.Define("search_docs", "Search the documentation",
		staticRetriever(nil, errors.New("pq: connection refused"))))
	res, err = connect(t, broken).CallTool(context.Background(),
		&mcp.CallToolParams{Name: "search_docs", Arguments: map[string]any{"query": "refund"}})
	if err != nil || !res.IsError || textOf(res) != fluxorag.UnavailableMessage || strings.Contains(textOf(res), "pq:") {
		t.Fatalf("%v %+v text=%q", err, res, textOf(res))
	}
	if !strings.Contains(logs.String(), "fluxorag: search_docs: pq: connection refused") {
		t.Fatalf("log %q", logs.String())
	}

	// A panicking retriever: the client sees the same fixed message, not the panic.
	panicking := NewServer("catalog", "1.0.0")
	Add(panicking, fluxorag.Define("search_docs", "Search the documentation",
		fluxorag.RetrieverFunc(func(context.Context, fluxorag.Query) ([]fluxorag.Document, error) {
			panic("pq: password authentication failed")
		})))
	res, err = connect(t, panicking).CallTool(context.Background(),
		&mcp.CallToolParams{Name: "search_docs", Arguments: map[string]any{"query": "refund"}})
	if err != nil || !res.IsError || textOf(res) != fluxorag.UnavailableMessage || strings.Contains(textOf(res), "pq:") {
		t.Fatalf("%v %+v text=%q", err, res, textOf(res))
	}
	if !strings.Contains(logs.String(), "fluxorag: search_docs: retriever panicked: pq: password authentication failed") {
		t.Fatalf("log %q", logs.String())
	}
}
