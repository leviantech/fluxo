// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"errors"
	"fmt"

	"google.golang.org/adk/v2/session"
)

// WithModelContext gives the model values for this request, for example the
// user's name or role. They fill the {key} placeholders of the agent's
// instruction (see Config.Instruction).
//
// The values are written to the session state before the agent runs, and
// stay there for later turns of the same session until a later
// WithModelContext overwrites them. A plain key such as "user_name" belongs to
// the session. ADK gives some prefixes their own scope: a key starting with
// "user:" is shared by all sessions of the user, "app:" by all users of the
// agent, and "temp:" is discarded when the run ends.
//
// The model sees these values and can repeat them in its answers, and they are
// stored with the session, so they are not the place for secrets or for
// anything that must not be forged, such as the identity tools act on. Pass
// that in the context.Context given to Stream or Ask instead; it reaches tools
// and the model never sees it.
//
// A nil or empty map is a no-op. Several WithModelContext options merge, a
// later one winning for a key both set. The map is copied at its top level:
// setting or deleting its keys after the call has no effect, but nested maps
// and slices are shared, so do not change them while the run may use them.
func WithModelContext(values map[string]any) RunOption {
	return func(c *runConfig) {
		if len(values) == 0 {
			return
		}
		if c.modelContext == nil {
			c.modelContext = make(map[string]any, len(values))
		}
		for k, v := range values {
			c.modelContext[k] = v
		}
	}
}

// missingKeyError explains a run that failed because the instruction
// references a key the session state lacks. The message is for the developer
// and is not an HTTPError, so a client gets GenericErrorMessage.
func missingKeyError(err error) error {
	if !errors.Is(err, session.ErrStateKeyNotExist) {
		return err
	}
	return fmt.Errorf("fluxoagent: the instruction references a key that is not in the model context; pass it with WithModelContext, or write {key?} to make it optional: %w", err)
}
