// context_limits demonstrates how to monitor context window usage and
// interrupt a running turn when usage crosses a threshold.
//
// Key APIs shown:
//   - ClaudeClient.GetContextUsage  — live token breakdown
//   - ClaudeClient.Interrupt        — cancel the current agent turn
//   - ClaudeClient.SetModel         — switch model mid-session
//   - ReceiveMessages vs ReceiveResponse — full stream vs single-turn
//
// Run:
//
//	go run ./examples/context_limits
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	arg := ""
	if len(os.Args) > 1 {
		arg = os.Args[1]
	}
	switch arg {
	case "usage", "":
		exampleContextUsage()
	case "interrupt":
		exampleInterrupt()
	default:
		fmt.Fprintf(os.Stderr, "unknown sub-command %q\n", arg)
		fmt.Fprintln(os.Stderr, "usage: go run ./examples/context_limits [usage|interrupt]")
		os.Exit(1)
	}
}

// ─── Example 1: GetContextUsage ──────────────────────────────────────────────
//
// GetContextUsage returns a live snapshot of how many tokens are in the
// current context window, broken down by category (tools, memory, etc.).
//
// Use case: display a progress bar in a TUI; warn before auto-compact fires;
// decide whether to switch to a larger-context model.
func exampleContextUsage() {
	fmt.Println("=== Example 1: GetContextUsage ===")

	ctx := context.Background()

	opts := claude.DefaultAgentOptions()
	opts.PermissionMode = claude.PermissionModeBypassPermissions

	client := claude.NewClient(opts)
	if err := client.Connect(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "connect: %v\n", err)
		os.Exit(1)
	}
	defer client.Disconnect()

	// Send a couple of messages to build up some context.
	turns := []string{
		"Write a short Go function that reverses a string.",
		"Now add a unit test for that function.",
	}

	for i, prompt := range turns {
		fmt.Printf("\n--- Turn %d: %q ---\n", i+1, prompt)
		if err := client.Query(ctx, prompt); err != nil {
			fmt.Fprintf(os.Stderr, "query: %v\n", err)
			os.Exit(1)
		}

		for result := range client.ReceiveResponse(ctx) {
			if result.Err != nil {
				fmt.Fprintf(os.Stderr, "receive: %v\n", result.Err)
				os.Exit(1)
			}
			if msg, ok := result.Message.(*claude.AssistantMessage); ok {
				for _, b := range msg.Content {
					if tb, ok := b.(claude.TextBlock); ok {
						fmt.Print(tb.Text)
					}
				}
			}
		}

		// Print current context usage after each turn.
		usage, err := client.GetContextUsage(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "GetContextUsage: %v\n", err)
			continue
		}
		fmt.Printf("\n\n[context] %d / %d tokens (%.1f%%)\n",
			usage.TotalTokens, usage.MaxTokens, usage.Percentage)
		for _, cat := range usage.Categories {
			fmt.Printf("  %-20s %d tokens\n", cat.Name, cat.Tokens)
		}

		// Example threshold check: warn if over 50%.
		if usage.Percentage > 50 {
			fmt.Println("[context] WARNING: over 50% of context used — consider compacting")
		}
	}
}

// ─── Example 2: Interrupt ────────────────────────────────────────────────────
//
// Interrupt cancels the currently running agent turn.  The CLI stops calling
// tools and returns a result with stop_reason="interrupt".
//
// Use case: user presses Ctrl-C in a TUI; a watchdog detects a stuck tool;
// a budget guard kicks in.
func exampleInterrupt() {
	fmt.Println("=== Example 2: Interrupt ===")

	ctx := context.Background()

	opts := claude.DefaultAgentOptions()
	opts.PermissionMode = claude.PermissionModeBypassPermissions
	// Many turns so the task runs long enough for us to interrupt it.
	opts.MaxTurns = claude.Ptr(20)

	client := claude.NewClient(opts)
	if err := client.Connect(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "connect: %v\n", err)
		os.Exit(1)
	}
	defer client.Disconnect()

	// Start a long-running task.
	longTask := "Write 10 different Go utility functions, each with a unit test, " +
		"one at a time using the Bash tool to create the files."
	if err := client.Query(ctx, longTask); err != nil {
		fmt.Fprintf(os.Stderr, "query: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("Task started. Will interrupt after 3 seconds...")

	// Interrupt after a short delay — simulates a user pressing Ctrl-C.
	go func() {
		time.Sleep(3 * time.Second)
		fmt.Println("\n[interrupt] Sending interrupt signal...")
		if err := client.Interrupt(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "[interrupt] error: %v\n", err)
		}
	}()

	for result := range client.ReceiveMessages(ctx) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			break
		}
		switch msg := result.Message.(type) {
		case *claude.AssistantMessage:
			for _, b := range msg.Content {
				switch block := b.(type) {
				case claude.TextBlock:
					fmt.Print(block.Text)
				case claude.ToolUseBlock:
					fmt.Printf("\n[tool] %s\n", block.Name)
				}
			}
		case *claude.ResultMessage:
			fmt.Printf("\n[result] stop_reason=%v is_error=%v turns=%d\n",
				deref(msg.StopReason), msg.IsError, msg.NumTurns)
			if msg.StopReason != nil && *msg.StopReason == "interrupt" {
				fmt.Println("[result] Turn was successfully interrupted.")
			}
			return
		}
	}
}

func deref(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}
