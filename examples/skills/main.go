// skills demonstrates two ways to make custom slash-command skills available
// to the Claude Code agent when called through the SDK.
//
// Skills are markdown files stored under a .claude/commands/ directory.
// When the agent receives a prompt that starts with "/" (e.g. "/commit"),
// it executes the matching skill file.
//
// Two mechanisms are shown:
//
//  1. setting_sources – load skills from the project's own .claude/commands/
//  2. plugin dir      – load skills from an isolated, portable plugin directory
//
// To see how skills are wired into a sub-agent, see examples/sub_agent (skill sub-example).
//
// Run: go run ./examples/skills
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	switch arg := firstArg(); arg {
	case "setting-sources", "":
		exampleSettingSources()
	case "plugin":
		examplePlugin()
	default:
		fmt.Fprintf(os.Stderr, "unknown example %q\n", arg)
		fmt.Fprintln(os.Stderr, "usage: go run ./examples/skills [setting-sources|plugin]")
		os.Exit(1)
	}
}

// ─── Example 1: setting_sources ──────────────────────────────────────────────
//
// The simplest way. Skills live in the project's .claude/commands/ directory.
// The SettingSources field controls which directories Claude Code reads
// settings (and therefore skills) from.
//
// Skills directory layout expected in this example:
//
//	<cwd>/
//	  .claude/
//	    commands/
//	      commit.md        ← /commit skill
//	      review-pr.md     ← /review-pr skill
//
// When setting_sources is empty (the SDK default), NO settings are loaded and
// NO skills are available.  You must explicitly opt in.
func exampleSettingSources() {
	fmt.Println("=== Example 1: load skills via SettingSources ===")

	// Point Cwd at the directory whose .claude/commands/ holds your skills.
	// Here we use the SDK repo root as an illustration; replace with your path.
	cwd, _ := os.Getwd()

	opts := claude.DefaultAgentOptions()
	opts.Cwd = &cwd
	opts.SettingSources = []claude.SettingSource{
		claude.SettingSourceProject, // loads .claude/commands/ from Cwd
		claude.SettingSourceUser,    // also loads ~/.claude/commands/
	}
	// Optional: restrict to 1 turn so the demo finishes quickly
	opts.MaxTurns = claude.Ptr(1)

	ctx := context.Background()

	// The prompt starts with "/" to invoke a skill by name.
	// Claude Code will look for .claude/commands/commit.md and execute it.
	fmt.Println("Invoking /commit skill (requires git repo in Cwd)…")

	for result := range claude.Query(ctx, "/commit", opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// ─── Example 2: plugin directory ─────────────────────────────────────────────
//
// A plugin is a self-contained directory you ship alongside your application.
// It does not require modifying the user's ~/.claude/ or project .claude/.
//
// Plugin directory layout:
//
//	my-plugin/
//	  .claude-plugin/
//	    plugin.json          ← plugin manifest (name, version, …)
//	  commands/
//	    summarise.md         ← /summarise skill
//	    review.md            ← /review skill
//
// Use this when you want to distribute skills with your application without
// touching the user's existing Claude Code configuration.
func examplePlugin() {
	fmt.Println("=== Example 2: load skills via Plugin directory ===")

	// Build the path to the bundled plugin directory.
	// In a real application this would be relative to the binary or embed.FS.
	pluginDir := filepath.Join("examples", "skills", "my-plugin")
	abs, err := filepath.Abs(pluginDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve path: %v\n", err)
		os.Exit(1)
	}

	if _, err := os.Stat(abs); os.IsNotExist(err) {
		fmt.Printf("Plugin directory not found at %s\n", abs)
		fmt.Println("Creating it now as a demonstration…")
		createDemoPlugin(abs)
	}

	opts := claude.DefaultAgentOptions()
	opts.Plugins = []claude.SdkPluginConfig{
		{Type: "local", Path: abs},
	}
	opts.MaxTurns = claude.Ptr(1)

	ctx := context.Background()

	fmt.Printf("Plugin loaded from: %s\n\n", abs)
	fmt.Println("Invoking /greet skill from plugin…")

	for result := range claude.Query(ctx, "/greet", opts) {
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
	case *claude.SystemMessage:
		if m.Subtype == "init" {
			if cmds, ok := m.Data["slash_commands"].([]any); ok && len(cmds) > 0 {
				fmt.Printf("[init] available slash commands: %v\n\n", cmds)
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

// createDemoPlugin writes a minimal plugin directory so the example can run
// even if the user hasn't pre-created it.
func createDemoPlugin(dir string) {
	manifestDir := filepath.Join(dir, ".claude-plugin")
	commandsDir := filepath.Join(dir, "commands")
	_ = os.MkdirAll(manifestDir, 0o755)
	_ = os.MkdirAll(commandsDir, 0o755)

	manifest := `{
  "name": "demo-plugin",
  "description": "Demo plugin bundled with claude-agent-sdk-go examples",
  "version": "1.0.0"
}
`
	greetSkill := `# Greet Command

Greet the user warmly. Tell them that this greeting was delivered by a custom
skill loaded through a local plugin configured via the Go SDK Plugins option.
Explain in one sentence how the Plugins field works.
`
	_ = os.WriteFile(filepath.Join(manifestDir, "plugin.json"), []byte(manifest), 0o644)
	_ = os.WriteFile(filepath.Join(commandsDir, "greet.md"), []byte(greetSkill), 0o644)

	fmt.Printf("Created demo plugin at %s\n\n", dir)
}

func firstArg() string {
	if len(os.Args) > 1 {
		return os.Args[1]
	}
	return ""
}
