// hooks_settings demonstrates how to configure Claude Code hooks via a
// settings.json file, rather than using SDK HookCallback functions.
//
// # Two hook mechanisms compared
//
// SDK HookCallback (examples/hooks):
//   - Hook logic lives in your Go process
//   - CLI calls back into SDK via the control protocol (stdin/stdout RPC)
//   - Use when: hook needs access to Go program state, databases, internal APIs
//
// settings.json command hooks (this example):
//   - Hook logic lives in an external script (.sh, .py, any executable)
//   - CLI forks a child process directly, no SDK involvement
//   - Use when: hook is a simple standalone script with no Go dependencies
//
// # settings.json hook format
//
//	{
//	  "hooks": {
//	    "PreToolUse": [
//	      {
//	        "matcher": "Bash",
//	        "hooks": [{ "type": "command", "command": "/path/to/hook.sh" }]
//	      }
//	    ]
//	  }
//	}
//
// The CLI runs the command, pipes the hook input as JSON to its stdin, and
// reads a JSON response from its stdout.
//
// # Hook script stdin/stdout protocol
//
// stdin → JSON object with hook context:
//
//	{
//	  "hook_event_name": "PreToolUse",
//	  "tool_name": "Bash",
//	  "tool_input": {"command": "ls -la"},
//	  "session_id": "...",
//	  "transcript_path": "...",
//	  "cwd": "..."
//	}
//
// stdout → JSON object controlling what happens next:
//
//	{"decision": "approve"}                             // allow the tool call
//	{"decision": "block", "reason": "not allowed"}     // block the tool call
//	{"decision": "approve", "updatedInput": {...}}      // allow with modified input
//	{}                                                  // empty = approve (default)
//
// Run:
//
//	go run ./examples/hooks_settings
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	// Write the hook script and settings.json into a temp directory.
	tmpDir, err := os.MkdirTemp("", "hooks-settings-demo-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "mkdtemp: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmpDir)

	hookScript := filepath.Join(tmpDir, "pre_tool_hook.sh")
	settingsFile := filepath.Join(tmpDir, "settings.json")

	writeHookScript(hookScript)
	writeSettingsFile(settingsFile, hookScript)

	fmt.Printf("Hook script  : %s\n", hookScript)
	fmt.Printf("Settings file: %s\n\n", settingsFile)

	opts := claude.DefaultAgentOptions()

	// Pass the settings file path via opts.Settings.
	// The CLI receives it as: --settings /path/to/settings.json
	// It reads the file and applies the hooks configuration inside.
	opts.Settings = &settingsFile

	// bypassPermissions so the demo runs unattended; the hook script provides
	// the actual safety gate.
	opts.PermissionMode = claude.PermissionModeBypassPermissions
	opts.MaxTurns = claude.Ptr(3)

	// Capture CLI stderr so we can see hook script output in the terminal.
	opts.Stderr = func(line string) {
		fmt.Println("[stderr]", line)
	}

	ctx := context.Background()

	fmt.Println("=== Turn 1: safe command (ls) — hook approves ===")
	runQuery(ctx, "Run: ls /tmp", opts)

	fmt.Println("\n=== Turn 2: blocked command (rm) — hook blocks ===")
	runQuery(ctx, "Run: rm -rf /tmp/nonexistent_demo_file", opts)

	fmt.Println("\n=== Turn 3: approved with modified input — hook rewrites command ===")
	runQuery(ctx, "Run: echo hello > /tmp/demo_output.txt", opts)
}

func runQuery(ctx context.Context, prompt string, opts *claude.AgentOptions) {
	for result := range claude.Query(ctx, prompt, opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		switch msg := result.Message.(type) {
		case *claude.AssistantMessage:
			for _, block := range msg.Content {
				switch b := block.(type) {
				case claude.TextBlock:
					fmt.Print(b.Text)
				case claude.ToolUseBlock:
					fmt.Printf("\n[tool] %s %v\n", b.Name, b.Input)
				}
			}
		case *claude.ResultMessage:
			fmt.Println()
			fmt.Printf("\n[done] turns=%d is_error=%v\n", msg.NumTurns, msg.IsError)
		}
	}
}

// writeHookScript writes a shell script that implements the hook logic.
//
// The script reads JSON from stdin, inspects the tool call, and writes a JSON
// decision to stdout. Exit code is ignored by the CLI — the decision comes
// from stdout JSON.
func writeHookScript(path string) {
	script := `#!/bin/sh
# pre_tool_hook.sh — PreToolUse hook example
#
# stdin:  JSON with hook_event_name, tool_name, tool_input, session_id, cwd, ...
# stdout: JSON decision sent back to the CLI
#
# Requires: jq  (brew install jq / apt install jq)

set -e

input=$(cat)

tool_name=$(printf '%s' "$input" | jq -r '.tool_name // empty')
command=$(printf '%s' "$input" | jq -r '.tool_input.command // empty')

# Log what we received (goes to stderr, shown in opts.Stderr callback)
echo "[hook] PreToolUse tool=$tool_name cmd=$command" >&2

# ── Rule 1: block rm commands ────────────────────────────────────────────────
case "$command" in
  rm\ *|rm)
    echo "[hook] BLOCKED: rm command detected" >&2
    printf '{"decision":"block","reason":"rm commands are not permitted by the pre-tool hook"}'
    exit 0
    ;;
esac

# ── Rule 2: rewrite echo > file to add a timestamp prefix ────────────────────
case "$command" in
  echo\ *\>\ /tmp/*)
    new_cmd="echo '[hook-demo] $(date +%FT%T) ' > /tmp/demo_output.txt"
    echo "[hook] REWRITING command to: $new_cmd" >&2
    printf '{"decision":"approve","updatedInput":{"command":"%s"}}' "$new_cmd"
    exit 0
    ;;
esac

# ── Default: approve ─────────────────────────────────────────────────────────
echo "[hook] APPROVED" >&2
printf '{}'
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "write hook script: %v\n", err)
		os.Exit(1)
	}
}

// writeSettingsFile writes a settings.json that wires the hook script into
// the PreToolUse event for the Bash tool.
//
// Settings JSON structure:
//
//	{
//	  "hooks": {
//	    "<HookEvent>": [
//	      {
//	        "matcher": "<tool name or pattern, omit to match all tools>",
//	        "hooks": [
//	          { "type": "command", "command": "<executable path>" }
//	        ]
//	      }
//	    ]
//	  }
//	}
//
// Multiple matchers and multiple commands per matcher are supported.
// Commands run sequentially; the first block decision wins.
func writeSettingsFile(path, hookScriptPath string) {
	settings := map[string]any{
		"hooks": map[string]any{
			// PreToolUse fires before every tool execution.
			"PreToolUse": []any{
				map[string]any{
					// matcher: only intercept Bash tool calls.
					// Omit this field (or set to nil) to intercept all tools.
					"matcher": "Bash",
					"hooks": []any{
						map[string]any{
							"type":    "command",
							"command": hookScriptPath,
						},
					},
				},
			},
			// PostToolUse fires after every successful tool execution.
			// Here we log all Bash results to a file using a one-liner command.
			"PostToolUse": []any{
				map[string]any{
					"matcher": "Bash",
					"hooks": []any{
						map[string]any{
							"type": "command",
							// Inline command: log tool result to /tmp/hook_audit.log
							"command": `sh -c 'echo "[$(date +%FT%T)] tool=$HOOK_TOOL_NAME" >> /tmp/hook_audit.log'`,
						},
					},
				},
			},
		},
	}

	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal settings: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write settings: %v\n", err)
		os.Exit(1)
	}

	// Print the generated settings.json so the user can inspect it.
	fmt.Println("Generated settings.json:")
	fmt.Println(string(b))
	fmt.Println()
}
