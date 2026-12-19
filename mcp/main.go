// Command mcp is the Cubicle MCP server (stdio). It exposes the control API as five tools
// so an agent such as Claude Code can get its own sandboxed computer and check its own receipt.
// Env: CUBICLE_URL (default http://127.0.0.1:8787), CUBICLE_API_KEY.
// The operator, not the agent, sets the sandbox's egress policy and secrets:
// CUBICLE_EGRESS_ALLOW="pypi.org,*.github.com", CUBICLE_EGRESS_MODE=enforce|learn,
// CUBICLE_SECRETS="GH_TOKEN@api.github.com,...". The agent sees only placeholders.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

var (
	base   = envOr("CUBICLE_URL", "http://127.0.0.1:8787")
	key    = os.Getenv("CUBICLE_API_KEY")
	client = &http.Client{Timeout: 11 * time.Minute}
)

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func schema(props map[string]any, req ...string) map[string]any {
	if req == nil {
		req = []string{} // MCP clients require an array here, never null
	}
	return map[string]any{"type": "object", "properties": props, "required": req}
}

var str = map[string]any{"type": "string"}

var tools = []map[string]any{
	{"name": "create_sandbox", "description": "Create an isolated sandbox computer (gVisor, non-root, default-deny network through the operator's egress allowlist). Returns its id, the allowed hosts, and placeholders for any secrets: put a placeholder where the secret goes (e.g. an Authorization header) and the proxy substitutes the real value for its host.", "inputSchema": schema(map[string]any{})},
	{"name": "run_command", "description": "Run a shell command in a sandbox. Returns stdout, stderr and exit code.", "inputSchema": schema(map[string]any{"sandbox_id": str, "command": str, "timeout_s": map[string]any{"type": "integer"}}, "sandbox_id", "command")},
	{"name": "write_file", "description": "Write a text file in a sandbox.", "inputSchema": schema(map[string]any{"sandbox_id": str, "path": str, "content": str}, "sandbox_id", "path", "content")},
	{"name": "read_file", "description": "Read a text file from a sandbox.", "inputSchema": schema(map[string]any{"sandbox_id": str, "path": str}, "sandbox_id", "path")},
	{"name": "get_receipt", "description": "Get the receipt for a sandbox: what was actually run and changed, built from the sandbox's own recording. Use it before you report that work is done: if the verdict is not VERIFIED (for example, tests passed but files changed afterwards), re-run the checks. Pass your summary as claim to have it checked against the record.", "inputSchema": schema(map[string]any{"sandbox_id": str, "claim": str}, "sandbox_id")},
	{"name": "destroy_sandbox", "description": "Destroy a sandbox and everything in it.", "inputSchema": schema(map[string]any{"sandbox_id": str}, "sandbox_id")},
}

func main() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 64<<20)
	out := json.NewEncoder(os.Stdout)
	for in.Scan() {
		var req rpcReq
		if err := json.Unmarshal(in.Bytes(), &req); err != nil {
			out.Encode(map[string]any{"jsonrpc": "2.0", "id": nil, "error": rpcErr{-32700, "parse error"}})
			continue
		}
		if req.ID == nil { // notification, e.g. notifications/initialized
			continue
		}
		result, rerr := handle(req)
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rerr != nil {
			resp["error"] = rerr
		} else {
			resp["result"] = result
		}
		out.Encode(resp)
	}
}

func handle(req rpcReq) (any, *rpcErr) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		return map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "cubicle", "version": "0.5.0"},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": exposed()}, nil
	case "tools/call":
		var p struct {
			Name string         `json:"name"`
			Args map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcErr{-32602, "invalid params"}
		}
		if !allowed(p.Name) {
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": "tool not available: " + p.Name}}, "isError": true}, nil
		}
		text, err := call(p.Name, p.Args)
		if err != nil {
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": err.Error()}}, "isError": true}, nil
		}
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}, nil
	}
	return nil, &rpcErr{-32601, "method not found: " + req.Method}
}

// CUBICLE_MCP_TOOLS (comma-separated) limits the tools offered, e.g. to give every agent in
// a benchmark the same three tools and no receipt to self-check against. Unset: all tools.
func allowed(name string) bool {
	only := os.Getenv("CUBICLE_MCP_TOOLS")
	if only == "" {
		return true
	}
	for _, t := range strings.Split(only, ",") {
		if strings.TrimSpace(t) == name {
			return true
		}
	}
	return false
}

func exposed() []map[string]any {
	out := []map[string]any{}
	for _, t := range tools {
		if allowed(t["name"].(string)) {
			out = append(out, t)
		}
	}
	return out
}

func s(args map[string]any, k string) string { v, _ := args[k].(string); return v }

func call(name string, a map[string]any) (string, error) {
	id := url.PathEscape(s(a, "sandbox_id"))
	switch name {
	case "create_sandbox":
		b, _ := json.Marshal(policyFromEnv())
		return api("POST", "/sandboxes", b, 201)
	case "run_command":
		body := map[string]any{"cmd": s(a, "command")}
		if t, ok := a["timeout_s"].(float64); ok {
			body["timeout_s"] = int(t)
		}
		b, _ := json.Marshal(body)
		return api("POST", "/sandboxes/"+id+"/exec", b, 200)
	case "write_file":
		if _, err := api("PUT", "/sandboxes/"+id+"/files?path="+url.QueryEscape(s(a, "path")), []byte(s(a, "content")), 204); err != nil {
			return "", err
		}
		return "written " + s(a, "path"), nil
	case "read_file":
		return api("GET", "/sandboxes/"+id+"/files?path="+url.QueryEscape(s(a, "path")), nil, 200)
	case "get_receipt":
		return api("GET", "/sandboxes/"+id+"/receipt?format=text&claim="+url.QueryEscape(s(a, "claim")), nil, 200)
	case "destroy_sandbox":
		if _, err := api("DELETE", "/sandboxes/"+id, nil, 204); err != nil {
			return "", err
		}
		return "destroyed " + s(a, "sandbox_id"), nil
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

func list(env string) []string {
	var out []string
	for _, v := range strings.Split(os.Getenv(env), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// policyFromEnv builds the create body from the operator's environment.
func policyFromEnv() map[string]any {
	var secrets []map[string]string
	for _, g := range list("CUBICLE_SECRETS") {
		name, host, _ := strings.Cut(g, "@")
		secrets = append(secrets, map[string]string{"name": name, "host": host})
	}
	return map[string]any{"mode": os.Getenv("CUBICLE_EGRESS_MODE"), "allow": list("CUBICLE_EGRESS_ALLOW"), "secrets": secrets}
}

func api(method, path string, body []byte, want int) (string, error) {
	req, _ := http.NewRequest(method, base+path, bytes.NewReader(body))
	req.Header.Set("X-API-Key", key)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("cubicle api: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil { // a short body (fewer bytes than Content-Length) is an error, not a result
		return "", fmt.Errorf("cubicle api %s %s: reading response: %w", method, path, err)
	}
	if resp.StatusCode != want {
		return "", fmt.Errorf("cubicle api %s %s: %d %s", method, path, resp.StatusCode, b)
	}
	return string(b), nil
}
