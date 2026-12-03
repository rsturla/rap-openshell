// Package agent dispatches tools and emits correlated audit events. It can be
// embedded in an agent runtime without putting journal calls in tool handlers.
package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/rsturla/rap-openshell/sdk/go/rap"
)

// Event describes a fact observed by the dispatcher. A dispatch event records
// intent to make a request, while acknowledgement and result are separate facts.
type Event struct {
	Kind             string    `json:"kind"`
	Timestamp        time.Time `json:"timestamp"`
	Tool             string    `json:"tool"`
	ToolInvocationID string    `json:"tool_invocation_id"`
	ThreadID         string    `json:"thread_id"`
	RAPInvocationID  string    `json:"rap_invocation_id,omitempty"`
	Operation        string    `json:"operation,omitempty"`
	Outcome          string    `json:"outcome,omitempty"`
}

// Observer consumes events inline. If it fails before a tool or RAP call starts,
// that call is skipped. Implementations must be safe for concurrent use if the
// dispatcher runs tools concurrently.
type Observer func(Event) error

// Tool runs an agent-facing operation using the provided call.
type Tool func(context.Context, Call) error

// Dispatcher owns tool invocation IDs and correlation. It may be shared across
// threads.
type Dispatcher struct {
	rap     *rap.Client
	observe Observer
}

// NewDispatcher configures a shared tool dispatcher. The client may be nil for
// local tools. A nil observer disables event recording.
func NewDispatcher(client *rap.Client, observe Observer) *Dispatcher {
	return &Dispatcher{rap: client, observe: observe}
}

// Run invokes a tool and records the outcome reported by its handler. Route all
// execution through Run to capture both local and RAP-backed tools.
func (dispatcher *Dispatcher) Run(ctx context.Context, threadID, name string, tool Tool) error {
	if threadID == "" || name == "" || tool == nil {
		return errors.New("tool dispatch requires a thread ID, tool name, and handler")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	call := Call{dispatcher: dispatcher, tool: name, threadID: threadID, id: "tool-" + rand.Text()}
	if err := call.emit(Event{Kind: "tool_started"}); err != nil {
		return err
	}

	toolErr := tool(ctx, call)
	return errors.Join(toolErr, call.emit(Event{Kind: "tool_finished", Outcome: outcome(toolErr)}))
}

// Call carries the parent tool identity for nested RAP invocations. A handler
// should wait for all nested calls to complete before it returns.
type Call struct {
	dispatcher *Dispatcher
	tool       string
	threadID   string
	id         string
}

// Invoke calls a RAP operation with the parent's thread ID and automatically
// records the child invocation ID, acknowledgement, and result or error.
func (call Call) Invoke(ctx context.Context, operation string, arguments any) (rap.Callback, error) {
	if call.dispatcher.rap == nil {
		return rap.Callback{}, errors.New("tool dispatcher has no RAP client")
	}
	invocation := rap.Invocation{
		Operation: operation,
		Arguments: arguments,
		ID:        "rap-" + rand.Text(),
		GroupID:   call.threadID,
	}
	event := Event{Kind: "rap_dispatch", RAPInvocationID: invocation.ID, Operation: operation}
	if err := call.emit(event); err != nil {
		return rap.Callback{}, err
	}
	result, err := call.dispatcher.rap.Invoke(ctx, invocation, func() error {
		acknowledged := event
		acknowledged.Kind = "rap_acknowledged"
		return call.emit(acknowledged)
	})
	if err != nil {
		event.Kind = "rap_error"
		event.Outcome = outcome(err)
		return rap.Callback{}, errors.Join(err, call.emit(event))
	}

	event.Kind = "rap_result_received"
	return result, call.emit(event)
}

func (call Call) emit(event Event) error {
	if call.dispatcher.observe == nil {
		return nil
	}
	event.Timestamp = time.Now().UTC()
	event.Tool = call.tool
	event.ToolInvocationID = call.id
	event.ThreadID = call.threadID
	return call.dispatcher.observe(event)
}

func outcome(err error) string {
	switch {
	case errors.Is(err, rap.ErrOutcomeUnknown):
		return "unknown"
	case err != nil:
		return "failed"
	default:
		return "succeeded"
	}
}
