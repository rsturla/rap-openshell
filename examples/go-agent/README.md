# Go agent loop against the Rust RAP server

This example keeps the OpenShell lifecycle in Rust and writes the agent loop in
Go. The Go process calls the RAP endpoints over HTTP/JSON and serves the
callback URL. It never touches OpenShell and needs no Go OpenShell SDK.

Use this shape when the agent loop is written in Go but the team wants the
tested lease, idle, restart, and journal behavior from `openshell-session`.

## Run it

Terminal 1, start the Rust tool server:

```shell
cargo run --features cli --bin rap-openshell -- serve \
  --gateway demo --base-url http://127.0.0.1:3001 \
  --journal ./examples/go-agent/rap-journal.jsonl
```

Terminal 2, run the Go client:

```shell
cd examples/go-agent
go run .
```

Expected output:

```text
ack: 200 OK
event final=false: go-agent-ok
event final=true: [exit 0]
result:
go-agent-ok
[exit 0]
close: 200 OK
```

## Configuration

| Variable | Default | Purpose |
|---|---|---|
| `RAP_URL` | `http://127.0.0.1:3001` | Rust server base URL |
| `RAP_TOKEN` | empty | Bearer token when the server runs with `--bearer-token` |
| `AGENT_JOURNAL` | `agent-journal.jsonl` | Path to the agent's append-only JSON Lines file |

The example uses `openshell_exec` with the gateway default image, so it needs no
provider or custom image. Start the server with `--provider` and `--image` to
exercise the network example instead.

## Trace a tool call across the two journals

The dispatcher runs `check_workspace` by name. The tool calls
`call.invoke` with a RAP operation and its arguments, then checks the result.
The dispatcher and RAP client record the
lifecycle automatically:

| Event | What it records |
|---|---|
| `tool_started` | Tool name, thread ID, and agent invocation ID, before the tool runs |
| `rap_dispatch` | Intended RAP operation and its invocation ID, before the HTTP request |
| `rap_acknowledged` | The client received HTTP 200 from the RAP server |
| `rap_result_received` | The client received a final result matching the thread and invocation IDs |
| `rap_error` | The RAP call ended without a matching result |
| `tool_finished` | The outcome seen by the agent, including tools that never call RAP |

A successful sandbox call produces the first four events and
`tool_finished`. An explicit rejection records a failure. A transport error,
server error, or callback timeout records an unknown outcome because the
server could already be processing the call. Receiving a RAP result only
confirms receipt. The tool interprets whether that result means success.

Records also carry UTC timestamps. To find the corresponding server events, run
this from `examples/go-agent` after a successful call:

```sh
rap_id=$(jq -r 'select(.kind == "rap_dispatch") | .rap_invocation_id' agent-journal.jsonl | tail -n 1)
jq -c --arg id "$rap_id" 'select(.id == $id)' rap-journal.jsonl
```

The Go file stores tool names, IDs, and outcomes. The server file holds the
sandbox operation's arguments and result. The Go example syncs each event
before proceeding. A journal write failure before dispatch prevents the
request. The example assumes one writer and sequential tool calls per agent
journal file. Agent recovery, repair after an interrupted write, and retention are outside
the scope of the example. The Rust server handles recovery for the sandbox call.

## Go OpenShell SDK

The Go SDK can create sandboxes itself:

```go
client, _ := v1.NewClient(v1.Config{Address: gateway, Auth: v1.StaticToken(token)})
sandbox, _ := client.Sandboxes().Create(ctx, "default", name, &v1.SandboxSpec{
    Template: &v1.SandboxTemplate{Image: "curlimages/curl:8.10.1"},
})
```

That path replaces `openshell-session`: it must also implement generations,
adoption by label, idle stop, start on demand, journaling, and cancellation.
This example avoids that duplication.
