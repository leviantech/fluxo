// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"context"
	"errors"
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
