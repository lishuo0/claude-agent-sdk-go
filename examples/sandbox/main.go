// sandbox demonstrates how to use SandboxSettings to confine Claude's Bash
// tool execution at the OS level.
//
// SandboxSettings works alongside PermissionMode: PermissionMode decides
// whether Claude asks before running a tool; Sandbox enforces OS-level
// restrictions on what the tool can actually do, regardless of permission
// decisions.
//
//	PermissionMode = bypassPermissions   →  no human prompt, Claude acts freely
//	Sandbox.Enabled = true               →  kernel enforces hard limits
//
// Three sub-examples are provided:
//
//  1. basic      — enable sandbox with default restrictions
//  2. network    — allow local port binding but block external network
//  3. exclusions — trust specific commands (git, go) and run them unsandboxed
//
// Run:
//
//	go run ./examples/sandbox
//	go run ./examples/sandbox basic
//	go run ./examples/sandbox network
//	go run ./examples/sandbox exclusions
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
	case "basic", "":
		exampleBasic()
	case "network":
		exampleNetwork()
	case "exclusions":
		exampleExclusions()
	default:
		fmt.Fprintf(os.Stderr, "unknown example %q\n", arg)
		fmt.Fprintln(os.Stderr, "usage: go run ./examples/sandbox [basic|network|exclusions]")
		os.Exit(1)
	}
}

// ─── Example 1: basic sandbox ────────────────────────────────────────────────
//
// Enable the sandbox with minimal configuration.
//
// AutoAllowBashIfSandboxed = true ensures the Bash tool is available inside
// the sandbox. Without it the sandbox would be enabled but Claude could not
// run any shell commands at all — making it useless.
//
// Use case: automated CI tasks where you want Claude to read/write files in
// the working directory but prevent it from touching the rest of the system.
func exampleBasic() {
	fmt.Println("=== Example 1: basic sandbox ===")

	opts := claude.DefaultAgentOptions()

	// bypassPermissions removes interactive prompts so the pipeline runs
	// unattended. The sandbox provides the actual safety boundary.
	opts.PermissionMode = claude.PermissionModeBypassPermissions

	opts.Sandbox = &claude.SandboxSettings{
		Enabled: true,
		// Without this flag, enabling the sandbox also disables Bash.
		AutoAllowBashIfSandboxed: true,
	}

	opts.MaxTurns = claude.Ptr(3)

	ctx := context.Background()
	fmt.Println("Claude is running inside a sandbox — file system and network are restricted.")

	for result := range claude.Query(ctx,
		"List the files in the current directory, then try to write /tmp/sandbox_test.txt. "+
			"Report what succeeded and what was blocked.",
		opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// ─── Example 2: network-restricted sandbox ───────────────────────────────────
//
// Allow Claude to bind local ports (e.g. start a test HTTP server) but block
// all outbound connections to the external internet.
//
// Use case: running integration tests that need a local server but must not
// phone home or exfiltrate data.
func exampleNetwork() {
	fmt.Println("=== Example 2: network-restricted sandbox ===")

	opts := claude.DefaultAgentOptions()
	opts.PermissionMode = claude.PermissionModeBypassPermissions

	opts.Sandbox = &claude.SandboxSettings{
		Enabled:                  true,
		AutoAllowBashIfSandboxed: true,

		Network: &claude.SandboxNetworkConfig{
			// Claude can start local servers (listen on 127.0.0.1:*)
			AllowLocalBinding: true,

			// Allow Unix domain sockets — needed for Docker, databases, etc.
			AllowAllUnixSockets: true,

			// Route outbound HTTP through a local proxy instead of direct internet.
			// The proxy can enforce allowlists, log requests, or simply block all traffic.
			// Set to nil to block outbound HTTP entirely.
			HttpProxyPort: claude.Ptr(8080),
		},

		// Ignore sandbox violations from known safe paths/hosts so they
		// don't surface as errors in the output.
		IgnoreViolations: &claude.SandboxIgnoreViolations{
			File:    []string{"/tmp"},          // writes to /tmp won't raise violations
			Network: []string{"127.0.0.1"},     // loopback connections are expected
		},
	}

	opts.MaxTurns = claude.Ptr(3)

	ctx := context.Background()
	fmt.Println("Claude can bind local ports but cannot reach the external internet.")

	for result := range claude.Query(ctx,
		"Start a minimal HTTP server on port 18080, send one request to it with curl, "+
			"then stop it. Then try to curl https://example.com and report what happens.",
		opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// ─── Example 3: trusted command exclusions ───────────────────────────────────
//
// Most commands run inside the sandbox, but a specific allowlist of trusted
// commands runs directly on the host without sandboxing.
//
// Use case: CI pipelines where git and go toolchain commands are trusted
// (they come from your controlled environment), but you want arbitrary shell
// one-liners to remain sandboxed.
func exampleExclusions() {
	fmt.Println("=== Example 3: trusted command exclusions ===")

	opts := claude.DefaultAgentOptions()
	opts.PermissionMode = claude.PermissionModeBypassPermissions

	opts.Sandbox = &claude.SandboxSettings{
		Enabled:                  true,
		AutoAllowBashIfSandboxed: true,

		// These command prefixes bypass the sandbox and run on the host directly.
		// Claude Code matches the start of the shell command string against each entry.
		ExcludedCommands: []string{
			"git",     // git status, git log, git diff, …
			"go test", // go test ./..., go test -run …
			"go build",
		},

		// If the host OS does not support sandboxing (e.g. older Linux kernels
		// without seccomp), still allow commands to run rather than failing hard.
		AllowUnsandboxedCommands: true,

		// Nested processes spawned by sandboxed commands use a lighter policy.
		EnableWeakerNestedSandbox: true,
	}

	opts.MaxTurns = claude.Ptr(4)

	ctx := context.Background()
	fmt.Println("git and go commands run unsandboxed; everything else is restricted.")

	for result := range claude.Query(ctx,
		"Run 'git status' and 'go build ./...', then try 'curl https://example.com'. "+
			"Report which commands succeeded and which were blocked.",
		opts) {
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
