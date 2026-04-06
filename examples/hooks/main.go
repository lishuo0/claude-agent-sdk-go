// hooks demonstrates how to intercept tool calls with PreToolUse hooks.
//
// This example uses the typed ParsePreToolUseInput helper (added in the SDK)
// instead of accessing raw map keys directly.  The typed struct gives
// compile-time field names, IDE auto-complete, and removes the need for
// repeated type assertions on every field.
//
// Run:
//
//	go run ./examples/hooks
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	// ── PreToolUse hook using the typed ParsePreToolUseInput helper ──────────
	//
	// The raw `input` map passed to every HookCallback contains all hook
	// context fields.  ParsePreToolUseInput decodes them into a struct so you
	// don't have to write type assertions by hand.
	preToolHook := func(input map[string]any, toolUseID *string, _ claude.HookContext) (map[string]any, error) {
		parsed := claude.ParsePreToolUseInput(input)

		fmt.Printf("[hook] PreToolUse: tool=%s session=%s\n",
			parsed.ToolName, parsed.SessionID)

		// Block any Bash call that contains "rm " (note: simple prefix check
		// is for demo purposes only — use a proper allow-list in production).
		if parsed.ToolName == "Bash" {
			cmd, _ := parsed.ToolInput["command"].(string)
			if strings.HasPrefix(strings.TrimSpace(cmd), "rm") {
				fmt.Printf("[hook] Blocking dangerous command: %q\n", cmd)
				return claude.HookOutput{
					Decision:      "block",
					SystemMessage: "rm commands are not allowed by the pre-tool hook",
				}.ToMap(), nil
			}
		}

		// Approve all other tools.
		return claude.HookOutput{Decision: "approve"}.ToMap(), nil
	}

	// ── PostToolUse hook — log successful results ────────────────────────────
	postToolHook := func(input map[string]any, _ *string, _ claude.HookContext) (map[string]any, error) {
		parsed := claude.ParsePostToolUseInput(input)
		fmt.Printf("[hook] PostToolUse OK: tool=%s\n", parsed.ToolName)
		return nil, nil
	}

	// ── PostToolUseFailure hook — log errors ─────────────────────────────────
	// PostToolUse and PostToolUseFailure are separate events; only the failure
	// variant carries an Error field.
	postToolFailureHook := func(input map[string]any, _ *string, _ claude.HookContext) (map[string]any, error) {
		parsed := claude.ParsePostToolUseFailureInput(input)
		fmt.Printf("[hook] PostToolUse FAILED: tool=%s err=%s\n", parsed.ToolName, parsed.Error)
		return nil, nil
	}

	opts := claude.DefaultAgentOptions()
	opts.PermissionMode = claude.PermissionModeBypassPermissions
	opts.MaxTurns = claude.Ptr(3)
	opts.Hooks = map[claude.HookEvent][]claude.HookMatcher{
		claude.HookEventPreToolUse: {
			{Hooks: []claude.HookCallback{preToolHook}},
		},
		claude.HookEventPostToolUse: {
			{Hooks: []claude.HookCallback{postToolHook}},
		},
		claude.HookEventPostToolUseFailure: {
			{Hooks: []claude.HookCallback{postToolFailureHook}},
		},
	}

	ctx := context.Background()

	fmt.Println("=== Allowed command (ls) ===")
	runQuery(ctx, "List the files in /tmp using the Bash tool. Use only ls, not rm.", opts)

	fmt.Println("\n=== Blocked command (rm) ===")
	runQuery(ctx, "Try to run: rm -rf /tmp/nonexistent_sdk_demo", opts)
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
				if tb, ok := block.(claude.TextBlock); ok {
					fmt.Print(tb.Text)
				}
			}
		case *claude.ResultMessage:
			fmt.Printf("\n[done] turns=%d is_error=%v\n", msg.NumTurns, msg.IsError)
		}
	}
}
