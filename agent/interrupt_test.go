// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/leviantech/fluxo"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/genai"
)

// parallelCalls is a response with one FunctionCall part per name, in order.
func parallelCalls(names ...string) *model.LLMResponse {
	c := &genai.Content{Role: genai.RoleModel}
	for _, n := range names {
		c.Parts = append(c.Parts, genai.NewPartFromFunctionCall(n, nil))
	}
	return &model.LLMResponse{Content: c}
}

// assertEveryCallAnsweredOnce checks the contents a model received: each
// content holding function calls is immediately followed by one holding a
// response for each of those calls (same names), and there are no other
// function responses.
func assertEveryCallAnsweredOnce(t *testing.T, req *model.LLMRequest) {
	t.Helper()
	names := func(c *genai.Content, response bool) []string {
		var out []string
		for _, p := range c.Parts {
			switch {
			case !response && p.FunctionCall != nil:
				out = append(out, p.FunctionCall.Name)
			case response && p.FunctionResponse != nil:
				out = append(out, p.FunctionResponse.Name)
			}
		}
		slices.Sort(out)
		return out
	}
	var nCalls, nResponses int
	for i, c := range req.Contents {
		nResponses += len(names(c, true))
		calls := names(c, false)
		if len(calls) == 0 {
			continue
		}
		nCalls += len(calls)
		if i+1 == len(req.Contents) || !slices.Equal(names(req.Contents[i+1], true), calls) {
			t.Fatalf("calls %v at content %d are not answered by the next content: %s", calls, i, describeContents(req.Contents))
		}
	}
	if nCalls == 0 || nResponses != nCalls {
		t.Fatalf("%d calls, %d responses: %s", nCalls, nResponses, describeContents(req.Contents))
	}
}

// describeContents renders contents as role:kind items for failure messages.
func describeContents(contents []*genai.Content) string {
	var out []string
	for _, c := range contents {
		for _, p := range c.Parts {
			switch {
			case p.FunctionCall != nil:
				out = append(out, c.Role+":call("+p.FunctionCall.Name+")")
			case p.FunctionResponse != nil:
				out = append(out, c.Role+":response("+p.FunctionResponse.Name+")")
			default:
				out = append(out, c.Role+":"+p.Text)
			}
		}
	}
	return "[" + strings.Join(out, ", ") + "]"
}

// storedEvents returns the events of a session.
func storedEvents(t *testing.T, a *Agent, userID, sessionID string) []*session.Event {
	t.Helper()
	resp, err := a.sessions.Get(context.Background(), &session.GetRequest{AppName: a.agent.Name(), UserID: userID, SessionID: sessionID})
	if err != nil {
		t.Fatal(err)
	}
	return slices.Collect(resp.Session.Events().All())
}

// assertStoredCallsAnsweredOnce checks, by call id, that every function call
// stored in the session has exactly one stored function response, and that
// each response event that answers a call was written the way ADK writes
// one: role "user", by the call's author, in its invocation, branch,
// isolation scope and workflow node.
func assertStoredCallsAnsweredOnce(t *testing.T, events []*session.Event) {
	t.Helper()
	callEvent := map[string]*session.Event{}
	answers := map[string]int{}
	for _, ev := range events {
		if ev.Content == nil {
			continue
		}
		for _, p := range ev.Content.Parts {
			if p.FunctionCall != nil {
				callEvent[p.FunctionCall.ID] = ev
			}
		}
	}
	for _, ev := range events {
		if ev.Content == nil {
			continue
		}
		for _, p := range ev.Content.Parts {
			fr := p.FunctionResponse
			if fr == nil {
				continue
			}
			answers[fr.ID]++
			c := callEvent[fr.ID]
			if c == nil {
				t.Fatalf("response %q answers no stored call", fr.ID)
			}
			if ev.Content.Role != genai.RoleUser || ev.Author != c.Author || ev.InvocationID != c.InvocationID ||
				ev.Branch != c.Branch || ev.IsolationScope != c.IsolationScope || ev.ID == "" || ev.ID == c.ID ||
				(c.NodeInfo == nil) != (ev.NodeInfo == nil) || (c.NodeInfo != nil && ev.NodeInfo.Path != c.NodeInfo.Path) {
				t.Fatalf("response event %+v does not match its call event %+v", ev, c)
			}
		}
	}
	if len(callEvent) == 0 {
		t.Fatal("no function call stored")
	}
	for id := range callEvent {
		if answers[id] != 1 {
			t.Fatalf("call %q has %d responses", id, answers[id])
		}
	}
}

const interruptedText = "the tool call was interrupted"

// Protects: a run cancelled while a tool runs leaves no unanswered call in the
// session; the next turn succeeds and the model sees the call answered once.
func TestStream_ToolCallCutOffByCancellationIsAnswered(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	slow := fluxo.Define("slow", "Runs until cancelled",
		func(c context.Context, _ struct{}) (map[string]any, error) {
			cancel() // the client leaves while the tool runs
			<-c.Done()
			return nil, c.Err()
		})
	m := newFakeModel(say(call("slow", nil)), say(text("next turn reply")))
	a := newAgent(t, m, ToolOf(slow))

	ev := collect(a.Stream(ctx, "u1", "", "go"))
	if last := ev[len(ev)-1]; last.Kind != KindError || !errors.Is(last.Err, context.Canceled) {
		t.Fatalf("first turn: %v", kinds(ev))
	}
	id := ev[0].SessionID
	reply, err := a.Ask(context.Background(), "u1", id, "again")
	if err != nil || reply != "next turn reply" {
		t.Fatalf("next turn: %q %v", reply, err)
	}
	req := m.requests()[1]
	assertEveryCallAnsweredOnce(t, req)
	if got := lastFunctionResponse(t, req); got["error"] != interruptedText {
		t.Fatalf("model saw %v", got)
	}
	assertStoredCallsAnsweredOnce(t, storedEvents(t, a, "u1", id))
}

// Protects: a consumer that stops at the tool_call event (as Forward does when
// a send fails) leaves no unanswered call, whether the model made one call or
// several in one response; the calls of one response are answered by one
// event, as ADK answers parallel calls.
func TestStream_ToolCallLeftByAConsumerThatStopsIsAnswered(t *testing.T) {
	for name, names := range map[string][]string{"one call": {"get_weather"}, "parallel calls": {"get_weather", "get_weather"}} {
		t.Run(name, func(t *testing.T) {
			var calls int
			m := newFakeModel(say(parallelCalls(names...)), say(text("next turn reply")))
			a := newAgent(t, m, ToolOf(weatherFunc(&calls)))
			var id string
			for e := range a.Stream(context.Background(), "u1", "", "weather?") {
				if e.Kind == KindSession {
					id = e.SessionID
				}
				if e.Kind == KindToolCall {
					break
				}
			}
			if calls != 0 {
				t.Fatalf("tool ran %d times", calls)
			}
			stored := storedEvents(t, a, "u1", id)
			assertStoredCallsAnsweredOnce(t, stored)
			if last := stored[len(stored)-1]; len(last.Content.Parts) != len(names) {
				t.Fatalf("calls answered by %d parts of the last event, want %d", len(last.Content.Parts), len(names))
			}

			reply, err := a.Ask(context.Background(), "u1", id, "again")
			if err != nil || reply != "next turn reply" {
				t.Fatalf("next turn: %q %v", reply, err)
			}
			assertEveryCallAnsweredOnce(t, m.requests()[1])
			if got := lastFunctionResponse(t, m.requests()[1]); got["error"] != interruptedText {
				t.Fatalf("model saw %v", got)
			}
		})
	}
}

// Protects: a tool call that completed is left alone: one response, the tool's.
func TestStream_CompletedToolCallIsNotAnsweredAgain(t *testing.T) {
	var calls int
	m := newFakeModel(say(call("get_weather", map[string]any{"city": "Jakarta"})), say(text("30C")), say(text("bye")))
	a := newAgent(t, m, ToolOf(weatherFunc(&calls)))
	ev := collect(a.Stream(context.Background(), "u1", "", "weather?"))
	if ev[len(ev)-1].Kind != KindDone || calls != 1 {
		t.Fatalf("%v, calls %d", kinds(ev), calls)
	}
	id := ev[0].SessionID
	assertStoredCallsAnsweredOnce(t, storedEvents(t, a, "u1", id))
	if _, err := a.Ask(context.Background(), "u1", id, "thanks"); err != nil {
		t.Fatal(err)
	}
	req := m.requests()[2]
	assertEveryCallAnsweredOnce(t, req)
	if got := lastFunctionResponse(t, req); got["temp_c"] != float64(30) {
		t.Fatalf("model saw %v", got)
	}
}

// Protects: a long-running tool's call is a pause waiting for an answer from
// outside the run, not an interrupted call: it is left unanswered.
func TestStream_LongRunningToolCallIsNotAnswered(t *testing.T) {
	approve, err := functiontool.New(functiontool.Config{Name: "approve", Description: "Ask a human", IsLongRunning: true},
		func(agent.Context, struct{}) (map[string]any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{Name: "weather", Model: newFakeModel(say(call("approve", nil)), say(text("unused"))),
		ADKTools: []tool.Tool{approve}})
	if err != nil {
		t.Fatal(err)
	}
	ev := collect(a.Stream(context.Background(), "u1", "", "go"))
	pending := 0
	for _, stored := range storedEvents(t, a, "u1", ev[0].SessionID) {
		for _, p := range stored.Content.Parts {
			if p.FunctionCall != nil && slices.Contains(stored.LongRunningToolIDs, p.FunctionCall.ID) {
				pending++
			}
			if p.FunctionResponse != nil {
				t.Fatalf("long-running call was answered: %+v (run events %v)", p.FunctionResponse, kinds(ev))
			}
		}
	}
	if pending != 1 {
		t.Fatalf("%d long-running calls stored, want 1 (run events %v)", pending, kinds(ev))
	}
}

// failingAppends is a session service whose AppendEvent fails for events
// holding a function response, so the repair of an interrupted call fails.
type failingAppends struct{ session.Service }

func (s failingAppends) AppendEvent(ctx context.Context, sess session.Session, ev *session.Event) error {
	if ev.Content != nil && len(ev.Content.Parts) > 0 && ev.Content.Parts[0].FunctionResponse != nil {
		return errors.New("database is read-only")
	}
	return s.Service.AppendEvent(ctx, sess, ev)
}

// Protects: a failed repair is logged and changes nothing the consumer sees.
func TestStream_FailedRepairIsLoggedNotReported(t *testing.T) {
	logs := captureLog(t)
	var calls int
	a, err := New(Config{Name: "weather", Model: newFakeModel(say(call("get_weather", map[string]any{"city": "Jakarta"}))),
		Tools: []Tool{ToolOf(weatherFunc(&calls))}, Sessions: failingAppends{session.InMemoryService()}})
	if err != nil {
		t.Fatal(err)
	}
	var seen []EventKind
	for e := range a.Stream(context.Background(), "u1", "", "weather?") {
		seen = append(seen, e.Kind)
		if e.Kind == KindToolCall {
			break
		}
	}
	if !slices.Equal(seen, []EventKind{KindSession, KindToolCall}) {
		t.Fatalf("consumer saw %v", seen)
	}
	if got := logs.String(); !strings.Contains(got, "fluxoagent: could not answer the interrupted tool calls of session ") ||
		!strings.Contains(got, "database is read-only") {
		t.Fatalf("logged %q", got)
	}
}

// wrappedTaskAgent wraps a chat-mode root agent "root", built with ADK
// directly, whose sub-agent "helper" is a task agent with tools. ADK lets
// root delegate to helper with a function call named "helper", and leaves
// that call without a response while helper waits for the user.
func wrappedTaskAgent(t *testing.T, m model.LLM, tools ...Tool) *Agent {
	t.Helper()
	var adkTools []tool.Tool
	for _, tl := range tools {
		adkTools = append(adkTools, tl.tool)
	}
	helper, err := llmagent.New(llmagent.Config{Name: "helper", Description: "Books a trip", Model: m,
		Mode: llmagent.ModeTask, Tools: adkTools})
	if err != nil {
		t.Fatal(err)
	}
	root, err := llmagent.New(llmagent.Config{Name: "root", Description: "Coordinator", Model: m,
		Mode: llmagent.ModeChat, SubAgents: []agent.Agent{helper}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := Wrap(root)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// delegation returns the id of the stored call that delegates to helper, and
// the number of stored responses to it.
func delegation(t *testing.T, events []*session.Event) (id string, responses int) {
	t.Helper()
	for _, ev := range events {
		if ev.Content == nil {
			continue
		}
		for _, p := range ev.Content.Parts {
			if p.FunctionCall != nil && p.FunctionCall.Name == "helper" {
				id = p.FunctionCall.ID
			}
		}
	}
	if id == "" {
		t.Fatal("no delegation to helper stored")
	}
	for _, ev := range events {
		if ev.Content == nil {
			continue
		}
		for _, p := range ev.Content.Parts {
			if p.FunctionResponse != nil && p.FunctionResponse.ID == id {
				responses++
			}
		}
	}
	return id, responses
}

// assertTaskResumed checks that the last stored event is the reply of helper,
// in the scope of the delegation id, as ADK writes it when it resumes the
// task on the user's next turn.
func assertTaskResumed(t *testing.T, events []*session.Event, id, reply string) {
	t.Helper()
	last := events[len(events)-1]
	if last.Author != "helper" || last.IsolationScope != id || last.Content == nil || last.Content.Parts[0].Text != reply {
		t.Fatalf("second turn answered by %q in scope %q (delegation %q): %+v", last.Author, last.IsolationScope, id, last.Content)
	}
}

// Protects: a run that ends in done is never repaired. Here ADK itself leaves
// root's delegation to the task agent open while helper waits for the user,
// and resumes helper on the next turn, as it does without Fluxo.
func TestStream_TaskDelegationLeftOpenByADKIsNotAnswered(t *testing.T) {
	m := newFakeModel(say(call("helper", map[string]any{"request": "book a trip"})), say(text("Which city?")),
		say(text("second-turn reply")))
	a := wrappedTaskAgent(t, m)
	ev := collect(a.Stream(context.Background(), "u1", "", "trip please"))
	if !slices.Equal(kinds(ev), []EventKind{KindSession, KindToolCall, KindDelta, KindDone}) {
		t.Fatalf("first turn: %v", kinds(ev))
	}
	sid := ev[0].SessionID
	id, n := delegation(t, storedEvents(t, a, "u1", sid))
	if n != 0 {
		t.Fatalf("the delegation ADK left open has %d responses", n)
	}
	reply, err := a.Ask(context.Background(), "u1", sid, "Oslo")
	if err != nil || reply != "second-turn reply" {
		t.Fatalf("second turn: %q %v", reply, err)
	}
	assertTaskResumed(t, storedEvents(t, a, "u1", sid), id, "second-turn reply")
}

// Protects: a consumer that stops after the task agent started leaves root's
// delegation open, so ADK resumes the task on the next turn; a call the task
// agent made is answered like any interrupted call. A consumer that stops at
// the delegation itself, before the task started, gets it answered as
// interrupted, and the next turn goes to root.
func TestStream_StoppingDuringADelegatedTask(t *testing.T) {
	stopAt := func(n int, kind EventKind) func(Event) bool {
		seen := 0
		return func(e Event) bool {
			if e.Kind == kind {
				seen++
			}
			return seen == n
		}
	}
	for _, tc := range []struct {
		name        string
		turns       []turn
		stop        func(Event) bool
		taskResumed bool
	}{
		{"at the task's question",
			[]turn{say(call("helper", map[string]any{"request": "book a trip"})), say(text("Which city?")), say(text("second-turn reply"))},
			stopAt(1, KindDelta), true},
		{"at the task's tool call",
			[]turn{say(call("helper", map[string]any{"request": "book a trip"})), say(call("get_weather", map[string]any{"city": "Oslo"})),
				say(text("second-turn reply"))},
			stopAt(2, KindToolCall), true},
		{"at the delegation",
			[]turn{say(call("helper", map[string]any{"request": "book a trip"})), say(text("second-turn reply"))},
			stopAt(1, KindToolCall), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			m := newFakeModel(tc.turns...)
			a := wrappedTaskAgent(t, m, ToolOf(weatherFunc(&calls)))
			var sid string
			for e := range a.Stream(context.Background(), "u1", "", "trip please") {
				if e.Kind == KindSession {
					sid = e.SessionID
				}
				if tc.stop(e) {
					break
				}
			}
			if calls != 0 {
				t.Fatalf("tool ran %d times", calls)
			}
			id, n := delegation(t, storedEvents(t, a, "u1", sid))
			if want := map[bool]int{true: 0, false: 1}[tc.taskResumed]; n != want {
				t.Fatalf("delegation has %d responses, want %d", n, want)
			}

			reply, err := a.Ask(context.Background(), "u1", sid, "Oslo")
			if err != nil || reply != "second-turn reply" {
				t.Fatalf("second turn: %q %v", reply, err)
			}
			stored := storedEvents(t, a, "u1", sid)
			last := m.requests()[len(m.requests())-1]
			if tc.name != "at the task's question" { // that history holds no call
				assertEveryCallAnsweredOnce(t, last)
			}
			if tc.taskResumed {
				assertTaskResumed(t, stored, id, "second-turn reply")
				return
			}
			if got := lastFunctionResponse(t, last); got["error"] != interruptedText {
				t.Fatalf("model saw %v", got)
			}
			if a := stored[len(stored)-1].Author; a != "root" {
				t.Fatalf("second turn answered by %q", a)
			}
		})
	}
}
