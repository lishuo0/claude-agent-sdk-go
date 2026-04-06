package claude

import (
	"log/slog"

	"github.com/lishuo0/claude-agent-sdk-go/internal/sessiontypes"
)

// PermissionMode controls how Claude handles tool permission requests.
type PermissionMode string

const (
	PermissionModeDefault           PermissionMode = "default"
	PermissionModeAcceptEdits       PermissionMode = "acceptEdits"
	PermissionModePlan              PermissionMode = "plan"
	PermissionModeBypassPermissions PermissionMode = "bypassPermissions"
	PermissionModeDontAsk           PermissionMode = "dontAsk"
)

// SettingSource controls which settings files are loaded.
type SettingSource string

const (
	SettingSourceUser    SettingSource = "user"
	SettingSourceProject SettingSource = "project"
	SettingSourceLocal   SettingSource = "local"
)

// TaskNotificationStatus is the terminal status of a background task.
type TaskNotificationStatus string

const (
	TaskNotificationStatusCompleted TaskNotificationStatus = "completed"
	TaskNotificationStatusFailed    TaskNotificationStatus = "failed"
	TaskNotificationStatusStopped   TaskNotificationStatus = "stopped"
)

// RateLimitStatus is the current rate-limit state.
type RateLimitStatus string

const (
	RateLimitStatusAllowed        RateLimitStatus = "allowed"
	RateLimitStatusAllowedWarning RateLimitStatus = "allowed_warning"
	RateLimitStatusRejected       RateLimitStatus = "rejected"
)

// Effort constants for AgentOptions.Effort and AgentDefinition.Effort.
const (
	EffortLow    = "low"
	EffortMedium = "medium"
	EffortHigh   = "high"
	EffortMax    = "max"
)

// Beta feature header constants for AgentOptions.Betas.
// See https://docs.anthropic.com/en/api/beta-headers
const (
	BetaContext1M = "context-1m-2025-08-07"
)

// ─────────────────────────────────────────────────────────────────────────────
// Content blocks
// ─────────────────────────────────────────────────────────────────────────────

// ContentBlock is implemented by all content block types.
type ContentBlock interface {
	blockType() string
}

// TextBlock is a plain text content block.
type TextBlock struct {
	Text string
}

func (TextBlock) blockType() string { return "text" }

// ThinkingBlock contains Claude's internal reasoning.
type ThinkingBlock struct {
	Thinking  string
	Signature string
}

func (ThinkingBlock) blockType() string { return "thinking" }

// ToolUseBlock represents a tool invocation by Claude.
type ToolUseBlock struct {
	ID    string
	Name  string
	Input map[string]any
}

func (ToolUseBlock) blockType() string { return "tool_use" }

// ToolResultBlock contains the result of a tool call.
type ToolResultBlock struct {
	ToolUseID string
	Content   any  // string or []map[string]any
	IsError   *bool
}

func (ToolResultBlock) blockType() string { return "tool_result" }

// ─────────────────────────────────────────────────────────────────────────────
// Messages
// ─────────────────────────────────────────────────────────────────────────────

// Message is implemented by all message types returned from Query / ClaudeClient.
type Message interface {
	messageType() string
}

// UserMessage is a user-turn message.
type UserMessage struct {
	Content         any    // string or []ContentBlock
	UUID            *string
	ParentToolUseID *string
	ToolUseResult   map[string]any
}

func (UserMessage) messageType() string { return "user" }

// AssistantMessage is a Claude response message.
type AssistantMessage struct {
	Content         []ContentBlock
	Model           string
	ParentToolUseID *string
	Error           *string
	Usage           map[string]any
	MessageID       *string
	StopReason      *string
	SessionID       *string
	UUID            *string
}

func (AssistantMessage) messageType() string { return "assistant" }

// SystemMessage is a generic system message.
type SystemMessage struct {
	Subtype string
	Data    map[string]any
}

func (SystemMessage) messageType() string { return "system" }

// TaskUsage contains usage statistics for a background task.
type TaskUsage struct {
	TotalTokens int `json:"total_tokens"`
	ToolUses    int `json:"tool_uses"`
	DurationMs  int `json:"duration_ms"`
}

// TaskStartedMessage is emitted when a background task starts.
type TaskStartedMessage struct {
	SystemMessage
	TaskID      string
	Description string
	UUID        string
	SessionID   string
	ToolUseID   *string
	TaskType    *string
}

// TaskProgressMessage is emitted periodically while a task runs.
type TaskProgressMessage struct {
	SystemMessage
	TaskID       string
	Description  string
	Usage        TaskUsage
	UUID         string
	SessionID    string
	ToolUseID    *string
	LastToolName *string
}

// TaskNotificationMessage is emitted when a task completes, fails, or is stopped.
type TaskNotificationMessage struct {
	SystemMessage
	TaskID     string
	Status     TaskNotificationStatus
	OutputFile string
	Summary    string
	UUID       string
	SessionID  string
	ToolUseID  *string
	Usage      *TaskUsage
}

// ResultMessage is the final message of a query, containing cost and usage info.
type ResultMessage struct {
	Subtype           string
	DurationMs        int
	DurationApiMs     int
	IsError           bool
	NumTurns          int
	SessionID         string
	StopReason        *string
	TotalCostUSD      *float64
	Usage             map[string]any
	Result            *string
	StructuredOutput  any
	ModelUsage        map[string]any
	PermissionDenials []any
	Errors            []string
	UUID              *string
}

func (ResultMessage) messageType() string { return "result" }

// StreamEvent is emitted during partial streaming updates.
type StreamEvent struct {
	UUID            string
	SessionID       string
	Event           map[string]any
	ParentToolUseID *string
}

func (StreamEvent) messageType() string { return "stream_event" }

// RateLimitInfo contains rate-limit state details.
type RateLimitInfo struct {
	Status                RateLimitStatus
	ResetsAt              *int64
	RateLimitType         *string
	Utilization           *float64
	OverageStatus         *RateLimitStatus
	OverageResetsAt       *int64
	OverageDisabledReason *string
	Raw                   map[string]any
}

// RateLimitEvent is emitted when rate-limit state changes.
type RateLimitEvent struct {
	RateLimitInfo RateLimitInfo
	UUID          string
	SessionID     string
}

func (RateLimitEvent) messageType() string { return "rate_limit_event" }

// ─────────────────────────────────────────────────────────────────────────────
// Hook types
// ─────────────────────────────────────────────────────────────────────────────

// HookEvent identifies which point in the agent loop a hook fires.
type HookEvent string

const (
	HookEventPreToolUse        HookEvent = "PreToolUse"
	HookEventPostToolUse       HookEvent = "PostToolUse"
	HookEventPostToolUseFailure HookEvent = "PostToolUseFailure"
	HookEventUserPromptSubmit  HookEvent = "UserPromptSubmit"
	HookEventStop              HookEvent = "Stop"
	HookEventSubagentStop      HookEvent = "SubagentStop"
	HookEventSubagentStart     HookEvent = "SubagentStart"
	HookEventPreCompact        HookEvent = "PreCompact"
	HookEventNotification      HookEvent = "Notification"
	HookEventPermissionRequest HookEvent = "PermissionRequest"
)

// HookContext is passed to every hook callback. Signal is reserved for future use.
type HookContext struct {
	Signal any
}

// HookCallback is the function signature for hook implementations.
// input is the raw hook input map (keyed by hook_event_name, tool_name, etc.).
// toolUseID is non-nil for tool-lifecycle hooks.
// The return value is the JSON output sent back to the CLI.
type HookCallback func(input map[string]any, toolUseID *string, ctx HookContext) (map[string]any, error)

// HookMatcher wires one or more callbacks to a specific tool-name pattern.
// Each callback runs in its own goroutine and may safely block (e.g. for I/O).
type HookMatcher struct {
	// Matcher is a tool-name or pipe-separated pattern (e.g. "Bash", "Write|Edit").
	// nil matches all tools.
	Matcher *string
	Hooks   []HookCallback
	// Timeout in seconds; nil = CLI default (60 s).
	Timeout *float64
}

// ─────────────────────────────────────────────────────────────────────────────
// Typed hook input structs
//
// These structs provide type-safe access to the map[string]any passed to
// HookCallback. Use the ParseXxxInput helpers to convert.
// ─────────────────────────────────────────────────────────────────────────────

// BaseHookInput contains fields common to all hook events.
type BaseHookInput struct {
	HookEventName  string
	SessionID      string
	TranscriptPath string
	Cwd            string
	PermissionMode string // may be empty
	// AgentID and AgentType are set for hooks fired inside a sub-agent.
	AgentID   string
	AgentType string
}

// PreToolUseHookInput is the input for HookEventPreToolUse callbacks.
type PreToolUseHookInput struct {
	BaseHookInput
	ToolName  string
	ToolInput map[string]any
	ToolUseID string
}

// PostToolUseHookInput is the input for HookEventPostToolUse callbacks.
type PostToolUseHookInput struct {
	BaseHookInput
	ToolName     string
	ToolInput    map[string]any
	ToolResponse any
	ToolUseID    string
}

// PostToolUseFailureHookInput is the input for HookEventPostToolUseFailure callbacks.
type PostToolUseFailureHookInput struct {
	BaseHookInput
	ToolName    string
	ToolInput   map[string]any
	ToolUseID   string
	Error       string
	IsInterrupt bool
}

// UserPromptSubmitHookInput is the input for HookEventUserPromptSubmit callbacks.
type UserPromptSubmitHookInput struct {
	BaseHookInput
	Prompt string
}

// StopHookInput is the input for HookEventStop callbacks.
type StopHookInput struct {
	BaseHookInput
	StopHookActive bool
}

// SubagentStartHookInput is the input for HookEventSubagentStart callbacks.
type SubagentStartHookInput struct {
	BaseHookInput
	// AgentID and AgentType are inherited from BaseHookInput.
}

// SubagentStopHookInput is the input for HookEventSubagentStop callbacks.
type SubagentStopHookInput struct {
	BaseHookInput
	StopHookActive       bool
	AgentTranscriptPath  string
	// AgentID and AgentType are inherited from BaseHookInput.
}

// PreCompactHookInput is the input for HookEventPreCompact callbacks.
type PreCompactHookInput struct {
	BaseHookInput
	// Trigger is "manual" or "auto".
	Trigger            string
	CustomInstructions string
}

// NotificationHookInput is the input for HookEventNotification callbacks.
type NotificationHookInput struct {
	BaseHookInput
	Message          string
	Title            string
	NotificationType string
}

// PermissionRequestHookInput is the input for HookEventPermissionRequest callbacks.
type PermissionRequestHookInput struct {
	BaseHookInput
	ToolName             string
	ToolInput            map[string]any
	PermissionSuggestions []any
}

// parseBaseHookInput extracts the common fields shared by all hook events.
func parseBaseHookInput(m map[string]any) BaseHookInput {
	b := BaseHookInput{
		HookEventName:  hookStr(m, "hook_event_name"),
		SessionID:      hookStr(m, "session_id"),
		TranscriptPath: hookStr(m, "transcript_path"),
		Cwd:            hookStr(m, "cwd"),
		PermissionMode: hookStr(m, "permission_mode"),
		AgentID:        hookStr(m, "agent_id"),
		AgentType:      hookStr(m, "agent_type"),
	}
	return b
}

func hookStr(m map[string]any, k string) string { v, _ := m[k].(string); return v }
func hookBool(m map[string]any, k string) bool  { v, _ := m[k].(bool); return v }
func hookMap(m map[string]any, k string) map[string]any {
	v, _ := m[k].(map[string]any)
	return v
}

// ParsePreToolUseInput parses the raw hook input map for HookEventPreToolUse.
func ParsePreToolUseInput(m map[string]any) PreToolUseHookInput {
	return PreToolUseHookInput{
		BaseHookInput: parseBaseHookInput(m),
		ToolName:      hookStr(m, "tool_name"),
		ToolInput:     hookMap(m, "tool_input"),
		ToolUseID:     hookStr(m, "tool_use_id"),
	}
}

// ParsePostToolUseInput parses the raw hook input map for HookEventPostToolUse.
func ParsePostToolUseInput(m map[string]any) PostToolUseHookInput {
	return PostToolUseHookInput{
		BaseHookInput: parseBaseHookInput(m),
		ToolName:      hookStr(m, "tool_name"),
		ToolInput:     hookMap(m, "tool_input"),
		ToolResponse:  m["tool_response"],
		ToolUseID:     hookStr(m, "tool_use_id"),
	}
}

// ParsePostToolUseFailureInput parses the raw hook input map for HookEventPostToolUseFailure.
func ParsePostToolUseFailureInput(m map[string]any) PostToolUseFailureHookInput {
	return PostToolUseFailureHookInput{
		BaseHookInput: parseBaseHookInput(m),
		ToolName:      hookStr(m, "tool_name"),
		ToolInput:     hookMap(m, "tool_input"),
		ToolUseID:     hookStr(m, "tool_use_id"),
		Error:         hookStr(m, "error"),
		IsInterrupt:   hookBool(m, "is_interrupt"),
	}
}

// ParseUserPromptSubmitInput parses the raw hook input map for HookEventUserPromptSubmit.
func ParseUserPromptSubmitInput(m map[string]any) UserPromptSubmitHookInput {
	return UserPromptSubmitHookInput{
		BaseHookInput: parseBaseHookInput(m),
		Prompt:        hookStr(m, "prompt"),
	}
}

// ParseStopInput parses the raw hook input map for HookEventStop.
func ParseStopInput(m map[string]any) StopHookInput {
	return StopHookInput{
		BaseHookInput:  parseBaseHookInput(m),
		StopHookActive: hookBool(m, "stop_hook_active"),
	}
}

// ParseSubagentStartInput parses the raw hook input map for HookEventSubagentStart.
func ParseSubagentStartInput(m map[string]any) SubagentStartHookInput {
	return SubagentStartHookInput{BaseHookInput: parseBaseHookInput(m)}
}

// ParseSubagentStopInput parses the raw hook input map for HookEventSubagentStop.
func ParseSubagentStopInput(m map[string]any) SubagentStopHookInput {
	return SubagentStopHookInput{
		BaseHookInput:       parseBaseHookInput(m),
		StopHookActive:      hookBool(m, "stop_hook_active"),
		AgentTranscriptPath: hookStr(m, "agent_transcript_path"),
	}
}

// ParsePreCompactInput parses the raw hook input map for HookEventPreCompact.
func ParsePreCompactInput(m map[string]any) PreCompactHookInput {
	return PreCompactHookInput{
		BaseHookInput:      parseBaseHookInput(m),
		Trigger:            hookStr(m, "trigger"),
		CustomInstructions: hookStr(m, "custom_instructions"),
	}
}

// ParseNotificationInput parses the raw hook input map for HookEventNotification.
func ParseNotificationInput(m map[string]any) NotificationHookInput {
	return NotificationHookInput{
		BaseHookInput:    parseBaseHookInput(m),
		Message:          hookStr(m, "message"),
		Title:            hookStr(m, "title"),
		NotificationType: hookStr(m, "notification_type"),
	}
}

// ParsePermissionRequestInput parses the raw hook input map for HookEventPermissionRequest.
func ParsePermissionRequestInput(m map[string]any) PermissionRequestHookInput {
	var suggestions []any
	if s, ok := m["permission_suggestions"].([]any); ok {
		suggestions = s
	}
	return PermissionRequestHookInput{
		BaseHookInput:         parseBaseHookInput(m),
		ToolName:              hookStr(m, "tool_name"),
		ToolInput:             hookMap(m, "tool_input"),
		PermissionSuggestions: suggestions,
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// HookOutput — typed helper for building hook callback return values
// ─────────────────────────────────────────────────────────────────────────────

// HookOutput builds the map[string]any returned by a HookCallback.
// All fields are optional; unset fields are omitted from the output map.
//
// Example — block a tool call:
//
//	return claude.HookOutput{Decision: "block", Reason: "not permitted"}.ToMap(), nil
//
// Example — approve with a warning:
//
//	return claude.HookOutput{SystemMessage: "warning: file is large"}.ToMap(), nil
type HookOutput struct {
	// Continue controls whether processing continues. Defaults to true when zero.
	// Set to false to stop the current operation.
	Continue *bool
	// SuppressOutput hides the hook's stdout from the CLI output.
	SuppressOutput bool
	// StopReason is shown to the user when Continue is false.
	StopReason string
	// Decision: "block" to prevent the tool call (PreToolUse only).
	Decision string
	// SystemMessage is a warning shown in the UI (does not stop execution).
	SystemMessage string
	// Reason is feedback sent to Claude when a tool is blocked.
	Reason string
	// HookSpecificOutput is passed through unchanged for event-specific fields
	// (e.g. permission decisions for HookEventPermissionRequest).
	HookSpecificOutput map[string]any
}

// ToMap converts HookOutput to the map[string]any expected by the SDK.
// Python keyword-conflicting fields are automatically renamed:
//   - Continue → "continue"
func (h HookOutput) ToMap() map[string]any {
	out := map[string]any{}
	if h.Continue != nil {
		out["continue"] = *h.Continue
	}
	if h.SuppressOutput {
		out["suppressOutput"] = true
	}
	if h.StopReason != "" {
		out["stopReason"] = h.StopReason
	}
	if h.Decision != "" {
		out["decision"] = h.Decision
	}
	if h.SystemMessage != "" {
		out["systemMessage"] = h.SystemMessage
	}
	if h.Reason != "" {
		out["reason"] = h.Reason
	}
	if len(h.HookSpecificOutput) > 0 {
		out["hookSpecificOutput"] = h.HookSpecificOutput
	}
	return out
}

// ─────────────────────────────────────────────────────────────────────────────
// Permission types
// ─────────────────────────────────────────────────────────────────────────────

// PermissionUpdateDestination controls where a permission update is persisted.
type PermissionUpdateDestination string

const (
	PermissionUpdateDestinationUserSettings    PermissionUpdateDestination = "userSettings"
	PermissionUpdateDestinationProjectSettings PermissionUpdateDestination = "projectSettings"
	PermissionUpdateDestinationLocalSettings   PermissionUpdateDestination = "localSettings"
	PermissionUpdateDestinationSession         PermissionUpdateDestination = "session"
)

// PermissionUpdate describes a permission rule change.
type PermissionUpdate struct {
	Type        string                      // addRules|replaceRules|removeRules|setMode|addDirectories|removeDirectories
	Rules       []PermissionRuleValue
	Behavior    *string
	Mode        *PermissionMode
	Directories []string
	Destination *PermissionUpdateDestination
}

// ToMap serialises a PermissionUpdate to the wire-protocol dict.
func (p PermissionUpdate) ToMap() map[string]any {
	result := map[string]any{"type": p.Type}
	if p.Destination != nil {
		result["destination"] = *p.Destination
	}
	switch p.Type {
	case "addRules", "replaceRules", "removeRules":
		if p.Rules != nil {
			rules := make([]map[string]any, len(p.Rules))
			for i, r := range p.Rules {
				rules[i] = map[string]any{"toolName": r.ToolName, "ruleContent": r.RuleContent}
			}
			result["rules"] = rules
		}
		if p.Behavior != nil {
			result["behavior"] = *p.Behavior
		}
	case "setMode":
		if p.Mode != nil {
			result["mode"] = *p.Mode
		}
	case "addDirectories", "removeDirectories":
		if p.Directories != nil {
			result["directories"] = p.Directories
		}
	}
	return result
}

// PermissionRuleValue is a single permission rule entry.
type PermissionRuleValue struct {
	ToolName    string
	RuleContent *string
}

// PermissionResult is returned by a CanUseTool callback.
type PermissionResult interface {
	permissionBehavior() string
}

// PermissionResultAllow grants permission, optionally modifying the tool input.
type PermissionResultAllow struct {
	UpdatedInput       map[string]any
	UpdatedPermissions []PermissionUpdate
}

func (PermissionResultAllow) permissionBehavior() string { return "allow" }

// PermissionResultDeny denies permission.
type PermissionResultDeny struct {
	Message   string
	Interrupt bool // when true the entire task is aborted
}

func (PermissionResultDeny) permissionBehavior() string { return "deny" }

// ToolPermissionContext is passed to CanUseTool callbacks.
type ToolPermissionContext struct {
	Suggestions []PermissionUpdate
	ToolUseID   *string
	AgentID     *string
}

// CanUseTool is the function signature for tool-permission callbacks.
type CanUseTool func(toolName string, input map[string]any, ctx ToolPermissionContext) (PermissionResult, error)

// ─────────────────────────────────────────────────────────────────────────────
// MCP server configuration
// ─────────────────────────────────────────────────────────────────────────────

// McpServerConfig is the union type for all MCP server configuration variants.
type McpServerConfig interface {
	mcpServerType() string
}

// McpStdioServerConfig configures a stdio-based external MCP server.
type McpStdioServerConfig struct {
	Command string
	Args    []string
	Env     map[string]string
}

func (McpStdioServerConfig) mcpServerType() string { return "stdio" }

// McpSSEServerConfig configures a Server-Sent Events MCP server.
type McpSSEServerConfig struct {
	URL     string
	Headers map[string]string
}

func (McpSSEServerConfig) mcpServerType() string { return "sse" }

// McpHttpServerConfig configures an HTTP-based MCP server.
type McpHttpServerConfig struct {
	URL     string
	Headers map[string]string
}

func (McpHttpServerConfig) mcpServerType() string { return "http" }

// McpSdkServerConfig wires an in-process SdkMcpServer.
// The Instance field is stripped before sending to the CLI.
type McpSdkServerConfig struct {
	Name     string
	Instance *SdkMcpServer
}

func (McpSdkServerConfig) mcpServerType() string { return "sdk" }

// ─────────────────────────────────────────────────────────────────────────────
// Agent / thinking / output configuration
// ─────────────────────────────────────────────────────────────────────────────

// AgentDefinition describes a custom sub-agent.
type AgentDefinition struct {
	Description     string          `json:"description"`
	Prompt          string          `json:"prompt"`
	Tools           []string        `json:"tools,omitempty"`
	DisallowedTools []string        `json:"disallowedTools,omitempty"`
	// Model alias ("sonnet", "opus", "haiku", "inherit") or full model ID.
	Model           *string         `json:"model,omitempty"`
	Skills          []string        `json:"skills,omitempty"`
	// Memory scope: "user", "project", or "local".
	Memory          *string         `json:"memory,omitempty"`
	McpServers      []any           `json:"mcpServers,omitempty"`
	InitialPrompt   *string         `json:"initialPrompt,omitempty"`
	MaxTurns        *int            `json:"maxTurns,omitempty"`
	Background      *bool           `json:"background,omitempty"`
	// Effort accepts EffortLow/Medium/High/Max string constants or an int
	// token budget for thinking (e.g. 10000).
	Effort          any             `json:"effort,omitempty"`
	PermissionMode  *PermissionMode `json:"permissionMode,omitempty"`
}

// ThinkingConfig controls extended thinking behaviour.
type ThinkingConfig interface {
	thinkingType() string
}

// ThinkingConfigAdaptive lets the model decide when to think.
type ThinkingConfigAdaptive struct{}

func (ThinkingConfigAdaptive) thinkingType() string { return "adaptive" }

// ThinkingConfigEnabled enables thinking with a fixed token budget.
type ThinkingConfigEnabled struct {
	BudgetTokens int
}

func (ThinkingConfigEnabled) thinkingType() string { return "enabled" }

// ThinkingConfigDisabled disables thinking.
type ThinkingConfigDisabled struct{}

func (ThinkingConfigDisabled) thinkingType() string { return "disabled" }

// TaskBudget sets an API-side token budget so the model can pace itself.
type TaskBudget struct {
	Total int
}

// SdkPluginConfig references a local plugin directory.
type SdkPluginConfig struct {
	Type string // currently only "local"
	Path string
}

// SandboxSettings controls bash-command sandboxing.
type SandboxSettings struct {
	Enabled                    bool
	AutoAllowBashIfSandboxed   bool
	ExcludedCommands           []string
	AllowUnsandboxedCommands   bool
	Network                    *SandboxNetworkConfig
	IgnoreViolations           *SandboxIgnoreViolations
	EnableWeakerNestedSandbox  bool
}

// SandboxNetworkConfig restricts network access inside the sandbox.
type SandboxNetworkConfig struct {
	AllowUnixSockets    []string
	AllowAllUnixSockets bool
	AllowLocalBinding   bool
	HttpProxyPort       *int
	SocksProxyPort      *int
}

// SandboxIgnoreViolations lists paths/hosts whose sandbox violations are ignored.
type SandboxIgnoreViolations struct {
	File    []string
	Network []string
}

// SystemPromptPreset references a built-in system prompt.
type SystemPromptPreset struct {
	Preset string // currently "claude_code"
	Append string // optional extra text appended to the preset
}

// SystemPromptFile loads the system prompt from a file.
type SystemPromptFile struct {
	Path string
}

// ToolsPreset configures the Claude Code built-in tool set.
// Use as the Tools field value to select the full default tool set:
//
//	opts.Tools = &claude.ToolsPreset{Type: "preset", Preset: "claude_code"}
type ToolsPreset struct {
	Type   string `json:"type"`   // always "preset"
	Preset string `json:"preset"` // currently "claude_code"
}

// ─────────────────────────────────────────────────────────────────────────────
// ServerInfo contains the initialization response from the CLI.
// Returned by ClaudeClient.GetServerInfo.
type ServerInfo struct {
	// SlashCommands lists available slash-command skills (e.g. "/commit", "/review").
	SlashCommands []map[string]any
	// MCPServers lists the MCP servers registered at startup.
	MCPServers []map[string]any
	// Raw holds the full init response for forward-compatibility.
	Raw map[string]any
}

// ─────────────────────────────────────────────────────────────────────────────
// AgentOptions — top-level query configuration
// ─────────────────────────────────────────────────────────────────────────────

// AgentOptions configures a call to Query or a ClaudeClient session.
// Nil / zero values use CLI defaults.
type AgentOptions struct {
	// Tools specifies which tools are available. Accepts:
	//   - []string{"Read","Write","Bash",...}  — explicit list
	//   - &ToolsPreset{Type:"preset",Preset:"claude_code"}  — full default set
	//   - nil — CLI default
	Tools           any
	AllowedTools    []string
	DisallowedTools []string

	// Prompt / model
	SystemPrompt any      // string, *SystemPromptPreset, or *SystemPromptFile
	Model        *string
	FallbackModel *string
	Betas        []string

	// MCP servers: key is the server alias used in allowed_tools
	McpServers map[string]McpServerConfig

	// Permissions
	PermissionMode           PermissionMode
	PermissionPromptToolName *string
	CanUseTool               CanUseTool

	// Hooks
	Hooks map[HookEvent][]HookMatcher

	// Session control
	ContinueConversation bool
	Resume               *string
	SessionID            *string
	ForkSession          bool

	// Budget / turns
	MaxTurns     *int
	MaxBudgetUSD *float64
	TaskBudget   *TaskBudget

	// Working directory and paths
	Cwd     *string
	CliPath *string
	AddDirs []string

	// Runtime env / pass-through
	Env map[string]string
	// ExtraArgs passes arbitrary CLI flags. A nil value means boolean flag (key only).
	// Example: map[string]*string{"--verbose": nil, "--output": Ptr("json")}
	ExtraArgs map[string]*string
	Settings  *string // path or JSON string
	User      *string

	// Streaming
	IncludePartialMessages bool
	MaxBufferSize          *int

	// Agents
	Agents         map[string]AgentDefinition
	SettingSources []SettingSource

	// Extended features
	Sandbox  *SandboxSettings
	Plugins  []SdkPluginConfig
	Thinking ThinkingConfig
	// Effort controls thinking depth. Use EffortLow/Medium/High/Max constants.
	Effort       *string
	OutputFormat map[string]any // e.g. {"type":"json_schema","schema":{...}}
	EnableFileCheckpointing bool

	// Debug / diagnostics
	Stderr func(string) // callback receiving CLI stderr lines

	// Logger is the structured logger used internally by the SDK.
	// If nil, all SDK logs are discarded.
	// Example: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	Logger *slog.Logger
}

// DefaultAgentOptions returns an AgentOptions with sensible zero values.
func DefaultAgentOptions() *AgentOptions {
	return &AgentOptions{
		Env:       make(map[string]string),
		ExtraArgs: make(map[string]*string),
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// Session management types (returned by list/get/fork)
// ─────────────────────────────────────────────────────────────────────────────

// SDKSessionInfo contains metadata for a single session.
type SDKSessionInfo = sessiontypes.SDKSessionInfo

// SessionMessage is a single user/assistant message from a session transcript.
type SessionMessage = sessiontypes.SessionMessage

// ForkSessionResult contains the new session ID created by ForkSession.
type ForkSessionResult = sessiontypes.ForkSessionResult

// ─────────────────────────────────────────────────────────────────────────────
// MCP status types (returned by ClaudeClient.GetMcpStatus)
// ─────────────────────────────────────────────────────────────────────────────

// McpServerConnectionStatus is the live connection state of an MCP server.
type McpServerConnectionStatus string

const (
	McpServerConnectionStatusConnected  McpServerConnectionStatus = "connected"
	McpServerConnectionStatusFailed     McpServerConnectionStatus = "failed"
	McpServerConnectionStatusNeedsAuth  McpServerConnectionStatus = "needs-auth"
	McpServerConnectionStatusPending    McpServerConnectionStatus = "pending"
	McpServerConnectionStatusDisabled   McpServerConnectionStatus = "disabled"
)

// McpServerInfo contains information from an MCP server's initialize handshake.
type McpServerInfo struct {
	Name    string
	Version string
}

// McpToolAnnotations contains optional hints about an MCP tool's behaviour.
type McpToolAnnotations struct {
	ReadOnly    *bool
	Destructive *bool
	OpenWorld   *bool
}

// McpToolInfo describes a single tool exposed by an MCP server.
type McpToolInfo struct {
	Name        string
	Description *string
	Annotations *McpToolAnnotations
}

// McpServerStatus is the live status of one MCP server.
type McpServerStatus struct {
	Name       string
	Status     McpServerConnectionStatus
	ServerInfo *McpServerInfo
	Error      *string
	Scope      *string
	Tools      []McpToolInfo
}

// McpStatusResponse is returned by ClaudeClient.GetMcpStatus.
type McpStatusResponse struct {
	McpServers []McpServerStatus
}

// ─────────────────────────────────────────────────────────────────────────────
// Context usage (returned by ClaudeClient.GetContextUsage)
// ─────────────────────────────────────────────────────────────────────────────

// ContextUsageCategory is a single named slice of the context window.
type ContextUsageCategory struct {
	Name       string
	Tokens     int
	Color      string
	IsDeferred bool
}

// ContextUsageResponse is returned by ClaudeClient.GetContextUsage.
type ContextUsageResponse struct {
	Categories           []ContextUsageCategory
	TotalTokens          int
	MaxTokens            int
	RawMaxTokens         int
	Percentage           float64
	Model                string
	IsAutoCompactEnabled bool
	MemoryFiles          []map[string]any
	McpTools             []map[string]any
	Agents               []map[string]any
	Raw                  map[string]any // full response for forward-compat
}

// ─────────────────────────────────────────────────────────────────────────────
// Internal control-protocol wire types (used by internal/query)
// ─────────────────────────────────────────────────────────────────────────────

// These are unexported; the query package uses map[string]any directly.
// Exported here only so the parser can reference them if needed.
