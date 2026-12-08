// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxorag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/leviantech/fluxo"
)

// recorder is a Retriever that remembers what it received and returns preset
// documents and error.
type recorder struct {
	docs  []Document
	err   error
	calls int
	query Query
	ctx   context.Context
}

func (r *recorder) Retrieve(ctx context.Context, q Query) ([]Document, error) {
	r.calls++
	r.query = q
	r.ctx = ctx
	return r.docs, r.err
}

// docs returns n documents with IDs "d1" to "dn".
func docs(n int) []Document {
	out := make([]Document, n)
	for i := range out {
		out[i] = Document{ID: fmt.Sprintf("d%d", i+1), Content: fmt.Sprintf("content %d", i+1)}
	}
	return out
}

func ids(ds []Document) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.ID
	}
	return out
}

type user struct{ ID string }

type ctxKey struct{}

// captureLog sends the standard logger to a buffer without flags for the
// rest of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return &buf
}

func TestDefine_NameAndDescription(t *testing.T) {
	f := Define("search_docs", "Search the docs", &recorder{})
	if f.Name() != "search_docs" || f.Description() != "Search the docs" {
		t.Fatalf("got %q %q", f.Name(), f.Description())
	}
}

func TestCall_TrimsQueryAndAppliesDefaultLimit(t *testing.T) {
	r := &recorder{}
	if _, err := Define("search_docs", "Search the docs", r).Call(context.Background(), Query{Text: "  refund policy \n"}); err != nil {
		t.Fatal(err)
	}
	if want := (Query{Text: "refund policy", Limit: 5}); r.query != want {
		t.Fatalf("retriever saw %+v, want %+v", r.query, want)
	}
}

func TestCall_BlankQuery(t *testing.T) {
	r := &recorder{}
	f := Define("search_docs", "Search the docs", r)

	_, err := f.Call(context.Background(), Query{Text: " \t "})
	if err != fluxo.BadRequest("query is required") {
		t.Fatalf("got %v", err)
	}
	if r.calls != 0 {
		t.Fatalf("retriever called %d times", r.calls)
	}

	_, err = f.Call(context.Background(), Query{})
	he, ok := err.(fluxo.HTTPError)
	if !ok || he.Status != 400 || !strings.HasPrefix(he.Message, "Validation failed: ") {
		t.Fatalf("got %v", err)
	}
	if r.calls != 0 {
		t.Fatalf("retriever called %d times", r.calls)
	}
}

func TestCall_Limit(t *testing.T) {
	cases := []struct {
		name       string
		opts       []Option
		sent, want int
	}{
		{"default zero", nil, 0, 5},
		{"default negative", nil, -3, 5},
		{"default one", nil, 1, 1},
		{"default max", nil, 20, 20},
		{"default above max", nil, 21, 20},
		{"default far above max", nil, 1000, 20},
		{"custom zero", []Option{WithDefaultLimit(2), WithMaxLimit(4)}, 0, 2},
		{"custom within", []Option{WithDefaultLimit(2), WithMaxLimit(4)}, 3, 3},
		{"custom above max", []Option{WithDefaultLimit(2), WithMaxLimit(4)}, 9, 4},
		{"max below default", []Option{WithMaxLimit(3)}, 0, 3},
		{"default above max option", []Option{WithDefaultLimit(30)}, 0, 20},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &recorder{}
			f := Define("search_docs", "Search the docs", r, tc.opts...)
			if _, err := f.Call(context.Background(), Query{Text: "q", Limit: tc.sent}); err != nil {
				t.Fatal(err)
			}
			if r.query.Limit != tc.want {
				t.Fatalf("sent %d, retriever saw %d, want %d", tc.sent, r.query.Limit, tc.want)
			}
		})
	}
}

func TestCall_TruncatesToLimit(t *testing.T) {
	r := &recorder{docs: docs(7)}
	res, err := Define("search_docs", "Search the docs", r).Call(context.Background(), Query{Text: "q", Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(res.Documents); !reflect.DeepEqual(got, []string{"d1", "d2", "d3"}) {
		t.Fatalf("got %v", got)
	}
	if cap(res.Documents) != 3 {
		t.Fatalf("cap = %d, want 3", cap(res.Documents))
	}
	_ = append(res.Documents, Document{ID: "x"})
	if len(r.docs) != 7 || r.docs[3].ID != "d4" {
		t.Fatalf("retriever's slice changed: %v", ids(r.docs))
	}
}

func TestCall_FewerDocumentsThanLimit(t *testing.T) {
	r := &recorder{docs: docs(2)}
	res, err := Define("search_docs", "Search the docs", r).Call(context.Background(), Query{Text: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Documents, docs(2)) {
		t.Fatalf("got %+v", res.Documents)
	}
}

func TestCall_NilDocumentsBecomeEmpty(t *testing.T) {
	res, err := Define("search_docs", "Search the docs", &recorder{}).Call(context.Background(), Query{Text: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Documents == nil || len(res.Documents) != 0 {
		t.Fatalf("got %#v", res.Documents)
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"documents":[]}` {
		t.Fatalf("got %s", b)
	}
}

func TestDocument_JSON(t *testing.T) {
	b, err := json.Marshal(Document{Content: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"content":"x"}` {
		t.Fatalf("got %s", b)
	}

	full := Document{ID: "d1", Title: "T", Source: "s", Content: "c", Score: 0.5, Metadata: map[string]any{"k": "v"}}
	b, err = json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "title", "source", "content", "score", "metadata"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("key %q missing in %s", k, b)
		}
	}
	if len(m) != 6 {
		t.Fatalf("got %d keys in %s", len(m), b)
	}
}

func TestCall_HTTPErrorPassesThrough(t *testing.T) {
	handled := 0
	h := WithErrorHandler(func(context.Context, error) { handled++ })

	r := &recorder{err: fluxo.Forbidden("no access to this collection")}
	_, err := Define("search_docs", "Search the docs", r, h).Call(context.Background(), Query{Text: "q"})
	if err != fluxo.Forbidden("no access to this collection") {
		t.Fatalf("got %v", err)
	}

	r = &recorder{err: fmt.Errorf("lookup: %w", fluxo.NotFound("collection not found"))}
	_, err = Define("search_docs", "Search the docs", r, h).Call(context.Background(), Query{Text: "q"})
	he, ok := err.(fluxo.HTTPError)
	if !ok || he != fluxo.NotFound("collection not found") {
		t.Fatalf("got %#v", err)
	}
	if handled != 0 {
		t.Fatalf("handler called %d times", handled)
	}
}

func TestCall_HTTPErrorPointerPassesThrough(t *testing.T) {
	handled := 0
	h := WithErrorHandler(func(context.Context, error) { handled++ })

	r := &recorder{err: &fluxo.HTTPError{Status: 403, Message: "no access"}}
	_, err := Define("search_docs", "Search the docs", r, h).Call(context.Background(), Query{Text: "q"})
	he, ok := err.(fluxo.HTTPError)
	if !ok || he != fluxo.Forbidden("no access") {
		t.Fatalf("got %#v", err)
	}

	r = &recorder{err: fmt.Errorf("lookup: %w", &fluxo.HTTPError{Status: 404, Message: "collection not found"})}
	_, err = Define("search_docs", "Search the docs", r, h).Call(context.Background(), Query{Text: "q"})
	he, ok = err.(fluxo.HTTPError)
	if !ok || he != fluxo.NotFound("collection not found") {
		t.Fatalf("got %#v", err)
	}
	if handled != 0 {
		t.Fatalf("handler called %d times", handled)
	}
}

func TestCall_NilHTTPErrorPointer(t *testing.T) {
	nilPointer := RetrieverFunc(func(context.Context, Query) ([]Document, error) {
		var p *fluxo.HTTPError
		return nil, p
	})

	var calls int
	var gotErr error
	h := WithErrorHandler(func(_ context.Context, err error) {
		calls++
		gotErr = err
	})
	_, err := Define("search_docs", "Search the docs", nilPointer, h).Call(context.Background(), Query{Text: "q"})
	if err != fluxo.NewHTTPError(503, UnavailableMessage) {
		t.Fatalf("got %v", err)
	}
	if calls != 1 || gotErr.Error() != "search_docs: <nil *fluxo.HTTPError>" {
		t.Fatalf("handler called %d times with %v", calls, gotErr)
	}
	if p := (*fluxo.HTTPError)(nil); errors.As(gotErr, &p) {
		t.Fatalf("handler can still reach the nil pointer: %#v", gotErr)
	}

	buf := captureLog(t)
	_, err = Define("search_docs", "Search the docs", nilPointer).Call(context.Background(), Query{Text: "q"})
	if err != fluxo.NewHTTPError(503, UnavailableMessage) {
		t.Fatalf("got %v", err)
	}
	if got := buf.String(); got != "fluxorag: search_docs: <nil *fluxo.HTTPError>\n" {
		t.Fatalf("logged %q", got)
	}
}

func TestCall_RetrieverPanic(t *testing.T) {
	cases := []struct {
		name  string
		value any
	}{
		{"string", `pq: password authentication failed for user "app"`},
		{"error", errors.New(`pq: password authentication failed for user "app"`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := RetrieverFunc(func(context.Context, Query) ([]Document, error) {
				panic(tc.value)
			})
			var calls int
			var gotCtx context.Context
			var gotErr error
			h := WithErrorHandler(func(ctx context.Context, err error) {
				calls++
				gotCtx, gotErr = ctx, err
			})
			ctx := context.WithValue(context.Background(), ctxKey{}, "marker")
			res, err := Define("search_docs", "Search the docs", r, h).Call(ctx, Query{Text: "q"})
			if err != fluxo.NewHTTPError(503, UnavailableMessage) {
				t.Fatalf("got %v", err)
			}
			if len(res.Documents) != 0 {
				t.Fatalf("got documents %v", ids(res.Documents))
			}
			if calls != 1 {
				t.Fatalf("handler called %d times", calls)
			}
			if v, _ := gotCtx.Value(ctxKey{}).(string); v != "marker" {
				t.Fatalf("handler got another context: %v", gotCtx)
			}
			msg := gotErr.Error()
			if !strings.HasPrefix(msg, "search_docs: retriever panicked: pq:") {
				t.Fatalf("handler got %q", msg)
			}
			if !strings.Contains(msg, "goroutine") || !strings.Contains(msg, "rag.go") {
				t.Fatalf("handler got no stack: %q", msg)
			}
		})
	}
}

func TestCall_OtherErrorIsHidden(t *testing.T) {
	original := errors.New("pq: connection refused")
	r := &recorder{docs: docs(2), err: original}

	var calls int
	var gotCtx context.Context
	var gotErr error
	h := func(ctx context.Context, err error) {
		calls++
		gotCtx, gotErr = ctx, err
	}

	ctx := context.WithValue(context.Background(), ctxKey{}, "marker")
	res, err := Define("search_docs", "Search the docs", r, WithErrorHandler(h)).Call(ctx, Query{Text: "q"})
	if err != fluxo.NewHTTPError(503, UnavailableMessage) {
		t.Fatalf("got %v", err)
	}
	if len(res.Documents) != 0 {
		t.Fatalf("got documents %v", ids(res.Documents))
	}
	if calls != 1 {
		t.Fatalf("handler called %d times", calls)
	}
	if v, _ := gotCtx.Value(ctxKey{}).(string); v != "marker" {
		t.Fatalf("handler got another context: %v", gotCtx)
	}
	if gotErr.Error() != "search_docs: pq: connection refused" || !errors.Is(gotErr, original) {
		t.Fatalf("handler got %v", gotErr)
	}
}

func TestDefaultErrorHandler(t *testing.T) {
	t.Run("logs", func(t *testing.T) {
		buf := captureLog(t)
		r := &recorder{err: errors.New("pq: connection refused")}
		_, _ = Define("search_docs", "Search the docs", r).Call(context.Background(), Query{Text: "q"})
		if got := buf.String(); got != "fluxorag: search_docs: pq: connection refused\n" {
			t.Fatalf("logged %q", got)
		}
	})
	t.Run("canceled is silent", func(t *testing.T) {
		buf := captureLog(t)
		r := &recorder{err: fmt.Errorf("query: %w", context.Canceled)}
		_, err := Define("search_docs", "Search the docs", r).Call(context.Background(), Query{Text: "q"})
		if err != fluxo.NewHTTPError(503, UnavailableMessage) {
			t.Fatalf("got %v", err)
		}
		if got := buf.String(); got != "" {
			t.Fatalf("logged %q", got)
		}
	})
	t.Run("canceled request is silent", func(t *testing.T) {
		buf := captureLog(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := &recorder{err: errors.New("driver: connection closed")}
		_, err := Define("search_docs", "Search the docs", r).Call(ctx, Query{Text: "q"})
		if err != fluxo.NewHTTPError(503, UnavailableMessage) {
			t.Fatalf("got %v", err)
		}
		if got := buf.String(); got != "" {
			t.Fatalf("logged %q", got)
		}
	})
	t.Run("nil handler keeps default", func(t *testing.T) {
		buf := captureLog(t)
		r := &recorder{err: errors.New("pq: connection refused")}
		_, _ = Define("search_docs", "Search the docs", r, WithErrorHandler(nil)).Call(context.Background(), Query{Text: "q"})
		if got := buf.String(); got != "fluxorag: search_docs: pq: connection refused\n" {
			t.Fatalf("logged %q", got)
		}
	})
}

func TestCall_PassesContext(t *testing.T) {
	u := &user{ID: "u1"}
	ctx := fluxo.WithAuthenticatedUser(context.Background(), u)
	var seen *user
	var ok bool
	r := RetrieverFunc(func(ctx context.Context, q Query) ([]Document, error) {
		seen, ok = fluxo.AuthenticatedUser[*user](ctx)
		return nil, nil
	})
	if _, err := Define("search_docs", "Search the docs", r).Call(ctx, Query{Text: "q"}); err != nil {
		t.Fatal(err)
	}
	if !ok || seen != u {
		t.Fatalf("retriever saw %v %v", seen, ok)
	}
}

func TestRetrieverFunc(t *testing.T) {
	called := false
	r := RetrieverFunc(func(ctx context.Context, q Query) ([]Document, error) {
		called = true
		return docs(1), nil
	})
	res, err := Define("search_docs", "Search the docs", r).Call(context.Background(), Query{Text: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if !called || !reflect.DeepEqual(res.Documents, docs(1)) {
		t.Fatalf("called=%v documents=%+v", called, res.Documents)
	}
}

func TestDefine_Panics(t *testing.T) {
	cases := []struct {
		name, fname, desc string
		r                 Retriever
		opts              []Option
		want              string
	}{
		{"nil retriever", "search_docs", "Search the docs", nil, nil, `fluxorag: Define: "search_docs": retriever`},
		{"nil pointer retriever", "search_docs", "Search the docs", (*recorder)(nil), nil, `fluxorag: Define: "search_docs": retriever`},
		{"nil func retriever", "search_docs", "Search the docs", RetrieverFunc(nil), nil, `fluxorag: Define: "search_docs": retriever`},
		{"zero default limit", "search_docs", "Search the docs", &recorder{}, []Option{WithDefaultLimit(0)}, "fluxorag: Define"},
		{"zero max limit", "search_docs", "Search the docs", &recorder{}, []Option{WithMaxLimit(0)}, "fluxorag: Define"},
		{"negative max limit", "search_docs", "Search the docs", &recorder{}, []Option{WithMaxLimit(-1)}, "fluxorag: Define"},
		{"bad name", "bad name", "Search the docs", &recorder{}, nil, "fluxo: Define"},
		{"empty description", "search_docs", "", &recorder{}, nil, "fluxo: Define"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				msg := fmt.Sprint(recover())
				if !strings.Contains(msg, tc.want) {
					t.Fatalf("panic %q does not contain %q", msg, tc.want)
				}
			}()
			Define(tc.fname, tc.desc, tc.r, tc.opts...)
		})
	}
}

func TestServe(t *testing.T) {
	do := func(search *fluxo.Func[Query, Result], method, target, body string) *httptest.ResponseRecorder {
		app := fluxo.New()
		app.GET("/search", fluxo.Serve(search))
		app.POST("/search", fluxo.Serve(search))
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		return w
	}

	t.Run("GET with limit", func(t *testing.T) {
		r := &recorder{docs: docs(5)}
		w := do(Define("search_docs", "Search the docs", r), http.MethodGet, "/search?query=refund&limit=2", "")
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var res Result
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if len(res.Documents) != 2 {
			t.Fatalf("got %d documents", len(res.Documents))
		}
		if want := (Query{Text: "refund", Limit: 2}); r.query != want {
			t.Fatalf("retriever saw %+v", r.query)
		}
	})

	t.Run("POST default limit", func(t *testing.T) {
		r := &recorder{}
		w := do(Define("search_docs", "Search the docs", r), http.MethodPost, "/search", `{"query":"refund"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		if r.query.Limit != 5 {
			t.Fatalf("retriever saw %+v", r.query)
		}
	})

	t.Run("GET without query", func(t *testing.T) {
		w := do(Define("search_docs", "Search the docs", &recorder{}), http.MethodGet, "/search", "")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("hidden error", func(t *testing.T) {
		r := &recorder{err: errors.New("pq: connection refused")}
		quiet := WithErrorHandler(func(context.Context, error) {})
		w := do(Define("search_docs", "Search the docs", r, quiet), http.MethodGet, "/search?query=refund", "")
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var got, want any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		_ = json.Unmarshal([]byte(`{"status":503,"message":"search is temporarily unavailable"}`), &want)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("body %s", w.Body.String())
		}
		if strings.Contains(w.Body.String(), "pq:") {
			t.Fatalf("body leaks the error: %s", w.Body.String())
		}
	})

	t.Run("HTTP error status", func(t *testing.T) {
		r := &recorder{err: fmt.Errorf("lookup: %w", fluxo.NotFound("collection not found"))}
		w := do(Define("search_docs", "Search the docs", r), http.MethodGet, "/search?query=refund", "")
		if w.Code != http.StatusNotFound {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	})
}
