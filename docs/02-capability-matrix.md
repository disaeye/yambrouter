# YambRouter 能力地图 (Capability Matrix)

> **本文档的位置**：唯一回答"**现在已经有什么**"的文档。
> `01-architecture.md` 回答"东西在哪、怎么流转"；`03-roadmap.md` 回答"还缺什么"。
>
> **纪律**：本文件只记录**代码中已存在**的能力。每条结论必须能通过文末"验证方法"复现。

- 文档版本：**3.0**（12 条增强全部落地后复核）
- 对应代码状态：`internal/` 29,747 行生产代码 + 528 个测试函数，32 个包
- 依赖：**27 个模块**（纯 Go，CGO_ENABLED=0 静态构建）
- 最后核对时间：逐项实测（见第 5 节“验证方法”，均可复现）

> **本次复核修正**：旧版声称 21,494 行生产码 / 11,958 行测试 / 330 测试函数 / 24 包。
> 行数是随渠道插件化与密钥管理补齐而增长的；旧数字并末在此前重构后同步更新，现按实测值校准。

---

## 0. 状态图例

| 标记 | 含义 |
|:---:|---|
| ✅ | **可用**。有实现、有测试、语义正确 |
| ⚠️ | **半可用**。能跑通但存在明确限制 |
| ❌ | **未实现** |

> **两个维度，不要混淆**：本表记录的是**后端能力**（有实现、有测试）。
> 不代表页面上有入口——某些能力刻意只作为配置项或协议端点存在。
> 控制台入口逐项列在 `03-roadmap.md` 第 3 节。历史上这里多次出现
> "后端已完成、页面无入口"的偏差（金额、项目预算、插件管理），
> 两者分开记录正是为了避免再次误读。

---

## 1. 矩阵 A：协议能力矩阵（入站 × 出站）

| 入站 ↓ \ 出站 → | **OpenAI Chat** | **Anthropic Messages** | **Gemini Contents** | **Responses / Codex** |
|:---|:---:|:---:|:---:|:---:|
| **OpenAI Chat**<br>`/v1/chat/completions` | ✅ 直通 | ✅ 转换 | ✅ 转换 | ✅ 转换 |
| **Anthropic Messages**<br>`/v1/messages` | ✅ 转换 | ✅ 直通 | ✅ 转换 | ✅ 转换 |
| **Gemini Contents**<br>`/v1beta/models/*` | ✅ 转换 | ✅ 转换 | ✅ 直通 | ✅ 转换 |
| **Responses / Codex**<br>`/v1/responses` | ✅ 转换 | ✅ 转换 | ✅ 转换 | ✅ 直通 |

**16 / 16 格全部可用**，由 `TestFullProtocolMatrix` 逐格验证（16 个子测试）。

### 1.1 每格的能力维度

| 维度 | 状态 | 验证 |
|---|:---:|---|
| 流式（含 SSE 双向转码） | ✅ | `TestMatrixStreamingAllPairs`（4 协议全覆盖） |
| 工具调用（含并行工具 index） | ✅ | `TestStreamingToolCallCrossProtocol` |
| 图片（base64 / URL 双向） | ✅ | `TestImageRoundTrip`（A/O/G 三协议） |
| 思考/推理（含签名往返） | ✅ | `TestFrameAccumulatorThinking`、`TestThoughtRoundTrip` |
| Prompt Cache 断点 | ✅ | `TestRequestRoundTrip`（cache_control 含 TTL） |
| 用量（input/output/cached/reasoning） | ✅ | `TestUsageTapMergesSplitReports` |
| 字段无损（未知字段保留） | ✅ | `TestUnknownFieldPreservation`（每协议独立验证） |
| 有损上报（LossSet） | ✅ | `TestDispatchCollectsLosses` |
| 断流检测 | ✅ | `TestStreamDecodeTruncated`（每协议独立验证） |
| 错误归一 + SDK 兼容格式 | ✅ | `TestErrorShapesMatchSDKExpectations`（4 协议） |

### 1.2 已知的有损转换（显式上报，非静默丢失）

`LossSet` 会记录每次转换的代价，实测矩阵输出：

| 转换 | 有损内容 |
|---|---|
| anthropic → openai.chat | `reasoning.budget` → `reasoning_effort`（降级）；`cache_control` → 隐式缓存（降级） |
| anthropic → openai.responses | 上述两项 + `generation.top_k`（丢弃） |
| gemini → openai.responses | `generation.top_k`（丢弃） |
| openai.chat → anthropic | `generation.seed`（丢弃） |
| openai.responses → anthropic | `reasoning.effort` → `thinking.budget_tokens`（降级） |
| openai.responses → gemini | `reasoning.effort` → `thinkingBudget`（降级） |

**这些是协议间的固有差异**，不是缺陷。关键在于它们**被记录并可查询**，而不是静默消失。

---

## 2. 矩阵 B：功能域完成度

| 功能域 | 状态 | 已实现（代码位置） | 备注 |
|---|:---:|---|---|
| **协议转换** | ✅ 100% | `internal/llm/ir`、`internal/llm/codec/*` | 4 协议 × 4 协议全通；有损显式上报；**embedding 请求类型已落地** |
| **智能路由** | ✅ 90% | `router.Dispatcher.Resolve` | 正则/通配匹配、优先级、权重抽奖、会话粘性（**已校验模型支持**）、模型别名、模拟器、**协议选择**（有损最小化）、**按请求类型与生成能力筛选**（`ResolveForKind`） |
| **韧性容灾** | ✅ 90% | `resilience/*` | 滑动窗口 RPM、并发信号量、三态熔断器、**周期健康探测**、**熔断自愈**、重试预算、Retry-After（含 HTTP-date）、指数退避 |
| **账本计费** | ✅ 85% | `db` 账本、`keylimit` | 两阶段预扣结算、**崩溃后对账**、**reserved 超时回收**、key 级 RPM/TPM/并发/窗口预算/过期、**CostMultiplier 生效** |
| **可观测** | ✅ 85% | `metrics`、`timeseries` | Prometheus 导出、**时间窗口指标**（QPS/P95/错误率/趋势序列）、**在途并发与 RPM 实况**、健康矩阵 |
| **审计日志** | ✅ 90% | `db`、异步队列 | 异步有界队列 + 优雅排空、**request_id 入库**、**多维过滤**（request_id/key/session/model/provider/status/时间范围）、limit 上限、**有损与 APIFormat 记录** |
| **控制台** | ✅ 95% | `web/src/*.tsx` | 13 视图（**工作台**、**生成任务**、渠道插件管理）；驱动清单来自服务端；**渠道能力面（出口协议 + 自定义路径）与每模型协议覆盖均可编辑**，卡片展示声明的出口数与覆盖数；密钥停用/启用、限流（RPM/TPM/并发/预算/过期）配置与实况用量均已接入 |
| **管理面** | ✅ 90% | `internal/mgmt`、`internal/driver/resource.go` | 上游账号池/用量/公告**归一化实体**（状态五枚举、冷却绝对时间）、声明式资源与动作、后台快照、动作审计；**控制台零厂商专用代码** |
| **生成任务面** | ✅ 85% | `internal/gen`、`internal/proxy/generation.go` | 文生图/图生图/文生视频，**同步与异步同一实体**；状态机、指数退避轮询、重启恢复、产物本地化、幂等提交、按件计价；**任务失败不自动重提交** |
| **导入导出** | ✅ 90% | `importer`、`db/backup.go` | 5 种源格式、**全量备份恢复**（providers/rules/keys/账本）、敏感字段可选、替换/合并模式、事务保证 |
| **驱动适配** | ✅ 95% | `driver/*`、`api/plugins.go` | 12 个内置渠道 + 声明式外部插件；能力声明、统一错误分类、端点纠偏、鉴权、探测、声明式余额映射、**声明式管理资源与生成能力**；**插件全生命周期可在控制台在线管理**（新增/编辑/覆盖内置/删除/校验/重载），**保存即生效无需重启**，**加载失败在页面可见** |
| **鉴权** | ✅ 85% | `authMiddleware`、`codec` 错误渲染 | Admin Token、key 鉴权、模型白名单（含 count_tokens）、**凭据不落日志**、**凭据不转上游**、key 过期 |
| **传输层** | ✅ 95% | `transport.Manager`、`proxy/ws.go` | 按 provider 隔离连接池、HTTP/HTTPS/SOCKS5 代理、TLS 1.2+、**Accept-Encoding 隔离**、**PreserveClientIP 落地**、**Responses 协议 WebSocket 入口**（复用全部 HTTP 语义） |
| **成本与计价** | ✅ 95% | `pricing`、`llm/pipeline/select.go`、`router/strategy.go` | 模型单价表（可配置覆盖）、逐请求金额与分项、**按成本/延迟/权重选路**、渠道成本倍率计费、**按件计价表**（生图生视频）。**未知价格报 unknown 而非 0 元** |
| **缓存** | ✅ 90% | `responsecache` | **精确匹配**响应缓存（默认关闭）、有界 + TTL、命中不计上游费用、策略执行后入库。**非语义缓存** |
| **提示词与内容策略** | ✅ 90% | `prompt`、`guardrail` | 网关侧注入/变量替换（幂等、保留损失记账、不破坏 prompt cache 断点）、内容护栏（block/redact/flag + 可插拔 Hook）。**默认放行** |
| **多租户配额** | ✅ 90% | `db/projects.go` | 项目共享 token/金额预算、RPM、并发、过期；预留为原子条件更新；删除项目仅解绑密钥 |
| **可观测（追踪）** | ✅ 85% | `trace` | 每请求/每尝试/每转换 span、按 trace 取瀑布、聚合摘要、运行期开关、Grafana 看板模板。**零依赖，不实现 OTLP 线协议** |
| **控制面认证** | ✅ 90% | `adminauth` | 具名令牌（仅存摘要）、admin/readonly 作用域、**TOTP 二次验证（RFC 6238）**、恢复码、暴力破解锁定、审计归因。**非用户系统** |

---

## 3. 端点清单

### 3.1 数据面（`server.go`）

| 端点 | 状态 |
|:---|:---:|
| `POST /v1/chat/completions` | ✅ |
| `POST /v1/messages` | ✅ |
| `POST /v1/messages/count_tokens` | ✅（含鉴权/白名单/正确路径） |
| `POST /v1/responses` | ✅ |
| `POST /v1beta/models/{model}`（Gemini generateContent） | ✅ |
| `GET /v1/models` | ✅ |
| `GET /metrics` | ✅ |
| `GET /healthz` `GET /readyz` | ✅ |
| `POST /v1/embeddings` | ✅（OpenAI + Gemini 双向，支持跨协议混调） |
| `POST /v1/models/{model}` | ✅（兼容部分客户端的模型子路径形式） |
| `GET /v1/responses/ws` | ✅（WebSocket 形式的 Responses，一条消息=一个请求） |
| `POST /v1/completions` | ❌（旧版补全协议，已被 chat 取代） |
| `POST /v1/images/generations` | ✅（文生图，OpenAI Images 形状） |
| `POST /v1/images/edits` | ✅（图生图） |
| `POST /v1/videos` | ✅（文生视频，异步任务，返回网关任务号） |
| `GET /media/{dir}/{name}` | ✅（本地产物服务） |
| `/v1/audio/*` `/v1/moderations` | ❌（IR 已预留 `RequestType` 扩展点） |

> **未注册路径的返回值**：任何未匹配的 `/api/`、`/v1/`、`/v1beta/` 路径一律返回 **404**，
> 不会被 SPA 兑底成 `200 OK` 空响应。修正前错误的方法/路径会静默“成功”，
> 使前端调用失败无法被发现（验证：`TestUnknownAPIPathIsNotFoundNotSilentSuccess`）。

### 3.2 控制面（`/api/v1/*`，Admin Token 保护）

| 分组 | 端点数 | 状态 |
|---|:---:|:---:|
| overview / metrics / key-limits | 3 | ✅ |
| **workbench**（渠道卡片 + 账号统计 + 今日计数 + 资源列表 + 告警） | 1 | ✅ |
| **providers/{id}/resources/{rid}**（归一化实体 + 刷新；含 `quota` 余额） | 2 | ✅ |
| **providers/{id}/actions/{aid}**（上游管理动作） | 1 | ✅ |
| **management/actions**（动作审计） | 1 | ✅ |
| **media**（生成任务列表 / 详情 / 提交 / 重试 / 取消 / 统计） | 6 | ✅ |
| **media-prices**（生成价格表：读取 / 改价 / 删价） | 3 | ✅ |
| logs / logs/export（多维过滤） | 2 | ✅ |
| providers CRUD + import/export/live-fetch/bulk-save/batch-delete/ping-all/quota | 11 | ✅ |
| **drivers**（服务端渠道插件注册表，支持 `?raw=manifest` 导出） | 1 | ✅ |
| **plugins**（列表/详情/新建/编辑/校验/重载/删除，含路径白名单与加载错误上报） | 6 | ✅ |
| routes CRUD + simulate | 3 | ✅ |
| keys CRUD（**部分更新语义**；`PUT` 可切换 active/disabled，可设/清除 `expires_at`） | 4 | ✅ |
| **backup / restore** | 2 | ✅ |
| circuit-breakers 列表/重置 | 3 | ✅ |
| **health/providers + health/probe** | 2 | ✅ |
| **traces / traces/summary / traces/enabled** | 3 | ✅ |
| **projects CRUD + assign-keys + reset-usage** | 4 | ✅ |
| **response-cache 统计 / purge / reset** | 3 | ✅ |
| **admin/tokens（创建/列出/撤销）+ admin/actor** | 4 | ✅ |
| **logs/replay**（决策对比） | 1 | ✅ |

---

## 4. 测试覆盖

| 包 | 覆盖内容 |
|---|---|
| `llm/ir` | IR 类型、LossSet 去重、能力表、流式帧聚合（含交错工具/思考、畸形流恢复） |
| `llm/codec/*` | 4 协议各自的双向转换、流式编解码、错误分类、未知字段保留 |
| `llm/codec`（跨界） | **4×4 协议矩阵**、流式跨协议、断流跨协议传播 |
| `llm/pipeline` | 协议选择、passthrough、重试预算/退避/Retry-After、usage tap、故障转移、头部过滤 |
| `proxy` | 端到端混调、Claude Code 字段保全、gzip、凭据隔离、会话粘性、能力面、安全、错误格式 |
| `resilience` | 熔断器、并发、滑动窗口、**健康跟踪与探测自愈** |
| `keylimit` | RPM/TPM/并发/窗口预算、独立计费、可观测 |
| `timeseries` | 时间窗口聚合、百分位、环形复用、内存上界 |
| `db` | CRUD、账本、**对账**、**备份恢复**、**日志多维过滤** |
| `driver` | 注册表完整性、内置渠道校验、**插件清单加载/覆盖/失败隔离/导出回环**、真实错误样本分类、端点与鉴权、**声明式余额解析（各厂商响应形状）** |
| `config` / `metrics` / `model` / `importer` | 配置、指标文本格式、类型序列化、导入器 |

**374 个测试函数，26 个测试包**，`go test -race ./...` 全绿。

**12 个内置渠道插件 + 声明式外部插件**（`plugins/*.json`）。外部插件可新增渠道类型，
也可覆盖内置渠道（例如指向内网镜像），**无需改代码、无需重新编译**。

---

## 5. 验证方法

```bash
# 协议矩阵（16 格）
go test ./internal/llm/codec/ -run TestFullProtocolMatrix -v

# 三平面端到端：文生文 + 生图 + 异步视频 + 管理查询 + 管理动作 + 工作台聚合
go test ./internal/server/ -run TestEndToEndAcrossAllThreePlanes -v
go test ./internal/server/ -run TestFullRegressionAcrossPlanes -v

# 管理面归一化：状态枚举、冷却绝对时间、相对秒数转换、未知时间不猜测
go test ./internal/mgmt/ -run TestNormalize|TestAccountState|TestCooldown|TestBooleanState|TestCountAccounts|TestNotice|TestUsageBucket -v

# 管理动作：引用规范 id、无法解析的占位符直接失败、拉取失败保留旧数据
go test ./internal/mgmt/ -run TestExecuteAction|TestManagerRefresh|TestManagerSnapshot -v

# 插件声明回环：resources / media / management_key 写入后可读回
go test ./internal/driver/ -run TestResourceManifest|TestInvalidResource|TestPluginRoundTrips|TestCliProxy -v

# 生成任务面：状态机、幂等、取消、超时、产物本地化、轮询退避、重启恢复
go test ./internal/gen/ -v

# 生成端到端：真实 HTTP 上游的生图、异步视频、幂等、计价、产物路径穿越
go test ./internal/proxy/ -run 'Generation|Media|TaskList|Retry|Cancel|Idempot' -v

# 路由按请求类型与生成能力筛选
go test ./internal/router/ -run TestResolveForKind -v

# 按件计价
go test ./internal/pricing/ -run TestMediaTable -v

# 新增渠道类型零核心改动
go test ./internal/driver/ -run 'TestNewChannelTypeNeedsNoCodeChange|TestBuiltinVendorsStillWork' -v

# 插件在线管理：立即生效、改名不残留、路径穿越被拒、内置保护、加载错误可见
go test ./internal/api/ -run 'TestCreatePlugin|TestUpdatePlugin|TestRename|TestPathTraversal|TestInvalidPlugin|TestGenericCannot|TestBuiltinCan|TestDeletingABuiltin|TestDeleteReports|TestDryRun|TestLoadErrors|TestValidateEndpoint|TestListPluginsShows' -v

# 密钥限流：字段必须真正落库（从 store 读回断言，而非信任响应）
go test ./internal/api/ -run 'TestApiKeyLimitsSurviveTheAPIRoundTrip|TestApiKeyBudgetRequiresWindow' -v

# 密钥过期：absent / 时间戳 / null 三态语义
go test ./internal/api/ -run 'TestApiKeyExpiryCanBeCleared|TestExpiredKeyIsRejectedEndToEnd' -v

# 渠道能力面：控制台表单载荷的往返与校验
go test ./internal/api/ -run 'TestProviderCapabilitySurfaceRoundTrip|TestProviderCapabilitySurfaceValidation' -v

# 能力面真实改变出口协议 + 模型覆盖支持通配符
go test ./internal/proxy/ -run 'TestDualProtocolProviderPicksLossless|TestPerModelProtocolOverrideIsHonored|TestPreferredFormatsMatchesPatterns' -v

# 插件经真实启动路径加载并暴露给控制台
go test ./internal/server/ -run TestServerLoadsChannelPluginsFromDisk -v

# 控制台 JSON 契约（字段名/能力面声明）
go test ./internal/driver/ -run TestDriverSpecsExposeConsoleContract -v

# 未匹配 API 路径必须 404（不得静默 200）
go test ./internal/server/ -run TestUnknownAPIPathIsNotFoundNotSilentSuccess -v

# 跨协议流式
go test ./internal/llm/codec/ -run 'TestMatrixStreamingAllPairs|TestStreamingToolCallCrossProtocol' -v

# 端到端混调
go test ./internal/proxy/ -run TestEndToEnd -v

# 高可用自愈闭环
go test ./internal/resilience/ -run 'TestProberRecoversProvider|TestCircuitRecoversThroughProbing' -v

# 额度泄漏修复
go test ./internal/db/ -run TestReconcile -v

# 备份恢复
go test ./internal/db/ -run TestBackupRestoreRoundTrip -v

# 审计过滤
go test ./internal/db/ -run TestFilter -v

# 成本/延迟路由与计价
go test ./internal/router/ -run TestCostStrategy -v
go test ./internal/pricing/ -v

# 响应缓存（精确匹配、键语义、有界）
go test ./internal/responsecache/ -v

# 提示词注入与内容护栏
go test ./internal/prompt/ -v
go test ./internal/guardrail/ -v

# 多项目共享配额（含并发原子性）
go test ./internal/db/ -run TestProject -v

# 零依赖追踪
go test ./internal/trace/ -v

# 管理员认证：2FA、作用域、审计归因（含 RFC 6238 向量）
go test ./internal/adminauth/ -v
go test ./internal/server/ -run 'TestTOTP|TestReadonly|TestAdminActor' -v

# WebSocket 形式的 Responses
go test ./internal/proxy/ -run TestResponsesWebSocket -v

# 全量（含竞态检测）
go test -race ./... && go vet ./... && make build
```

---

## 6. 相关文档

| 文档 | 内容 |
|---|---|
| `01-architecture.md` | 代码架构：包职责、调用链、并发模型 |
| `03-roadmap.md` | 待办清单与完成状态 |
| `04-protocol-ir.md` | 归一层设计规范 |
