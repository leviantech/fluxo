// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"errors"
	"fmt"
	"log"
	"runtime/debug"

	"github.com/leviantech/fluxo"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// Tool is a fluxo.Func prepared as an agent tool. Create one with ToolOf and
// pass it in Config.Tools. The zero Tool is not usable; New rejects it.
type Tool struct {
	name string
	tool tool.Tool
	err  error // why the tool could not be built; reported by New
}

// ToolOf returns f as an agent tool with f's name and description. The tool's
// input and output JSON schemas are inferred from In and Out (honouring json
// and jsonschema struct tags), and each call goes through f.Call, so In is
// validated before the function runs. The ADK tool context is passed to the
// function as its context.Context.
//
// An error the function returns, including a validation failure, is not a
// failure of the agent: ADK reports it to the model as the tool's result, in
// the form {"error": "<message>"}. If the error is a fluxo.HTTPError itself,
// the message is its Message alone, without the "HTTP <status>: " prefix; any
// other error's message, including that of an error wrapping an HTTPError, is
// its Error() text.
//
// An error whose Error method panics, such as a typed-nil *fluxo.HTTPError,
// is reported with a fixed text instead of ending the process.
//
// A panic in the function is recovered and reported to the model the same
// way, as `tool "<name>" panicked: <panic value>`, without a stack trace; the
// panic value and its stack are logged with the standard log package,
// prefixed `fluxoagent: tool "<name>" panicked: `. Tools passed in
// Config.ADKTools are not wrapped and keep ADK's own handling, whose panic
// message includes the stack trace.
//
// ToolOf never panics and returns no error. If the tool cannot be built, for
// example because In is not a struct, a map or a pointer to one of those
// (which ADK requires), the error is held in the Tool and returned by New,
// prefixed with f's name.
func ToolOf[In, Out any](f *fluxo.Func[In, Out]) Tool {
	if f == nil {
		return Tool{err: errors.New("ToolOf was given a nil *fluxo.Func")}
	}
	t, err := functiontool.New(
		functiontool.Config{Name: f.Name(), Description: f.Description()},
		func(ctx agent.Context, in In) (out Out, err error) {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("fluxoagent: tool %q panicked: %v\n%s", f.Name(), r, debug.Stack())
					var zero Out
					out, err = zero, fmt.Errorf("tool %q panicked: %v", f.Name(), r)
				}
			}()
			out, err = f.Call(ctx, in)
			return out, toolError(err)
		},
	)
	if err != nil {
		return Tool{name: f.Name(), err: err}
	}
	return Tool{name: f.Name(), tool: t}
}

// errNilHTTPErrorText is the text of a typed-nil *fluxo.HTTPError, whose Error
// method would dereference nil.
const errNilHTTPErrorText = "tool returned a nil *fluxo.HTTPError as its error"

// toolError returns the error the model sees for err: the Message of err if
// err is a fluxo.HTTPError itself (a model has no use for an HTTP status on a
// call that was never HTTP), otherwise err's own text. An error that wraps an
// HTTPError keeps its full text: its wrapper text was written on purpose.
//
// The text is computed here, inside a recover, and the returned error only
// replays it: ADK calls Error on a goroutine outside any recover, where a
// panicking Error method (a typed-nil *fluxo.HTTPError, for one) would end the
// process. Errors other than an HTTPError stay reachable with errors.Is and
// errors.As.
func toolError(err error) error {
	switch e := err.(type) {
	case nil:
		return nil
	case fluxo.HTTPError:
		if e.Message != "" {
			return errors.New(e.Message)
		}
	case *fluxo.HTTPError:
		if e == nil {
			return errors.New(errNilHTTPErrorText)
		}
		if e.Message != "" {
			return errors.New(e.Message)
		}
	}
	return &textError{msg: errorText(err), err: err}
}

// textError is an error with a precomputed text that wraps the original.
type textError struct {
	msg string
	err error
}

func (e *textError) Error() string { return e.msg }
func (e *textError) Unwrap() error { return e.err }

// errorText returns err.Error(), or a fixed text if Error panics.
func errorText(err error) (msg string) {
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprintf("the tool's error has no text: its Error method panicked: %v", r)
		}
	}()
	return err.Error()
}
