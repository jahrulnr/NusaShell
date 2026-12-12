# Language recipes for MCP servers

Every recipe builds a stdio server speaking newline-delimited JSON-RPC 2.0.
NusaShell's own MCP client offers protocol revision `2024-11-05` on
`initialize` and does not gate on the revision a server returns
(`infrastructure/service/mcp/client.go`). The bundled smoke client is
stricter: it offers `2024-11-05` and fails on a negotiated revision outside
`2024-11-05`, `2025-03-26`, `2025-06-18`, `2025-11-25`. SDK-based servers
may answer a different revision from that set when the client offers one —
check the smoke output rather than assuming.

Each recipe ends with the same two commands: run the server under the smoke
client, then register it. Always use the absolute interpreter or executable
the runtime probe verified — never a bare `python3`/`node`/`go` from an
untrusted PATH, and never the managed `python3` launcher unless the probe
showed a usable cached interpreter behind it (its first provisioning run
downloads CPython and needs the owner's approval).

```sh
SKILL=<absolute path of the mcp-creator skill directory>
SMOKE="$SKILL/scripts/smoke_mcp_stdio.py"
PY=<absolute path of the verified python3 interpreter>
```

Installing anything in this file — SDK, toolchain, `npm install`, `go get`,
`pip install` — requires the owner's explicit consent first (see SKILL.md
step 3). Check what is already installed before asking; an available
interpreter or SDK needs no consent, a missing one does.

## Contents

- [Python, standard library only](#python-standard-library-only)
- [Python, mcp SDK 1.x (FastMCP)](#python-mcp-sdk-1x-fastmcp)
- [Node.js ≥ 18, ESM](#nodejs--18-esm)
- [Go, official SDK](#go-official-sdk)
- [Documentation](#documentation)

## Python, standard library only

No install, no dependencies — use this when a verified `python3` answers
and the server is small. It is also the reference for what the smoke client
expects on the wire: `initialize`, `notifications/initialized`, `ping`,
`tools/list`, `tools/call`.

`~/.agents/mcp/add/server.py`:

```python
#!/usr/bin/env python3
"""add — a dependency-free MCP stdio server (protocol 2024-11-05)."""
import json
import sys

PROTOCOL_VERSION = "2024-11-05"
SERVER_INFO = {"name": "add", "version": "1.0.0"}

TOOLS = [{
    "name": "add",
    "description": "Add two integers.",
    "inputSchema": {
        "type": "object",
        "properties": {
            "a": {"type": "integer"},
            "b": {"type": "integer"},
        },
        "required": ["a", "b"],
        "additionalProperties": False,
    },
}]

initialized = False


def send(msg):
    sys.stdout.write(json.dumps(msg) + "\n")
    sys.stdout.flush()


def reply(rid, result):
    send({"jsonrpc": "2.0", "id": rid, "result": result})


def fail(rid, code, message):
    send({"jsonrpc": "2.0", "id": rid,
          "error": {"code": code, "message": message}})


def tool_result(text, is_error=False):
    return {"content": [{"type": "text", "text": text}], "isError": is_error}


def handle(msg):
    global initialized
    if not isinstance(msg, dict):
        fail(None, -32600, "invalid request")
        return
    rid = msg.get("id")
    method = msg.get("method")
    if method is None:
        return  # a response to a request we never sent; ignore it
    if rid is None:
        if method == "notifications/initialized":
            initialized = True
        return
    if method == "initialize":
        reply(rid, {
            "protocolVersion": PROTOCOL_VERSION,
            "capabilities": {"tools": {}},
            "serverInfo": SERVER_INFO,
        })
    elif method == "ping":
        reply(rid, {})
    elif method in ("tools/list", "tools/call"):
        if not initialized:
            fail(rid, -32002, "server not initialized")
            return
        if method == "tools/list":
            reply(rid, {"tools": TOOLS})
            return
        params = msg.get("params")
        if not isinstance(params, dict):
            fail(rid, -32602, "params must be an object")
            return
        if params.get("name") != "add":
            fail(rid, -32602, "unknown tool %r" % params.get("name"))
            return
        args = params.get("arguments")
        if args is None:
            args = {}
        if not isinstance(args, dict):
            fail(rid, -32602, "arguments must be an object")
            return
        if set(args) - {"a", "b"}:
            fail(rid, -32602,
                 "unknown argument(s): %s" % ", ".join(sorted(set(args) - {"a", "b"})))
            return
        a, b = args.get("a"), args.get("b")
        # bool subclasses int in Python — reject it explicitly.
        if (isinstance(a, bool) or isinstance(b, bool)
                or not isinstance(a, int) or not isinstance(b, int)):
            reply(rid, tool_result("a and b must be integers", True))
            return
        reply(rid, tool_result(str(a + b)))
    else:
        fail(rid, -32601, "method not found: %s" % method)


for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    try:
        msg = json.loads(line)
    except ValueError:
        send({"jsonrpc": "2.0", "id": None,
              "error": {"code": -32700, "message": "parse error"}})
        continue
    handle(msg)
```

`~/.agents/mcp/add/requirements.txt` — keep it as documentation that there
are no dependencies:

```text
# no third-party dependencies — standard library only
```

`README.md` must carry the exact registration line, state that the server
runs with the owner's privileges and which of its tools can write, shell
out, or reach the network (the contact guard treats every external MCP
tool as sensitive), and use the verified absolute interpreter — a host
`python3`, or the cached managed interpreter under
`$NUSASHELL_RUNTIME_DIR` when that is what the probe verified:

```sh
nusashell mcp add --name add --transport stdio \
  --command /absolute/path/to/python3 --arg /home/you/.agents/mcp/add/server.py
```

Launch through the managed `python3` launcher only when the probe showed a
usable cached interpreter behind it — the first provisioning run downloads
CPython, which needs the owner's approval.

Smoke it (the smoke client itself also runs on `$PY`, the verified
interpreter — not a bare `python3`):

```sh
"$PY" "$SMOKE" --call add --args '{"a": 2, "b": 3}' -- \
  "$PY" /home/you/.agents/mcp/add/server.py
```

A correct run prints the `initialize` result, the `tools/list` page, and a
`tools/call` result whose text content is `5`. A bad call proves the error
path exits nonzero:

```sh
"$PY" "$SMOKE" --call add --args '{"a": true, "b": 3}' -- \
  "$PY" /home/you/.agents/mcp/add/server.py   # exit 1
```

## Python, mcp SDK 1.x (FastMCP)

When the owner accepts one install, the `mcp` SDK's FastMCP removes the
hand-rolled protocol code. **Pin the 1.x line** — `mcp` 2.x renamed the API
(`MCPServer` instead of `FastMCP`), so `mcp>=1,<2` is required for this
recipe.

First check whether the SDK is already importable on the verified
interpreter — no consent needed when it is:

```sh
"$PY" -c "import importlib.metadata; print(importlib.metadata.version('mcp'))"
```

`~/.agents/mcp/add/server.py`:

```python
#!/usr/bin/env python3
"""add — MCP stdio server via the mcp SDK (FastMCP, 1.x)."""
from mcp.server.fastmcp import FastMCP

mcp = FastMCP("add")


@mcp.tool()
def add(a: int, b: int) -> int:
    """Add two integers."""
    return a + b


if __name__ == "__main__":
    mcp.run()  # stdio transport is the default
```

`~/.agents/mcp/add/requirements.txt`:

```text
mcp>=1.12,<2
```

Install — **ask the owner first**; this pulls the SDK and its dependencies
(httpx, pydantic, anyio, …) from PyPI. Prefer a venv inside the server
directory so the install stays private to it:

```sh
cd /home/you/.agents/mcp/add
"$PY" -m venv .venv                                # creates .venv — no download
.venv/bin/pip install -r requirements.txt         # downloads from PyPI
```

If `"$PY" -m pip --version` already works on the verified interpreter, a
`--user` install (`"$PY" -m pip install --user -r requirements.txt`) is
the lighter alternative — still an install, still needs consent.

One concrete way to ask (provider room: `ask_owner`; ACP: its own
permission prompt). Show the commands and what they pull in, then ask:

> Node is installed but the MCP SDK is not. May I run
> `cd ~/.agents/mcp/add && npm install` (downloads
> `@modelcontextprotocol/sdk@^1.32.2`, `zod`, and their dependency tree
> from npm into `node_modules/`)? If not, I'll fall back to the
> zero-dependency Python stdlib server, which needs no install.

A refusal falls back to the best already-available language when one is
acceptable; if the requested preference was optional, relax it explicitly.
If nothing acceptable remains, stop with the written plan.

Run and smoke with the venv interpreter (absolute path):

```sh
"$PY" "$SMOKE" --call add --args '{"a": 2, "b": 3}' -- \
  /home/you/.agents/mcp/add/.venv/bin/python /home/you/.agents/mcp/add/server.py
```

README's add line uses the same `.venv/bin/python` as `--command`.

## Node.js ≥ 18, ESM

For an owner whose environment is already JavaScript. Requires Node ≥ 18
(the SDK's engine floor). Check the SDK is absent or present before asking
for anything — run inside the server directory so `require.resolve` sees
that `node_modules`:

```sh
cd /home/you/.agents/mcp/add
node -e "console.log(require.resolve('@modelcontextprotocol/sdk'))"   # absent → exit 1
```

`~/.agents/mcp/add/package.json`:

```json
{
  "name": "add",
  "private": true,
  "type": "module",
  "dependencies": {
    "@modelcontextprotocol/sdk": "^1.32.2",
    "zod": "^3.25.0"
  }
}
```

`~/.agents/mcp/add/server.js`:

```js
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { z } from "zod";

const server = new McpServer({ name: "add", version: "1.0.0" });

server.registerTool(
  "add",
  {
    description: "Add two integers.",
    inputSchema: { a: z.number().int(), b: z.number().int() },
  },
  async ({ a, b }) => ({
    content: [{ type: "text", text: String(a + b) }],
  }),
);

await server.connect(new StdioServerTransport());
```

Install — **ask the owner first**; pulls the SDK and its dependency tree
(hono, express, jose, …) from npm:

```sh
cd /home/you/.agents/mcp/add
npm install
```

Run and smoke (the SDK resolves `node_modules` relative to `server.js`, so
the working directory does not matter; use the absolute `node` the probe
reported):

```sh
"$PY" "$SMOKE" --call add --args '{"a": 2, "b": 3}' -- \
  /absolute/path/to/node /home/you/.agents/mcp/add/server.js
```

README's add line: `--command /absolute/path/to/node --arg
/home/you/.agents/mcp/add/server.js`.

## Go, official SDK

When the server should be one static binary with no runtime dependency.
Uses `github.com/modelcontextprotocol/go-sdk` — `mcp.AddTool` registers a
typed tool; `CGO_ENABLED=0` keeps the binary portable. The SDK's `go.mod`
requires Go ≥ 1.25.

First check whether the module is already in the local module cache — the
offline build below downloads nothing:

```sh
cd /home/you/.agents/mcp/add
GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off go list -m github.com/modelcontextprotocol/go-sdk
```

`~/.agents/mcp/add/go.mod` (after `go mod init add`):

```text
module add

go 1.25

require github.com/modelcontextprotocol/go-sdk v1.9.1
```

`~/.agents/mcp/add/main.go`:

```go
package main

import (
	"context"
	"log"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type AddInput struct {
	A int `json:"a" jsonschema:"first integer"`
	B int `json:"b" jsonschema:"second integer"`
}

type AddOutput struct {
	Sum int `json:"sum" jsonschema:"the sum of a and b"`
}

func Add(ctx context.Context, req *mcp.CallToolRequest, in AddInput) (*mcp.CallToolResult, AddOutput, error) {
	return nil, AddOutput{Sum: in.A + in.B}, nil
}

func main() {
	server := mcp.NewServer(&mcp.Implementation{Name: "add", Version: "1.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "add", Description: "Add two integers."}, Add)
	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}
```

These Go snippets were written against the published `go-sdk` v1.9.1 API
docs but not compiled in this skill's verification — treat the first
`go build` as the check, and fix compile errors against
`pkg.go.dev/github.com/modelcontextprotocol/go-sdk/mcp` if the SDK moved.

Setup and build — the module fetch needs the owner's consent; the offline
path does not:

```sh
cd /home/you/.agents/mcp/add
go mod init add                                   # only if go.mod does not exist yet
go get github.com/modelcontextprotocol/go-sdk@v1.9.1   # downloads from proxy.golang.org — ask first
CGO_ENABLED=0 go build -o add .
```

When the module cache already has everything, build without any download:

```sh
GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go build -o add .
```

The SDK negotiates the newest protocol revision both sides support — with
NusaShell's `2024-11-05` offer it stays on that revision; with a newer
client it may answer `2025-11-25` or later. The smoke client accepts the
revisions it knows and fails on anything else — read its output.

Smoke it:

```sh
"$PY" "$SMOKE" --call add --args '{"a": 2, "b": 3}' -- \
  /home/you/.agents/mcp/add/add
```

README's add line: `--command /home/you/.agents/mcp/add/add` (no `--arg`).

## Documentation

- Protocol lifecycle and revisions:
  <https://modelcontextprotocol.io/specification/2025-11-25/basic/lifecycle>
- TypeScript SDK: <https://ts.sdk.modelcontextprotocol.io/>
- Python SDK: <https://github.com/modelcontextprotocol/python-sdk> —
  docs at <https://py.sdk.modelcontextprotocol.io/> (`mcp` 1.x is the
  FastMCP line; 2.x is a different API)
- Go SDK: <https://github.com/modelcontextprotocol/go-sdk> —
  package docs at <https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk>
