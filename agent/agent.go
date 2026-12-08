// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"errors"
	"fmt"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
)

// Config describes an LLM agent for New.
type Config struct {
	// Name identifies the agent and is also the ADK app name under which its
	// sessions are stored. Required. ADK reserves the name "user".
	Name string
	// Description is a one-line summary of what the agent does.
	Description string
	// Model is the LLM the agent talks to, for example one from ADK's
	// model/gemini package. Required.
	Model model.LLM
	// Instruction is the system instruction. It is an ADK instruction
	// template: a placeholder such as {key} is replaced with the session state
	// value of that name, and the run fails if the key is missing (write
	// {key?} to make it optional).
	//
	// Any identifier in braces is a placeholder, including one meant
	// literally: {{key}} is not an escape and is read as {key}, so an
	// instruction that mentions {city} as an example fails every run with an
	// error that does not name the key. An identifier is a letter or an
	// underscore followed by letters, digits and underscores, optionally
	// after app:, user: or temp:. Braces around "artifact." and a name, such
	// as {artifact.notes}, are a placeholder too: ADK loads that artifact for
	// it, and since the runner New builds has no artifact service, every run
	// fails, even with a trailing ?. Braces around anything else, such as
	// {"city": "Oslo"} or {1st}, are left as they are. For a prompt that
	// needs literal braces, build the agent with ADK's llmagent.Config
	// InstructionProvider, which does no substitution, and use Wrap.
	Instruction string
	// Tools are Fluxo functions made into tools with ToolOf.
	Tools []Tool
	// ADKTools are tools built with ADK directly.
	ADKTools []tool.Tool
	// Toolsets are passed to ADK unchanged, for example an MCP toolset from
	// ADK's tool/mcptoolset package. Their tools are resolved by ADK on each
	// model call, so New cannot check their names against Tools and ADKTools.
	Toolsets []tool.Toolset
	// Sessions stores conversation history. Default: session.InMemoryService(),
	// which is for development: its sessions live in this process's memory,
	// are lost on restart, and are never trimmed.
	//
	// A session id given to Stream, Ask or Chat is looked up with Get. ADK has
	// no typed "not found" error, so any failure of that Get is read as
	// "unknown session" and a new session is started, except when the
	// request's context is already done, which ends the run with an error.
	Sessions session.Service
}

// Agent is an ADK agent together with the runner that executes it and the
// session service that runner uses. Create one with New or Wrap.
type Agent struct {
	agent    agent.Agent
	runner   *runner.Runner
	sessions session.Service
}

// New builds an ADK LLM agent from cfg, and a runner for it. The agent is a
// chat-mode root agent (llmagent.ModeChat), so it can serve concurrent runs
// from the start. Because that mode is fixed, the agent returned by ADK suits
// a root agent or a chat sub-agent reached by transfer, but not a task or
// single-turn agent such as a workflow node; build one of those with ADK
// directly and use Wrap.
//
// New returns an error when Name or Model is missing, when a Tool could not
// be built by ToolOf (the error names the function), when two entries of Tools
// and ADKTools share a name (ADK itself would only fail on the first model
// call), or when ADK rejects the configuration.
func New(cfg Config) (*Agent, error) {
	if cfg.Name == "" {
		return nil, errors.New("fluxoagent: New: Config.Name is required")
	}
	if cfg.Model == nil {
		return nil, errors.New("fluxoagent: New: Config.Model is required")
	}
	tools, err := collectTools(cfg.Tools, cfg.ADKTools)
	if err != nil {
		return nil, fmt.Errorf("fluxoagent: New: %w", err)
	}
	for i, ts := range cfg.Toolsets {
		if ts == nil {
			return nil, fmt.Errorf("fluxoagent: New: Toolsets[%d] is nil", i)
		}
	}

	a, err := llmagent.New(llmagent.Config{
		Name:        cfg.Name,
		Description: cfg.Description,
		Model:       cfg.Model,
		Instruction: cfg.Instruction,
		Tools:       tools,
		Toolsets:    cfg.Toolsets,
		// The mode ADK requires of a root agent. Left unset, ADK's runner
		// sets it on the agent's first runs without synchronization.
		Mode: llmagent.ModeChat,
	})
	if err != nil {
		return nil, fmt.Errorf("fluxoagent: New: %w", err)
	}
	return buildAgent(a, cfg.Sessions)
}

// collectTools returns the ADK tools of fluxoTools followed by adkTools,
// rejecting unbuildable, nil and duplicate-named tools.
func collectTools(fluxoTools []Tool, adkTools []tool.Tool) ([]tool.Tool, error) {
	all := make([]tool.Tool, 0, len(fluxoTools)+len(adkTools))
	seen := make(map[string]bool, cap(all))
	add := func(name string, t tool.Tool) error {
		if seen[name] {
			return fmt.Errorf("duplicate tool name %q", name)
		}
		seen[name] = true
		all = append(all, t)
		return nil
	}

	for i, t := range fluxoTools {
		switch {
		case t.err != nil && t.name != "":
			return nil, fmt.Errorf("tool %s: %w", t.name, t.err)
		case t.err != nil:
			return nil, fmt.Errorf("Tools[%d]: %w", i, t.err)
		case t.tool == nil:
			return nil, fmt.Errorf("Tools[%d] is the zero Tool; create it with ToolOf", i)
		}
		if err := add(t.name, t.tool); err != nil {
			return nil, err
		}
	}
	for i, t := range adkTools {
		if t == nil {
			return nil, fmt.Errorf("ADKTools[%d] is nil", i)
		}
		if err := add(t.Name(), t); err != nil {
			return nil, err
		}
	}
	return all, nil
}

// wrapConfig holds the options of Wrap.
type wrapConfig struct {
	sessions session.Service
}

// WrapOption configures Wrap.
type WrapOption func(*wrapConfig)

// WithSessions makes Wrap use s to store conversation history instead of a
// new session.InMemoryService().
func WithSessions(s session.Service) WrapOption {
	return func(c *wrapConfig) { c.sessions = s }
}

// Wrap returns an Agent that runs a, an agent built with ADK directly (for
// example a workflow agent, or an LLM agent using options Config lacks). The
// ADK app name is a.Name(). Wrap returns an error when a is nil or ADK cannot
// build a runner for it.
//
// Wrap cannot change the agent it is given. A root LLM agent passed to Wrap
// should be created with Mode: llmagent.ModeChat. Otherwise ADK sets that
// field itself on the agent's first runs without synchronization, which is a
// data race if the first requests arrive concurrently.
func Wrap(a agent.Agent, opts ...WrapOption) (*Agent, error) {
	if a == nil {
		return nil, errors.New("fluxoagent: Wrap: agent is nil")
	}
	var c wrapConfig
	for _, opt := range opts {
		opt(&c)
	}
	return buildAgent(a, c.sessions)
}

// buildAgent builds the runner for a, using sessions or, if nil, a new
// in-memory session service.
func buildAgent(a agent.Agent, sessions session.Service) (*Agent, error) {
	if sessions == nil {
		sessions = session.InMemoryService()
	}
	r, err := runner.New(runner.Config{
		AppName:        a.Name(),
		Agent:          a,
		SessionService: sessions,
	})
	if err != nil {
		return nil, fmt.Errorf("fluxoagent: %w", err)
	}
	return &Agent{agent: a, runner: r, sessions: sessions}, nil
}

// ADK returns the underlying ADK agent and runner, for anything this package
// does not cover. The runner's app name is the agent's name, and it uses the
// session service given to New or Wrap.
func (a *Agent) ADK() (agent.Agent, *runner.Runner) { return a.agent, a.runner }
