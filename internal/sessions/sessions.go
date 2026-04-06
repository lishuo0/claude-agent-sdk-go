// Package sessions reads Claude Code session metadata directly from
// ~/.claude/projects/<sanitized-cwd>/<session-uuid>.jsonl files.
package sessions

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/lishuo0/claude-agent-sdk-go/internal/sessiontypes"
)

const (
	liteReadBufSize    = 65536       // 64 KB head/tail read
	maxSanitizedLength = 200
	maxSessionFileSize = 256 << 20   // 256 MB — refuse to fully load larger files
)

var (
	uuidRE       = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	sanitizeRE   = regexp.MustCompile(`[^a-zA-Z0-9]`)
	skipPromptRE = regexp.MustCompile(`(?s)^(?:<local-command-stdout>|<session-start-hook>|<tick>|<goal>|\[Request interrupted by user[^\]]*\]|\s*<ide_opened_file>.*</ide_opened_file>\s*|\s*<ide_selection>.*</ide_selection>\s*)$`)
	commandNameRE = regexp.MustCompile(`<command-name>(.*?)</command-name>`)
)

// ─── Path utilities ───────────────────────────────────────────────────────────

func getClaudeConfigHomeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return norm.NFC.String(d)
	}
	home, _ := os.UserHomeDir()
	return norm.NFC.String(filepath.Join(home, ".claude"))
}

func getProjectsDir() string {
	return filepath.Join(getClaudeConfigHomeDir(), "projects")
}

func sanitizePath(name string) string {
	s := sanitizeRE.ReplaceAllString(name, "-")
	if len(s) <= maxSanitizedLength {
		return s
	}
	h := simpleHash(name)
	return s[:maxSanitizedLength] + "-" + h
}

// simpleHash is a 32-bit JS-compatible hash converted to base36.
// Must match the CLI (and Python SDK) exactly so directory names align.
func simpleHash(s string) string {
	var h int32
	for _, ch := range s {
		h = h<<5 - h + int32(ch)
		// int32 arithmetic already handles 32-bit overflow
	}
	if h < 0 {
		h = -h
	}
	if h == 0 {
		return "0"
	}
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	var out []byte
	n := uint32(h)
	for n > 0 {
		out = append(out, digits[n%36])
		n /= 36
	}
	// reverse
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

func canonicalizePath(d string) string {
	resolved, err := filepath.EvalSymlinks(d)
	if err != nil {
		resolved = d
	}
	return norm.NFC.String(resolved)
}

func getProjectDir(projectPath string) string {
	return filepath.Join(getProjectsDir(), sanitizePath(projectPath))
}

// findProjectDir locates the storage directory for projectPath, handling long
// paths where the hash suffix may differ between Bun/Node runtimes.
func findProjectDir(projectPath string) (string, bool) {
	exact := getProjectDir(projectPath)
	if info, err := os.Stat(exact); err == nil && info.IsDir() {
		return exact, true
	}
	sanitized := sanitizePath(projectPath)
	if len(sanitized) <= maxSanitizedLength {
		return "", false
	}
	prefix := sanitized[:maxSanitizedLength]
	entries, err := os.ReadDir(getProjectsDir())
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), prefix+"-") {
			return filepath.Join(getProjectsDir(), e.Name()), true
		}
	}
	return "", false
}

func validateUUID(s string) bool { return uuidRE.MatchString(s) }

// ─── Lite file read (head + tail) ─────────────────────────────────────────────

type liteFile struct {
	mtime int64
	size  int64
	head  string
	tail  string
}

func readSessionLite(path string) (*liteFile, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return nil, false
	}
	size := fi.Size()
	mtime := fi.ModTime().UnixMilli()

	headBuf := make([]byte, liteReadBufSize)
	n, _ := f.Read(headBuf)
	head := string(headBuf[:n])

	var tail string
	if size <= liteReadBufSize {
		tail = head
	} else {
		tailOffset := size - liteReadBufSize
		tailBuf := make([]byte, liteReadBufSize)
		if _, err := f.ReadAt(tailBuf, tailOffset); err == nil {
			tail = string(tailBuf)
		} else {
			tail = head
		}
	}

	return &liteFile{mtime: mtime, size: size, head: head, tail: tail}, true
}

// ─── Field extraction (no full JSON parse) ───────────────────────────────────

func extractJSONStringField(text, key string) string {
	for _, pattern := range []string{`"` + key + `":"`, `"` + key + `": "`} {
		idx := strings.Index(text, pattern)
		if idx < 0 {
			continue
		}
		start := idx + len(pattern)
		return scanJSONString(text, start)
	}
	return ""
}

func extractLastJSONStringField(text, key string) string {
	last := ""
	for _, pattern := range []string{`"` + key + `":"`, `"` + key + `": "`} {
		from := 0
		for {
			idx := strings.Index(text[from:], pattern)
			if idx < 0 {
				break
			}
			abs := from + idx
			start := abs + len(pattern)
			v := scanJSONString(text, start)
			if v != "" {
				last = v
			}
			from = start
		}
	}
	return last
}

func scanJSONString(text string, start int) string {
	var sb strings.Builder
	i := start
	for i < len(text) {
		ch := text[i]
		if ch == '\\' && i+1 < len(text) {
			sb.WriteByte(ch)
			sb.WriteByte(text[i+1])
			i += 2
			continue
		}
		if ch == '"' {
			var s string
			_ = json.Unmarshal([]byte(`"` + sb.String() + `"`), &s)
			if s == "" {
				return sb.String() // fallback: unescaped raw
			}
			return s
		}
		sb.WriteByte(ch)
		i++
	}
	return ""
}

// ─── First prompt extraction ──────────────────────────────────────────────────

func extractFirstPrompt(head string) string {
	commandFallback := ""
	for _, line := range strings.Split(head, "\n") {
		if !strings.Contains(line, `"type":"user"`) && !strings.Contains(line, `"type": "user"`) {
			continue
		}
		if strings.Contains(line, `"tool_result"`) {
			continue
		}
		if strings.Contains(line, `"isMeta":true`) || strings.Contains(line, `"isMeta": true`) {
			continue
		}
		if strings.Contains(line, `"isCompactSummary":true`) || strings.Contains(line, `"isCompactSummary": true`) {
			continue
		}

		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if entry["type"] != "user" {
			continue
		}
		msg, _ := entry["message"].(map[string]any)
		if msg == nil {
			continue
		}

		var texts []string
		switch c := msg["content"].(type) {
		case string:
			texts = []string{c}
		case []any:
			for _, b := range c {
				if bm, ok := b.(map[string]any); ok && bm["type"] == "text" {
					if t, ok := bm["text"].(string); ok {
						texts = append(texts, t)
					}
				}
			}
		}

		for _, raw := range texts {
			result := strings.ReplaceAll(strings.TrimSpace(raw), "\n", " ")
			if result == "" {
				continue
			}
			if m := commandNameRE.FindStringSubmatch(result); m != nil {
				if commandFallback == "" {
					commandFallback = m[1]
				}
				continue
			}
			if skipPromptRE.MatchString(result) {
				continue
			}
			if len([]rune(result)) > 200 {
				runes := []rune(result)
				result = string(runes[:200]) + "…"
			}
			return result
		}
	}
	if commandFallback != "" {
		return commandFallback
	}
	return ""
}

// ─── Parse session info from lite read ───────────────────────────────────────

func parseSessionInfoFromLite(sessionID string, lite *liteFile, projectPath string) (*sessiontypes.SDKSessionInfo, bool) {
	head, tail := lite.head, lite.tail

	// Skip sidechain sessions
	firstLine := head
	if idx := strings.Index(head, "\n"); idx >= 0 {
		firstLine = head[:idx]
	}
	if strings.Contains(firstLine, `"isSidechain":true`) || strings.Contains(firstLine, `"isSidechain": true`) {
		return nil, false
	}

	customTitle := coalesce(
		extractLastJSONStringField(tail, "customTitle"),
		extractLastJSONStringField(head, "customTitle"),
		extractLastJSONStringField(tail, "aiTitle"),
		extractLastJSONStringField(head, "aiTitle"),
	)
	firstPrompt := extractFirstPrompt(head)
	summary := coalesce(
		customTitle,
		extractLastJSONStringField(tail, "lastPrompt"),
		extractLastJSONStringField(tail, "summary"),
		firstPrompt,
	)
	if summary == "" {
		return nil, false
	}

	gitBranch := coalesce(
		extractLastJSONStringField(tail, "gitBranch"),
		extractJSONStringField(head, "gitBranch"),
	)
	sessionCwd := coalesce(extractJSONStringField(head, "cwd"), projectPath)

	// Tag: only from {"type":"tag"…} lines
	var tag string
	for _, ln := range reverseLines(tail) {
		if strings.HasPrefix(ln, `{"type":"tag"`) {
			tag = extractLastJSONStringField(ln, "tag")
			break
		}
	}

	// created_at from first entry timestamp
	var createdAt *int64
	if ts := extractJSONStringField(firstLine, "timestamp"); ts != "" {
		ts = strings.Replace(ts, "Z", "+00:00", 1)
		if t, err := time.Parse(time.RFC3339, ts); err == nil {
			ms := t.UnixMilli()
			createdAt = &ms
		}
	}

	info := &sessiontypes.SDKSessionInfo{
		SessionID:    sessionID,
		Summary:      summary,
		LastModified: lite.mtime,
		FileSize:     &lite.size,
		CreatedAt:    createdAt,
	}
	if customTitle != "" {
		info.CustomTitle = &customTitle
	}
	if firstPrompt != "" {
		info.FirstPrompt = &firstPrompt
	}
	if gitBranch != "" {
		info.GitBranch = &gitBranch
	}
	if sessionCwd != "" {
		info.Cwd = &sessionCwd
	}
	if tag != "" {
		info.Tag = &tag
	}
	return info, true
}

// ─── Read sessions from directory ────────────────────────────────────────────

func readSessionsFromDir(projectDir, projectPath string) []sessiontypes.SDKSessionInfo {
	entries, err := os.ReadDir(projectDir)
	if err != nil {
		return nil
	}
	var results []sessiontypes.SDKSessionInfo
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		sessionID := name[:len(name)-6]
		if !validateUUID(sessionID) {
			continue
		}
		lite, ok := readSessionLite(filepath.Join(projectDir, name))
		if !ok {
			continue
		}
		info, ok := parseSessionInfoFromLite(sessionID, lite, projectPath)
		if ok {
			results = append(results, *info)
		}
	}
	return results
}

// ─── Worktree discovery ───────────────────────────────────────────────────────

func getWorktreePaths(cwd string) []string {
	out, err := exec.Command("git", "-C", cwd, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return nil
	}
	var paths []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "worktree ") {
			paths = append(paths, norm.NFC.String(strings.TrimPrefix(line, "worktree ")))
		}
	}
	return paths
}

// ─── Public API ───────────────────────────────────────────────────────────────

// ListSessions returns sessions sorted by last_modified descending.
// directory may be empty to list all sessions across all projects.
func ListSessions(directory *string, limit *int, offset int, includeWorktrees bool) ([]sessiontypes.SDKSessionInfo, error) {
	if directory != nil && *directory != "" {
		return listSessionsForProject(*directory, limit, offset, includeWorktrees), nil
	}
	return listAllSessions(limit, offset), nil
}

func listSessionsForProject(directory string, limit *int, offset int, includeWorktrees bool) []sessiontypes.SDKSessionInfo {
	canonical := canonicalizePath(directory)

	var worktreePaths []string
	if includeWorktrees {
		worktreePaths = getWorktreePaths(canonical)
	}

	if len(worktreePaths) <= 1 {
		projectDir, ok := findProjectDir(canonical)
		if !ok {
			return nil
		}
		sessions := readSessionsFromDir(projectDir, canonical)
		return applyPagination(dedup(sessions), limit, offset)
	}

	// Multi-worktree
	seen := map[string]bool{}
	var all []sessiontypes.SDKSessionInfo

	if projectDir, ok := findProjectDir(canonical); ok {
		base := filepath.Base(projectDir)
		seen[strings.ToLower(base)] = true
		all = append(all, readSessionsFromDir(projectDir, canonical)...)
	}

	projectsDir := getProjectsDir()
	entries, _ := os.ReadDir(projectsDir)

	for _, wt := range worktreePaths {
		sanitized := sanitizePath(wt)
		prefix := strings.ToLower(sanitized)

		for _, e := range entries {
			dn := strings.ToLower(e.Name())
			if seen[dn] {
				continue
			}
			isMatch := dn == prefix ||
				(len(prefix) >= maxSanitizedLength && strings.HasPrefix(dn, prefix+"-"))
			if isMatch {
				seen[dn] = true
				dir := filepath.Join(projectsDir, e.Name())
				all = append(all, readSessionsFromDir(dir, wt)...)
			}
		}
	}

	return applyPagination(dedup(all), limit, offset)
}

func listAllSessions(limit *int, offset int) []sessiontypes.SDKSessionInfo {
	entries, err := os.ReadDir(getProjectsDir())
	if err != nil {
		return nil
	}
	var all []sessiontypes.SDKSessionInfo
	for _, e := range entries {
		if e.IsDir() {
			dir := filepath.Join(getProjectsDir(), e.Name())
			all = append(all, readSessionsFromDir(dir, "")...)
		}
	}
	return applyPagination(dedup(all), limit, offset)
}

// GetSessionInfo returns metadata for a single session.
func GetSessionInfo(sessionID string, directory *string) (*sessiontypes.SDKSessionInfo, error) {
	if !validateUUID(sessionID) {
		return nil, nil
	}
	fileName := sessionID + ".jsonl"

	if directory != nil && *directory != "" {
		canonical := canonicalizePath(*directory)
		if projectDir, ok := findProjectDir(canonical); ok {
			if lite, ok := readSessionLite(filepath.Join(projectDir, fileName)); ok {
				info, ok := parseSessionInfoFromLite(sessionID, lite, canonical)
				if ok {
					return info, nil
				}
			}
		}
		// Worktree fallback
		for _, wt := range getWorktreePaths(canonical) {
			if wt == canonical {
				continue
			}
			if projectDir, ok := findProjectDir(wt); ok {
				if lite, ok := readSessionLite(filepath.Join(projectDir, fileName)); ok {
					info, ok := parseSessionInfoFromLite(sessionID, lite, wt)
					if ok {
						return info, nil
					}
				}
			}
		}
		return nil, nil
	}

	// Search all project dirs
	entries, err := os.ReadDir(getProjectsDir())
	if err != nil {
		return nil, nil
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(getProjectsDir(), e.Name(), fileName)
		if lite, ok := readSessionLite(path); ok {
			info, ok := parseSessionInfoFromLite(sessionID, lite, "")
			if ok {
				return info, nil
			}
		}
	}
	return nil, nil
}

// GetSessionMessages reads and reconstructs the conversation chain from a session file.
func GetSessionMessages(sessionID string, directory *string, limit *int, offset int) ([]sessiontypes.SessionMessage, error) {
	if !validateUUID(sessionID) {
		return nil, nil
	}

	content, err := readSessionFile(sessionID, directory)
	if err != nil || content == "" {
		return nil, nil
	}

	entries := parseTranscriptEntries(content)
	chain := buildConversationChain(entries)

	var visible []map[string]any
	for _, e := range chain {
		if isVisibleMessage(e) {
			visible = append(visible, e)
		}
	}

	messages := make([]sessiontypes.SessionMessage, 0, len(visible))
	for _, e := range visible {
		messages = append(messages, toSessionMessage(e))
	}

	// Pagination
	if offset > 0 && offset < len(messages) {
		messages = messages[offset:]
	} else if offset >= len(messages) {
		return nil, nil
	}
	if limit != nil && *limit > 0 && *limit < len(messages) {
		messages = messages[:*limit]
	}
	return messages, nil
}

// ─── Transcript parsing ───────────────────────────────────────────────────────

var transcriptTypes = map[string]bool{
	"user": true, "assistant": true, "progress": true, "system": true, "attachment": true,
}

func readSessionFile(sessionID string, directory *string) (string, error) {
	fileName := sessionID + ".jsonl"

	if directory != nil && *directory != "" {
		canonical := canonicalizePath(*directory)
		if projectDir, ok := findProjectDir(canonical); ok {
			if content, err := readSessionFileSafe(filepath.Join(projectDir, fileName)); err == nil {
				return content, nil
			}
		}
		for _, wt := range getWorktreePaths(canonical) {
			if wt == canonical {
				continue
			}
			if projectDir, ok := findProjectDir(wt); ok {
				if content, err := readSessionFileSafe(filepath.Join(projectDir, fileName)); err == nil {
					return content, nil
				}
			}
		}
		return "", nil
	}

	entries, err := os.ReadDir(getProjectsDir())
	if err != nil {
		return "", nil
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if content, err := readSessionFileSafe(filepath.Join(getProjectsDir(), e.Name(), fileName)); err == nil {
			return content, nil
		}
	}
	return "", nil
}

// readSessionFileSafe reads a session file, refusing to load files larger than
// maxSessionFileSize to protect against OOM on corrupt/huge files.
func readSessionFileSafe(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if fi.Size() > maxSessionFileSize {
		return "", fmt.Errorf("session file too large (%d bytes): %s", fi.Size(), path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

func parseTranscriptEntries(content string) []map[string]any {
	var entries []map[string]any
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		t, _ := entry["type"].(string)
		uuid, _ := entry["uuid"].(string)
		if transcriptTypes[t] && uuid != "" {
			entries = append(entries, entry)
		}
	}
	return entries
}

func buildConversationChain(entries []map[string]any) []map[string]any {
	if len(entries) == 0 {
		return nil
	}

	byUUID := make(map[string]map[string]any, len(entries))
	entryIndex := make(map[string]int, len(entries))
	for i, e := range entries {
		uuid := e["uuid"].(string)
		byUUID[uuid] = e
		entryIndex[uuid] = i
	}

	// Find terminal entries (no children point to them via parentUuid)
	parentUUIDs := make(map[string]bool)
	for _, e := range entries {
		if p, ok := e["parentUuid"].(string); ok && p != "" {
			parentUUIDs[p] = true
		}
	}

	var leaves []map[string]any
	for _, e := range entries {
		if !parentUUIDs[e["uuid"].(string)] {
			// Walk to nearest user/assistant leaf
			cur := e
			seen := map[string]bool{}
			for cur != nil {
				uid := cur["uuid"].(string)
				if seen[uid] {
					break
				}
				seen[uid] = true
				if t, _ := cur["type"].(string); t == "user" || t == "assistant" {
					leaves = append(leaves, cur)
					break
				}
				p, _ := cur["parentUuid"].(string)
				if p == "" {
					break
				}
				cur = byUUID[p]
			}
		}
	}
	if len(leaves) == 0 {
		return nil
	}

	// Prefer main-chain (non-sidechain, non-team, non-meta) leaf with highest index
	isMain := func(e map[string]any) bool {
		sc, _ := e["isSidechain"].(bool)
		meta, _ := e["isMeta"].(bool)
		_, hasTeam := e["teamName"]
		return !sc && !meta && !hasTeam
	}
	mainLeaves := filterMap(leaves, isMain)
	if len(mainLeaves) == 0 {
		mainLeaves = leaves
	}
	leaf := bestByIndex(mainLeaves, entryIndex)

	// Walk from leaf to root
	var chain []map[string]any
	seen := map[string]bool{}
	cur := leaf
	for cur != nil {
		uid := cur["uuid"].(string)
		if seen[uid] {
			break
		}
		seen[uid] = true
		chain = append(chain, cur)
		p, _ := cur["parentUuid"].(string)
		if p == "" {
			break
		}
		cur = byUUID[p]
	}
	// Reverse to get chronological order
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

func isVisibleMessage(e map[string]any) bool {
	t, _ := e["type"].(string)
	if t != "user" && t != "assistant" {
		return false
	}
	if m, _ := e["isMeta"].(bool); m {
		return false
	}
	if sc, _ := e["isSidechain"].(bool); sc {
		return false
	}
	_, hasTeam := e["teamName"]
	return !hasTeam
}

func toSessionMessage(e map[string]any) sessiontypes.SessionMessage {
	t, _ := e["type"].(string)
	uuid, _ := e["uuid"].(string)
	sessionID, _ := e["sessionId"].(string)
	return sessiontypes.SessionMessage{
		Type:      t,
		UUID:      uuid,
		SessionID: sessionID,
		Message:   e["message"],
	}
}

// ─── helpers ──────────────────────────────────────────────────────────────────

func dedup(sessions []sessiontypes.SDKSessionInfo) []sessiontypes.SDKSessionInfo {
	byID := make(map[string]sessiontypes.SDKSessionInfo, len(sessions))
	for _, s := range sessions {
		if existing, ok := byID[s.SessionID]; !ok || s.LastModified > existing.LastModified {
			byID[s.SessionID] = s
		}
	}
	out := make([]sessiontypes.SDKSessionInfo, 0, len(byID))
	for _, s := range byID {
		out = append(out, s)
	}
	return out
}

func applyPagination(sessions []sessiontypes.SDKSessionInfo, limit *int, offset int) []sessiontypes.SDKSessionInfo {
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].LastModified > sessions[j].LastModified
	})
	if offset > 0 && offset < len(sessions) {
		sessions = sessions[offset:]
	} else if offset >= len(sessions) {
		return nil
	}
	if limit != nil && *limit > 0 && *limit < len(sessions) {
		sessions = sessions[:*limit]
	}
	return sessions
}

func coalesce(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func reverseLines(s string) []string {
	lines := strings.Split(s, "\n")
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return lines
}

func filterMap(in []map[string]any, pred func(map[string]any) bool) []map[string]any {
	var out []map[string]any
	for _, m := range in {
		if pred(m) {
			out = append(out, m)
		}
	}
	return out
}

func bestByIndex(candidates []map[string]any, index map[string]int) map[string]any {
	best := candidates[0]
	bestIdx := index[best["uuid"].(string)]
	for _, c := range candidates[1:] {
		if idx := index[c["uuid"].(string)]; idx > bestIdx {
			best = c
			bestIdx = idx
		}
	}
	return best
}

// sanitizeUnicode removes dangerous Unicode characters (matches Python implementation).
func sanitizeUnicode(s string) string {
	// NFKC normalisation + strip Cf/Co/Cn categories
	current := s
	for i := 0; i < 10; i++ {
		prev := current
		current = norm.NFKC.String(current)
		var sb strings.Builder
		for _, r := range current {
			cat := unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) || !unicode.IsPrint(r)
			if !cat {
				sb.WriteRune(r)
			}
		}
		current = sb.String()
		if current == prev {
			break
		}
	}
	return current
}
