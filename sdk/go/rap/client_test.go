package rap_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rsturla/rap-openshell/sdk/go/rap"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (transport roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestClientRoutesConcurrentCallbacks(t *testing.T) {
	invocations := make(chan rap.Invocation, 2)
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		var inv rap.Invocation
		if err := json.NewDecoder(request.Body).Decode(&inv); err != nil {
			return nil, err
		}
		invocations <- inv
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	client, err := rap.NewClient(rap.Config{
		Endpoint: "http://tools.test/invoke", CallbackURL: "http://agent.test/callback",
		HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	results := make(chan error, 2)
	for _, id := range []string{"call-1", "call-2"} {
		go func() {
			message, err := client.Invoke(ctx, rap.Invocation{ID: id, GroupID: id + "-thread", Operation: "run"}, nil)
			if err == nil && (message.ID != id || message.GroupID != id+"-thread" || !strings.Contains(string(message.Payload), `"content"`)) {
				err = fmt.Errorf("wrong result for %s: %+v", id, message)
			}
			results <- err
		}()
	}
	var calls []rap.Invocation
	for len(calls) < 2 {
		select {
		case inv := <-invocations:
			calls = append(calls, inv)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	for _, inv := range []rap.Invocation{calls[1], calls[0]} {
		body := fmt.Sprintf(`{"type":"tool_result","group_id":%q,"id":%q,"content":[]}`, inv.GroupID, inv.ID)
		response := httptest.NewRecorder()
		client.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/callback", strings.NewReader(body)))
		if response.Code != http.StatusNoContent {
			t.Fatalf("callback for %s returned %d", inv.ID, response.Code)
		}
	}
	for range calls {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
}
