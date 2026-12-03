package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (transport roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestToolRunnerRecordsObservedRAPLifecycle(t *testing.T) {
	for _, test := range []struct {
		name    string
		status  int
		result  bool
		kinds   []string
		outcome string
	}{
		{"result", 200, true, []string{"tool_started", "rap_dispatch", "rap_acknowledged", "rap_result_received", "tool_finished"}, "succeeded"},
		{"rejection", 401, false, []string{"tool_started", "rap_dispatch", "rap_error", "tool_finished"}, "failed"},
		{"server error", 503, false, []string{"tool_started", "rap_dispatch", "rap_error", "tool_finished"}, "unknown"},
		{"missing callback", 200, false, []string{"tool_started", "rap_dispatch", "rap_acknowledged", "rap_error", "tool_finished"}, "unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var events []toolEvent
			callbacks := make(chan callback, 2)
			rap := &rapClient{
				baseURL:         "http://rap.test",
				callbacks:       callbacks,
				callbackTimeout: time.Second,
				http: &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
					var inv invocation
					if err := json.NewDecoder(request.Body).Decode(&inv); err != nil {
						t.Fatal(err)
					}
					if len(events) != 2 || events[1].Kind != "rap_dispatch" || events[1].RAPInvocationID != inv.ID || events[1].Operation != inv.Operation {
						t.Fatalf("dispatch event missing before request: %+v", events)
					}
					if test.result {
						callbacks <- callback{Type: "tool_result", GroupID: inv.GroupID, ID: "different-id"}
						callbacks <- callback{Type: "tool_result", GroupID: inv.GroupID, ID: inv.ID, Text: "expected"}
					}
					return &http.Response{Status: http.StatusText(test.status), StatusCode: test.status, Body: io.NopCloser(strings.NewReader(""))}, nil
				})},
			}
			if !test.result {
				rap.callbackTimeout = 0
			}
			runner := newToolRunner(rap, func(event toolEvent) error {
				events = append(events, event)
				return nil
			})
			err := runner.run("custom_tool", func(call toolCall) error {
				result, err := call.invoke("example_operation", nil)
				if err == nil && result != "expected" {
					t.Fatalf("unexpected result: %q", result)
				}
				return err
			})
			if toolOutcome(err) != test.outcome {
				t.Fatalf("wrong outcome for error %v", err)
			}
			var kinds []string
			for _, event := range events {
				kinds = append(kinds, event.Kind)
				if event.Tool != "custom_tool" || event.ThreadID != runner.threadID || event.ToolInvocationID != events[0].ToolInvocationID {
					t.Fatalf("inconsistent tool identity: %+v", event)
				}
				if strings.HasPrefix(event.Kind, "rap_") && event.RAPInvocationID != events[1].RAPInvocationID {
					t.Fatalf("inconsistent RAP invocation ID: %+v", event)
				}
			}
			if !slices.Equal(kinds, test.kinds) || events[len(events)-1].Outcome != test.outcome {
				t.Fatalf("unexpected lifecycle: %+v", events)
			}
		})
	}
}

func TestToolRunnerCoversLocalToolsAndStopsUnrecordedDispatch(t *testing.T) {
	var events []toolEvent
	writeErr := errors.New("journal unavailable")
	var rapRequests int
	rap := &rapClient{baseURL: "http://rap.test", http: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		rapRequests++
		return nil, errors.New("unexpected RAP request")
	})}}
	runner := newToolRunner(rap, func(event toolEvent) error {
		events = append(events, event)
		if event.Kind == "rap_dispatch" {
			return writeErr
		}
		return nil
	})
	if err := runner.run("local_tool", func(toolCall) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Kind != "tool_started" || events[1].Kind != "tool_finished" || events[1].Outcome != "succeeded" {
		t.Fatalf("unexpected local tool lifecycle: %+v", events)
	}
	err := runner.run("sandbox_tool", func(call toolCall) error {
		_, err := call.invoke("example_operation", nil)
		return err
	})
	if !errors.Is(err, writeErr) || rapRequests != 0 {
		t.Fatalf("dispatch continued without a journal record: requests=%d err=%v", rapRequests, err)
	}
}
