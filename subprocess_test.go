package claude

// Tests for SubprocessCLITransport.buildCommand — covers the bug-fix areas:
//   - ToolsPreset / *ToolsPreset emits --tools-preset (P2-6)
//   - SystemPromptPreset.Preset emits --system-prompt-preset (P3-4)
//   - SystemPromptPreset.Append still emits --append-system-prompt
//   - SystemPromptFile emits --system-prompt-file
//   - Plain string system prompt emits --system-prompt

import (
	"slices"
	"testing"
)

// newTransport is a test helper that builds a SubprocessCLITransport from opts
// without starting any subprocess.
func newTransport(opts *AgentOptions) *SubprocessCLITransport {
	if opts == nil {
		opts = DefaultAgentOptions()
	}
	t := &SubprocessCLITransport{
		options:    opts,
		log:        resolveLogger(opts),
		cliPath:    "/usr/local/bin/claude",
		waitDone:   make(chan struct{}),
		stderrDone: make(chan struct{}),
	}
	return t
}

// hasFlag returns true when flag appears in cmd (as "--flag" or "--flag value").
func hasFlag(cmd []string, flag string) bool {
	return slices.Contains(cmd, "--"+flag)
}

// flagValue returns the argument immediately after "--flag", or "" if not found.
func flagValue(cmd []string, flag string) string {
	for i, v := range cmd {
		if v == "--"+flag && i+1 < len(cmd) {
			return cmd[i+1]
		}
	}
	return ""
}

// ─── SystemPrompt variants ────────────────────────────────────────────────────

func TestBuildCommand_systemPromptString(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.SystemPrompt = "You are a pirate."
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "system-prompt") != "You are a pirate." {
		t.Errorf("--system-prompt not set correctly: %v", cmd)
	}
}

func TestBuildCommand_systemPromptNil(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.SystemPrompt = nil
	cmd := newTransport(opts).buildCommand()

	if !hasFlag(cmd, "system-prompt") {
		t.Errorf("expected --system-prompt flag for nil: %v", cmd)
	}
	if flagValue(cmd, "system-prompt") != "" {
		t.Errorf("expected empty --system-prompt value for nil, got %q", flagValue(cmd, "system-prompt"))
	}
}

func TestBuildCommand_systemPromptPreset_presetName(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.SystemPrompt = &SystemPromptPreset{Preset: "claude_code"}
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "system-prompt-preset") != "claude_code" {
		t.Errorf("--system-prompt-preset not emitted: %v", cmd)
	}
	// --system-prompt should NOT appear when using a preset.
	if hasFlag(cmd, "system-prompt") {
		t.Errorf("--system-prompt should not be set when Preset is used: %v", cmd)
	}
}

func TestBuildCommand_systemPromptPreset_appendOnly(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.SystemPrompt = &SystemPromptPreset{Append: "Always end with TL;DR."}
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "append-system-prompt") != "Always end with TL;DR." {
		t.Errorf("--append-system-prompt not emitted: %v", cmd)
	}
}

func TestBuildCommand_systemPromptPreset_presetAndAppend(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.SystemPrompt = &SystemPromptPreset{
		Preset: "claude_code",
		Append: "Extra rule.",
	}
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "system-prompt-preset") != "claude_code" {
		t.Errorf("--system-prompt-preset not emitted: %v", cmd)
	}
	if flagValue(cmd, "append-system-prompt") != "Extra rule." {
		t.Errorf("--append-system-prompt not emitted: %v", cmd)
	}
}

func TestBuildCommand_systemPromptFile(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.SystemPrompt = &SystemPromptFile{Path: "/tmp/prompt.txt"}
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "system-prompt-file") != "/tmp/prompt.txt" {
		t.Errorf("--system-prompt-file not emitted: %v", cmd)
	}
}

func TestBuildCommand_systemPromptPreset_valueType(t *testing.T) {
	// Test the non-pointer form SystemPromptPreset (not *SystemPromptPreset).
	opts := DefaultAgentOptions()
	opts.SystemPrompt = SystemPromptPreset{Preset: "claude_code", Append: "extra"}
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "system-prompt-preset") != "claude_code" {
		t.Errorf("--system-prompt-preset not emitted for value type: %v", cmd)
	}
	if flagValue(cmd, "append-system-prompt") != "extra" {
		t.Errorf("--append-system-prompt not emitted for value type: %v", cmd)
	}
}

// ─── Tools variants ───────────────────────────────────────────────────────────

func TestBuildCommand_toolsStringSlice(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.Tools = []string{"Bash", "Read", "Write"}
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "tools") != "Bash,Read,Write" {
		t.Errorf("--tools not set correctly: %v", cmd)
	}
}

func TestBuildCommand_toolsEmptySlice(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.Tools = []string{}
	cmd := newTransport(opts).buildCommand()

	if !hasFlag(cmd, "tools") {
		t.Errorf("expected --tools flag for empty slice: %v", cmd)
	}
	if flagValue(cmd, "tools") != "" {
		t.Errorf("expected empty --tools for empty slice: %v", cmd)
	}
}

func TestBuildCommand_toolsPresetPointer(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.Tools = &ToolsPreset{Preset: "none"}
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "tools-preset") != "none" {
		t.Errorf("--tools-preset not emitted for *ToolsPreset: %v", cmd)
	}
	// --tools should NOT appear.
	if hasFlag(cmd, "tools") {
		t.Errorf("--tools should not appear when ToolsPreset is used: %v", cmd)
	}
}

func TestBuildCommand_toolsPresetValue(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.Tools = ToolsPreset{Preset: "computer_use"}
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "tools-preset") != "computer_use" {
		t.Errorf("--tools-preset not emitted for ToolsPreset value: %v", cmd)
	}
}

// ─── Other flag coverage ──────────────────────────────────────────────────────

func TestBuildCommand_permissionMode(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.PermissionMode = PermissionModeBypassPermissions
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "permission-mode") != "bypassPermissions" {
		t.Errorf("--permission-mode not set: %v", cmd)
	}
}

func TestBuildCommand_maxTurns(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.MaxTurns = Ptr(5)
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "max-turns") != "5" {
		t.Errorf("--max-turns not set: %v", cmd)
	}
}

func TestBuildCommand_alwaysHasStreamingFlags(t *testing.T) {
	cmd := newTransport(nil).buildCommand()
	if !hasFlag(cmd, "output-format") {
		t.Errorf("missing --output-format: %v", cmd)
	}
	if flagValue(cmd, "output-format") != "stream-json" {
		t.Errorf("wrong --output-format value: %v", cmd)
	}
	if !hasFlag(cmd, "input-format") {
		t.Errorf("missing --input-format: %v", cmd)
	}
}

func TestBuildCommand_allowedAndDisallowedTools(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.AllowedTools = []string{"Bash", "Read"}
	opts.DisallowedTools = []string{"Write"}
	cmd := newTransport(opts).buildCommand()

	if flagValue(cmd, "allowedTools") != "Bash,Read" {
		t.Errorf("--allowedTools: %v", cmd)
	}
	if flagValue(cmd, "disallowedTools") != "Write" {
		t.Errorf("--disallowedTools: %v", cmd)
	}
}
