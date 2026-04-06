package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ─── simpleHash ───────────────────────────────────────────────────────────────

func TestSimpleHash_knownValues(t *testing.T) {
	// These values must stay stable — they must match the JS CLI implementation.
	cases := []struct {
		input string
		want  string
	}{
		{"", "0"},
		{"hello", "1n1e4y"},
		{"/Users/alice/myproject", "ackunc"},
		{"/home/user/project/subdir", "2e82m2"},
	}
	for _, c := range cases {
		got := simpleHash(c.input)
		if got != c.want {
			t.Errorf("simpleHash(%q) = %q, want %q", c.input, got, c.want)
		}
	}
}

func TestSimpleHash_alwaysNonEmpty(t *testing.T) {
	inputs := []string{"a", "z", "ABC", "123-456"}
	for _, s := range inputs {
		h := simpleHash(s)
		if h == "" {
			t.Errorf("simpleHash(%q) returned empty string", s)
		}
	}
}

// ─── sanitizePath ─────────────────────────────────────────────────────────────

func TestSanitizePath_replacesNonAlphanumeric(t *testing.T) {
	got := sanitizePath("/Users/alice/my project")
	if strings.ContainsAny(got, "/ ") {
		t.Errorf("sanitized path still has special chars: %q", got)
	}
}

func TestSanitizePath_shortPathUnchanged(t *testing.T) {
	input := "abc123"
	got := sanitizePath(input)
	if got != input {
		t.Errorf("sanitizePath(%q) = %q, want %q", input, got, input)
	}
}

func TestSanitizePath_longPathTruncated(t *testing.T) {
	long := strings.Repeat("a", 300)
	got := sanitizePath(long)
	if len(got) <= maxSanitizedLength {
		// should be maxSanitizedLength + "-" + hash
		t.Errorf("expected truncated+hash, got len=%d: %q", len(got), got[:50])
	}
	parts := strings.Split(got, "-")
	if len(parts) < 2 {
		t.Errorf("expected hash suffix after '-', got %q", got[:60])
	}
}

// ─── validateUUID ─────────────────────────────────────────────────────────────

func TestValidateUUID(t *testing.T) {
	cases := []struct {
		input string
		valid bool
	}{
		{"550e8400-e29b-41d4-a716-446655440000", true},
		{"550E8400-E29B-41D4-A716-446655440000", true}, // uppercase
		{"", false},
		{"not-a-uuid", false},
		{"550e8400-e29b-41d4-a716-44665544000", false},  // too short
		{"550e8400-e29b-41d4-a716-4466554400000", false}, // too long
		{"550e8400-e29b-41d4-a716-44665544000z", false},  // invalid char
	}
	for _, c := range cases {
		got := validateUUID(c.input)
		if got != c.valid {
			t.Errorf("validateUUID(%q) = %v, want %v", c.input, got, c.valid)
		}
	}
}

// ─── extractJSONStringField ───────────────────────────────────────────────────

func TestExtractJSONStringField_basic(t *testing.T) {
	line := `{"type":"user","uuid":"abc-123","session_id":"sess-1"}`
	if got := extractJSONStringField(line, "uuid"); got != "abc-123" {
		t.Errorf("uuid: want abc-123, got %q", got)
	}
	if got := extractJSONStringField(line, "session_id"); got != "sess-1" {
		t.Errorf("session_id: want sess-1, got %q", got)
	}
}

func TestExtractJSONStringField_missing(t *testing.T) {
	line := `{"type":"result"}`
	if got := extractJSONStringField(line, "uuid"); got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}

func TestExtractJSONStringField_withEscapes(t *testing.T) {
	line := `{"text":"hello \"world\""}`
	got := extractJSONStringField(line, "text")
	if got != `hello "world"` {
		t.Errorf("escaped: got %q", got)
	}
}

func TestExtractJSONStringField_spaceAfterColon(t *testing.T) {
	line := `{"uuid": "spaced-uuid"}`
	if got := extractJSONStringField(line, "uuid"); got != "spaced-uuid" {
		t.Errorf("space after colon: got %q", got)
	}
}

// ─── extractLastJSONStringField ───────────────────────────────────────────────

func TestExtractLastJSONStringField_returnsLast(t *testing.T) {
	// Simulates a JSONL file where the same key appears in multiple lines
	text := `{"session_id":"first"}` + "\n" + `{"session_id":"second"}`
	got := extractLastJSONStringField(text, "session_id")
	if got != "second" {
		t.Errorf("want second, got %q", got)
	}
}

func TestExtractLastJSONStringField_missing(t *testing.T) {
	if got := extractLastJSONStringField(`{"type":"result"}`, "uuid"); got != "" {
		t.Errorf("expected empty, got %q", got)
	}
}

// ─── RenameSession / TagSession / DeleteSession (mutations) ──────────────────

func TestRenameSession_invalidUUID(t *testing.T) {
	err := RenameSession("/tmp", "not-a-uuid", "My Title")
	if err == nil {
		t.Error("expected error for invalid UUID")
	}
}

func TestTagSession_invalidUUID(t *testing.T) {
	err := TagSession("/tmp", "bad-id", "mytag")
	if err == nil {
		t.Error("expected error for invalid UUID")
	}
}

func TestDeleteSession_invalidUUID(t *testing.T) {
	err := DeleteSession("/tmp", "bad-id")
	if err == nil {
		t.Error("expected error for invalid UUID")
	}
}

func TestForkSession_invalidSourceUUID(t *testing.T) {
	_, err := ForkSession("/tmp", "not-a-uuid", "")
	if err == nil {
		t.Error("expected error for invalid UUID")
	}
}

// ─── ForkSession UUID remapping ───────────────────────────────────────────────

func TestRemapMessage_replacesUUIDs(t *testing.T) {
	oldID := "550e8400-e29b-41d4-a716-446655440000"
	newID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	uuidMap := map[string]string{oldID: newID}

	m := map[string]any{
		"uuid":       oldID,
		"session_id": "should-be-replaced-by-new-session",
		"text":       "no change",
	}
	out := remapMessage(m, uuidMap, "new-session-id")
	if out["uuid"] != newID {
		t.Errorf("uuid: want %q, got %v", newID, out["uuid"])
	}
	if out["session_id"] != "new-session-id" {
		t.Errorf("session_id: want new-session-id, got %v", out["session_id"])
	}
	if out["text"] != "no change" {
		t.Errorf("text should be unchanged, got %v", out["text"])
	}
}

func TestRemapValue_nestedMap(t *testing.T) {
	oldID := "550e8400-e29b-41d4-a716-446655440000"
	newID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	uuidMap := map[string]string{oldID: newID}

	input := map[string]any{
		"inner": map[string]any{"uuid": oldID},
	}
	out := remapMessage(input, uuidMap, "sess")
	inner := out["inner"].(map[string]any)
	if inner["uuid"] != newID {
		t.Errorf("nested uuid: want %q, got %v", newID, inner["uuid"])
	}
}

func TestRemapValue_slice(t *testing.T) {
	oldID := "550e8400-e29b-41d4-a716-446655440000"
	newID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	uuidMap := map[string]string{oldID: newID}

	input := map[string]any{
		"ids": []any{oldID, "unrelated"},
	}
	out := remapMessage(input, uuidMap, "sess")
	ids := out["ids"].([]any)
	if ids[0] != newID {
		t.Errorf("slice[0]: want %q, got %v", newID, ids[0])
	}
	if ids[1] != "unrelated" {
		t.Errorf("slice[1]: want unrelated, got %v", ids[1])
	}
}

// ─── ForkSession end-to-end (temp file) ──────────────────────────────────────

func TestForkSession_copiesEntries(t *testing.T) {
	// Set up a fake project directory under a temp dir.
	tmpDir := t.TempDir()

	// Override CLAUDE_CONFIG_DIR so sessions are stored in our temp area.
	t.Setenv("CLAUDE_CONFIG_DIR", tmpDir)

	// canonicalizePath resolves symlinks — do the same so our dir matches.
	projectPath := canonicalizePath(tmpDir)

	sessionID := "550e8400-e29b-41d4-a716-446655440000"
	sessionDir := filepath.Join(tmpDir, "projects", sanitizePath(projectPath))
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Write a minimal JSONL session file.
	sessionFile := filepath.Join(sessionDir, sessionID+".jsonl")
	content := `{"type":"user","uuid":"550e8400-e29b-41d4-a716-446655440000","session_id":"550e8400-e29b-41d4-a716-446655440000","message":{"content":"hello"}}` + "\n" +
		`{"type":"result","uuid":"","session_id":"550e8400-e29b-41d4-a716-446655440000"}` + "\n"
	if err := os.WriteFile(sessionFile, []byte(content), 0o644); err != nil {
		t.Fatalf("write session: %v", err)
	}

	result, err := ForkSession(projectPath, sessionID, "")
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if result.SessionID == "" {
		t.Error("new session ID should not be empty")
	}
	if result.SessionID == sessionID {
		t.Error("new session ID should differ from source")
	}
	if !validateUUID(result.SessionID) {
		t.Errorf("new session ID should be a valid UUID: %q", result.SessionID)
	}

	// Verify the forked file exists and has remapped session_id.
	forkedFile := filepath.Join(sessionDir, result.SessionID+".jsonl")
	data, err := os.ReadFile(forkedFile)
	if err != nil {
		t.Fatalf("read forked file: %v", err)
	}
	if !strings.Contains(string(data), result.SessionID) {
		t.Errorf("forked file should contain new session ID %q", result.SessionID)
	}
	// Original session ID should NOT appear in remapped messages
	if strings.Contains(string(data), sessionID) {
		t.Errorf("forked file should not contain original session ID %q", sessionID)
	}
}
