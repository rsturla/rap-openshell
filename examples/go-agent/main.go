// Go agent loop against the Rust RAP tool server.
//
// The Go process owns the conversation loop and the callback listener. It does
// not create sandboxes; the Rust server owns the OpenShell lifecycle. The only
// contract is RAP over HTTP/JSON.
//
// Run the Rust server first:
//
//	cargo run --features cli --bin rap-openshell -- serve \
//	  --gateway demo --base-url http://127.0.0.1:3001 --journal ./examples/go-agent/rap-journal.jsonl
//
// Then run this program:
//
//	cd examples/go-agent
//	go run .
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	defaultRapURL = "http://127.0.0.1:3001"
	marker        = "go-agent-ok"
)

type callback struct {
	Type       string `json:"type"`
	GroupID    string `json:"group_id"`
	ID         string `json:"id"`
	ToolCallID string `json:"tool_call_id"`
	Text       string `json:"text"`
	Final      *bool  `json:"final"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() (runErr error) {
	base := strings.TrimRight(env("RAP_URL", defaultRapURL), "/")
	token := os.Getenv("RAP_TOKEN")
	journal, err := os.OpenFile(env("AGENT_JOURNAL", "agent-journal.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return fmt.Errorf("open agent journal: %w", err)
	}
	defer func() {
		if err := journal.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close agent journal: %w", err))
		}
	}()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	callbacks := make(chan callback, 16)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /callback", func(writer http.ResponseWriter, request *http.Request) {
		defer request.Body.Close()
		body, err := io.ReadAll(io.LimitReader(request.Body, 4<<20))
		if err != nil {
			http.Error(writer, "cannot read callback", http.StatusBadRequest)
			return
		}
		var message callback
		if err := json.Unmarshal(body, &message); err != nil {
			http.Error(writer, "cannot decode callback", http.StatusBadRequest)
			return
		}
		select {
		case callbacks <- message:
			writer.WriteHeader(http.StatusNoContent)
		default:
			http.Error(writer, "callback queue is full", http.StatusServiceUnavailable)
		}
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		_ = server.Serve(listener)
	}()
	defer func() {
		_ = server.Shutdown(context.Background())
	}()

	rap := &rapClient{
		baseURL:         base,
		token:           token,
		http:            &http.Client{Timeout: 30 * time.Second},
		callbackURL:     fmt.Sprintf("http://127.0.0.1:%d/callback", port),
		callbacks:       callbacks,
		callbackTimeout: 2 * time.Minute,
	}
	runner := newToolRunner(rap, func(event toolEvent) error {
		return appendToolRecord(journal, event)
	})
	defer func() {
		if rap.acknowledged {
			closeThread(base, token, runner.threadID)
		}
	}()
	return runner.run("check_workspace", checkWorkspace)
}

func checkWorkspace(call toolCall) error {
	result, err := call.invoke("openshell_exec", map[string][]string{"command": {"sh", "-c", "printf " + marker}})
	if err != nil {
		return err
	}
	fmt.Printf("result:\n%s\n", result)
	if !strings.Contains(result, marker) || !strings.HasSuffix(result, "\n[exit 0]") {
		return fmt.Errorf("check_workspace did not complete successfully")
	}
	return nil
}

func closeThread(base, token, threadID string) {
	body, err := json.Marshal(map[string]string{"thread_id": threadID})
	if err != nil {
		return
	}
	request, err := http.NewRequest(http.MethodPost, base+"/close_thread", bytes.NewReader(body))
	if err != nil {
		return
	}
	request.Header.Set("content-type", "application/json")
	if token != "" {
		request.Header.Set("authorization", "Bearer "+token)
	}
	response, err := (&http.Client{Timeout: 3 * time.Minute}).Do(request)
	if err != nil {
		fmt.Fprintln(os.Stderr, "close_thread:", err)
		return
	}
	defer response.Body.Close()
	fmt.Printf("close: %s\n", response.Status)
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
