# Go SDK for RAP tools and agent journaling

The Go SDK has two packages:

- `sdk/go/agent` runs local and RAP-backed tools through one dispatcher. It
  records their lifecycle using an observer you configure once for the agent.
- `sdk/go/rap` sends invocations over HTTP and routes incoming callbacks to the
  matching call. Use it directly if your runtime already handles auditing.

These packages use the Go standard library and require Go 1.25 or later. The
[OpenShell Go SDK](https://github.com/ai-openshell/sdk-go) covers direct gateway
operations such as creating and managing sandboxes.

## Set up the dispatcher

Install the packages at the project version you want to use:

```sh
go get github.com/rsturla/rap-openshell/sdk/go/agent@main
```

Import `github.com/rsturla/rap-openshell/sdk/go/agent` and
`github.com/rsturla/rap-openshell/sdk/go/rap`. At application startup, open a
journal and mount the RAP client on your callback server:

```go
journal, err := agent.OpenJournal("agent-journal.jsonl")
if err != nil {
    return err
}
defer journal.Close()

client, err := rap.NewClient(rap.Config{
    Endpoint:    "https://tools.example.com/invoke",
    CallbackURL: "https://agent.example.com/callback",
    BearerToken: os.Getenv("RAP_TOKEN"),
})
if err != nil {
    return err
}
mux.Handle("/callback", client)
dispatcher := agent.NewDispatcher(client, journal.Observe)
```

Start serving callbacks before dispatching tools. Use the endpoint advertised
by the RAP server, and ensure the tool server can reach the callback URL over
HTTPS or pod loopback. The callback handler checks invocation and thread IDs.
Mount it on a trusted listener or apply authentication at ingress.

When the agent selects a tool, call `dispatcher.Run` with the runtime's thread
ID, the selected tool's name, and its handler. Pass a context with a deadline to
bound the wait for a result:

```go
ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
defer cancel()

if err := dispatcher.Run(ctx, threadID, "read_notes", func(ctx context.Context, call agent.Call) error {
    result, err := call.Invoke(ctx, "openshell_read", map[string]string{"path": "notes.txt"})
    if err != nil {
        return err
    }
    // Interpret the response according to the selected tool's result format.
    fmt.Println(result.Text)
    return nil
}); err != nil {
    return err
}
```

A local tool uses the same handler signature and runs through the same
dispatcher. It can ignore `agent.Call`. Agent runtimes with an existing
storage or tracing backend can pass their own `agent.Observer` in place of
`journal.Observe`.

## What the journal records

Every tool routed through the dispatcher gets `tool_started` and
`tool_finished` events. RAP calls also record dispatch intent,
acknowledgement, and the matching final result or a transport error. Events
share the agent tool invocation ID and thread ID. RAP events add the child
invocation ID, which matches the `id` in the server journal.

An observer error before a tool or RAP request starts prevents that call.
A lost connection, server error, or callback timeout can leave the sandbox
outcome unknown. Check for `rap.ErrOutcomeUnknown` with `errors.Is` before
deciding what to do next. A received RAP result can itself describe a failed
tool operation.

The JSONL observer syncs each event before returning. It stores metadata and
outcomes, while the server journal holds the sandbox request and result.
The observer assumes one open journal per file. The SDK holds pending
callbacks in memory, and the file provides an audit trail without replay,
crash repair, or rotation. The application owns conversation persistence
and recovery.

The [Go agent example](../examples/go-agent/README.md) runs against an
OpenShell gateway and shows how to join the two journals.

## Verify SDK changes

Run the SDK tests from the repository root and build the example from its
own module:

```sh
go test -race ./...
go vet ./...
go -C examples/go-agent vet ./...
go -C examples/go-agent build .
```
