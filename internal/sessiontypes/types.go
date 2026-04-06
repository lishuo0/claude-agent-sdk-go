// Package sessiontypes defines shared session data types used by both the root
// claude package and the internal/sessions package, avoiding an import cycle.
package sessiontypes

// SDKSessionInfo contains metadata for a single session.
type SDKSessionInfo struct {
	SessionID    string
	Summary      string
	LastModified int64  // milliseconds since epoch
	FileSize     *int64
	CustomTitle  *string
	FirstPrompt  *string
	GitBranch    *string
	Cwd          *string
	Tag          *string
	CreatedAt    *int64 // milliseconds since epoch
}

// SessionMessage is a single user/assistant message from a session transcript.
type SessionMessage struct {
	Type            string // "user" or "assistant"
	UUID            string
	SessionID       string
	Message         any
	ParentToolUseID *string
}

// ForkSessionResult contains the new session ID created by ForkSession.
type ForkSessionResult struct {
	SessionID string
}
