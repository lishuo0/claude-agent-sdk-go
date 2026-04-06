// tool_permission demonstrates a CanUseTool callback for fine-grained
// permission control over which tools the agent may invoke.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	// Allow read-only Bash commands; deny write operations.
	canUseTool := func(toolName string, input map[string]any, ctx claude.ToolPermissionContext) (claude.PermissionResult, error) {
		if toolName != "Bash" {
			return claude.PermissionResultAllow{}, nil
		}
		cmd, _ := input["command"].(string)

		writeOps := []string{"rm ", "mv ", "cp ", "mkdir ", "rmdir ", "chmod ", "chown ", ">"}
		for _, op := range writeOps {
			if strings.Contains(cmd, op) {
				fmt.Printf("[permission] Denying write command: %s\n", cmd)
				return claude.PermissionResultDeny{
					Message: fmt.Sprintf("write operations not permitted (blocked: %q)", cmd),
				}, nil
			}
		}
		fmt.Printf("[permission] Allowing: %s\n", cmd)
		return claude.PermissionResultAllow{}, nil
	}

	opts := claude.DefaultAgentOptions()
	opts.CanUseTool = canUseTool

	ctx := context.Background()
	for result := range claude.Query(ctx, "Show me the contents of the current directory.", opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			os.Exit(1)
		}

		switch msg := result.Message.(type) {
		case *claude.AssistantMessage:
			for _, block := range msg.Content {
				if tb, ok := block.(claude.TextBlock); ok {
					fmt.Print(tb.Text)
				}
			}
		case *claude.ResultMessage:
			fmt.Println()
			fmt.Printf("\n[done] turns=%d\n", msg.NumTurns)
		}
	}
}
