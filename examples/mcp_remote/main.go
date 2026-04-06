// mcp_remote demonstrates connecting Claude Code to remote MCP servers.
//
// Three transport types are shown:
//
//  1. SSE  (Server-Sent Events) — legacy remote MCP servers
//  2. HTTP (Streamable HTTP)    — modern remote MCP servers (MCP spec 2025-03-26)
//  3. stdio                     — local subprocess MCP server (e.g. npx package)
//
// Run:
//
//	go run ./examples/mcp_remote sse
//	go run ./examples/mcp_remote http
//	go run ./examples/mcp_remote stdio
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
	case "sse", "":
		exampleSSE()
	case "http":
		exampleHTTP()
	case "stdio":
		exampleStdio()
	default:
		fmt.Fprintf(os.Stderr, "unknown example %q\n", arg)
		fmt.Fprintln(os.Stderr, "usage: go run ./examples/mcp_remote [sse|http|stdio]")
		os.Exit(1)
	}
}

// ─── Example 1: SSE remote MCP server ────────────────────────────────────────
//
// SSE (Server-Sent Events) is the original remote MCP transport.
// The server exposes an HTTP endpoint; Claude Code connects to it and receives
// events over a long-lived HTTP connection.
//
// Typical server URL format:
//
//	https://your-mcp-server.example.com/sse
//
// Headers can carry authentication tokens, API keys, etc.
func exampleSSE() {
	fmt.Println("=== SSE remote MCP server ===")

	opts := claude.DefaultAgentOptions()
	opts.McpServers = map[string]claude.McpServerConfig{
		// Key is the server alias; tool names become "mcp__<alias>__<toolname>"
		"weather": claude.McpSSEServerConfig{
			URL: "https://your-mcp-server.example.com/sse",
			Headers: map[string]string{
				"Authorization": "Bearer " + mustEnv("MCP_API_KEY"),
			},
		},
	}
	// Only allow tools from this MCP server
	opts.AllowedTools = []string{"mcp__weather__get_forecast", "mcp__weather__get_current"}
	opts.MaxTurns = claude.Ptr(2)

	ctx := context.Background()
	fmt.Println("Asking Claude to use the remote weather MCP server…")

	for result := range claude.Query(ctx, "What is the weather in Beijing today?", opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// ─── Example 2: Streamable HTTP remote MCP server ────────────────────────────
//
// Streamable HTTP is the modern MCP transport (spec 2025-03-26).
// It uses plain HTTP POST for requests and supports optional streaming via SSE.
// Most new MCP servers implement this transport.
//
// Typical server URL format:
//
//	https://your-mcp-server.example.com/mcp
func exampleHTTP() {
	fmt.Println("=== Streamable HTTP remote MCP server ===")

	opts := claude.DefaultAgentOptions()
	opts.McpServers = map[string]claude.McpServerConfig{
		"search": claude.McpHttpServerConfig{
			URL: "https://your-mcp-server.example.com/mcp",
			Headers: map[string]string{
				"Authorization": "Bearer " + mustEnv("MCP_API_KEY"),
				"X-Workspace":   "my-workspace",
			},
		},
	}
	opts.MaxTurns = claude.Ptr(2)

	ctx := context.Background()
	fmt.Println("Asking Claude to use the remote search MCP server…")

	for result := range claude.Query(ctx, "Search for recent Go 1.23 release notes.", opts) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", result.Err)
			return
		}
		printMessage(result.Message)
	}
}

// ─── Example 3: stdio subprocess MCP server ──────────────────────────────────
//
// stdio runs a local subprocess (e.g. an npx package) as an MCP server.
// Claude Code manages the subprocess lifecycle; communication happens over
// its stdin/stdout. This is the standard way to use community MCP packages.
//
// Common packages:
//
//	npx -y @modelcontextprotocol/server-filesystem <dir>
//	npx -y @modelcontextprotocol/server-github
//	npx -y @modelcontextprotocol/server-postgres <connection-string>
func exampleStdio() {
	fmt.Println("=== stdio subprocess MCP server ===")

	opts := claude.DefaultAgentOptions()
	opts.McpServers = map[string]claude.McpServerConfig{
		"filesystem": claude.McpStdioServerConfig{
			Command: "npx",
			Args:    []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp"},
			// Env passes extra environment variables to the subprocess.
			// Omit or leave nil to inherit the parent process environment.
			Env: map[string]string{
				"NODE_ENV": "production",
			},
		},
	}
	opts.AllowedTools = []string{"mcp__filesystem__read_file", "mcp__filesystem__list_directory"}
	opts.MaxTurns = claude.Ptr(2)

	ctx := context.Background()
	fmt.Println("Asking Claude to use the filesystem MCP server…")

	for result := range claude.Query(ctx, "List the files in /tmp.", opts) {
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
				fmt.Printf("\n[tool call] %s(%v)\n", b.Name, b.Input)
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

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		// Return a placeholder so the example compiles and runs without crashing.
		// Replace with a real value or set the environment variable before running.
		return "<not-set>"
	}
	return v
}
