# Claude Agent SDK：Python vs Go 深度对比分析

> 基于 claude-agent-sdk-python 与 claude-agent-sdk-go 源码对比，梳理 Go SDK 的差距与优化方向。

---

## 一、总体差距概览

| 维度 | Python SDK | Go SDK | 差距等级 |
|------|-----------|--------|---------|
| API 入口 | `query()` + `ClaudeSDKClient` | `Query()` + `ClaudeClient` | 对等 |
| Hook 类型安全 | 强类型 TypedDict 输入/输出 | `map[string]any` 裸字典 | **高** |
| `HookCallback` 异步支持 | `async def` 原生协程 | 同步函数（无 goroutine 控制） | **中** |
| `AgentOptions` 字段 | 40 个字段，全部有默认值 | 40 个字段，基本对等 | 低 |
| `AgentDefinition.effort` | `"low"/"medium"/"high"/"max"` 枚举 | `*string`（无枚举常量） | **中** |
| `SdkBeta` 类型 | `Literal["context-1m-2025-08-07"]` 枚举 | `[]string`（无具名常量） | **中** |
| `ToolsPreset` | `{"type":"preset","preset":"claude_code"}` 强类型 | `any`（文档缺失） | **中** |
| Session `tag_session` | ✅ 支持 | ❌ 缺失 | **高** |
| Session `delete_session` | ✅ 支持 | ❌ 缺失 | **高** |
| 上下文管理 | `async with ClaudeSDKClient()` | 无 `defer`-friendly 封装 | **中** |
| Rate limit `RateLimitType` | 枚举 `five_hour/seven_day/…` | `string`（无枚举） | **低** |
| `AssistantMessageError` | 独立类型 | 内联 `Error string` 字段 | **低** |
| `RateLimitInfo.raw` | 保留原始字段用于向前兼容 | 无 `Raw` 字段 | **低** |
| `max_thinking_tokens` (deprecated) | 保留并标注废弃 | 无此兼容字段 | **低** |
| 控制协议类型 | `SDKControlRequest` TypedDict 完整建模 | 内部 `map[string]any` | **中** |

---

## 二、缺失功能（Python 有，Go 无）

### 2.1 Session 操作不完整

Python SDK 导出 6 个 session 函数，Go SDK 只有 3 个：

| 函数 | Python | Go |
|------|-------|----|
| `ListSessions` | ✅ | ✅ |
| `GetSessionInfo` | ✅ | ✅ |
| `GetSessionMessages` | ✅ | ✅ |
| `RenameSession` | ✅ | ✅ |
| `ForkSession` | ✅ | ✅ |
| **`TagSession`** | ✅ | ❌ **缺失** |
| **`DeleteSession`** | ✅ | ❌ **缺失** |

`TagSession` 和 `DeleteSession` 在 Go 的 `internal/sessions/mutations.go` 中已实现，但**没有导出到顶层包**。

**修复位置：**
- [internal/sessions/mutations.go](../internal/sessions/mutations.go) — `TagSession`、`DeleteSession` 已有实现
- 需要在根包增加导出函数（类似 `RenameSession`、`ForkSession` 的模式）

---

### 2.2 Hook 输入无类型安全

Python SDK 为每种 Hook 事件定义了强类型 TypedDict：

```python
class PreToolUseHookInput(BaseHookInput, _SubagentContextMixin):
    hook_event_name: Literal["PreToolUse"]
    tool_name: str
    tool_input: dict[str, Any]
    tool_use_id: str

class PostToolUseHookInput(BaseHookInput, _SubagentContextMixin):
    hook_event_name: Literal["PostToolUse"]
    tool_name: str
    tool_input: dict[str, Any]
    tool_response: Any       # ← Go 缺少此字段的文档
    tool_use_id: str

class PostToolUseFailureHookInput(BaseHookInput, _SubagentContextMixin):
    error: str
    is_interrupt: NotRequired[bool]  # ← Go 缺少此字段

class PreCompactHookInput(BaseHookInput):
    trigger: Literal["manual", "auto"]
    custom_instructions: str | None  # ← Go 缺少此字段
```

Go SDK 的 `HookCallback` 签名：
```go
type HookCallback func(input map[string]any, toolUseID *string, ctx HookContext) (map[string]any, error)
```

问题：
- 用户必须手动从 `map[string]any` 里取 `"tool_name"`、`"tool_input"` 等字段，没有编译期保障
- `PostToolUseFailure` 的 `error`、`is_interrupt` 字段、`PreCompact` 的 `trigger`、`custom_instructions` 字段没有文档/类型提示
- 没有为各 HookEvent 提供对应的输入结构体

**建议：** 为每种 HookEvent 定义对应的 Go struct 并提供辅助函数解析 `map[string]any`：
```go
// 辅助解析函数（不改变 HookCallback 签名，保持向后兼容）
func ParsePreToolUseInput(input map[string]any) PreToolUseHookInput { ... }
func ParsePostToolUseInput(input map[string]any) PostToolUseHookInput { ... }
// ...

type PreToolUseHookInput struct {
    HookEventName string
    ToolName      string
    ToolInput     map[string]any
    ToolUseID     string
    SessionID     string
    TranscriptPath string
    Cwd           string
    AgentID       string  // optional, for sub-agent hooks
    AgentType     string  // optional
}
```

---

### 2.3 Hook 输出字段不完整

Python `SyncHookJSONOutput` 支持的字段：

```python
class SyncHookJSONOutput(TypedDict):
    continue_: NotRequired[bool]       # 是否继续（Go 有）
    suppressOutput: NotRequired[bool]  # 隐藏输出 ← Go 无文档
    stopReason: NotRequired[str]       # 停止原因 ← Go 无文档
    decision: NotRequired[Literal["block"]]  # 拦截决策 ← Go 有
    systemMessage: NotRequired[str]    # 系统级警告消息 ← Go 无文档
    reason: NotRequired[str]           # 给 Claude 的反馈 ← Go 有
    hookSpecificOutput: NotRequired[HookSpecificOutput]  # 事件特定输出 ← Go 无
```

Python `AsyncHookJSONOutput`（异步 Hook）：
```python
class AsyncHookJSONOutput(TypedDict):
    async_: Literal[True]       # 延迟执行 ← Go 无
    asyncTimeout: NotRequired[int]  # 超时 ← Go 无
```

**Go 当前实现**（`agent_query.go` 中 `convertHookOutput`）：
- 只转换 `async_` → `async` 和 `continue_` → `continue`
- 未处理 `suppressOutput`、`stopReason`、`systemMessage`、`hookSpecificOutput`
- 异步 Hook 模式（`async_: true`）在 Go 中无法触发（goroutine 模型不同）

**建议：** 补充 `HookOutput` 辅助类型：
```go
type HookOutput struct {
    Continue       *bool          // continue_ → continue
    SuppressOutput bool
    StopReason     string
    Decision       string         // "block"
    SystemMessage  string
    Reason         string
}

func (h HookOutput) ToMap() map[string]any { ... }
```

---

### 2.4 `Effort` 字段无枚举常量

Python：
```python
effort: Literal["low", "medium", "high", "max"] | None
```

Go（`AgentOptions` 和 `AgentDefinition`）：
```go
Effort: *string  // 用户需自己记住合法值
```

**建议：** 增加具名常量：
```go
const (
    EffortLow    = "low"
    EffortMedium = "medium"
    EffortHigh   = "high"
    EffortMax    = "max"
)
```

---

### 2.5 `SdkBeta` 无类型约束

Python：
```python
SdkBeta = Literal["context-1m-2025-08-07"]
betas: list[SdkBeta] = field(default_factory=list)
```

Go：
```go
Betas: []string  // 无具名常量，用户需自行查文档
```

**建议：**
```go
const BetaContext1M = "context-1m-2025-08-07"
```

---

### 2.6 `ToolsPreset` 类型文档缺失

Python 有独立类型：
```python
class ToolsPreset(TypedDict):
    type: Literal["preset"]
    preset: Literal["claude_code"]
```

Go：
```go
Tools: any  // 接受 []string 或 preset，但没有 ToolsPreset 类型
```

**建议：** 添加 `ToolsPreset` 结构体并更新字段注释：
```go
type ToolsPreset struct {
    Type   string `json:"type"`   // "preset"
    Preset string `json:"preset"` // "claude_code"
}
// Tools 字段接受 []string（指定工具列表）或 *ToolsPreset（使用预设）
Tools any
```

---

### 2.7 `RateLimitInfo` 缺少 `Raw` 字段

Python 保留原始字典用于向前兼容：
```python
raw: dict[str, Any] = field(default_factory=dict)
```

Go 的 `RateLimitInfo` 没有 `Raw` 字段，CLI 新增字段时会静默丢失。

**建议：** 添加 `Raw map[string]any` 字段。

---

### 2.8 `AssistantMessageError` 缺少独立类型

Python 定义了单独的错误类型（文件中 `AssistantMessageError`），Go 直接用 `Error string`。细节差异，低优先级。

---

## 三、需要优化的地方

### 3.1 HookCallback 同步限制

Python 的 HookCallback 是 `async def`，可以做异步 I/O（查数据库、调外部 API）。Go 的 HookCallback 是同步函数，但在 `agentQuery.spawnControlRequestHandler` 中已经在独立 goroutine 运行——只是用户感知不到。

**优化建议：** 无需改变签名（Go 惯例是同步函数 + goroutine），但应在文档中明确说明 "每个 Hook 调用在独立 goroutine 中执行，可以阻塞，可以调用其他 goroutine"。

---

### 3.2 `convertHookOutput` 字段转换不完整

当前 `convertHookOutput` 只处理两个 Python 关键字冲突字段：

```go
// agent_query.go
func convertHookOutput(out map[string]any) map[string]any {
    // async_ → async
    // continue_ → continue
}
```

Python 还有 `hookSpecificOutput`（事件特定输出），用于 `PermissionRequest` Hook 返回决策。CLI 会读取这个字段，Go SDK 没有转换它。

**修复：** 验证 `hookSpecificOutput` 是否需要在 Go 侧做任何处理，或直接透传即可（当前 map 透传应该没问题，只需确认）。

---

### 3.3 `ForkSession` 缺少 `up_to_message_id` 参数

Python：
```python
fork_session(
    session_id: str,
    directory: str | None = None,
    up_to_message_id: str | None = None,  # ← 截断到指定消息
    title: str | None = None              # ← 为分支设置标题
) -> ForkSessionResult
```

Go：
```go
ForkSession(projectPath, sessionID, parentMessageID string) (*ForkSessionResult, error)
// 有 parentMessageID 但没有 title 参数
```

**缺少 `title` 参数**——fork 后无法直接设置自定义标题，需要再调用一次 `RenameSession`。

**优化：** 增加可选 `title` 参数（或用 functional options）。

---

### 3.4 `GetServerInfo` 返回裸 `map`

```go
// Go
func (c *ClaudeClient) GetServerInfo() map[string]any
```

Python 等效 `get_server_info()` 也返回 dict，但 Python 有 IDE 补全提示。Go 的裸 `map` 让用户无法知道里面有哪些字段。

**优化：** 定义 `ServerInfo` 结构体并返回强类型（或至少提供字段文档注释）：
```go
type ServerInfo struct {
    SlashCommands []map[string]any
    MCPServers    []map[string]any
    // ... 其他 init 响应字段
}
```

---

### 3.5 `ExtraArgs` 语义文档不清晰

Python 文档写明 `extra_args: dict[str, str | None]`，`None` 值表示布尔 flag（如 `--verbose`）。Go 的 `ExtraArgs map[string]*string` 用 `nil` 指针表示同一语义，但没有示例。

**优化：** 在 `AgentOptions.ExtraArgs` 注释中加示例：
```go
// ExtraArgs 传递额外 CLI flags。值为 nil 表示布尔 flag（只传 key）。
// 示例：{"--verbose": nil, "--output": Ptr("json")}
ExtraArgs map[string]*string
```

---

### 3.6 `Logger` 字段 Python 无对应物

Go SDK 有 `Logger: *slog.Logger`，Python SDK 没有等价字段（用 `stderr` 回调代替）。这是 **Go SDK 独有的优点**，但应在 README 和 `AgentOptions` 注释里加说明如何配置日志级别。

---

### 3.7 `Effort` 在 `AgentDefinition` 中接受 `int`（Python）

Python 的 `AgentDefinition.effort` 支持 `int` 类型（thinking budget tokens）：
```python
effort: Literal["low", "medium", "high", "max"] | int | None
```

Go 只支持 `*string`，丢失了 `int` 选项。

**修复：**
```go
// Effort 接受 "low"/"medium"/"high"/"max" 字符串或整数 thinking budget token 数
Effort any  // string 或 int
```

---

### 3.8 Hook `Timeout` 字段精度

Python：
```python
timeout: float | None = None  # 秒，支持小数
```

Go：
```go
Timeout *float64  // 对等
```

两者一致，无问题。

---

## 四、类型系统优化建议汇总

### 4.1 新增辅助类型（最高优先）

```go
// Hook 输入解析辅助
type PreToolUseHookInput struct { ... }
type PostToolUseHookInput struct { ... }
type PostToolUseFailureHookInput struct { ... }
type UserPromptSubmitHookInput struct { ... }
type StopHookInput struct { ... }
type SubagentStartHookInput struct { ... }
type SubagentStopHookInput struct { ... }
type PreCompactHookInput struct { ... }
type NotificationHookInput struct { ... }
type PermissionRequestHookInput struct { ... }

func ParseHookInput(event HookEvent, input map[string]any) (any, error)

// Hook 输出辅助
type HookOutput struct { ... }

// 枚举常量
const (
    EffortLow    = "low"
    EffortMedium = "medium"
    EffortHigh   = "high"
    EffortMax    = "max"
    
    BetaContext1M = "context-1m-2025-08-07"
)

// Preset 类型
type ToolsPreset struct {
    Type   string `json:"type"`
    Preset string `json:"preset"`
}
```

### 4.2 补全导出函数（高优先）

```go
// 目前已在 internal/ 实现但未导出
func TagSession(directory *string, sessionID, tag string) error
func DeleteSession(directory *string, sessionID string) error
```

### 4.3 ForkSession 增加 title 参数（中优先）

```go
func ForkSession(directory *string, sessionID, parentMessageID string, title ...string) (*ForkSessionResult, error)
```

### 4.4 RateLimitInfo 增加 Raw 字段（低优先）

```go
type RateLimitInfo struct {
    // ... 现有字段 ...
    Raw map[string]any  // 原始 CLI 响应，用于向前兼容
}
```

---

## 五、Python 独有、Go 无需实现的特性

以下特性是 Python 语言/生态特有的，Go 不需要也不应该照搬：

| Python 特性 | 原因 | Go 替代方案 |
|------------|------|------------|
| `@tool` 装饰器 | Python 语言特性 | `NewTool()` 构造函数，已对等 |
| `TypedDict` 工具参数自动推断 | Python 类型系统 | `ObjectSchema()` 手动声明，已对等 |
| `async with` 上下文管理器 | asyncio 特性 | `defer client.Disconnect()`，Go 惯例 |
| `Awaitable[HookOutput]` | asyncio 特性 | Go goroutine 已在内部处理并发 |
| `debug_stderr: Any` (deprecated) | 历史遗留 | 不需要添加 |
| `max_thinking_tokens` (deprecated) | 历史遗留 | 不需要添加 |
| `anyio` 兼容层 | Python 异步运行时兼容 | 不适用 |

---

## 六、优先级排序

| 优先级 | 项目 | 工作量 |
|-------|------|-------|
| P0 | 导出 `TagSession`、`DeleteSession` | 小（已实现，只需导出） |
| P0 | Hook 输入解析辅助结构体 + `ParseXxxInput` 函数 | 中 |
| P1 | `Effort`、`Beta` 枚举常量 | 小 |
| P1 | `ToolsPreset` 类型及文档 | 小 |
| P1 | `HookOutput` 辅助类型 | 小 |
| P1 | `AgentDefinition.Effort` 支持 `int` | 小 |
| P2 | `ForkSession` 增加 `title` 参数 | 小 |
| P2 | `RateLimitInfo.Raw` 字段 | 小 |
| P2 | `GetServerInfo` 返回强类型 `ServerInfo` | 中 |
| P3 | `ExtraArgs` 注释补全示例 | 极小 |
| P3 | Hook goroutine 行为文档 | 极小 |
