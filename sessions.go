package claude

// Session management functions.
//
// These functions operate directly on the local JSONL session files written by
// the Claude Code CLI. They are safe to call concurrently with a running CLI
// process — the CLI is designed to tolerate concurrent appends.
//
// The directory parameter (passed as *string) is the canonical working directory
// whose sessions you want to manage.  Pass nil to use the current directory.
//
// Quick reference:
//
//	sessions, _  := claude.ListSessions(nil, nil, 0, false)
//	info, _      := claude.GetSessionInfo(sessionID, nil)
//	msgs, _      := claude.GetSessionMessages(sessionID, nil, nil, 0)
//	_             = claude.RenameSession(nil, sessionID, "My title")
//	_             = claude.TagSession(nil, sessionID, "important")
//	result, _    := claude.ForkSession(nil, sessionID, "", "Fork title")
//	_             = claude.DeleteSession(nil, sessionID)

import (
	"os"

	"github.com/lishuo0/claude-agent-sdk-go/internal/sessions"
)

// ListSessions returns metadata for all sessions in the given directory.
// Pass nil for directory to use the current working directory.
// Pass nil for limit to return all sessions. offset skips the first N results.
// includeWorktrees also lists sessions from git worktrees rooted at the directory.
func ListSessions(directory *string, limit *int, offset int, includeWorktrees bool) ([]SDKSessionInfo, error) {
	dir := resolveDirectory(directory)
	return sessions.ListSessions(&dir, limit, offset, includeWorktrees)
}

// GetSessionInfo returns metadata for a single session.
func GetSessionInfo(sessionID string, directory *string) (*SDKSessionInfo, error) {
	dir := resolveDirectory(directory)
	return sessions.GetSessionInfo(sessionID, &dir)
}

// GetSessionMessages returns the conversation transcript for a session.
// Pass nil for limit to return all messages.
func GetSessionMessages(sessionID string, directory *string, limit *int, offset int) ([]SessionMessage, error) {
	dir := resolveDirectory(directory)
	return sessions.GetSessionMessages(sessionID, &dir, limit, offset)
}

// RenameSession sets a custom display title on a session.
func RenameSession(directory *string, sessionID, title string) error {
	dir := resolveDirectory(directory)
	return sessions.RenameSession(dir, sessionID, title)
}

// TagSession sets a tag on a session. Pass an empty string to clear the tag.
func TagSession(directory *string, sessionID, tag string) error {
	dir := resolveDirectory(directory)
	return sessions.TagSession(dir, sessionID, tag)
}

// ForkSession creates a new session branching from the message identified by
// parentMessageID. All messages up to and including that message are copied,
// with UUIDs remapped to avoid collisions.
//
// Pass an empty parentMessageID to copy the entire session.
// Pass an optional title to immediately rename the forked session.
func ForkSession(directory *string, sessionID, parentMessageID string, title ...string) (*ForkSessionResult, error) {
	dir := resolveDirectory(directory)
	return sessions.ForkSession(dir, sessionID, parentMessageID, title...)
}

// DeleteSession permanently removes a session file.
func DeleteSession(directory *string, sessionID string) error {
	dir := resolveDirectory(directory)
	return sessions.DeleteSession(dir, sessionID)
}

// resolveDirectory returns dir if non-nil, otherwise the current working directory.
// If os.Getwd() fails the empty string is returned, which causes downstream
// functions to return an appropriate "project directory not found" error.
func resolveDirectory(dir *string) string {
	if dir != nil {
		return *dir
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return cwd
}
