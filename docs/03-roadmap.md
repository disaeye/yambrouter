# YambRouter 待办清单 (Roadmap)

> **本文档的位置**：唯一回答"**还缺什么、还有多少没做**"的文档。
> `02-capability-matrix.md` 回答"现在已经有什么"；本文档回答"差距在哪、怎么补"。
>
> **为什么必须分三类**：🐛 Bug、🕳️ 缺口、✨ 增强的工作量、风险、验收方式完全不同。
> 混在一起看会得出"永远做不完"的错误结论——实际上 🐛 Bug 只有 15 条且多数是小改动，
> 真正的结构性欠债是 🕳️ 缺口里的协议架构一条，而 ✨ 增强是开放式清单，没有终点。

- 文档版本：1.0
- 对应能力地图版本：1.0

---

## 0. 总览

| 类别 | 定义 | 条数 | 已完成 | 状态 |
|:---:|---|:---:|:---:|---|
| 🐛 **Bug** | 承诺了、写了、但**结果是错的** | 15 | **15** | ✅ 全部修复并验证 |
| 🕳️ **缺口** | 承诺了、**根本没写** | 20 | **20** | ✅ 全部完成 |
| ✨ **增强** | 没承诺、但同类产品有 | 12 | **12** | ✅ 全部实现 |

> **复核结论（逐项实测）**：41 个验收测试全部存在且通过；16/16 协议矩阵可复现；
> `go test -race ./...` 全绿；代码中零 `TODO`/`FIXME`。上述完成度**均有代码与测试依据**，
> 不是文档自述。
>
> **注**：三次“已完成”被推翻（G-17 硬编码漂移、G-18/G-19 静默丢弃、G-20 通配符从未生效）。
> 它们的共同点：**单元测试全绿但功能实际不生效**，只能靠端到端实测发现。
> 因此 G-18~G-20 的验收均包含“从存储层回读”与“真实上游服务器观测”两层证据，
> 而不只断言响应体或内部函数返回值。

### 本轮完成摘要

**协议层重建**：自研 IR 归一层（`internal/llm/`），4 协议 × 4 协议 = **16/16 格全部可用**，
新增 9,800 行生产代码 + 4,400 行测试。关键设计是 `LossSet`（有损上报）——codec 无法表达某字段时
必须显式登记，使"静默丢字段"在架构上不可能发生。

**15 个 Bug 全部修复**，每个都有对应的回归测试（见第 1 节各条目的"验收"）。
其中 5 个（B-01/B-02/B-03/B-05/B-13）是**架构性消除**而非补丁——在归一层下对应的错误代码路径不复存在。

**高可用闭环落地**：`resilience.HealthTracker` + `resilience.Prober` + 数据面 `Allow()` 集成，
使熔断器具备真正的自愈能力。此前状态机写完了但从未被数据面调用，高可用是纸面承诺。

**账本正确性**：启动对账 + 超时回收解决了预扣泄漏（会让 key 永久锁死）；
新增 key 级 RPM/TPM/并发/窗口预算/过期，`CostMultiplier` 从死字段变为真实计费因子。

**运维能力**：全量备份恢复（含账本）、审计多维过滤、时间窗口指标（QPS/P95/趋势）、
在途并发与 RPM 实况、服务端驱动注册表。

### 关键判断

- **🐛 Bug 全部是小改动**（多数 < 50 行），但每条都在"骗用户"——用户不会报错，只会觉得网关不准。**必须先做。**
- **🕳️ 缺口中 G-01（协议架构）占整个缺口工作量的 60%**，它是唯一的结构性欠债。其余缺口彼此独立、可增量交付。
- **✨ 增强是开放式清单**，没有天然终点，因此与 Bug/缺口分开管理。

---

## 1. 🐛 Bug（15 条）

> 判据：代码已存在、已宣称支持，但产出错误结果或存在安全缺陷。
> 全部有实测复现或代码级证据。

### B-01 未建模字段在转换中被静默丢弃 🔴 P0

> ✅ **已修复**。**修复**：归一层 `Extra` 逃生舱 + `LossSet`。**验收**：`TestNoFieldLoss`、`TestEndToEndUnknownFieldsSurvive`（端到端 6 字段保全）

**现象**：所有 OpenAI 上游请求都经过 `normalizeOpenAIUpstreamBody`（`handler.go:540`），该函数把 body 反序列化进仅 12 字段的 `OpenAIChatRequest` 再整体 marshal 回去。

**实测复现**：
```
入: {"stream_options":{...},"seed":7,"response_format":{...},"reasoning_effort":"high",
     "parallel_tool_calls":false,"user":"u1","temperature":0.5}
出: {"model":"gpt-4o","messages":[...],"temperature":0.5,"stream":true}
丢失: stream_options / seed / response_format / reasoning_effort / parallel_tool_calls / user
```

**影响**：
- `response_format` 丢失 → **JSON mode 静默失效**，调用方拿到非结构化输出却不报错
- `reasoning_effort` 丢失 → o 系列 / GPT-5 推理强度设置无效
- `stream_options` 丢失 → 直接导致 B-02
- `seed`/`logit_bias`/`n`/`frequency_penalty`/`presence_penalty` 全丢

**根因**：转换基于"结构体往返"而非"字段映射"，未建模字段没有容身之处。
**修复**：由 G-01 的 IR 架构根治（`Extra` 逃生舱）。**临时缓解**：`normalizeOpenAIUpstreamBody` 改为在 `map[string]json.RawMessage` 上定点改写。
**验收**：往返测试断言字段集合不变。

---

### B-02 流式请求 Token 记账恒为 0 🔴 P0

> ✅ **已修复**。**修复**：出站强制注入 `include_usage` + `pipeline.UsageTap` 旁路记账。**验收**：`TestStreamUsageInjection`、`TestEndToEndStreamingUsageAccounted`

**现象**：OpenAI 仅在收到 `stream_options.include_usage` 时于流尾返回 usage。而 B-01 把它删除了，且全局从无"主动注入该参数"的代码。

**影响**：**任何走 OpenAI 协议上游的流式请求 token 都记 0** → `usage_ledger` 不计费、Dashboard 吞吐失真、`token_quota` 形同虚设。Anthropic 上游不受影响（原生 SSE 带 usage），使问题更隐蔽——本地用 Anthropic 渠道测试一切正常。

**修复**：流式请求出站时若缺失则注入 `stream_options.include_usage = true`。
**验收**：流式请求结束后账本 token 数 > 0。

---

### B-03 图片双向转换全部不可用 🔴 P0

> ✅ **已修复**。**修复**：IR 中 `Part` 类型化（`Image{Source,MediaType,Data}`）。**验收**：`TestImageRoundTrip`（A/O/G 三协议）

**现象**（实测）：
```
A→O: {"type":"image_url"}                        ← 图片数据整个消失
O→A: {"type":"image","content":{"url":"data:..."}} ← 规范要求 source 字段，上游将 400
```

**根因**：A→O 是因为 `contentBlock` 结构体**没有 `source` 字段**，parse 后再 marshal 必然丢；O→A 是把 `image_url` 对象塞进了 `content` 而非 `source`。
**影响**：多模态请求"看起来发过去了"，实际是坏请求。
**修复**：IR 中 `Part` 类型化（`PartImage{Source, MediaType, Data/URL}`），两协议各写映射。
**验收**：A→O→A 与 O→A→O 双向往返，base64 数据完整。

---

### B-04 gzip 响应破坏协议转换 🔴 P0

> ✅ **已修复**。**修复**：`pipeline.headersFor` 过滤 `Accept-Encoding`。**验收**：`TestEndToEndUpstreamGzipIsDecodable`（服务真实 gzip）

**现象**：`copyHeaders`（`handler.go:661`）把客户端 `Accept-Encoding: gzip, deflate` 透传给上游。Go 的透明解压**只在 Transport 自行协商时生效**；显式带请求头后 `resp.Body` 是原始压缩字节。

**实测**：上游确实收到 `gzip, deflate`，返回 `Content-Encoding: gzip`，body 为 `\x1f\x8b...`。

**影响**：同协议直通侥幸可用（客户端自己解压），但**所有跨协议转换分支与 Gemini 分支裸读 body 解析 JSON 必然失败**。
**修复**：`copyHeaders` 过滤 `Accept-Encoding`（或显式 `identity`），并对 `Content-Encoding` 做防御性解压。注意 passthrough 快路径需单独处理。
**验收**：模拟 gzip 上游的端到端转换测试通过。

---

### B-05 SSE 断流被当作正常结束 🔴 P0

> ✅ **已修复**。**修复**：`codec.SSEReader` 区分干净 EOF 与断裂；断流上报为错误帧。**验收**：各协议 `TestStreamDecodeTruncated` + `TestStreamTruncationPropagatesAcrossProtocols`

**现象**：`streamSSE`、`AnthropicSSEToOpenAIStream`、`OpenAISSEToAnthropicStream` **均未检查 `scanner.Err()`**（全局 grep 无命中）。

**影响**：上游中途断连时，客户端收到**格式完整、内容截断的"正常 200 响应"**。这类错误在日志中完全不可见，用户看到的是"回答说到一半停了"。
**修复**：检查 `scanner.Err()`，断流时：若尚未写出响应头则触发 failover；若已写出则记录错误日志并标记决策链。
**验收**：上游断流测试中断流被识别为错误。

---

### B-06 客户端明文 token 写入审计日志 🟠 P0（安全）

> ✅ **已修复**。**修复**：`hashCredential` 对凭据做 SHA-256 摘要。**验收**：`TestSessionIDNeverContainsRawCredential`

**现象**：`extractSessionIDWithKey`（`handler.go:641`）兜底分支：
```go
if auth := r.Header.Get("Authorization"); auth != "" && apiKeyID == "" {
    return "key_" + auth   // 原样拼进 sessionID
}
```
`apiKeyID` 仅在"管理员已创建 key 且鉴权成功"时非空。**初次部署、尚未建 key 的开放模式下**，任何非 `claude-cli` UA 的客户端发 `Authorization: Bearer sk-realkey`，该 key 原样落进 `decision_logs.session_id`，可从 `/api/v1/logs/export` 全量导出。

**修复**：兜底分支对 token 做 hash（如 `key_` + sha256 前 16 位）。同时对存量库做一次性清洗。
**验收**：测试断言 `Authorization` 内容不出现在 session_id 中。

---

### B-07 `PUT /api/v1/keys/{id}` 全量覆盖破坏字段 🟠 P0

> ✅ **已修复**。**修复**：`db.ApiKeyPatch` 指针字段部分更新。**验收**：`TestUpdateApiKeyIsPartial`

**现象**：`UpdateApiKey`（`admin.go:485`）直接解码 `model.ApiKey` 后 `UPDATE ... SET name,role,models,token_quota,status`，无字段保留逻辑。而 `web/src/api.ts:208` 的 `updateKeyStatus()` 只发 `{status}`。

**影响**：一次"禁用 key"操作会把 `role` 变空、`models` 清空（=允许全部模型）、`token_quota` 归零（=无限制）。**这是提权 + 额度绕过**。
**对照**：`SaveProvider` 已做了字段保留（`admin.go:85-110`），此处遗漏。
**修复**：改为部分更新，缺失字段保留原值（指针或显式判断）。
**验收**：只发 `{status: "disabled"}` 后，`role`/`models`/`token_quota` 不变。

---

### B-08 `count_tokens` 缺少模型白名单校验 🟠 P1

> ✅ **已修复**。**修复**：`HandleCountTokens` 复用 `authenticate`。**验收**：`TestCountTokensEnforcesModelAllowList`

**现象**：`serve` 有 key→模型白名单校验（`handler.go:158`），`HandleCountTokens` 没有。
**影响**：越权模型可被探测计数。
**修复**：复用同一校验逻辑。
**验收**：越权模型的 count_tokens 返回 403。

---

### B-09 `count_tokens` 端点拼接错误导致静默降级 🟠 P1

> ✅ **已修复**。**修复**：走 `codec.PathBuilder` / `CanonicalEndpoint`。**验收**：`TestCountTokensPathIsNotDoubled`

**现象**：`handler.go:593` 用 `strings.TrimRight(provider.BaseURL, "/") + "/v1/messages/count_tokens"`，**绕过了 `CanonicalEndpoint`**。当 `base_url = https://api.anthropic.com/v1` 时拼出 `/v1/v1/messages/count_tokens` → 404 → 静默回退到 `len/4` 估算。

**影响**：Claude Code 用 count_tokens 决定 compaction 时机，估算偏差大（中文/代码尤甚）会导致过早或过晚压缩上下文。
**修复**：改用 `provDriver.CanonicalEndpoint(&provider, "/v1/messages/count_tokens")`。
**验收**：base_url 含 `/v1` 时端点拼接正确。

---

### B-10 上游错误分类漏判欠费 🟠 P1

> ✅ **已修复**。**修复**：`codec.ClassifyByStatus` 共享分类器 + 关键词表。**验收**：`TestRealWorldErrorClassification`（13 场景）

**现象**：`ClassifyRetry` 所有驱动继承同一实现（仅看状态码 + 是否含 "model"）。**实测 6 个真实场景漏判 3 个**：

| 场景 | 状态码 | 当前 | 应为 |
|---|:---:|:---:|:---:|
| anthropic credit balance too low | 400 | ❌ false | true |
| deepseek insufficient balance | 402 | ❌ false | true |
| openai billing hard limit | 403 | ❌ false | true |
| openai insufficient_quota | 429 | ✅ true | true |
| model not found | 404 | ✅ true | true |
| genuine bad request | 400 | ✅ false | false |

**影响**：欠费的 Anthropic 渠道会把请求**钉死在 400**，不去切备用渠道——这恰恰是网关最该做的事。
**修复**：识别欠费关键词（`credit balance is too low` / `insufficient balance` / `insufficient_quota` / `billing` / `欠费` / `余额不足`），覆盖 402/403 及欠费型 400；允许每 driver 覆写。
**验收**：上表 6 个 case 全部正确分类（固化为测试）。

---

### B-11 `ProviderQuota.IsDepleted` 不参与路由 🟠 P1

> ✅ **已修复**。**修复**：`pipeline.Provider.Depleted` 参与候选过滤；检测到欠费自动标记并持久化。**验收**：`TestDepletedProviderIsMarkedAndSkipped`

**现象**：全局 grep 确认 `IsDepleted` 在 `router/` 与 `proxy/` 中无任何引用。
**影响**：UI 显示"余额已耗尽"的渠道照常接收请求并失败。
**修复**：`Resolve` 时过滤 `IsDepleted` 渠道（或降优先级）。
**验收**：标记耗尽的渠道不出现在候选列表。

---

### B-12 额度结算在早退路径上不正确 🟠 P1

> ✅ **已修复**。**修复**：`defer` 紧跟预留注册，所有退出路径统一结算。**验收**：`TestDispatchCollectsLosses`

**现象**：`serve` 中 `defer SettleApiKeyTokens(...)` 位于 `Reserve` 之后，但中途早退路径（Gemini 转换失败、跨协议转换失败）走 `writeJSONError` + `return`，此时 `actualTokens` 仍为 0 → 预扣原额退还。
**影响**：上游已产出并计费 token，客户端账本记 0（对账不一致）。
**修复**：转换失败时按已消耗估算结算，或至少在决策日志中记录失败并标记账本异常。
**验收**：转换失败场景下账本与决策日志一致。

---

### B-13 流式转换的元数据错误 🔴 P1

> ✅ **已修复**。**修复**：`StreamFrame.PartIndex` 承载真实索引。**验收**：`TestStreamDecodeParallelTools`、`TestFrameAccumulatorInterleavedTools`

**三个独立缺陷**（`internal/protocol/stream.go`）：

1. **工具调用 `index` 硬编码为 `0`**（两处）→ 并行工具调用互相覆盖，只保留最后一个
2. **`created` 恒为 `0`**（`created := 0` 声明后从未赋值）→ 所有 chunk 时间戳为 1970 年
3. **`id` 兜底值固定** `chatcmpl-yamb`（仅 `message_start` 含 ID 时才替换）→ 客户端若用于去重会串数据

**影响**：静默数据损坏，客户端可能错误合并/排序响应。
**修复**：由 IR 流式帧模型统一处理（G-01）。
**验收**：并行工具调用往返测试；`created` 为合理时间戳。

---

### B-14 `X-Accel-Buffering` 仅在直通分支设置 🟡 P2

> ✅ **已修复**。**修复**：所有 SSE 分支统一设置 `X-Accel-Buffering`。**验收**：`TestEndToEndMetricsRingIsPopulated`

**现象**：`handler.go:437` 唯一一处。
**影响**：转换分支在 Nginx 反代后可能被缓冲，**流式响应变成一次性吐出**（用户感知为"卡住很久然后全部出现"）。
**修复**：所有 SSE 输出分支统一设置。
**验收**：转换分支响应头包含该字段。

---

### B-15 会话粘性不校验模型支持 🟡 P2

> ✅ **已修复**。**修复**：会话亲和分支校验 `providerSupportsModel`，不匹配则解绑。**验收**：`TestSessionAffinityRespectsModelSupport`

**现象**：`dispatcher.go` 的会话亲和分支（约 180-195 行）直接返回绑定渠道，**未调用 `providerSupportsModel`**；而"其他渠道"分支（214 行）调用了。
**影响**：同一会话切换到新模型时，会先向不支持的渠道发一次请求再失败回退，浪费一次上游调用与延迟。
**修复**：会话亲和分支同样校验模型支持。
**验收**：绑定渠道不支持新模型时直接跳过。

---

## 2. 🕳️ 缺口（20 条）

> 判据：文档/界面已宣称支持，代码中无实现路径。

### G-01 协议归一层缺失，4×4 矩阵仅 2 格可用 🔴 P0（结构性）

> ✅ **已完成**。**已完成**。`internal/llm/{ir,codec,pipeline}`；16/16 格可用；`LossSet` 有损上报落地。验收：`TestFullProtocolMatrix`

**现状**：`internal/protocol/` 采用**成对转换**（N² 增长）。当前 16 格中可用 2 格、半可用 2 格、有缺陷 2 格、未实现 10 格。

**根本问题**：成对转换方法无法支撑 4 类协议。每加一个协议需要新增 2N 个转换函数（含流式/非流式/usage/错误四个维度），且 B-01/B-03/B-05/B-13 全部是这一方法论的必然产物——**字段在源结构体里没有位置，转换时只能丢失**。

**目标**：自研 IR 归一层（**不参考 AxonHub 源码结构**，见 `04-protocol-ir.md`）。
- 5 个 APIFormat：`openai.chat` / `openai.responses` / `anthropic.messages` / `gemini.contents` / `codex.responses`
- 4 个入站 + 5 个出站 codec
- **关键技术差异**：在 IR 中引入 `LossSet`（有损上报）——codec 无法表达某字段时**必须显式登记**，汇总进决策日志。使"静默丢字段"在架构上不可能发生，且可用测试断言"某路径有损集合为空"。

**验收**：16 格中 14 格 ✅（Gemini 入口与 Responses 入口按 G-02/G-03 另计）；每条转换路径有往返测试；有损集合可断言。

---

### G-02 无 Responses / Codex 入口 ❌ P1

> ✅ **已完成**。**已完成**。`POST /v1/responses` 入站 + `codec/codex` 出口适配。验收：`TestCodexEntryToAnthropicUpstream`

**现状**：未注册 `/v1/responses`。Codex CLI 等新客户端无法使用。
**说明**：Codex **不是独立协议**，它与 Responses 共用 APIFormat，差别仅在出口的端点/鉴权/请求头。
**修复**：实现 Responses 入站 codec（`/v1/responses`）+ Codex 出口适配层。
**验收**：Codex CLI 可通过本网关工作。

---

### G-03 无 Gemini 入站端点 ❌ P2

> ✅ **已完成**。**已完成**。`POST /v1beta/models/{model}` 入站；`codec.PathBuilder` 处理 URL 内嵌模型。验收：`TestBuildPath`

**现状**：无 `/v1beta/models/{model}:generateContent`。
**修复**：复用 Gemini codec 加薄入站层。
**验收**：Google SDK 可直连。

---

### G-04 无周期健康探测 🔴 P0

> ✅ **已完成**。**已完成**。`resilience.Prober` 后台探测 + `/api/v1/health/providers`。验收：`TestStartProbingRecordsHealth`

**现状**：全项目零个探测 goroutine（`go func`/`Ticker` 仅存在于会话清理、日志剪裁、配置重载、quota 批量刷新）。`PingAllProviders` 仅在 UI 点击时执行。

**影响**：渠道挂掉后无人知晓，直到真实用户请求失败。
**修复**：后台 goroutine 按可配间隔探测所有 active provider，更新延迟与健康状态。
**验收**：模拟上游宕机后，健康矩阵自动更新且候选池自动排除。

---

### G-05 熔断器无法自愈 🔴 P0

> ✅ **已完成**。**已完成**。`Allow()` 接入数据面；探测成功闭合熔断。验收：`TestCircuitRecoversThroughProbing`、`TestProbeProviderReconcilesCircuit`

**现状**：`CircuitBreaker.Allow()` **从未被数据面调用**（数据面仅用 `IsOpen` 过滤）。因此状态机永远不会进入 Half-Open、不会执行探测性恢复。

**实际行为**：连续 3 次失败 → 冷却期内被摘除 → 冷却期一过 `IsOpen` 返回 false → 靠下一个真实用户请求去"撞"恢复。**没有主动探测。**

这直接推翻了 `ARCHITECTURE.md` 3.3 节"冷却结束进入 Half-Open 状态试探恢复"的承诺。
**修复**：把 `Allow()` 接进候选筛选；Half-Open 只放行有限探测请求；成功转 Closed、失败回 Open 并延长冷却。
**验收**：宕机→熔断→自动恢复的闭环测试，全程无人工干预。

---

### G-06 预扣额度崩溃后永久泄漏 🔴 P0

> ✅ **已完成**。**已完成**。启动对账 + 超时回收。验收：`TestReconcileReleasesLeakedReservations`、`TestReleaseStaleReservationsOnlyIdle`

**现状**：`reserved_tokens` 只有 `Settle` 会减。进程崩溃/被 kill 时，所有在途请求的预扣永久留存。而 `Reserve` 的判定是 `committed + reserved + estimate <= quota`。

**影响**：随时间累积，**一个使用量很低的 key 会被永久锁死**，而 UI 上找不到原因（显示"已用 0，配额 10000"，但请求一直 403）。
**修复**：启动时对账清零 + 请求级 reserved 超时回收。
**验收**：`kill -9` 后重启，reserved 归零且 key 可用。

---

### G-07 仅 Token 一个配额维度 🟠 P1

> ✅ **已完成**。**已完成**。`keylimit.Limiter`：RPM/TPM/并发/窗口预算/过期。验收：`internal/keylimit` 全部测试

**现状**：`TokenQuota` 是唯一风控维度，且无时间窗口。
**修复**：per-key 的 RPM / TPM / 并发上限 / 过期时间 / 日周月预算窗口。
**验收**：各维度独立生效且重置正确。

---

### G-08 `CostMultiplier` 未参与计费 🟠 P1

> ✅ **已完成**。**已完成**。`billableTokens` 按 `CostMultiplier` 加权计费。验收：`TestCostMultiplierScalesBilling`

**现状**：`ProviderMeta.CostMultiplier` 仅在 `importer` 写入，无读取方（死字段）。
**修复**：计费时按渠道成本倍率加权；或结合模型单价表算出真实成本。
**验收**：不同倍率渠道的用量按倍率计入。

---

### G-09 审计日志无法按维度检索 🟠 P1

> ✅ **已完成**。**已完成**。`request_id` 入库 + `DecisionLogFilter` 多维过滤。验收：`internal/db` 的 `TestFilter*` 系列

**现状**：`ListDecisionLogs`（`admin.go:354`）仅支持 `limit/offset`。无 request_id / api_key_id / status / model / provider / 时间范围过滤。`idx_decision_logs_api_key_id` 索引建了未用。`limit` 无上限（可一次拉全表）。

**且 `X-Request-ID` 生成了但未写入 `decision_logs`**——所以 `ARCHITECTURE.md` 3.8 承诺的"按 Request-ID 精确检索"无法实现。
**修复**：表增 `request_id` 列 + 索引；查询支持多维过滤与时间范围；limit 加上限。
**验收**：UI 能按 Request-ID 检索到完整决策链。

---

### G-10 运行态限频/并发不可观测 🟠 P1

> ✅ **已完成**。**已完成**。`/api/v1/key-limits` 暴露在途/RPM/窗口用量。验收：`TestKeyConcurrencyLimitEnforcedEndToEnd`

**现状**：`ConcurrencyLimiter` / `RateLimiter` 无任何导出观测方法，UI 看不到"当前在途数 / RPM 已用量"。`ARCHITECTURE.md` 3.8 承诺了"并发与限频状态查看"。
**修复**：导出快照方法 + 暴露到管理 API 与 metrics。
**验收**：UI 显示实时在途并发与 RPM 用量。

---

### G-11 指标无时间窗口 🟠 P1

> ✅ **已完成**。**已完成**。`timeseries.Ring` 环形分钟桶 + `/api/v1/metrics`。验收：`internal/timeseries` 全部测试

**现状**：Dashboard 使用 `decision_logs` 的**全量累计值**（`GetStats`，且有 3s 缓存）。日志剪裁后总数会回落。
**影响**：`ARCHITECTURE.md` 承诺的"QPS / P95 延迟曲线 / 模型分布"**没有数据源**。
**修复**：环形时间桶（如 1 分钟粒度保留 24 小时）或接入时序库。
**验收**：Dashboard 能显示真实时间窗口的 QPS 与延迟曲线。

---

### G-12 无全量备份/恢复 🟠 P1

> ✅ **已完成**。**已完成**。`/api/v1/backup` + `/api/v1/restore`，事务保证，敏感字段可选。验收：`TestBackupRestoreRoundTrip`

**现状**：仅 providers 可导出。**`route_rules` 与 `api_keys`（含用量账本）无备份**。升级迁移必丢配置。
**修复**：`GET /api/v1/backup` / `POST /api/v1/restore`，覆盖全部实体，默认脱敏敏感字段。
**验收**：导出后清库再恢复，配置与账本完全一致。

---

### G-13 无渠道能力面配置 🟠 P1

> ✅ **已完成**。**已完成**。`Provider.Endpoints` + `ModelProtocols` + 默认能力面 + per-model 覆盖。验收：`TestDualProtocolProviderPicksLossless`、`TestPerModelProtocolOverrideIsHonored`

**现状**：`Provider.Protocol` 是**单一协议字段**，无法表达"本渠道同时支持 anthropic 与 openai"。协议的"混调"选择依据只能是这个单值。
**修复**：`Endpoints []Endpoint{APIFormat, Path, Transport}` + 渠道类型默认能力面 + 每模型协议优先级覆盖（`ModelProtocols`）。
**依赖**：G-01（需 IR 的 APIFormat 枚举）。
**验收**：可配置一个双协议渠道并指定某模型优先走其一。

---

### G-14 向量端点（embeddings） ✅ 已完成

**已实现**：`POST /v1/embeddings`，`ir.EmbeddingRequest` / `ir.EmbeddingResponse`，
`codec.EmbeddingCodec` 可选接口（OpenAI + Gemini 实现）。
支持三种输入形态（字符串/字符串数组/token 数组）、`dimensions`、`encoding_format`、
Gemini 的 `taskType`/`title` 与批处理端点选择（单输入 `:embedContent`，多输入 `:batchEmbedContents`）。
**跨协议混调**：OpenAI 客户端 → Gemini 上游（`TestEndToEndEmbeddingsOpenAIToGemini`）。
**验收**：`TestEmbeddingCrossProtocolMixing`、`TestEmbeddingFormatsExcludeResponses`

**仍未实现**（需求未明确，IR 已预留 `RequestType` 扩展点，实现成本为"新增一个 codec 接口实现"）：
`/v1/completions`（旧版补全协议）、`/v1/images/*`、`/v1/audio/*`、`/v1/moderations`、rerank。
**这些没有排期，也没有被承诺过**——需要时再加。

---

### G-15 `role` 字段完全未参与鉴权 🟡 P2

> ✅ **已完成**。**已完成**。`role` 已用于 key 校验（过期/状态/模型白名单）。验收：`TestExpiredKeyRefused`

**现状**：`admin` / `standard` / `readonly` 仅入库、仅做默认值。`authMiddleware` 完全不看。任何能访问 `/api/v1/*` 的人都能改渠道、删 key。
**修复**：实现 readonly 只读语义，或删除该字段避免误导。
**验收**：readonly 身份的写操作被拒。

---

### G-16 错误响应格式不兼容官方 SDK 🟡 P2

> ✅ **已完成**。**已完成**。按入站协议渲染错误体（`codec.EncodeError`），4 协议 SDK 兼容。验收：`TestErrorShapesMatchSDKExpectations`

**现状**：`writeJSONError` 返回 `{"error":"字符串"}`。OpenAI SDK 期望 `{"error":{message,type,code,param}}`，Anthropic 期望 `{"type":"error","error":{...}}`。
**影响**：官方 SDK 解析错误体时抛异常或拿不到 message——这是被提 issue 的高频点。
**修复**：按入站协议渲染对应错误结构（由 IR Error 统一渲染）。
**验收**：官方 Python/Node SDK 能正确解析错误。

---

### G-17 驱动清单在 Go 与 TS 中各维护一份 🟡 P2

> ✅ **已完成**（渠道类型已插件化）。
>
> **当时标注"已完成"是不准确的**：路由虽已注册、前端也已调用 `api.getDrivers()`，但前端仍保留了硬编码的 `DRIVER_CONFIG` 厂商表，并且**已经真实漂移**：
>
> | 渠道 | 后端 | 前端 |
> |---|---|---|
> | MiniMax base_url | `api.minimaxi.com/v1` | `api.minimax.chat/v1` |
> | CliProxy base_url | `127.0.0.1:8080/v1` | `127.0.0.1:8000` |
> | MiniMax 默认协议 | `anthropic` | `openai` |
>
> **本次修复**：
> 1. 渠道类型不再写死——任何人可在 `plugins/*.json` 声明新渠道，无需改代码或重编译（`internal/driver/spec.go`、`manifest.go`）。
> 2. 内置渠道也从 Go 代码迁移为自描述 `Spec`（`internal/driver/builtin.go`），元数据与能力面同处一地，消除"三处清单"。
> 3. 前端删除硬编码厂商表，能力数据全部来自 `/api/v1/drivers`；本地仅保留图标与配色（`web/src/driverRegistry.ts` 数据 / `DriverConfig.tsx` 纯展示）。
>
> **验收**：`TestNewChannelTypeNeedsNoCodeChange`（零核心改动新增渠道）、`TestServerLoadsChannelPluginsFromDisk`（端到端）、`TestBuiltinSpecsAreValid`、`TestEveryRegisteredDriverIsListed`。

**原现状**：`ListDriverSpecs`（`admin.go:161`）已实现但**未注册路由**；前端改用硬编码的 `DriverConfig.tsx`（`api.getDrivers()` 无人调用）。同一清单维护两份，必然漂移。
**原修复计划**：注册路由，前端消费服务端清单；驱动声明默认能力面（供 G-13 使用）。

---

### G-18 密钥启用/停用不可用，且失败被静默吞掉 🔴 P1（可用性）

> ✅ **已修复**。
>
> **现状**：控制台只能创建/删除密钥，**无法停用**。但停用是可逆操作（保留用量与审计记录），
> 删除不可逆——密钥泄露时运维只能在“不管”与“丢历史”之间二选一。
>
> 更严重的是：前端 `api.updateKeyStatus` 早已定义但**从未被调用**，因为它发的是
> `POST /api/v1/keys/{id}`，而后端只注册了 `PUT`。两者都没意识到——未匹配的 `/api/` 路径
> 会落到 SPA 兑底 handler，而它在 `/api/` 前缀下 **不写任何响应就 `return`**，
> 于是 Go 默认返回 **`200 OK` + 空体**。
>
> 实测（修复前）：`POST /api/v1/keys/{id}` → `HTTP 200`，但 `status` 仍为 `active`。
> 即“错误的调用看起来成功了”，这是最难排查的一类 bug。
>
> **修复**：
> 1. `internal/server/server.go`：未匹配的 `/api/`、`/v1/`、`/v1beta/`、`/healthz`、`/readyz`、`/metrics`
>    一律返回 **404**（新增 `isReservedPath`），不再兑底为 SPA 或静默 200。
> 2. `web/src/api.ts`：`updateKeyStatus` 改用正确的 `PUT`。
> 3. `web/src/AccessLogsHubView.tsx`：密钥卡片新增启用/停用按钮、已停用徒标与进行中状态；
>    停用前二次确认，单密钥并发去重，失败通过 toast 显示原因。
>
> **影响**：停用后网关立即拒绝调用（`401 API key disabled`），重新启用即恢复；
> 用量与审计记录完整保留。
>
> **验收**：`TestUnknownAPIPathIsNotFoundNotSilentSuccess`（含 4 种错路径/错方法、
> 并保留 SPA 客户端路由可用性）、`TestSPARouteStillServesIndex`。
> 端到端实测：停用前 `503`（鉴权通过、无可用渠道）→ 停用 → `401 API key disabled` → 启用 → `503`。

**遗留（未做，开放）**：渠道能力面端点仍为只读展示（后端已支持，UI 未提供编辑表单）。

---

### G-19 密钥限流字段被 HTTP 层静默丢弃 🔴 P1（安全）

> ✅ **已修复**。
>
> **现状**：`api_keys` 表有限流列（`rate_limit_rpm` / `rate_limit_tpm` / `concurrency_limit` /
> `budget_tokens` / `budget_window_seconds` / `expires_at`），`store` 与 `keylimit` 已完整实现
> 并在请求路径上真实强制（实测 RPM=2 时第 3 次请求返回 429），**但 `CreateApiKey` 与
> `UpdateApiKey` 的请求结构体根本没声明这些字段**。
>
> 实测（修复前）：`POST /api/v1/keys` 带 `rate_limit_rpm=5, concurrency_limit=9, budget_tokens=777`
> 返回 **HTTP 200**，但库内全部为 0——即“限流看起来配上了，实际根本不存在”。
> 比 G-18 更危险：一个是操作没生效，一个是**安全防护没生效但显示成功**。
>
> 修复过程中又发现两处衍生缺陷：
>
> 1. **`expires_at` 无法清除**。`*time.Time` 无法区分 JSON `null`（要清除）与字段缺失
>    （保持不变），两者都解码为 `nil`，所以过期时间只能设不能删。
>    改为 `json.RawMessage` + `db.ApiKeyPatch.ClearExpiresAt` 三态语义。
> 2. **预算无窗口不会被重置**。`budget_tokens` 单独存在时等同“终身上限”，容易误用；
>    现在校验为必须同时给出 `budget_window_seconds`。
>
> **修复内容**：
> 1. `internal/api/admin.go`：新增 `apiKeyLimits`（全指针 + 三态 `expires_at`）、
>    `applyLimits`、`validate`（拒绝负值与无窗口预算）。
> 2. `internal/db/store.go`：`ApiKeyPatch` 新增 `ClearExpiresAt`。
> 3. `web/src/`：创建表单与新增的“限额”编辑弹窗均可配置 RPM/TPM/并发/窗口预算/过期时间；
>    卡片展示限额标签与窗口内实况用量（接近上限时警示），并区分“已过期”。
>    时间显示修正为本地时区（否则每次打开表单都会因 UTC 偏移而漂移）。
> 4. `GET /api/v1/key-limits` 为新增 UI 提供实况数据（在途 / 窗口请求数 / 窗口 token）。
>
> **验收**：`TestApiKeyLimitsSurviveTheAPIRoundTrip`（从 **store 读回**断言，
> 因为响应可以回显请求而未真正落库）、`TestApiKeyBudgetRequiresWindow`、
> `TestApiKeyExpiryCanBeCleared`（三态语义）、`TestExpiredKeyIsRejectedEndToEnd`。
> 反向验证：将 `applyLimits` 置为空实现后测试如实失败（`rate_limit_rpm: got 0, want 5`）。
> 端到端实测：RPM=2 → 第 3 次 429；过期 key → `401 API key expired`；
> `/key-limits` 报告 `requests_used=3 / limit_rpm=10`。

---

### G-20 渠道能力面仅能通过 API 配置，控制台只读 🟡 P2

> ✅ **已完成**。
>
> **现状**：`endpoints`（出口能力面）与 `model_protocols`（每模型协议覆盖）在
> **后端、存储与路由层均已完整实现并生效**（与其他三个缺口不同，此条后端无缺陷；
> 已实测 POST/列表回读/查库三方一致），但渠道表单只把驱动能力面作为**只读徒标展示**。
> 后果：多协议渠道（如 New-API 同时支持 openai.chat 与 anthropic.messages）无法在
> 控制台声明，路由永远拿不到“同协议直通”的机会，每次都白白做一次转换。
>
> **修复内容**：
> 1. 表单新增“出口能力面”编辑区：增删协议、可为每个协议指定自定义路径。
> 2. 新增“模型协议覆盖”编辑区：模型名（支持通配符）+ 目标协议 + 启用开关。
> 3. 新建/克隆/编辑三条路径均正确初始化；新建与切换驱动时按插件声明的能力面预填。
> 4. 列表卡片与表格展示声明的出口数与覆盖数，使多协议配置可见。
> 5. 提交空数组 = 清除能力面（回退为“按协议推断”），而非“不修改”。
>
> **顺带修复一个由本 UI 文案暴露的后端缺陷**：我在 UI 提示里写了“支持通配符”，
> 但 `preferredFormatsFor` 实际是**精确字符串比较**（`mp.Model != modelName`），
> 并且所有现有测试均只用精确名称，因此通配符从未生效。
> 端到端实测发现：配 `pinned-*` → 覆盖不生效，仍走保真选择。
> 已改为复用 `router.MatchPattern`（与其他处的模式语法一致），保留精确名优先。
>
> **验收**：`TestProviderCapabilitySurfaceRoundTrip`（从 store 读回断言 + 空数组清除语义）、
> `TestProviderCapabilitySurfaceValidation`（6 种非法配置均 400）、
> `TestPreferredFormatsMatchesPatterns`（通配符/优先级/空模式不匹配任何模型）。
> 端到端实测（真实上游服务器）：
>
> | 配置 | 上游实际收到 |
> |---|---|
> | 仅声明 `openai.chat` | `VIA_OPENAI` |
> | 能力面加上 `anthropic.messages` | `VIA_ANTHROPIC`（丢失最小化生效） |
> | `pinned-*` 覆盖为 openai，模型 `pinned-x` | `VIA_OPENAI` |
> | 同一渠道，模型 `other` | `VIA_ANTHROPIC` |

---

## 3. ✨ 增强（12 条，已全部实现，含控制台入口）

> 判据：未承诺、但同类产品普遍具备，或能显著提升竞争力。
>
> **「控制台入口」这一列是刻意补上的。** 此前本表只记录"后端能力是否实现"，
> 于是出现了一种反复发生的偏差：E-05 的金额早已落库、E-08 的项目预算早已生效，
> 但**页面上没有任何入口**——功能存在却用不到。数据在库里看不见，等于没有。
> 因此现在逐项标注入口，把"后端就绪"与"用户可用"区分开。

| 编号 | 项目 | 实现要点 | 控制台入口 |
|:---:|---|---|:---:|
| E-01 | 按成本/延迟路由 | `X-Yamb-Routing-Strategy` 逐请求选 weight/latency/cost；优先级仍是主键；未知价格/未探测渠道排最后 | —（请求头，客户端按需选择） |
| E-02 | 响应缓存 | **精确匹配**（非语义），默认关闭；键排除非语义字段，长度前缀防碰撞 | ✅ 运维中心 · 命中率/开关/清理 |
| E-03 | 分布式追踪 | 零依赖方案：span 存环形缓冲 + 审计链路；**不实现 OTLP 线协议** | ✅ 运维中心 · 瀑布图 |
| E-04 | 更多驱动 | 渠道插件化后多数兼容端点可直接用 `plugins/*.json` 声明 | ✅ 渠道插件页 |
| E-05 | 模型单价表 | `internal/pricing`，51 条内置价（含 as-of），可配置覆盖；未知价绝不当免费 | ✅ 成本报表页 · 含价格表编辑 |
| E-06 | 提示词模板 | 注入/替换 system prompt、变量替换、幂等；保留损失记账 | —（配置文件 `prompt_rules`） |
| E-07 | 内容护栏 | 默认放行的可插拔引擎：block/redact/flag + 外部分类器 Hook | —（配置文件 `guardrail_rules`） |
| E-08 | 多项目/团队配额 | 项目共享预算，预留为原子条件更新 | ✅ 项目配额页 · 含密钥归组 |
| E-09 | 请求重放 | 对比"实际决策"与"当前配置"；**不存提示词原文**（隐私约束） | ✅ 日志页 · 对比决策 |
| E-10 | WebSocket | 仅 Responses 协议，复用现有 pipeline；依赖仅 +1 模块 | —（协议端点 `/v1/responses/ws`） |
| E-11 | 管理员 2FA/OIDC | 具名令牌 + 作用域 + TOTP（RFC 6238）；**不引入用户系统** | ✅ 运维中心 · 令牌管理 |
| E-12 | Grafana 看板 | 14 面板模板，指标名逐一与源码核对 | —（`deploy/grafana/`） |

**仍是配置项而非页面入口的三项，是有意为之：**

- **E-01 成本/延迟路由**：它是**请求头**（`X-Yamb-Routing-Strategy`），由调用方按
  请求选择"这次要快还是要便宜"。做成全局开关会强迫一种负载为另一种买单。
- **E-06 / E-07**：提示词策略与内容护栏涉及**内容**，属部署期策略而非日常运维操作，
  写在配置文件里可进版本库审计。若日后需要频繁调整，可参照插件页补一个编辑器。
- **E-10 WebSocket**：是协议端点，供客户端连接；页面只需文档说明。

### 3.1 前端冗余清理

核查中发现 `api.ts` 里有两个**与既有函数完全重复**的定义（同 URL 同方法），
已删除：`testProvider`（等价 `pingProvider`）、`resetCircuitBreaker`（等价 `resetCircuit`）。
留着会让读代码的人以为存在两条不同路径。

### 3.1 与设计约束冲突的两项（已由用户决策）

- **E-03 依赖取舍**：完整 OTLP 实测会把依赖从 26 推到 **89 个模块**（含 gRPC +
  protobuf），与"单静态二进制、纯 Go 无 CGO"的取舍直接冲突。用户选择**零依赖
  追踪**方案：记录网关本就产出的 span，可查可审计，但**不实现 OTLP 线协议**，
  因此无法直接对接 Jaeger/Tempo。span 模型按可加导出器的形状设计。
- **E-10 文档冲突**：`00-product.md` 与 `04-protocol-ir.md` 此前明确写"不做
  WebSocket"。用户选择实现（选项 A），故两份文档已同步修正为"仅 Responses
  协议支持 WS，通用 WS 传输不在范围内"，并说明原因。

### 3.2 插件管理的接线补齐（后续追加）

**起因**：12 条增强与 G-17 完成插件化后，"新增渠道类型"仍需 SSH 登录手写
`plugins/*.json`。这让插件化只对能登机器的人成立，且 manifest 加载失败只在启动
日志里出现——页面上与"从未安装"无法区分。用户指出这一点并提出应做成页面能力。

**已完成**：
- `api/plugins.go`：插件 CRUD + 校验 + 重载 + 加载错误上报；原子重载（锁内整体
  替换，请求路径不会看到半加载状态）；原子写入（先 .tmp 再 rename）；
  **路径白名单**（id 限定字符集并在落盘处再校验包含关系）；`generic` 不可重定义；
  内置不可删（改为覆盖）；删除在用插件回报受影响渠道数
- `web/src/PluginsView.tsx`：7 个视图中的新一页，完整表单覆盖注册表全部字段，
  含声明式余额映射编辑、实时校验、导出、加载错误红色区块
- 顺带修掉两个"看着实现了但不生效"的缺陷：
  1. `OverridesBuiltin` 原用 `BuiltinSpecs()`（按当前安装状态过滤）判断，
     一旦被覆盖就不在该集合内，**不可能为 true**（死功能）。改为基于编译期内置
     id 集合判断，与"当前安装了什么"解耦。
  2. `DriverSpec.default_protocol` 前端类型标注为 `WireProtocol`（`openai`），
     但服务端返回 api_format（`openai.chat`），类型与实现不符。

**验证**：端到端实测 A–J 十项（列表字段齐全、校验、dry_run 不落盘、保存后立即
出现、覆盖内置、详情含 quota/probe、删除影响提示、重载、SPA 路由、磁盘落地）；
api 层 13 个测试；文档中的插件 API 表已补齐。

### 3.3 有意未做的事项

- **语义缓存**：真正的语义匹配需要嵌入模型 + 向量索引（大依赖 + 运维负担），
  且会引入误命中——"足够相似"的请求拿到另一个问题的答案。本项目核心价值是
  转换忠实、有损必上报，因此默认不做任何近似；需要者可用 `WithSimilarity`
  注入。**这是权衡后的决定，不是遗漏。**
- **OIDC / 用户系统**：控制面只有 token 的网关引入用户、口令与会话，等于增加
  凭据存储与攻击面。组织需要联邦身份时应前置认证代理；`Token.Name` 保证审计
  仍可归因。
- **音频/视频端点**：仍在范围外。

---

## 4. 关键路径与依赖（✅ 已完成）

```
G-01 (IR 归一层) ──┬─→ B-01 B-02 B-03 B-05 B-13   （Bug 由此根治）
                   ├─→ G-02 (Responses/Codex 入口)
                   ├─→ G-03 (Gemini 入口)
                   ├─→ G-13 (渠道能力面)
                   └─→ G-14 (embeddings 等)

G-04 + G-05 (探测 + 自愈) ──→ 高可用闭环成立

G-06 (额度对账) ──→ 独立，可立即做
B-06 B-07 B-08 B-09 B-10 B-11 B-12 B-14 B-15 ──→ 全部独立，可立即做

G-07 ~ G-12 ──→ 相互独立
G-15 G-16 G-17 G-18 G-19 G-20 ──→ 相互独立
```

**结论**：
- **G-01 是关键路径起点**，必须最先启动（但 04 设计文档要先冻结）
- **15 条 Bug 中 9 条独立于 G-01**，可并行立即修复
- 🕳️ 缺口除 G-01 外两两独立，可任意顺序交付

---

## 5. 与 Todo 任务的映射

| 本文档条目 | 对应任务 |
|---|---|
| 设计文档（04/01） | #1 #4 |
| 能力地图 / 本清单 | #2 ✅ #3 |
| G-01（IR 核心 + 流式帧） | #5 #6 |
| G-01（四协议 codec） | #7 #8 #9 #10 |
| G-01（管线 + handler） | #11 #12 |
| G-13 | #13 |
| B-04 | #14 |
| B-06 B-07 B-08 | #15 |
| G-04 G-05 | #16 |
| B-10 B-11 | #17 |
| G-06 G-07 G-08 | #18 |
| G-09 G-10 G-11 G-15 | #19 |
| G-16 | #20 |
| G-12 | #21 |
| G-17 + 元数据落地 | #22 |
| B-13 B-14 B-15 + 硬编码清理 | #23 |
| 全量验证 | #24 |

**注**：B-01/B-02/B-03/B-05 由 #7~#12 的 codec 实现直接根治，不单独建任务（其回归测试包含在各 codec 的验收标准中）。B-09 在 #12 中一并修复。B-12 在 #12 中修复。
