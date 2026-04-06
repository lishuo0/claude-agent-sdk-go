package claude

import (
	"encoding/json"
	"fmt"
	"log/slog"
)

// ParseMessage converts a raw JSON map from the CLI into a typed Message.
// Returns nil, nil for unknown / unrecognised message types.
func ParseMessage(data map[string]any) (Message, error) {
	msgType, _ := data["type"].(string)
	switch msgType {
	case "user":
		return parseUserMessage(data)
	case "assistant":
		return parseAssistantMessage(data)
	case "system":
		return parseSystemMessage(data)
	case "result":
		return parseResultMessage(data)
	case "stream_event":
		return parseStreamEvent(data)
	case "rate_limit_event":
		return parseRateLimitEvent(data)
	}
	return nil, nil
}

// ─── user ────────────────────────────────────────────────────────────────────

func parseUserMessage(data map[string]any) (*UserMessage, error) {
	msg := &UserMessage{
		UUID:            strPtr(data, "uuid"),
		ParentToolUseID: strPtr(data, "parent_tool_use_id"),
	}
	if tr, ok := data["tool_use_result"].(map[string]any); ok {
		msg.ToolUseResult = tr
	}
	if inner, ok := data["message"].(map[string]any); ok {
		if content, ok := inner["content"]; ok {
			switch c := content.(type) {
			case string:
				msg.Content = c
			case []any:
				blocks, err := parseContentBlocks(c)
				if err != nil {
					return nil, err
				}
				msg.Content = blocks
			}
		}
	}
	return msg, nil
}

// ─── assistant ───────────────────────────────────────────────────────────────

func parseAssistantMessage(data map[string]any) (*AssistantMessage, error) {
	msg := &AssistantMessage{
		ParentToolUseID: strPtr(data, "parent_tool_use_id"),
		UUID:            strPtr(data, "uuid"),
		SessionID:       strPtr(data, "session_id"),
	}

	inner, _ := data["message"].(map[string]any)
	if inner == nil {
		inner = data
	}

	msg.Model, _ = inner["model"].(string)
	msg.StopReason = strPtr(inner, "stop_reason")
	if msgID := strPtr(inner, "id"); msgID != nil {
		msg.MessageID = msgID
	}
	if usage, ok := inner["usage"].(map[string]any); ok {
		msg.Usage = usage
	}
	if errStr := strPtr(data, "error"); errStr != nil {
		msg.Error = errStr
	}

	if content, ok := inner["content"].([]any); ok {
		blocks, err := parseContentBlocks(content)
		if err != nil {
			return nil, err
		}
		msg.Content = blocks
	}
	return msg, nil
}

// ─── content blocks ──────────────────────────────────────────────────────────

func parseContentBlocks(raw []any) ([]ContentBlock, error) {
	blocks := make([]ContentBlock, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			slog.Debug("parseContentBlocks: skipping non-map content block", "type", fmt.Sprintf("%T", item))
			continue
		}
		b, err := parseContentBlock(m)
		if err != nil {
			return nil, err
		}
		if b != nil {
			blocks = append(blocks, b)
		}
	}
	return blocks, nil
}

func parseContentBlock(m map[string]any) (ContentBlock, error) {
	t, _ := m["type"].(string)
	switch t {
	case "text":
		text, _ := m["text"].(string)
		return TextBlock{Text: text}, nil

	case "thinking":
		thinking, _ := m["thinking"].(string)
		sig, _ := m["signature"].(string)
		return ThinkingBlock{Thinking: thinking, Signature: sig}, nil

	case "tool_use":
		id, _ := m["id"].(string)
		name, _ := m["name"].(string)
		input, _ := m["input"].(map[string]any)
		if input == nil {
			input = map[string]any{}
		}
		return ToolUseBlock{ID: id, Name: name, Input: input}, nil

	case "tool_result":
		toolUseID, _ := m["tool_use_id"].(string)
		block := ToolResultBlock{ToolUseID: toolUseID}
		if isErr, ok := m["is_error"].(bool); ok {
			block.IsError = &isErr
		}
		switch c := m["content"].(type) {
		case string:
			block.Content = c
		case []any:
			block.Content = c
		}
		return block, nil
	}
	return nil, nil
}

// ─── system ──────────────────────────────────────────────────────────────────

func parseSystemMessage(data map[string]any) (Message, error) {
	subtype, _ := data["subtype"].(string)
	base := SystemMessage{Subtype: subtype, Data: data}

	switch subtype {
	case "task_started":
		return parseTaskStartedMessage(data, base), nil
	case "task_progress":
		return parseTaskProgressMessage(data, base), nil
	case "task_notification":
		return parseTaskNotificationMessage(data, base), nil
	}
	return &base, nil
}

func parseTaskStartedMessage(data map[string]any, base SystemMessage) *TaskStartedMessage {
	return &TaskStartedMessage{
		SystemMessage: base,
		TaskID:        parseStr(data, "task_id"),
		Description:   parseStr(data, "description"),
		UUID:          parseStr(data, "uuid"),
		SessionID:     parseStr(data, "session_id"),
		ToolUseID:     strPtr(data, "tool_use_id"),
		TaskType:      strPtr(data, "task_type"),
	}
}

func parseTaskProgressMessage(data map[string]any, base SystemMessage) *TaskProgressMessage {
	msg := &TaskProgressMessage{
		SystemMessage: base,
		TaskID:        parseStr(data, "task_id"),
		Description:   parseStr(data, "description"),
		UUID:          parseStr(data, "uuid"),
		SessionID:     parseStr(data, "session_id"),
		ToolUseID:     strPtr(data, "tool_use_id"),
		LastToolName:  strPtr(data, "last_tool_name"),
	}
	if u, ok := data["usage"].(map[string]any); ok {
		msg.Usage = TaskUsage{
			TotalTokens: parseIntFrom(u, "total_tokens"),
			ToolUses:    parseIntFrom(u, "tool_uses"),
			DurationMs:  parseIntFrom(u, "duration_ms"),
		}
	}
	return msg
}

func parseTaskNotificationMessage(data map[string]any, base SystemMessage) *TaskNotificationMessage {
	msg := &TaskNotificationMessage{
		SystemMessage: base,
		TaskID:        parseStr(data, "task_id"),
		Status:        TaskNotificationStatus(parseStr(data, "status")),
		OutputFile:    parseStr(data, "output_file"),
		Summary:       parseStr(data, "summary"),
		UUID:          parseStr(data, "uuid"),
		SessionID:     parseStr(data, "session_id"),
		ToolUseID:     strPtr(data, "tool_use_id"),
	}
	if u, ok := data["usage"].(map[string]any); ok {
		usage := TaskUsage{
			TotalTokens: parseIntFrom(u, "total_tokens"),
			ToolUses:    parseIntFrom(u, "tool_uses"),
			DurationMs:  parseIntFrom(u, "duration_ms"),
		}
		msg.Usage = &usage
	}
	return msg
}

// ─── result ──────────────────────────────────────────────────────────────────

func parseResultMessage(data map[string]any) (*ResultMessage, error) {
	msg := &ResultMessage{
		Subtype:       parseStr(data, "subtype"),
		DurationMs:    parseIntFrom(data, "duration_ms"),
		DurationApiMs: parseIntFrom(data, "duration_api_ms"),
		IsError:       parseBoolFrom(data, "is_error"),
		NumTurns:      parseIntFrom(data, "num_turns"),
		SessionID:     parseStr(data, "session_id"),
		StopReason:    strPtr(data, "stop_reason"),
		Result:        strPtr(data, "result"),
		UUID:          strPtr(data, "uuid"),
	}
	if cost, ok := data["total_cost_usd"].(float64); ok {
		msg.TotalCostUSD = &cost
	}
	if usage, ok := data["usage"].(map[string]any); ok {
		msg.Usage = usage
	}
	if mu, ok := data["model_usage"].(map[string]any); ok {
		msg.ModelUsage = mu
	}
	if pd, ok := data["permission_denials"].([]any); ok {
		msg.PermissionDenials = pd
	}
	if errs, ok := data["errors"].([]any); ok {
		for _, e := range errs {
			if s, ok := e.(string); ok {
				msg.Errors = append(msg.Errors, s)
			}
		}
	}
	msg.StructuredOutput = data["structured_output"]
	return msg, nil
}

// ─── stream_event ─────────────────────────────────────────────────────────────

func parseStreamEvent(data map[string]any) (*StreamEvent, error) {
	event, _ := data["event"].(map[string]any)
	return &StreamEvent{
		UUID:            parseStr(data, "uuid"),
		SessionID:       parseStr(data, "session_id"),
		Event:           event,
		ParentToolUseID: strPtr(data, "parent_tool_use_id"),
	}, nil
}

// ─── rate_limit_event ────────────────────────────────────────────────────────

func parseRateLimitEvent(data map[string]any) (*RateLimitEvent, error) {
	ev := &RateLimitEvent{
		UUID:      parseStr(data, "uuid"),
		SessionID: parseStr(data, "session_id"),
	}
	if rli, ok := data["rate_limit_info"].(map[string]any); ok {
		ev.RateLimitInfo = parseRateLimitInfo(rli)
	}
	return ev, nil
}

func parseRateLimitInfo(m map[string]any) RateLimitInfo {
	info := RateLimitInfo{
		Status: RateLimitStatus(parseStr(m, "status")),
		Raw:    m,
	}
	if v, ok := m["resets_at"].(float64); ok {
		i := int64(v)
		info.ResetsAt = &i
	}
	if v := strPtr(m, "rate_limit_type"); v != nil {
		info.RateLimitType = v
	}
	if v, ok := m["utilization"].(float64); ok {
		info.Utilization = &v
	}
	if v, ok := m["overage_resets_at"].(float64); ok {
		i := int64(v)
		info.OverageResetsAt = &i
	}
	if v := strPtr(m, "overage_status"); v != nil {
		s := RateLimitStatus(*v)
		info.OverageStatus = &s
	}
	info.OverageDisabledReason = strPtr(m, "overage_disabled_reason")
	return info
}

// ─── parser helpers (prefixed to avoid collision with client.go helpers) ─────

func parseStr(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func parseIntFrom(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func parseBoolFrom(m map[string]any, key string) bool {
	v, _ := m[key].(bool)
	return v
}

// MustJSON is a debug helper that marshals v to a JSON string.
func MustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("<error: %v>", err)
	}
	return string(b)
}
