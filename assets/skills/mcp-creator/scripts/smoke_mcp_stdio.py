#!/usr/bin/env python3
"""smoke_mcp_stdio.py — dependency-free MCP stdio handshake client.

Runs the real protocol exchange an NusaShell room would run:
initialize -> notifications/initialized -> tools/list (paginated)
-> tools/call. Every JSON response is printed to stdout; progress and
errors go to stderr. Exit status is nonzero on any protocol error,
malformed JSON, missing tool, timeout, or EOF.

This is a smoke check, not a full MCP validator: it enforces the envelope
and result shapes it consumes, nothing more.

Usage:
    smoke_mcp_stdio.py [--call TOOL] [--args JSON] [--timeout SECONDS]
                       -- COMMAND [ARGS...]

--call/--args are optional as a pair: without them the smoke stops after
tools/list (--args defaults to {}). --args must be a JSON object. The
mcp-creator skill requires --call for acceptance evidence.
"""

import argparse
import json
import math
import queue
import subprocess
import sys
import threading
import time

# Revisions this client accepts from a server. NusaShell's own MCP client
# offers "2024-11-05" (infrastructure/service/mcp/protocol.go) and does not
# gate on the version a server returns; this client is stricter and fails
# on a revision it does not know.
SUPPORTED_REVISIONS = {
    "2024-11-05",
    "2025-03-26",
    "2025-06-18",
    "2025-11-25",
}
DEFAULT_PROTOCOL_VERSION = "2024-11-05"


class SmokeError(Exception):
    pass


def eprint(*args):
    print(*args, file=sys.stderr)


class StdioMCP:
    def __init__(self, cmd, timeout):
        self.timeout = timeout
        self.next_id = 0
        try:
            self.proc = subprocess.Popen(
                cmd,
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=None,  # server diagnostics belong on our stderr
            )
        except OSError as exc:
            raise SmokeError(f"cannot start {cmd[0]!r}: {exc}")
        self.messages = queue.Queue()
        self.reader = threading.Thread(target=self._read_stdout, daemon=True)
        self.reader.start()
        self._closed = False

    def _read_stdout(self):
        try:
            for raw in self.proc.stdout:
                line = raw.strip()
                if not line:
                    continue
                try:
                    msg = json.loads(line)
                except ValueError:
                    self.messages.put(("malformed", line.decode("utf-8", "replace")))
                    continue
                if not isinstance(msg, dict):
                    self.messages.put(("malformed", line.decode("utf-8", "replace")))
                    continue
                self.messages.put(("message", msg))
        except (OSError, ValueError):
            pass
        finally:
            self.messages.put(("eof", None))

    def send(self, payload):
        data = json.dumps(payload, separators=(",", ":")) + "\n"
        try:
            self.proc.stdin.write(data.encode("utf-8"))
            self.proc.stdin.flush()
        except (BrokenPipeError, OSError) as exc:
            raise SmokeError(f"write to server failed: {exc}")
        if "method" in payload and "id" not in payload:
            eprint(f"sent notification {payload['method']}")
            print(json.dumps(payload, indent=2))
        elif "id" in payload:
            eprint(f"sent request id={payload['id']} method={payload.get('method')}")

    def _respond(self, request_id, result=None, error=None):
        payload = {"jsonrpc": "2.0", "id": request_id}
        if error is not None:
            payload["error"] = error
        else:
            payload["result"] = result if result is not None else {}
        try:
            self.proc.stdin.write(
                (json.dumps(payload, separators=(",", ":")) + "\n").encode("utf-8")
            )
            self.proc.stdin.flush()
        except (BrokenPipeError, OSError):
            pass

    def request(self, method, params=None):
        self.next_id += 1
        rid = self.next_id
        payload = {"jsonrpc": "2.0", "id": rid, "method": method}
        if params is not None:
            payload["params"] = params
        self.send(payload)
        return self._wait(rid, method)

    def _wait(self, rid, method):
        # One absolute deadline per response: inbound notifications and
        # server requests do not extend it.
        deadline = time.monotonic() + self.timeout
        while True:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise SmokeError(
                    f"timeout after {self.timeout}s waiting for {method} response"
                )
            try:
                kind, msg = self.messages.get(timeout=remaining)
            except queue.Empty:
                raise SmokeError(
                    f"timeout after {self.timeout}s waiting for {method} response"
                )
            if kind == "eof":
                raise SmokeError(f"server closed stdout while waiting for {method}")
            if kind == "malformed":
                raise SmokeError(f"malformed JSON-RPC line from server: {msg!r}")
            if msg.get("jsonrpc") != "2.0":
                raise SmokeError(
                    f"bad envelope from server (jsonrpc={msg.get('jsonrpc')!r})"
                )
            # Inbound server->client traffic while we wait.
            if msg.get("id") is not None and "method" in msg:
                if msg["method"] == "ping":
                    self._respond(msg["id"], {})
                    eprint("answered server ping")
                else:
                    self._respond(
                        msg["id"],
                        error={
                            "code": -32601,
                            "message": f"unsupported method {msg['method']!r}",
                        },
                    )
                    eprint(f"rejected server request {msg['method']}")
                continue
            if "method" in msg and "id" not in msg:
                eprint(f"server notification: {msg['method']}")
                continue
            # A response: it must answer our request id.
            if msg.get("id") != rid:
                eprint(f"ignoring response for unexpected id {msg.get('id')}")
                continue
            if "error" in msg and msg["error"] is not None:
                raise SmokeError(f"{method} returned error: {json.dumps(msg['error'])}")
            result = msg.get("result")
            if not isinstance(result, dict):
                raise SmokeError(
                    f"{method} returned non-object result: {result!r}"
                )
            print(json.dumps(msg, indent=2))
            return result

    def close(self):
        if self._closed:
            return
        self._closed = True
        try:
            if self.proc.stdin:
                self.proc.stdin.close()
        except OSError:
            pass
        try:
            self.proc.wait(timeout=2)
        except subprocess.TimeoutExpired:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=2)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()


def main(argv=None):
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument("--call", help="tool name to call after tools/list")
    parser.add_argument("--args", default="{}", help="JSON object of tool arguments")
    parser.add_argument(
        "--timeout",
        type=float,
        default=15.0,
        help="per-response timeout in seconds (must be positive and finite)",
    )
    parser.add_argument("command", nargs=argparse.REMAINDER, help="-- COMMAND [ARGS...]")
    ns = parser.parse_args(argv)

    if not math.isfinite(ns.timeout) or ns.timeout <= 0:
        parser.error("--timeout must be a positive finite number")

    cmd = ns.command
    if cmd and cmd[0] == "--":
        cmd = cmd[1:]
    if not cmd:
        parser.error("missing server command after --")
    if ns.call is None and ns.args != "{}":
        parser.error("--args requires --call")
    try:
        arguments = json.loads(ns.args)
    except ValueError as exc:
        parser.error(f"--args is not valid JSON: {exc}")
    if not isinstance(arguments, dict):
        parser.error("--args must be a JSON object")

    try:
        client = StdioMCP(cmd, ns.timeout)
    except SmokeError as exc:
        eprint(f"smoke failed: {exc}")
        return 1
    try:
        result = client.request(
            "initialize",
            {
                "protocolVersion": DEFAULT_PROTOCOL_VERSION,
                "capabilities": {},
                "clientInfo": {"name": "smoke_mcp_stdio", "version": "1"},
            },
        )
        negotiated = result.get("protocolVersion")
        if negotiated not in SUPPORTED_REVISIONS:
            raise SmokeError(
                f"server negotiated unsupported protocol version {negotiated!r} "
                f"(supported: {', '.join(sorted(SUPPORTED_REVISIONS))})"
            )
        if negotiated != DEFAULT_PROTOCOL_VERSION:
            eprint(f"server negotiated {negotiated}")

        client.send({"jsonrpc": "2.0", "method": "notifications/initialized"})

        tools = []
        cursor = None
        seen_cursors = set()
        while True:
            params = {} if cursor is None else {"cursor": cursor}
            page = client.request("tools/list", params)
            batch = page.get("tools")
            if not isinstance(batch, list):
                raise SmokeError("tools/list result has no tools array")
            tools.extend(batch)
            cursor = page.get("nextCursor")
            if cursor is None:
                break
            if not isinstance(cursor, str):
                raise SmokeError(f"tools/list nextCursor is not a string: {cursor!r}")
            if cursor in seen_cursors:
                raise SmokeError(f"tools/list repeated cursor {cursor!r}")
            seen_cursors.add(cursor)

        if ns.call is not None:
            names = [t.get("name") for t in tools if isinstance(t, dict)]
            if ns.call not in names:
                raise SmokeError(
                    f"tool {ns.call!r} not in tools/list "
                    f"(available: {', '.join(map(str, names)) or 'none'})"
                )
            call_result = client.request(
                "tools/call",
                {"name": ns.call, "arguments": arguments},
            )
            # A CallToolResult must carry a content array; anything else —
            # including a bare {} — is not a tool answer.
            if not isinstance(call_result.get("content"), list):
                raise SmokeError("tools/call result has no content array")
            # A tools/call result with isError=true is an application-level
            # failure the caller must see as a failed smoke.
            if call_result.get("isError"):
                raise SmokeError(f"tools/call {ns.call!r} returned isError=true")
        return 0
    except SmokeError as exc:
        eprint(f"smoke failed: {exc}")
        return 1
    finally:
        client.close()


if __name__ == "__main__":
    sys.exit(main())
