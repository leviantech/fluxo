// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"context"
	"strings"
	"sync"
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

type wIn struct {
	City string `json:"city" validate:"required,min=2" jsonschema:"City name"`
}
type wOut struct {
	TempC int `json:"temp_c"`
}

func weatherFunc(calls *int) *fluxo.Func[wIn, wOut] {
	return fluxo.Define("get_weather", "Current weather in a city",
		func(context.Context, wIn) (wOut, error) { *calls++; return wOut{TempC: 30}, nil })
}

func TestNew_RequiresNameAndModel(t *testing.T) {
	if _, err := New(Config{Model: newFakeModel()}); err == nil {
		t.Fatal("missing Name accepted")
	}
	if _, err := New(Config{Name: "a"}); err == nil {
		t.Fatal("missing Model accepted")
	}
}

func TestNew_BuildsAgentAndRunner(t *testing.T) {
	var n int
	a, err := New(Config{Name: "weather", Model: newFakeModel(),
		Tools: []Tool{ToolOf(weatherFunc(&n))}})
	if err != nil {
		t.Fatal(err)
	}
	adk, r := a.ADK()
	if adk == nil || r == nil || adk.Name() != "weather" {
		t.Fatalf("%v %v", adk, r)
	}
}

func TestNew_ReportsHeldToolError(t *testing.T) {
	// ADK accepts only struct or map inputs, so this bridge cannot be built.
	bad := fluxo.Define("bad_tool", "Takes a bare string",
		func(_ context.Context, s string) (string, error) { return s, nil })
	_, err := New(Config{Name: "a", Model: newFakeModel(), Tools: []Tool{ToolOf(bad)}})
	if err == nil || !strings.Contains(err.Error(), "bad_tool") {
		t.Fatalf("got %v", err)
	}
}

// ADK only notices duplicate tool names when it builds a model request, so New
// must reject them up front, across Tools and ADKTools alike.
func TestNew_RejectsDuplicateToolNames(t *testing.T) {
	var n int
	_, err := New(Config{Name: "a", Model: newFakeModel(),
		Tools: []Tool{ToolOf(weatherFunc(&n)), ToolOf(weatherFunc(&n))}})
	if err == nil || !strings.Contains(err.Error(), "get_weather") {
		t.Fatalf("got %v", err)
	}

	raw, err := functiontool.New(functiontool.Config{Name: "get_weather", Description: "ADK-built"},
		func(agent.Context, wIn) (wOut, error) { return wOut{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(Config{Name: "a", Model: newFakeModel(),
		Tools: []Tool{ToolOf(weatherFunc(&n))}, ADKTools: []tool.Tool{raw}})
	if err == nil || !strings.Contains(err.Error(), "get_weather") {
		t.Fatalf("Tools/ADKTools duplicate: got %v", err)
	}
}

// Protects: New reports an unusable entry of Tools, ADKTools or Toolsets by
// its position, instead of handing it to ADK, which would only fail (or
// dereference nil) on the first model call.
func TestNew_RejectsUnusableToolEntries(t *testing.T) {
	var n int
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{"nil Func", Config{Tools: []Tool{ToolOf[wIn, wOut](nil)}}, "Tools[0]: ToolOf was given a nil *fluxo.Func"},
		{"zero Tool", Config{Tools: []Tool{ToolOf(weatherFunc(&n)), {}}}, "Tools[1] is the zero Tool; create it with ToolOf"},
		{"nil ADK tool", Config{ADKTools: []tool.Tool{nil}}, "ADKTools[0] is nil"},
		{"nil toolset", Config{Toolsets: []tool.Toolset{nil}}, "Toolsets[0] is nil"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg.Name, tc.cfg.Model = "a", newFakeModel()
			a, err := New(tc.cfg)
			if a != nil || err == nil || err.Error() != "fluxoagent: New: "+tc.want {
				t.Fatalf("got %v, %v", a, err)
			}
		})
	}
}

func TestWrap_RejectsANilAgent(t *testing.T) {
	a, err := Wrap(nil)
	if a != nil || err == nil || err.Error() != "fluxoagent: Wrap: agent is nil" {
		t.Fatalf("got %v, %v", a, err)
	}
}

// Protects: an agent tree that ADK's runner rejects (here two sub-agents with
// the same name) is reported by Wrap, not left to fail at the first request.
func TestWrap_ReportsAnAgentTreeTheRunnerRejects(t *testing.T) {
	m := newFakeModel()
	var subs []agent.Agent
	for range 2 {
		sub, err := llmagent.New(llmagent.Config{Name: "helper", Description: "Helps", Model: m})
		if err != nil {
			t.Fatal(err)
		}
		subs = append(subs, sub)
	}
	root, err := llmagent.New(llmagent.Config{Name: "root", Model: m, Mode: llmagent.ModeChat, SubAgents: subs})
	if err != nil {
		t.Fatal(err)
	}
	a, err := Wrap(root)
	if a != nil || err == nil || !strings.HasPrefix(err.Error(), "fluxoagent: ") || !strings.Contains(err.Error(), `duplicate: "helper"`) {
		t.Fatalf("got %v, %v", a, err)
	}
}

// Protects: WithSessions makes Wrap keep the conversation in the given
// service rather than in a private in-memory one.
func TestWrap_WithSessionsStoresTheConversationInTheGivenService(t *testing.T) {
	adk, err := llmagent.New(llmagent.Config{Name: "raw", Model: newFakeModel(say(text("hi there"))), Mode: llmagent.ModeChat})
	if err != nil {
		t.Fatal(err)
	}
	svc := session.InMemoryService()
	a, err := Wrap(adk, WithSessions(svc))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id, err := a.NewSession(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := a.Ask(ctx, "u1", id, "hello"); err != nil || reply != "hi there" {
		t.Fatalf("%q %v", reply, err)
	}
	resp, err := svc.Get(ctx, &session.GetRequest{AppName: "raw", UserID: "u1", SessionID: id})
	if err != nil {
		t.Fatalf("the session is not in the given service: %v", err)
	}
	var texts []string
	for ev := range resp.Session.Events().All() {
		if ev.Content != nil {
			for _, p := range ev.Content.Parts {
				texts = append(texts, ev.Content.Role+":"+p.Text)
			}
		}
	}
	if strings.Join(texts, ",") != "user:hello,model:hi there" {
		t.Fatalf("stored history %v", texts)
	}
}

func TestWrap_AcceptsAnADKAgent(t *testing.T) {
	adk, err := llmagent.New(llmagent.Config{Name: "raw", Model: newFakeModel()})
	if err != nil {
		t.Fatal(err)
	}
	a, err := Wrap(adk)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := a.ADK(); got.Name() != "raw" {
		t.Fatalf("got %q", got.Name())
	}
}

// A root LLM agent created with ModeChat and given to Wrap serves concurrent
// runs from cold: ADK has no mode left to set on the shared agent.
func TestWrap_ChatModeAgentRunsConcurrentlyFromCold(t *testing.T) {
	const n = 8
	turns := make([]turn, n)
	for i := range turns {
		turns[i] = say(text("reply"))
	}
	adk, err := llmagent.New(llmagent.Config{Name: "raw", Model: newFakeModel(turns...), Mode: llmagent.ModeChat})
	if err != nil {
		t.Fatal(err)
	}
	a, err := Wrap(adk)
	if err != nil {
		t.Fatal(err)
	}

	replies := make([]string, n)
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			replies[i], errs[i] = a.Ask(context.Background(), "u1", "", "hi")
		}()
	}
	close(start)
	wg.Wait()
	for i := range n {
		if errs[i] != nil || replies[i] != "reply" {
			t.Fatalf("run %d: %q %v", i, replies[i], errs[i])
		}
	}
}

// The bridge must run the Func through ADK with validation: a valid call runs
// the function and returns its output, an invalid one returns the validation
// error to the model without running the function.
func TestToolOf_RunsFuncThroughADK(t *testing.T) {
	var n int
	m := newFakeModel(
		say(call("get_weather", map[string]any{"city": "Jakarta"})),
		say(call("get_weather", map[string]any{"city": "J"})),
		say(text("done")),
	)
	a, err := New(Config{Name: "weather", Model: m, Tools: []Tool{ToolOf(weatherFunc(&n))}})
	if err != nil {
		t.Fatal(err)
	}
	_, r := a.ADK()
	ctx := context.Background()
	s, err := a.sessions.Create(ctx, &session.CreateRequest{AppName: "weather", UserID: "u"})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range r.Run(ctx, "u", s.Session.ID(), genai.NewContentFromText("weather?", genai.RoleUser), agent.RunConfig{}) {
		if err != nil {
			t.Fatal(err)
		}
	}

	if n != 1 {
		t.Fatalf("function ran %d times, want 1", n)
	}
	reqs := m.requests()
	if len(reqs) != 3 {
		t.Fatalf("model called %d times, want 3", len(reqs))
	}
	if got := lastFunctionResponse(t, reqs[1]); got["temp_c"] != float64(30) {
		t.Fatalf("valid call: response %v", got)
	}
	got := lastFunctionResponse(t, reqs[2])
	if msg, _ := got["error"].(string); !strings.Contains(msg, "Validation failed") {
		t.Fatalf("invalid call: response %v", got)
	}
}

// lastFunctionResponse returns the response map of the last FunctionResponse
// part in req's contents.
func lastFunctionResponse(t *testing.T, req *model.LLMRequest) map[string]any {
	t.Helper()
	var resp map[string]any
	for _, c := range req.Contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				resp = p.FunctionResponse.Response
			}
		}
	}
	if resp == nil {
		t.Fatal("request has no function response")
	}
	return resp
}
