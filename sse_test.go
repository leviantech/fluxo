// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type sseEventReq struct {
	Room   string `uri:"room" validate:"required"`
	Limit  int    `form:"limit"`
	APIKey string `header:"X-API-Key"`
}

func TestHandleSSE_StreamsEvents(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	app.GET("/rooms/:room/events", HandleSSE(func(ctx *Context, req sseEventReq, stream *SSEStream) error {
		if req.Room == "" || req.APIKey == "" {
			return BadRequest("missing room or api key")
		}
		if err := stream.Send("joined", gin.H{"room": req.Room}); err != nil {
			return err
		}
		if err := stream.SendRaw("raw", "line1\nline2"); err != nil {
			return err
		}
		_ = stream.Ping()
		return nil
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/rooms/lobby/events?limit=10", nil)
	r.Header.Set("X-API-Key", "secret")
	app.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type=%q, want text/event-stream", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control=%q, want no-cache", cc)
	}

	body := w.Body.String()
	for _, want := range []string{
		"event: joined\n",
		`data: {"room":"lobby"}` + "\n\n",
		"event: raw\n",
		"data: line1\n",
		"data: line2\n\n",
		": ping\n\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q\nbody:\n%s", want, body)
		}
	}
}

func TestHandleSSE_RuntimeErrorPushesEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	app.GET("/events", HandleSSE(func(ctx *Context, req struct{}, stream *SSEStream) error {
		_ = stream.Send("started", gin.H{"ok": true})
		return NewHTTPError(501, "boom")
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/events", nil)
	app.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200 (stream already established)", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "event: error\n") || !strings.Contains(body, `"message":"boom"`) {
		t.Errorf("expected error event in body:\n%s", body)
	}
}

func TestHandleSSE_BindingAndValidationErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	type queryReq struct {
		Room string `form:"room" validate:"required"`
	}
	app.GET("/events", HandleSSE(func(ctx *Context, req queryReq, stream *SSEStream) error {
		return nil
	}))

	t.Run("Validation error (missing query param)", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/events", nil)
		app.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status=%d, want 400", w.Code)
		}
	})

	t.Run("Header binding error", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		app2 := New()
		type R struct {
			APIKey int `header:"X-API-Key"`
		}
		app2.GET("/events", HandleSSE(func(ctx *Context, req R, stream *SSEStream) error {
			return nil
		}))
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/events", nil)
		r.Header.Set("X-API-Key", "not-a-number")
		app2.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status=%d, want 400", w.Code)
		}
	})
}

func TestSSEStream_DoneOnClientDisconnect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	app.GET("/events", HandleSSE(func(ctx *Context, req struct{}, stream *SSEStream) error {
		select {
		case <-stream.Done():
			return nil
		case <-time.After(5 * time.Second):
			return errors.New("timed out waiting for disconnect")
		}
	}))

	reqCtx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(reqCtx)

	served := make(chan struct{})
	go func() {
		app.ServeHTTP(httptest.NewRecorder(), r)
		close(served)
	}()

	// Let the handler establish the stream, then simulate a client disconnect.
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case <-served:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return after client disconnect")
	}
}

func TestSSEStream_CloseIsIdempotent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	app.GET("/events", HandleSSE(func(ctx *Context, req struct{}, stream *SSEStream) error {
		stream.Close()
		stream.Close()
		return nil
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/events", nil)
	app.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestHandleSSE_BodyBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)

	type bodyReq struct {
		Name string `form:"name" json:"name" validate:"required"`
	}
	app := New()
	app.POST("/events", HandleSSE(func(ctx *Context, req bodyReq, stream *SSEStream) error {
		return stream.Send("echo", gin.H{"name": req.Name})
	}))

	t.Run("form", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader("name=alice"))
		r.Header.Set("Content-Type", gin.MIMEPOSTForm)
		app.ServeHTTP(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", w.Code)
		}
		if body := w.Body.String(); !strings.Contains(body, `"name":"alice"`) {
			t.Errorf("expected echoed name in body:\n%s", body)
		}
	})

	t.Run("multipart", func(t *testing.T) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		if err := mw.WriteField("name", "carol"); err != nil {
			t.Fatal(err)
		}
		mw.Close()

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/events", &buf)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		app.ServeHTTP(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", w.Code)
		}
		if body := w.Body.String(); !strings.Contains(body, `"name":"carol"`) {
			t.Errorf("expected echoed name in body:\n%s", body)
		}
	})

	t.Run("json", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(`{"name":"bob"}`))
		r.Header.Set("Content-Type", gin.MIMEJSON)
		app.ServeHTTP(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", w.Code)
		}
		if body := w.Body.String(); !strings.Contains(body, `"name":"bob"`) {
			t.Errorf("expected echoed name in body:\n%s", body)
		}
	})
}

func TestHandleSSE_BodyBindingErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)

	type ageReq struct {
		Age int `form:"age"`
	}
	app := New()
	app.POST("/events", HandleSSE(func(ctx *Context, req ageReq, stream *SSEStream) error {
		return nil
	}))

	t.Run("invalid json", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(`{`))
		r.Header.Set("Content-Type", gin.MIMEJSON)
		app.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status=%d, want 400", w.Code)
		}
	})

	t.Run("form binding failure", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader("age=not-a-number"))
		r.Header.Set("Content-Type", gin.MIMEPOSTForm)
		app.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status=%d, want 400", w.Code)
		}
	})

	t.Run("multipart binding failure", func(t *testing.T) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		if err := mw.WriteField("age", "not-a-number"); err != nil {
			t.Fatal(err)
		}
		mw.Close()

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/events", &buf)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		app.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status=%d, want 400", w.Code)
		}
	})
}

func TestHandleSSE_QueryBindingError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	app.GET("/events", HandleSSE(func(ctx *Context, req sseEventReq, stream *SSEStream) error {
		return nil
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/events?limit=not-a-number", nil)
	r.Header.Set("X-API-Key", "secret")
	app.ServeHTTP(w, r)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status=%d, want 400", w.Code)
	}
}

func TestHandleSSE_UriBindingError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	type roomReq struct {
		Room int `uri:"room"`
	}
	app.GET("/rooms/:room/events", HandleSSE(func(ctx *Context, req roomReq, stream *SSEStream) error {
		return nil
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/rooms/not-a-number/events", nil)
	app.ServeHTTP(w, r)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status=%d, want 400", w.Code)
	}
}

func TestHandleSSE_PointerRequestValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	type ptrReq struct {
		Name string `json:"name" validate:"required"`
	}
	app.POST("/events", HandleSSE(func(ctx *Context, req *ptrReq, stream *SSEStream) error {
		return nil
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", gin.MIMEJSON)
	app.ServeHTTP(w, r)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status=%d, want 400", w.Code)
	}
}

func TestHandleSSE_GenericErrorPushesEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	app.GET("/events", HandleSSE(func(ctx *Context, req struct{}, stream *SSEStream) error {
		return errors.New("kaboom")
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/events", nil)
	app.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "event: error\n") || !strings.Contains(body, `data: {"message":"Internal server error"}`) || strings.Contains(body, "kaboom") {
		t.Errorf("expected generic error event in body:\n%s", body)
	}
}

func TestSSEStream_SendJSONEncodeError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	app.GET("/events", HandleSSE(func(ctx *Context, req struct{}, stream *SSEStream) error {
		return stream.Send("bad", make(chan int))
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/events", nil)
	app.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `data: {"message":"Internal server error"}`) {
		t.Errorf("expected error event in body:\n%s", body)
	}
}

func TestSSEStream_CommentMultiline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	app.GET("/events", HandleSSE(func(ctx *Context, req struct{}, stream *SSEStream) error {
		return stream.Comment("keep\nalive")
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/events", nil)
	app.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	if body := w.Body.String(); !strings.Contains(body, ": keep\n: alive\n\n") {
		t.Errorf("expected multiline comment in body:\n%s", body)
	}
}

func TestSSEStream_SendEmptyEventAndCRLF(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()

	app.GET("/events", HandleSSE(func(ctx *Context, req struct{}, stream *SSEStream) error {
		return stream.SendRaw("", "a\r\nb")
	}))

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/events", nil)
	app.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, "event:") {
		t.Errorf("empty event name must not emit event line:\n%s", body)
	}
	if !strings.Contains(body, "data: a\ndata: b\n\n") {
		t.Errorf("expected CRLF-split data lines in body:\n%s", body)
	}
}

// failingWriter simulates a broken connection: every write fails.
type failingWriter struct {
	gin.ResponseWriter
}

func (f failingWriter) Write(data []byte) (int, error)     { return 0, errors.New("write failed") }
func (f failingWriter) WriteString(s string) (int, error)  { return 0, errors.New("write failed") }

func TestSSEStream_WriteErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginCtx.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	ginCtx.Writer = failingWriter{ginCtx.Writer}

	s := NewSSEStream(&Context{Context: ginCtx})
	defer s.Close()

	if err := s.Comment("keepalive"); err == nil {
		t.Error("Comment: want write error, got nil")
	}
	if err := s.Ping(); err == nil {
		t.Error("Ping: want write error, got nil")
	}
	if err := s.Send("e", gin.H{"ok": true}); err == nil {
		t.Error("Send: want write error, got nil")
	}
	if err := s.SendRaw("e", "payload"); err == nil {
		t.Error("SendRaw: want write error, got nil")
	}
}

// The stream's disconnect watcher must not read the pooled *gin.Context:
// gin hands that context to the next request once the handler returns, and a
// handler may replace its Request (SetContextValue) while the stream is open.
// Run with -race.
func TestSSEStream_WatcherDoesNotReadThePooledContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	type tenantKey struct{}

	// get makes n requests, one after the other, and checks each body.
	get := func(t *testing.T, app *App, n int, want string) {
		t.Helper()
		srv := httptest.NewServer(app)
		defer srv.Close()
		for i := 0; i < n; i++ {
			res, err := http.Get(srv.URL + "/events")
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if string(body) != want {
				t.Fatalf("request %d: body %q, want %q", i, body, want)
			}
		}
	}

	// The race detector sees a late read of the pooled context only when the
	// watcher's read is still in its history at the next request, so this
	// case needs many requests; the SetContextValue case races every time.
	t.Run("sequential requests on one engine", func(t *testing.T) {
		app := New()
		app.GET("/events", HandleSSE(func(ctx *Context, req struct{}, stream *SSEStream) error {
			return stream.Send("open", gin.H{})
		}))
		get(t, app, 1000, "event: open\ndata: {}\n\n")
	})

	t.Run("SetContextValue after the stream is open", func(t *testing.T) {
		app := New()
		app.GET("/events", HandleSSE(func(ctx *Context, req struct{}, stream *SSEStream) error {
			if err := stream.Send("open", gin.H{}); err != nil {
				return err
			}
			ctx.SetContextValue(tenantKey{}, "t1")
			tenant, _ := ctx.Request.Context().Value(tenantKey{}).(string)
			return stream.Send("tenant", gin.H{"tenant": tenant})
		}))
		get(t, app, 5, "event: open\ndata: {}\n\nevent: tenant\ndata: {\"tenant\":\"t1\"}\n\n")
	})
}
