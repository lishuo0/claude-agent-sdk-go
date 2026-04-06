package claude

import (
	"testing"
)

// ─── ParseMessage dispatcher ─────────────────────────────────────────────────

func TestParseMessage_unknownTypeReturnsNil(t *testing.T) {
	msg, err := ParseMessage(map[string]any{"type": "unknown_xyz"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if msg != nil {
		t.Fatalf("expected nil, got %T", msg)
	}
}

func TestParseMessage_missingTypeReturnsNil(t *testing.T) {
	msg, err := ParseMessage(map[string]any{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if msg != nil {
		t.Fatalf("expected nil, got %T", msg)
	}
}

// ─── UserMessage ─────────────────────────────────────────────────────────────

func TestParseMessage_user_basicStringContent(t *testing.T) {
	raw := map[string]any{
		"type":    "user",
		"uuid":    "uuid-1",
		"message": map[string]any{"role": "user", "content": "hello"},
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	u, ok := msg.(*UserMessage)
	if !ok {
		t.Fatalf("expected *UserMessage, got %T", msg)
	}
	if u.Content != "hello" {
		t.Errorf("content: want %q, got %q", "hello", u.Content)
	}
	if u.UUID == nil || *u.UUID != "uuid-1" {
		t.Errorf("uuid: want %q, got %v", "uuid-1", u.UUID)
	}
}

func TestParseMessage_user_blockContent(t *testing.T) {
	raw := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "text", "text": "hello"},
			},
		},
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	u := msg.(*UserMessage)
	blocks, ok := u.Content.([]ContentBlock)
	if !ok || len(blocks) != 1 {
		t.Fatalf("expected 1 content block, got %v", u.Content)
	}
	tb, ok := blocks[0].(TextBlock)
	if !ok || tb.Text != "hello" {
		t.Errorf("expected TextBlock{Text:hello}, got %v", blocks[0])
	}
}

func TestParseMessage_user_parentToolUseID(t *testing.T) {
	raw := map[string]any{
		"type":               "user",
		"parent_tool_use_id": "tool-42",
		"message":            map[string]any{"content": ""},
	}
	msg, _ := ParseMessage(raw)
	u := msg.(*UserMessage)
	if u.ParentToolUseID == nil || *u.ParentToolUseID != "tool-42" {
		t.Errorf("parent_tool_use_id: want tool-42, got %v", u.ParentToolUseID)
	}
}

// ─── AssistantMessage ────────────────────────────────────────────────────────

func TestParseMessage_assistant_basic(t *testing.T) {
	raw := map[string]any{
		"type": "assistant",
		"uuid": "uuid-a",
		"message": map[string]any{
			"model":       "claude-opus-4-6",
			"stop_reason": "end_turn",
			"content": []any{
				map[string]any{"type": "text", "text": "Hello!"},
			},
		},
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	a, ok := msg.(*AssistantMessage)
	if !ok {
		t.Fatalf("expected *AssistantMessage, got %T", msg)
	}
	if a.Model != "claude-opus-4-6" {
		t.Errorf("model: want claude-opus-4-6, got %q", a.Model)
	}
	if a.StopReason == nil || *a.StopReason != "end_turn" {
		t.Errorf("stop_reason: want end_turn, got %v", a.StopReason)
	}
	if len(a.Content) != 1 {
		t.Fatalf("expected 1 content block, got %d", len(a.Content))
	}
	if tb, ok := a.Content[0].(TextBlock); !ok || tb.Text != "Hello!" {
		t.Errorf("content[0]: want TextBlock{Hello!}, got %v", a.Content[0])
	}
}

func TestParseMessage_assistant_multipleBlocks(t *testing.T) {
	raw := map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "thinking", "thinking": "let me think", "signature": "sig123"},
				map[string]any{"type": "text", "text": "Answer"},
				map[string]any{"type": "tool_use", "id": "tu1", "name": "Bash", "input": map[string]any{"command": "ls"}},
			},
		},
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	a := msg.(*AssistantMessage)
	if len(a.Content) != 3 {
		t.Fatalf("expected 3 blocks, got %d", len(a.Content))
	}

	tb, ok := a.Content[0].(ThinkingBlock)
	if !ok || tb.Thinking != "let me think" || tb.Signature != "sig123" {
		t.Errorf("block[0]: expected ThinkingBlock, got %v", a.Content[0])
	}

	_, ok = a.Content[1].(TextBlock)
	if !ok {
		t.Errorf("block[1]: expected TextBlock, got %T", a.Content[1])
	}

	tu, ok := a.Content[2].(ToolUseBlock)
	if !ok || tu.Name != "Bash" || tu.ID != "tu1" {
		t.Errorf("block[2]: expected ToolUseBlock{Bash}, got %v", a.Content[2])
	}
	if cmd, _ := tu.Input["command"].(string); cmd != "ls" {
		t.Errorf("tool input command: want ls, got %q", cmd)
	}
}

// ─── Content blocks ───────────────────────────────────────────────────────────

func TestParseContentBlock_toolResult_stringContent(t *testing.T) {
	raw := map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{
					"type":        "tool_result",
					"tool_use_id": "tu1",
					"content":     "output text",
					"is_error":    false,
				},
			},
		},
	}
	msg, _ := ParseMessage(raw)
	a := msg.(*AssistantMessage)
	tr, ok := a.Content[0].(ToolResultBlock)
	if !ok {
		t.Fatalf("expected ToolResultBlock, got %T", a.Content[0])
	}
	if tr.ToolUseID != "tu1" {
		t.Errorf("tool_use_id: want tu1, got %q", tr.ToolUseID)
	}
	if c, ok := tr.Content.(string); !ok || c != "output text" {
		t.Errorf("content: want 'output text', got %v", tr.Content)
	}
	if tr.IsError == nil || *tr.IsError {
		t.Errorf("is_error: want false, got %v", tr.IsError)
	}
}

func TestParseContentBlock_unknownTypeSkipped(t *testing.T) {
	raw := map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "image", "data": "..."},
				map[string]any{"type": "text", "text": "kept"},
			},
		},
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	a := msg.(*AssistantMessage)
	// unknown type "image" returns nil → skipped
	if len(a.Content) != 1 {
		t.Fatalf("expected 1 block (unknown skipped), got %d", len(a.Content))
	}
	if tb, ok := a.Content[0].(TextBlock); !ok || tb.Text != "kept" {
		t.Errorf("expected TextBlock{kept}, got %v", a.Content[0])
	}
}

// ─── SystemMessage subtypes ───────────────────────────────────────────────────

func TestParseMessage_system_taskStarted(t *testing.T) {
	raw := map[string]any{
		"type":        "system",
		"subtype":     "task_started",
		"task_id":     "task-1",
		"description": "do something",
		"uuid":        "msg-uuid",
		"session_id":  "sess-1",
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ts, ok := msg.(*TaskStartedMessage)
	if !ok {
		t.Fatalf("expected *TaskStartedMessage, got %T", msg)
	}
	if ts.TaskID != "task-1" {
		t.Errorf("task_id: want task-1, got %q", ts.TaskID)
	}
	if ts.Description != "do something" {
		t.Errorf("description: want 'do something', got %q", ts.Description)
	}
}

func TestParseMessage_system_taskProgress(t *testing.T) {
	raw := map[string]any{
		"type":    "system",
		"subtype": "task_progress",
		"task_id": "task-2",
		"usage": map[string]any{
			"total_tokens": float64(500),
			"tool_uses":    float64(3),
			"duration_ms":  float64(1200),
		},
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	tp, ok := msg.(*TaskProgressMessage)
	if !ok {
		t.Fatalf("expected *TaskProgressMessage, got %T", msg)
	}
	if tp.Usage.TotalTokens != 500 {
		t.Errorf("total_tokens: want 500, got %d", tp.Usage.TotalTokens)
	}
	if tp.Usage.ToolUses != 3 {
		t.Errorf("tool_uses: want 3, got %d", tp.Usage.ToolUses)
	}
}

func TestParseMessage_system_taskNotification(t *testing.T) {
	raw := map[string]any{
		"type":        "system",
		"subtype":     "task_notification",
		"task_id":     "task-3",
		"status":      "completed",
		"output_file": "/tmp/out.txt",
		"summary":     "all done",
		"usage": map[string]any{
			"total_tokens": float64(100),
			"tool_uses":    float64(1),
			"duration_ms":  float64(300),
		},
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	tn, ok := msg.(*TaskNotificationMessage)
	if !ok {
		t.Fatalf("expected *TaskNotificationMessage, got %T", msg)
	}
	if tn.Status != TaskNotificationStatusCompleted {
		t.Errorf("status: want completed, got %q", tn.Status)
	}
	if tn.Usage == nil || tn.Usage.TotalTokens != 100 {
		t.Errorf("usage: %v", tn.Usage)
	}
}

func TestParseMessage_system_genericSubtype(t *testing.T) {
	raw := map[string]any{
		"type":    "system",
		"subtype": "some_future_type",
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	sm, ok := msg.(*SystemMessage)
	if !ok {
		t.Fatalf("expected *SystemMessage, got %T", msg)
	}
	if sm.Subtype != "some_future_type" {
		t.Errorf("subtype: want some_future_type, got %q", sm.Subtype)
	}
}

// ─── ResultMessage ────────────────────────────────────────────────────────────

func TestParseMessage_result_basic(t *testing.T) {
	cost := 0.0023
	raw := map[string]any{
		"type":           "result",
		"subtype":        "success",
		"duration_ms":    float64(1500),
		"duration_api_ms": float64(900),
		"is_error":       false,
		"num_turns":      float64(3),
		"session_id":     "sess-abc",
		"total_cost_usd": cost,
		"result":         "done",
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	r, ok := msg.(*ResultMessage)
	if !ok {
		t.Fatalf("expected *ResultMessage, got %T", msg)
	}
	if r.Subtype != "success" {
		t.Errorf("subtype: want success, got %q", r.Subtype)
	}
	if r.DurationMs != 1500 {
		t.Errorf("duration_ms: want 1500, got %d", r.DurationMs)
	}
	if r.NumTurns != 3 {
		t.Errorf("num_turns: want 3, got %d", r.NumTurns)
	}
	if r.SessionID != "sess-abc" {
		t.Errorf("session_id: want sess-abc, got %q", r.SessionID)
	}
	if r.TotalCostUSD == nil || *r.TotalCostUSD != cost {
		t.Errorf("total_cost_usd: want %f, got %v", cost, r.TotalCostUSD)
	}
	if r.Result == nil || *r.Result != "done" {
		t.Errorf("result: want done, got %v", r.Result)
	}
}

func TestParseMessage_result_withErrors(t *testing.T) {
	raw := map[string]any{
		"type":     "result",
		"is_error": true,
		"errors":   []any{"timeout", "context limit"},
	}
	msg, _ := ParseMessage(raw)
	r := msg.(*ResultMessage)
	if !r.IsError {
		t.Error("expected is_error=true")
	}
	if len(r.Errors) != 2 || r.Errors[0] != "timeout" {
		t.Errorf("errors: got %v", r.Errors)
	}
}

// ─── StreamEvent ─────────────────────────────────────────────────────────────

func TestParseMessage_streamEvent(t *testing.T) {
	raw := map[string]any{
		"type":       "stream_event",
		"uuid":       "ev-1",
		"session_id": "sess-2",
		"event":      map[string]any{"delta": "some text"},
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	se, ok := msg.(*StreamEvent)
	if !ok {
		t.Fatalf("expected *StreamEvent, got %T", msg)
	}
	if se.UUID != "ev-1" {
		t.Errorf("uuid: want ev-1, got %q", se.UUID)
	}
	if delta, _ := se.Event["delta"].(string); delta != "some text" {
		t.Errorf("event.delta: want 'some text', got %q", delta)
	}
}

// ─── RateLimitEvent ──────────────────────────────────────────────────────────

func TestParseMessage_rateLimitEvent(t *testing.T) {
	resetsAt := float64(1_700_000_000)
	raw := map[string]any{
		"type":       "rate_limit_event",
		"uuid":       "rl-1",
		"session_id": "sess-3",
		"rate_limit_info": map[string]any{
			"status":          "rejected",
			"resets_at":       resetsAt,
			"rate_limit_type": "requests_per_minute",
		},
	}
	msg, err := ParseMessage(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	rl, ok := msg.(*RateLimitEvent)
	if !ok {
		t.Fatalf("expected *RateLimitEvent, got %T", msg)
	}
	if rl.RateLimitInfo.Status != RateLimitStatusRejected {
		t.Errorf("status: want rejected, got %q", rl.RateLimitInfo.Status)
	}
	if rl.RateLimitInfo.ResetsAt == nil || *rl.RateLimitInfo.ResetsAt != int64(resetsAt) {
		t.Errorf("resets_at: want %d, got %v", int64(resetsAt), rl.RateLimitInfo.ResetsAt)
	}
	if rl.RateLimitInfo.RateLimitType == nil || *rl.RateLimitInfo.RateLimitType != "requests_per_minute" {
		t.Errorf("rate_limit_type: %v", rl.RateLimitInfo.RateLimitType)
	}
}

// ─── parseIntFrom edge cases ─────────────────────────────────────────────────

func TestParseIntFrom_variousTypes(t *testing.T) {
	cases := []struct {
		input any
		want  int
	}{
		{float64(42), 42},
		{int(7), 7},
		{nil, 0},
		{"not-a-number", 0},
	}
	for _, c := range cases {
		m := map[string]any{"v": c.input}
		got := parseIntFrom(m, "v")
		if got != c.want {
			t.Errorf("parseIntFrom(%v) = %d, want %d", c.input, got, c.want)
		}
	}
}
