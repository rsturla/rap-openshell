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
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/rsturla/rap-openshell/sdk/go/agent"
	"github.com/rsturla/rap-openshell/sdk/go/rap"
)

const (
	defaultRapURL = "http://127.0.0.1:3001"
	marker        = "go-agent-ok"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() (runErr error) {
	base := strings.TrimRight(env("RAP_URL", defaultRapURL), "/")
	token := os.Getenv("RAP_TOKEN")
	journal, err := agent.OpenJournal(env("AGENT_JOURNAL", "agent-journal.jsonl"))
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
	client, err := rap.NewClient(rap.Config{
		Endpoint:    base + "/invoke",
		CallbackURL: "http://" + listener.Addr().String() + "/callback",
		BearerToken: token,
		OnSubscription: func(event rap.Callback) {
			fmt.Printf("event final=%t: %s\n", event.Final, event.Text)
		},
	})
	if err != nil {
		_ = listener.Close()
		return err
	}

	mux := http.NewServeMux()
	mux.Handle("/callback", client)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		_ = server.Serve(listener)
	}()
	defer func() {
		_ = server.Close()
	}()

	dispatcher := agent.NewDispatcher(client, journal.Observe)
	threadID := "go-thread-" + rand.Text()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := dispatcher.Run(ctx, threadID, "check_workspace", checkWorkspace); err != nil {
		return err
	}
	closeThread(base, token, threadID)
	return nil
}

func checkWorkspace(ctx context.Context, call agent.Call) error {
	result, err := call.Invoke(ctx, "openshell_exec", map[string][]string{"command": {"sh", "-c", "printf " + marker}})
	if err != nil {
		return err
	}
	fmt.Printf("result:\n%s\n", result.Text)
	if !strings.Contains(result.Text, marker) || !strings.HasSuffix(result.Text, "\n[exit 0]") {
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
