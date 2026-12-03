package main

import (
	"crypto/rand"
	"errors"
	"time"
)

type toolEvent struct {
	Kind             string    `json:"kind"`
	Timestamp        time.Time `json:"timestamp"`
	Tool             string    `json:"tool"`
	ToolInvocationID string    `json:"tool_invocation_id"`
	ThreadID         string    `json:"thread_id"`
	RAPInvocationID  string    `json:"rap_invocation_id,omitempty"`
	Operation        string    `json:"operation,omitempty"`
	Outcome          string    `json:"outcome,omitempty"`
}

type toolRunner struct {
	threadID string
	rap      *rapClient
	observe  func(toolEvent) error
}

func newToolRunner(rap *rapClient, observe func(toolEvent) error) toolRunner {
	return toolRunner{threadID: "go-thread-" + rand.Text(), rap: rap, observe: observe}
}

func (runner toolRunner) run(name string, execute func(toolCall) error) error {
	call := toolCall{
		runner: runner,
		tool:   name,
		id:     "go-tool-" + rand.Text(),
	}
	if err := call.emit(toolEvent{Kind: "tool_started"}); err != nil {
		return err
	}

	toolErr := execute(call)
	return errors.Join(toolErr, call.emit(toolEvent{Kind: "tool_finished", Outcome: toolOutcome(toolErr)}))
}

func toolOutcome(err error) string {
	switch {
	case errors.Is(err, errRAPOutcomeUnknown):
		return "unknown"
	case err != nil:
		return "failed"
	default:
		return "succeeded"
	}
}

type toolCall struct {
	runner toolRunner
	tool   string
	id     string
}

func (call toolCall) emit(event toolEvent) error {
	event.Timestamp = time.Now().UTC()
	event.Tool = call.tool
	event.ToolInvocationID = call.id
	event.ThreadID = call.runner.threadID
	return call.runner.observe(event)
}

func (call toolCall) invoke(operation string, arguments any) (string, error) {
	invocation := invocation{
		Operation:   operation,
		Arguments:   arguments,
		ID:          "go-rap-" + rand.Text(),
		CallbackURL: call.runner.rap.callbackURL,
		GroupID:     call.runner.threadID,
	}
	event := toolEvent{
		Kind:            "rap_dispatch",
		RAPInvocationID: invocation.ID,
		Operation:       invocation.Operation,
	}
	if err := call.emit(event); err != nil {
		return "", err
	}
	result, err := call.runner.rap.invoke(invocation, func() error {
		acknowledged := event
		acknowledged.Kind = "rap_acknowledged"
		return call.emit(acknowledged)
	})
	if err != nil {
		event.Kind = "rap_error"
		event.Outcome = toolOutcome(err)
		return "", errors.Join(err, call.emit(event))
	}

	event.Kind = "rap_result_received"
	return result, call.emit(event)
}
