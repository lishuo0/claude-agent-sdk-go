package sessions

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lishuo0/claude-agent-sdk-go/internal/sessiontypes"
)

// RenameSession sets a custom title on a session.
// projectPath is the canonical project working directory.
func RenameSession(projectPath, sessionID, title string) error {
	if !validateUUID(sessionID) {
		return fmt.Errorf("invalid session ID: %s", sessionID)
	}
	projectPath = canonicalizePath(projectPath)
	dir, ok := findProjectDir(projectPath)
	if !ok {
		return fmt.Errorf("project directory not found for: %s", projectPath)
	}
	entry := map[string]any{
		"type":        "meta",
		"customTitle": title,
		"timestamp":   time.Now().UnixMilli(),
	}
	return appendEntry(filepath.Join(dir, sessionID+".jsonl"), entry)
}

// TagSession sets a tag on a session.
func TagSession(projectPath, sessionID, tag string) error {
	if !validateUUID(sessionID) {
		return fmt.Errorf("invalid session ID: %s", sessionID)
	}
	projectPath = canonicalizePath(projectPath)
	dir, ok := findProjectDir(projectPath)
	if !ok {
		return fmt.Errorf("project directory not found for: %s", projectPath)
	}
	entry := map[string]any{
		"type":      "meta",
		"tag":       tag,
		"timestamp": time.Now().UnixMilli(),
	}
	return appendEntry(filepath.Join(dir, sessionID+".jsonl"), entry)
}

// DeleteSession removes a session file.
func DeleteSession(projectPath, sessionID string) error {
	if !validateUUID(sessionID) {
		return fmt.Errorf("invalid session ID: %s", sessionID)
	}
	projectPath = canonicalizePath(projectPath)
	dir, ok := findProjectDir(projectPath)
	if !ok {
		return fmt.Errorf("project directory not found for: %s", projectPath)
	}
	filePath := filepath.Join(dir, sessionID+".jsonl")
	if err := os.Remove(filePath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("session file not found: %s", sessionID)
		}
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// ForkSession creates a new session file branching from the message identified
// by parentMessageID. All messages up to and including that message are copied
// into the new session, with UUIDs remapped to avoid collisions.
//
// If parentMessageID is empty, the entire session is copied.
// If title is non-empty, the forked session is immediately renamed to that title.
// The second return value carries a non-nil error when the fork succeeded but
// the optional title write failed (so callers can log or surface the warning).
func ForkSession(projectPath, sessionID, parentMessageID string, title ...string) (*sessiontypes.ForkSessionResult, error) {
	if !validateUUID(sessionID) {
		return nil, fmt.Errorf("invalid session ID: %s", sessionID)
	}
	projectPath = canonicalizePath(projectPath)
	dir, ok := findProjectDir(projectPath)
	if !ok {
		return nil, fmt.Errorf("project directory not found for: %s", projectPath)
	}
	srcPath := filepath.Join(dir, sessionID+".jsonl")

	// Read source messages
	messages, err := readAllEntries(srcPath)
	if err != nil {
		return nil, fmt.Errorf("fork session read: %w", err)
	}

	// Determine cutoff index
	cutoff := len(messages)
	if parentMessageID != "" {
		for i, m := range messages {
			if id, _ := m["uuid"].(string); id == parentMessageID {
				cutoff = i + 1
				break
			}
		}
	}

	// Build UUID remap table (include all messages so parentUuid references
	// that cross the progress-filter boundary are remapped correctly).
	uuidMap := map[string]string{}
	for _, m := range messages[:cutoff] {
		if id, _ := m["uuid"].(string); id != "" && validateUUID(id) {
			if _, exists := uuidMap[id]; !exists {
				uuidMap[id] = newUUID()
			}
		}
	}

	newSessionID := newUUID()
	dstPath := filepath.Join(dir, newSessionID+".jsonl")

	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("fork session create: %w", err)
	}

	writeErr := func() error {
		defer f.Close()
		w := bufio.NewWriter(f)

		// Collect non-progress messages; build a map from every skipped
		// progress UUID to the nearest non-progress parent so that
		// subsequent messages that reference a progress node can be
		// reparented without breaking the chain.
		progressParent := map[string]string{} // skipped-uuid → kept-parent-uuid
		kept := make([]map[string]any, 0, cutoff)
		for _, m := range messages[:cutoff] {
			remapped := remapMessage(m, uuidMap, newSessionID)
			t, _ := remapped["type"].(string)
			if t == "progress" {
				// Record the nearest non-progress ancestor for this UUID.
				origUUID, _ := m["uuid"].(string)
				newUUID_ := uuidMap[origUUID]
				parentInNew, _ := remapped["parentUuid"].(string)
				// Resolve transitively in case parent was also progress.
				resolved := parentInNew
				for {
					if pp, ok := progressParent[resolved]; ok {
						resolved = pp
					} else {
						break
					}
				}
				progressParent[newUUID_] = resolved
				continue
			}
			// Fix up parentUuid if it pointed to a skipped progress entry.
			if p, _ := remapped["parentUuid"].(string); p != "" {
				if rp, ok := progressParent[p]; ok {
					remapped["parentUuid"] = rp
				}
			}
			kept = append(kept, remapped)
		}

		for _, m := range kept {
			b, err := json.Marshal(m)
			if err != nil {
				return fmt.Errorf("fork session marshal: %w", err)
			}
			w.Write(b)
			w.WriteByte('\n')
		}
		return w.Flush()
	}()

	if writeErr != nil {
		// Clean up the partial destination file so it doesn't linger.
		_ = os.Remove(dstPath)
		return nil, fmt.Errorf("fork session write: %w", writeErr)
	}

	result := &sessiontypes.ForkSessionResult{SessionID: newSessionID}

	// Optionally set a custom title on the forked session.
	// Return any title-write error as a wrapped sentinel so callers can
	// decide whether to log or surface it — the fork itself succeeded.
	if len(title) > 0 && title[0] != "" {
		if terr := RenameSession(projectPath, newSessionID, title[0]); terr != nil {
			return result, fmt.Errorf("fork succeeded but title write failed: %w", terr)
		}
	}

	return result, nil
}

// ─── internal helpers ─────────────────────────────────────────────────────────

// appendEntry atomically appends a JSON line to path using O_APPEND.
func appendEntry(path string, entry map[string]any) error {
	b, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	b = append(b, '\n')

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("appendEntry open: %w", err)
	}
	defer f.Close()
	_, err = f.Write(b)
	return err
}

// readAllEntries reads every valid JSON line from a JSONL file.
func readAllEntries(path string) ([]map[string]any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []map[string]any
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1<<20), 1<<20) // 1 MB per line
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err == nil {
			out = append(out, m)
		}
	}
	return out, scanner.Err()
}

const maxRemapDepth = 50

// remapMessage deep-copies a message map, replacing any UUID string value found
// in uuidMap with its remapped counterpart, and updating sessionId fields.
func remapMessage(m map[string]any, uuidMap map[string]string, newSessionID string) map[string]any {
	return remapMessageDepth(m, uuidMap, newSessionID, 0)
}

func remapMessageDepth(m map[string]any, uuidMap map[string]string, newSessionID string, depth int) map[string]any {
	if depth > maxRemapDepth {
		return m // return as-is to prevent stack overflow
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		switch k {
		case "sessionId", "session_id":
			out[k] = newSessionID
		default:
			out[k] = remapValue(v, uuidMap, newSessionID, depth)
		}
	}
	return out
}

func remapValue(v any, uuidMap map[string]string, newSessionID string, depth int) any {
	switch val := v.(type) {
	case string:
		if newID, ok := uuidMap[val]; ok {
			return newID
		}
		return val
	case map[string]any:
		return remapMessageDepth(val, uuidMap, newSessionID, depth+1)
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = remapValue(item, uuidMap, newSessionID, depth+1)
		}
		return out
	default:
		return v
	}
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant bits
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
