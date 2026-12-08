// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/leviantech/fluxo"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// EventKind names what an Event reports. Its value is also the event name on
// the wire.
type EventKind string

const (
	// KindSession is the first event of a run: the session the run uses, and
	// whether it was created for it. It is not sent when the message is blank
	// or the session cannot be created; the run then consists of a single
	// KindError event.
	KindSession EventKind = "session"
	// KindDelta is a piece of the model's reply text.
	KindDelta EventKind = "delta"
	// KindToolCall reports that the model called a tool.
	KindToolCall EventKind = "tool_call"
	// KindToolResult reports what a tool returned to the model. A tool error
	// is a result too, of the form {"error": "<message>"}.
	KindToolResult EventKind = "tool_result"
	// KindDone ends a run that finished.
	KindDone EventKind = "done"
	// KindError ends a run that failed.
	KindError EventKind = "error"
)

// Event is one step of a run, as yielded by Agent.Stream. Only the fields
// named for its Kind are set. Args and Result are top-level copies owned by
// the consumer: setting or deleting their keys does not change the session
// history, but nested maps and slices are shared with it.
//
// Err is the full error, for server-side use such as logging; it may contain
// internal details. Payload is the form that is safe to send to a client.
type Event struct {
	Kind       EventKind
	SessionID  string         // session
	NewSession bool           // session
	Text       string         // delta
	ToolName   string         // tool_call, tool_result
	Args       map[string]any // tool_call
	Result     map[string]any // tool_result
	Err        error          // error
}

type sessionPayload struct {
	SessionID string `json:"session_id"`
	New       bool   `json:"new"`
}

type deltaPayload struct {
	Text string `json:"text"`
}

type toolCallPayload struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

type toolResultPayload struct {
	Name   string         `json:"name"`
	Result map[string]any `json:"result"`
}

// GenericErrorMessage is the message of an error event's Payload when its
// error carries no message meant for clients (see Event.Payload).
const GenericErrorMessage = "the agent could not complete the request"

type errorPayload struct {
	Message string `json:"message"`
}

// Payload is the JSON body of the event on the wire:
//
//	session      {"session_id":"<id>","new":<bool>}
//	delta        {"text":"<chunk>"}
//	tool_call    {"name":"<tool>","arguments":{...}}
//	tool_result  {"name":"<tool>","result":{...}}
//	done         {}
//	error        {"message":"<client-safe message>"}
//
// Payload is what is safe to send to a client; Err keeps the full error for
// server-side use. The message of an error payload is the Message of the
// fluxo.HTTPError that Err is or wraps (a message the developer meant for
// clients), and otherwise GenericErrorMessage, so internal error text such as
// a database or model provider error never reaches a client.
//
// A nil Args or Result is sent as {}. Payload returns nil for an unknown Kind.
func (e Event) Payload() any {
	switch e.Kind {
	case KindSession:
		return sessionPayload{SessionID: e.SessionID, New: e.NewSession}
	case KindDelta:
		return deltaPayload{Text: e.Text}
	case KindToolCall:
		return toolCallPayload{Name: e.ToolName, Arguments: orEmpty(e.Args)}
	case KindToolResult:
		return toolResultPayload{Name: e.ToolName, Result: orEmpty(e.Result)}
	case KindDone:
		return struct{}{}
	case KindError:
		return errorPayload{Message: clientMessage(e.Err)}
	}
	return nil
}

// clientMessage returns the Message of the fluxo.HTTPError that err is or
// wraps, or GenericErrorMessage if there is none or its Message is empty.
func clientMessage(err error) string {
	var he fluxo.HTTPError
	var hp *fluxo.HTTPError
	switch {
	case errors.As(err, &he) && he.Message != "":
		return he.Message
	case errors.As(err, &hp) && hp != nil && hp.Message != "":
		return hp.Message
	}
	return GenericErrorMessage
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// runConfig holds the options of a run.
type runConfig struct {
	// modelContext is the state delta of the run (see WithModelContext).
	modelContext map[string]any
}

// RunOption configures a single Stream or Ask call.
type RunOption func(*runConfig)

// Stream runs the agent on message for userID and yields what happens, as it
// happens. It does not depend on any transport; an HTTP handler, a usecase or
// a test consumes it the same way.
//
// Session: if sessionID names a session of userID in the agent's session
// service, the run continues it. Otherwise, including when sessionID is empty
// or belongs to another user, a new session is created with a fresh
// server-generated id (32 hex characters); the caller's id is never adopted.
// The first event is KindSession, carrying the id to send back on the next
// turn and whether it is new.
//
// The model's reply arrives as KindDelta events (streamed chunks, or the whole
// text if the model did not stream), interleaved with KindToolCall and
// KindToolResult events. Exactly one of KindDone or KindError is the last
// event, and nothing follows an error. A message that is blank yields a single
// KindError event, whose error is fluxo.BadRequest("message is required"),
// without touching the session service or the model; a failure to create the
// session also yields a single KindError event.
//
// A model failure that ADK reports as an event rather than an error (a
// response with ErrorCode set, such as a safety block or a truncated answer)
// also ends the stream with a KindError event, whose error names the code and
// message. Reply text of that response not yet sent is sent first.
//
// Values passed with WithModelContext fill the instruction's placeholders. If
// the instruction references a key that neither they nor the session state
// provide, the run ends with a KindError event before the model is called; its
// Err says to pass the key with WithModelContext and wraps
// session.ErrStateKeyNotExist, and its Payload carries GenericErrorMessage.
//
// Values carried by ctx reach the agent's tools, and cancelling ctx ends the
// run with a KindError event. If the consumer stops iterating, the run stops:
// the model is not called again and no further tool runs.
//
// When a run ends abnormally (it fails, ctx is cancelled, or the consumer
// stops before the last event), a tool call of the run that the session holds
// without a response is then answered in the session with {"error":"the tool
// call was interrupted"}, written the way ADK writes a tool's response, so the
// next turn shows the model an interrupted call rather than a history that
// model providers reject. The consumer waits for this repair: it runs before
// Stream returns, with a context detached from ctx's cancellation and bounded
// to a few seconds (Ask may then wait as long again to delete its one-shot
// session). It is best effort: a failure is logged with the standard log
// package, not reported to the consumer. A run that ends with KindDone is
// never repaired, since what it leaves open ADK left open on purpose.
//
// Some calls are never answered by the repair, since they wait for an answer
// by design: calls of long-running tools, and a delegation to a task agent
// (an llmagent.ModeTask sub-agent of an agent passed to Wrap) once the task
// has started, which ADK resumes on the next turn. A delegation cut off before
// its task started is answered like any other call, so the task does not run
// and the next turn goes to the delegating agent. A process that dies during a
// tool call still leaves the call unanswered; such a session may be rejected
// by the model provider on its next turn, and the client then needs a new
// session.
func (a *Agent) Stream(ctx context.Context, userID, sessionID, message string, opts ...RunOption) iter.Seq[Event] {
	return func(yield func(Event) bool) {
		var cfg runConfig
		for _, opt := range opts {
			opt(&cfg)
		}
		if strings.TrimSpace(message) == "" {
			yield(Event{Kind: KindError, Err: fluxo.BadRequest("message is required")})
			return
		}
		id, isNew, err := a.resolveSession(ctx, userID, sessionID)
		if err != nil {
			yield(Event{Kind: KindError, Err: err})
			return
		}
		if !yield(Event{Kind: KindSession, SessionID: id, NewSession: isNew}) {
			return
		}
		// A run that ends in done drained normally: what it leaves open,
		// ADK left open on purpose (for example a delegation to a task
		// agent that waits for the user), so only a run that ends
		// otherwise is repaired.
		ledger := callLedger{answered: map[string]bool{}, scopes: map[string]bool{}}
		drained := false
		defer func() {
			if drained {
				return
			}
			if pending := ledger.unanswered(); len(pending) > 0 {
				a.answerInterruptedCalls(ctx, userID, id, pending)
			}
		}()

		msg := genai.NewContentFromText(message, genai.RoleUser)
		var runOpts []runner.RunOption
		if len(cfg.modelContext) > 0 {
			runOpts = append(runOpts, runner.WithStateDelta(cfg.modelContext))
		}
		run := a.runner.Run(ctx, userID, id, msg, agent.RunConfig{StreamingMode: agent.StreamingModeSSE}, runOpts...)
		sawPartial := false
		for ev, err := range run {
			if err != nil {
				yield(Event{Kind: KindError, Err: missingKeyError(err)})
				return
			}
			if ev == nil {
				continue
			}
			ledger.record(ev)
			if ev.ErrorCode != "" {
				// The response failed, but may carry reply text (for
				// example a truncated answer). Send what the consumer has
				// not seen; tool calls of a failed response are not run.
				if ev.Content != nil {
					for _, p := range ev.Content.Parts {
						if p != nil && unsentText(ev, p, sawPartial) && !yield(Event{Kind: KindDelta, Text: p.Text}) {
							return
						}
					}
				}
				yield(Event{Kind: KindError, Err: fmt.Errorf("fluxoagent: model error %s: %s", ev.ErrorCode, ev.ErrorMessage)})
				return
			}
			var more bool
			if sawPartial, more = emitParts(ev, sawPartial, yield); !more {
				return
			}
		}
		drained = true
		yield(Event{Kind: KindDone})
	}
}

// emitParts yields the Fluxo events of one ADK event, part by part. Function
// calls and responses are only taken from final (non-partial) events. Text is
// taken from partial events, and from a final event only when no partial
// chunk preceded it: a final event after chunks is their aggregate, whose text
// was already sent. Thought parts are never sent.
//
// sawPartial reports whether a partial text chunk was sent since the last
// final event; emitParts returns its new value, and whether the consumer
// wants more.
func emitParts(ev *session.Event, sawPartial bool, yield func(Event) bool) (bool, bool) {
	var parts []*genai.Part
	if ev.Content != nil {
		parts = ev.Content.Parts
	}
	for _, p := range parts {
		if p == nil {
			continue
		}
		var out Event
		switch {
		case p.FunctionCall != nil && !ev.Partial:
			// Cloned: the event's maps are held in the session history.
			out = Event{Kind: KindToolCall, ToolName: p.FunctionCall.Name, Args: maps.Clone(p.FunctionCall.Args)}
		case p.FunctionResponse != nil && !ev.Partial:
			out = Event{Kind: KindToolResult, ToolName: p.FunctionResponse.Name, Result: maps.Clone(p.FunctionResponse.Response)}
		case unsentText(ev, p, sawPartial):
			out = Event{Kind: KindDelta, Text: p.Text}
			sawPartial = sawPartial || ev.Partial
		default:
			continue // includes the aggregate of chunks already sent
		}
		if !yield(out) {
			return sawPartial, false
		}
	}
	if !ev.Partial {
		sawPartial = false
	}
	return sawPartial, true
}

// unsentText reports whether p is reply text the consumer has not seen: a
// non-thought text part of a partial chunk, or of a final event when the
// model did not stream (no partial chunk was sent since the last final event).
func unsentText(ev *session.Event, p *genai.Part, sawPartial bool) bool {
	return p.Text != "" && !p.Thought && (ev.Partial || !sawPartial)
}

// callLedger records the function calls and function responses of the final
// events of a run, which are the events the runner stores in the session, and
// the isolation scopes of all its events.
type callLedger struct {
	calls    []string        // ids of calls, long-running ones excluded
	answered map[string]bool // ids of calls a response answered
	scopes   map[string]bool // isolation scopes of the run's events
}

func (l *callLedger) record(ev *session.Event) {
	if ev.IsolationScope != "" {
		l.scopes[ev.IsolationScope] = true
	}
	if ev.Partial || ev.Content == nil {
		return
	}
	for _, p := range ev.Content.Parts {
		switch {
		case p == nil:
		case p.FunctionCall != nil && p.FunctionCall.ID != "" && !slices.Contains(ev.LongRunningToolIDs, p.FunctionCall.ID):
			l.calls = append(l.calls, p.FunctionCall.ID)
		case p.FunctionResponse != nil && p.FunctionResponse.ID != "":
			l.answered[p.FunctionResponse.ID] = true
		}
	}
}

// unanswered returns the ids of the recorded calls no recorded response
// answered, except the calls that delegated to a task agent that started.
//
// ADK runs the task agent a chat agent delegates to in an isolation scope
// named after the delegation call's id, and answers that call only when the
// task finishes. Until then the open call is how ADK finds the task again: on
// the next turn it resumes the task in the same scope. So a call whose id is
// the scope of an event of the run is left open.
func (l *callLedger) unanswered() map[string]bool {
	var out map[string]bool
	for _, id := range l.calls {
		if !l.answered[id] && !l.scopes[id] {
			if out == nil {
				out = map[string]bool{}
			}
			out[id] = true
		}
	}
	return out
}

// interruptedToolCallMessage is the error the model sees for a tool call that
// a run ended without answering.
const interruptedToolCallMessage = "the tool call was interrupted"

// repairTimeout bounds the session reads and writes of answerInterruptedCalls.
const repairTimeout = 5 * time.Second

// answerInterruptedCalls appends to the session a function response with
// {"error": interruptedToolCallMessage} for each call in pending that the
// session holds without one. A call left unanswered stays in every later
// prompt of the session as a call no response follows, which model providers
// reject.
//
// The events are those ADK itself writes for tool results (see
// handleFunctionCalls in ADK's internal/llminternal/base_flow.go): one event
// per call event, holding a response part for each of its calls, with role
// "user", by the call's author, in the call's invocation and branch. The
// isolation scope and workflow node path are those ADK's wrappers stamp on
// every event of the agent that made the call.
func (a *Agent) answerInterruptedCalls(ctx context.Context, userID, sessionID string, pending map[string]bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), repairTimeout)
	defer cancel()
	fail := func(err error) {
		log.Printf("fluxoagent: could not answer the interrupted tool calls of session %s: %v", sessionID, err)
	}
	resp, err := a.sessions.Get(ctx, &session.GetRequest{AppName: a.agent.Name(), UserID: userID, SessionID: sessionID})
	if err != nil {
		fail(err)
		return
	}
	if resp == nil || resp.Session == nil {
		fail(errors.New("the session service returned no session"))
		return
	}
	stored := slices.Collect(resp.Session.Events().All())
	for _, ev := range stored {
		if ev != nil && ev.Content != nil {
			for _, p := range ev.Content.Parts {
				if p != nil && p.FunctionResponse != nil {
					delete(pending, p.FunctionResponse.ID)
				}
			}
		}
	}
	var answers []*session.Event
	for _, ev := range stored {
		if ev == nil || ev.Content == nil {
			continue
		}
		var parts []*genai.Part
		for _, p := range ev.Content.Parts {
			if p == nil || p.FunctionCall == nil || !pending[p.FunctionCall.ID] {
				continue
			}
			delete(pending, p.FunctionCall.ID)
			parts = append(parts, &genai.Part{FunctionResponse: &genai.FunctionResponse{
				ID:       p.FunctionCall.ID,
				Name:     p.FunctionCall.Name,
				Response: map[string]any{"error": interruptedToolCallMessage},
			}})
		}
		if len(parts) == 0 {
			continue
		}
		answer := session.NewEvent(ctx, ev.InvocationID)
		answer.Author = ev.Author
		answer.Branch = ev.Branch
		answer.IsolationScope = ev.IsolationScope
		if ev.NodeInfo != nil {
			answer.NodeInfo = &session.NodeInfo{Path: ev.NodeInfo.Path}
		}
		answer.LLMResponse = model.LLMResponse{Content: &genai.Content{Role: genai.RoleUser, Parts: parts}}
		answers = append(answers, answer)
	}
	for _, answer := range answers {
		if err := a.sessions.AppendEvent(ctx, resp.Session, answer); err != nil {
			fail(err)
			return
		}
	}
}

// resolveSession returns sessionID if it names a session of userID, or else
// the id of a new session.
func (a *Agent) resolveSession(ctx context.Context, userID, sessionID string) (id string, isNew bool, err error) {
	if sessionID != "" {
		// ADK has no typed not-found error, so any failure means "unknown",
		// except one caused by ctx being done: the caller has gone, and a new
		// session would fork its conversation for nothing.
		resp, err := a.sessions.Get(ctx, &session.GetRequest{
			AppName:         a.agent.Name(),
			UserID:          userID,
			SessionID:       sessionID,
			NumRecentEvents: 1, // only existence matters here
		})
		if err == nil && resp != nil && resp.Session != nil {
			return sessionID, false, nil
		}
		if err != nil && ctx.Err() != nil {
			return "", false, fmt.Errorf("fluxoagent: get session: %w: %w", err, ctx.Err())
		}
	}
	id, err = a.NewSession(ctx, userID)
	return id, true, err
}

// NewSession creates an empty session for userID with a fresh server-generated
// id (32 hex characters) and returns that id.
//
// Stream and Ask start a new session whenever they are given an empty or
// unknown session id, so each call without an id is a one-shot conversation.
// A usecase that wants a multi-turn conversation calls NewSession once and
// passes the id to every Stream or Ask of that conversation.
func (a *Agent) NewSession(ctx context.Context, userID string) (sessionID string, err error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("fluxoagent: generate session id: %w", err)
	}
	resp, err := a.sessions.Create(ctx, &session.CreateRequest{
		AppName:   a.agent.Name(),
		UserID:    userID,
		SessionID: hex.EncodeToString(b[:]),
	})
	if err != nil {
		return "", fmt.Errorf("fluxoagent: create session: %w", err)
	}
	return resp.Session.ID(), nil
}

// Ask runs the agent like Stream and returns the text of the model's last
// turn: the reply that follows the last tool call, not the text the model
// produced before calling tools. If the run fails, Ask returns the error of
// the KindError event.
//
// Ask follows Stream's session rule. A one-shot Ask, one whose sessionID is
// empty or unknown, leaves no session behind: Ask never returns the id of the
// session it had to create, so nobody could continue it, and Ask deletes it
// when the run ends (best effort, with a context detached from ctx's
// cancellation). For a multi-turn conversation call NewSession first and pass
// its id to every Ask; a session passed that way is never deleted.
func (a *Agent) Ask(ctx context.Context, userID, sessionID, message string, opts ...RunOption) (string, error) {
	var created string
	defer func() {
		if created != "" {
			a.deleteSession(ctx, userID, created)
		}
	}()
	var reply strings.Builder
	for e := range a.Stream(ctx, userID, sessionID, message, opts...) {
		switch e.Kind {
		case KindSession:
			if e.NewSession {
				created = e.SessionID
			}
		case KindDelta:
			reply.WriteString(e.Text)
		case KindToolCall:
			reply.Reset()
		case KindError:
			return "", e.Err
		}
	}
	return reply.String(), nil
}

// deleteSession deletes a session of userID, best effort, with a context
// detached from ctx's cancellation.
func (a *Agent) deleteSession(ctx context.Context, userID, sessionID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), repairTimeout)
	defer cancel()
	_ = a.sessions.Delete(ctx, &session.DeleteRequest{AppName: a.agent.Name(), UserID: userID, SessionID: sessionID})
}
