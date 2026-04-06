// sub_agent demonstrates how to define and use named sub-agents via AgentOptions.Agents.
//
// The main agent can spawn sub-agents using the built-in Agent tool. Each
// sub-agent runs in its own isolated context with its own:
//
//   - system prompt / persona
//   - restricted toolset
//   - independent turn budget
//   - optional model override
//   - optional permission mode
//   - optional skills (slash-command) access
//
// Three sub-examples are provided:
//
//  1. basic      — two sub-agents with different tool restrictions
//  2. model      — sub-agents using different models (orchestrator vs worker)
//  3. skill      — sub-agent that can invoke slash-command skills
//
// Run:
//
//	go run ./examples/sub_agent
//	go run ./examples/sub_agent basic
//	go run ./examples/sub_agent model
//	go run ./examples/sub_agent skill
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	arg := ""
	if len(os.Args) > 1 {
		arg = os.Args[1]
	}
	switch arg {
	case "basic", "":
		exampleBasic()
	case "model":
		exampleModelOverride()
	case "skill":
		exampleSkillAgent()
	default:
		fmt.Fprintf(os.Stderr, "unknown example %q\n", arg)
		fmt.Fprintln(os.Stderr, "usage: go run ./examples/sub_agent [basic|model|skill]")
		os.Exit(1)
	}
}

// ─── Example 1: basic ────────────────────────────────────────────────────────
//
// Two sub-agents with different tool restrictions:
//
//   - code-reviewer  read-only (Read/Glob/Grep), cannot write or run Bash
//   - doc-writer     can read and write Markdown, cannot run Bash
//
// The main agent orchestrates them: first reviews, then writes a summary.
func exampleBasic() {
	fmt.Println("=== Example 1: basic sub-agents ===")

	ctx := context.Background()
	cwd, _ := os.Getwd()

	opts := claude.DefaultAgentOptions()
	opts.Cwd = &cwd
	opts.MaxTurns = claude.Ptr(10)

	opts.Agents = map[string]claude.AgentDefinition{
		"code-reviewer": {
			// Description tells the main agent when to pick this sub-agent.
			Description: "Reviews Go source files for bugs and style issues. Read-only.",
			Prompt: "You are a senior Go code reviewer. " +
				"Identify bugs, style violations, and improvement opportunities. " +
				"Output one finding per line prefixed with [BUG], [STYLE], or [IMPROVE].",
			// Restrict to read-only tools; explicitly deny write tools.
			Tools:           []string{"Read", "Glob", "Grep"},
			DisallowedTools: []string{"Bash", "Edit", "Write"},
			MaxTurns:        claude.Ptr(3),
			// No human present to answer prompts inside this sub-agent.
			PermissionMode: permMode(claude.PermissionModeBypassPermissions),
		},

		"doc-writer": {
			Description: "Writes or updates Markdown documentation based on findings.",
			Prompt: "You are a technical writer specialising in Go. " +
				"Write clear, concise Markdown. Use fenced code blocks for all code.",
			Tools:    []string{"Read", "Glob", "Write", "Edit"},
			MaxTurns: claude.Ptr(5),
		},
	}

	for result := range claude.Query(ctx,
		"Use the code-reviewer agent to review claude.go, "+
			"then ask the doc-writer agent to write /tmp/review_summary.md "+
			"with a summary of the findings.",
		opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// ─── Example 2: model override ───────────────────────────────────────────────
//
// Use a powerful model for the orchestrator and a cheaper/faster model for
// worker sub-agents that do repetitive or lower-stakes tasks.
func exampleModelOverride() {
	fmt.Println("=== Example 2: sub-agents with different models ===")

	ctx := context.Background()
	cwd, _ := os.Getwd()

	opts := claude.DefaultAgentOptions()
	opts.Cwd = &cwd
	// Main agent uses default (most capable) model.
	opts.MaxTurns = claude.Ptr(8)

	opts.Agents = map[string]claude.AgentDefinition{
		// Haiku is faster and cheaper — suitable for mechanical tasks like
		// formatting, summarisation, and boilerplate generation.
		"formatter": {
			Description: "Reformats Go source files according to project style rules.",
			Prompt:      "You are a Go formatter. Apply gofmt-style formatting and nothing else.",
			Tools:       []string{"Read", "Edit"},
			MaxTurns:    claude.Ptr(3),
			Model:       claude.Ptr("claude-haiku-4-5-20251001"),
			PermissionMode: permMode(claude.PermissionModeBypassPermissions),
		},

		// Opus stays at the default (set by main opts) — used for tasks that
		// need deeper reasoning. Omitting Model means the sub-agent inherits
		// whatever model the CLI defaults to.
		"architect": {
			Description: "Analyses architecture and proposes high-level refactors.",
			Prompt: "You are a software architect. " +
				"Think deeply about design trade-offs before proposing changes. " +
				"Output a structured proposal with Motivation, Proposal, and Risks sections.",
			Tools:    []string{"Read", "Glob", "Grep"},
			MaxTurns: claude.Ptr(5),
			// Model omitted → inherits CLI default
		},
	}

	for result := range claude.Query(ctx,
		"Ask the architect agent to analyse the package structure of this repo, "+
			"then ask the formatter agent to tidy up claude.go.",
		opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// ─── Example 3: sub-agent with skills ────────────────────────────────────────
//
// Skills are slash-command Markdown files loaded from .claude/commands/.
// AgentDefinition.Skills restricts which skills the sub-agent may invoke.
// The skill files must be on disk (via SettingSources or Plugins) for this
// to work; here we create a minimal demo skill automatically.
func exampleSkillAgent() {
	fmt.Println("=== Example 3: sub-agent with skills ===")

	ctx := context.Background()
	cwd, _ := os.Getwd()

	// Create a minimal .claude/commands/summarise.md skill for the demo.
	skillPath := filepath.Join(cwd, ".claude", "commands", "summarise.md")
	ensureSkillFile(skillPath)

	opts := claude.DefaultAgentOptions()
	opts.Cwd = &cwd
	// Load project skills so the skill files are visible to the CLI.
	opts.SettingSources = []claude.SettingSource{claude.SettingSourceProject}
	opts.MaxTurns = claude.Ptr(6)

	opts.Agents = map[string]claude.AgentDefinition{
		"summariser": {
			Description: "Summarises text using the /summarise skill.",
			Prompt:      "You are a summarisation assistant. Use your /summarise skill.",
			// Skills lists the skill names (without the leading /) this sub-agent may use.
			Skills:   []string{"summarise"},
			Tools:    []string{"Read"},
			MaxTurns: claude.Ptr(2),
		},
	}

	fmt.Printf("Skill file: %s\n\n", skillPath)

	for result := range claude.Query(ctx,
		"Ask the summariser agent to summarise the README.md file in the current directory.",
		opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// ensureSkillFile creates a minimal skill file if it does not already exist.
func ensureSkillFile(path string) {
	if _, err := os.Stat(path); err == nil {
		return // already exists
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	content := `# Summarise

Read the file or text provided by the user and produce a concise bullet-point
summary (5 bullets maximum). Each bullet should be one sentence.
`
	_ = os.WriteFile(path, []byte(content), 0o644)
	fmt.Printf("Created demo skill at %s\n\n", path)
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
	case *claude.SystemMessage:
		if m.Subtype == "init" {
			if cmds, ok := m.Data["slash_commands"].([]any); ok && len(cmds) > 0 {
				fmt.Printf("[init] available skills: %v\n\n", cmds)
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

// permMode is a helper that converts a PermissionMode constant to *PermissionMode.
func permMode(m claude.PermissionMode) *claude.PermissionMode { return &m }
