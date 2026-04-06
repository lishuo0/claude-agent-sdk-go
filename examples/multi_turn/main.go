// multi_turn demonstrates a persistent ClaudeClient session across multiple turns.
package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	ctx := context.Background()

	client := claude.NewClient(nil)
	if err := client.Connect(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "connect: %v\n", err)
		os.Exit(1)
	}
	defer client.Disconnect()

	fmt.Println("Connected. Type your messages (Ctrl-D to quit).")

	scanner := bufio.NewScanner(os.Stdin)
	for {
		fmt.Print("\nYou: ")
		if !scanner.Scan() {
			break
		}
		prompt := strings.TrimSpace(scanner.Text())
		if prompt == "" {
			continue
		}

		if err := client.Query(ctx, prompt); err != nil {
			fmt.Fprintf(os.Stderr, "query: %v\n", err)
			os.Exit(1)
		}

		fmt.Print("Claude: ")
		for result := range client.ReceiveResponse(ctx) {
			if result.Err != nil {
				fmt.Fprintf(os.Stderr, "\nerror: %v\n", result.Err)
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
				fmt.Printf("[turns=%d cost=$%.4f]\n", msg.NumTurns, deref(msg.TotalCostUSD))
			}
		}
	}
}

func deref(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}
