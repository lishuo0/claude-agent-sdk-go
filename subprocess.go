package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lishuo0/claude-agent-sdk-go/internal/transport"
)

const (
	defaultMaxBufferSize = 1024 * 1024 // 1 MB
	minimumCLIVersion    = "2.0.0"
	claudeCodeEntrypoint = "sdk-go"
)

// SDKVersion is injected at build time; falls back to "dev".
var SDKVersion = "dev"

// SubprocessCLITransport implements Transport by managing a Claude Code CLI subprocess.
type SubprocessCLITransport struct {
	options       *AgentOptions
	log           *slog.Logger
	cliPath       string
	maxBufferSize int

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser

	ready   atomic.Bool
	writeMu sync.Mutex

	stdinMu   sync.Mutex
	stdinOpen bool

	// waitOnce ensures cmd.Wait() is called exactly once.
	// waitDone is closed when Wait() returns.
	waitOnce sync.Once
	waitDone chan struct{}
	waitErr  error

	// stderrDone is closed when pipeStderr goroutine exits.
	stderrDone chan struct{}
}

// NewSubprocessCLITransport creates a transport for the given options.
func NewSubprocessCLITransport(opts *AgentOptions) transport.Transport {
	bufSize := defaultMaxBufferSize
	if opts.MaxBufferSize != nil {
		bufSize = *opts.MaxBufferSize
	}
	cliPath := ""
	if opts.CliPath != nil {
		cliPath = *opts.CliPath
	}
	return &SubprocessCLITransport{
		options:       opts,
		log:           resolveLogger(opts),
		cliPath:       cliPath,
		maxBufferSize: bufSize,
		waitDone:      make(chan struct{}),
		stderrDone:    make(chan struct{}),
	}
}

// ─── Connect ────────────────────────────────────────────────────────────────

func (t *SubprocessCLITransport) Connect(ctx context.Context) error {
	if t.ready.Load() {
		return nil
	}

	if t.cliPath == "" {
		p, err := t.findCLI()
		if err != nil {
			return err
		}
		t.cliPath = p
	}

	if os.Getenv("CLAUDE_AGENT_SDK_SKIP_VERSION_CHECK") == "" {
		_ = t.checkVersion(ctx)
	}

	args := t.buildCommand()
	t.cmd = exec.CommandContext(ctx, args[0], args[1:]...)
	t.cmd.Env = t.buildEnv()
	if t.options.Cwd != nil {
		t.cmd.Dir = *t.options.Cwd
	}

	var err error
	if t.stdin, err = t.cmd.StdinPipe(); err != nil {
		return &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "stdin pipe: " + err.Error()}}
	}
	if t.stdout, err = t.cmd.StdoutPipe(); err != nil {
		_ = t.stdin.Close()
		return &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "stdout pipe: " + err.Error()}}
	}
	if t.options.Stderr != nil {
		if t.stderr, err = t.cmd.StderrPipe(); err != nil {
			_ = t.stdin.Close()
			_ = t.stdout.Close()
			return &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "stderr pipe: " + err.Error()}}
		}
	}

	if err = t.cmd.Start(); err != nil {
		_ = t.stdin.Close()
		_ = t.stdout.Close()
		if t.stderr != nil {
			_ = t.stderr.Close()
		}
		if strings.Contains(err.Error(), "no such file") {
			return &CLINotFoundError{ClaudeSDKError: ClaudeSDKError{Message: "Claude Code not found at: " + t.cliPath}}
		}
		return &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "start: " + err.Error()}}
	}

	t.stdinMu.Lock()
	t.stdinOpen = true
	t.stdinMu.Unlock()

	t.ready.Store(true)
	t.log.Info("claude CLI started", "path", t.cliPath)

	if t.options.Stderr != nil && t.stderr != nil {
		go t.pipeStderr(ctx)
	} else {
		close(t.stderrDone)
	}
	return nil
}

// ─── Write ───────────────────────────────────────────────────────────────────

func (t *SubprocessCLITransport) Write(data string) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	if !t.ready.Load() {
		return &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "transport not ready"}}
	}
	t.stdinMu.Lock()
	open := t.stdinOpen
	t.stdinMu.Unlock()
	if !open {
		return &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "stdin closed"}}
	}
	if _, err := io.WriteString(t.stdin, data); err != nil {
		t.ready.Store(false)
		return &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "write: " + err.Error()}}
	}
	return nil
}

// ─── ReadMessages ─────────────────────────────────────────────────────────────

func (t *SubprocessCLITransport) ReadMessages(ctx context.Context) <-chan transport.ReadResult {
	ch := make(chan transport.ReadResult, 64)
	go t.readLoop(ctx, ch)
	return ch
}

func (t *SubprocessCLITransport) readLoop(ctx context.Context, ch chan<- transport.ReadResult) {
	defer close(ch)

	sc := bufio.NewScanner(t.stdout)
	sc.Buffer(make([]byte, t.maxBufferSize), t.maxBufferSize)

	var buf strings.Builder

	for sc.Scan() {
		select {
		case <-ctx.Done():
			return
		default:
		}

		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if buf.Len() == 0 && !strings.HasPrefix(line, "{") {
			continue // skip non-JSON lines (sandbox debug output etc.)
		}

		buf.WriteString(line)

		if buf.Len() > t.maxBufferSize {
			ch <- transport.ReadResult{Err: &CLIJSONDecodeError{
				ClaudeSDKError: ClaudeSDKError{Message: fmt.Sprintf("buffer exceeded %d bytes", t.maxBufferSize)},
			}}
			buf.Reset()
			continue
		}

		var data map[string]any
		if err := json.Unmarshal([]byte(buf.String()), &data); err != nil {
			continue // incomplete JSON — keep accumulating
		}
		buf.Reset()
		t.log.Debug("message received", "type", data["type"])
		select {
		case ch <- transport.ReadResult{Data: data}:
		case <-ctx.Done():
			return
		}
	}

	if err := sc.Err(); err != nil && ctx.Err() == nil {
		ch <- transport.ReadResult{Err: &CLIConnectionError{ClaudeSDKError: ClaudeSDKError{Message: "stdout: " + err.Error()}}}
	}

	if t.cmd != nil {
		t.waitOnce.Do(func() {
			t.waitErr = t.cmd.Wait()
			close(t.waitDone)
		})
		if ee, ok := t.waitErr.(*exec.ExitError); ok && ee.ExitCode() != 0 {
			select {
			case ch <- transport.ReadResult{Err: &ProcessError{
				ClaudeSDKError: ClaudeSDKError{Message: fmt.Sprintf("exit code %d", ee.ExitCode())},
				ExitCode:       ee.ExitCode(),
			}}:
			default:
			}
		}
	}
}

// ─── EndInput / Close ─────────────────────────────────────────────────────────

func (t *SubprocessCLITransport) EndInput() error {
	t.stdinMu.Lock()
	defer t.stdinMu.Unlock()
	if !t.stdinOpen {
		return nil
	}
	t.stdinOpen = false
	if t.stdin != nil {
		return t.stdin.Close()
	}
	return nil
}

func (t *SubprocessCLITransport) Close() error {
	t.log.Info("closing CLI transport")
	t.ready.Store(false)
	_ = t.EndInput()

	if t.cmd == nil || t.cmd.Process == nil {
		return nil
	}

	select {
	case <-t.waitDone:
		<-t.stderrDone
		return nil
	case <-time.After(5 * time.Second):
	}

	_ = t.cmd.Process.Signal(os.Interrupt)
	select {
	case <-t.waitDone:
		<-t.stderrDone
		return nil
	case <-time.After(5 * time.Second):
	}

	_ = t.cmd.Process.Kill()
	// If readLoop never ran (e.g. Connect failed after Start), call Wait here.
	t.waitOnce.Do(func() {
		t.waitErr = t.cmd.Wait()
		close(t.waitDone)
	})
	<-t.waitDone
	<-t.stderrDone
	return nil
}

func (t *SubprocessCLITransport) IsReady() bool { return t.ready.Load() }

// ─── buildCommand ─────────────────────────────────────────────────────────────

func (t *SubprocessCLITransport) buildCommand() []string {
	opts := t.options
	cmd := []string{t.cliPath, "--output-format", "stream-json", "--verbose"}

	// System prompt
	switch sp := opts.SystemPrompt.(type) {
	case nil:
		cmd = append(cmd, "--system-prompt", "")
	case string:
		cmd = append(cmd, "--system-prompt", sp)
	case *SystemPromptPreset:
		// The CLI does not support --system-prompt-preset; omitting --system-prompt
		// causes the CLI to use its built-in default prompt.  Append is still
		// supported via --append-system-prompt.
		if sp.Append != "" {
			cmd = append(cmd, "--append-system-prompt", sp.Append)
		}
	case SystemPromptPreset:
		if sp.Append != "" {
			cmd = append(cmd, "--append-system-prompt", sp.Append)
		}
	case *SystemPromptFile:
		cmd = append(cmd, "--system-prompt-file", sp.Path)
	case SystemPromptFile:
		cmd = append(cmd, "--system-prompt-file", sp.Path)
	}

	// Tools
	switch tools := opts.Tools.(type) {
	case []string:
		if len(tools) == 0 {
			cmd = append(cmd, "--tools", "")
		} else {
			cmd = append(cmd, "--tools", strings.Join(tools, ","))
		}
	case string:
		cmd = append(cmd, "--tools", tools)
	case *ToolsPreset:
		// The CLI does not support --tools-preset; map to --tools values instead.
		// "none" → --tools "" (disable all tools)
		// "default" / "claude_code" / anything else → --tools default
		if tools != nil {
			if tools.Preset == "none" {
				cmd = append(cmd, "--tools", "")
			} else if tools.Preset != "" {
				cmd = append(cmd, "--tools", "default")
			}
		}
	case ToolsPreset:
		if tools.Preset == "none" {
			cmd = append(cmd, "--tools", "")
		} else if tools.Preset != "" {
			cmd = append(cmd, "--tools", "default")
		}
	}

	if len(opts.AllowedTools) > 0 {
		cmd = append(cmd, "--allowedTools", strings.Join(opts.AllowedTools, ","))
	}
	if len(opts.DisallowedTools) > 0 {
		cmd = append(cmd, "--disallowedTools", strings.Join(opts.DisallowedTools, ","))
	}
	if opts.MaxTurns != nil {
		cmd = append(cmd, "--max-turns", strconv.Itoa(*opts.MaxTurns))
	}
	if opts.MaxBudgetUSD != nil {
		cmd = append(cmd, "--max-budget-usd", strconv.FormatFloat(*opts.MaxBudgetUSD, 'f', -1, 64))
	}
	if opts.TaskBudget != nil {
		cmd = append(cmd, "--task-budget", strconv.Itoa(opts.TaskBudget.Total))
	}
	if opts.Model != nil {
		cmd = append(cmd, "--model", *opts.Model)
	}
	if opts.FallbackModel != nil {
		cmd = append(cmd, "--fallback-model", *opts.FallbackModel)
	}
	if len(opts.Betas) > 0 {
		cmd = append(cmd, "--betas", strings.Join(opts.Betas, ","))
	}
	if opts.PermissionPromptToolName != nil {
		cmd = append(cmd, "--permission-prompt-tool", *opts.PermissionPromptToolName)
	}
	if opts.PermissionMode != "" {
		cmd = append(cmd, "--permission-mode", string(opts.PermissionMode))
	}
	if opts.ContinueConversation {
		cmd = append(cmd, "--continue")
	}
	if opts.Resume != nil {
		cmd = append(cmd, "--resume", *opts.Resume)
	}
	if opts.SessionID != nil {
		cmd = append(cmd, "--session-id", *opts.SessionID)
	}

	if sv := t.buildSettingsValue(); sv != "" {
		cmd = append(cmd, "--settings", sv)
	}
	for _, dir := range opts.AddDirs {
		cmd = append(cmd, "--add-dir", dir)
	}
	if mcpJSON := t.buildMcpConfig(); mcpJSON != "" {
		cmd = append(cmd, "--mcp-config", mcpJSON)
	}
	if opts.IncludePartialMessages {
		cmd = append(cmd, "--include-partial-messages")
	}
	if opts.ForkSession {
		cmd = append(cmd, "--fork-session")
	}
	if len(opts.SettingSources) > 0 {
		ss := make([]string, len(opts.SettingSources))
		for i, s := range opts.SettingSources {
			ss[i] = string(s)
		}
		cmd = append(cmd, "--setting-sources", strings.Join(ss, ","))
	}
	for _, plugin := range opts.Plugins {
		if plugin.Type == "local" {
			cmd = append(cmd, "--plugin-dir", plugin.Path)
		}
	}

	// Thinking
	if opts.Thinking != nil {
		switch th := opts.Thinking.(type) {
		case ThinkingConfigAdaptive:
			cmd = append(cmd, "--max-thinking-tokens", "32000")
		case ThinkingConfigEnabled:
			cmd = append(cmd, "--max-thinking-tokens", strconv.Itoa(th.BudgetTokens))
		case ThinkingConfigDisabled:
			cmd = append(cmd, "--max-thinking-tokens", "0")
		}
	}
	if opts.Effort != nil {
		cmd = append(cmd, "--effort", *opts.Effort)
	}
	if opts.OutputFormat != nil {
		if typ, ok := opts.OutputFormat["type"].(string); ok && typ == "json_schema" {
			if schema, ok := opts.OutputFormat["schema"]; ok {
				if b, err := json.Marshal(schema); err == nil {
					cmd = append(cmd, "--json-schema", string(b))
				}
			}
		}
	}

	for flag, val := range opts.ExtraArgs {
		if val == nil {
			cmd = append(cmd, "--"+flag)
		} else {
			cmd = append(cmd, "--"+flag, *val)
		}
	}
	if opts.User != nil {
		cmd = append(cmd, "--user", *opts.User)
	}

	cmd = append(cmd, "--input-format", "stream-json")
	return cmd
}

func (t *SubprocessCLITransport) buildSettingsValue() string {
	opts := t.options
	if opts.Sandbox == nil && opts.Settings == nil {
		return ""
	}
	if opts.Settings != nil && opts.Sandbox == nil {
		return *opts.Settings
	}
	obj := map[string]any{}
	if opts.Settings != nil {
		s := strings.TrimSpace(*opts.Settings)
		if strings.HasPrefix(s, "{") {
			_ = json.Unmarshal([]byte(s), &obj)
		}
	}
	if opts.Sandbox != nil {
		obj["sandbox"] = opts.Sandbox
	}
	b, _ := json.Marshal(obj)
	return string(b)
}

func (t *SubprocessCLITransport) buildMcpConfig() string {
	if len(t.options.McpServers) == 0 {
		return ""
	}
	servers := map[string]any{}
	for name, cfg := range t.options.McpServers {
		switch c := cfg.(type) {
		case McpSdkServerConfig:
			servers[name] = map[string]any{"type": "sdk", "name": c.Name}
		case *McpSdkServerConfig:
			servers[name] = map[string]any{"type": "sdk", "name": c.Name}
		case McpStdioServerConfig:
			m := map[string]any{"command": c.Command}
			if len(c.Args) > 0 {
				m["args"] = c.Args
			}
			if len(c.Env) > 0 {
				m["env"] = c.Env
			}
			servers[name] = m
		case *McpStdioServerConfig:
			m := map[string]any{"command": c.Command}
			if len(c.Args) > 0 {
				m["args"] = c.Args
			}
			if len(c.Env) > 0 {
				m["env"] = c.Env
			}
			servers[name] = m
		case McpSSEServerConfig:
			m := map[string]any{"type": "sse", "url": c.URL}
			if len(c.Headers) > 0 {
				m["headers"] = c.Headers
			}
			servers[name] = m
		case McpHttpServerConfig:
			m := map[string]any{"type": "http", "url": c.URL}
			if len(c.Headers) > 0 {
				m["headers"] = c.Headers
			}
			servers[name] = m
		}
	}
	if len(servers) == 0 {
		return ""
	}
	b, _ := json.Marshal(map[string]any{"mcpServers": servers})
	return string(b)
}

// ─── buildEnv ─────────────────────────────────────────────────────────────────

func (t *SubprocessCLITransport) buildEnv() []string {
	env := make(map[string]string)
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok && k != "CLAUDECODE" {
			env[k] = v
		}
	}
	env["CLAUDE_CODE_ENTRYPOINT"] = claudeCodeEntrypoint
	env["CLAUDE_AGENT_SDK_VERSION"] = SDKVersion
	for k, v := range t.options.Env {
		env[k] = v
	}
	if t.options.EnableFileCheckpointing {
		env["CLAUDE_CODE_ENABLE_SDK_FILE_CHECKPOINTING"] = "true"
	}
	if t.options.Cwd != nil {
		env["PWD"] = *t.options.Cwd
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// ─── findCLI ──────────────────────────────────────────────────────────────────

func (t *SubprocessCLITransport) findCLI() (string, error) {
	if p, err := exec.LookPath("claude"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	var candidates []string
	if runtime.GOOS == "windows" {
		candidates = []string{
			filepath.Join(home, "node_modules", ".bin", "claude.cmd"),
			filepath.Join(home, "AppData", "Roaming", "npm", "claude.cmd"),
		}
	} else {
		candidates = []string{
			filepath.Join(home, ".npm-global", "bin", "claude"),
			"/usr/local/bin/claude",
			filepath.Join(home, ".local", "bin", "claude"),
			filepath.Join(home, "node_modules", ".bin", "claude"),
			filepath.Join(home, ".yarn", "bin", "claude"),
			filepath.Join(home, ".claude", "local", "claude"),
		}
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", &CLINotFoundError{ClaudeSDKError: ClaudeSDKError{
		Message: "Claude Code not found. Install with:\n  npm install -g @anthropic-ai/claude-code",
	}}
}

// ─── version check ────────────────────────────────────────────────────────────

func (t *SubprocessCLITransport) checkVersion(ctx context.Context) error {
	ctx2, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx2, t.cliPath, "-v").Output()
	if err != nil {
		return nil
	}
	ver := strings.TrimSpace(string(out))
	if !versionAtLeast(ver, minimumCLIVersion) {
		fmt.Fprintf(os.Stderr,
			"[claude-agent-sdk-go] WARNING: Claude Code %s < minimum %s\n", ver, minimumCLIVersion)
	}
	return nil
}

func versionAtLeast(got, min string) bool {
	g, m := splitVer(got), splitVer(min)
	for i := 0; i < 3; i++ {
		if g[i] > m[i] {
			return true
		}
		if g[i] < m[i] {
			return false
		}
	}
	return true
}

func splitVer(v string) [3]int {
	var out [3]int
	parts := strings.SplitN(v, ".", 3)
	for i, p := range parts {
		if i >= 3 {
			break
		}
		p = strings.Fields(p)[0]
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

// ─── stderr pipe ──────────────────────────────────────────────────────────────

func (t *SubprocessCLITransport) pipeStderr(ctx context.Context) {
	defer close(t.stderrDone)
	sc := bufio.NewScanner(t.stderr)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if !sc.Scan() {
			return
		}
		if t.options.Stderr != nil {
			t.options.Stderr(sc.Text())
		}
	}
}
