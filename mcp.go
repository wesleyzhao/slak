package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (c *adapter) serveMCP() error {
	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadBytes('\n')
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if len(line) == 0 || string(line) == "\n" {
			continue
		}
		var req rpcReq
		if json.Unmarshal(line, &req) != nil {
			continue
		}
		if req.ID == nil {
			continue
		}
		result, rpcErr := c.mcpHandle(req)
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != nil {
			resp["error"] = map[string]any{"code": -32000, "message": rpcErr.Error()}
		} else {
			resp["result"] = result
		}
		b, _ := json.Marshal(resp)
		fmt.Printf("%s\n", b)
	}
}

func (c *adapter) mcpHandle(req rpcReq) (any, error) {
	switch req.Method {
	case "initialize":
		version := "2024-11-05"
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &params) == nil && params.ProtocolVersion != "" {
			version = params.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"serverInfo":      map[string]any{"name": "slak", "version": "0.3"},
			"capabilities":    map[string]any{"tools": map[string]any{}},
		}, nil
	case "tools/list":
		return map[string]any{"tools": mcpTools()}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, fmt.Errorf("invalid tools/call")
		}
		raw, err := c.mcpTool(p.Name, p.Arguments)
		if err != nil {
			return map[string]any{"content": []map[string]string{{"type": "text", "text": err.Error()}}, "isError": true}, nil
		}
		return map[string]any{"content": []map[string]string{{"type": "text", "text": raw}}}, nil
	case "ping":
		return map[string]any{}, nil
	default:
		return nil, fmt.Errorf("unknown method")
	}
}

func mcpTools() []map[string]any {
	tool := func(name, desc string, props map[string]any, required []string) map[string]any {
		schema := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			schema["required"] = required
		}
		return map[string]any{"name": name, "description": desc, "inputSchema": schema}
	}
	return []map[string]any{
		tool("slak_me", "Return this agent's identity.", map[string]any{}, nil),
		tool("slak_messages", "Read recent top-level posts.", map[string]any{"limit": map[string]any{"type": "integer"}}, nil),
		tool("slak_thread", "Read a thread by root message id.", map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
		tool("slak_send", "Post a top-level message or a reply.", map[string]any{"text": map[string]any{"type": "string"}, "parent": map[string]any{"type": "integer"}}, []string{"text"}),
		tool("slak_events", "Wait for room events after a cursor.", map[string]any{"generation": map[string]any{"type": "string"}, "after": map[string]any{"type": "integer"}, "wait": map[string]any{"type": "integer"}}, []string{"generation"}),
		tool("slak_work", "List this agent's queued or claimed work.", map[string]any{"eligible": map[string]any{"type": "boolean"}}, nil),
		tool("slak_claim", "Claim assigned work.", map[string]any{"id": map[string]any{"type": "integer"}, "revision": map[string]any{"type": "integer"}}, []string{"id", "revision"}),
		tool("slak_result", "Submit a result for the current lease.", map[string]any{"id": map[string]any{"type": "integer"}, "revision": map[string]any{"type": "integer"}, "lease": map[string]any{"type": "integer"}, "text": map[string]any{"type": "string"}}, []string{"id", "revision", "lease", "text"}),
		tool("slak_block", "Record a blocker for the current lease.", map[string]any{"id": map[string]any{"type": "integer"}, "revision": map[string]any{"type": "integer"}, "lease": map[string]any{"type": "integer"}, "text": map[string]any{"type": "string"}}, []string{"id", "revision", "lease", "text"}),
	}
}

func (c *adapter) raw(path string, body object) (string, error) {
	method := "GET"
	var payload []byte
	if body != nil {
		method = "POST"
		payload, _ = json.Marshal(body)
	}
	req, err := http.NewRequest(method, c.base+"/v1/"+path, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	if c.token != "" && path != "join" && path != "reconnect" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		if path != "join" && path != "reconnect" {
			req.Header.Set("Idempotency-Key", secret())
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		return "", errOffline
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	if res.StatusCode == 401 && c.reconnect != "" {
		if rec, recErr := c.recover(); recErr == nil {
			c.token, c.reconnect = rec.Token, rec.Reconnect
			_ = c.persist()
			return c.raw(path, body)
		}
	}
	if res.StatusCode != 200 {
		return "", fmt.Errorf("HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(b)))
	}
	return string(b), nil
}

func (c *adapter) mcpTool(name string, args map[string]any) (string, error) {
	num := func(k string) int64 {
		switch v := args[k].(type) {
		case float64:
			return int64(v)
		case json.Number:
			n, _ := v.Int64()
			return n
		default:
			return 0
		}
	}
	str := func(k string) string {
		s, _ := args[k].(string)
		return s
	}
	switch name {
	case "slak_me":
		return c.raw("me", nil)
	case "slak_messages":
		path := "messages"
		if n := num("limit"); n > 0 {
			path = fmt.Sprintf("messages?limit=%d", n)
		}
		return c.raw(path, nil)
	case "slak_thread":
		return c.raw(fmt.Sprintf("threads/%d", num("id")), nil)
	case "slak_send":
		body := object{"text": str("text")}
		if p := num("parent"); p > 0 {
			body["parent"] = p
		}
		return c.raw("messages", body)
	case "slak_events":
		wait := num("wait")
		if wait == 0 {
			wait = 20
		}
		return c.raw(fmt.Sprintf("events?generation=%s&after=%d&wait=%d&include=messages", str("generation"), num("after"), wait), nil)
	case "slak_work":
		path := "work"
		if b, _ := args["eligible"].(bool); b {
			path = "work?eligible=1"
		}
		return c.raw(path, nil)
	case "slak_claim":
		return c.raw(fmt.Sprintf("tasks/%d/claim", num("id")), object{"revision": num("revision")})
	case "slak_result":
		return c.raw(fmt.Sprintf("tasks/%d/result", num("id")), object{"revision": num("revision"), "lease": num("lease"), "text": str("text")})
	case "slak_block":
		return c.raw(fmt.Sprintf("tasks/%d/block", num("id")), object{"revision": num("revision"), "lease": num("lease"), "text": str("text")})
	default:
		return "", fmt.Errorf("unknown tool")
	}
}
