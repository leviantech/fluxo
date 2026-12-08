// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"strings"
	"testing"

	"github.com/leviantech/fluxo"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"
)

// newAgent builds an agent named "weather" around m with the given tools.
func newAgent(t *testing.T, m model.LLM, tools ...Tool) *Agent {
	t.Helper()
	a, err := New(Config{Name: "weather", Model: m, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// collect drains seq.
func collect(seq iter.Seq[Event]) []Event {
	var out []Event
	for e := range seq {
		out = append(out, e)
	}
	return out
}

// kinds returns the Kind of each event, in order.
func kinds(events []Event) []EventKind {
	out := make([]EventKind, len(events))
	for i, e := range events {
		out[i] = e.Kind
	}
	return out
}

func TestAsk_ReturnsFinalText(t *testing.T) {
	a := newAgent(t, newFakeModel(say(text("Hello"))))
	got, err := a.Ask(context.Background(), "u1", "", "hi")
	if err != nil || got != "Hello" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestStream_EventOrderWithoutTools(t *testing.T) {
	a := newAgent(t, newFakeModel(say(text("Hello"))))
	ev := collect(a.Stream(context.Background(), "u1", "", "hi"))
	if !reflect.DeepEqual(kinds(ev), []EventKind{KindSession, KindDelta, KindDone}) {
		t.Fatalf("%v", kinds(ev))
	}
	if !ev[0].NewSession || len(ev[0].SessionID) != 32 {
		t.Fatalf("session event %+v", ev[0])
	}
}

func TestStream_StreamedTextIsNotDuplicated(t *testing.T) {
	a := newAgent(t, newFakeModel(say(partial("Hel"), partial("lo"), text("Hello"))))
	var deltas []string
	for e := range a.Stream(context.Background(), "u1", "", "hi") {
		if e.Kind == KindDelta {
			deltas = append(deltas, e.Text)
		}
	}
	if !reflect.DeepEqual(deltas, []string{"Hel", "lo"}) {
		t.Fatalf("%v", deltas)
	}
}

// After a streamed turn, the text of the next, non-streamed turn must still be
// sent: the "chunks already sent" flag is reset by each final event.
func TestStream_TextAfterAStreamedToolTurnIsSent(t *testing.T) {
	var calls int
	agg := text("Let me check.")
	agg.Content.Parts = append(agg.Content.Parts, call("get_weather", map[string]any{"city": "Jakarta"}).Content.Parts...)
	m := newFakeModel(say(partial("Let me"), partial(" check."), agg), say(text("30C")))
	a := newAgent(t, m, ToolOf(weatherFunc(&calls)))
	ev := collect(a.Stream(context.Background(), "u1", "", "weather?"))
	want := []EventKind{KindSession, KindDelta, KindDelta, KindToolCall, KindToolResult, KindDelta, KindDone}
	if !reflect.DeepEqual(kinds(ev), want) {
		t.Fatalf("%v", kinds(ev))
	}
	if ev[1].Text != "Let me" || ev[2].Text != " check." || ev[5].Text != "30C" {
		t.Fatalf("deltas %q %q %q", ev[1].Text, ev[2].Text, ev[5].Text)
	}
}

// Thought parts are the model's reasoning, not its reply.
func TestStream_ThoughtsAreNotSentAsText(t *testing.T) {
	r := text("Hello")
	r.Content.Parts = append([]*genai.Part{{Text: "thinking about it", Thought: true}}, r.Content.Parts...)
	a := newAgent(t, newFakeModel(say(r)))
	ev := collect(a.Stream(context.Background(), "u1", "", "hi"))
	if !reflect.DeepEqual(kinds(ev), []EventKind{KindSession, KindDelta, KindDone}) || ev[1].Text != "Hello" {
		t.Fatalf("%+v", ev)
	}
}

func TestStream_ToolCallRoundTrip(t *testing.T) {
	var calls int
	m := newFakeModel(say(call("get_weather", map[string]any{"city": "Jakarta"})), say(text("30C")))
	a := newAgent(t, m, ToolOf(weatherFunc(&calls)))
	ev := collect(a.Stream(context.Background(), "u1", "", "weather?"))
	want := []EventKind{KindSession, KindToolCall, KindToolResult, KindDelta, KindDone}
	if !reflect.DeepEqual(kinds(ev), want) {
		t.Fatalf("%v", kinds(ev))
	}
	if ev[1].ToolName != "get_weather" || ev[1].Args["city"] != "Jakarta" {
		t.Fatalf("tool_call %+v", ev[1])
	}
	if ev[2].ToolName != "get_weather" || fmt.Sprint(ev[2].Result["temp_c"]) != "30" || calls != 1 {
		t.Fatalf("tool_result %+v, calls %d", ev[2], calls)
	}
}

func TestAsk_ReturnsOnlyTheTextAfterTheLastToolCall(t *testing.T) {
	var calls int
	// One model response carrying both a text part and a function call part.
	both := text("Let me check.")
	both.Content.Parts = append(both.Content.Parts, call("get_weather", map[string]any{"city": "Jakarta"}).Content.Parts...)
	m := newFakeModel(say(both), say(text("30C")))
	a := newAgent(t, m, ToolOf(weatherFunc(&calls)))
	if got, err := a.Ask(context.Background(), "u1", "", "weather?"); err != nil || got != "30C" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestStream_ValidationFailureGoesBackToTheModel(t *testing.T) {
	var calls int
	m := newFakeModel(say(call("get_weather", map[string]any{"city": "J"})), say(text("sorry")))
	a := newAgent(t, m, ToolOf(weatherFunc(&calls)))
	ev := collect(a.Stream(context.Background(), "u1", "", "weather?"))
	if calls != 0 {
		t.Fatal("function ran with invalid arguments")
	}
	msg := fmt.Sprint(ev[2].Result["error"])
	if !strings.Contains(msg, "Validation failed") || strings.Contains(msg, "HTTP 400") {
		t.Fatalf("tool_result %+v", ev[2])
	}
	if ev[len(ev)-1].Kind != KindDone || len(m.requests()) != 2 {
		t.Fatalf("last %v, model calls %d", ev[len(ev)-1].Kind, len(m.requests()))
	}
}

// A model has no use for an HTTP status on a call that was never HTTP: an
// HTTPError returned as is reaches it as its Message; any other error,
// including one that wraps an HTTPError, as its Error() text.
func TestToolOf_ErrorTextSeenByTheModel(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"http error", fluxo.NotFound("no such city"), "no such city"},
		{"wrapped http error", fmt.Errorf("lookup: %w", fluxo.NotFound("no such city")), "lookup: HTTP 404: no such city"},
		{"pointer http error", &fluxo.HTTPError{Status: 404, Message: "no such city"}, "no such city"},
		{"other error", errors.New("database is down"), "database is down"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := fluxo.Define("get_weather", "Current weather in a city",
				func(context.Context, wIn) (wOut, error) { return wOut{}, tc.err })
			m := newFakeModel(say(call("get_weather", map[string]any{"city": "Atlantis"})), say(text("sorry")))
			ev := collect(newAgent(t, m, ToolOf(f)).Stream(context.Background(), "u1", "", "weather?"))
			if len(ev) < 3 || ev[2].Kind != KindToolResult || ev[2].Result["error"] != tc.want {
				t.Fatalf("%+v", ev)
			}
		})
	}
}

type ctxKey struct{}

func TestStream_ContextValuesReachTheTool(t *testing.T) {
	var seen any
	f := fluxo.Define("whoami", "Report the tenant",
		func(ctx context.Context, _ struct{}) (map[string]any, error) {
			seen = ctx.Value(ctxKey{})
			return map[string]any{}, nil
		})
	a := newAgent(t, newFakeModel(say(call("whoami", nil)), say(text("ok"))), ToolOf(f))
	ctx := context.WithValue(context.Background(), ctxKey{}, "tenant-1")
	collect(a.Stream(ctx, "u1", "", "who?"))
	if seen != "tenant-1" {
		t.Fatalf("tool saw %v", seen)
	}
}

func TestStream_KnownSessionContinues(t *testing.T) {
	m := newFakeModel(say(text("one")), say(text("two")))
	a := newAgent(t, m)
	first := collect(a.Stream(context.Background(), "u1", "", "first"))
	second := collect(a.Stream(context.Background(), "u1", first[0].SessionID, "second"))
	if second[0].NewSession || second[0].SessionID != first[0].SessionID {
		t.Fatalf("%+v", second[0])
	}
	if got := userTexts(m.requests()[1]); !reflect.DeepEqual(got, []string{"first", "second"}) {
		t.Fatalf("second request saw %v", got)
	}
}

func TestStream_UnknownSessionIDIsReplaced(t *testing.T) {
	a := newAgent(t, newFakeModel(say(text("x"))))
	ev := collect(a.Stream(context.Background(), "u1", "made-up-id", "hi"))
	if !ev[0].NewSession || ev[0].SessionID == "made-up-id" || len(ev[0].SessionID) != 32 {
		t.Fatalf("%+v", ev[0])
	}
}

// A session id belongs to the user it was created for: another user who
// presents it gets a new session and never sees the owner's history.
func TestStream_SessionOfAnotherUserIsNotReused(t *testing.T) {
	m := newFakeModel(say(text("one")), say(text("two")))
	a := newAgent(t, m)
	mine := collect(a.Stream(context.Background(), "alice", "", "alice's secret"))
	theirs := collect(a.Stream(context.Background(), "mallory", mine[0].SessionID, "hello"))
	if !theirs[0].NewSession || theirs[0].SessionID == mine[0].SessionID {
		t.Fatalf("%+v", theirs[0])
	}
	if got := userTexts(m.requests()[1]); !reflect.DeepEqual(got, []string{"hello"}) {
		t.Fatalf("mallory's request saw %v", got)
	}
}

func TestStream_ModelErrorEndsWithAnErrorEvent(t *testing.T) {
	a := newAgent(t, newFakeModel(failWith(errors.New("quota exceeded"))))
	ev := collect(a.Stream(context.Background(), "u1", "", "hi"))
	last := ev[len(ev)-1]
	if last.Kind != KindError || !strings.Contains(last.Err.Error(), "quota exceeded") {
		t.Fatalf("%+v", last)
	}
	if wire, _ := json.Marshal(last.Payload()); strings.Contains(string(wire), "quota exceeded") {
		t.Fatalf("internal error text on the wire: %s", wire)
	}
	for _, e := range ev {
		if e.Kind == KindDone {
			t.Fatal("done sent after an error")
		}
	}
	if _, err := a.Ask(context.Background(), "u1", "", "hi"); err == nil {
		t.Fatal("Ask swallowed the error")
	}
}

// A model failure that ADK reports as an event (ErrorCode set, no content)
// rather than as an error must end the stream with an error, not done.
func TestStream_ModelErrorCodeEndsWithAnErrorEvent(t *testing.T) {
	failed := &model.LLMResponse{ErrorCode: "SAFETY", ErrorMessage: "blocked by safety filters"}
	// The text after the failure must never be sent: the stream ends at the failure.
	a := newAgent(t, newFakeModel(say(failed, text("after")), say(failed, text("after"))))
	ev := collect(a.Stream(context.Background(), "u1", "", "hi"))
	if !reflect.DeepEqual(kinds(ev), []EventKind{KindSession, KindError}) {
		t.Fatalf("%v", kinds(ev))
	}
	if msg := ev[1].Err.Error(); !strings.Contains(msg, "SAFETY") || !strings.Contains(msg, "blocked by safety filters") {
		t.Fatalf("error %q", msg)
	}
	if _, err := a.Ask(context.Background(), "u1", "", "hi"); err == nil {
		t.Fatal("Ask swallowed the error")
	}
}

// A failed response may still carry text (a truncated answer): text the
// consumer has not seen yet is sent before the error, text already streamed as
// chunks is not sent again.
func TestStream_ModelErrorCodeKeepsUnsentText(t *testing.T) {
	truncated := func(s string) *model.LLMResponse {
		r := text(s)
		r.ErrorCode, r.ErrorMessage = "MAX_TOKENS", "answer truncated"
		return r
	}
	t.Run("not streamed", func(t *testing.T) {
		a := newAgent(t, newFakeModel(say(truncated("Partial answer"))))
		ev := collect(a.Stream(context.Background(), "u1", "", "hi"))
		if !reflect.DeepEqual(kinds(ev), []EventKind{KindSession, KindDelta, KindError}) || ev[1].Text != "Partial answer" {
			t.Fatalf("%+v", ev)
		}
		if msg := ev[2].Err.Error(); !strings.Contains(msg, "MAX_TOKENS") || !strings.Contains(msg, "answer truncated") {
			t.Fatalf("error %q", msg)
		}
	})
	t.Run("streamed", func(t *testing.T) {
		a := newAgent(t, newFakeModel(say(partial("Partial"), partial(" answer"), truncated("Partial answer"))))
		ev := collect(a.Stream(context.Background(), "u1", "", "hi"))
		if !reflect.DeepEqual(kinds(ev), []EventKind{KindSession, KindDelta, KindDelta, KindError}) {
			t.Fatalf("%v", kinds(ev))
		}
		if ev[1].Text != "Partial" || ev[2].Text != " answer" {
			t.Fatalf("deltas %q %q", ev[1].Text, ev[2].Text)
		}
	})
}

func TestStream_EmptyReplyStillEndsWithDone(t *testing.T) {
	a := newAgent(t, newFakeModel(say(text(""))))
	ev := collect(a.Stream(context.Background(), "u1", "", "hi"))
	if !reflect.DeepEqual(kinds(ev), []EventKind{KindSession, KindDone}) {
		t.Fatalf("%v", kinds(ev))
	}
}

func TestStream_CancelledContextEndsTheRun(t *testing.T) {
	a := newAgent(t, newFakeModel(blockUntilCancelled()))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var last Event
	for e := range a.Stream(ctx, "u1", "", "hi") {
		if e.Kind == KindSession {
			cancel()
		}
		last = e
	}
	if last.Kind != KindError || !errors.Is(last.Err, context.Canceled) {
		t.Fatalf("%+v", last)
	}
}

// A blank message is a caller mistake: it must cost neither a session nor a
// model call.
func TestStream_BlankMessageIsRejectedBeforeTheModel(t *testing.T) {
	m := newFakeModel(say(text("x")))
	a := newAgent(t, m)
	for _, msg := range []string{"", "   \n"} {
		ev := collect(a.Stream(context.Background(), "u1", "", msg))
		if len(ev) != 1 || ev[0].Kind != KindError {
			t.Fatalf("%q: %v", msg, kinds(ev))
		}
		if !reflect.DeepEqual(ev[0].Err, fluxo.BadRequest("message is required")) {
			t.Fatalf("%q: error %#v", msg, ev[0].Err)
		}
	}
	if len(m.requests()) != 0 {
		t.Fatal("model was called")
	}
	list, err := a.sessions.List(context.Background(), &session.ListRequest{AppName: "weather", UserID: "u1"})
	if err != nil || len(list.Sessions) != 0 {
		t.Fatalf("sessions created: %v %v", list, err)
	}
}

// A consumer that stops iterating must stop the run: no further model call
// and no tool run on its behalf.
func TestStream_StoppingEarlyStopsTheRun(t *testing.T) {
	var calls int
	m := newFakeModel(say(call("get_weather", map[string]any{"city": "Jakarta"})), say(text("30C")))
	a := newAgent(t, m, ToolOf(weatherFunc(&calls)))
	for e := range a.Stream(context.Background(), "u1", "", "weather?") {
		if e.Kind == KindToolCall {
			break
		}
	}
	if len(m.requests()) != 1 || calls != 0 {
		t.Fatalf("model called %d times, tool ran %d times", len(m.requests()), calls)
	}
}

// Args and Result are the consumer's own: editing them (say, redacting a field
// before sending it on) must not change the history the model sees later.
func TestStream_EditingAnEventDoesNotChangeTheHistory(t *testing.T) {
	var calls int
	m := newFakeModel(say(call("get_weather", map[string]any{"city": "Jakarta"})), say(text("30C")), say(text("bye")))
	a := newAgent(t, m, ToolOf(weatherFunc(&calls)))
	first := collect(a.Stream(context.Background(), "u1", "", "weather?"))
	for _, e := range first {
		switch e.Kind {
		case KindToolCall:
			e.Args["city"] = "redacted"
		case KindToolResult:
			e.Result["temp_c"] = "redacted"
		}
	}
	if _, err := a.Ask(context.Background(), "u1", first[0].SessionID, "thanks"); err != nil {
		t.Fatal(err)
	}
	last := m.requests()[2]
	if got := lastFunctionResponse(t, last); got["temp_c"] != float64(30) {
		t.Fatalf("next turn saw result %v", got)
	}
	var args map[string]any
	for _, c := range last.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				args = p.FunctionCall.Args
			}
		}
	}
	if args["city"] != "Jakarta" {
		t.Fatalf("next turn saw arguments %v", args)
	}
}

// A panicking tool must not crash the process or end the run: the model is
// told the tool failed and carries on, without a stack trace or file paths
// leaking to the model, the session history or the client.
func TestStream_ToolPanicBecomesAToolError(t *testing.T) {
	captureLog(t)
	f := fluxo.Define("explode", "Always panics",
		func(context.Context, struct{}) (map[string]any, error) { panic("kaboom") })
	a := newAgent(t, newFakeModel(say(call("explode", nil)), say(text("recovered"))), ToolOf(f))
	ev := collect(a.Stream(context.Background(), "u1", "", "go"))
	msg := fmt.Sprint(ev[2].Result["error"])
	if !strings.Contains(msg, "kaboom") || strings.Contains(msg, "goroutine") || strings.Contains(msg, ".go:") {
		t.Fatalf("tool_result %+v", ev[2])
	}
	if ev[len(ev)-1].Kind != KindDone {
		t.Fatalf("run ended with %v", ev[len(ev)-1].Kind)
	}
}

func TestNewSession_ThenAskIsMultiTurn(t *testing.T) {
	m := newFakeModel(say(text("one")), say(text("two")))
	a := newAgent(t, m)
	id, err := a.NewSession(context.Background(), "u1")
	if err != nil || len(id) != 32 {
		t.Fatalf("%q %v", id, err)
	}
	for _, msg := range []string{"first", "second"} {
		if _, err := a.Ask(context.Background(), "u1", id, msg); err != nil {
			t.Fatal(err)
		}
	}
	if got := userTexts(m.requests()[1]); !reflect.DeepEqual(got, []string{"first", "second"}) {
		t.Fatalf("%v", got)
	}
}

func TestEvent_Payload(t *testing.T) {
	cases := []struct {
		e    Event
		want string
	}{
		{Event{Kind: KindSession, SessionID: "abc"}, `{"session_id":"abc","new":false}`},
		{Event{Kind: KindDelta, Text: "hi"}, `{"text":"hi"}`},
		{Event{Kind: KindToolCall, ToolName: "t", Args: map[string]any{"a": 1}}, `{"name":"t","arguments":{"a":1}}`},
		{Event{Kind: KindToolResult, ToolName: "t", Result: map[string]any{"b": 2}}, `{"name":"t","result":{"b":2}}`},
		{Event{Kind: KindDone}, `{}`},
		// Only a message the developer meant for clients goes on the wire.
		{Event{Kind: KindError, Err: errors.New("boom")}, `{"message":"the agent could not complete the request"}`},
		{Event{Kind: KindError, Err: fluxo.NotFound("no such thing")}, `{"message":"no such thing"}`},
		{Event{Kind: KindError, Err: fmt.Errorf("lookup: %w", fluxo.NotFound("no such thing"))}, `{"message":"no such thing"}`},
		{Event{Kind: KindError, Err: &fluxo.HTTPError{Status: 404, Message: "no such thing"}}, `{"message":"no such thing"}`},
		{Event{Kind: KindError, Err: fmt.Errorf("lookup: %w", &fluxo.HTTPError{Status: 404, Message: "no such thing"})}, `{"message":"no such thing"}`},
		// An HTTPError without a message, or a typed-nil one, has nothing for clients.
		{Event{Kind: KindError, Err: fluxo.HTTPError{Status: 500}}, `{"message":"the agent could not complete the request"}`},
		{Event{Kind: KindError, Err: &fluxo.HTTPError{Status: 500}}, `{"message":"the agent could not complete the request"}`},
		{Event{Kind: KindError, Err: (*fluxo.HTTPError)(nil)}, `{"message":"the agent could not complete the request"}`},
		{Event{Kind: "unknown"}, `null`},
	}
	for _, tc := range cases {
		got, _ := json.Marshal(tc.e.Payload())
		if string(got) != tc.want {
			t.Fatalf("%s: got %s, want %s", tc.e.Kind, got, tc.want)
		}
	}
	if GenericErrorMessage != "the agent could not complete the request" {
		t.Fatalf("GenericErrorMessage = %q", GenericErrorMessage)
	}
}

func TestWrap_AskWorks(t *testing.T) {
	adk, err := llmagent.New(llmagent.Config{Name: "raw", Model: newFakeModel(say(text("hi there")))})
	if err != nil {
		t.Fatal(err)
	}
	a, err := Wrap(adk)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.Ask(context.Background(), "u1", "", "hi"); err != nil || got != "hi there" {
		t.Fatalf("%q %v", got, err)
	}
}

// Protects: a panic in a tool is logged with its stack on the server, while
// the model gets a stack-free text naming the tool.
func TestToolOf_PanicIsLoggedWithItsStack(t *testing.T) {
	logs := captureLog(t)
	f := fluxo.Define("explode", "Always panics",
		func(context.Context, struct{}) (map[string]any, error) { panic("kaboom") })
	a := newAgent(t, newFakeModel(say(call("explode", nil)), say(text("recovered"))), ToolOf(f))
	ev := collect(a.Stream(context.Background(), "u1", "", "go"))
	if len(ev) < 3 || ev[2].Kind != KindToolResult || ev[2].Result["error"] != `tool "explode" panicked: kaboom` {
		t.Fatalf("%+v", ev)
	}
	got := logs.String()
	if !strings.Contains(got, `fluxoagent: tool "explode" panicked: kaboom`) ||
		!strings.Contains(got, "goroutine ") || !strings.Contains(got, "run_test.go") {
		t.Fatalf("log does not carry the panic and its stack:\n%s", got)
	}
}

// panickyError is an error whose Error method always panics.
type panickyError struct{}

func (panickyError) Error() string { panic("no text") }

// Protects: an error whose Error method panics, such as a typed-nil
// *fluxo.HTTPError, reaches the model as a tool error with a fixed text.
// Without that, ADK calls Error on a goroutine outside every recover and the
// process ends.
func TestToolOf_ErrorWhoseErrorMethodPanicsIsAToolError(t *testing.T) {
	var typedNil *fluxo.HTTPError
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"typed-nil HTTPError", typedNil, "tool returned a nil *fluxo.HTTPError as its error"},
		{"panicking Error method", panickyError{}, "the tool's error has no text: its Error method panicked: no text"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := fluxo.Define("broken", "Returns a broken error",
				func(context.Context, struct{}) (map[string]any, error) { return nil, tc.err })
			ev := collect(newAgent(t, newFakeModel(say(call("broken", nil)), say(text("sorry"))), ToolOf(f)).
				Stream(context.Background(), "u1", "", "go"))
			if len(ev) < 3 || ev[2].Kind != KindToolResult || ev[2].Result["error"] != tc.want {
				t.Fatalf("%+v", ev)
			}
			if ev[len(ev)-1].Kind != KindDone {
				t.Fatalf("run ended with %v", ev[len(ev)-1].Kind)
			}
		})
	}
}

// sessionCount returns how many sessions userID has in a's session service.
func sessionCount(t *testing.T, a *Agent, userID string) int {
	t.Helper()
	list, err := a.sessions.List(context.Background(), &session.ListRequest{AppName: a.agent.Name(), UserID: userID})
	if err != nil {
		t.Fatal(err)
	}
	return len(list.Sessions)
}

// Protects: an Ask that had to create its session deletes it, since the
// caller never learns its id; an Ask on a session the caller holds keeps it.
func TestAsk_OneShotLeavesNoSession(t *testing.T) {
	m := newFakeModel(say(text("1")), say(text("2")), failWith(errors.New("quota exceeded")), say(text("4")))
	a := newAgent(t, m)
	ctx := context.Background()
	if _, err := a.Ask(ctx, "u1", "", "one-shot"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Ask(ctx, "u1", "made-up-id", "unknown id"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Ask(ctx, "u1", "", "fails"); err == nil {
		t.Fatal("Ask swallowed the error")
	}
	if n := sessionCount(t, a, "u1"); n != 0 {
		t.Fatalf("%d sessions left by one-shot Asks", n)
	}

	id, err := a.NewSession(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Ask(ctx, "u1", id, "multi-turn"); err != nil {
		t.Fatal(err)
	}
	if n := sessionCount(t, a, "u1"); n != 1 {
		t.Fatalf("%d sessions after an Ask on a known session, want 1", n)
	}
}

// Protects: a session lookup that fails because ctx is done ends the run with
// that error instead of starting a new session under the caller's feet.
func TestStream_SessionLookupOnACancelledContextIsAnError(t *testing.T) {
	m := newFakeModel(say(text("x")))
	a := newAgent(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ev := collect(a.Stream(ctx, "u1", "made-up-id", "hi"))
	if len(ev) != 1 || ev[0].Kind != KindError || !errors.Is(ev[0].Err, context.Canceled) {
		t.Fatalf("%+v", ev)
	}
	if n := sessionCount(t, a, "u1"); n != 0 || len(m.requests()) != 0 {
		t.Fatalf("%d sessions created, model called %d times", n, len(m.requests()))
	}
}

// Protects: a consumer that stops at the text of a failed response stops the
// run there: no error event is yielded after the consumer has said stop.
func TestStream_StoppingAtTheTextOfAFailedResponse(t *testing.T) {
	truncated := text("Partial answer")
	truncated.ErrorCode, truncated.ErrorMessage = "MAX_TOKENS", "answer truncated"
	a := newAgent(t, newFakeModel(say(truncated)))
	var seen []Event
	for e := range a.Stream(context.Background(), "u1", "", "hi") {
		seen = append(seen, e)
		if e.Kind == KindDelta {
			break
		}
	}
	if !reflect.DeepEqual(kinds(seen), []EventKind{KindSession, KindDelta}) || seen[1].Text != "Partial answer" {
		t.Fatalf("%+v", seen)
	}
}

// Protects: a nil part in an event is skipped, not dereferenced; the parts
// around it are still sent. ADK's LLM agent never yields one, but an agent
// built with ADK directly and given to Wrap can.
func TestStream_NilPartsAreSkipped(t *testing.T) {
	custom, err := agent.New(agent.Config{Name: "custom", Description: "Replies with nil parts",
		Run: func(ctx agent.InvocationContext) iter.Seq2[*session.Event, error] {
			return func(yield func(*session.Event, error) bool) {
				call := genai.NewPartFromFunctionCall("lookup", map[string]any{"q": "x"})
				call.FunctionCall.ID = "call-1"
				for _, parts := range [][]*genai.Part{
					{nil, {Text: "Hel"}, nil, {Text: "lo"}},
					{nil, call},
				} {
					ev := session.NewEvent(ctx, ctx.InvocationID())
					ev.Author = "custom"
					ev.LLMResponse = model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: parts}}
					if !yield(ev, nil) {
						return
					}
				}
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := Wrap(custom)
	if err != nil {
		t.Fatal(err)
	}
	ev := collect(a.Stream(context.Background(), "u1", "", "hi"))
	if !reflect.DeepEqual(kinds(ev), []EventKind{KindSession, KindDelta, KindDelta, KindToolCall, KindDone}) ||
		ev[1].Text != "Hel" || ev[2].Text != "lo" || ev[3].ToolName != "lookup" || ev[3].Args["q"] != "x" {
		t.Fatalf("%+v", ev)
	}
}

// Protects: a session service that cannot create a session fails NewSession
// with an error wrapping the service's, and fails a run that needs a new
// session with a single error event, before the model is called.
func TestNewSession_CreateFailureIsReported(t *testing.T) {
	boom := errors.New("database is down")
	m := newFakeModel(say(text("unused")))
	a, err := New(Config{Name: "weather", Model: m, Sessions: &faultySessions{Service: session.InMemoryService(), createErr: boom}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := a.NewSession(context.Background(), "u1")
	if id != "" || !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), "fluxoagent: create session: ") {
		t.Fatalf("NewSession: %q %v", id, err)
	}
	ev := collect(a.Stream(context.Background(), "u1", "", "hi"))
	if len(ev) != 1 || ev[0].Kind != KindError || !errors.Is(ev[0].Err, boom) {
		t.Fatalf("Stream: %+v", ev)
	}
	if wire, _ := json.Marshal(ev[0].Payload()); strings.Contains(string(wire), "database is down") {
		t.Fatalf("internal error text on the wire: %s", wire)
	}
	if _, err := a.Ask(context.Background(), "u1", "", "hi"); !errors.Is(err, boom) {
		t.Fatalf("Ask: %v", err)
	}
	if n := len(m.requests()); n != 0 {
		t.Fatalf("model called %d times", n)
	}
}

// quotaError is a typed error a tool may return wrapped.
type quotaError struct{ tenant string }

func (e *quotaError) Error() string { return "quota exceeded for " + e.tenant }

// Protects: the error ADK receives from a ToolOf tool keeps the function's
// error reachable with errors.Is and errors.As (here from an ADK
// OnToolErrorCallback), while the model sees the error's own text.
func TestToolOf_ToolErrorKeepsTheFunctionErrorReachable(t *testing.T) {
	cause := &quotaError{tenant: "acme"}
	f := fluxo.Define("get_weather", "Current weather in a city",
		func(context.Context, wIn) (wOut, error) { return wOut{}, fmt.Errorf("lookup: %w", cause) })
	seen := make(chan error, 1)
	adk, err := llmagent.New(llmagent.Config{Name: "raw", Mode: llmagent.ModeChat,
		Model: newFakeModel(say(call("get_weather", map[string]any{"city": "Oslo"})), say(text("sorry"))),
		Tools: []tool.Tool{ToolOf(f).tool},
		OnToolErrorCallbacks: []llmagent.OnToolErrorCallback{
			func(_ agent.Context, _ tool.Tool, _ map[string]any, err error) (map[string]any, error) {
				seen <- err
				return nil, nil // keep ADK's own handling of the error
			},
		}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := Wrap(adk)
	if err != nil {
		t.Fatal(err)
	}
	ev := collect(a.Stream(context.Background(), "u1", "", "weather?"))
	var got error
	select {
	case got = <-seen:
	default:
		t.Fatalf("the tool error callback was not called: %v", kinds(ev))
	}
	var qe *quotaError
	if !errors.Is(got, cause) || !errors.As(got, &qe) || qe != cause || got.Error() != "lookup: quota exceeded for acme" {
		t.Fatalf("callback saw %#v", got)
	}
	if len(ev) < 3 || ev[2].Kind != KindToolResult || ev[2].Result["error"] != "lookup: quota exceeded for acme" {
		t.Fatalf("%+v", ev)
	}
}
