# claude-agent-sdk-go 设计方案

## 概述

claude-agent-sdk-go 与 Claude Code CLI 之间通过**双向 JSON 消息流**（stdin/stdout）进行通信。这条通道既承载普通的对话消息，也承载一套"控制协议"（Control Protocol），使 SDK（Go 进程）能够向 CLI 发起请求，同时也允许 CLI 反向调用 SDK 中注册的回调（Hook、MCP 工具、权限检查等）。

---

## 进程模型

```
┌─────────────────────────────────────────────────────────┐
│  你的 Go 程序（SDK 调用方）                               │
│                                                         │
│   Query() / ClaudeClient                                │
│        │                                                │
│   agentQuery（readLoop goroutine）                       │
│        │                                                │
│   SubprocessCLITransport                                │
│        │  stdin / stdout                                │
└────────┼────────────────────────────────────────────────┘
         │
         │  os.Pipe（子进程 stdin/stdout）
         │
┌────────┼────────────────────────────────────────────────┐
│  claude CLI 子进程                                       │
│        │                                                │
│   JSON 行读写（每行一个消息）                              │
└─────────────────────────────────────────────────────────┘
```

SDK 通过 `os/exec` 启动 `claude` CLI 子进程，并持有其 stdin/stdout 管道。双方均按**换行分隔的 JSON 行**协议通信。

---
# 多轮对话设计方案

## 两种对话模式对比

SDK 提供两种使用方式，适用于不同场景：

| | `Query`（一次性查询） | `ClaudeClient`（多轮对话） |
|--|---------------------|--------------------------|
| CLI 进程 | 每次调用新建一个 | 整个生命周期共享一个 |
| 会话状态 | 无状态，每次独立 | 有状态，Claude 记住上下文 |
| 适用场景 | 批量处理、单次问答 | 交互式对话、上下文相关任务 |
| 资源开销 | 每次启动进程较重 | 启动一次，后续轻量 |

---

## 会话归属：进程即会话

**多轮对话中，会话的归属由 CLI 进程本身决定，而非消息中的 `session_id` 字段。**

`ClaudeClient` 从 `Connect()` 到 `Disconnect()` 始终只维持**一个 CLI 子进程**。所有 `Query()` 调用都将消息写入同一个 stdin 管道，CLI 进程在内存中维护完整的对话上下文（历史消息、当前 session UUID 等）。

```
Connect()        →  启动一个 CLI 子进程（session 在此刻创建）
                         │
Query("消息1")   →  写入 stdin ──┐
                         │       ├── 同一个进程，同一个 session
Query("消息2")   →  写入 stdin ──┘   Claude 在回答消息2时记得消息1的内容
                         │
Disconnect()     →  终止进程
```

---

## `session_id` 字段的真实含义

每条用户消息在写入 stdin 时都携带一个 `session_id` 字段：

```json
{
  "type": "user",
  "message": {"role": "user", "content": "消息内容"},
  "parent_tool_use_id": null,
  "session_id": "default"
}
```

这个字段**当前对 CLI 没有实际路由作用**，CLI 始终将消息归属到当前进程持有的唯一会话。它是协议中预留的槽位，为将来"单个 CLI 进程内托管多个并发会话"的场景设计。

Python SDK 中也是相同处理：`connect()` 发初始消息时传 `"default"`，`query()` 方法默认参数也是 `session_id="default"`；`process_query`（一次性模式）传的是 `""`。两者对 CLI 效果一致，CLI 对这两个值的处理相同。

---

## 多轮对话的完整生命周期

```
ClaudeClient.Connect(ctx)
    │
    ├─ 启动 CLI 子进程（SubprocessCLITransport）
    ├─ 建立 stdin/stdout 管道
    ├─ agentQuery.start()  →  启动 readLoop goroutine
    └─ agentQuery.initialize()  →  发送握手请求，等待 CLI 就绪
              │
              │  此后 CLI 进程持续运行，等待消息
              │
    ┌─────────┴──────────────────────────────────────────┐
    │  第一轮                                              │
    │                                                     │
    │  client.Query(ctx, "我叫 Alice")                    │
    │      └─ 写入 stdin: {"type":"user","content":"..."}  │
    │                                                     │
    │  for result := range client.ReceiveResponse(ctx)   │
    │      └─ 读取消息直到收到 ResultMessage，channel 关闭  │
    └─────────────────────────────────────────────────────┘
              │
    ┌─────────┴──────────────────────────────────────────┐
    │  第二轮（复用同一进程，Claude 记得 "Alice"）           │
    │                                                     │
    │  client.Query(ctx, "我叫什么名字？")                 │
    │      └─ 写入 stdin: {"type":"user","content":"..."}  │
    │                                                     │
    │  for result := range client.ReceiveResponse(ctx)   │
    │      └─ Claude 回答："你叫 Alice"                    │
    └─────────────────────────────────────────────────────┘
              │
    client.Disconnect()
        └─ 关闭管道，终止子进程
```

---

## ReceiveResponse 与 ReceiveMessages 的区别

`ClaudeClient` 提供两个接收方法，适用于不同的使用模式：

**`ReceiveResponse(ctx)`** — 收到一轮回复后自动停止

```
收到 AssistantMessage  → 转发
收到 AssistantMessage  → 转发
收到 ResultMessage     → 转发，然后关闭 channel ← 停在这里
```

适合"发一条消息，等一轮回复"的交互模式。每轮对话调用一次，循环读完就可以发下一条消息。

**`ReceiveMessages(ctx)`** — 持续接收直到连接断开

```
收到 AssistantMessage  → 转发
收到 ResultMessage     → 转发（不停止）
收到 AssistantMessage  → 转发（第二轮）
收到 ResultMessage     → 转发（不停止）
...
连接关闭               → channel 关闭
```

适合需要在后台持续监听所有消息的场景，例如同时处理多轮对话事件或后台任务通知。

---

## stdin 关闭时机

`Query`（一次性模式）在收到第一个 `ResultMessage` 后调用 `EndInput()` 关闭 stdin，通知 CLI 不再有新消息：

```go
// claude.go — 一次性模式
go q.waitForResultAndEndInput(ctx)  // 等 result 到达后关 stdin
```

`ClaudeClient`（多轮模式）**永远不主动关闭 stdin**，stdin 保持打开直到 `Disconnect()` 被调用，这样才能持续写入新消息。两种模式的差异由 `agentQuery` 的使用方式决定，而非 `agentQuery` 本身。

---

## 跨进程续接会话（Resume）

`ClaudeClient` 的多轮对话上下文存活在进程内存中。进程结束后，可通过 `Resume` 选项在新进程中续接：

```go
// 第一次运行，保存 session ID
var savedSessionID string
for result := range claude.Query(ctx, "帮我分析这段代码", nil) {
    if rm, ok := result.Message.(*claude.ResultMessage); ok {
        savedSessionID = rm.SessionID
    }
}

// 下次运行，续接上次对话
opts := claude.DefaultAgentOptions()
opts.Resume = claude.Ptr(savedSessionID)
for result := range claude.Query(ctx, "继续刚才的分析", opts) {
    // Claude 记得上次的对话内容
}
```

`Resume` 本质上是告诉 CLI 在启动时加载指定的 `.jsonl` 文件作为初始历史，而非通过 `session_id` 消息字段实现续接。

---

## 相关源码位置（多轮对话部分）

| 文件 | 内容 |
|------|------|
| `client.go` | `ClaudeClient`：多轮对话客户端，`ReceiveResponse` / `ReceiveMessages` 实现 |
| `claude.go` | `Query`：一次性查询，`waitForResultAndEndInput` 关闭 stdin |
| `agent_query.go` | `agentQuery`：消息读写核心，`readLoop` 持续消费 stdout |
| `examples/multi_turn/main.go` | 交互式 REPL 示例 |


---

## 消息分类

### 1. 普通消息（CLI → SDK，单向）

这类消息是 Claude 对话内容，直接转发给调用方：

```json
{"type": "assistant", "message": {"content": [{"type": "text", "text": "..."}]}}
{"type": "result", "subtype": "success", "num_turns": 2, "total_cost_usd": 0.0042}
{"type": "system", "subtype": "init", "data": {"slash_commands": ["commit", "review-pr"]}}
```

### 2. 控制消息（双向）

控制消息用于 SDK 与 CLI 之间的 RPC 调用，分为两个方向：

**SDK → CLI（SDK 主动请求）**

```json
{
  "type": "control_request",
  "request_id": "req_1_abcd",
  "request": {
    "subtype": "initialize",
    "hooks": { ... },
    "agents": { ... }
  }
}
```

**CLI → SDK（CLI 回调 SDK）**

```json
{
  "type": "control_request",
  "request_id": "cli_42",
  "request": {
    "subtype": "hook_callback",
    "callback_id": "hook_0",
    "input": {"tool_name": "Bash", "tool_input": {"command": "ls"}}
  }
}
```

**响应（任意方向，谁发请求谁等响应）**

```json
{
  "type": "control_response",
  "response": {
    "subtype": "success",
    "request_id": "cli_42",
    "response": {"decision": "approve"}
  }
}
```

---

## 控制协议的 subtype 列表

### SDK 主动发起（SDK → CLI）

| subtype | 说明 |
|---------|------|
| `initialize` | 握手：注册 hooks、agents，获取 slash_commands 等初始化信息 |
| `interrupt` | 中断当前 agent turn |
| `set_permission_mode` | 运行时切换权限模式 |
| `set_model` | 运行时切换模型 |
| `mcp_status` | 查询所有 MCP server 的连接状态 |
| `get_context_usage` | 查询当前 context window 用量 |
| `mcp_reconnect` | 重连某个失败的 MCP server |
| `mcp_toggle` | 启用/禁用某个 MCP server |
| `stop_task` | 停止后台任务 |
| `rewind_files` | 回滚到指定 user message 时的文件状态 |

### CLI 主动发起（CLI → SDK，反向 RPC）

| subtype | 触发时机 | SDK 处理函数 |
|---------|---------|-------------|
| `can_use_tool` | Claude 即将调用某个工具，需要权限确认 | `handleCanUseTool` → 调用 `CanUseTool` 回调 |
| `hook_callback` | Hook 事件触发（PreToolUse / PostToolUse 等） | `handleHookCallback` → 调用注册的 `HookCallback` |
| `mcp_message` | Claude 调用了 in-process MCP 工具 | `handleMcpMessage` → 调用 `SdkMcpServer.HandleMessage` |

---

## 关键流程

### 初始化握手

```
SDK                                          CLI
 │                                            │
 │──control_request{subtype:"initialize",    │
 │    hooks:{...}, agents:{...}}  ──────────►│
 │                                            │  CLI 注册所有 hooks 和 agents
 │◄─control_response{subtype:"success",      │
 │    response:{slash_commands:[...]}}────────│
 │                                            │
```

初始化时 SDK 将每个 `HookCallback` 函数分配一个 `callback_id`（如 `hook_0`、`hook_1`）存入内部表，并把 `callback_id` 列表发给 CLI。CLI 后续触发 hook 时只需带上 `callback_id`，无需知道 Go 函数的任何信息。

### Hook 回调（CLI 反向调用 Go 函数）

```
CLI（子进程）                                    SDK（Go 进程）
     │                                               │
     │  1. 即将执行 Bash tool                         │
     │                                               │
     │──control_request{                            │
     │    request_id: "cli_42",                     │
     │    request:{                                 │
     │      subtype: "hook_callback",               │
     │      callback_id: "hook_0",      ───────────►│ 2. readLoop 收到
     │      input:{tool_name:"Bash",               │    spawnControlRequestHandler()
     │             tool_input:{command:"ls"}}}}     │    → goroutine 执行
     │                                               │    → handleHookCallback()
     │                                               │    → hookCBs["hook_0"](input)
     │                                               │    ← Go 函数返回
     │                                               │      {"decision":"approve"}
     │◄─control_response{                           │
     │    response:{                                │
     │      subtype: "success",         ────────────│ 3. SDK 写回 stdout
     │      request_id: "cli_42",                  │
     │      response:{"decision":"approve"}}}       │
     │                                               │
     │  4. 收到 approve，继续执行 Bash                │
```

### In-process MCP 工具调用

```
CLI                                              SDK
 │                                                │
 │  Claude 决定调用 calculator.add                │
 │                                                │
 │──control_request{                             │
 │    request:{                                  │
 │      subtype: "mcp_message",                  │
 │      server_name: "calculator",               │
 │      message:{                                │
 │        method: "tools/call",      ───────────►│ handleMcpMessage()
 │        params:{                   ───────────►│ → sdkMcpServers["calculator"]
 │          name: "add",                         │ → server.HandleMessage()
 │          arguments:{a:1, b:2}}}}}             │ → handleCallTool()
 │                                               │ → tool.Handler({a:1, b:2})
 │                                               │ ← Go 函数返回 result
 │◄─control_response{                           │
 │    response:{mcp_response:{                  │
 │      jsonrpc: "2.0",              ────────────│ 写回 JSONRPC 响应
 │      result:{content:[{                      │
 │        type:"text", text:"3"}]}}}}           │
 │                                               │
 │  Claude 收到工具结果，继续回答                  │
```

### CanUseTool 权限检查

```
CLI                                              SDK
 │                                                │
 │──control_request{                             │
 │    request:{                                  │
 │      subtype: "can_use_tool",                 │
 │      tool_name: "Bash",           ───────────►│ handleCanUseTool()
 │      input: {command:"rm -rf /"},             │ → canUseTool("Bash", input, ctx)
 │      tool_use_id: "tu_abc"}}                  │ ← PermissionResultDeny{...}
 │                                               │
 │◄─control_response{                           │
 │    response:{behavior:"deny",     ────────────│
 │              message:"rm not allowed"}}       │
```

---

## 并发模型

```
┌─────────────────────────────────────────────────────────┐
│ readLoop（单 goroutine）                                  │
│                                                         │
│  for msg := range tr.ReadMessages(ctx) {               │
│      switch msg["type"] {                              │
│      case "control_response":                          │
│          routeControlResponse()   // 唤醒等待的 channel │
│      case "control_request":                           │
│          spawnControlRequestHandler()  // 新 goroutine  │
│      default:                                          │
│          msgCh <- msg             // 转发给调用方        │
│      }                                                  │
│  }                                                      │
└─────────────────────────────────────────────────────────┘
         │                    │
         ▼                    ▼
  pending map              goroutine pool
  request_id → chan         每个 CLI control_request
                            独立 goroutine 处理，
                            结果写回 stdout
```

关键设计点：
- **readLoop 不阻塞**：收到 CLI 的 control_request 后立即 `go spawnControlRequestHandler()`，保证 readLoop 持续消费 stdout，不造成管道堵塞
- **pending map**：SDK 主动发的 control_request 通过 `request_id → channel` 挂起等待，响应到来时 `routeControlResponse` 找到对应 channel 发送结果
- **取消支持**：CLI 可发 `control_cancel_request` 取消正在执行的 hook/MCP goroutine；SDK 通过 `inflight` map 持有每个请求的 `context.CancelFunc`

---

## 为什么不需要额外端口或进程

| 方案 | 需要什么 |
|------|---------|
| 传统外部 MCP server | 独立子进程 + HTTP/SSE 端口 或 stdio 子进程 |
| 传统外部 Hook server | 独立 HTTP 服务器，CLI 配置 URL |
| **SDK in-process（本方案）** | **只需复用已有的 stdin/stdout 管道** |

CLI 把需要回调 SDK 的请求（hook 触发、MCP 工具调用、权限检查）封装成 `control_request` 写入 stdout，SDK 的 `readLoop` 在同一条管道上读到后在 **Go 进程内部**直接调用对应函数，再把结果写回 stdin。

整个机制本质是**反向 RPC over stdin/stdout**：Go 代码里的函数从未被 CLI "直接调用"，而是 SDK 进程持续监听 CLI 发来的请求，在自己的进程内执行函数后序列化结果返回。

---

## 相关源码位置（控制协议部分）

| 文件 | 内容 |
|------|------|
| `agent_query.go` | 控制协议核心：readLoop、控制请求收发、hook/MCP/canUseTool 分发 |
| `subprocess.go` | SubprocessCLITransport：启动 CLI 子进程，管理 stdin/stdout 管道 |
| `mcp.go` | SdkMcpServer：in-process MCP server，处理 JSONRPC 消息 |
| `claude.go` | Query 入口，初始化 agentQuery，写入用户消息 |
| `client.go` | ClaudeClient：多轮对话，复用同一个 agentQuery |
| `internal/transport/transport.go` | Transport 接口定义（Connect/Write/ReadMessages/EndInput/Close） |

---

# Session 管理设计方案

## 概述

Session 管理模块（`internal/sessions`）直接读写 Claude Code CLI 在本地磁盘上产生的会话文件，**不依赖 CLI 进程**，全部为纯磁盘操作。这使得查询、分析、修改历史会话无需启动 CLI 子进程。

---

## 存储结构

Claude Code CLI 把会话存储在：

```
~/.claude/
  projects/
    <sanitized-project-path>/       ← 每个项目目录对应一个子目录
      <session-uuid>.jsonl          ← 每个会话一个 JSONL 文件
      <session-uuid>.jsonl
      ...
```

**项目目录名称规则**（必须与 CLI 完全一致，否则找不到文件）：

1. 对项目路径做字符替换：所有非字母数字字符 → `-`
2. 若结果超过 200 字符：截断到 200 位，追加 `-<hash>`
3. hash 算法：32 位 JS 风格 djb2 变体，结果转 base36

```go
// simpleHash 必须与 CLI 的 JS 实现完全一致，使用 int32 算术保证溢出行为相同
func simpleHash(s string) string {
    var h int32
    for _, ch := range s {
        h = h<<5 - h + int32(ch)
    }
    // 转 base36 ...
}
```

**路径规范化**：在 macOS 上 `/tmp` 是 `/private/tmp` 的软链接。读取会话前必须用 `filepath.EvalSymlinks` 解析真实路径，否则计算出的目录名与 CLI 写入时不一致，导致找不到文件。

```go
func canonicalizePath(d string) string {
    resolved, _ := filepath.EvalSymlinks(d)
    return norm.NFC.String(resolved)
}
```

`CLAUDE_CONFIG_DIR` 环境变量可覆盖默认的 `~/.claude` 路径，测试时用来隔离临时目录。

---

## JSONL 文件格式

每个 `.jsonl` 文件是对话的完整记录，每行一条 JSON 消息：

```jsonl
{"type":"user","uuid":"aaa-...","session_id":"aaa-...","parentUuid":null,"message":{"role":"user","content":"帮我分析这段代码"},"timestamp":"2024-04-01T10:00:00Z"}
{"type":"assistant","uuid":"bbb-...","session_id":"aaa-...","parentUuid":"aaa-...","message":{"content":[{"type":"text","text":"好的，..."}]}}
{"type":"user","uuid":"ccc-...","parentUuid":"bbb-...","message":{"role":"user","content":"再详细说说"}}
{"type":"result","uuid":"","session_id":"aaa-...","num_turns":2}
{"type":"tag","tag":"release-prep","timestamp":"2024-04-01T10:05:00Z"}
```

消息通过 `parentUuid` 字段构成链表，不是简单的数组。分叉（Fork）、侧链（sidechain）都通过这个结构表达。

---

## 读取性能优化：Lite Read

完整解析一个大 JSONL 文件代价较高（列表场景要扫描数百个文件）。`readSessionLite` 只读文件的**头部 64KB + 尾部 64KB**：

- **头部**：含第一条 user 消息（用于提取 `firstPrompt`）、会话元数据（`cwd`、`gitBranch`）
- **尾部**：含最新的 `customTitle`/`aiTitle`/`summary`、最后的 `gitBranch`、tag

绝大多数会话文件小于 64KB，此时头尾相同，一次读取完成。超大文件（长对话）只需两次 `ReadAt`，避免全量读入内存。

```go
func readSessionLite(path string) (*liteFile, bool) {
    // 读 head（前 64KB）
    // 若 size > 64KB，再 ReadAt 读 tail（后 64KB）
    // 返回 head + tail 供字段提取使用
}
```

字段提取**不做完整 JSON 解析**，用字符串扫描 `"key":"value"` 模式直接提取，进一步提升速度：

```go
func extractJSONStringField(text, key string) string {
    // 找 `"key":"` 或 `"key": "` 的位置
    // 从引号后扫描到结束引号，处理转义
}
```

---

## 会话链重建

`GetSessionMessages` 需要把 JSONL 中无序的消息还原成正确的对话顺序：

```
消息集合（无序）：
  uuid=A  parentUuid=nil   type=user
  uuid=B  parentUuid=A     type=assistant
  uuid=C  parentUuid=B     type=user      ← 主链
  uuid=D  parentUuid=B     type=user      ← 分叉（用户重新提问）
  uuid=E  parentUuid=D     type=assistant

构建步骤：
1. 找"叶子节点"：没有子节点指向自己的消息
2. 过滤掉 isSidechain=true、isMeta=true、有 teamName 的节点
3. 在主链叶子中选 index 最大的（最新的对话分支）
4. 从叶子沿 parentUuid 向上回溯，得到完整链
5. 反转，得到时间顺序
```

这与 Git 的分支模型完全一致：同一个父节点可以有多个子节点（用户多次重新提问），SDK 选取最新的那条分支作为"主线"。

---

## 写操作实现

### RenameSession / TagSession

使用 `O_APPEND` 追加写，不修改原有内容：

```go
// 追加一行 rename 记录
{"type":"title","title":"My custom title","timestamp":"..."}

// 追加一行 tag 记录
{"type":"tag","tag":"release-prep","timestamp":"..."}
```

读取时用 `extractLastJSONStringField` 取最后一次出现的值，所以多次重命名/打 tag 都有效，最后一条生效。

### DeleteSession

直接删除 `.jsonl` 文件：

```go
func DeleteSession(projectPath, sessionID string) error {
    // 验证 UUID 格式，防止路径注入
    // os.Remove(filepath.Join(projectDir, sessionID+".jsonl"))
}

```

### ForkSession

Fork 是最复杂的写操作，分四步：

```
步骤 1：读取原始 JSONL 全文

步骤 2：为每条消息的 uuid 生成新 UUID，建立映射表
        oldUUID → newUUID

步骤 3：生成新 session ID（crypto/rand UUID v4）

步骤 4：重写每条消息
        - uuid        → 映射表中的新 UUID
        - session_id  → 新 session ID
        - parentUuid  → 映射表中的新 UUID（保持链结构）
        - 跳过 type=progress 的中间节点（工具执行日志，无需保留）

步骤 5：写入新文件 <newSessionID>.jsonl（同一项目目录下）
```

UUID 生成使用标准库 `crypto/rand`，无需外部依赖：

```go
func newUUID() string {
    var b [16]byte
    rand.Read(b[:])
    b[6] = (b[6] & 0x0f) | 0x40  // version 4
    b[8] = (b[8] & 0x3f) | 0x80  // variant RFC4122
    return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", ...)
}
```

Fork 后两个会话共享相同的历史上下文，后续对话完全独立，原始会话不受任何影响。

---

## 功能与典型场景

| 功能 | 实现方式 | 典型场景 |
|------|---------|---------|
| `ListSessions` | Lite Read + 字符串扫描，按 mtime 排序 | 历史记录 UI、查找最近会话 |
| `GetSessionInfo` | 同上，针对单个会话 | 展示会话摘要、元数据 |
| `GetSessionMessages` | 全量读取 + 链重建 | 展示完整对话、导出日志 |
| `RenameSession` | O_APPEND 追加 title 行 | 给重要对话打上有意义的名称 |
| `TagSession` | O_APPEND 追加 tag 行 | 分类标记（bugfix / feature / reviewed） |
| `DeleteSession` | os.Remove | 清理测试会话、隐私数据 |
| `ForkSession` | 全量读取 + UUID 重映射 + 写新文件 | 探索不同方案、保存检查点、并行测试 |
| `Resume` (AgentOptions) | 传 session_id 给 CLI | 跨进程续接同一个对话 |

**Fork 与版本控制的类比：**

| Git 概念 | Session 对应功能 |
|---------|----------------|
| `git log` | `ListSessions` |
| `git show` | `GetSessionMessages` |
| `git tag` | `TagSession` / `RenameSession` |
| `git branch` / `git checkout -b` | `ForkSession` |
| `git checkout <branch>` | `Resume` (AgentOptions) |
| `git rm` | `DeleteSession` |

---

## 相关源码位置（Session 管理部分）

| 文件 | 内容 |
|------|------|
| `internal/sessions/sessions.go` | 读取逻辑：Lite Read、字段提取、链重建、列表/查询公共 API |
| `internal/sessions/mutations.go` | 写操作：RenameSession、TagSession、DeleteSession、ForkSession |
