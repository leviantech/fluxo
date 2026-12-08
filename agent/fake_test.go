// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"context"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// turn is what the fake model does for one GenerateContent call: yield a
// sequence of responses, yield an error, or block until the context is done.
type turn struct {
	responses []*model.LLMResponse
	err       error
	block     bool
}

// say scripts a turn that yields responses in order. A streamed turn is
// scripted the way real models emit one: the partial chunks, then a single
// aggregate with Partial false, e.g. say(partial("Hel"), partial("lo"), text("Hello")).
func say(responses ...*model.LLMResponse) turn { return turn{responses: responses} }

// failWith scripts a turn that yields err and nothing else.
func failWith(err error) turn { return turn{err: err} }

// blockUntilCancelled scripts a turn that yields nothing until the request's
// context is done, then closes fakeModel.cancelled() and yields ctx.Err().
func blockUntilCancelled() turn { return turn{block: true} }

// text is a final (non-partial) text response with role "model".
func text(s string) *model.LLMResponse {
	return &model.LLMResponse{Content: genai.NewContentFromText(s, genai.RoleModel)}
}

// partial is a streamed text chunk with role "model".
func partial(s string) *model.LLMResponse {
	r := text(s)
	r.Partial = true
	return r
}

// call is a response with a single FunctionCall part.
func call(name string, args map[string]any) *model.LLMResponse {
	return &model.LLMResponse{Content: &genai.Content{
		Role:  genai.RoleModel,
		Parts: []*genai.Part{genai.NewPartFromFunctionCall(name, args)},
	}}
}

// errNoTurnLeft is yielded when the model is called more times than scripted.
var errNoTurnLeft = errors.New("fakeModel: no scripted turn left")

// fakeModel is a scripted model.LLM: each GenerateContent call consumes the
// next turn and records the request. With no turn left it yields
// errNoTurnLeft. It is safe for concurrent use.
type fakeModel struct {
	mu    sync.Mutex
	turns []turn
	reqs  []*model.LLMRequest

	cancelledCh   chan struct{}
	cancelledOnce sync.Once
}

var _ model.LLM = (*fakeModel)(nil)

func newFakeModel(turns ...turn) *fakeModel {
	return &fakeModel{turns: turns, cancelledCh: make(chan struct{})}
}

func (m *fakeModel) Name() string { return "fake" }

func (m *fakeModel) GenerateContent(ctx context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	m.mu.Lock()
	m.reqs = append(m.reqs, req)
	t, ok := turn{}, len(m.turns) > 0
	if ok {
		t, m.turns = m.turns[0], m.turns[1:]
	}
	m.mu.Unlock()

	return func(yield func(*model.LLMResponse, error) bool) {
		switch {
		case !ok:
			yield(nil, errNoTurnLeft)
		case t.block:
			<-ctx.Done()
			m.cancelledOnce.Do(func() { close(m.cancelledCh) })
			yield(nil, ctx.Err())
		case t.err != nil:
			yield(nil, t.err)
		default:
			for _, r := range t.responses {
				if !yield(r, nil) {
					return
				}
			}
		}
	}
}

// requests returns the requests received so far, in call order.
func (m *fakeModel) requests() []*model.LLMRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*model.LLMRequest(nil), m.reqs...)
}

// cancelled is closed once a blockUntilCancelled turn has seen its context done.
func (m *fakeModel) cancelled() <-chan struct{} { return m.cancelledCh }

// systemInstruction returns the text of req.Config.SystemInstruction, its
// parts joined the way ADK joins appended instructions.
func systemInstruction(req *model.LLMRequest) string {
	if req == nil || req.Config == nil || req.Config.SystemInstruction == nil {
		return ""
	}
	var parts []string
	for _, p := range req.Config.SystemInstruction.Parts {
		if p != nil && p.Text != "" {
			parts = append(parts, p.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// The fake model is shared test infrastructure: check that it plays turns in
// order, records requests, and that a blocked turn honours cancellation.
func TestFakeModel_PlaysScriptedTurns(t *testing.T) {
	boom := errors.New("boom")
	m := newFakeModel(say(partial("Hel"), text("Hello")), failWith(boom), blockUntilCancelled())
	collect := func(ctx context.Context, req *model.LLMRequest) ([]*model.LLMResponse, error) {
		var out []*model.LLMResponse
		for r, err := range m.GenerateContent(ctx, req, true) {
			if err != nil {
				return out, err
			}
			out = append(out, r)
		}
		return out, nil
	}

	req := &model.LLMRequest{
		Config:   &genai.GenerateContentConfig{SystemInstruction: genai.NewContentFromText("sys", genai.RoleUser)},
		Contents: []*genai.Content{genai.NewContentFromText("hi", genai.RoleUser), text("ignored").Content},
	}
	got, err := collect(context.Background(), req)
	if err != nil || len(got) != 2 || !got[0].Partial || got[1].Partial || got[1].Content.Parts[0].Text != "Hello" {
		t.Fatalf("say: %v %v", got, err)
	}
	if _, err := collect(context.Background(), req); !errors.Is(err, boom) {
		t.Fatalf("failWith: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := collect(ctx, req); done <- err }()
	select {
	case <-m.cancelled():
		t.Fatal("cancelled() closed before the context was done")
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	<-m.cancelled()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("blockUntilCancelled: %v", err)
	}

	if _, err := collect(context.Background(), req); !errors.Is(err, errNoTurnLeft) {
		t.Fatalf("no turn left: %v", err)
	}
	if n := len(m.requests()); n != 4 {
		t.Fatalf("recorded %d requests, want 4", n)
	}
	if s, u := systemInstruction(req), userTexts(req); s != "sys" || len(u) != 1 || u[0] != "hi" {
		t.Fatalf("systemInstruction %q, userTexts %q", s, u)
	}
}

// userTexts returns the text parts of the role "user" contents of req, in order.
func userTexts(req *model.LLMRequest) []string {
	if req == nil {
		return nil
	}
	var out []string
	for _, c := range req.Contents {
		if c == nil || c.Role != genai.RoleUser {
			continue
		}
		for _, p := range c.Parts {
			if p != nil && p.Text != "" {
				out = append(out, p.Text)
			}
		}
	}
	return out
}
