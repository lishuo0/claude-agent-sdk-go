package claude

import "fmt"

// ─────────────────────────────────────────────────────────────────────────────
// Tool definition
// ─────────────────────────────────────────────────────────────────────────────

// ToolHandler is the function signature for in-process MCP tool implementations.
// arguments is the decoded JSON input from the CLI.
// The return value must have a "content" key with a []map[string]any value.
type ToolHandler func(arguments map[string]any) (map[string]any, error)

// SdkMcpTool defines a single tool exposed by an SdkMcpServer.
type SdkMcpTool struct {
	Name        string
	Description string
	InputSchema map[string]any // JSON Schema object
	Handler     ToolHandler
}

// NewTool creates an SdkMcpTool.
func NewTool(name, description string, inputSchema map[string]any, handler ToolHandler) *SdkMcpTool {
	return &SdkMcpTool{
		Name:        name,
		Description: description,
		InputSchema: inputSchema,
		Handler:     handler,
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// JSON Schema helpers
// ─────────────────────────────────────────────────────────────────────────────

// ObjectSchema builds a JSON Schema object with the given properties and required fields.
func ObjectSchema(properties map[string]any, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// StringProperty returns a JSON Schema string property with an optional description.
func StringProperty(description string) map[string]any {
	if description != "" {
		return map[string]any{"type": "string", "description": description}
	}
	return map[string]any{"type": "string"}
}

// NumberProperty returns a JSON Schema number property with an optional description.
func NumberProperty(description string) map[string]any {
	if description != "" {
		return map[string]any{"type": "number", "description": description}
	}
	return map[string]any{"type": "number"}
}

// IntegerProperty returns a JSON Schema integer property with an optional description.
func IntegerProperty(description string) map[string]any {
	if description != "" {
		return map[string]any{"type": "integer", "description": description}
	}
	return map[string]any{"type": "integer"}
}

// BoolProperty returns a JSON Schema boolean property with an optional description.
func BoolProperty(description string) map[string]any {
	if description != "" {
		return map[string]any{"type": "boolean", "description": description}
	}
	return map[string]any{"type": "boolean"}
}

// ArrayProperty returns a JSON Schema array property with a given item schema.
func ArrayProperty(items map[string]any, description string) map[string]any {
	s := map[string]any{"type": "array", "items": items}
	if description != "" {
		s["description"] = description
	}
	return s
}

// ─────────────────────────────────────────────────────────────────────────────
// In-process MCP server
// ─────────────────────────────────────────────────────────────────────────────

// SdkMcpServer is an in-process MCP server.  The CLI communicates with it via
// the control protocol (mcp_message requests), so no extra subprocess is needed.
type SdkMcpServer struct {
	Name    string
	Version string
	tools   map[string]*SdkMcpTool
}

// CreateSdkMcpServer builds an SdkMcpServer and registers the given tools.
func CreateSdkMcpServer(name, version string, tools []*SdkMcpTool) *SdkMcpServer {
	s := &SdkMcpServer{
		Name:    name,
		Version: version,
		tools:   make(map[string]*SdkMcpTool, len(tools)),
	}
	for _, t := range tools {
		s.tools[t.Name] = t
	}
	return s
}

// HandleMessage processes a single MCP JSONRPC message from the CLI and returns
// the JSONRPC response.
func (s *SdkMcpServer) HandleMessage(message map[string]any) (map[string]any, error) {
	method, _ := message["method"].(string)
	id := message["id"]
	params, _ := message["params"].(map[string]any)

	switch method {
	case "initialize":
		return s.handleInitialize(id), nil
	case "tools/list":
		return s.handleListTools(id), nil
	case "tools/call":
		return s.handleCallTool(id, params)
	case "notifications/initialized":
		return map[string]any{"jsonrpc": "2.0", "result": map[string]any{}}, nil
	default:
		return jsonRPCError(id, -32601, fmt.Sprintf("method '%s' not found", method)), nil
	}
}

func (s *SdkMcpServer) handleInitialize(id any) map[string]any {
	return jsonRPCSuccess(id, map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo": map[string]any{
			"name":    s.Name,
			"version": s.Version,
		},
	})
}

func (s *SdkMcpServer) handleListTools(id any) map[string]any {
	tools := make([]map[string]any, 0, len(s.tools))
	for _, t := range s.tools {
		schema := t.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tools = append(tools, map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": schema,
		})
	}
	return jsonRPCSuccess(id, map[string]any{"tools": tools})
}

func (s *SdkMcpServer) handleCallTool(id any, params map[string]any) (map[string]any, error) {
	if params == nil {
		return jsonRPCError(id, -32602, "missing params"), nil
	}
	name, _ := params["name"].(string)
	arguments, _ := params["arguments"].(map[string]any)
	if arguments == nil {
		arguments = map[string]any{}
	}

	tool, ok := s.tools[name]
	if !ok {
		return jsonRPCError(id, -32601, fmt.Sprintf("tool '%s' not found", name)), nil
	}

	result, err := tool.Handler(arguments)
	if err != nil {
		return jsonRPCError(id, -32603, err.Error()), nil
	}

	// Normalise content array to MCP wire format
	content := normaliseMcpContent(result)
	isError, _ := result["is_error"].(bool)

	resp := map[string]any{"content": content}
	if isError {
		resp["isError"] = true
	}
	return jsonRPCSuccess(id, resp), nil
}

// normaliseMcpContent converts the handler's "content" value to the MCP wire format.
// It accepts:
//   - []map[string]any  — returned directly
//   - []any             — each map[string]any element is kept; strings are wrapped as text blocks
//   - string            — wrapped as a single text/plain block
func normaliseMcpContent(result map[string]any) []map[string]any {
	switch c := result["content"].(type) {
	case []map[string]any:
		return c
	case string:
		return []map[string]any{{"type": "text", "text": c}}
	case []any:
		out := make([]map[string]any, 0, len(c))
		for _, item := range c {
			switch v := item.(type) {
			case map[string]any:
				out = append(out, v)
			case string:
				out = append(out, map[string]any{"type": "text", "text": v})
			}
		}
		return out
	default:
		return []map[string]any{}
	}
}

// ─── JSONRPC helpers ──────────────────────────────────────────────────────────

func jsonRPCSuccess(id any, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}

func jsonRPCError(id any, code int, message string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": message},
	}
}
