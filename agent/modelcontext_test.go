// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"google.golang.org/adk/v2/session"
)

const greet = "You are helping {user_name}, whose role is {user_role}."

func agentWithInstruction(t *testing.T, m *fakeModel, instruction string) *Agent {
	t.Helper()
	a, err := New(Config{Name: "support", Model: m, Instruction: instruction})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestWithModelContext_FillsTheInstruction(t *testing.T) {
	m := newFakeModel(say(text("ok")))
	a := agentWithInstruction(t, m, greet)
	_, err := a.Ask(context.Background(), "u1", "", "hi",
		WithModelContext(map[string]any{"user_name": "Rey", "user_role": "admin"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := systemInstruction(m.requests()[0]); !strings.Contains(got, "helping Rey, whose role is admin") {
		t.Fatalf("instruction: %q", got)
	}
}

func TestWithModelContext_PersistsUntilOverwritten(t *testing.T) {
	m := newFakeModel(say(text("1")), say(text("2")), say(text("3")))
	a := agentWithInstruction(t, m, greet)
	ctx := context.Background()
	id, err := a.NewSession(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range []struct {
		msg  string
		opts []RunOption
	}{
		{"a", []RunOption{WithModelContext(map[string]any{"user_name": "Rey", "user_role": "admin"})}},
		{"b", nil},
		{"c", []RunOption{WithModelContext(map[string]any{"user_name": "Budi"})}},
	} {
		if _, err := a.Ask(ctx, "u1", id, turn.msg, turn.opts...); err != nil {
			t.Fatalf("turn %q: %v", turn.msg, err)
		}
	}
	if got := systemInstruction(m.requests()[1]); !strings.Contains(got, "helping Rey") {
		t.Fatalf("turn 2: %q", got)
	}
	if got := systemInstruction(m.requests()[2]); !strings.Contains(got, "helping Budi, whose role is admin") {
		t.Fatalf("turn 3: %q", got)
	}
}

func TestWithModelContext_SeveralOptionsMergeLaterKeysWin(t *testing.T) {
	m := newFakeModel(say(text("ok")))
	a := agentWithInstruction(t, m, greet)
	_, err := a.Ask(context.Background(), "u1", "", "hi",
		WithModelContext(map[string]any{"user_name": "Rey", "user_role": "admin"}),
		WithModelContext(nil),
		WithModelContext(map[string]any{"user_role": "viewer"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := systemInstruction(m.requests()[0]); !strings.Contains(got, "helping Rey, whose role is viewer") {
		t.Fatalf("instruction: %q", got)
	}
}

func TestModelContext_MissingKeyIsAClearError(t *testing.T) {
	m := newFakeModel(say(text("ok")))
	a := agentWithInstruction(t, m, greet)
	_, err := a.Ask(context.Background(), "u1", "", "hi")
	if err == nil || !strings.Contains(err.Error(), "WithModelContext") {
		t.Fatalf("got %v", err)
	}
}

// The missing-key message is for the developer: it stays in Err, and a client
// gets the generic message, with no hint about the prompt template.
func TestModelContext_MissingKeyIsNotSentToClients(t *testing.T) {
	m := newFakeModel(say(text("ok")))
	a := agentWithInstruction(t, m, greet)
	events := collect(a.Stream(context.Background(), "u1", "", "hi"))
	last := events[len(events)-1]
	if last.Kind != KindError {
		t.Fatalf("kinds %v", kinds(events))
	}
	const prefix = "fluxoagent: the instruction references a key that is not in the model context; pass it with WithModelContext, or write {key?} to make it optional: "
	if !strings.HasPrefix(last.Err.Error(), prefix) || !errors.Is(last.Err, session.ErrStateKeyNotExist) {
		t.Fatalf("err: %v", last.Err)
	}
	if len(m.requests()) != 0 {
		t.Fatalf("model was called %d times", len(m.requests()))
	}

	b, err := json.Marshal(last.Payload())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(errorPayload{Message: GenericErrorMessage})
	if string(b) != string(want) {
		t.Fatalf("payload %s, want %s", b, want)
	}
	for _, leak := range []string{"user_name", "user_role", "WithModelContext"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("payload %s contains %q", b, leak)
		}
	}
}

func TestModelContext_OptionalKeyRendersEmpty(t *testing.T) {
	m := newFakeModel(say(text("ok")))
	a := agentWithInstruction(t, m, "Hi {user_name?}.")
	if _, err := a.Ask(context.Background(), "u1", "", "hi"); err != nil {
		t.Fatal(err)
	}
	if got := systemInstruction(m.requests()[0]); !strings.Contains(got, "Hi .") {
		t.Fatalf("instruction: %q", got)
	}
}

func TestWithModelContext_NilIsANoOp(t *testing.T) {
	a := agentWithInstruction(t, newFakeModel(say(text("ok"))), "Plain.")
	if _, err := a.Ask(context.Background(), "u1", "", "hi", WithModelContext(nil)); err != nil {
		t.Fatal(err)
	}
}
