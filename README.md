# claude-agent-sdk-go

Go SDK for the [Claude Code](https://claude.ai/code) agent. Wraps the `claude` CLI so you can drive Claude programmatically from your Go application.

本项目基于 [claude-agent-sdk-python](https://github.com/anthropics/claude-code-sdk-python) 的设计思路移植至 Go 语言，保持相同的进程模型与通信协议，并针对 Go 的并发模型做了适配。

## Requirements

- Go 1.21+
- [Claude Code CLI](https://claude.ai/code) 已安装并完成认证（`claude --version`）

## Installation

```bash
go get github.com/lishuo0/claude-agent-sdk-go
```

---

## 进程模型

SDK 通过 `os/exec` 启动 `claude` CLI 子进程，并持有其 stdin/stdout 管道。双方按**换行分隔的 JSON 行**协议通信，这条通道同时承载两类消息：

- **普通消息**：Claude 的对话输出（assistant、result、system 等），单向从 CLI 流向 SDK
- **控制消息**：SDK 与 CLI 之间的双向 RPC，用于注册 hooks、MCP 工具回调、权限检查等

```
┌──────────────────────────────────┐
│  你的 Go 程序                     │
│                                  │
│   Query() / ClaudeClient         │
│        │                         │
│   agentQuery（readLoop goroutine）│
│        │                         │
│   SubprocessCLITransport         │
│        │  stdin / stdout         │
└────────┼─────────────────────────┘
         │  os.Pipe（子进程 stdin/stdout）
┌────────┼─────────────────────────┐
│  claude CLI 子进程                │
└─────────────────────────────────┘
```

`readLoop` 在单独的 goroutine 中持续消费 stdout：控制响应直接路由给等待的 channel，控制请求（CLI 反向调用 SDK）派生新 goroutine 处理，普通消息转发给调用方。这保证了管道永远不会因为 SDK 阻塞而堵死。

完整的控制协议设计请参考 [docs/claude-agent-sdk-go 设计方案.md](docs/claude-agent-sdk-go%20设计方案.md)。

---

## 单次对话与多轮对话

SDK 提供两种使用方式，适用于不同场景：

|  | `Query`（单次查询） | `ClaudeClient`（多轮对话） |
|--|-------------------|--------------------------|
| CLI 进程 | 每次调用新建一个 | 整个生命周期共享一个 |
| 会话状态 | 无状态，每次独立 | 有状态，Claude 记住上下文 |
| 适用场景 | 批量处理、单次问答 | 交互式对话、上下文相关任务 |
| 资源开销 | 每次启动进程较重 | 启动一次，后续轻量 |

### 单次查询：`Query`

每次调用都启动一个新的 CLI 子进程，收到 `ResultMessage` 后自动关闭。

```go
for result := range claude.Query(ctx, "What is 2+2?", nil) {
    if result.Err != nil { /* handle */ }
    switch msg := result.Message.(type) {
    case *claude.AssistantMessage:
        for _, block := range msg.Content {
            if tb, ok := block.(claude.TextBlock); ok {
                fmt.Print(tb.Text)
            }
        }
    case *claude.ResultMessage:
        fmt.Printf("\ncost=$%.4f\n", *msg.TotalCostUSD)
    }
}
```

### 多轮对话：`ClaudeClient`

`ClaudeClient` 在 `Connect()` 到 `Disconnect()` 期间只维持**一个 CLI 子进程**，所有 `Query()` 调用都写入同一个 stdin 管道，CLI 在内存中保持完整的对话上下文。

```go
client := claude.NewClient(nil)
client.Connect(ctx)
defer client.Disconnect()

// 第一轮
client.Query(ctx, "My name is Alice.")
for result := range client.ReceiveResponse(ctx) { /* ... */ }

// 第二轮 — Claude 记得 "Alice"
client.Query(ctx, "What is my name?")
for result := range client.ReceiveResponse(ctx) { /* ... */ }
```

`ClaudeClient` 提供两个接收方法：

- **`ReceiveResponse(ctx)`**：收到一轮 `ResultMessage` 后 channel 自动关闭，适合"发一条、等一回"的交互模式
- **`ReceiveMessages(ctx)`**：持续接收直到连接断开，适合需要监听多轮事件或后台任务通知的场景

### 跨进程续接（Resume）

进程结束后，可通过 `Resume` 选项在新进程中续接历史对话：

```go
// 保存 session ID
opts := claude.DefaultAgentOptions()
opts.Resume = claude.Ptr(savedSessionID)
for result := range claude.Query(ctx, "继续刚才的分析", opts) { /* ... */ }
```

---

## 示例速览

所有示例均位于 [examples/](examples/) 目录，每个示例都是独立可运行的 `main` 包。

### quick_start — 最简单的一次性查询

演示 `Query` 的最基础用法：向 Claude 提一个问题，打印回答和费用统计。

```bash
go run ./examples/quick_start
```

代码详情参考 [examples/quick_start/main.go](examples/quick_start/main.go)。

---

### multi_turn — 交互式多轮对话

演示 `ClaudeClient` 的多轮对话能力：实现一个命令行 REPL，每次输入都在同一 CLI 进程（同一 session）内继续，Claude 能记住之前的对话内容。

```bash
go run ./examples/multi_turn
```

代码详情参考 [examples/multi_turn/main.go](examples/multi_turn/main.go)。

---

### tool_permission — 工具权限控制

演示 `CanUseTool` 回调：在 Claude 执行每个工具调用之前拦截，根据自定义逻辑决定允许或拒绝。示例中拒绝所有包含 `rm`、`mv` 等写操作的 Bash 命令，只允许只读操作。

```bash
go run ./examples/tool_permission
```

代码详情参考 [examples/tool_permission/main.go](examples/tool_permission/main.go)。

---

### hooks — Hook 事件拦截

演示 SDK Hook 机制：通过 `PreToolUse`、`PostToolUse`、`PostToolUseFailure` 三类事件拦截工具调用的前后，使用类型化的 `ParsePreToolUseInput` 等辅助函数访问结构化字段（工具名、命令内容、session ID 等），无需手动做类型断言。

```bash
go run ./examples/hooks
```

代码详情参考 [examples/hooks/main.go](examples/hooks/main.go)。

---

### typed_hooks — 全事件类型 Hook

演示所有支持的 Hook 事件类型及其对应的类型化 `ParseXxxInput` 辅助函数，涵盖 `PreToolUse`、`PostToolUse`、`PostToolUseFailure`、`UserPromptSubmit`、`Stop` 五种事件。

```bash
go run ./examples/typed_hooks
```

代码详情参考 [examples/typed_hooks/main.go](examples/typed_hooks/main.go)。

---

### hooks_settings — 基于 settings.json 的外部 Hook

演示另一种 Hook 方式：通过 `settings.json` 配置文件将 hook 逻辑写成独立的 shell 脚本，由 CLI 直接 fork 执行，无需 SDK 介入。与 SDK HookCallback 相比，适合 hook 逻辑不依赖 Go 进程状态的简单场景（如日志记录、命令审计）。

```bash
go run ./examples/hooks_settings
```

代码详情参考 [examples/hooks_settings/main.go](examples/hooks_settings/main.go)。

---

### mcp_calculator — In-process MCP 工具

演示如何在 Go 进程内注册 MCP 工具，无需启动外部子进程或 HTTP 服务器。通过 `CreateSdkMcpServer` 创建一个内嵌计算器工具，CLI 调用该工具时通过 stdin/stdout 控制协议回调 Go 函数执行，结果返回给 Claude。

```bash
go run ./examples/mcp_calculator
```

代码详情参考 [examples/mcp_calculator/main.go](examples/mcp_calculator/main.go)。

---

### mcp_remote — 远程 MCP 服务器

演示连接三种远程/外部 MCP 服务器的方式：

- **SSE**（Server-Sent Events）：传统远程 MCP 服务器
- **HTTP**（Streamable HTTP）：现代远程 MCP 服务器（MCP spec 2025-03-26）
- **stdio**：本地子进程 MCP 服务器（如 `npx` 包）

```bash
go run ./examples/mcp_remote stdio   # 本地 stdio 子进程（不需要远程服务器）
go run ./examples/mcp_remote sse     # 需要配置远程服务器地址
go run ./examples/mcp_remote http    # 需要配置远程服务器地址
```

代码详情参考 [examples/mcp_remote/main.go](examples/mcp_remote/main.go)。

---

### session_management — 会话管理

演示会话生命周期的完整操作流程：创建会话、列举历史会话、查看会话详情和消息、打标签、重命名、分叉（fork）和删除。会话管理直接读写磁盘上的 JSONL 文件，**不需要启动 CLI 子进程**。

```bash
go run ./examples/session_management
```

代码详情参考 [examples/session_management/main.go](examples/session_management/main.go)。

---

### advanced_config — 高级配置

演示 `AgentOptions` 的三类高级配置：

- **SystemPrompt**：三种形式——plain string 替换整个系统提示、`SystemPromptPreset` 使用内置预设并附加内容、`SystemPromptFile` 从文件加载
- **PermissionMode**：plan（仅规划不执行）、acceptEdits（自动接受文件编辑）、bypassPermissions（完全跳过权限）
- **Tools**：显式工具白名单、`ToolsPreset{Preset:"none"}` 禁用所有工具、`DisallowedTools` 按名称排除

```bash
go run ./examples/advanced_config system-prompt
go run ./examples/advanced_config permission
go run ./examples/advanced_config tools
```

代码详情参考 [examples/advanced_config/main.go](examples/advanced_config/main.go)。

---

### context_limits — 上下文窗口监控与中断

演示两个运行时监控 API：

- **`GetContextUsage`**：在每轮对话后查询当前 token 用量，按类别（system prompt、tools、messages 等）分解，可用于实现进度条或超阈值警告
- **`Interrupt`**：在任务执行过程中发送中断信号，模拟用户按 Ctrl-C 或预算守卫触发的强制停止

```bash
go run ./examples/context_limits         # GetContextUsage
go run ./examples/context_limits interrupt  # Interrupt
```

代码详情参考 [examples/context_limits/main.go](examples/context_limits/main.go)。

---

### sub_agent — 子 Agent

演示如何通过 `AgentOptions.Agents` 定义具名子 Agent，主 Agent 可以通过内置 Agent 工具派发子任务。每个子 Agent 拥有独立的系统提示、工具白名单、turn 预算和可选的模型覆盖。提供三个子示例：

- **basic**：两个工具限制不同的子 Agent（代码审查、文档写作）
- **model**：不同子 Agent 使用不同模型（Haiku 处理机械任务、默认模型处理高复杂度任务）
- **skill**：子 Agent 调用 slash-command skill

```bash
go run ./examples/sub_agent           # basic
go run ./examples/sub_agent model
go run ./examples/sub_agent skill
```

代码详情参考 [examples/sub_agent/main.go](examples/sub_agent/main.go)。

---

### skills — Slash-command 技能加载

演示两种将自定义 skill（`.md` 文件）提供给 Agent 的方式：

- **SettingSources**：从项目的 `.claude/commands/` 目录加载，通过 `opts.SettingSources` 开启
- **Plugin 目录**：将 skill 打包进独立的 plugin 目录随应用一起分发，通过 `opts.Plugins` 加载，不需要修改用户的 `~/.claude/` 配置

```bash
go run ./examples/skills                # SettingSources
go run ./examples/skills plugin         # Plugin 目录
```

代码详情参考 [examples/skills/main.go](examples/skills/main.go)。

---

### sandbox — Bash 沙箱

演示 `SandboxSettings` 的三种配置模式，在 OS 层面限制 Bash 工具的执行范围（独立于 PermissionMode，提供更硬的安全边界）：

- **basic**：启用沙箱，限制文件系统和网络访问
- **network**：允许本地端口绑定，屏蔽出站互联网连接
- **exclusions**：指定信任命令（如 `git`、`go build`）绕过沙箱直接在宿主机执行

```bash
go run ./examples/sandbox              # basic
go run ./examples/sandbox network
go run ./examples/sandbox exclusions
```

代码详情参考 [examples/sandbox/main.go](examples/sandbox/main.go)。

---

## Session Management API

会话管理模块直接读写 Claude Code 在本地磁盘上生成的 JSONL 文件，无需 CLI 进程参与：

```go
cwd := "/path/to/project"
limit := 10

list, _  := claude.ListSessions(&cwd, &limit, 0, false)
info, _  := claude.GetSessionInfo(sessionID, &cwd)
msgs, _  := claude.GetSessionMessages(sessionID, &cwd, nil, 0)

claude.RenameSession(&cwd, sessionID, "My custom title")
claude.TagSession(&cwd, sessionID, "release-prep")

forked, _ := claude.ForkSession(&cwd, sessionID, "", "Forked session")
claude.DeleteSession(&cwd, forked.SessionID)
```

---

## Error Types

| 类型 | 说明 |
|------|------|
| `*CLINotFoundError` | `claude` 二进制未在 `$PATH` 中找到 |
| `*CLIConnectionError` | 连接失败或在未连接状态下调用 |
| `*ProcessError` | CLI 子进程以非零退出码退出，含 `ExitCode` 字段 |
| `*CLIJSONDecodeError` | 无法解析来自 CLI 的消息 |

---

## Environment Variables

| 变量 | 说明 |
|------|------|
| `ANTHROPIC_API_KEY` | API Key（CLI 必需） |
| `CLAUDE_CONFIG_DIR` | 覆盖默认的 `~/.claude` 配置目录 |
| `CLAUDE_AGENT_SDK_SKIP_VERSION_CHECK` | 设置任意值跳过 CLI 版本检查 |
