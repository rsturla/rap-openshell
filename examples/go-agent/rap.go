package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

var errRAPOutcomeUnknown = errors.New("RAP invocation outcome is unknown")

type invocation struct {
	Operation       string   `json:"operation"`
	Arguments       any      `json:"arguments"`
	ID              string   `json:"id"`
	CallID          *string  `json:"call_id"`
	CallbackURL     string   `json:"callback_url"`
	GroupID         string   `json:"group_id"`
	UserID          *string  `json:"user_id,omitempty"`
	ThreadAncestors []string `json:"thread_ancestors,omitempty"`
}

type rapClient struct {
	baseURL         string
	token           string
	http            *http.Client
	callbackURL     string
	callbacks       <-chan callback
	callbackTimeout time.Duration
	acknowledged    bool
}

func (client *rapClient) invoke(call invocation, onAcknowledged func() error) (string, error) {
	body, err := json.Marshal(call)
	if err != nil {
		return "", err
	}

	request, err := http.NewRequest(http.MethodPost, client.baseURL+"/invoke", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	request.Header.Set("content-type", "application/json")
	if client.token != "" {
		request.Header.Set("authorization", "Bearer "+client.token)
	}
	response, err := client.http.Do(request)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errRAPOutcomeUnknown, err)
	}
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
		err := fmt.Errorf("invoke returned %s: %s", response.Status, body)
		if response.StatusCode >= 400 && response.StatusCode < 500 && response.StatusCode != http.StatusRequestTimeout {
			return "", err
		}
		return "", fmt.Errorf("%w: %w", errRAPOutcomeUnknown, err)
	}
	_ = response.Body.Close()
	client.acknowledged = true
	if err := onAcknowledged(); err != nil {
		return "", fmt.Errorf("%w: %w", errRAPOutcomeUnknown, err)
	}
	fmt.Printf("ack: %s\n", response.Status)

	timer := time.NewTimer(client.callbackTimeout)
	defer timer.Stop()
	for {
		select {
		case message := <-client.callbacks:
			if message.GroupID != call.GroupID {
				continue
			}
			switch message.Type {
			case "subscription_event":
				if message.ToolCallID != call.ID {
					continue
				}
				final := message.Final != nil && *message.Final
				fmt.Printf("event final=%t: %s\n", final, message.Text)
			case "tool_result":
				if message.ID == call.ID {
					return message.Text, nil
				}
			}
		case <-timer.C:
			return "", fmt.Errorf("%w: timed out waiting for the tool result", errRAPOutcomeUnknown)
		}
	}
}
