// advanced_config demonstrates AgentOptions fields that shape how Claude Code
// behaves at a higher level:
//
//  1. SystemPrompt   — override or extend the built-in system prompt
//  2. PermissionMode — control how tool-use permissions are handled
//  3. Tools / ToolsPreset — restrict or preset the available tool set
//
// For sub-agent (AgentDefinition) examples see examples/sub_agent.
//
// Run:
//
//	go run ./examples/advanced_config system-prompt
//	go run ./examples/advanced_config permission
//	go run ./examples/advanced_config tools
package main

import (
	"context"
	"fmt"
	"os"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	arg := ""
	if len(os.Args) > 1 {
		arg = os.Args[1]
	}
	switch arg {
	case "system-prompt", "":
		exampleSystemPrompt()
	case "permission":
		examplePermissionMode()
	case "tools":
		exampleTools()
	default:
		fmt.Fprintf(os.Stderr, "unknown example %q\n", arg)
		fmt.Fprintln(os.Stderr, "usage: go run ./examples/advanced_config [system-prompt|permission|tools]")
		os.Exit(1)
	}
}

// ─── Example 1: SystemPrompt ──────────────────────────────────────────────────
//
// By default the SDK loads NO system prompt (the CLI's built-in prompt is used).
// SystemPrompt accepts three forms:
//
//   - string              — completely replaces the system prompt
//   - *SystemPromptPreset — uses a built-in preset (e.g. "claude_code") with an
//     optional Append string added at the end
//   - *SystemPromptFile   — loads the prompt from a file on disk
//
// Use case: domain-specific assistants that should always answer within a
// particular persona or follow strict output rules.
func exampleSystemPrompt() {
	fmt.Println("=== Example 1: SystemPrompt ===")

	ctx := context.Background()

	// ── 1a. Plain string — replaces the entire system prompt ──────────────────
	fmt.Println("--- 1a. plain string ---")
	opts := claude.DefaultAgentOptions()
	opts.SystemPrompt = "You are a Go expert. Always reply in Go code with brief comments. Never use prose."
	opts.MaxTurns = claude.Ptr(1)

	for result := range claude.Query(ctx, "How do I reverse a slice?", opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}

	// ── 1b. Built-in preset + append ──────────────────────────────────────────
	// "claude_code" is the same system prompt Claude Code uses interactively.
	// Preset is now passed as --system-prompt-preset so the CLI loads the full
	// built-in prompt.  Append bolts extra rules onto the end.
	fmt.Println("\n--- 1b. preset + append ---")
	opts2 := claude.DefaultAgentOptions()
	opts2.SystemPrompt = &claude.SystemPromptPreset{
		Preset: "claude_code",
		Append: "Always end every response with a one-line TL;DR prefixed with 'TL;DR:'.",
	}
	opts2.MaxTurns = claude.Ptr(1)

	for result := range claude.Query(ctx, "What does the defer keyword do in Go?", opts2) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}

	// ── 1c. Load from file ────────────────────────────────────────────────────
	// Useful when the prompt is long, version-controlled, or generated at build time.
	promptFile := writePromptFile()
	defer os.Remove(promptFile)

	fmt.Println("\n--- 1c. prompt from file ---")
	opts3 := claude.DefaultAgentOptions()
	opts3.SystemPrompt = &claude.SystemPromptFile{Path: promptFile}
	opts3.MaxTurns = claude.Ptr(1)

	for result := range claude.Query(ctx, "Explain goroutines.", opts3) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// writePromptFile creates a temp file containing a demo system prompt.
func writePromptFile() string {
	f, _ := os.CreateTemp("", "prompt-*.txt")
	_, _ = f.WriteString("You are a patient Go tutor explaining concepts to beginners. " +
		"Use simple language and one short code example per answer.")
	_ = f.Close()
	return f.Name()
}

// ─── Example 2: PermissionMode ───────────────────────────────────────────────
//
// PermissionMode controls whether Claude asks for human approval before
// executing tools that write files, run commands, etc.
//
// Modes:
//
//	default            — CLI prompts for dangerous tools (normal interactive use)
//	acceptEdits        — auto-approve file writes/edits, still prompt for Bash
//	plan               — never execute tools; only produce a plan
//	bypassPermissions  — approve everything silently (use in sandboxed CI only)
//	dontAsk            — approve everything, never prompt
//
// Use case: CI pipelines or automated scripts where no human is present to
// answer permission prompts, but you still want Claude to act.
func examplePermissionMode() {
	fmt.Println("=== Example 2: PermissionMode ===")

	ctx := context.Background()

	// ── 2a. plan mode — Claude describes what it would do, runs nothing ────────
	fmt.Println("--- 2a. plan mode (no tools executed) ---")
	opts := claude.DefaultAgentOptions()
	opts.PermissionMode = claude.PermissionModePlan
	opts.MaxTurns = claude.Ptr(1)

	for result := range claude.Query(ctx,
		"Create a file called hello.txt containing 'Hello, World!'", opts) {
		if result.Err != nil {
			// plan mode exits with code 1 when tool execution is blocked — expected.
			fmt.Fprintf(os.Stderr, "plan mode note: %v\n", result.Err)
			continue
		}
		printMessage(result.Message)
	}

	// ── 2b. acceptEdits — file writes auto-approved, Bash still prompts ────────
	// acceptEdits auto-approves Write/Edit tool calls so Claude can create and
	// modify files without prompting. Bash commands are still blocked unless
	// a human approves them interactively. The prompt below uses only the Write
	// tool so the query completes unattended.
	fmt.Println("\n--- 2b. acceptEdits (file edits auto-approved) ---")
	opts2 := claude.DefaultAgentOptions()
	opts2.PermissionMode = claude.PermissionModeAcceptEdits
	opts2.MaxTurns = claude.Ptr(3)

	for result := range claude.Query(ctx,
		"Use the Write tool (not Bash) to create /tmp/sdk_demo.txt containing 'generated by SDK'.", opts2) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}

	// ── 2c. bypassPermissions — everything silently approved ──────────────────
	// WARNING: only use inside a sandbox / container with no sensitive data.
	fmt.Println("\n--- 2c. bypassPermissions (all tools auto-approved) ---")
	opts3 := claude.DefaultAgentOptions()
	opts3.PermissionMode = claude.PermissionModeBypassPermissions
	opts3.MaxTurns = claude.Ptr(5)

	for result := range claude.Query(ctx,
		"Run: echo 'bypass demo' > /tmp/bypass_demo.txt and then read it back.", opts3) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// ─── Example 3: Tools / ToolsPreset ─────────────────────────────────────────
//
// The Tools field accepts several forms to control which tools Claude may use:
//
//   - []string      — explicit allow-list, e.g. []string{"Bash", "Read"}
//   - string        — a single tool name
//   - *ToolsPreset  — a named preset defined by the CLI
//     common presets: "none", "computer_use", "bash_only"
//
// AllowedTools and DisallowedTools provide additional fine-grained control
// layered on top of the Tools selection.
//
// Use case: restrict Claude to read-only tools in production; or enable the
// "computer_use" preset for GUI automation tasks.
func exampleTools() {
	fmt.Println("=== Example 3: Tools ===")

	ctx := context.Background()

	// ── 3a. Explicit allow-list ───────────────────────────────────────────────
	fmt.Println("--- 3a. explicit allow-list: Read + Glob only ---")
	opts := claude.DefaultAgentOptions()
	opts.Tools = []string{"Read", "Glob"}
	opts.PermissionMode = claude.PermissionModeBypassPermissions
	opts.MaxTurns = claude.Ptr(2)

	for result := range claude.Query(ctx,
		"List the Go files in the current directory (use Glob, not Bash).", opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}

	// ── 3b. ToolsPreset — "none" disables all tools ───────────────────────────
	// When no tools are available Claude must answer from knowledge alone.
	// This is useful for pure-text generation tasks where tool calls would
	// be wasteful or undesirable.
	fmt.Println("\n--- 3b. ToolsPreset 'none' (text-only, no tools) ---")
	opts2 := claude.DefaultAgentOptions()
	opts2.Tools = &claude.ToolsPreset{Preset: "none"}
	opts2.MaxTurns = claude.Ptr(1)

	for result := range claude.Query(ctx,
		"What is the capital of France? Answer in one sentence.", opts2) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}

	// ── 3c. AllowedTools vs DisallowedTools ───────────────────────────────────
	// AllowedTools is an additional filter on top of Tools.
	// DisallowedTools removes specific tools from whatever set is active.
	fmt.Println("\n--- 3c. DisallowedTools (everything except Write) ---")
	opts3 := claude.DefaultAgentOptions()
	opts3.DisallowedTools = []string{"Bash", "Edit", "Read", "Glob"}
	opts3.PermissionMode = claude.PermissionModeBypassPermissions
	opts3.MaxTurns = claude.Ptr(2)

	for result := range claude.Query(ctx,
		"Use the Write tool to create /tmp/tools_demo.txt with content 'hello'.", opts3) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// ─── helpers ──────────────────────────────────────────────────────────────────

func printMessage(msg claude.Message) {
	switch m := msg.(type) {
	case *claude.AssistantMessage:
		for _, block := range m.Content {
			switch b := block.(type) {
			case claude.TextBlock:
				fmt.Print(b.Text)
			case claude.ToolUseBlock:
				fmt.Printf("\n[tool] %s %v\n", b.Name, b.Input)
			}
		}
	case *claude.ResultMessage:
		fmt.Println()
		fmt.Printf("\n[done] turns=%d is_error=%v\n", m.NumTurns, m.IsError)
		if m.TotalCostUSD != nil {
			fmt.Printf("[cost] $%.5f\n", *m.TotalCostUSD)
		}
	}
}
