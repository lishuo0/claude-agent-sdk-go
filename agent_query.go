package claude

// agentQuery manages the bidirectional control protocol on top of a Transport.
// It routes control messages, executes hook callbacks, handles SDK MCP requests,
// and exposes a clean channel of SDK messages to callers.
//
// This is an internal type; callers use the Query function or ClaudeClient.

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lishuo0/claude-agent-sdk-go/internal/transport"
)

// controlResult is the response to a pending control request.
type controlResult struct {
	data map[string]any
	err  error
}

// maxConcurrentHooks is the maximum number of hook control requests handled
// simultaneously. This prevents runaway CLI behaviour from exhausting goroutines.
const maxConcurrentHooks = 64

type agentQuery struct {
	tr                transport.Transport
	canUseTool        CanUseTool
	hooks             map[string][]map[string]any // event → []matcher{matcher, hookCallbackIds, timeout}
	sdkMcpServers     map[string]*SdkMcpServer
	agents            map[string]map[string]any
	initializeTimeout time.Duration

	// Control protocol state
	pendingMu  sync.Mutex
	pending    map[string]chan controlResult // request_id → response channel
	reqCounter atomic.Int64
	hookCBsMu  sync.RWMutex
	hookCBs    map[string]HookCallback // callback_id → func
	nextCBID   int

	// hookSem limits concurrent hook handler goroutines.
	hookSem chan struct{}

	// Message stream (SDK-visible messages, not control messages)
	msgCh chan map[string]any

	// firstResult signals when the first "result" message arrives so we
	// know it's safe to close stdin (EndInput).
	firstResultOnce sync.Once
	firstResultCh   chan struct{}

	// inflight tracks spawned control-request goroutines for cancellation.
	inflightMu sync.Mutex
	inflight   map[string]context.CancelFunc

	// initResult stores the initialize response for GetServerInfo.
	initResult map[string]any

	closed atomic.Bool
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newAgentQuery(
	tr transport.Transport,
	canUseTool CanUseTool,
	hooks map[string][]map[string]any,
	sdkMcpServers map[string]*SdkMcpServer,
	agents map[string]map[string]any,
	initializeTimeout time.Duration,
) *agentQuery {
	return &agentQuery{
		tr:                tr,
		canUseTool:        canUseTool,
		hooks:             hooks,
		sdkMcpServers:     sdkMcpServers,
		agents:            agents,
		initializeTimeout: initializeTimeout,
		pending:           make(map[string]chan controlResult),
		hookCBs:           make(map[string]HookCallback),
		msgCh:             make(chan map[string]any, 256),
		firstResultCh:     make(chan struct{}),
		inflight:          make(map[string]context.CancelFunc),
		hookSem:           make(chan struct{}, maxConcurrentHooks),
	}
}

// ─── Start / Initialize ───────────────────────────────────────────────────────

// start launches the background read goroutine.
func (q *agentQuery) start(ctx context.Context) {
	ctx, q.cancel = context.WithCancel(ctx)
	q.wg.Add(1)
	go q.readLoop(ctx)
}

// initialize sends the initialize control request and waits for the response.
// Must be called after start.
func (q *agentQuery) initialize(ctx context.Context) (map[string]any, error) {
	// Build hooks config and register callbacks
	hooksConfig := map[string]any{}
	for event, matchers := range q.hooks {
		items := make([]map[string]any, 0, len(matchers))
		for _, matcher := range matchers {
			cbIDs := []string{}
			if callbacks, ok := matcher["hooks"].([]HookCallback); ok {
				q.hookCBsMu.Lock()
				for _, cb := range callbacks {
					id := fmt.Sprintf("hook_%d", q.nextCBID)
					q.nextCBID++
					q.hookCBs[id] = cb
					cbIDs = append(cbIDs, id)
				}
				q.hookCBsMu.Unlock()
			}
			item := map[string]any{
				"matcher":         matcher["matcher"],
				"hookCallbackIds": cbIDs,
			}
			if t, ok := matcher["timeout"]; ok && t != nil {
				item["timeout"] = t
			}
			items = append(items, item)
		}
		hooksConfig[event] = items
	}

	req := map[string]any{"subtype": "initialize"}
	if len(hooksConfig) > 0 {
		req["hooks"] = hooksConfig
	}
	if len(q.agents) > 0 {
		req["agents"] = q.agents
	}

	resp, err := q.sendControlRequest(ctx, req, q.initializeTimeout)
	if err != nil {
		return nil, err
	}
	q.initResult = resp
	return resp, nil
}

// ─── Message stream ───────────────────────────────────────────────────────────

// messages returns a channel of raw SDK messages (not control messages).
// The channel is closed when the stream ends.
func (q *agentQuery) messages() <-chan map[string]any { return q.msgCh }

// ─── WaitForResultAndEndInput ────────────────────────────────────────────────

// waitForResultAndEndInput waits for the first result message (if hooks or
// MCP servers are active) then closes stdin.
func (q *agentQuery) waitForResultAndEndInput(ctx context.Context) {
	if len(q.sdkMcpServers) > 0 || len(q.hooks) > 0 {
		select {
		case <-q.firstResultCh:
		case <-ctx.Done():
		}
	}
	_ = q.tr.EndInput()
}

// ─── Control methods (SDK → CLI) ──────────────────────────────────────────────

func (q *agentQuery) interrupt(ctx context.Context) error {
	_, err := q.sendControlRequest(ctx, map[string]any{"subtype": "interrupt"}, 30*time.Second)
	return err
}

func (q *agentQuery) setPermissionMode(ctx context.Context, mode PermissionMode) error {
	_, err := q.sendControlRequest(ctx, map[string]any{"subtype": "set_permission_mode", "mode": string(mode)}, 30*time.Second)
	return err
}

func (q *agentQuery) setModel(ctx context.Context, model *string) error {
	_, err := q.sendControlRequest(ctx, map[string]any{"subtype": "set_model", "model": model}, 30*time.Second)
	return err
}

func (q *agentQuery) getMcpStatus(ctx context.Context) (map[string]any, error) {
	return q.sendControlRequest(ctx, map[string]any{"subtype": "mcp_status"}, 30*time.Second)
}

func (q *agentQuery) getContextUsage(ctx context.Context) (map[string]any, error) {
	return q.sendControlRequest(ctx, map[string]any{"subtype": "get_context_usage"}, 30*time.Second)
}

func (q *agentQuery) reconnectMcpServer(ctx context.Context, serverName string) error {
	_, err := q.sendControlRequest(ctx, map[string]any{"subtype": "mcp_reconnect", "serverName": serverName}, 30*time.Second)
	return err
}

func (q *agentQuery) toggleMcpServer(ctx context.Context, serverName string, enabled bool) error {
	_, err := q.sendControlRequest(ctx, map[string]any{"subtype": "mcp_toggle", "serverName": serverName, "enabled": enabled}, 30*time.Second)
	return err
}

func (q *agentQuery) stopTask(ctx context.Context, taskID string) error {
	_, err := q.sendControlRequest(ctx, map[string]any{"subtype": "stop_task", "task_id": taskID}, 30*time.Second)
	return err
}

func (q *agentQuery) rewindFiles(ctx context.Context, userMessageID string) error {
	_, err := q.sendControlRequest(ctx, map[string]any{"subtype": "rewind_files", "user_message_id": userMessageID}, 30*time.Second)
	return err
}

func (q *agentQuery) getInitResult() map[string]any { return q.initResult }

// ─── Close ────────────────────────────────────────────────────────────────────

func (q *agentQuery) close() error {
	if q.closed.Swap(true) {
		return nil
	}
	// Cancel all inflight requests
	q.inflightMu.Lock()
	for _, cancel := range q.inflight {
		cancel()
	}
	q.inflightMu.Unlock()

	if q.cancel != nil {
		q.cancel()
	}
	q.wg.Wait()
	return q.tr.Close()
}

// ─── readLoop ─────────────────────────────────────────────────────────────────

func (q *agentQuery) readLoop(ctx context.Context) {
	defer func() {
		q.wg.Done()
		// Drain pending control requests with an error
		q.pendingMu.Lock()
		for id, ch := range q.pending {
			ch <- controlResult{err: fmt.Errorf("connection closed")}
			delete(q.pending, id)
		}
		q.pendingMu.Unlock()
		// Signal firstResult so waitForResultAndEndInput doesn't hang
		q.firstResultOnce.Do(func() { close(q.firstResultCh) })
		close(q.msgCh)
	}()

	for result := range q.tr.ReadMessages(ctx) {
		if q.closed.Load() {
			return
		}
		if result.Err != nil {
			select {
			case q.msgCh <- map[string]any{"type": "error", "error": result.Err.Error()}:
			case <-ctx.Done():
			}
			return
		}

		msg := result.Data
		switch msg["type"] {
		case "control_response":
			q.routeControlResponse(msg)

		case "control_request":
			q.spawnControlRequestHandler(ctx, msg)

		case "control_cancel_request":
			if id, ok := msg["request_id"].(string); ok {
				q.inflightMu.Lock()
				if cancel, ok := q.inflight[id]; ok {
					cancel()
					delete(q.inflight, id)
				}
				q.inflightMu.Unlock()
			}

		default:
			if msg["type"] == "result" {
				q.firstResultOnce.Do(func() { close(q.firstResultCh) })
			}
			select {
			case q.msgCh <- msg:
			case <-ctx.Done():
				return
			}
		}
	}
}

// ─── Control response routing ─────────────────────────────────────────────────

func (q *agentQuery) routeControlResponse(msg map[string]any) {
	resp, _ := msg["response"].(map[string]any)
	if resp == nil {
		return
	}
	id, _ := resp["request_id"].(string)
	if id == "" {
		return
	}
	q.pendingMu.Lock()
	ch, ok := q.pending[id]
	if ok {
		delete(q.pending, id)
	}
	q.pendingMu.Unlock()

	if !ok {
		return
	}
	if resp["subtype"] == "error" {
		errMsg, _ := resp["error"].(string)
		ch <- controlResult{err: fmt.Errorf("control error: %s", errMsg)}
	} else {
		data, _ := resp["response"].(map[string]any)
		ch <- controlResult{data: data}
	}
}

// ─── Incoming control request dispatch ───────────────────────────────────────

func (q *agentQuery) spawnControlRequestHandler(parentCtx context.Context, req map[string]any) {
	id, _ := req["request_id"].(string)
	ctx, cancel := context.WithCancel(parentCtx)

	// Enforce concurrency limit; if full, reject immediately so the CLI is
	// not left waiting indefinitely.
	select {
	case q.hookSem <- struct{}{}:
	default:
		cancel()
		q.sendControlResponse(parentCtx, id, nil, fmt.Errorf("too many concurrent control requests (limit %d)", maxConcurrentHooks))
		return
	}

	q.inflightMu.Lock()
	q.inflight[id] = cancel
	q.inflightMu.Unlock()

	q.wg.Add(1)
	go func() {
		defer func() {
			<-q.hookSem
			cancel()
			q.inflightMu.Lock()
			delete(q.inflight, id)
			q.inflightMu.Unlock()
			q.wg.Done()
		}()
		q.handleControlRequest(ctx, req)
	}()
}

func (q *agentQuery) handleControlRequest(ctx context.Context, req map[string]any) {
	id, _ := req["request_id"].(string)
	reqData, _ := req["request"].(map[string]any)
	if reqData == nil {
		q.sendControlResponse(ctx, id, nil, fmt.Errorf("missing request body"))
		return
	}
	subtype, _ := reqData["subtype"].(string)

	var (
		respData map[string]any
		respErr  error
	)
	switch subtype {
	case "can_use_tool":
		respData, respErr = q.handleCanUseTool(ctx, reqData)
	case "hook_callback":
		respData, respErr = q.handleHookCallback(ctx, reqData)
	case "mcp_message":
		respData, respErr = q.handleMcpMessage(ctx, reqData)
	default:
		respErr = fmt.Errorf("unsupported control subtype: %s", subtype)
	}

	select {
	case <-ctx.Done():
		return // request was cancelled
	default:
	}
	q.sendControlResponse(ctx, id, respData, respErr)
}

// ─── can_use_tool ─────────────────────────────────────────────────────────────

func (q *agentQuery) handleCanUseTool(_ context.Context, req map[string]any) (map[string]any, error) {
	if q.canUseTool == nil {
		return nil, fmt.Errorf("canUseTool callback not provided")
	}
	toolName, _ := req["tool_name"].(string)
	input, _ := req["input"].(map[string]any)
	if input == nil {
		input = map[string]any{}
	}
	toolUseID := aqStrPtr(req, "tool_use_id")
	agentID := aqStrPtr(req, "agent_id")

	suggestions := []PermissionUpdate{}
	if raw, ok := req["permission_suggestions"].([]any); ok {
		for _, s := range raw {
			if m, ok := s.(map[string]any); ok {
				suggestions = append(suggestions, permissionUpdateFromMap(m))
			}
		}
	}

	pctx := ToolPermissionContext{
		Suggestions: suggestions,
		ToolUseID:   toolUseID,
		AgentID:     agentID,
	}

	result, err := q.canUseTool(toolName, input, pctx)
	if err != nil {
		return nil, err
	}

	switch r := result.(type) {
	case PermissionResultAllow:
		resp := map[string]any{"behavior": "allow"}
		if r.UpdatedInput != nil {
			resp["updatedInput"] = r.UpdatedInput
		} else {
			resp["updatedInput"] = input
		}
		if r.UpdatedPermissions != nil {
			perms := make([]map[string]any, len(r.UpdatedPermissions))
			for i, p := range r.UpdatedPermissions {
				perms[i] = p.ToMap()
			}
			resp["updatedPermissions"] = perms
		}
		return resp, nil
	case *PermissionResultAllow:
		resp := map[string]any{"behavior": "allow"}
		if r.UpdatedInput != nil {
			resp["updatedInput"] = r.UpdatedInput
		} else {
			resp["updatedInput"] = input
		}
		if r.UpdatedPermissions != nil {
			perms := make([]map[string]any, len(r.UpdatedPermissions))
			for i, p := range r.UpdatedPermissions {
				perms[i] = p.ToMap()
			}
			resp["updatedPermissions"] = perms
		}
		return resp, nil
	case PermissionResultDeny:
		resp := map[string]any{"behavior": "deny", "message": r.Message}
		if r.Interrupt {
			resp["interrupt"] = true
		}
		return resp, nil
	case *PermissionResultDeny:
		resp := map[string]any{"behavior": "deny", "message": r.Message}
		if r.Interrupt {
			resp["interrupt"] = true
		}
		return resp, nil
	default:
		return nil, fmt.Errorf("unknown PermissionResult type: %T", result)
	}
}

// ─── hook_callback ────────────────────────────────────────────────────────────

func (q *agentQuery) handleHookCallback(_ context.Context, req map[string]any) (map[string]any, error) {
	cbID, _ := req["callback_id"].(string)
	q.hookCBsMu.RLock()
	cb, ok := q.hookCBs[cbID]
	q.hookCBsMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("hook callback not found: %s", cbID)
	}
	input, _ := req["input"].(map[string]any)
	toolUseID := aqStrPtr(req, "tool_use_id")
	hookCtx := HookContext{Signal: nil}

	output, err := cb(input, toolUseID, hookCtx)
	if err != nil {
		return nil, err
	}
	return convertHookOutput(output), nil
}

func convertHookOutput(out map[string]any) map[string]any {
	converted := make(map[string]any, len(out))
	for k, v := range out {
		switch k {
		case "async_":
			converted["async"] = v
		case "continue_":
			converted["continue"] = v
		default:
			converted[k] = v
		}
	}
	return converted
}

// ─── mcp_message ──────────────────────────────────────────────────────────────

func (q *agentQuery) handleMcpMessage(_ context.Context, req map[string]any) (map[string]any, error) {
	serverName, _ := req["server_name"].(string)
	mcpMsg, _ := req["message"].(map[string]any)
	if serverName == "" || mcpMsg == nil {
		return nil, fmt.Errorf("missing server_name or message")
	}

	server, ok := q.sdkMcpServers[serverName]
	if !ok {
		return nil, fmt.Errorf("SDK MCP server not found: %s", serverName)
	}

	resp, err := server.HandleMessage(mcpMsg)
	if err != nil {
		return nil, err
	}
	return map[string]any{"mcp_response": resp}, nil
}

// ─── sendControlRequest (SDK → CLI) ──────────────────────────────────────────

func (q *agentQuery) sendControlRequest(ctx context.Context, req map[string]any, timeout time.Duration) (map[string]any, error) {
	counter := q.reqCounter.Add(1)
	reqID := fmt.Sprintf("req_%d_%04x", counter, rand.Int31n(0xffff))

	ch := make(chan controlResult, 1)
	q.pendingMu.Lock()
	q.pending[reqID] = ch
	q.pendingMu.Unlock()

	envelope := map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request":    req,
	}
	b, err := json.Marshal(envelope)
	if err != nil {
		q.pendingMu.Lock()
		delete(q.pending, reqID)
		q.pendingMu.Unlock()
		return nil, err
	}
	if err := q.tr.Write(string(b) + "\n"); err != nil {
		q.pendingMu.Lock()
		delete(q.pending, reqID)
		q.pendingMu.Unlock()
		return nil, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case result := <-ch:
		if result.err != nil {
			return nil, result.err
		}
		return result.data, nil
	case <-timer.C:
		q.pendingMu.Lock()
		delete(q.pending, reqID)
		q.pendingMu.Unlock()
		return nil, fmt.Errorf("control request timeout: %s", req["subtype"])
	case <-ctx.Done():
		q.pendingMu.Lock()
		delete(q.pending, reqID)
		q.pendingMu.Unlock()
		return nil, ctx.Err()
	}
}

// ─── sendControlResponse (SDK → CLI, in response to CLI request) ─────────────

func (q *agentQuery) sendControlResponse(ctx context.Context, requestID string, data map[string]any, respErr error) {
	var resp map[string]any
	if respErr != nil {
		resp = map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "error",
				"request_id": requestID,
				"error":      respErr.Error(),
			},
		}
	} else {
		resp = map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "success",
				"request_id": requestID,
				"response":   data,
			},
		}
	}
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	select {
	case <-ctx.Done():
	default:
		_ = q.tr.Write(string(b) + "\n")
	}
}

// ─── helpers ──────────────────────────────────────────────────────────────────

// aqStrPtr avoids collision with the strPtr helper in client.go.
func aqStrPtr(m map[string]any, key string) *string {
	v, ok := m[key].(string)
	if !ok || v == "" {
		return nil
	}
	return &v
}

func permissionUpdateFromMap(m map[string]any) PermissionUpdate {
	pu := PermissionUpdate{Type: str(m, "type")}
	if d, ok := m["destination"].(string); ok {
		dest := PermissionUpdateDestination(d)
		pu.Destination = &dest
	}
	if rules, ok := m["rules"].([]any); ok {
		for _, r := range rules {
			if rm, ok := r.(map[string]any); ok {
				rv := PermissionRuleValue{ToolName: str(rm, "toolName")}
				if rc, ok := rm["ruleContent"].(string); ok {
					rv.RuleContent = &rc
				}
				pu.Rules = append(pu.Rules, rv)
			}
		}
	}
	if b, ok := m["behavior"].(string); ok {
		pu.Behavior = &b
	}
	if mode, ok := m["mode"].(string); ok {
		pm := PermissionMode(mode)
		pu.Mode = &pm
	}
	if dirs, ok := m["directories"].([]any); ok {
		for _, d := range dirs {
			if s, ok := d.(string); ok {
				pu.Directories = append(pu.Directories, s)
			}
		}
	}
	return pu
}
