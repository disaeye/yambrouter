# YambRouter 代码架构

> **纪律**：本文档只描述**代码中已存在**的东西，每条都带包路径与入口符号。
> 想写但未实现的，一律进 `03-roadmap.md`。
> 产品愿景见 `00-product.md`，能力清单见 `02-capability-matrix.md`。

- 文档版本：2.0（归一层重构后）
- 代码规模：21,494 行生产 Go + 11,958 行测试 + 4,771 行前端 TypeScript

---

## 1. 分层与包职责

```
cmd/server/            进程入口：配置加载、信号处理、优雅退出
internal/
├── config/            JSON 文件 + 环境变量配置，SIGHUP 热重载
├── server/            HTTP 路由装配、中间件（CORS/Admin 鉴权）、生命周期
├── llm/               ★ 协议归一层（本项目的核心）
│   ├── ir/            协议无关中间表示：类型、枚举、能力表、LossSet、流式帧
│   ├── codec/         线协议编解码器
│   │   ├── anthropic/   anthropic.messages
│   │   ├── openaichat/  openai.chat
│   │   ├── gemini/      gemini.contents
│   │   ├── responses/   openai.responses
│   │   └── codex/       responses 的传输变体（端点/鉴权/头）
│   └── pipeline/      编排：协议选择、重试预算、usage 记账、模型限制
├── proxy/             数据面：鉴权、配额、路由调用、响应回写、审计
├── router/            候选解析：模式匹配、优先级、权重、会话亲和
├── driver/            厂商驱动：端点纠偏、鉴权头、健康探测、余额查询
├── transport/         连接池隔离：按 provider 的 http.Client 与代理
├── resilience/        熔断器、并发限制、滑动窗口限频、健康探测
├── keylimit/          按 key 的限流与预算（内存记账）
├── timeseries/        时间窗口指标环形缓冲
├── db/                SQLite 持久化：CRUD、账本、备份恢复、日志过滤
├── api/               控制面 REST handler
├── metrics/           Prometheus 文本导出
├── importer/          外部配置导入（5 种源格式）
├── session/           会话亲和内存存储
└── model/             领域模型（Provider/ApiKey/RouteRule/DecisionLog）
```

---

## 2. 一条请求的完整生命周期

以"Claude Code 客户端 → OpenAI 上游"为例，标注每一步的入口符号。

```
1. server.go: mux "POST /v1/messages" → proxy.Handler.HandleMessages
2. handler.go: serve()                         ← 数据面主流程
   ├─ ExtractOrGenerateRequestID()             生成/透传 X-Request-ID
   ├─ io.ReadAll(MaxBytesReader(16MB))         读取请求体
   ├─ inCodec.DecodeRequest()                  ★ 解码为 IR（一次）
   │    └─ anthropic.decodeRequest() → ir.Request
   ├─ authenticate()                           校验 key、状态、过期、模型白名单
   ├─ keyLimits.Acquire()                      key 级 RPM/TPM/并发/预算
   ├─ store.ReserveApiKeyTokens()              两阶段预扣（越限即拒）
   ├─ dispatcher.Resolve()                     解析候选（会话亲和 → 规则 → 其余）
   ├─ buildPipelineProviders()                 转换为管线候选（含能力面/别名）
   └─ pipeline.Dispatch()                      ★ 混合协议分发
        └─ 对每个候选：
           ├─ ApplyModelLimits()                按模型上限收敛输出预算
           ├─ SelectFormat()                    ★ 选择出口协议（有损最小化）
           ├─ encodeFor()                       IR → 上游格式（记录 LossSet）
           │    └─ openaichat.encodeRequest()
           ├─ candidateTransport.Do()           连接池 + 凭据 + 准入控制
           ├─ DecodeError() / DecodeStream()    错误归一 / 流式解码为 IR 帧
           └─ RetryPolicy.Evaluate()            重试预算 / 退避 / Retry-After
3. handler.go: relayUnary() / relayStream()
   ├─ outCodec.EncodeResponse()                 IR → 客户端格式
   ├─ outCodec.EncodeStream(w, tap)             帧流边转码边记账
   └─ writeErrorWithChain()                     按协议渲染错误 + 决策链
4. handler.go: finishSuccess()
   ├─ series.Record()                           时间窗口指标
   ├─ bindSession()                             会话亲和绑定
   └─ recordLog() → 异步队列 → store.SaveDecisionLog()
5. defer: store.SettleApiKeyTokens()            按实际用量结算
```

---

## 3. 协议归一层（`internal/llm/`）

### 3.1 设计要点

**星型转换而非两两配对**：所有格式只与 IR 转换，N 个入站 + M 个出站的总成本是 N+M，不是 N×M。

**`LossSet` 有损上报**：codec 无法表达某字段时**必须**登记，禁止静默丢弃。
这让"字段丢失"从不可观测变为可查询，并可用 `require.Empty(lossSet)` 断言无损。

**`Extra` 逃生舱**：每个 IR 结构体带 `Extra map[string]json.RawMessage`，
未建模字段原样保留并在出站时回填。这从根上消除了"结构体往返洗字段"的问题。

**流式帧模型**：`ir.StreamFrame` 是流式的最小单元，携带 `PartIndex` 等定位信息，
使并行工具调用与 text/thinking/tool_use 交错都能正确重建。

### 3.2 关键类型

| 类型 | 位置 | 职责 |
|---|---|---|
| `ir.Request` / `ir.Response` | `ir/request.go` `ir/response.go` | 归一载荷 |
| `ir.Part` | `ir/request.go` | 内容部件（text/image/tool_use/tool_result/thinking/refusal/unknown） |
| `ir.StreamFrame` | `ir/stream.go` | 流式帧（start/part_start/part_delta/part_stop/usage/finish/error/ping） |
| `ir.FrameAccumulator` | `ir/stream.go` | 帧序列 → 完整响应（非流式回退与聚合） |
| `ir.LossSet` | `ir/loss.go` | 有损集合（按 field 去重） |
| `ir.Capability` | `ir/format.go` | 格式能力声明，用于选择与有损预估 |
| `codec.Codec` | `codec/codec.go` | 每格式承担请求解码/请求编码/响应解码/响应编码/流解密/流加密/错误双向 |
| `pipeline.Pipeline` | `pipeline/pipeline.go` | 分发编排 |

### 3.3 可选接口（能力探测）

codec 通过实现可选接口声明额外行为，管线用类型断言探测：

| 接口 | 用途 | 实现者 |
|---|---|---|
| `codec.PathBuilder` | URL 路径内嵌数据（Gemini 的模型名、`alt=sse`） | gemini、responses、codex |
| `codec.RequestHeaderProvider` | 协议级请求头（anthropic-version/beta、Codex 标识头） | anthropic、codex |
| `HTTPStatus(*ir.Error) int` | 归一错误 → HTTP 状态 | 全部 codec |

---

## 4. 协议选择算法（`pipeline/select.go`）

`SelectFormat(SelectionInput) (FormatChoice, error)`

1. **候选集**：渠道能力面 ∩ 该请求类型可服务格式 ∩（若有）每模型协议覆盖
2. **覆盖优先**：per-model override 是运维的明确决策，直接**收窄候选集**而非仅加权
3. **打分**：同格式 +1000（启用 passthrough）、配置偏好 +100-rank、**有损惩罚 -15/字段**
4. **tie-break**：按格式名排序，保证可复现

**有损最小化**是本项目与传统网关的差异点：当渠道同时支持多协议时，
选**能完整表达当前请求**的那个，而不是固定优先级。

`CanPassthrough()` 仅在入站=出站格式时返回 true；若 IR 被修改过
（如模型限制收敛），`pipeline.Request.IRModified` 会使其失效。

---

## 5. 并发与状态模型

| 状态 | 存储 | 并发策略 |
|---|---|---|
| provider / rule / key | SQLite + 内存快照 | 写时失效，读时无锁（`db.cache.go`） |
| 会话亲和 | 内存 map | RWMutex + TTL 清理 |
| 熔断器状态 | 内存 map | RWMutex，`Allow()` 触发 Open→HalfOpen |
| 健康探测结果 | 内存 map | RWMutex，后台 prober 写入 |
| key 限流记账 | 内存 map | Mutex，按分钟窗口裁剪 |
| 时间窗口指标 | 环形数组 | Mutex，固定内存上界 |
| 审计日志 | 有界 channel(4096) | 异步落盘，关机排空 |
| SQLite 连接 | `SetMaxOpenConns(1)` | 单写者，避免写锁竞争 |

**数据面零磁盘读**：请求路径只读内存快照，不触碰 SQLite（除配额预扣/结算两条短事务）。

---

## 6. 高可用机制

### 6.1 准入控制（请求路径，逐候选）

```
candidateTransport.Do()
  ├─ 已标记耗尽？→ RejectedError（不消耗重试预算）
  ├─ 并发信号量 → RejectedError
  ├─ RPM 滑动窗口 → RejectedError
  └─ 熔断器 Allow() → RejectedError
```

`RejectedError` 与上游失败区分：前者不消耗重试预算、不退避，直接尝试下一候选。

### 6.2 健康探测（后台，`resilience/health.go`）

```
Prober.Run(ctx)                每 interval 一轮，启动立即探测一次
  └─ probeOne()                并发受 Workers 限制，单次受 Timeout 约束
       ├─ driver.Ping()        驱动级探测（非数据面请求）
       ├─ HealthTracker.Record{Success,Failure}
       └─ cb.Record{Success,Failure}   ★ 使熔断器具备自愈能力
```

**这是"高可用"从承诺变为事实的关键**：此前状态机写完了但数据面从不调用 `Allow()`，
因此永远不会进入 Half-Open，也就没有主动恢复。现在探测成功会闭合熔断器，
失败的渠道自动摘除，恢复的渠道自动回归候选池。

### 6.3 重试预算（`pipeline/retry.go`）

`RetryPolicy{MaxAttempts, TotalTimeout, BaseDelay, MaxDelay, MaxRetryAfter, RespectRetryAfter}`

- 指数退避，受 `MaxDelay` 封顶
- `Retry-After` 支持 delta-seconds 与 HTTP-date 两种形式
- 提示超过 `MaxRetryAfter` 时**不阻塞**，改为尝试下一候选
- 欠费错误额外触发 `MarkDepleted`，持久化后后续请求直接跳过

---

## 7. 账本与限流

### 7.1 两阶段预扣结算（`db/store.go`）

```
ReserveApiKeyTokens()   入站预占；判定 committed + reserved + estimate <= quota
SettleApiKeyTokens()    出站按实际用量结算，退还差额
```

**崩溃安全**：`ReconcileReservations()` 在启动时归零 `reserved`，
`ReleaseStaleReservations()` 周期回收超时的预占。
没有这两者，进程被杀会让预扣永久泄漏，最终使一个低用量 key 永久不可用。

### 7.2 多维限流（`keylimit/limiter.go`）

内存记账，四个维度独立：RPM（滚动分钟）、TPM（滚动分钟）、并发（信号量语义）、
窗口预算（可配置窗口长度）。`CostMultiplier` 在结算时缩放计费量。

---

## 8. 可观测

| 面 | 实现 |
|---|---|
| Prometheus | `metrics.Render()`：请求数/延迟直方图/token/熔断/丢弃日志/备份恢复/进程指标 |
| 时间窗口 | `timeseries.Ring`：分钟桶，QPS/P95/错误率/趋势序列，24 小时 |
| 运行实况 | `/api/v1/key-limits`：在途数、分钟用量、窗口用量 |
| 健康矩阵 | `/api/v1/health/providers`：状态、连续失败、延迟、上次探测时间 |
| 审计 | `db.DecisionLogFilter`：request_id/key/session/model/provider/status/时间范围 |
| 有损可见 | `DecisionStep.APIFormat` + `DecisionStep.Losses` |

---

## 9. 测试策略

| 层次 | 手法 |
|---|---|
| codec | 往返测试 + `require.Empty(losses)` 断言无损；未知字段保留；错误样本 |
| 跨协议 | 4×4 矩阵逐格；流式全配对；断流跨协议传播 |
| 管线 | 伪 transport 注入脚本化响应；可注入时钟与 sleep |
| 端到端 | `httptest` 真实 HTTP 服务，覆盖混调/gzip/凭据/失败转移 |
| 韧性 | 可注入探测函数，验证"宕机→熔断→恢复"闭环 |
| 生命周期 | 表驱动 + 可注入时钟，避免真实等待 |

**330 个测试函数，24 个包，`-race` 全绿。**

---

## 10. 相关文档

| 文档 | 内容 |
|---|---|
| `02-capability-matrix.md` | 现在有什么（逐格可验证） |
| `03-roadmap.md` | 待办与完成状态 |
| `04-protocol-ir.md` | 归一层设计规范（IR 字段映射表） |
