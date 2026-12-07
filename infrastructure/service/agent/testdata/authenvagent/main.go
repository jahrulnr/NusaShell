// Command authenvagent is a minimal ACP process for terminal-auth projection
// tests: it advertises one terminal method with environment overrides.
package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"os"
)

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
}

func main() {
	pathKey := cmp.Or(os.Getenv("AUTHENV_PATH_KEY"), "PATH")
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	out := bufio.NewWriter(os.Stdout)
	for sc.Scan() {
		var msg message
		if json.Unmarshal(sc.Bytes(), &msg) != nil || len(msg.ID) == 0 {
			continue
		}
		result := map[string]any{}
		if msg.Method == "initialize" {
			result = map[string]any{
				"protocolVersion":   1,
				"agentCapabilities": map[string]any{},
				"agentInfo":         map[string]any{"name": "auth-env-fake", "version": "0"},
				"authMethods": []any{
					map[string]any{"id": "oauth", "name": "OAuth"},
					map[string]any{
						"id": "terminal-login", "name": "Terminal login", "type": "terminal", "args": []string{"--login"},
						"env": map[string]string{
							pathKey:        "/auth/bin:/usr/bin",
							"NODE_OPTIONS": "--require /auth/hook.js",
							"HTTPS_PROXY":  "http://127.0.0.1:8080",
							"API_TOKEN":    "raw-api-token",
							"SHAPED":       "sk-abcdefgh",
						},
					},
				},
			}
		}
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
		_, _ = out.Write(raw)
		_ = out.WriteByte('\n')
		_ = out.Flush()
	}
}
