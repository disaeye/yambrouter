# YambRouter 归一层设计规范 (Protocol IR Specification)

> **本文档的位置**：整个协议层改造的**设计冻结点**。在写任何 IR 代码之前，必须先在本文档中对齐设计。
> 后续实现（任务 #5~#12）的每一行代码，都应当能在这里找到设计依据；凡是本文档没有规定的，实现时不得自由发挥——先回到这里补设计。

- 文档版本：1.0 (设计冻结)
- 依赖文档：`02-capability-matrix.md`（现状）、`03-roadmap.md`（待办）
- **约束**：本设计为原创设计，**不参考、不复制 AxonHub 的源码结构**。只吸收"hub-and-spoke 星型转换"这一公开的架构思想，类型、接口、流程均自行设计。

---

## 1. 为什么要设计这一层

### 1.1 当前方法的根本缺陷

现状是**成对转换**（pairwise conversion）：`OpenAIToAnthropic`、`AnthropicToGemini`、`GeminiToOpenAIResponse`……每加一个协议，转换函数数量呈 N² 增长（含流式/非流式/usage/错误四个维度后更甚）。

但更致命的是它的**实现方式——结构体往返**（struct round-trip）：

```go
// 现状的转换方式（伪代码）
var req OpenAIChatRequest            // 只有 12 个字段
json.Unmarshal(body, &req)            // 未知字段在这里就没了
out := json.Marshal(AnthropicRequest{...req})
```

字段只要在**源结构体里没有声明**，反序列化那一刻就永久消失，且**没有任何机制报告这件事发生了**。这直接造成了 15 个 Bug 中的 5 个：

| Bug | 根因 |
|---|---|
| B-01 字段静默丢失（`stream_options`/`seed`/`response_format`/`reasoning_effort`...） | 结构体字段不全 |
| B-02 流式 usage 恒为 0 | `stream_options` 被丢 |
| B-03 图片转换产物非法 | `contentBlock` 无 `source` 字段 |
| B-05 SSE 断流静默 | 流处理无错误检查 |
| B-13 流式元数据错误（工具 index 恒 0 / `created` 恒 0） | 流转换函数是临时的逐行改写 |

**结论：这 5 个 Bug 不是孤立错误，而是同一架构缺陷的不同表现。换架构，它们一起消失。**

### 1.2 设计目标

1. **任意入站协议 × 任意出站协议**，任意组合（混调）都成立，且加协议是 O(1) 成本
2. **默认不丢字段**：转换路径上，任何无法表达的字段要么有容身之处，要么**显式上报**（绝不静默）
3. **有损可观测**：每一次有损转换都被记录，能被日志看到、被测试断言
4. **流式是一等公民**：流式与 unary 共享同一套 IR，usage 记账天然正确
5. **可测试**：每个协议对都有往返测试；关键路径断言"有损集合为空"

### 1.3 非目标

- 不支持音频、视频端（见 `03-roadmap.md` E 类增强）
- WebSocket 仅支持 OpenAI Responses 协议的入口（`GET /v1/responses/ws`），
  不作为通用传输：每个 IR 仍以“一条消息 = 一个请求”复用 HTTP 语义，
  因为 `pipeline.Transport` 返回 `*http.Response`，无法表示双工连接
- 不追求 100% 无损——追求的是"**有损必上报**"，而非"绝无损"

---

## 2. 核心架构思想：Hub-and-Spoke + 显式有损上报

```
        入站 Codec (N 个)                出站 Codec (M 个)
   ┌─────────────────────────┐      ┌─────────────────────────┐
   │ openai.chat             │      │ openai.chat             │
   │ openai.responses        │ ───► │ openai.responses        │
   │ anthropic.messages      │  IR  │ anthropic.messages      │
   │ gemini.contents         │ ◄─── │ gemini.contents         │
   └─────────────────────────┘      │ codex (responses 变体)  │
                                    └─────────────────────────┘
                  ▲                                    ▲
                  └────────────── IR (中心) ────────────┘
                       附: LossSet (有损集合, 全程随行)
```

**与"成对转换"的本质区别**：
- 所有格式之间**不再直接互转**，而是各自只与 IR 转换
- N 个入站 + M 个出站，总成本是 **N + M**，不是 N×M
- 混调 = "用入站格式的 codec 解码成 IR" + "用出站格式的 codec 把 IR 编码成上游格式"

**自研的关键差异点——`LossSet`（有损上报）**：

> 公开的星型转换思想解决的是"字段有没有地方放"。但**放不下的时候怎么办，通常没人管**。
> 我们规定：**任何一个 codec，只要它无法表达某个字段，就必须向 `LossSet` 显式登记一条记录**，说明"哪个字段、在哪条路径上、为什么无法表达、降级成了什么"。

这条纪律带来两个直接收益：
1. **静默丢字段在架构上不可能再发生**——丢字段必须留痕
2. **可以用测试断言无损**：往返测试里 `require.Empty(t, lossSet)`，一旦未来有人引入有损路径，测试立即报警

---

## 3. 包布局

```
internal/llm/
├── ir/                      # IR 核心：类型、枚举、能力矩阵、LossSet
│   ├── format.go            #   APIFormat / RequestType / Capability 枚举与表
│   ├── request.go           #   Request / Message / Part / Tool / Reasoning / ...
│   ├── response.go          #   Response / Choice / Usage / StopReason
│   ├── error.go             #   Error / ErrorType（归一错误）
│   ├── stream.go            #   StreamFrame（流式帧模型）
│   ├── loss.go              #   Loss / LossSet（有损上报）
│   └── envelope.go          #   Envelope（请求容器：IR + 元数据 + LossSet）
├── codec/                   # 协议编解码器
│   ├── codec.go             #   Codec 接口定义 + 注册表
│   ├── openaichat/          #   openai.chat 双向
│   ├── anthropic/           #   anthropic.messages 双向
│   ├── gemini/              #   gemini.contents 双向
│   └── responses/           #   openai.responses 双向（codex 复用）
└── pipeline/                # 管线：编排、协议选择、重试、记账
    ├── pipeline.go          #   Pipeline 主流程
    ├── select.go            #   APIFormat 选择算法 + passthrough 判定
    ├── retry.go             #   重试预算 / 退避 / Retry-After
    └── usage.go             #   流式 usage 记账
```

**为什么 `codec` 不按 AxonHub 那样拆成 `inbound/` + `outbound/` 两套目录**：
同一个线协议（wire format）的"解码客户端请求"和"编码上游请求"共享 90% 的 schema 知识，拆成两个目录会迫使同一 schema 维护两份。我们用**一个 codec 负责一种格式、承担全部四个方向**（请求解码/请求编码/响应解码/响应编码），方向不同通过接口方法区分，而非目录区分。

---

## 4. IR 核心类型

### 4.1 枚举与能力表

```go
// format.go
package ir

// APIFormat 标识一种线协议。Codec 与能力表均以它为键。
type APIFormat string

const (
    FormatOpenAIChat        APIFormat = "openai.chat"        // /v1/chat/completions
    FormatOpenAIResponses   APIFormat = "openai.responses"   // /v1/responses（Codex 入口同族）
    FormatAnthropicMessages APIFormat = "anthropic.messages" // /v1/messages
    FormatGeminiContents    APIFormat = "gemini.contents"    // /v1beta/models/*:generateContent
)

// RequestType 标识请求的语义类型，独立于线协议。
type RequestType string

const (
    RequestChat      RequestType = "chat"
    RequestEmbedding RequestType = "embedding"
    RequestRerank    RequestType = "rerank"
    RequestImage     RequestType = "image"
)

// Capability 描述一种格式能原生表达的能力。
// Codec 在选择出站格式与计算 LossSet 时使用。
type Capability struct {
    Format         APIFormat
    Stream         bool // 原生流式
    Tools          bool // 函数调用
    ParallelTools  bool // 并行工具调用
    Vision         bool // 图片输入
    Reasoning      bool // 思考/推理（thinking/reasoning）
    ReasoningBudget bool // 思考预算
    PromptCache    bool // prompt cache 断点
    JSONMode       bool // JSON 输出约束
    JSONSchema     bool // JSON Schema 输出约束
    SystemBlocks   bool // system 支持 block 数组
    TopK           bool
    Seed           bool
    MultiCandidate bool // n > 1
    Logprobs       bool
    StopSequences  bool
    UsageInStream  bool // 流尾可返回 usage
    ServerTools    bool // 服务端工具（google_search 等）
}

// CapabilityTable 是全部格式能力的静态声明，由注册表填充。
```

### 4.2 内容部件（Part）—— 消息的原子单元

```go
// request.go
package ir

// PartKind 内容部件类型。任何协议的内容块最终归一为以下之一。
type PartKind string

const (
    PartText       PartKind = "text"
    PartImage      PartKind = "image"
    PartToolUse    PartKind = "tool_use"    // 模型发起调用
    PartToolResult PartKind = "tool_result" // 工具返回结果
    PartThinking   PartKind = "thinking"    // 思考/推理内容
    PartRefusal    PartKind = "refusal"     // 模型拒绝
    PartUnknown    PartKind = "unknown"     // 未识别部件，Raw 原样保留
)

// Part 是消息内容的最小单元。使用 Kind 判别 + 对应指针字段承载。
type Part struct {
    Kind       PartKind
    Text       string          // PartText
    Image      *Image          // PartImage
    ToolUse    *ToolUse        // PartToolUse
    ToolResult *ToolResult     // PartToolResult
    Thinking   *Thinking       // PartThinking
    // PartRefusal 用 Text 承载
    // PartUnknown 用 Raw 承载
    Raw json.RawMessage        // PartUnknown 的原始内容

    CacheControl *CacheHint    // 该部件上的 prompt cache 断点（Anthropic cache_control）
    Extra map[string]json.RawMessage
}

type Image struct {
    Source    string // "base64" | "url"
    MediaType string // "image/png" 等
    Data      []byte // base64 解码后的原始字节
    URL       string // Source == "url" 时
}

type ToolUse struct {
    ID        string
    Name      string
    Arguments json.RawMessage // 流式时可能是 JSON 片段
}

type ToolResult struct {
    ToolUseID string
    Parts     []Part // 工具返回内容（可为文本/图片等）
    IsError   bool
}

type Thinking struct {
    Text      string
    Signature string // Anthropic 的思考签名，必须能原样往返
}

// CacheHint 表示一个 prompt cache 断点。
type CacheHint struct {
    Type string // "ephemeral" 等
    TTL  string // 可选
}
```

### 4.3 消息与请求

```go
type Role string

const (
    RoleSystem    Role = "system"
    RoleDeveloper Role = "developer" // OpenAI 新角色
    RoleUser      Role = "user"
    RoleAssistant Role = "assistant"
    RoleTool      Role = "tool"
    RoleModel     Role = "model"  // Gemini 的 assistant
)

type Message struct {
    Role  Role
    Parts []Part
    Name  string // OpenAI 的 name 字段
    Extra map[string]json.RawMessage
}

// Generation 采样与生成控制参数，跨协议归一。
type Generation struct {
    MaxOutputTokens  *int     // 统一：max_tokens / max_completion_tokens / maxOutputTokens / max_output_tokens
    Temperature      *float64
    TopP             *float64
    TopK             *int     // Anthropic / Gemini
    Seed             *int64
    FrequencyPenalty *float64
    PresencePenalty  *float64
    Stop             []string
    N                *int     // 候选数
    Logprobs         *bool
    TopLogprobs      *int
    LogitBias        map[string]int
    ParallelToolCalls *bool
    ServiceTier      string
    Verbosity        string
}

// Reasoning 思考/推理控制，跨协议归一。
type Reasoning struct {
    Enabled bool    // 显式开关
    Effort  string  // "none"|"minimal"|"low"|"medium"|"high"|"xhigh"|"max"
    Budget  *int    // 思考 token 预算（Anthropic budget_tokens / Gemini thinkingBudget）
    Summary string  // "auto"|"concise"|"detailed"
}

// Tool 工具定义。
type Tool struct {
    Type        string          // "function" | "google_search" | "code_execution" | "web_search" | ...
    Name        string
    Description string
    Parameters  json.RawMessage // JSON Schema
    Strict      *bool
    Raw         json.RawMessage // 非函数类工具的原始定义
}

// ToolChoice 工具选择。
type ToolChoice struct {
    Mode            string // "auto" | "none" | "required" | "specific"
    Name            string // Mode == "specific" 时的工具名
    DisableParallel *bool  // Anthropic disable_parallel_tool_use
}

// ResponseFormat 输出格式约束。
type ResponseFormat struct {
    Kind    string // "text" | "json" | "json_schema"
    Name    string
    Schema  json.RawMessage
    Strict  *bool
}

// StreamOptions 流式选项。
type StreamOptions struct {
    IncludeUsage bool
}

// Request 归一请求。
type Request struct {
    Model         string
    System        []Part          // 系统提示（部分协议内联到 messages）
    Messages      []Message
    Generation    Generation
    Tools         []Tool
    ToolChoice    *ToolChoice
    Reasoning     *Reasoning
    ResponseFormat *ResponseFormat
    Stream        bool
    StreamOptions StreamOptions
    PromptCacheKey string         // OpenAI 侧 prompt cache 键
    Metadata      map[string]string
    User          string          // 终端用户标识（OpenAI user / Anthropic metadata.user_id）
    SafetySettings json.RawMessage // Gemini 安全设置（无归一语义，按需透传）
    Extra         map[string]json.RawMessage
}
```

### 4.4 响应与用量

```go
// response.go
package ir

// Choice 一个候选响应（多数协议恒为单个）。
type Choice struct {
    Index      int
    Parts      []Part      // assistant 消息内容
    StopReason StopReason
    Extra      map[string]json.RawMessage
}

// StopReason 停止原因（归一）。
type StopReason string

const (
    StopEndTurn       StopReason = "end_turn"       // 正常结束
    StopMaxTokens     StopReason = "max_tokens"     // 达到输出上限
    StopSequence      StopReason = "stop_sequence"  // 命中停止序列
    StopToolUse       StopReason = "tool_use"       // 需要调用工具
    StopContentFilter StopReason = "content_filter" // 内容过滤
    StopRefusal       StopReason = "refusal"
    StopIncomplete    StopReason = "incomplete"
    StopOther         StopReason = "other"
)

// Usage 用量（归一）。
type Usage struct {
    InputTokens        int
    OutputTokens       int
    CacheReadTokens    int // 命中缓存的输入 token
    CacheWriteTokens   int // 写入缓存的输入 token
    ReasoningTokens    int // 思考/推理 token
    TotalTokens        int
    Extra              map[string]int64
}

// Response 归一响应。
type Response struct {
    ID      string
    Model   string
    Created int64 // Unix 秒
    Choices []Choice
    Usage   Usage
    Error   *Error // 成功时为 nil
    Extra   map[string]json.RawMessage
}
```

### 4.5 归一错误

```go
// error.go
package ir

// ErrorType 归一错误类别。同时服务于客户端渲染与重试分类。
type ErrorType string

const (
    ErrAuth          ErrorType = "auth"           // 401/403 凭据问题
    ErrRateLimit     ErrorType = "rate_limit"     // 429
    ErrQuota         ErrorType = "quota"          // 402 / 欠费 / 余额不足
    ErrOverloaded    ErrorType = "overloaded"     // 529 / 503 过载
    ErrModelNotFound ErrorType = "model_not_found"
    ErrInvalidRequest ErrorType = "invalid_request"
    ErrContextLength ErrorType = "context_length"
    ErrContentFilter ErrorType = "content_filter"
    ErrServer        ErrorType = "server"         // 5xx
    ErrNetwork       ErrorType = "network"        // 连接/超时
    ErrUnknown       ErrorType = "unknown"
)

type Error struct {
    Type    ErrorType
    Message string
    Param   string
    Code    string
    HTTPStatus int
    Raw     json.RawMessage // 原始错误体
}
```

### 4.6 流式帧模型

流式是**一等公民**。统一帧让"入站流"与"出站流"之间只需透传帧，无需整包往返。

```go
// stream.go
package ir

type FrameKind string

const (
    FrameStart     FrameKind = "start"      // 消息开始（携带 ID/Model/Created）
    FramePartStart FrameKind = "part_start" // 一个 Part 开始（携带 PartKind + PartIndex）
    FramePartDelta FrameKind = "part_delta" // 当前打开 Part 的内容增量
    FramePartStop  FrameKind = "part_stop"  // Part 结束
    FrameUsage     FrameKind = "usage"      // 用量
    FrameFinish    FrameKind = "finish"     // 停止原因
    FrameError     FrameKind = "error"
    FramePing      FrameKind = "ping"       // 保活/空操作
)

// StreamFrame 是流式 IR 的最小单元。
type StreamFrame struct {
    Kind      FrameKind
    Choice    int          // 候选索引（通常 0）
    PartIndex int          // Part 在消息中的序号（解决并行工具调用/交错块）
    PartKind  PartKind     // FramePartStart 时有效

    // 载荷（按 Kind 取用）
    ID          string        // FrameStart
    Model       string        // FrameStart
    Created     int64         // FrameStart
    Text        string        // FramePartDelta（text/thinking）
    ToolUse     *ToolUse      // FramePartStart（tool_use）
    ToolArgDelta string       // FramePartDelta（工具参数 JSON 片段）
    ThinkingSig string        // FramePartDelta（thinking 签名增量）
    Usage       *Usage        // FrameUsage
    Finish      *StopReason   // FrameFinish
    Error       *Error        // FrameError
}

// FrameAccumulator 把帧序列还原为完整 Response（供非流式回退与聚合使用）。
type FrameAccumulator struct { /* ... */ }
func (a *FrameAccumulator) Add(f StreamFrame)
func (a *FrameAccumulator) Result() *Response
```

**帧模型如何映射四个协议**：

| IR Frame | OpenAI Chat | OpenAI Responses | Anthropic | Gemini |
|---|---|---|---|---|
| `FrameStart` | 首个 chunk（role） | `response.created` | `message_start` | 首个 candidate |
| `FramePartStart(text)` | 首个 content delta | `output_item.added` | `content_block_start{text}` | parts[0].text 起始 |
| `FramePartStart(tool_use)` | `tool_calls[i].id` 首现 | `output_item.added{function_call}` | `content_block_start{tool_use}` | `functionCall` 起始 |
| `FramePartDelta` | `delta.content` / `delta.tool_calls[i].function.arguments` | `output_text.delta` / `function_call_arguments.delta` | `content_block_delta` | `candidates[].content.parts[].text` |
| `FramePartStop` | （隐式，下一个 index 变化） | `output_item.done` | `content_block_stop` | （隐式） |
| `FrameUsage` | 含 `usage` 的 chunk | `response.completed` | `message_delta`（output_tokens） | `usageMetadata` |
| `FrameFinish` | `finish_reason` | `response.completed` | `message_delta`（stop_reason） | `finishReason` |
| `FrameError` | 错误 chunk | `response.failed` | `error` 事件 | `error` / `promptFeedback` |
| `FramePing` | （无） | （无） | `ping` 事件 | （无） |

**PartIndex 的作用**：Anthropic 的 `content_block` 有显式 `index`；OpenAI 的 `tool_calls` 有 `index`；Gemini 用 parts 顺序。归一到 `PartIndex` 后，**并行工具调用与 text/thinking/tool_use 交错**都能正确重建——这正是 B-13（工具 index 恒 0）被根治的原因。

### 4.7 无损与有损机制

```go
// loss.go
package ir

type LossKind string

const (
    LossDropped    LossKind = "dropped"    // 目标完全无法表达，字段被丢弃
    LossDowngraded LossKind = "downgraded" // 目标以近似方式表达（如 cache_control → prompt_cache_key）
    LossInlined    LossKind = "inlined"    // 被折叠进另一字段（如 system → messages）
)

type Loss struct {
    Kind  LossKind
    Path  string // 定位路径，如 "request.generation.top_k"、"messages[2].parts[0].cache_control"
    Field string // 规范字段名
    From  APIFormat
    To    APIFormat
    Note  string // 人类可读说明
}

// LossSet 一次转换的有损集合。随 Envelope 全程随行，最终写入决策日志。
type LossSet struct {
    Losses []Loss
}

func (s *LossSet) Add(l Loss)
func (s *LossSet) Empty() bool
func (s *LossSet) ByField(field string) []Loss
func (s *LossSet) Summary() string // 供日志使用
```

**`Extra` 逃生舱规则**：
- 每个 IR 结构体带 `Extra map[string]json.RawMessage`
- 入站解码时，凡未建模字段一律进 `Extra`，key 为原始字段名
- 出站编码时，若目标协议的 schema 有同名字段，则从 `Extra` 原样回填；否则计入 `LossSet`（`LossDropped`）

**铁律**：**任何 codec 在丢弃字段时，必须调用 `lossSet.Add(...)`，禁止静默 `return nil` 或忽略。** 这是 Lint 级纪律。

### 4.8 请求容器（Envelope）

```go
// envelope.go
package ir

// Envelope 贯穿整条管线：一次客户端请求的完整上下文。
type Envelope struct {
    // 协议标识
    InFormat  APIFormat
    OutFormat APIFormat

    // 身份与路由
    RequestID     string
    SessionID     string
    OriginalModel string // 客户端原始请求的模型
    TargetModel   string // 路由解析后的模型
    APIKeyID      string

    // 载荷
    Request *Request
    Losses  *LossSet

    // 运行时元数据（不进 IR，不发给上游）
    Meta map[string]any
}
```

---

## 5. Codec 接口

```go
// codec/codec.go
package codec

// Codec 承担一种线协议的全部四个方向转换。
// 每个具体格式（openaichat/anthropic/gemini/responses）实现本接口。
type Codec interface {
    // Format 该 codec 处理的线协议。
    Format() ir.APIFormat
    // Capability 该格式的能力声明。
    Capability() ir.Capability

    // ── 请求方向 ──────────────────────────────
    // DecodeRequest 把客户端 HTTP 请求体解码为 IR Request。
    DecodeRequest(body []byte, losses *ir.LossSet) (*ir.Request, error)
    // EncodeRequest 把 IR Request 编码为发往上游的 HTTP 请求。
    // 返回值携带 Content-Type 等头信息；端点/鉴权头由外层 driver 叠加。
    EncodeRequest(req *ir.Request, losses *ir.LossSet) (body []byte, err error)

    // ── 响应方向（unary）──────────────────────
    // DecodeResponse 把上游响应体解码为 IR Response。
    DecodeResponse(body []byte, losses *ir.LossSet) (*ir.Response, error)
    // EncodeResponse 把 IR Response 编码为发给客户端的 HTTP 响应体。
    EncodeResponse(resp *ir.Response, losses *ir.LossSet) (body []byte, err error)

    // ── 响应方向（stream）─────────────────────
    // DecodeStream 把上游 SSE 流解码为 IR 帧流。
    // 实现必须检查底层读取错误（断流），以 FrameError 或返回错误表达。
    DecodeStream(r io.Reader) (frames <-chan ir.StreamFrame, errs <-chan error)
    // EncodeStream 把 IR 帧流编码为发给客户端的 SSE 流。
    EncodeStream(w io.Writer, frames <-chan ir.StreamFrame, opts StreamOpts) error

    // ── 错误 ─────────────────────────────────
    // DecodeError 把上游错误响应体归一为 IR Error。
    DecodeError(status int, body []byte) *ir.Error
    // EncodeError 把 IR Error 渲染为本协议的错误体。
    EncodeError(e *ir.Error) (body []byte, err error)
}

// StreamOpts 控制流式输出行为。
type StreamOpts struct {
    // IncludeUsageToClient 客户端原始请求是否要求流尾返回 usage。
    // （网关自身记账独立于该标志，总是捕获 usage。）
    IncludeUsageToClient bool
    Model                string // 兜底模型名
}

// 注册表：编译期可枚举，无全局可变注册副作用。
type Registry struct {
    codecs map[ir.APIFormat]Codec
}
func (r *Registry) Register(c Codec)
func (r *Registry) For(f ir.APIFormat) (Codec, bool)
func (r *Registry) Formats() []ir.APIFormat
```

**为什么显式注册而非 `init()` 副作用**：`init()` 注册会让"系统支持哪些格式"在编译期不可见，且难以在测试里注入 fake。显式 `Registry` 让能力枚举可枚举、可断言。

---

## 6. 字段语义映射表（设计核心）

> 这张表是归一层的"宪法"。每一行是一个语义字段；列出它在四个协议中的表示、以及它落到 IR 的哪一项。**codec 实现必须与表一致。**

### 6.1 采样与生成

| 语义 | OpenAI Chat | OpenAI Responses | Anthropic | Gemini | IR `Generation` |
|---|---|---|---|---|---|
| 最大输出 token | `max_tokens`（旧）/ `max_completion_tokens` | `max_output_tokens` | `max_tokens`（必填） | `generationConfig.maxOutputTokens` | `max_output_tokens` |
| 温度 | `temperature` | `temperature` | `temperature` | `generationConfig.temperature` | `temperature` |
| Top-P | `top_p` | `top_p` | `top_p` | `generationConfig.topP` | `top_p` |
| Top-K | — | — | `top_k` | `generationConfig.topK` | `top_k` |
| 种子 | `seed` | — | — | `generationConfig.seed` | `seed` |
| 频率惩罚 | `frequency_penalty` | `frequency_penalty` | — | — | `frequency_penalty` |
| 存在惩罚 | `presence_penalty` | `presence_penalty` | — | — | `presence_penalty` |
| 停止序列 | `stop` | — | `stop_sequences` | `generationConfig.stopSequences` | `stop` |
| 候选数 | `n` | — | —（恒 1） | `generationConfig.candidateCount` | `n` |
| logprobs | `logprobs` + `top_logprobs` | — | — | `generationConfig.responseLogprobs` | `logprobs` / `top_logprobs` |
| logit_bias | `logit_bias` | — | — | — | `logit_bias` |
| 并行工具 | `parallel_tool_calls` | `parallel_tool_calls` | （`tool_choice.disable_parallel_tool_use`） | — | `parallel_tool_calls` |
| 服务层级 | `service_tier` | `service_tier` | — | — | `service_tier` |
| 详细度 | `verbosity` | `verbosity` | — | — | `verbosity` |

**有损规则**：
- `top_k` → OpenAI/Responses：目标无对应字段 → `LossDropped`（除非进 `Extra` 且目标恰好透传）
- `seed` → Anthropic：`LossDropped`
- `n > 1` → Anthropic：恒 1，`LossDowngraded`
- `logit_bias` → 仅 OpenAI 支持，其余 `LossDropped`

### 6.2 思考 / 推理

| 语义 | OpenAI Chat | OpenAI Responses | Anthropic | Gemini | IR `Reasoning` |
|---|---|---|---|---|---|
| 开关 | — | `reasoning:{...}` 存在即开 | `thinking:{type:"enabled"}` | `thinkingConfig:{includeThoughts:true}` | `enabled` |
| 强度 | `reasoning_effort` | `reasoning.effort` | — | — | `effort` |
| 预算 | — | — | `thinking.budget_tokens` | `thinkingConfig.thinkingBudget` | `budget` |
| 摘要 | — | `reasoning.summary` | — | — | `summary` |
| 思考签名（响应） | — | （reasoning summary） | `thinking.signature` | `thought:true` | `Thinking.Signature` |

**有损规则**：
- `budget` ↔ `effort`：跨协议时**预算与强度不能同时精确保留**。Anthropic→OpenAI：budget 存在则映射到 effort 等级（`LossDowngraded`），effort 优先生效。
- Anthropic 的 `signature` 在往返时**必须原样保留**（用于后续思考的连续性），丢失会报错而非降级。

### 6.3 Prompt Cache

| 语义 | OpenAI Chat | OpenAI Responses | Anthropic | Gemini | IR |
|---|---|---|---|---|---|
| 断点 | `prompt_cache_key` | `prompt_cache_key` | 部件级 `cache_control` | `cachedContent`（显式资源） | `Part.CacheControl` + `Request.PromptCacheKey` |

**有损规则**：
- Anthropic `cache_control`（部件级断点）→ OpenAI：映射为请求级 `prompt_cache_key`（`LossDowngraded`，粒度从部件级降到请求级）
- OpenAI `prompt_cache_key` → Anthropic：无法精确还原断点位置 → `LossDowngraded`（退化为不设置断点，仅在日志记录）

### 6.4 输出格式约束

| 语义 | OpenAI Chat | OpenAI Responses | Anthropic | Gemini | IR `ResponseFormat` |
|---|---|---|---|---|---|
| JSON 模式 | `response_format:{type:"json_object"}` | `text:{format:{type:"json_object"}}` | —（用工具强制） | `generationConfig.responseMimeType:"application/json"` | `Kind:"json"` |
| JSON Schema | `response_format:{type:"json_schema",json_schema:{...}}` | `text:{format:{type:"json_schema",schema:{...}}}` | — | `generationConfig.responseSchema` | `Kind:"json_schema"` |

**有损规则**：
- Anthropic 无原生 JSON mode → 目标为 Anthropic 时，通过注入一个强制工具调用来近似（`LossDowngraded`），或 `LossDropped` 并在日志明确标注。

### 6.5 内容部件（Part）

| 语义 | OpenAI Chat | OpenAI Responses | Anthropic | Gemini | IR `Part` |
|---|---|---|---|---|---|
| 文本 | `content: "..."` / `{type:"text"}` | `input_text` / `output_text` | `{type:"text"}` | `parts[].text` | `PartText` |
| 图片（内联） | `image_url:{url:"data:...;base64,..."}` | `input_image` | `{type:"image",source:{type:"base64",media_type,data}}` | `inlineData:{mimeType,data}` | `PartImage{Source:"base64"}` |
| 图片（URL） | `image_url:{url:"https://..."}` | `input_image:{image_url}` | `{type:"image",source:{type:"url",url}}` | `fileData:{mimeType,fileUri}` | `PartImage{Source:"url"}` |
| 模型调用工具 | `tool_calls[{id,type:"function",function:{name,arguments}}]` | `output_item{type:"function_call"}` | `{type:"tool_use",id,name,input}` | `functionCall:{name,args}` | `PartToolUse` |
| 工具返回 | `role:"tool",tool_call_id,content` | `input{type:"function_call_output"}` | `{type:"tool_result",tool_use_id,content,is_error}` | `functionResponse:{name,response}` | `PartToolResult` |
| 思考内容 | — | reasoning summary | `{type:"thinking",thinking,signature}` | `thought:true` | `PartThinking` |
| 拒绝 | `refusal` | `refusal` | — | — | `PartRefusal` |
| 音频/文档/其他 | `input_audio` 等 | — | `{type:"document"}` | `inlineData`（其他 mime） | `PartUnknown`（Raw 保留） |

**图片字节处理铁律**：`Image.Data` 一律存 **base64 解码后的原始字节**；编码到具体协议时再由该协议重新 base64。URL 图片保留 URL。**这正是 B-03 的根治**：双向都有明确、类型化的目标字段。

### 6.6 工具与工具选择

| 语义 | OpenAI Chat | OpenAI Responses | Anthropic | Gemini | IR `Tool` |
|---|---|---|---|---|---|
| 函数定义 | `tools[{type:"function",function:{name,description,parameters,strict}}]` | `tools[{type:"function",name,description,parameters,strict}]` | `tools[{name,description,input_schema}]` | `tools[{functionDeclarations:[{name,description,parameters}]}]` | `Tool{Type:"function"}` |
| 服务端工具 | `tools[{type:"web_search"}]` | `tools[{type:"web_search"}]` | `tools[{type:"web_search_..."}]` | `tools[{google_search}]` / `{code_execution}` | `Tool{Type:"web_search"...}` |

| 语义 | OpenAI Chat | OpenAI Responses | Anthropic | Gemini | IR `ToolChoice` |
|---|---|---|---|---|---|
| 自动 | `"auto"` | `"auto"` | `{type:"auto"}` | `functionCallingConfig.mode:"AUTO"` | `Mode:"auto"` |
| 禁用 | `"none"` | `"none"` | `{type:"none"}` | `mode:"NONE"` | `Mode:"none"` |
| 强制任一 | `"required"` | `"required"` | `{type:"any"}` | `mode:"ANY"` | `Mode:"required"` |
| 指定某个 | `{type:"function",function:{name}}` | `{type:"function",name}` | `{type:"tool",name}` | `mode:"ANY"` + `allowedFunctionNames:[name]` | `Mode:"specific",Name` |
| 禁并行 | `parallel_tool_calls:false` | 同左 | `disable_parallel_tool_use:true` | — | `DisableParallel` |

### 6.7 用量（Usage）

| 语义 | OpenAI Chat | OpenAI Responses | Anthropic | Gemini | IR `Usage` |
|---|---|---|---|---|---|
| 输入 | `prompt_tokens` | `input_tokens` | `input_tokens` | `promptTokenCount` | `InputTokens` |
| 输出 | `completion_tokens` | `output_tokens` | `output_tokens` | `candidatesTokenCount` | `OutputTokens` |
| 缓存读 | `prompt_tokens_details.cached_tokens` | `input_tokens_details.cached_tokens` | `cache_read_input_tokens` | `cachedContentTokenCount` | `CacheReadTokens` |
| 缓存写 | — | — | `cache_creation_input_tokens` | — | `CacheWriteTokens` |
| 推理 | `completion_tokens_details.reasoning_tokens` | `output_tokens_details.reasoning_tokens` | — | `thoughtsTokenCount` | `ReasoningTokens` |
| 总计 | `total_tokens` | `total_tokens` | — | `totalTokenCount` | `TotalTokens` |

### 6.8 停止原因

| 语义 | OpenAI Chat | OpenAI Responses | Anthropic | Gemini | IR `StopReason` |
|---|---|---|---|---|---|
| 正常结束 | `stop` | `completed` | `end_turn` | `STOP` | `end_turn` |
| 输出上限 | `length` | `incomplete`（max_output_tokens） | `max_tokens` | `MAX_TOKENS` | `max_tokens` |
| 停止序列 | `stop` | — | `stop_sequence` | `STOP` | `stop_sequence` |
| 工具调用 | `tool_calls` | — | `tool_use` | — | `tool_use` |
| 内容过滤 | `content_filter` | `incomplete`（content_filter） | — | `SAFETY` | `content_filter` |
| 其他 | — | `failed` | — | `RECITATION`/`OTHER` | `other` |

---

## 7. APIFormat 选择算法（混调策略）

> 原创设计。目标：给定入站格式与渠道能力面，选出最优出站格式。

```go
// pipeline/select.go
// 输入：入站格式、请求类型、渠道端点列表（支持哪些 APIFormat）、可选的每模型协议覆盖
// 输出：选定的出站格式 + 是否可 passthrough

func SelectOutboundFormat(
    in ir.APIFormat,
    rt ir.RequestType,
    endpoints []Endpoint,        // 渠道能力面（见任务 #13）
    override *ModelProtocol,     // 可选的每模型强制指定
) (out ir.APIFormat, passthrough bool, err error)
```

### 7.1 算法

1. **候选集**：`endpoints ∩ CapableFormats(rt) ∩ (override.APIFormats 若存在)`
   - 若为空 → 返回 `ErrNoCapableFormat`（决策日志记录）
2. **打分**（每个候选）：
   - `+1000`：格式 == 入站格式（**同协议直通**，零转换损耗）
   - `+CoverageScore`：该格式对当前请求字段的**表达能力分**——用 `LossSet` 预估：表达不了的字段越少，分越高（**有损最小化**）
   - `-index`：`override` 中的优先级顺序（越靠前越优）
3. **选最高分**

### 7.2 Passthrough 判定（性能快路径）

满足以下**全部**条件时，跳过 IR 往返，直接透传原始请求体：
- 出站格式 == 入站格式
- 请求类型匹配（均为 chat）
- 无需要改写的字段（模型无需重定向、无格式归一化需求）
- 客户端与上游协议版本兼容

**注意**：passthrough 与 gzip 的交互——直通时保留客户端的 `Accept-Encoding`；转换时必须过滤（见 B-04）。

### 7.3 有损最小化的意义

这是本设计的第二个差异化点。常规网关的协议选择只看"能不能转"，我们看"**转了之后丢多少**"。当渠道同时支持多种协议时，优先选**能完整表达当前请求**的那个，而不是固定的优先级。例：一个带 `cache_control` 的 Anthropic 请求，若渠道同时支持 anthropic 与 openai，应选 anthropic（保住缓存断点）而非 openai（会降级为请求级 `prompt_cache_key`）。

---

## 8. 管线流程（端到端）

### 8.1 Unary 请求

```
1. inboundCodec.DecodeRequest(body, losses)  → irReq          （入站有损记 losses）
2. router.Resolve(...)                       → candidates
3. for each candidate:
     outFormat, passthrough = SelectOutboundFormat(...)
     if passthrough:
        httpResp = transport.Do(rawBody)
     else:
        upBody   = outboundCodec.EncodeRequest(irReq, losses) （出站有损并入 losses）
        httpResp = transport.Do(upBody)
     if httpResp is error-classified-retryable:  continue  （重试预算内）
     irResp = outboundCodec.DecodeResponse(httpResp.Body, losses)
     break
4. clientBody = inboundCodec.EncodeResponse(irResp, losses)
5. settle(irResp.Usage)                       （记账）
6. log(decision_chain, losses)                （有损落日志）
```

### 8.2 流式请求

```
1. inboundCodec.DecodeRequest(body, losses)  → irReq
2. router.Resolve(...)                       → candidates
3. for each candidate:
     outFormat = SelectOutboundFormat(...)
     // 出站侧总是请求 usage（记账需要），客户端是否回显由 StreamOpts 控制
     upBody   = outboundCodec.EncodeRequest(withUsageRequested(irReq), losses)
     httpResp = transport.Do(upBody)
     if retryable: continue
     frames = outboundCodec.DecodeStream(httpResp.Body)
     accounting = tap(frames)                 // 旁路捕获 usage，与是否回显解耦
     inboundCodec.EncodeStream(clientW, frames, StreamOpts{IncludeUsageToClient: irReq.StreamOptions.IncludeUsage})
     break
4. settle(accounting.Usage)                   （来自流尾，天然正确 → 根治 B-02）
5. log(decision_chain, losses)
```

**流式记账的关键设计**：`tap(frames)` 是一个旁路 tee——帧流一边流向客户端，一边被记账器消费。usage 从 IR 帧流中提取，**与客户端格式无关、与上游格式无关**。这从结构上保证了"任何协议对的流式，记账都正确"，根治 B-02。

### 8.3 断流处理（根治 B-05）

- `DecodeStream` 的实现**必须**在底层读取错误时产出 `FrameError` 帧（或让 `errs` 通道返回非 nil）
- 管线规则：
  - **响应头尚未写出** → 把断流当作一次失败尝试，进入重试/failover
  - **响应头已写出**（已有部分内容发给客户端）→ 无法重试；记录 `FrameError` 到决策日志，向客户端发送协议对应的错误帧后关闭

---

## 9. 有损上报如何进入决策日志

`DecisionLog` 增加两个字段（见任务 #19）：
- `api_format`：本次实际使用的出站格式
- `losses`：合并后的 `LossSet`（JSON）

控制台在决策链详情中展示有损记录，例如：
```
⚠ cache_control → prompt_cache_key (部件级断点降级为请求级)
⚠ top_k dropped (目标协议不支持)
```

**这让"转换损伤"第一次变成用户可见的一等数据**，而不是埋藏在代码行为里。

---

## 10. 测试策略

### 10.1 往返测试（每个 codec 必备）

```go
// 伪代码
func TestRoundTrip(t *testing.T) {
    for _, fixture := range loadFixtures("testdata/anthropic/*.json") {
        req, _ := codec.DecodeRequest(fixture, losses)
        out, _ := codec.EncodeRequest(req, losses)
        require.JSONEq(t, canonical(fixture), canonical(out))
        require.Empty(t, losses.Losses, "round trip must be lossless")
    }
}
```

### 10.2 金样夹具（golden fixtures）

`internal/llm/codec/*/testdata/` 下放真实协议样本：
- 纯文本对话
- 带 `cache_control` + `thinking` 的 Anthropic 请求（Claude Code 真实样本）
- 带 `tool_use`/`tool_result` 的多轮工具调用
- 带 `inlineData` 图片的请求
- 流式 SSE 样本（含交错 thinking + text + tool_use）
- 各类错误样本（欠费 400/402/403、限流 429、模型不存在 404）

### 10.3 跨协议矩阵测试

对 4×4 矩阵逐格跑：解码入站样本 → IR → 编码出站 → 断言关键语义保留 + LossSet 符合预期。

### 10.4 有损断言

对**已知有损**的路径，断言 LossSet **恰好包含**预期记录（不多不少）。这防止"意外引入新的有损"和"忘记登记已知有损"两个方向的问题。

---

## 11. 与现有代码的迁移映射

| 现有（将被删除） | 迁移到 |
|---|---|
| `internal/protocol/convert.go`（OpenAI↔Anthropic） | `codec/openaichat` + `codec/anthropic` |
| `internal/protocol/gemini.go`（X→Gemini） | `codec/gemini` |
| `internal/protocol/stream.go`（两套 SSE 转换） | `ir/stream.go` 帧模型 + 各 codec 的 `DecodeStream`/`EncodeStream` |
| `handler.go` 的 `buildUpstreamBody` | `pipeline` + `EncodeRequest` |
| `handler.go` 的 `normalizeOpenAIUpstreamBody`（洗字段） | 删除；模型级输出上限收敛为独立的 `maxtoken` 中间件 |
| `streamSSE` / `parseUsageJSON`（usage 提取） | `pipeline/usage.go` + `tap(frames)` |
| `CountTokensEstimate`（len/4） | 保留为兜底，上游支持时优先 `/v1/messages/count_tokens` |
| `handler.go` 的 `ClassifyRetry` 分支 | `pipeline/retry.go` + `ir.ErrorType` |

**迁移契约**：现有 20 个测试函数必须保绿或等价迁移为 IR 断言（任务 #12 验收）。

---

## 12. 设计自查：本设计如何根除协议类 Bug

| Bug | 本设计的根除机制 |
|---|---|
| B-01 字段静默丢失 | `Extra` 逃生舱保留未建模字段 + `LossSet` 强制登记丢弃 |
| B-02 流式 usage 恒 0 | 出站强制请求 usage + `tap(frames)` 旁路记账，与客户端格式解耦 |
| B-03 图片转换非法 | `Part` 类型化 `Image{Source,MediaType,Data}`，双向均有类型化目标 |
| B-05 SSE 断流静默 | `DecodeStream` 强制错误帧 + 管线断流规则 |
| B-13 流式元数据错误 | `StreamFrame` 携带 ID/Model/Created/PartIndex，帧模型统一处理 |

**结论**：这 5 个 Bug 不是被"修补"，而是被**架构性地消除**——在新结构下，它们对应的错误代码路径根本不存在。

---

## 13. 待评审的开放问题（实现前必须回答）

1. **`Generation.N > 1` 的流式**：多候选流式在 OpenAI 是合法的，但 Anthropic/Gemini 语义不同。初版是否将 `n` 钳制为 1（`LossDowngraded`）？**建议：是，v1 钳制为 1。**
2. **`system` 内联的语义**：OpenAI 的 `system`/`developer` 消息与 Anthropic 的 `system` 字段，在转 Gemini 时是放进 `systemInstruction` 还是首个 user turn？**建议：优先 `systemInstruction`（原生），能力表标注。**
3. **`LossSet` 的体量上限**：超长对话每条消息都可能有 cache 断点，`LossSet` 是否去重（同 Field+Path 前缀合并）？**建议：按 `Field` 去重，保留首次出现的 Path。**
4. **Codex 的 `responses_compact`**：是否纳入 `RequestType` 单独建模？**建议：v1 建模为 `FormatOpenAIResponses` 下的子能力，不单列 RequestType。**

---

## 14. 相关文档

| 文档 | 内容 |
|---|---|
| `02-capability-matrix.md` | 现状能力地图（本文档要改变的"前"状态） |
| `03-roadmap.md` | 待办清单（本文档对应 G-01） |
| `01-architecture.md` | 改造完成后的代码架构（"后"状态，任务 #4） |
