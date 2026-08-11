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
	"github.com/gin-gonic/gin/binding"
)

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
		var req Req

		// Bind body for non-GET/HEAD requests with a payload.
		if ctx.Request.Method != http.MethodGet && ctx.Request.Method != http.MethodHead && ctx.Request.ContentLength != 0 {
			contentType := ctx.ContentType()

			switch contentType {
			case gin.MIMEPOSTForm:
				if err := ctx.ShouldBind(&req); err != nil {
					ctx.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Form binding failed: %v", err)})
					return
				}
			case gin.MIMEMultipartPOSTForm:
				if err := ctx.ShouldBind(&req); err != nil {
					ctx.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Multipart binding failed: %v", err)})
					return
				}
			default:
				if err := ctx.ShouldBindBodyWith(&req, binding.JSON); err != nil {
					ctx.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("JSON binding failed: %v", err)})
					return
				}
			}
		}

		// Bind query, path and header parameters.
		if err := ctx.ShouldBindQuery(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Query binding failed: %v", err)})
			return
		}
		if err := ctx.ShouldBindUri(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Path binding failed: %v", err)})
			return
		}
		if err := ctx.ShouldBindHeader(&req); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Header binding failed: %v", err)})
			return
		}

		// Validate the request if it's a struct.
		if reqType != nil && (reqType.Kind() == reflect.Struct || (reqType.Kind() == reflect.Ptr && reqType.Elem().Kind() == reflect.Struct)) {
			if err := validateStruct(ctx, &req); err != nil {
				ctx.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Validation failed: %v", err)})
				return
			}
		}

		// Upgrade to a persistent event stream.
		fc := &Context{Context: ctx}
		stream := NewSSEStream(fc)
		defer stream.Close()

		// Errors after the stream is established are pushed as an "error" event.
		if err := fn(fc, req, stream); err != nil {
			if httpErr, ok := err.(HTTPError); ok {
				_ = stream.Send("error", HTTPError{Status: httpErr.Status, Message: httpErr.Message})
			} else {
				_ = stream.Send("error", gin.H{"message": fmt.Sprintf("Stream error: %v", err)})
			}
		}
	}
	return handler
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
