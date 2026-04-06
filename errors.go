package claude

import "fmt"

// ClaudeSDKError is the base error type for all SDK errors.
type ClaudeSDKError struct {
	Message string
}

func (e *ClaudeSDKError) Error() string { return e.Message }

// CLINotFoundError is returned when the Claude Code CLI cannot be found.
type CLINotFoundError struct {
	ClaudeSDKError
}

// CLIConnectionError is returned when the connection to the CLI fails.
type CLIConnectionError struct {
	ClaudeSDKError
}

// ProcessError is returned when the CLI process exits with a non-zero code.
type ProcessError struct {
	ClaudeSDKError
	ExitCode int
	Stderr   string
}

func (e *ProcessError) Error() string {
	return fmt.Sprintf("%s (exit code: %d)", e.Message, e.ExitCode)
}

// CLIJSONDecodeError is returned when JSON from the CLI cannot be parsed.
type CLIJSONDecodeError struct {
	ClaudeSDKError
	Cause error
}

func (e *CLIJSONDecodeError) Error() string {
	return fmt.Sprintf("%s: %v", e.Message, e.Cause)
}

func (e *CLIJSONDecodeError) Unwrap() error { return e.Cause }
