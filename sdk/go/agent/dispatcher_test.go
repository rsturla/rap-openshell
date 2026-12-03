package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rsturla/rap-openshell/sdk/go/agent"
	"github.com/rsturla/rap-openshell/sdk/go/rap"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (transport roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestDispatcherRecordsRAPLifecycle(t *testing.T) {
	for _, test := range []struct {
		name, expectedOutcome string
		status                int
		callback              bool
		kinds                 []string
	}{
		{"result", "succeeded", 200, true, []string{"tool_started", "rap_dispatch", "rap_acknowledged", "rap_result_received", "tool_finished"}},
		{"rejection", "failed", 401, false, []string{"tool_started", "rap_dispatch", "rap_error", "tool_finished"}},
		{"server error", "unknown", 503, false, []string{"tool_started", "rap_dispatch", "rap_error", "tool_finished"}},
		{"missing callback", "unknown", 200, false, []string{"tool_started", "rap_dispatch", "rap_acknowledged", "rap_error", "tool_finished"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()

			var events []agent.Event
			var client *rap.Client
			transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
				var inv rap.Invocation
				if err := json.NewDecoder(request.Body).Decode(&inv); err != nil {
					t.Fatal(err)
				}
				if len(events) != 2 || events[1].Kind != "rap_dispatch" || events[1].RAPInvocationID != inv.ID || events[1].Operation != inv.Operation {
					t.Fatalf("dispatch must be recorded before sending: %+v", events)
				}
				if test.callback {
					for _, id := range []string{"unrelated", inv.ID} {
						message := fmt.Sprintf(`{"type":"tool_result","group_id":%q,"id":%q,"text":"ok"}`, inv.GroupID, id)
						response := httptest.NewRecorder()
						client.ServeHTTP(response, httptest.NewRequest("POST", "/callback", strings.NewReader(message)))
						if (response.Code == http.StatusNoContent) != (id == inv.ID) {
							t.Fatalf("unexpected status %d for callback %q", response.Code, id)
						}
					}
				} else if test.status == http.StatusOK {
					cancel()
				}
				return &http.Response{StatusCode: test.status, Body: http.NoBody}, nil
			})
			var err error
			client, err = rap.NewClient(rap.Config{
				Endpoint:    "http://tools.test/invoke",
				CallbackURL: "http://agent.test/callback",
				HTTPClient:  &http.Client{Transport: transport},
			})
			if err != nil {
				t.Fatal(err)
			}
			dispatcher := agent.NewDispatcher(client, func(event agent.Event) error {
				events = append(events, event)
				return nil
			})
			err = dispatcher.Run(ctx, "thread-1", "custom_tool", func(ctx context.Context, call agent.Call) error {
				result, err := call.Invoke(ctx, "custom_operation", nil)
				if err == nil && result.Text != "ok" {
					t.Fatalf("unexpected result: %+v", result)
				}
				return err
			})
			if (err == nil) != test.callback || errors.Is(err, rap.ErrOutcomeUnknown) != (test.expectedOutcome == "unknown") {
				t.Fatalf("unexpected invocation error: %v", err)
			}
			var kinds []string
			for _, event := range events {
				kinds = append(kinds, event.Kind)
				if event.Tool != "custom_tool" || event.ThreadID != "thread-1" || event.ToolInvocationID != events[0].ToolInvocationID {
					t.Fatalf("inconsistent tool identity: %+v", event)
				}
				if strings.HasPrefix(event.Kind, "rap_") && event.RAPInvocationID != events[1].RAPInvocationID {
					t.Fatalf("inconsistent RAP identity: %+v", event)
				}
			}
			if !slices.Equal(kinds, test.kinds) || events[len(events)-1].Outcome != test.expectedOutcome {
				t.Fatalf("unexpected lifecycle: %+v", events)
			}
		})
	}
}

func TestDispatcherRecordsLocalToolInJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.jsonl")
	journal, err := agent.OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	dispatcher := agent.NewDispatcher(nil, journal.Observe)
	err = dispatcher.Run(context.Background(), "thread-1", "local_tool", func(context.Context, agent.Call) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected journal: %s", body)
	}
	var start, finish agent.Event
	if err := json.Unmarshal([]byte(lines[0]), &start); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &finish); err != nil {
		t.Fatal(err)
	}
	if start.Kind != "tool_started" || finish.Kind != "tool_finished" || finish.Outcome != "succeeded" || finish.ToolInvocationID != start.ToolInvocationID {
		t.Fatalf("unexpected events: %s", body)
	}
}

func TestDispatcherBlocksUnrecordedDispatch(t *testing.T) {
	client, err := rap.NewClient(rap.Config{
		Endpoint: "http://tools.test/invoke", CallbackURL: "http://agent.test/callback",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("unrecorded RAP request")
			return nil, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("journal unavailable")
	dispatcher := agent.NewDispatcher(client, func(event agent.Event) error {
		if event.Kind == "rap_dispatch" {
			return writeErr
		}
		return nil
	})
	err = dispatcher.Run(context.Background(), "thread-1", "custom_tool", func(ctx context.Context, call agent.Call) error {
		_, err := call.Invoke(ctx, "custom_operation", nil)
		return err
	})
	if !errors.Is(err, writeErr) {
		t.Fatalf("observer failure lost: %v", err)
	}
}
