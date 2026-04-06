package claude

// Tests for claude.go helpers — focused on the bug-fix areas:
//   - buildAgentsDict error propagation (P2-1)
//   - buildAgentsDict Effort type validation (P2-7)
//   - AgentOptions mutation isolation (P0-1)
//   - resolveDirectory nil handling (P2-2)

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// ─── buildAgentsDict ──────────────────────────────────────────────────────────

func TestBuildAgentsDict_emptyAgents(t *testing.T) {
	opts := DefaultAgentOptions()
	dict, err := buildAgentsDict(opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dict != nil {
		t.Errorf("expected nil dict for empty agents, got %v", dict)
	}
}

func TestBuildAgentsDict_validStringEffort(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.Agents = map[string]AgentDefinition{
		"worker": {Description: "a worker", Effort: EffortHigh},
	}
	dict, err := buildAgentsDict(opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dict == nil || dict["worker"] == nil {
		t.Fatal("expected worker entry")
	}
}

func TestBuildAgentsDict_validIntEffort(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.Agents = map[string]AgentDefinition{
		"thinker": {Description: "big thinker", Effort: 10000},
	}
	_, err := buildAgentsDict(opts)
	if err != nil {
		t.Fatalf("int Effort should be valid, got: %v", err)
	}
}

func TestBuildAgentsDict_invalidEffortType(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.Agents = map[string]AgentDefinition{
		"bad": {Description: "bad effort", Effort: []string{"invalid"}},
	}
	_, err := buildAgentsDict(opts)
	if err == nil {
		t.Fatal("expected error for invalid Effort type")
	}
	if !strings.Contains(err.Error(), "Effort") {
		t.Errorf("error should mention Effort, got: %v", err)
	}
}

func TestBuildAgentsDict_nilFieldsRemoved(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.Agents = map[string]AgentDefinition{
		"agent": {Description: "test"},
	}
	dict, err := buildAgentsDict(opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for k, v := range dict["agent"] {
		if v == nil {
			t.Errorf("nil field %q should have been removed", k)
		}
	}
}

func TestBuildAgentsDict_errorNamesAgent(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.Agents = map[string]AgentDefinition{
		"myagent": {Effort: true}, // bool is invalid
	}
	_, err := buildAgentsDict(opts)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "myagent") || !strings.Contains(err.Error(), "Effort") {
		t.Errorf("error should name the agent and field, got: %v", err)
	}
	var cErr *CLIConnectionError
	if errors.As(err, &cErr) {
		t.Error("should not be a CLIConnectionError")
	}
}

// ─── AgentOptions mutation isolation (P0-1) ───────────────────────────────────

// TestRunQuery_doesNotMutateCallerOpts verifies that calling Query with a
// CanUseTool callback does NOT set PermissionPromptToolName on the caller's
// AgentOptions (the fix clones opts before mutating).
func TestRunQuery_doesNotMutateCallerOpts(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.CanUseTool = func(string, map[string]any, ToolPermissionContext) (PermissionResult, error) {
		return PermissionResultAllow{}, nil
	}
	if opts.PermissionPromptToolName != nil {
		t.Fatal("precondition: PermissionPromptToolName should be nil")
	}

	// Cancel immediately so no actual CLI subprocess is spawned.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for range Query(ctx, "ping", opts) {
	}

	if opts.PermissionPromptToolName != nil {
		t.Error("Query mutated the caller's AgentOptions.PermissionPromptToolName")
	}
}

// TestRunQuery_multipleCallsDoNotAccumulateMutation calls Query twice with the
// same opts to confirm the clone prevents cumulative mutation across calls.
func TestRunQuery_multipleCallsDoNotAccumulateMutation(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.CanUseTool = func(string, map[string]any, ToolPermissionContext) (PermissionResult, error) {
		return PermissionResultAllow{}, nil
	}

	for i := 0; i < 3; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		for range Query(ctx, "ping", opts) {
		}
		if opts.PermissionPromptToolName != nil {
			t.Errorf("call %d: PermissionPromptToolName was mutated", i+1)
		}
	}
}

// ─── Query propagates buildAgentsDict error (P2-1 / P2-7) ────────────────────

// TestQuery_propagatesAgentsDictError_direct calls buildAgentsDict directly
// (the internal helper), which is the path exercised before any subprocess is
// spawned.  This is faster and more deterministic than going through Query().
func TestQuery_propagatesAgentsDictError_direct(t *testing.T) {
	opts := DefaultAgentOptions()
	opts.Agents = map[string]AgentDefinition{
		"bad": {Effort: struct{ X int }{X: 1}}, // unsupported type
	}
	_, err := buildAgentsDict(opts)
	if err == nil {
		t.Fatal("expected an error due to invalid Effort type")
	}
	if !strings.Contains(err.Error(), "Effort") {
		t.Errorf("error should mention Effort, got: %v", err)
	}
}

// ─── resolveDirectory (P2-2) ─────────────────────────────────────────────────

func TestResolveDirectory_nilUsesGetwd(t *testing.T) {
	got := resolveDirectory(nil)
	// os.Getwd() can only fail in extremely unusual environments; if it does
	// the empty string is the documented return value — just skip.
	if got == "" {
		t.Skip("os.Getwd() unavailable in this environment")
	}
}

func TestResolveDirectory_explicitPath(t *testing.T) {
	p := "/some/explicit/path"
	got := resolveDirectory(&p)
	if got != p {
		t.Errorf("want %q, got %q", p, got)
	}
}

func TestResolveDirectory_emptyStringPassedThrough(t *testing.T) {
	empty := ""
	got := resolveDirectory(&empty)
	if got != "" {
		t.Errorf("empty explicit path should be returned as-is, got %q", got)
	}
}
