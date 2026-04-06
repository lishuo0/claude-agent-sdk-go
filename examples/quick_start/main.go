// quick_start demonstrates the simplest usage of the SDK: a one-shot query.
package main

import (
	"context"
	"fmt"
	"os"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	ctx := context.Background()

	for result := range claude.Query(ctx, "What is 2+2? Reply in one sentence.", nil) {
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
			fmt.Printf("\n[done] turns=%d cost=$%.4f\n", msg.NumTurns, deref(msg.TotalCostUSD))
		}
	}
}

func deref(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}
