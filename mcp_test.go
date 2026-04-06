package claude

import (
	"errors"
	"fmt"
	"testing"
)

// ─── Schema helpers ────────────────────────────────────────────────────────────

func TestObjectSchema_withRequired(t *testing.T) {
	s := ObjectSchema(
		map[string]any{"name": StringProperty("your name")},
		[]string{"name"},
	)
	if s["type"] != "object" {
		t.Errorf("type: want object, got %v", s["type"])
	}
	req, ok := s["required"].([]string)
	if !ok || len(req) != 1 || req[0] != "name" {
		t.Errorf("required: %v", s["required"])
	}
}

func TestObjectSchema_noRequired(t *testing.T) {
	s := ObjectSchema(map[string]any{"x": NumberProperty("")}, nil)
	if _, has := s["required"]; has {
		t.Error("required key should be absent when none provided")
	}
}

func TestStringProperty_withDescription(t *testing.T) {
	p := StringProperty("a value")
	if p["type"] != "string" {
		t.Errorf("type: %v", p["type"])
	}
	if p["description"] != "a value" {
		t.Errorf("description: %v", p["description"])
	}
}

func TestStringProperty_noDescription(t *testing.T) {
	p := StringProperty("")
	if _, has := p["description"]; has {
		t.Error("description key should be absent when empty")
	}
}

func TestNumberProperty(t *testing.T) {
	if NumberProperty("")["type"] != "number" {
		t.Error("type should be number")
	}
}

func TestIntegerProperty(t *testing.T) {
	if IntegerProperty("")["type"] != "integer" {
		t.Error("type should be integer")
	}
}

func TestBoolProperty(t *testing.T) {
	p := BoolProperty("a flag")
	if p["type"] != "boolean" {
		t.Error("type should be boolean")
	}
	if p["description"] != "a flag" {
		t.Error("description should be set")
	}
}

func TestArrayProperty(t *testing.T) {
	items := StringProperty("item")
	p := ArrayProperty(items, "a list")
	if p["type"] != "array" {
		t.Errorf("type: %v", p["type"])
	}
	if p["description"] != "a list" {
		t.Errorf("description: %v", p["description"])
	}
	if p["items"] == nil {
		t.Error("items should be set")
	}
}

// ─── SdkMcpServer.HandleMessage ────────────────────────────────────────────────

func makeCalcServer() *SdkMcpServer {
	tool := NewTool(
		"add",
		"Adds two numbers",
		ObjectSchema(
			map[string]any{
				"a": NumberProperty("first number"),
				"b": NumberProperty("second number"),
			},
			[]string{"a", "b"},
		),
		func(args map[string]any) (map[string]any, error) {
			a, _ := args["a"].(float64)
			b, _ := args["b"].(float64)
			return map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": fmt.Sprintf("%g", a+b)},
				},
			}, nil
		},
	)
	return CreateSdkMcpServer("calc", "1.0.0", []*SdkMcpTool{tool})
}

func TestHandleMessage_initialize(t *testing.T) {
	s := makeCalcServer()
	resp, err := s.HandleMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("result should be a map, got %T", resp["result"])
	}
	si, ok := result["serverInfo"].(map[string]any)
	if !ok {
		t.Fatal("serverInfo missing")
	}
	if si["name"] != "calc" {
		t.Errorf("serverInfo.name: want calc, got %v", si["name"])
	}
	if si["version"] != "1.0.0" {
		t.Errorf("serverInfo.version: want 1.0.0, got %v", si["version"])
	}
}

func TestHandleMessage_toolsList(t *testing.T) {
	s := makeCalcServer()
	resp, err := s.HandleMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := resp["result"].(map[string]any)
	tools, ok := result["tools"].([]map[string]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("expected 1 tool, got %v", result["tools"])
	}
	if tools[0]["name"] != "add" {
		t.Errorf("tool name: want add, got %v", tools[0]["name"])
	}
}

func TestHandleMessage_toolsCall_success(t *testing.T) {
	s := makeCalcServer()
	resp, err := s.HandleMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "add",
			"arguments": map[string]any{
				"a": float64(3),
				"b": float64(4),
			},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := resp["result"].(map[string]any)
	content, ok := result["content"].([]map[string]any)
	if !ok || len(content) == 0 {
		t.Fatalf("content missing: %v", result)
	}
	if content[0]["text"] != "7" {
		t.Errorf("text: want 7, got %v", content[0]["text"])
	}
}

func TestHandleMessage_toolsCall_toolNotFound(t *testing.T) {
	s := makeCalcServer()
	resp, err := s.HandleMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params":  map[string]any{"name": "nonexistent", "arguments": map[string]any{}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	errObj, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected error object, got %v", resp)
	}
	if errObj["code"] != -32601 {
		t.Errorf("code: want -32601, got %v", errObj["code"])
	}
}

func TestHandleMessage_toolsCall_handlerError(t *testing.T) {
	tool := NewTool("fail", "always fails", nil, func(_ map[string]any) (map[string]any, error) {
		return nil, errors.New("intentional failure")
	})
	s := CreateSdkMcpServer("srv", "1.0", []*SdkMcpTool{tool})
	resp, err := s.HandleMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params":  map[string]any{"name": "fail", "arguments": map[string]any{}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp["error"] == nil {
		t.Errorf("expected JSONRPC error in response, got %v", resp)
	}
}

func TestHandleMessage_toolsCall_missingParams(t *testing.T) {
	s := makeCalcServer()
	resp, err := s.HandleMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		// no params
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp["error"] == nil {
		t.Errorf("expected error for missing params, got %v", resp)
	}
}

func TestHandleMessage_notificationsInitialized(t *testing.T) {
	s := makeCalcServer()
	resp, err := s.HandleMessage(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp["result"] == nil {
		t.Errorf("expected result, got %v", resp)
	}
}

func TestHandleMessage_unknownMethod(t *testing.T) {
	s := makeCalcServer()
	resp, err := s.HandleMessage(map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "resources/list",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	errObj, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected JSONRPC error, got %v", resp)
	}
	if errObj["code"] != -32601 {
		t.Errorf("code: want -32601, got %v", errObj["code"])
	}
}

// ─── normaliseMcpContent ──────────────────────────────────────────────────────

func TestNormaliseMcpContent_typedSlice(t *testing.T) {
	input := map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": "hi"},
		},
	}
	out := normaliseMcpContent(input)
	if len(out) != 1 || out[0]["text"] != "hi" {
		t.Errorf("got %v", out)
	}
}

func TestNormaliseMcpContent_anySlice(t *testing.T) {
	input := map[string]any{
		"content": []any{
			map[string]any{"type": "text", "text": "hello"},
		},
	}
	out := normaliseMcpContent(input)
	if len(out) != 1 || out[0]["text"] != "hello" {
		t.Errorf("got %v", out)
	}
}

func TestNormaliseMcpContent_missingContent(t *testing.T) {
	out := normaliseMcpContent(map[string]any{})
	if len(out) != 0 {
		t.Errorf("expected empty slice, got %v", out)
	}
}

// P2-3: string content was silently dropped before the fix.
func TestNormaliseMcpContent_stringWrapsAsTextBlock(t *testing.T) {
	out := normaliseMcpContent(map[string]any{"content": "plain text"})
	if len(out) != 1 {
		t.Fatalf("expected 1 block, got %d: %v", len(out), out)
	}
	if out[0]["type"] != "text" {
		t.Errorf("type: want text, got %v", out[0]["type"])
	}
	if out[0]["text"] != "plain text" {
		t.Errorf("text: want %q, got %v", "plain text", out[0]["text"])
	}
}

func TestNormaliseMcpContent_anySliceWithStringItems(t *testing.T) {
	// []any containing a mix of map and string items.
	out := normaliseMcpContent(map[string]any{
		"content": []any{
			map[string]any{"type": "text", "text": "first"},
			"second",
		},
	})
	if len(out) != 2 {
		t.Fatalf("expected 2 blocks, got %d: %v", len(out), out)
	}
	if out[1]["type"] != "text" || out[1]["text"] != "second" {
		t.Errorf("string item not wrapped: %v", out[1])
	}
}

func TestNormaliseMcpContent_unsupportedTypeReturnsEmpty(t *testing.T) {
	// An integer content value — should return an empty slice, not panic.
	out := normaliseMcpContent(map[string]any{"content": 42})
	if len(out) != 0 {
		t.Errorf("expected empty slice for unsupported type, got %v", out)
	}
}

// ─── NewTool ──────────────────────────────────────────────────────────────────

func TestNewTool_fields(t *testing.T) {
	schema := StringProperty("x")
	tool := NewTool("my_tool", "does things", schema, nil)
	if tool.Name != "my_tool" {
		t.Errorf("name: %q", tool.Name)
	}
	if tool.Description != "does things" {
		t.Errorf("description: %q", tool.Description)
	}
}
