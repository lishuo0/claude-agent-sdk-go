package claude

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/lishuo0/claude-agent-sdk-go/internal/transport"
)

// ─── mockTransport ────────────────────────────────────────────────────────────

// mockTransport feeds pre-canned JSON messages and records writes.
type mockTransport struct {
	messages []map[string]any // outbound to SDK
	writes   []string         // captured from SDK
	writeCh  chan string
	ready    bool
}

func newMockTransport(msgs []map[string]any) *mockTransport {
	return &mockTransport{
		messages: msgs,
		writeCh:  make(chan string, 32),
	}
}

func (m *mockTransport) Connect(_ context.Context) error {
	m.ready = true
	return nil
}

func (m *mockTransport) Write(data string) error {
	m.writes = append(m.writes, data)
	m.writeCh <- data
	return nil
}

func (m *mockTransport) ReadMessages(ctx context.Context) <-chan transport.ReadResult {
	ch := make(chan transport.ReadResult, len(m.messages)+1)
	for _, msg := range m.messages {
		ch <- transport.ReadResult{Data: msg}
	}
	close(ch)
	return ch
}

func (m *mockTransport) EndInput() error { return nil }
func (m *mockTransport) Close() error    { return nil }
func (m *mockTransport) IsReady() bool   { return m.ready }

// ─── helpers ──────────────────────────────────────────────────────────────────

// initResponse is what the CLI sends back for a control_request{initialize}.
func initResponse(reqID string) map[string]any {
	return map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": reqID,
			"response":   map[string]any{"serverInfo": map[string]any{}},
		},
	}
}

// buildMockSession sets up transport messages for a standard one-turn exchange:
// init response → assistant text → result.
// It returns a *mockTransport whose first Write will be the init control_request.
func buildMockSession(assistantText string) *mockTransport {
	// We need the reqID of the init request. The agentQuery generates it
	// as "req_1_XXXX". We can't know the random suffix in advance, so we
	// instead feed the init response AFTER we capture the init write.
	// Use a channel-based transport to achieve this.
	return nil // replaced below by channelMockTransport
}

// channelMockTransport lets the test inject responses dynamically.
type channelMockTransport struct {
	inCh    chan transport.ReadResult // test → SDK
	outCh   chan string               // SDK writes go here
	endCh   chan struct{}
}

func newChannelTransport() *channelMockTransport {
	return &channelMockTransport{
		inCh:  make(chan transport.ReadResult, 32),
		outCh: make(chan string, 32),
		endCh: make(chan struct{}),
	}
}

func (c *channelMockTransport) Connect(_ context.Context) error { return nil }
func (c *channelMockTransport) Write(data string) error {
	c.outCh <- data
	return nil
}
func (c *channelMockTransport) ReadMessages(_ context.Context) <-chan transport.ReadResult {
	return c.inCh
}
func (c *channelMockTransport) EndInput() error {
	select {
	case <-c.endCh:
	default:
		close(c.endCh)
	}
	return nil
}
func (c *channelMockTransport) Close() error {
	select {
	case <-c.inCh:
	default:
	}
	return nil
}
func (c *channelMockTransport) IsReady() bool { return true }

func (c *channelMockTransport) send(msg map[string]any) {
	c.inCh <- transport.ReadResult{Data: msg}
}

func (c *channelMockTransport) closeStream() {
	close(c.inCh)
}

// waitWrite blocks until the transport receives a write with a given subtype
// or timeout expires.
func waitWrite(t *testing.T, ch <-chan string, subtype string) string {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case w := <-ch:
			var m map[string]any
			if err := json.Unmarshal([]byte(w), &m); err == nil {
				req, _ := m["request"].(map[string]any)
				if req != nil {
					if st, _ := req["subtype"].(string); st == subtype {
						return w
					}
				}
			}
		case <-deadline:
			t.Fatalf("timeout waiting for write with subtype=%q", subtype)
			return ""
		}
	}
}

func extractReqID(write string) string {
	var m map[string]any
	_ = json.Unmarshal([]byte(write), &m)
	id, _ := m["request_id"].(string)
	return id
}

// ─── Tests ────────────────────────────────────────────────────────────────────

func TestClaudeClient_connectAndReceive(t *testing.T) {
	tr := newChannelTransport()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := NewClientWithTransport(nil, tr)

	// Connect in a goroutine since it blocks on initialize response.
	connErr := make(chan error, 1)
	go func() {
		connErr <- client.Connect(ctx)
	}()

	// Respond to initialize control_request.
	initWrite := waitWrite(t, tr.outCh, "initialize")
	reqID := extractReqID(initWrite)
	tr.send(initResponse(reqID))

	if err := <-connErr; err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// Send a user message.
	if err := client.Query(ctx, "hello"); err != nil {
		t.Fatalf("Query: %v", err)
	}

	// Feed assistant + result messages.
	tr.send(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "text", "text": "Hi there!"},
			},
		},
	})
	tr.send(map[string]any{
		"type":       "result",
		"subtype":    "success",
		"session_id": "sess-1",
		"num_turns":  float64(1),
		"is_error":   false,
	})
	tr.closeStream()

	var texts []string
	var resultMsg *ResultMessage
	for res := range client.ReceiveResponse(ctx) {
		if res.Err != nil {
			t.Fatalf("ReceiveResponse error: %v", res.Err)
		}
		switch m := res.Message.(type) {
		case *AssistantMessage:
			for _, b := range m.Content {
				if tb, ok := b.(TextBlock); ok {
					texts = append(texts, tb.Text)
				}
			}
		case *ResultMessage:
			resultMsg = m
		}
	}

	if len(texts) == 0 || texts[0] != "Hi there!" {
		t.Errorf("assistant text: %v", texts)
	}
	if resultMsg == nil {
		t.Fatal("expected ResultMessage")
	}
	if resultMsg.NumTurns != 1 {
		t.Errorf("num_turns: want 1, got %d", resultMsg.NumTurns)
	}

	client.Disconnect()
}

func TestClaudeClient_disconnectWhenNotConnected(t *testing.T) {
	client := NewClient(nil)
	// Disconnect before Connect should not panic or error.
	if err := client.Disconnect(); err != nil {
		t.Errorf("Disconnect (not connected): %v", err)
	}
}

func TestClaudeClient_queryBeforeConnectReturnsError(t *testing.T) {
	client := NewClient(nil)
	err := client.Query(context.Background(), "hello")
	if err == nil {
		t.Error("expected error when querying before connecting")
	}
	var connErr *CLIConnectionError
	if !isErrorType(err, &connErr) {
		t.Errorf("expected CLIConnectionError, got %T: %v", err, err)
	}
}

func TestClaudeClient_receiveBeforeConnectSendsError(t *testing.T) {
	client := NewClient(nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var gotErr error
	for res := range client.ReceiveResponse(ctx) {
		if res.Err != nil {
			gotErr = res.Err
		}
	}
	if gotErr == nil {
		t.Error("expected error in channel when not connected")
	}
}

// isErrorType is a helper for *T type-assertion via pointer-to-pointer.
func isErrorType[T error](err error, target *T) bool {
	if err == nil {
		return false
	}
	_, ok := err.(T)
	return ok
}

// ─── PermissionUpdate.ToMap ───────────────────────────────────────────────────

func TestPermissionUpdate_ToMap_addRules(t *testing.T) {
	dest := PermissionUpdateDestinationLocalSettings
	behavior := "allow"
	// Rules and Behavior are only serialised when Type is "addRules" / "replaceRules" / "removeRules".
	pu := PermissionUpdate{
		Type:        "addRules",
		Destination: &dest,
		Behavior:    &behavior,
		Rules: []PermissionRuleValue{
			{ToolName: "Bash", RuleContent: strRef("/tmp/**")},
		},
	}
	m := pu.ToMap()
	if m["type"] != "addRules" {
		t.Errorf("type: %v", m["type"])
	}
	if m["destination"] != PermissionUpdateDestinationLocalSettings {
		t.Errorf("destination: %v", m["destination"])
	}
	if m["behavior"] != "allow" {
		t.Errorf("behavior: %v", m["behavior"])
	}
	rules, ok := m["rules"].([]map[string]any)
	if !ok || len(rules) != 1 {
		t.Fatalf("rules: %v", m["rules"])
	}
	if rules[0]["toolName"] != "Bash" {
		t.Errorf("toolName: %v", rules[0]["toolName"])
	}
	// ruleContent is stored as *string in the map.
	rc, ok := rules[0]["ruleContent"].(*string)
	if !ok || rc == nil || *rc != "/tmp/**" {
		t.Errorf("ruleContent: want *\"/tmp/**\", got %v", rules[0]["ruleContent"])
	}
}

func TestPermissionUpdate_ToMap_setMode(t *testing.T) {
	mode := PermissionModeBypassPermissions
	pu := PermissionUpdate{Type: "setMode", Mode: &mode}
	m := pu.ToMap()
	if m["mode"] != PermissionModeBypassPermissions {
		t.Errorf("mode: %v", m["mode"])
	}
}

func TestPermissionUpdate_ToMap_typeOnly(t *testing.T) {
	// "tool" type doesn't match any special case — should just have type+destination.
	pu := PermissionUpdate{Type: "tool"}
	m := pu.ToMap()
	if m["type"] != "tool" {
		t.Errorf("type: %v", m["type"])
	}
	if _, has := m["behavior"]; has {
		t.Error("behavior should not be present for unknown type")
	}
}

func strRef(s string) *string { return &s }

// ─── parseMcpStatusResponse ───────────────────────────────────────────────────

func TestParseMcpStatusResponse_empty(t *testing.T) {
	resp := parseMcpStatusResponse(nil)
	if resp.McpServers != nil {
		t.Errorf("expected nil servers, got %v", resp.McpServers)
	}
}

func TestParseMcpStatusResponse_servers(t *testing.T) {
	raw := map[string]any{
		"mcpServers": []any{
			map[string]any{
				"name":   "myserver",
				"status": "connected",
				"serverInfo": map[string]any{
					"name":    "myserver",
					"version": "2.0",
				},
				"tools": []any{
					map[string]any{"name": "mytool", "description": "does things"},
				},
			},
		},
	}
	resp := parseMcpStatusResponse(raw)
	if len(resp.McpServers) != 1 {
		t.Fatalf("expected 1 server, got %d", len(resp.McpServers))
	}
	s := resp.McpServers[0]
	if s.Name != "myserver" {
		t.Errorf("name: %q", s.Name)
	}
	if s.Status != McpServerConnectionStatusConnected {
		t.Errorf("status: %q", s.Status)
	}
	if s.ServerInfo == nil || s.ServerInfo.Version != "2.0" {
		t.Errorf("serverInfo: %v", s.ServerInfo)
	}
	if len(s.Tools) != 1 || s.Tools[0].Name != "mytool" {
		t.Errorf("tools: %v", s.Tools)
	}
}

// ─── parseContextUsageResponse ────────────────────────────────────────────────

func TestParseContextUsageResponse_basic(t *testing.T) {
	raw := map[string]any{
		"totalTokens":          float64(10000),
		"maxTokens":            float64(200000),
		"percentage":           float64(5.0),
		"model":                "claude-opus-4-6",
		"isAutoCompactEnabled": true,
		"categories": []any{
			map[string]any{
				"name":       "tools",
				"tokens":     float64(500),
				"color":      "#ff0000",
				"isDeferred": false,
			},
		},
	}
	resp := parseContextUsageResponse(raw)
	if resp.TotalTokens != 10000 {
		t.Errorf("totalTokens: %d", resp.TotalTokens)
	}
	if resp.Model != "claude-opus-4-6" {
		t.Errorf("model: %q", resp.Model)
	}
	if !resp.IsAutoCompactEnabled {
		t.Error("isAutoCompactEnabled should be true")
	}
	if len(resp.Categories) != 1 || resp.Categories[0].Name != "tools" {
		t.Errorf("categories: %v", resp.Categories)
	}
}
