// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log"

	"github.com/gin-gonic/gin"
	"github.com/leviantech/fluxo"
)

// AnonymousUserID is the user id Chat runs under when no WithUserID option is
// given.
const AnonymousUserID = "anonymous"

// ChatRequest is the JSON body Chat accepts.
type ChatRequest struct {
	Message   string `json:"message" validate:"required" jsonschema:"The user's message"`
	SessionID string `json:"session_id" jsonschema:"Session to continue; omit to start a new one"`
}

// chatConfig holds the options of Chat.
type chatConfig struct {
	userID       func(c *fluxo.Context) string
	modelContext func(c *fluxo.Context) map[string]any
	onError      func(c *fluxo.Context, err error)
	filter       func(Event) (Event, bool)
}

// ChatOption configures Chat.
type ChatOption func(*chatConfig)

// WithUserID sets the function Chat calls on each request to get the id of
// the user it runs for, typically from what an authentication middleware put
// on the request. Sessions belong to a user: a session id is only continued
// for the user it was created for.
//
// Without WithUserID every request runs as AnonymousUserID, so all callers
// share one user: a conversation is then kept apart from others only by its
// unguessable session id, and model-context values with the "user:" prefix
// are shared by every caller. An application that has users should pass
// WithUserID.
//
// If fn returns "", Chat treats it as a bug in the application's
// authentication rather than as an anonymous user: the response is a single
// error event with GenericErrorMessage, the error handler receives the error
// (see WithErrorHandler), and the model is not called. A nil fn is ignored.
func WithUserID(fn func(c *fluxo.Context) string) ChatOption {
	return func(cfg *chatConfig) {
		if fn != nil {
			cfg.userID = fn
		}
	}
}

// WithModelContextFunc sets the function Chat calls on each request to get the
// model context of the run, for example the user's name taken from the
// request. Its values are passed to the run as with WithModelContext, which is
// the form of this option for Stream and Ask; read WithModelContext for what
// the values do, how long they stay in the session, and why they are not the
// place for secrets. A nil fn is ignored, and fn may return nil.
func WithModelContextFunc(fn func(c *fluxo.Context) map[string]any) ChatOption {
	return func(cfg *chatConfig) {
		if fn != nil {
			cfg.modelContext = fn
		}
	}
}

// WithErrorHandler sets the function Chat calls, with the full error, whenever a run
// ends in an error event. The default writes it with the standard library's log package.
//
// The client receives only the client-safe message of the error (see
// Event.Payload), so this is where the real error is seen. fn is called at
// most once per request: with Event.Err when the run ends in an error event,
// before the event is sent to the client; or, if sending an event to the
// client fails first, with that failure (for example an event whose JSON
// cannot be encoded, or a connection that dropped), in which case Chat ends
// the stream with an error event carrying GenericErrorMessage if it still
// can. A failure to send the error event of a run that fn has already
// received is not reported again.
//
// fn receives every error, including context.Canceled and other errors of a
// client that went away. The default handler logs nothing when the error is
// context.Canceled or when the request's context is already done, whatever
// the error is: a client that leaves is not a server fault. Nor does it log a
// client's own fault, an error that is or wraps a fluxo.HTTPError (value or
// pointer) with a status below 500, such as the 400 of a blank message. A nil
// fn leaves the default in place.
func WithErrorHandler(fn func(c *fluxo.Context, err error)) ChatOption {
	return func(cfg *chatConfig) {
		if fn != nil {
			cfg.onError = fn
		}
	}
}

// WithEventFilter sets a function that sees every delta, tool_call and
// tool_result event before Chat sends it: Chat sends the event fn returns in
// its place, or nothing when fn reports false. Use it to keep tool activity
// from the client, or to redact what a tool returned:
//
//	fluxoagent.WithEventFilter(func(e fluxoagent.Event) (fluxoagent.Event, bool) {
//		return e, e.Kind != fluxoagent.KindToolCall && e.Kind != fluxoagent.KindToolResult
//	})
//
// The session, done and error events never pass through fn and are always
// sent, so the stream still starts with session and ends with exactly one of
// done or error. For the same reason an event that fn returns with one of
// those kinds is dropped. The filter changes only what the client receives:
// the model and the session history are unaffected. A nil fn is ignored.
func WithEventFilter(fn func(Event) (Event, bool)) ChatOption {
	return func(cfg *chatConfig) {
		if fn != nil {
			cfg.filter = fn
		}
	}
}

// filterEvents passes events through, giving each delta, tool_call and
// tool_result event to fn first (see WithEventFilter).
func filterEvents(events iter.Seq[Event], fn func(Event) (Event, bool)) iter.Seq[Event] {
	return func(yield func(Event) bool) {
		for e := range events {
			switch e.Kind {
			case KindDelta, KindToolCall, KindToolResult:
				var keep bool
				if e, keep = fn(e); !keep {
					continue
				}
				switch e.Kind {
				case KindDelta, KindToolCall, KindToolResult:
				default:
					continue
				}
			}
			if !yield(e) {
				return
			}
		}
	}
}

func logChatError(c *fluxo.Context, err error) {
	if errors.Is(err, context.Canceled) || (c != nil && c.Request != nil && c.Request.Context().Err() != nil) || isClientFault(err) {
		return
	}
	log.Printf("fluxoagent: chat: %v", err)
}

// isClientFault reports whether err is or wraps a fluxo.HTTPError (value or
// non-nil pointer) whose status is below 500.
func isClientFault(err error) bool {
	var he fluxo.HTTPError
	var hp *fluxo.HTTPError
	switch {
	case errors.As(err, &he):
		return he.Status < 500
	case errors.As(err, &hp):
		return hp != nil && hp.Status < 500
	}
	return false
}

// errEmptyUserID is the error of a request whose WithUserID function returned "".
var errEmptyUserID = errors.New("fluxoagent: Chat: the WithUserID function returned an empty user id")

// Chat returns a Gin handler that runs a on each request and streams the run to
// the client as Server-Sent Events. It is built on fluxo.HandleSSE, so the
// body is bound and validated like any Fluxo handler (a missing message is a
// plain 400 JSON response, before any stream is opened), and an app created
// with WithSwagger documents the endpoint with ChatRequest as its body and a
// text/event-stream response.
//
// The request is a ChatRequest:
//
//	{"message": "What's the weather in Oslo?", "session_id": "<optional>"}
//
// The response is a stream of events, each named after its EventKind and
// carrying the JSON of Event.Payload:
//
//	event: session      data: {"session_id":"<id>","new":true}
//	event: delta        data: {"text":"<chunk>"}
//	event: tool_call    data: {"name":"<tool>","arguments":{...}}
//	event: tool_result  data: {"name":"<tool>","result":{...}}
//	event: done         data: {}
//	event: error        data: {"message":"<client-safe message>"}
//
// When the run starts, the first event is session. A missing or empty message
// never opens a stream: binding rejects it with the plain 400 JSON response
// described above. A message of only whitespace, an empty user id (see
// WithUserID) or a failure of the session service ends the request before the
// session event, with a single error event. Either way the last event of a
// stream is exactly one of done or error. An error event's message is
// the Message of a fluxo.HTTPError, or else GenericErrorMessage; the full
// error goes to the error handler (see WithErrorHandler), which by default
// logs it. If an event cannot be sent (for example a tool result holding NaN,
// which JSON cannot encode), the stream ends with an error event carrying
// GenericErrorMessage, and the error handler receives the send failure.
//
// Sessions: a client starts a conversation by omitting session_id and
// continues it by sending back the session_id of the session event. A client
// cannot choose its own id: an id that is unknown, expired, or belongs to
// another user starts a new session with a server-generated id, reported with
// "new":true, so a client should always keep the id of the latest session
// event.
//
// The run uses the request's context.Context: values set on it by middleware,
// for example with fluxo.Context.SetContextValue, reach the agent's tools, and
// a client that disconnects cancels the run.
//
// tool_call events carry the arguments the model passed to a tool, and
// tool_result events what the tool returned, including the text of an error it
// returned: by default, whatever a tool returns is visible to the caller of
// this endpoint. A panic in a tool passed through Config.ADKTools reaches
// tool_result with ADK's stack trace (tools made with ToolOf report the panic
// without it). WithEventFilter drops or rewrites these events before they are
// sent.
//
// If a run ends while a tool call is in flight (for example because the client
// disconnected), the call is answered in the session as interrupted, so the
// next turn of the session works; see Agent.Stream.
//
// The run's user is AnonymousUserID unless WithUserID is given; see WithUserID
// for why an application with users should pass it. WithModelContextFunc gives
// the model per-request values.
func Chat(a *Agent, opts ...ChatOption) gin.HandlerFunc {
	cfg := chatConfig{onError: logChatError}
	for _, opt := range opts {
		opt(&cfg)
	}
	// The handler never returns an error: fluxo.HandleSSE would send its own
	// error event, in another form than the ones Chat sends.
	return fluxo.HandleSSE(func(c *fluxo.Context, req ChatRequest, stream *fluxo.SSEStream) error {
		reported := false
		report := func(err error) {
			if !reported {
				reported = true
				cfg.onError(c, err)
			}
		}
		// fail reports err and makes one attempt to end the stream with a
		// client-safe error event; if the connection is gone it fails too.
		fail := func(err error) error {
			report(err)
			_ = stream.Send(string(KindError), Event{Kind: KindError, Err: err}.Payload())
			return nil
		}

		userID := AnonymousUserID
		if cfg.userID != nil {
			if userID = cfg.userID(c); userID == "" {
				return fail(errEmptyUserID)
			}
		}
		var runOpts []RunOption
		if cfg.modelContext != nil {
			runOpts = append(runOpts, WithModelContext(cfg.modelContext(c)))
		}
		events := a.Stream(c.Request.Context(), userID, req.SessionID, req.Message, runOpts...)
		if cfg.filter != nil {
			events = filterEvents(events, cfg.filter)
		}
		if err := Forward(stream, reportErrors(events, report)); err != nil && !reported {
			return fail(fmt.Errorf("sending an event to the client failed: %w", err))
		}
		return nil
	})
}

// reportErrors passes events through, calling report with the error of each
// error event before yielding it.
func reportErrors(events iter.Seq[Event], report func(error)) iter.Seq[Event] {
	return func(yield func(Event) bool) {
		for e := range events {
			if e.Kind == KindError {
				report(e.Err)
			}
			if !yield(e) {
				return
			}
		}
	}
}

// Forward writes events to stream, each as an event named after its Kind
// whose data is the JSON of its Payload: stream.Send(string(e.Kind),
// e.Payload()). It is for an application that keeps the agent behind a
// usecase and writes its own handler with fluxo.HandleSSE:
//
//	app.POST("/support", fluxo.HandleSSE(func(c *fluxo.Context, r SupportRequest, s *fluxo.SSEStream) error {
//		return fluxoagent.Forward(s, support.Stream(c.Request.Context(), userOf(c), r.SessionID, r.Text))
//	}))
//
// Forward sends each event's Payload, so error text is client-safe (see
// Event.Payload) and the full error is not sent. A handler that needs the full
// error reads Event.Err from the sequence before forwarding:
//
//	return fluxoagent.Forward(s, func(yield func(fluxoagent.Event) bool) {
//		for e := range events {
//			if e.Kind == fluxoagent.KindError { log.Print(e.Err) } // the full error, server-side only
//			if !yield(e) { return }
//		}
//	})
//
// Forward returns nil after it has sent a done or an error event, and stops
// reading events there, so fluxo.HandleSSE does not send a second error event.
// If a Send fails, Forward returns that error and stops reading, which stops a
// run made by Stream. A Send fails when the client has gone, and also when an
// event's JSON cannot be encoded (for example a tool result holding NaN). It
// also returns nil if events ends without a done or error event.
//
// Returning Forward's error from the fluxo.HandleSSE function, as in the
// example above, makes HandleSSE send its own error event, whose data is not in
// the form of this package's events; before core v0.5.0 it also held the error
// text, which is not client-safe. To avoid both, log the error, send an error
// event with GenericErrorMessage, and return nil. Chat does this.
func Forward(stream *fluxo.SSEStream, events iter.Seq[Event]) error {
	for e := range events {
		if err := stream.Send(string(e.Kind), e.Payload()); err != nil {
			return err
		}
		if e.Kind == KindDone || e.Kind == KindError {
			return nil
		}
	}
	return nil
}
