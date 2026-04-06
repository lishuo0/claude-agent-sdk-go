// typed_hooks demonstrates all hook event types using the typed Parse* helpers
// introduced alongside the bug fixes.
//
// Instead of accessing the raw input map with type assertions, each hook uses
// the appropriate ParseXxxInput function to get a strongly-typed struct.  This
// eliminates boilerplate and makes it easy to add IDE-navigable hook logic.
//
// Hook events covered:
//   - PreToolUse           (ParsePreToolUseInput)
//   - PostToolUse          (ParsePostToolUseInput)
//   - PostToolUseFailure   (ParsePostToolUseFailureInput)
//   - UserPromptSubmit     (ParseUserPromptSubmitInput)
//   - Stop                 (ParseStopInput)
//
// Run:
//
//	go run ./examples/typed_hooks
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	ctx := context.Background()

	opts := claude.DefaultAgentOptions()
	opts.PermissionMode = claude.PermissionModeBypassPermissions
	opts.MaxTurns = claude.Ptr(3)
	opts.Hooks = map[claude.HookEvent][]claude.HookMatcher{
		// ── PreToolUse ────────────────────────────────────────────────────────
		// Runs before every tool call.  Return "block" to prevent execution.
		// Return "approve" (or nil) to allow.
		// Return "approve" with updatedInput to modify the tool arguments.
		claude.HookEventPreToolUse: {{
			Hooks: []claude.HookCallback{preToolUseHook},
		}},

		// ── PostToolUse ───────────────────────────────────────────────────────
		// Runs after a tool call succeeds.  ToolResponse contains the result.
		claude.HookEventPostToolUse: {{
			Hooks: []claude.HookCallback{postToolUseHook},
		}},

		// ── PostToolUseFailure ────────────────────────────────────────────────
		// Runs when a tool call returns an error or is interrupted.
		claude.HookEventPostToolUseFailure: {{
			Hooks: []claude.HookCallback{postToolUseFailureHook},
		}},

		// ── UserPromptSubmit ──────────────────────────────────────────────────
		// Runs when the user submits a new prompt.  Can be used to sanitise or
		// log the input before it reaches the model.
		claude.HookEventUserPromptSubmit: {{
			Hooks: []claude.HookCallback{userPromptSubmitHook},
		}},

		// ── Stop ──────────────────────────────────────────────────────────────
		// Runs when the agent decides to stop.  Can be used for cleanup or to
		// veto the stop decision (return continue_:true to keep going).
		claude.HookEventStop: {{
			Hooks: []claude.HookCallback{stopHook},
		}},
	}

	for result := range claude.Query(ctx,
		"List files in /tmp using Bash, then summarise what you see.", opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			os.Exit(1)
		}
		switch msg := result.Message.(type) {
		case *claude.AssistantMessage:
			for _, b := range msg.Content {
				if tb, ok := b.(claude.TextBlock); ok {
					fmt.Print(tb.Text)
				}
			}
		case *claude.ResultMessage:
			fmt.Printf("\n[done] turns=%d is_error=%v\n", msg.NumTurns, msg.IsError)
		}
	}
}

// ─── hook implementations ─────────────────────────────────────────────────────

func preToolUseHook(raw map[string]any, _ *string, _ claude.HookContext) (map[string]any, error) {
	h := claude.ParsePreToolUseInput(raw)

	fmt.Printf("[pre-tool]  tool=%-12s session=%s\n", h.ToolName, h.SessionID)

	// Example policy: block any Bash command that tries to delete files.
	if h.ToolName == "Bash" {
		cmd, _ := h.ToolInput["command"].(string)
		if strings.Contains(cmd, "rm ") || strings.Contains(cmd, "rmdir ") {
			fmt.Printf("[pre-tool]  BLOCKING destructive command: %q\n", cmd)
			return claude.HookOutput{
				Decision:      "block",
				SystemMessage: "Destructive commands (rm/rmdir) are not permitted.",
			}.ToMap(), nil
		}
	}

	return claude.HookOutput{Decision: "approve"}.ToMap(), nil
}

func postToolUseHook(raw map[string]any, _ *string, _ claude.HookContext) (map[string]any, error) {
	h := claude.ParsePostToolUseInput(raw)

	// ToolResponse contains the raw output; truncate for display.
	resp := fmt.Sprintf("%v", h.ToolResponse)
	if len(resp) > 80 {
		resp = resp[:80] + "…"
	}
	fmt.Printf("[post-tool] tool=%-12s response=%s\n", h.ToolName, resp)
	return nil, nil
}

func postToolUseFailureHook(raw map[string]any, _ *string, _ claude.HookContext) (map[string]any, error) {
	h := claude.ParsePostToolUseFailureInput(raw)
	fmt.Printf("[post-fail] tool=%-12s error=%q interrupt=%v\n",
		h.ToolName, h.Error, h.IsInterrupt)
	return nil, nil
}

func userPromptSubmitHook(raw map[string]any, _ *string, _ claude.HookContext) (map[string]any, error) {
	h := claude.ParseUserPromptSubmitInput(raw)

	prompt := h.Prompt
	if len(prompt) > 60 {
		prompt = prompt[:60] + "…"
	}
	fmt.Printf("[prompt]    %q (cwd=%s)\n", prompt, h.Cwd)

	// Example: prepend a hidden instruction (useful for guardrails).
	// Returning nil means: use the original prompt unchanged.
	return nil, nil
}

func stopHook(raw map[string]any, _ *string, _ claude.HookContext) (map[string]any, error) {
	h := claude.ParseStopInput(raw)
	// StopHookActive is true when the stop was triggered by a hook decision
	// rather than the model itself.
	fmt.Printf("[stop]      stop_hook_active=%v permission_mode=%s\n",
		h.StopHookActive, h.PermissionMode)

	// Returning nil (or an empty map) lets the stop proceed normally.
	// To veto the stop and keep the agent running, return:
	//   HookOutput{Continue: claude.Ptr(true)}.ToMap()
	return nil, nil
}
