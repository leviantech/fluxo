// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.
package fluxo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

// sseResponse marks a handler registered by HandleSSE so the OpenAPI generator
// describes its 200 response as an event stream instead of a JSON body.
type sseResponse struct{}

var sseResponseType = reflect.TypeOf(sseResponse{})

// SSEHandlerFunc is the callback signature for HandleSSE. It receives the
// bound request and an open stream the handler writes events to.
type SSEHandlerFunc[Req any] func(ctx *Context, req Req, stream *SSEStream) error

// HandleSSE wraps a type-safe Server-Sent Events handler. It performs the same
// automatic binding (query, path, header, and body for non-GET requests) and
// validation as Handle, then upgrades the response to a persistent event
// stream. The connection stays open until the handler returns, the stream is
// closed, or the client disconnects.
//
// Inside the callback use stream.Send / stream.SendRaw to push events and
// select on stream.Done() to react to client disconnects.
func HandleSSE[Req any](fn SSEHandlerFunc[Req]) gin.HandlerFunc {
	var reqZero Req
	reqType := reflect.TypeOf(reqZero)

	handler := func(ctx *gin.Context) {
		req, err := bindRequest[Req](ctx, settingsOf(ctx).strictJSON)
		if err != nil {
			respondError(ctx, err)
			return
		}

		// Upgrade to a persistent event stream.
		fc := &Context{Context: ctx}
		stream := NewSSEStream(fc)
		defer stream.Close()

		// Errors after the stream is established are pushed as an "error" event.
		if err := fn(fc, req, stream); err != nil {
			sendStreamError(stream, err)
		}
	}

	for _, ct := range detectContentTypes(reqType) {
		registerHandlerTypes(handler, reqType, sseResponseType, ct)
	}
	return handler
}

// sendStreamError pushes the "error" event for err.
func sendStreamError(stream *SSEStream, err error) {
	payload, encodeErr := json.Marshal(streamErrorBody(stream.ctx, err))
	if encodeErr != nil {
		logError(stream.ctx.Context, "fluxo: error event could not be encoded", encodeErr)
		payload, _ = json.Marshal(internalStreamErrorBody())
	}
	_ = stream.SendRaw("error", string(payload))
}

func internalStreamErrorBody() gin.H { return gin.H{"message": "Internal server error"} }

// streamErrorBody returns the data of the "error" event for err. Like
// DefaultErrorHandler, it keeps the text of an unknown error in the log.
func streamErrorBody(ctx *Context, err error) any {
	if handle := settingsOf(ctx.Context).errorHandler; handle != nil {
		_, body := handle(ctx, err)
		return body
	}
	if httpErr, ok := asHTTPError(err); ok {
		return httpErr
	}
	logError(ctx.Context, "fluxo: event stream failed", err)
	return internalStreamErrorBody()
}

// SSEStream is a Server-Sent Events connection. All writes are flushed
// immediately so the client receives each event in real time.
type SSEStream struct {
	ctx  *Context
	mu   sync.Mutex
	once sync.Once
	done chan struct{}
}

// NewSSEStream upgrades the current response to a text/event-stream connection.
// gin's ResponseWriter always supports flushing, so the stream is ready to use
// immediately.
func NewSSEStream(ctx *Context) *SSEStream {
	headers := ctx.Writer.Header()
	headers.Set("Content-Type", "text/event-stream")
	headers.Set("Cache-Control", "no-cache")
	headers.Set("Connection", "keep-alive")
	headers.Set("X-Accel-Buffering", "no") // Disable proxy buffering (nginx)
	ctx.Writer.WriteHeader(http.StatusOK)

	s := &SSEStream{ctx: ctx, done: make(chan struct{})}

	// Close the stream when the client disconnects. Snapshot the request
	// context here: the goroutine must not read ctx.Request later, because
	// gin returns the Context to its pool (and reuses it for the next
	// request) as soon as ServeHTTP returns.
	reqCtx := ctx.Request.Context()
	go func() {
		select {
		case <-reqCtx.Done():
			s.Close()
		case <-s.done:
		}
	}()

	return s
}

// Send marshals data to JSON and pushes it as an event with the given name.
// An empty event name writes only the data field. It returns an error if the
// JSON encoding fails or the underlying write fails.
func (s *SSEStream) Send(event string, data any) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("SSE encode failed: %w", err)
	}
	return s.sendLines(event, string(payload))
}

// SendRaw pushes data as a raw string event. Multi-line data is split into
// multiple "data:" fields as required by the SSE specification.
func (s *SSEStream) SendRaw(event, data string) error {
	return s.sendLines(event, data)
}

// Comment writes an SSE comment line (": text"), which clients ignore but
// which keeps the connection alive through intermediaries.
func (s *SSEStream) Comment(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	line := ": " + strings.ReplaceAll(text, "\n", "\n: ") + "\n\n"
	if _, err := s.ctx.Writer.WriteString(line); err != nil {
		return err
	}
	s.ctx.Writer.Flush()
	return nil
}

// Ping sends a keep-alive comment to prevent the connection from being closed
// by idle timeouts.
func (s *SSEStream) Ping() error {
	return s.Comment("ping")
}

// Done returns a channel that is closed when the client disconnects or the
// stream is closed. Handlers should select on it to stop long-running loops.
func (s *SSEStream) Done() <-chan struct{} {
	return s.done
}

// Close terminates the stream and releases the underlying connection. It is
// safe to call multiple times.
func (s *SSEStream) Close() {
	s.once.Do(func() {
		close(s.done)
	})
}

func (s *SSEStream) sendLines(event, data string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var buf bytes.Buffer
	if event != "" {
		buf.WriteString("event: " + event + "\n")
	}
	for _, line := range strings.Split(strings.ReplaceAll(data, "\r\n", "\n"), "\n") {
		buf.WriteString("data: " + line + "\n")
	}
	buf.WriteString("\n")

	if _, err := s.ctx.Writer.Write(buf.Bytes()); err != nil {
		return err
	}
	s.ctx.Writer.Flush()
	return nil
}
