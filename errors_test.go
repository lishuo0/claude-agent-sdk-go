package claude

import (
	"errors"
	"testing"
)

func TestClaudeSDKError_Error(t *testing.T) {
	e := &ClaudeSDKError{Message: "something went wrong"}
	if e.Error() != "something went wrong" {
		t.Errorf("Error() = %q", e.Error())
	}
}

func TestCLINotFoundError_Error(t *testing.T) {
	e := &CLINotFoundError{ClaudeSDKError: ClaudeSDKError{Message: "not found"}}
	if e.Error() != "not found" {
		t.Errorf("Error() = %q", e.Error())
	}
}

func TestCLIConnectionError_Error(t *testing.T) {
	e := &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "connection refused"}}
	if e.Error() != "connection refused" {
		t.Errorf("Error() = %q", e.Error())
	}
}

func TestProcessError_fields(t *testing.T) {
	e := &ProcessError{
		ClaudeSDKError: ClaudeSDKError{Message: "exit code 1"},
		ExitCode:       1,
		Stderr:         "panic: something bad",
	}
	// Error() includes the exit code in its message.
	want := "exit code 1 (exit code: 1)"
	if e.Error() != want {
		t.Errorf("Error() = %q, want %q", e.Error(), want)
	}
	if e.ExitCode != 1 {
		t.Errorf("ExitCode = %d", e.ExitCode)
	}
	if e.Stderr != "panic: something bad" {
		t.Errorf("Stderr = %q", e.Stderr)
	}
}

func TestCLIJSONDecodeError_Unwrap(t *testing.T) {
	cause := errors.New("invalid character")
	e := &CLIJSONDecodeError{
		ClaudeSDKError: ClaudeSDKError{Message: "json decode failed"},
		Cause:          cause,
	}
	// Error() includes the cause message.
	want := "json decode failed: invalid character"
	if e.Error() != want {
		t.Errorf("Error() = %q, want %q", e.Error(), want)
	}
	if !errors.Is(e, cause) {
		t.Error("errors.Is should traverse Unwrap chain")
	}
}

func TestErrors_errorsAs(t *testing.T) {
	var notFound *CLINotFoundError
	err := &CLINotFoundError{ClaudeSDKError: ClaudeSDKError{Message: "missing"}}
	if !errors.As(err, &notFound) {
		t.Error("errors.As should match *CLINotFoundError")
	}
	if notFound.Message != "missing" {
		t.Errorf("Message = %q", notFound.Message)
	}
}
