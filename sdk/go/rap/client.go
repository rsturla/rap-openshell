// Package rap invokes HTTP RAP tools and routes callbacks to active invocations.
package rap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// ErrOutcomeUnknown means a request may have executed, but its result is unknown.
var ErrOutcomeUnknown = errors.New("RAP invocation outcome is unknown")

// Invocation describes one tool call. Clients must assign a unique ID.
type Invocation struct {
	Operation       string   `json:"operation"`
	Arguments       any      `json:"arguments"`
	ID              string   `json:"id"`
	CallID          *string  `json:"call_id"`
	GroupID         string   `json:"group_id"`
	UserID          string   `json:"user_id,omitempty"`
	ThreadAncestors []string `json:"thread_ancestors,omitempty"`
}

// Callback is a tool result or subscription event. Payload contains the full RAP
// message, including optional fields such as structured result content.
type Callback struct {
	Type       string          `json:"type"`
	GroupID    string          `json:"group_id"`
	ID         string          `json:"id"`
	ToolCallID string          `json:"tool_call_id"`
	Text       string          `json:"text"`
	Final      bool            `json:"final"`
	Payload    json.RawMessage `json:"-"`
}

// Config configures a reusable client for a callable RAP endpoint.
type Config struct {
	Endpoint    string
	CallbackURL string
	BearerToken string
	HTTPClient  *http.Client
	// OnSubscription receives matching events inline with Invoke. It may be
	// called concurrently for different invocations.
	OnSubscription func(Callback)
}

// Client manages concurrent in-flight calls. Its callback handler can be
// mounted on an application's HTTP server.
type Client struct {
	config  Config
	mu      sync.Mutex
	pending map[string]*pendingCall
}

type pendingCall struct {
	groupID  string
	messages chan Callback
	finished bool
}

// NewClient validates the endpoints and creates a client. Without a supplied
// HTTP client, requests time out after 30 seconds and redirects are disabled.
func NewClient(config Config) (*Client, error) {
	for _, endpoint := range []struct{ name, value string }{
		{"endpoint", config.Endpoint}, {"callback URL", config.CallbackURL},
	} {
		parsed, err := url.Parse(endpoint.value)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.Fragment != "" {
			return nil, fmt.Errorf("RAP %s must be an absolute HTTP(S) URL without user info or a fragment", endpoint.name)
		}
	}
	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &Client{config: config, pending: make(map[string]*pendingCall)}, nil
}

// Invoke waits for the final result, bounded by ctx. The optional callback runs
// after the server acknowledges the request. A final result can contain a tool
// error. The caller interprets the tool's result format.
func (client *Client) Invoke(ctx context.Context, call Invocation, acknowledged func() error) (Callback, error) {
	if call.ID == "" || call.GroupID == "" || call.Operation == "" {
		return Callback{}, errors.New("RAP invocation requires an ID, group ID, and operation")
	}
	if err := ctx.Err(); err != nil {
		return Callback{}, err
	}
	requestBody, err := json.Marshal(struct {
		Invocation
		CallbackURL string `json:"callback_url"`
	}{call, client.config.CallbackURL})
	if err != nil {
		return Callback{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.config.Endpoint, bytes.NewReader(requestBody))
	if err != nil {
		return Callback{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	if client.config.BearerToken != "" {
		request.Header.Set("Authorization", "Bearer "+client.config.BearerToken)
	}

	pending := &pendingCall{groupID: call.GroupID, messages: make(chan Callback, 16)}
	client.mu.Lock()
	if _, exists := client.pending[call.ID]; exists {
		client.mu.Unlock()
		return Callback{}, fmt.Errorf("RAP invocation %q is already pending", call.ID)
	}
	client.pending[call.ID] = pending
	client.mu.Unlock()
	defer func() {
		client.mu.Lock()
		delete(client.pending, call.ID)
		client.mu.Unlock()
	}()

	response, err := client.config.HTTPClient.Do(request)
	if err != nil {
		return Callback{}, fmt.Errorf("%w: %w", ErrOutcomeUnknown, err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		err := fmt.Errorf("RAP invocation returned HTTP %d", response.StatusCode)
		if response.StatusCode >= 400 && response.StatusCode < 500 && response.StatusCode != http.StatusRequestTimeout {
			return Callback{}, err
		}
		return Callback{}, fmt.Errorf("%w: %w", ErrOutcomeUnknown, err)
	}
	if acknowledged != nil {
		if err := acknowledged(); err != nil {
			return Callback{}, fmt.Errorf("%w: %w", ErrOutcomeUnknown, err)
		}
	}

	for {
		select {
		case message := <-pending.messages:
			if message.Type == "tool_result" {
				return message, nil
			}
			if client.config.OnSubscription != nil {
				client.config.OnSubscription(message)
			}
		case <-ctx.Done():
			return Callback{}, fmt.Errorf("%w: %w", ErrOutcomeUnknown, ctx.Err())
		}
	}
}

// ServeHTTP receives callbacks. Mount it at the configured callback URL on a
// trusted listener, or put authentication middleware in front of it. Accepted
// callbacks are held in memory until Invoke consumes them.
func (client *Client) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		writer.Header().Set("Allow", http.MethodPost)
		writer.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, 4<<20))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writer.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			writer.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	var message Callback
	if err := json.Unmarshal(body, &message); err != nil {
		writer.WriteHeader(http.StatusBadRequest)
		return
	}
	message.Payload = body
	id := message.ID
	switch message.Type {
	case "tool_result":
	case "subscription_event":
		id = message.ToolCallID
	default:
		writer.WriteHeader(http.StatusBadRequest)
		return
	}
	if id == "" || message.GroupID == "" {
		writer.WriteHeader(http.StatusBadRequest)
		return
	}
	writer.WriteHeader(client.route(id, message))
}

func (client *Client) route(id string, message Callback) int {
	client.mu.Lock()
	defer client.mu.Unlock()

	pending := client.pending[id]
	if pending == nil || pending.groupID != message.GroupID {
		return http.StatusNotFound
	}
	if pending.finished {
		return http.StatusNoContent
	}
	select {
	case pending.messages <- message:
		pending.finished = message.Type == "tool_result"
		return http.StatusNoContent
	default:
		return http.StatusServiceUnavailable
	}
}
