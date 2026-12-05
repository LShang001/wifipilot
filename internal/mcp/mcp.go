// Package mcp serves the Model Context Protocol over stdio. It never opens a
// socket: an agent starts the process and speaks JSON-RPC on its standard
// streams, so nothing on the machine is exposed to the network.
package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

// ProtocolVersion is the MCP revision this server speaks.
const ProtocolVersion = "2024-11-05"

// Tool is one callable tool.
type Tool struct {
	Name        string
	Description string
	// Schema is the JSON Schema of the arguments object. A nil schema means
	// "no arguments".
	Schema  map[string]any
	Handler func(args map[string]any) (string, error)
	// Write marks a tool that changes the network or the system. Such tools
	// stay hidden unless the server was started with writes allowed.
	Write bool
}

// Server answers MCP requests.
type Server struct {
	name       string
	version    string
	allowWrite bool
	tools      map[string]Tool
}

// New creates a server. allowWrite exposes the tools marked Write.
func New(name, version string, allowWrite bool) *Server {
	return &Server{name: name, version: version, allowWrite: allowWrite, tools: map[string]Tool{}}
}

// Add registers a tool.
func (s *Server) Add(t Tool) { s.tools[t.Name] = t }

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve reads newline delimited JSON-RPC messages until the input ends.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		// A client that starts the stream with a UTF-8 byte order mark, which
		// some Windows shells do, would otherwise fail the first parse.
		line = bytes.TrimPrefix(line, []byte{0xEF, 0xBB, 0xBF})
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			if err := enc.Encode(response{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}}); err != nil {
				return err
			}
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			// A notification: it is acknowledged by doing nothing.
			continue
		}
		resp := s.handle(req)
		resp.JSONRPC = "2.0"
		resp.ID = req.ID
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) handle(req request) response {
	switch req.Method {
	case "initialize":
		return response{Result: map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": s.name, "version": s.version},
		}}
	case "ping":
		return response{Result: map[string]any{}}
	case "tools/list":
		return response{Result: map[string]any{"tools": s.list()}}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return response{Error: &rpcError{Code: -32602, Message: "invalid params"}}
		}
		t, ok := s.tools[p.Name]
		if !ok || (t.Write && !s.allowWrite) {
			return response{Result: toolResult(fmt.Sprintf("unknown tool %q", p.Name), true)}
		}
		text, err := t.Handler(p.Arguments)
		if err != nil {
			return response{Result: toolResult(text+"\n"+err.Error(), true)}
		}
		return response{Result: toolResult(text, false)}
	default:
		return response{Error: &rpcError{Code: -32601, Message: "method not found: " + req.Method}}
	}
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"isError": isError,
	}
}

func (s *Server) list() []any {
	names := make([]string, 0, len(s.tools))
	for n, t := range s.tools {
		if t.Write && !s.allowWrite {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]any, 0, len(names))
	for _, n := range names {
		t := s.tools[n]
		schema := t.Schema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": schema,
		})
	}
	return out
}

// String returns a string argument, or "" when it is missing.
func String(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return v
}

// Bool returns a boolean argument, or false when it is missing.
func Bool(args map[string]any, key string) bool {
	v, _ := args[key].(bool)
	return v
}

// Object builds a JSON Schema object with the given properties.
func Object(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

// Prop describes one JSON Schema property.
func Prop(typ, description string) map[string]any {
	return map[string]any{"type": typ, "description": description}
}
