// Package claude is the Go SDK for the Claude Code agent.
//
// Quick start:
//
//	for result := range claude.Query(ctx, "What is 2+2?", nil) {
//	    if result.Err != nil { panic(result.Err) }
//	    if msg, ok := result.Message.(*claude.AssistantMessage); ok {
//	        for _, block := range msg.Content {
//	            if tb, ok := block.(claude.TextBlock); ok {
//	                fmt.Println(tb.Text)
//	            }
//	        }
//	    }
//	}
package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"
)

// MessageResult is a single item from the Query channel.
type MessageResult struct {
	Message Message
	Err     error
}

// Query executes a one-shot query against the Claude Code CLI.
//
// Each call spawns a new CLI subprocess. The returned channel is closed when
// the query completes or ctx is cancelled. Opts may be nil.
func Query(ctx context.Context, prompt string, opts *AgentOptions) <-chan MessageResult {
	if opts == nil {
		opts = DefaultAgentOptions()
	}
	ch := make(chan MessageResult, 64)
	go runQuery(ctx, prompt, opts, ch)
	return ch
}

func runQuery(ctx context.Context, prompt string, opts *AgentOptions, ch chan<- MessageResult) {
	defer close(ch)

	// Clone to avoid mutating the caller's AgentOptions.
	local := *opts
	opts = &local

	// Validate: canUseTool requires the control protocol (streaming)
	if opts.CanUseTool != nil && opts.PermissionPromptToolName == nil {
		s := "stdio"
		opts.PermissionPromptToolName = &s
	}

	tr := NewSubprocessCLITransport(opts)
	if err := tr.Connect(ctx); err != nil {
		ch <- MessageResult{Err: err}
		return
	}

	sdkMcpServers := extractSdkMcpServers(opts)
	agentsDict, err := buildAgentsDict(opts)
	if err != nil {
		ch <- MessageResult{Err: err}
		return
	}
	internalHooks := convertHooks(opts.Hooks)
	initTimeout := resolveInitTimeout()

	q := newAgentQuery(tr, opts.CanUseTool, internalHooks, sdkMcpServers, agentsDict, initTimeout)
	q.start(ctx)
	defer q.close()

	if _, err := q.initialize(ctx); err != nil {
		ch <- MessageResult{Err: err}
		return
	}

	// Write user message to stdin
	userMsg, _ := json.Marshal(map[string]any{
		"type":               "user",
		"session_id":         "",
		"message":            map[string]any{"role": "user", "content": prompt},
		"parent_tool_use_id": nil,
	})
	if err := tr.Write(string(userMsg) + "\n"); err != nil {
		ch <- MessageResult{Err: err}
		return
	}

	// Close stdin after first result (respects hooks/MCP)
	go q.waitForResultAndEndInput(ctx)

	for raw := range q.messages() {
		if raw["type"] == "error" {
			errMsg, _ := raw["error"].(string)
			ch <- MessageResult{Err: &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: errMsg}}}
			return
		}
		msg, err := ParseMessage(raw)
		if err != nil {
			ch <- MessageResult{Err: err}
			return
		}
		if msg != nil {
			ch <- MessageResult{Message: msg}
		}
	}
}

// ─── shared helpers ──────────────────────────────────────────────────────────

func extractSdkMcpServers(opts *AgentOptions) map[string]*SdkMcpServer {
	servers := map[string]*SdkMcpServer{}
	for name, cfg := range opts.McpServers {
		switch c := cfg.(type) {
		case McpSdkServerConfig:
			servers[name] = c.Instance
		case *McpSdkServerConfig:
			servers[name] = c.Instance
		}
	}
	return servers
}

func buildAgentsDict(opts *AgentOptions) (map[string]map[string]any, error) {
	if len(opts.Agents) == 0 {
		return nil, nil
	}
	out := make(map[string]map[string]any, len(opts.Agents))
	for name, def := range opts.Agents {
		// Validate Effort — only string or int/float64 allowed.
		if def.Effort != nil {
			switch def.Effort.(type) {
			case string, int, int64, float64:
				// valid
			default:
				return nil, fmt.Errorf("agents[%q]: Effort must be a string or int, got %T", name, def.Effort)
			}
		}
		b, err := json.Marshal(def)
		if err != nil {
			return nil, fmt.Errorf("agents[%q]: marshal: %w", name, err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("agents[%q]: unmarshal: %w", name, err)
		}
		// Remove nil / empty fields
		for k, v := range m {
			if v == nil {
				delete(m, k)
			}
		}
		out[name] = m
	}
	return out, nil
}

// convertHooks converts the public HookMatcher slice map into the internal
// format consumed by newAgentQuery.
func convertHooks(hooks map[HookEvent][]HookMatcher) map[string][]map[string]any {
	if len(hooks) == 0 {
		return nil
	}
	out := make(map[string][]map[string]any, len(hooks))
	for event, matchers := range hooks {
		items := make([]map[string]any, len(matchers))
		for i, m := range matchers {
			item := map[string]any{
				"hooks": m.Hooks,
			}
			if m.Matcher != nil {
				item["matcher"] = *m.Matcher
			}
			if m.Timeout != nil {
				item["timeout"] = *m.Timeout
			}
			items[i] = item
		}
		out[string(event)] = items
	}
	return out
}

func resolveInitTimeout() time.Duration {
	ms := 60_000
	if s := os.Getenv("CLAUDE_CODE_STREAM_CLOSE_TIMEOUT"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			ms = n
		}
	}
	d := time.Duration(ms) * time.Millisecond
	if d < 60*time.Second {
		d = 60 * time.Second
	}
	return d
}

// Ptr is a convenience helper for taking the address of a literal value.
func Ptr[T any](v T) *T { return &v }
