package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/lishuo0/claude-agent-sdk-go/internal/transport"
)

// ClaudeClient maintains a persistent CLI subprocess for multi-turn conversations.
//
// A single ClaudeClient maps to a single CLI process; subsequent calls to
// Query write new messages to the same process stdin without spawning a new
// process.
//
// Usage:
//
//	client := claude.NewClient(opts)
//	if err := client.Connect(ctx); err != nil { ... }
//	defer client.Disconnect()
//
//	if err := client.Query(ctx, "What is 2+2?"); err != nil { ... }
//	for result := range client.ReceiveResponse(ctx) { ... }
//
//	if err := client.Query(ctx, "And 3+3?"); err != nil { ... }
//	for result := range client.ReceiveResponse(ctx) { ... }
type ClaudeClient struct {
	opts     *AgentOptions
	customTr transport.Transport // optional custom transport for testing

	mu        sync.Mutex
	tr        transport.Transport
	q         *agentQuery
	connected bool
}

// NewClient creates a ClaudeClient. opts may be nil.
func NewClient(opts *AgentOptions) *ClaudeClient {
	if opts == nil {
		opts = DefaultAgentOptions()
	}
	return &ClaudeClient{opts: opts}
}

// NewClientWithTransport creates a ClaudeClient using a custom transport (for testing).
func NewClientWithTransport(opts *AgentOptions, tr transport.Transport) *ClaudeClient {
	if opts == nil {
		opts = DefaultAgentOptions()
	}
	return &ClaudeClient{opts: opts, customTr: tr}
}

// ─── Connect ─────────────────────────────────────────────────────────────────

// Connect starts the CLI subprocess and performs the initialize handshake.
// An optional initial prompt may be provided; if non-empty it is sent immediately
// after initialization (equivalent to Python's ClaudeSDKClient.connect(prompt)).
func (c *ClaudeClient) Connect(ctx context.Context, initialPrompt ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.connected {
		return nil
	}

	// Clone to avoid mutating the stored AgentOptions.
	localOpts := *c.opts
	opts := &localOpts
	if opts.CanUseTool != nil && opts.PermissionPromptToolName == nil {
		s := "stdio"
		opts.PermissionPromptToolName = &s
	}

	var tr transport.Transport
	if c.customTr != nil {
		tr = c.customTr
	} else {
		tr = NewSubprocessCLITransport(opts)
	}

	if err := tr.Connect(ctx); err != nil {
		return err
	}

	sdkMcpServers := extractSdkMcpServers(opts)
	agentsDict, err := buildAgentsDict(opts)
	if err != nil {
		_ = tr.Close()
		return err
	}
	internalHooks := convertHooks(opts.Hooks)
	initTimeout := resolveInitTimeout()

	q := newAgentQuery(tr, opts.CanUseTool, internalHooks, sdkMcpServers, agentsDict, initTimeout)
	q.start(ctx)

	if _, err := q.initialize(ctx); err != nil {
		_ = q.close()
		return err
	}

	c.tr = tr
	c.q = q
	c.connected = true

	// Send optional initial prompt
	if len(initialPrompt) > 0 && initialPrompt[0] != "" {
		if err := c.sendMessage(initialPrompt[0], "default"); err != nil {
			_ = c.q.close()
			c.connected = false
			return err
		}
	}

	return nil
}

// ─── Query ────────────────────────────────────────────────────────────────────

// Query sends a new user message to the already-connected CLI process.
func (c *ClaudeClient) Query(ctx context.Context, prompt string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.connected {
		return &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "not connected — call Connect first"}}
	}
	return c.sendMessage(prompt, "default")
}

func (c *ClaudeClient) sendMessage(prompt, sessionID string) error {
	msg, _ := json.Marshal(map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": prompt},
		"parent_tool_use_id": nil,
		"session_id":         sessionID,
	})
	return c.tr.Write(string(msg) + "\n")
}

// ─── Receive ─────────────────────────────────────────────────────────────────

// ReceiveMessages returns a channel that emits every message until the
// underlying stream closes (connection ends).
func (c *ClaudeClient) ReceiveMessages(ctx context.Context) <-chan MessageResult {
	ch := make(chan MessageResult, 64)
	go c.receiveAll(ctx, ch, false)
	return ch
}

// ReceiveResponse returns a channel that emits messages until (and including)
// the next ResultMessage, then closes.  Use this for one-turn responses.
func (c *ClaudeClient) ReceiveResponse(ctx context.Context) <-chan MessageResult {
	ch := make(chan MessageResult, 64)
	go c.receiveAll(ctx, ch, true)
	return ch
}

func (c *ClaudeClient) receiveAll(ctx context.Context, ch chan<- MessageResult, stopAtResult bool) {
	defer close(ch)

	c.mu.Lock()
	if !c.connected {
		c.mu.Unlock()
		ch <- MessageResult{Err: &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "not connected"}}}
		return
	}
	msgCh := c.q.messages()
	c.mu.Unlock()

	for {
		select {
		case <-ctx.Done():
			return
		case raw, ok := <-msgCh:
			if !ok {
				return
			}
			if raw["type"] == "error" {
				errMsg, _ := raw["error"].(string)
				ch <- MessageResult{Err: fmt.Errorf("CLI error: %s", errMsg)}
				return
			}
			msg, err := ParseMessage(raw)
			if err != nil {
				ch <- MessageResult{Err: err}
				return
			}
			if msg == nil {
				continue
			}
			ch <- MessageResult{Message: msg}
			if stopAtResult {
				if _, ok := msg.(*ResultMessage); ok {
					return
				}
			}
		}
	}
}

// ─── Control methods ──────────────────────────────────────────────────────────

// Interrupt cancels the currently running agent turn.
func (c *ClaudeClient) Interrupt(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return c.notConnectedErr()
	}
	return c.q.interrupt(ctx)
}

// SetPermissionMode changes the permission mode during the session.
func (c *ClaudeClient) SetPermissionMode(ctx context.Context, mode PermissionMode) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return c.notConnectedErr()
	}
	return c.q.setPermissionMode(ctx, mode)
}

// SetModel changes the model during the session (nil = use default).
func (c *ClaudeClient) SetModel(ctx context.Context, model *string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return c.notConnectedErr()
	}
	return c.q.setModel(ctx, model)
}

// GetMcpStatus returns the live connection status of all configured MCP servers.
func (c *ClaudeClient) GetMcpStatus(ctx context.Context) (McpStatusResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return McpStatusResponse{}, c.notConnectedErr()
	}
	raw, err := c.q.getMcpStatus(ctx)
	if err != nil {
		return McpStatusResponse{}, err
	}
	return parseMcpStatusResponse(raw), nil
}

// GetContextUsage returns the current context window usage breakdown.
func (c *ClaudeClient) GetContextUsage(ctx context.Context) (ContextUsageResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return ContextUsageResponse{}, c.notConnectedErr()
	}
	raw, err := c.q.getContextUsage(ctx)
	if err != nil {
		return ContextUsageResponse{}, err
	}
	return parseContextUsageResponse(raw), nil
}

// GetServerInfo returns the initialization response from the CLI.
// The response includes available slash commands, registered MCP servers, and
// other startup metadata. Raw contains the full response for forward-compat.
func (c *ClaudeClient) GetServerInfo() *ServerInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.q == nil {
		return nil
	}
	raw := c.q.getInitResult()
	if raw == nil {
		return nil
	}
	info := &ServerInfo{Raw: raw}
	if cmds, ok := raw["slash_commands"].([]any); ok {
		for _, cmd := range cmds {
			if cm, ok := cmd.(map[string]any); ok {
				info.SlashCommands = append(info.SlashCommands, cm)
			}
		}
	}
	if servers, ok := raw["mcp_servers"].([]any); ok {
		for _, s := range servers {
			if sm, ok := s.(map[string]any); ok {
				info.MCPServers = append(info.MCPServers, sm)
			}
		}
	}
	return info
}

// ReconnectMcpServer reconnects a failed MCP server.
func (c *ClaudeClient) ReconnectMcpServer(ctx context.Context, serverName string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return c.notConnectedErr()
	}
	return c.q.reconnectMcpServer(ctx, serverName)
}

// ToggleMcpServer enables or disables an MCP server.
func (c *ClaudeClient) ToggleMcpServer(ctx context.Context, serverName string, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return c.notConnectedErr()
	}
	return c.q.toggleMcpServer(ctx, serverName, enabled)
}

// StopTask stops a running background task.
func (c *ClaudeClient) StopTask(ctx context.Context, taskID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return c.notConnectedErr()
	}
	return c.q.stopTask(ctx, taskID)
}

// RewindFiles rewinds tracked file changes to the state at the given user message.
// Requires EnableFileCheckpointing to be set in AgentOptions.
func (c *ClaudeClient) RewindFiles(ctx context.Context, userMessageID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return c.notConnectedErr()
	}
	return c.q.rewindFiles(ctx, userMessageID)
}

// ─── Disconnect ───────────────────────────────────────────────────────────────

// Disconnect closes the CLI subprocess and releases resources.
func (c *ClaudeClient) Disconnect() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.connected {
		return nil
	}
	c.connected = false
	if c.q != nil {
		return c.q.close()
	}
	return nil
}

func (c *ClaudeClient) notConnectedErr() error {
	return &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "not connected — call Connect first"}}
}

// ─── Response parsers ─────────────────────────────────────────────────────────

func parseMcpStatusResponse(raw map[string]any) McpStatusResponse {
	if raw == nil {
		return McpStatusResponse{}
	}
	resp := McpStatusResponse{}
	servers, _ := raw["mcpServers"].([]any)
	for _, s := range servers {
		if sm, ok := s.(map[string]any); ok {
			resp.McpServers = append(resp.McpServers, parseMcpServerStatus(sm))
		}
	}
	return resp
}

func parseMcpServerStatus(m map[string]any) McpServerStatus {
	st := McpServerStatus{
		Name:   str(m, "name"),
		Status: McpServerConnectionStatus(str(m, "status")),
	}
	if errStr := strPtr(m, "error"); errStr != nil {
		st.Error = errStr
	}
	if scope := strPtr(m, "scope"); scope != nil {
		st.Scope = scope
	}
	if si, ok := m["serverInfo"].(map[string]any); ok {
		info := McpServerInfo{Name: str(si, "name"), Version: str(si, "version")}
		st.ServerInfo = &info
	}
	if tools, ok := m["tools"].([]any); ok {
		for _, t := range tools {
			if tm, ok := t.(map[string]any); ok {
				tool := McpToolInfo{Name: str(tm, "name")}
				if d := strPtr(tm, "description"); d != nil {
					tool.Description = d
				}
				st.Tools = append(st.Tools, tool)
			}
		}
	}
	return st
}

func parseContextUsageResponse(raw map[string]any) ContextUsageResponse {
	if raw == nil {
		return ContextUsageResponse{}
	}
	resp := ContextUsageResponse{
		TotalTokens:          intFrom(raw, "totalTokens"),
		MaxTokens:            intFrom(raw, "maxTokens"),
		RawMaxTokens:         intFrom(raw, "rawMaxTokens"),
		Percentage:           floatFrom(raw, "percentage"),
		Model:                str(raw, "model"),
		IsAutoCompactEnabled: boolFrom(raw, "isAutoCompactEnabled"),
		Raw:                  raw,
	}
	if cats, ok := raw["categories"].([]any); ok {
		for _, c := range cats {
			if cm, ok := c.(map[string]any); ok {
				resp.Categories = append(resp.Categories, ContextUsageCategory{
					Name:       str(cm, "name"),
					Tokens:     intFrom(cm, "tokens"),
					Color:      str(cm, "color"),
					IsDeferred: boolFrom(cm, "isDeferred"),
				})
			}
		}
	}
	if mf, ok := raw["memoryFiles"].([]any); ok {
		for _, f := range mf {
			if fm, ok := f.(map[string]any); ok {
				resp.MemoryFiles = append(resp.MemoryFiles, fm)
			}
		}
	}
	if mt, ok := raw["mcpTools"].([]any); ok {
		for _, t := range mt {
			if tm, ok := t.(map[string]any); ok {
				resp.McpTools = append(resp.McpTools, tm)
			}
		}
	}
	if ag, ok := raw["agents"].([]any); ok {
		for _, a := range ag {
			if am, ok := a.(map[string]any); ok {
				resp.Agents = append(resp.Agents, am)
			}
		}
	}
	return resp
}

// ─── small helpers shared across this file ───────────────────────────────────

func str(m map[string]any, k string) string { v, _ := m[k].(string); return v }
func strPtr(m map[string]any, k string) *string {
	v, ok := m[k].(string)
	if !ok || v == "" {
		return nil
	}
	return &v
}
func intFrom(m map[string]any, k string) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}
func floatFrom(m map[string]any, k string) float64 { v, _ := m[k].(float64); return v }
func boolFrom(m map[string]any, k string) bool     { v, _ := m[k].(bool); return v }
