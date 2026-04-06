// session_management demonstrates listing, reading, forking, renaming, tagging,
// and deleting sessions.
//
// Run:
//
//	go run ./examples/session_management
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	claude "github.com/lishuo0/claude-agent-sdk-go"
)

func main() {
	cwd, _ := os.Getwd()
	ctx := context.Background()

	// ── 1. Run a short query to create a session ──────────────────────────────
	fmt.Println("=== Running a query to create a session ===")
	var sessionID string
	for result := range claude.Query(ctx, "Say hello and tell me today's date.", nil) {
		if result.Err != nil {
			fmt.Fprintf(os.Stderr, "query error: %v\n", result.Err)
			os.Exit(1)
		}
		if rm, ok := result.Message.(*claude.ResultMessage); ok {
			sessionID = rm.SessionID
			fmt.Printf("Session ID: %s\n", sessionID)
		}
	}

	if sessionID == "" {
		fmt.Println("No session ID received — skipping session management demo.")
		return
	}

	// ── 2. List sessions ──────────────────────────────────────────────────────
	fmt.Println("\n=== Listing sessions ===")
	limit := 5
	list, err := claude.ListSessions(&cwd, &limit, 0, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "list sessions: %v\n", err)
	} else {
		for i, s := range list {
			fmt.Printf("  [%d] %s  summary=%q\n", i+1, s.SessionID, s.Summary)
		}
	}

	// ── 3. Get session info ───────────────────────────────────────────────────
	fmt.Println("\n=== Session info ===")
	info, err := claude.GetSessionInfo(sessionID, &cwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "get session info: %v\n", err)
	} else if info != nil {
		fmt.Printf("  ID:           %s\n", info.SessionID)
		fmt.Printf("  Summary:      %s\n", info.Summary)
		fmt.Printf("  LastModified: %d\n", info.LastModified)
		if info.FirstPrompt != nil {
			fmt.Printf("  FirstPrompt:  %s\n", *info.FirstPrompt)
		}
	}

	// ── 4. Get session messages ───────────────────────────────────────────────
	fmt.Println("\n=== Session messages ===")
	msgs, err := claude.GetSessionMessages(sessionID, &cwd, nil, 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "get session messages: %v\n", err)
	} else {
		fmt.Printf("  %d messages\n", len(msgs))
		for _, m := range msgs {
			fmt.Printf("  [%s] uuid=%s\n", m.Type, m.UUID)
		}
	}

	// ── 5. Tag the session ────────────────────────────────────────────────────
	fmt.Println("\n=== Tag session ===")
	if err := claude.TagSession(&cwd, sessionID, "demo"); err != nil {
		fmt.Fprintf(os.Stderr, "tag: %v\n", err)
	} else {
		fmt.Println("  Tagged with 'demo'")
	}

	// ── 6. Rename the session ─────────────────────────────────────────────────
	fmt.Println("\n=== Rename session ===")
	if err := claude.RenameSession(&cwd, sessionID, "Demo session"); err != nil {
		fmt.Fprintf(os.Stderr, "rename: %v\n", err)
	} else {
		fmt.Println("  Renamed to 'Demo session'")
	}

	// ── 7. Fork session ───────────────────────────────────────────────────────
	//
	// ForkSession returns (result, err).
	//
	// After the bug fix (P2-5) the function distinguishes two error cases:
	//
	//   err == nil          → fork + optional title write both succeeded
	//   err != nil, result != nil → fork succeeded but title write failed
	//                              (non-fatal: the new session exists)
	//   err != nil, result == nil → fork itself failed (fatal)
	//
	// Always check result != nil before using result.SessionID.
	fmt.Println("\n=== Fork session ===")
	forked, err := claude.ForkSession(&cwd, sessionID, "", "Forked session")
	switch {
	case err == nil:
		fmt.Printf("  Forked → new session ID: %s\n", forked.SessionID)

	case forked != nil:
		// Fork succeeded; only the title write failed — still usable.
		fmt.Printf("  Forked → new session ID: %s\n", forked.SessionID)
		fmt.Printf("  Warning: title write failed: %v\n", err)

		// Unwrap to inspect the underlying title error if needed.
		var titleErr error
		if errors.Unwrap(err) != nil {
			titleErr = errors.Unwrap(err)
		} else {
			titleErr = err
		}
		fmt.Printf("  Title error detail: %v\n", titleErr)

	default:
		fmt.Fprintf(os.Stderr, "fork failed: %v\n", err)
	}

	// ── 8. Delete the forked session (cleanup) ────────────────────────────────
	if forked != nil {
		fmt.Println("\n=== Delete forked session ===")
		if err := claude.DeleteSession(&cwd, forked.SessionID); err != nil {
			fmt.Fprintf(os.Stderr, "delete forked session: %v\n", err)
		} else {
			fmt.Printf("  Deleted %s\n", forked.SessionID)
		}
	}
}
