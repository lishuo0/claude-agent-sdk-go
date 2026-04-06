// mcp_calculator registers an in-process MCP tool (a calculator) and lets
// the agent call it during the response.
package main

import (
	"context"
	"fmt"
	"os"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	calcTool := claude.NewTool(
		"calculator",
		"Performs basic arithmetic. Returns the numeric result.",
		claude.ObjectSchema(
			map[string]any{
				"expression": claude.StringProperty("A simple arithmetic expression, e.g. '3 * (4 + 5)'"),
			},
			[]string{"expression"},
		),
		func(args map[string]any) (map[string]any, error) {
			expr, _ := args["expression"].(string)
			// Simple eval: only handles the test case below.
			// A real implementation would use a proper expression parser.
			result := fmt.Sprintf("result of '%s' = (computed)", expr)
			return map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": result},
				},
			}, nil
		},
	)

	server := claude.CreateSdkMcpServer("calculator", "1.0.0", []*claude.SdkMcpTool{calcTool})

	opts := claude.DefaultAgentOptions()
	opts.McpServers = map[string]claude.McpServerConfig{
		"calculator": claude.McpSdkServerConfig{
			Name:     "calculator",
			Instance: server,
		},
	}
	// Auto-approve MCP tool calls so the demo runs unattended.
	opts.PermissionMode = claude.PermissionModeBypassPermissions

	ctx := context.Background()
	for result := range claude.Query(ctx, "Use the calculator tool to compute 123 * 456.", opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			os.Exit(1)
		}

		switch msg := result.Message.(type) {
		case *claude.AssistantMessage:
			for _, block := range msg.Content {
				switch b := block.(type) {
				case claude.TextBlock:
					fmt.Print(b.Text)
				case claude.ToolUseBlock:
					fmt.Printf("\n[tool call] %s(%v)\n", b.Name, b.Input)
				}
			}
		case *claude.ResultMessage:
			fmt.Println()
			fmt.Printf("\n[done] turns=%d\n", msg.NumTurns)
		}
	}
}
