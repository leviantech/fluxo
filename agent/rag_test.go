// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	fluxorag "github.com/leviantech/fluxo/rag"
)

// A function made with fluxorag.Define is an ordinary agent tool: the model's
// call returns the retriever's documents in the tool result, and a backend
// failure reaches the model as the fixed unavailable message only.
func TestToolOf_RetrievalFunction(t *testing.T) {
	docs := []fluxorag.Document{
		{ID: "kb-1", Title: "Refunds", Source: "kb/refunds.md", Content: "Refunds are issued within 14 days."},
		{ID: "kb-2", Title: "Returns", Source: "kb/returns.md", Content: "Items can be returned within 30 days."},
	}
	search := func(docs []fluxorag.Document, err error) Tool {
		return ToolOf(fluxorag.Define("search_docs", "Search the documentation",
			fluxorag.RetrieverFunc(func(context.Context, fluxorag.Query) ([]fluxorag.Document, error) {
				return docs, err
			})))
	}
	ask := func(tool Tool) []Event {
		m := newFakeModel(say(call("search_docs", map[string]any{"query": "refund"})), say(text("Within 14 days.")))
		return collect(newAgent(t, m, tool).Stream(context.Background(), "u1", "", "How long do refunds take?"))
	}

	ev := ask(search(docs, nil))
	want := []EventKind{KindSession, KindToolCall, KindToolResult, KindDelta, KindDone}
	if !reflect.DeepEqual(kinds(ev), want) {
		t.Fatalf("%v", kinds(ev))
	}
	raw, _ := json.Marshal(ev[2].Result)
	var got fluxorag.Result
	if err := json.Unmarshal(raw, &got); err != nil || ev[2].ToolName != "search_docs" || !reflect.DeepEqual(got.Documents, docs) {
		t.Fatalf("tool_result %+v: %v", ev[2], err)
	}

	logs := captureLog(t)
	ev = ask(search(nil, errors.New("pq: connection refused")))
	if len(ev) < 3 || ev[2].Kind != KindToolResult {
		t.Fatalf("%+v", ev)
	}
	msg := fmt.Sprint(ev[2].Result["error"])
	if msg != fluxorag.UnavailableMessage || strings.Contains(fmt.Sprint(ev[2].Result), "pq:") {
		t.Fatalf("tool_result %+v", ev[2])
	}
	if !strings.Contains(logs.String(), "fluxorag: search_docs: pq: connection refused") {
		t.Fatalf("log %q", logs.String())
	}

	// A panicking retriever: the model sees the same fixed message, not the panic.
	ev = ask(ToolOf(fluxorag.Define("search_docs", "Search the documentation",
		fluxorag.RetrieverFunc(func(context.Context, fluxorag.Query) ([]fluxorag.Document, error) {
			panic("pq: password authentication failed")
		}))))
	if len(ev) < 3 || ev[2].Kind != KindToolResult {
		t.Fatalf("%+v", ev)
	}
	msg = fmt.Sprint(ev[2].Result["error"])
	if msg != fluxorag.UnavailableMessage || strings.Contains(fmt.Sprint(ev[2].Result), "pq:") ||
		strings.Contains(fmt.Sprint(ev[2].Result), "panicked") {
		t.Fatalf("tool_result %+v", ev[2])
	}
	if !strings.Contains(logs.String(), "fluxorag: search_docs: retriever panicked: pq: password authentication failed") {
		t.Fatalf("log %q", logs.String())
	}
}
