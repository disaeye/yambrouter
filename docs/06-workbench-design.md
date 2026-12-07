# YambRouter 平台化改造:三平面系统设计

> 本文从计算模型出发推导系统结构,先定功能边界与数据模型,再定界面,最后才是实现顺序。
> 现状记录见 `02-capability-matrix.md`,本文只写新增部分。

---

## 1. 第一性原理:网关处理的三类对象

网关的职责是把客户端意图转发到上游并保证可观测、可控、可计费。
按**计算模型**分类,经过网关的对象只有三类:

| 类 | 计算模型 | 生命周期 | 例子 | 失败语义 | 记录形态 |
|---|---|---|---|---|---|
| A. 同步请求 | 一问一答(含流式) | 一次 HTTP 调用 | 文生文、embedding、count_tokens | 立即换渠道重试,代价低 | 一条决策日志 |
| B. 异步任务 | 提交 → 跟踪 → 产出 | 跨越多次调用、数秒到数十分钟 | 文生图(部分)、文生视频、图生图、图生视频 | 提交即扣费,任务失败重提交会重复扣费 | 任务实体 + 状态变迁 |
| C. 上游状态 | 快照,非事件 | 持续存在、周期刷新 | 账号池、余额、冷却、维护公告、用量桶 | 拉取失败只影响该面板 | 资源快照 + 动作审计 |

这个分类与厂商无关:任何 2API 服务、任何协议,经过网关的东西必然落入且只落入其中一类。
CPA 的账号池属于 C,可灵/即梦的视频属于 B,DeepSeek 的文生文属于 A。

**现状对照**:系统只完整建模了 A;B 只有 `ir.RequestImage` 常量占位、`CapableFormats` 返回 nil、无端点无记录;C 只有渠道级 quota 单值(一个渠道一个余额数字)。

由此推出本次改造的三个平面:

```
数据面(已有)      转发、协议转换、路由、容灾、计费          → 对象 A
任务面(新增)      提交、状态机、轮询、产物管理、按次计价     → 对象 B
管理面(新增)      资源快照聚合、状态语义归一、反向动作       → 对象 C
```

三个平面共用:渠道注册表(Provider)、鉴权、审计、成本、插件声明机制。
B 与 C 都依赖 JSON 路径映射(上游字段名各异),复用 `internal/driver/quota.go` 的 `resolvePath` 语法,一个映射层服务两个平面。

---

## 2. 任务面设计(对象 B)

### 2.1 状态机

任务实体在网关侧持久化,进程重启后从数据库恢复跟踪:

```mermaid
stateDiagram-v2
    [*] --> submitted : 提交请求已转发
    submitted --> running : 上游确认处理中
    submitted --> succeeded : 同步模式直接返回产物
    running --> succeeded : 产物就绪
    running --> failed : 上游报错
    running --> expired : 超过跟踪时限
    submitted --> failed : 提交被上游拒绝
    running --> cancelled : 用户取消(上游支持时)
    succeeded --> [*]
    failed --> [*]
    expired --> [*]
    cancelled --> [*]
```

状态语义:

- `submitted` / `running`:非终态,轮询中
- `succeeded`:产物已取回本地
- `failed`:终态,记录上游错误;**不自动重提交**——生成类任务按次扣费,自动重提交等于替用户花钱。界面上提供手动重试,重试创建新任务
- `expired`:超过时限(默认 30 分钟,可配),停止轮询,状态视为未知,允许用户手动触发一次查询
- 提交阶段(拿到任务号之前)的失败走数据面现有的 failover 链,与 A 类一致;拿到任务号之后不再换渠道

### 2.2 生命周期机制

| 机制 | 设计 |
|---|---|
| 轮询 | 每任务指数退避 5s → 10s → 20s → 40s → 60s(封顶),由单个后台调度器统一驱动,按 `next_poll_at` 批量取到期任务 |
| 恢复 | 重启后扫描非终态任务,继续轮询(上游查询接口天然幂等,按 task_id 查询) |
| 超时 | 任务创建后超过跟踪时限(默认 30 分钟)进入 `expired`,停止轮询;不杀掉上游任务,只停止跟踪 |
| 产物 | 成功后把产物从上游拉回本地 `data/media/`(上游 URL 普遍有时效);本地容量上限默认 2 GiB,超限删最旧;记录内保留原始 URL |
| 幂等 | 客户端可带 `X-Idempotency-Key`,重复提交返回同一任务 |
| 取消 | 上游声明取消接口时透传;未声明时仅停止本地轮询并标记 `cancelled` |
| 计费 | 价格表新增 per-generation 计价条目(按模型 + 类型);上游返回的 credits/points 消耗一并记录,与网关自己的计价分开保存 |

生成计价用独立的一张表(`internal/pricing/media.go`),因为单位不同:图片按件、
视频按秒,没有 token 数可乘以百万单价。

- **内置条目**:覆盖主流模型(Seedream、GPT Image、Kling、Veo、MiniMax 等),
  新装的环境直接报得出金额,而不是一律「未定价」
- **通配条目**:`seedream-4.0-*` 这样的名字覆盖厂商的版本后缀
- **版本日期**:表上记 `as_of`,操作者能判断数字是否过时
- **覆盖路径**:控制台的「生成价格表」页可改(立刻生效),或用
  `media_price_table_path` 指向一个 JSON 文件
- **未命中仍显式标注**:没有条目的模型报「未定价」,绝不当作免费

产物与超时的上限都可配,配置项在 `config.json`:

| 配置项 | 默认值 | 含义 |
|---|---|---|
| `media_dir` | 数据库同级的 `media/` | 产物存放目录 |
| `media_max_bytes` | 2 GiB | 产物目录容量上限,超限删最旧的任务产物 |
| `generation_task_ttl` | `30m` | 任务跟踪时限,超时进入 `expired` |

对应的环境变量是 `YAMBROUTER_MEDIA_DIR`、`YAMBROUTER_MEDIA_MAX_BYTES`、
`YAMBROUTER_GENERATION_TASK_TTL`。

### 2.3 归一化生成任务模型

生成任务的对外模型同样是归一化实体,插件映射只负责把上游响应转成它:

```go
// internal/gen/model.go

// GenerationTask 是一个生成任务(同步与异步同一实体的两种模式)。
// 完整定义与不变量见第 8.4 节。
type GenerationTask struct {
	ID        string         `json:"id"`         // 网关任务号
	Kind      RequestKind    `json:"kind"`       // image / video
	Mode      string         `json:"mode"`       // sync / async
	Model     string         `json:"model"`
	Prompt    string         `json:"prompt"`
	State     TaskState      `json:"state"`      // 见 2.1 状态机枚举
	Progress  float64        `json:"progress"`   // 0-100,未知为 0
	Artifacts []Artifact     `json:"artifacts"`  // 产物列表
	Error     string         `json:"error"`
	Upstream  UpstreamBinding `json:"upstream"`  // 上游任务号与轮询地址
	Extra     map[string]any `json:"extra"`     // 上游私有参数(尺寸/时长/种子)原样保留
}
```

### 2.4 协议映射(插件声明,零 Go 代码)

生成类接口没有统一标准,但形状可归纳为两类,全部用路径映射表达:

```json
{
  "media": {
    "kinds": ["image", "video"],
    "image": {
      "mode": "sync",
      "submit": { "method": "POST", "path": "/v1/images/generations" },
      "artifacts": "data[].url",
      "artifacts_b64": "data[].b64_json",
      "error": "error.message"
    },
    "video": {
      "mode": "async",
      "submit": { "method": "POST", "path": "/v1/videos" },
      "task_id": "data.task_id",
      "poll": {
        "path": "/v1/videos/{task_id}",
        "status": "data.status",
        "status_map": {
          "submitted": ["pending", "queued"],
          "running": ["processing", "running"],
          "succeeded": ["succeeded", "completed", "done"],
          "failed": ["failed", "error"]
        },
        "artifacts": "data.videos[*].url",
        "progress": "data.progress",
        "error": "data.error"
      },
      "cancel": { "method": "POST", "path": "/v1/videos/{task_id}/cancel" }
    }
  }
}
```

要点:

- `status_map` 把上游字符串映射到网关状态枚举,未映射的值视为 `running`(安全默认,继续轮询直到时限)
- `{task_id}` 占位符出现在 path 中,由网关替换
- 同步模式没有轮询段,产物路径直接指向提交响应
- 请求体**直通**,不进 IR 归一层——生成类请求的字段(prompt、尺寸、时长、参考图)各厂商差异极大且不存在跨厂商语义,强行归一只会制造有损转换;网关的价值在选路、计费、记录与产物管理。归一化只发生在**响应侧**(状态、产物、进度、错误),与请求体直通不矛盾

### 2.5 插件命名规则

插件的三项标识各司其职,互不重复:

| 字段 | 形式 | 例子 |
|---|---|---|
| `driver` | 小写字母、数字,单词间用 `_` | `new_api`、`cliproxy`、`opencodego` |
| `display_name` | 品牌名本身,不带定位后缀 | `DeepSeek`、`CliProxyAPI`、`智谱 GLM` |
| `category` | 五个固定值之一 | `official`、`selfhosted` |

显示名不带后缀,是因为渠道处在什么位置已经由分类表达,控制台在插件卡片上
单独显示分类标签,定位说明写在 `description` 里。三处各说一件事,新增渠道
时不需要再发明一个新的后缀。

内置插件的清单:

| driver | 显示名 | 分类 |
|---|---|---|
| `generic` | 通用兼容渠道 | generic |
| `deepseek` | DeepSeek | official |
| `glm` | 智谱 GLM | tokenplan |
| `minimax` | MiniMax | tokenplan |
| `openrouter` | OpenRouter | aggregator |
| `opencodego` | OpenCodeGO | aggregator |
| `anyrouter` | AnyRouter | aggregator |
| `new_api` | New-API | selfhosted |
| `axonhub` | AxonHub | selfhosted |
| `antigravity` | Antigravity Manager | selfhosted |
| `workbuddy` | WorkBuddy | selfhosted |
| `cliproxy` | CliProxyAPI | selfhosted |
| `grok2api` | Grok2API | selfhosted |

`driver` 是持久化在渠道记录里的标识,改名会让已有渠道回退为通用兼容逻辑,
因此只在校验器层面收紧形式(禁止连字符、禁止下划线出现在词首词尾),
不改已有 ID。

### 2.6 客户端端点(OpenAI 形状优先)

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/images/generations` | 文生图,OpenAI Images 形状 |
| POST | `/v1/images/edits` | 图生图(参考图 + prompt) |
| POST | `/v1/videos` | 提交视频任务,返回 `{id, status}` |
| GET | `/v1/videos/{id}` | 查询网关侧任务状态与产物 |
| POST | `/v1/videos/{id}/cancel` | 取消 |
| GET | `/media/{record_id}/{index}` | 产物本地服务(图片/视频文件) |

鉴权、key 限额、渠道熔断、成本记录与数据面共用同一套机制。

### 2.7 存储

单表 `generation_tasks`(同步与异步是同一实体的两种模式):

| 列 | 含义 |
|---|---|
| id | 记录号(客户端可见的任务 id) |
| request_id | 关联决策日志 |
| provider_id / provider_name / api_key_id | 归属 |
| kind | `image` / `video` |
| mode | `sync` / `async` |
| model | 模型名 |
| prompt | 提示词,截断 2000 字符 |
| state | 状态机枚举 |
| upstream_provider_id / upstream_task_id | 上游绑定 |
| upstream_poll_path / upstream_cancel_path | 轮询与取消地址 |
| artifacts | JSON 数组 `[{type, url, local_path, mime, duration}]` |
| error / progress | 失败原因 / 进度百分比 |
| latency_ms / cost_usd / cost_known | 耗时与计费 |
| consumed | 上游回报的本次消耗(JSON),与网关自己的计价分开保存 |
| poll_count / next_poll_at | 轮询调度 |
| idempotency_key | 幂等提交键 |
| extra | 提交时的生成能力声明与上游私有参数 |
| created_at / updated_at / finished_at | 时间 |

状态变迁另存 `generation_task_events`(`task_id`、`from_state`、`to_state`、`progress`、`message`、`created_at`),
因此任务详情可以展示完整时间线,而不只是最终状态。

索引:`(state, next_poll_at)`(调度器扫描)、`(created_at)`(浏览)、`(provider_id)`、`(idempotency_key, api_key_id)`(幂等查重)。

---

## 3. 管理面设计(对象 C)

### 3.1 归一化上游数据模型(核心)

管理面唯一对外模型是**归一化实体**,插件映射只负责把上游响应转成它;
页面、聚合统计、动作全部消费规范字段,不出现任何上游字段名。

四类核心实体:

```go
// internal/mgmt/model.go

// AccountState 是跨上游统一的账号状态枚举。
const (
	AccountReady    AccountState = "ready"    // 可参与路由
	AccountCooldown AccountState = "cooldown" // 冷却中,临时不可用
	AccountDisabled AccountState = "disabled" // 被禁用
	AccountError    AccountState = "error"    // 凭据失效/异常
	AccountUnknown  AccountState = "unknown"  // 上游未提供可判断的状态
)

// Availability 是统一的可用性描述。
type Availability struct {
	State           AccountState `json:"state"`
	Reason          string       `json:"reason,omitempty"`
	Scope           string       `json:"scope,omitempty"` // account / model / provider
	NextAvailableAt *time.Time   `json:"next_available_at,omitempty"`
	ResetAt         *time.Time   `json:"reset_at,omitempty"`
	Policy          *ResetPolicy `json:"policy,omitempty"`
}

// ResetPolicy 描述冷却/额度的重置策略。
type ResetPolicy struct {
	Kind          string `json:"kind"` // fixed_window / rolling_window / exponential_backoff / manual
	PeriodSeconds int64  `json:"period_seconds,omitempty"`
	BackoffLevel  int    `json:"backoff_level,omitempty"`
}
```

冷却与可用性的归一化规则:

- 上游给绝对截止时间:直接写入 `NextAvailableAt`
- 上游给相对秒数:以拉取时刻加秒数转成绝对时间,不保存剩余秒数
- 只有冷却状态没有时间:保留 `State=cooldown`,`NextAvailableAt` 为空,界面显示“冷却中 · 时间未知”
- “剩余多久”由读取时计算,不持久化
- `ResetAt`(额度重置)与 `NextAvailableAt`(账号恢复可用)互相独立,两者可以同时存在

四类核心实体的完整定义见第 8.5 节(`Account` / `Quota` / `UsageBucket` / `Notice`)。

规范化在服务端一次性完成四件事:

1. **状态语义**:`states` 映射把上游状态词归一到统一枚举,色调由前端按枚举决定,插件不决定颜色
2. **单位**:金额按 `currency` + 小数(沿用 `scale` 换算),时间统一 RFC3339,用量统一整数
3. **身份**:每实体有稳定 `id`,动作与历史记录按 id 关联
4. **可用性**:上游缺字段是常态,规范字段全部可选,状态缺省 `unknown`;私有信息进 `Extra`,不丢信息也不影响聚合口径

### 3.2 资源声明:上游响应 → 规范实体

插件用 `resources []ResourceSpec` 声明每个资源集合的类型与映射:

```json
{
  "resources": [
    {
      "id": "accounts",
      "title": "账号池",
      "type": "accounts",
      "fetch": {
        "path": "/v0/management/auth-files",
        "strip_v1": true,
        "auth": { "scheme": "header", "header": "X-Management-Key" },
        "items_path": "files"
      },
      "mapping": {
        "id": "auth_index",
        "name": "name",
        "provider": "provider",
        "state": {
          "path": "status",
          "states": {
            "ready": ["ready", "active"],
            "cooldown": ["cooldown"],
            "disabled": ["disabled"],
            "error": ["error", "expired", "invalid"]
          }
        },
        "message": "status_message",
        "cooldown_until": "quota_cooldown_until",
        "success": "success",
        "failed": "failed",
        "plan": "account_type",
        "email": "email"
      },
      "actions": [
        { "id": "reset-cooldown", "label": "清除冷却", "method": "POST",
          "path": "/v0/management/reset-quota",
          "body": { "auth_index": "$id" }, "confirm": true },
        { "id": "toggle", "label": "禁用", "method": "PATCH",
          "path": "/v0/management/auth-files/status",
          "body": { "name": "$name", "disabled": true }, "tone": "danger", "confirm": true }
      ],
      "interval": 30
    },
    {
      "id": "usage",
      "title": "用量",
      "type": "usage",
      "fetch": { "path": "/v0/management/api-key-usage", "strip_v1": true,
                 "auth": { "scheme": "header", "header": "X-Management-Key" } }
    },
    {
      "id": "balance",
      "title": "余额",
      "type": "quota",
      "fetch": { "path": "/v0/management/balance", "strip_v1": true,
                 "auth": { "scheme": "header", "header": "X-Management-Key" } },
      "mapping": {
        "quota_kind": "currency",
        "quota_currency": "USD",
        "quota_total": "data.limit",
        "quota_used": "data.spent",
        "quota_remaining": "data.left",
        "quota_reset_at": "data.reset_at",
        "quota_unlimited": "data.unlimited",
        "quota_scale": 100,
        "reset_policy_kind": "fixed_window",
        "reset_policy_period_seconds": 3600
      }
    },
    {
      "id": "notices",
      "title": "维护公告",
      "type": "notices",
      "fetch": { "path": "/api/notices", "items_path": "items" },
      "mapping": {
        "id": "id", "title": "title",
        "level": { "path": "severity", "levels": { "info": ["info"], "warning": ["warning"], "critical": ["critical", "error"] } },
        "starts_at": "starts_at", "ends_at": "ends_at", "content": "content"
      }
    }
  ]
}
```

设计要点:

- **`type` 决定实体与呈现**:`accounts` / `usage` / `notices` 三个集合型资源(实体即表格);`quota` 是单值资源,描述一个余额而不是一个列表,因此从整个响应里读,不走 `items_path`
- **`mapping.state.states`**:值 → 候选上游词数组,未命中归 `unknown`;`disabled` 这类布尔字段可用 `"state": {"path": "disabled", "bool": {"true": "disabled", "false": "ready"}}` 表达
- **动作引用规范字段**:`$id` 取归一化后的实体 id,`name` 取 name;上游的 `auth_index` 在 mapping 里映射为 `id` 后,动作语义与上游解耦。取不到值则动作失败并报错,不静默跳过
- **取值复用 `resolvePath`**(`data.total`、`files[0].name`;产物数组需扩展 `[*]` 通配)
- **快照有界读取**(1 MiB),单资源失败隔离,不影响其他资源与数据面
- **`fetch.auth` 覆盖插件默认鉴权**:管理密钥与推理密钥通常不同
- **额度重置与账号可用是两个独立事实**:`quota_reset_at` 与 `next_available_at` 分别记录,账号可能已经可用而额度尚未恢复;`reset_policy_*` 描述额度何时恢复(`fixed_window` / `rolling_window` / `backoff`)
- **取不到金额就报错**:余额归一化在所有金额路径都解析不出时返回错误,不记成零余额
- **归一化的结果必须真的到达界面**:`GET /api/v1/providers/{id}/resources/{rid}` 的
  响应里带 `quota` 字段,控制台用 `QuotaPanel` 渲染。只在服务端内存里归一、
  却在接口边界丢掉,等于余额面板是一个空盒子

### 3.3 聚合层(只认规范模型)

后台按各资源声明的 `interval` 刷新快照(默认 60s),存归一化实体 + 最近一次错误。
每个资源按自己的间隔计时:账号池可以每 30 秒看一次,用量桶一分钟一次,
一个全局间隔会强迫所有资源跑在最快的节奏上,或者让快的资源变慢。

工作台聚合查询一次返回:

```json
{
  "channels": [
    {
      "provider_id": "cpa",
      "provider_name": "CPA",
      "driver": "cliproxy",
      "status": "active",
      "latency_ms": 43,
      "priority": 10,
      "quota": { "type": "currency", "total": 20, "remaining": 12.5, "currency": "USD" },
      "accounts": { "ready": 18, "cooldown": 3, "disabled": 2, "error": 0 },
      "accounts_fetched_at": "...",
      "resources": [
        { "id": "accounts", "title": "账号池", "type": "accounts", "error": "", "fetched_at": "..." }
      ],
      "media_kinds": ["image", "video"],
      "health_state": "healthy",
      "consecutive_failures": 0,
      "last_error": "",
      "last_probe_at": "..."
    }
  ],
  "total": 1,
  "today_requests": 128,
  "today_cost": 1.42,
  "today_currency": "USD",
  "alerts": [
    { "level": "danger", "source": "cpa", "source_name": "CPA", "message": "余额耗尽", "at": "..." },
    { "level": "warn", "source": "cpa", "source_name": "CPA", "message": "账号池 拉取失败", "at": "..." }
  ]
}
```

- **`resources` 来自插件声明,快照只补充拉取结果**:标签列表在第一次拉取之前就该出现,否则上游一挂,控制台上的面板整片消失
- **`alerts` 只收需要操作者看一眼的事**:探活失败、延迟升高、熔断隔离、余额耗尽、资源拉取失败。级别分 danger / warn / info,每条带来源与时间
- **告警在服务端算好**:控制台只负责显示,否则同一个渠道在不同页面会给出不同的结论

账号池摘要直接由规范 `Account.State` 计数得出,与上游字段名无关。
动作执行记入决策日志(操作者、渠道、动作、实体 id、结果),可审计。

### 3.4 Provider 变更

- 新增 `management_key` 字段:管理接口密钥,与推理密钥分离存储与使用
- 插件 Spec 新增 `management_key_required bool`,渠道表单据此校验
- 备份/恢复与导入导出同步带上新字段(沿用 api_key 的脱敏规则)

---

## 4. 控制面 API 汇总

管理面(全部要求 admin 作用域):

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/v1/workbench` | 聚合快照(渠道卡片 + 账号统计 + 今日请求与花费 + 资源列表 + 告警) |
| GET | `/api/v1/providers/{id}/resources/{rid}` | 单个资源的归一化结果(accounts/usage/notices/quota) |
| POST | `/api/v1/providers/{id}/resources/{rid}/refresh` | 强制刷新 |
| POST | `/api/v1/providers/{id}/actions/{aid}` | 执行动作,body 携带规范实体(含 id/name/state) |
| GET | `/api/v1/management/actions` | 管理动作审计记录 |

任务面:

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/v1/media` | 生成记录列表(过滤:kind/state/model/provider_id) |
| GET | `/api/v1/media/stats` | 画廊页头的计数与成功率 |
| GET | `/api/v1/media/{id}` | 单条记录(含状态变迁历史) |
| POST | `/api/v1/media/{id}/retry` | 手动重试(创建新任务) |
| POST | `/api/v1/media/{id}/cancel` | 取消任务 |

生成计价:

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/v1/media-prices` | 生成价格表(内置条目 + 覆盖项 + 版本日期) |
| POST | `/api/v1/media-prices` | 改一条生成价格(立刻生效) |
| DELETE | `/api/v1/media-prices/{kind}/{model}` | 删一条生成价格 |

数据面:

| 方法 | 路径 | 用途 |
|---|---|---|
| POST | `/v1/images/generations` | 文生图 |
| POST | `/v1/images/edits` | 图生图 |
| POST | `/v1/videos` | 提交视频任务 |
| GET | `/media/{dir}/{name}` | 本地产物服务 |

---

## 5. 界面信息架构

页面按三个平面重组:

```
工作台(默认)     管理面 + 全局概览
生成任务          任务面(画廊与列表)
请求日志          数据面(保留)
成本统计          数据面(保留)
─── 配置 ───
渠道 / 路由 / 令牌 / 项目 / 插件 / 运维(保留,精简)
```

### 5.1 工作台

自上而下四个区块:

1. **统计条**：渠道在线 `x/y` · 账号 `可用 a / 冷却 b / 禁用 c` · 今日请求 · 今日成本 · 今日生成，五组数值横排
2. **渠道卡片网格**(2 至 4 列)：每张卡片 = 渠道名 + 状态点、延迟、余额条、账号池摘要行、生成能力标签(`图` `视频`);点击打开右侧抽屉
3. **抽屉**：标签页 = 该渠道的资源集合(账号池表格、用量桶、维护公告时间线)；表格行尾为动作按钮(清除冷却 / 禁用)
4. **底部**：最近生成缩略图横排 + 异常时间线(状态 + 渠道 + 时间，倒序)

```mermaid
flowchart LR
  subgraph 工作台
    S[统计条] --> C[渠道卡片网格]
    C -->|点击卡片| D[右侧抽屉\n资源集合标签页]
    C --> R[最近生成缩略图]
    C --> A[异常时间线]
  end
```

### 5.2 生成任务

- 过滤器:类型 / 状态 / 模型 / 渠道
- 画廊视图:网格卡片(缩略图或视频封面、状态标签、模型、渠道徽标、耗时、成本)
- 列表视图:表格(时间、类型、模型、渠道、状态、耗时、成本、操作)
- 详情弹层:产物大图或播放、字段对(类型/模型/渠道/耗时/花费/创建时间/任务号/状态)、prompt、状态变迁时间线、重试按钮
- 进行中任务卡片显示进度条与百分比

### 5.3 归一化与界面的关系

页面组件只认识规范模型:`PanelTable`(按 `Account.Availability.State` 着色)、
`QuotaPanel`(余额,单值资源)、`UsageBuckets`、`NoticeTimeline`、`GenerationCard`、`GenerationDetail`。
上游私有字段保留在 `Account.Extra` 中,不进入主视图。
新增一个上游类型 = 新增一份 manifest 映射,页面无需任何改动。

### 5.4 文案规则

界面文字 = 标签 + 数值 + 操作动词。不出现解释句。
页副标题(`page-desc`)、字段说明(`hint`)、区块说明(`section-desc`)已全部删除;
导航栏与命令面板的副标题(`desc` / `subtitle`)也已删除;状态提示段落改为数值行。
汉字量从 9946 降至 7626,减少部分集中在解释性文字。

`scripts/check-copy.js` 把这条规则变成可执行的检查:

- **扫所有带中文的字符串**,包括字符串字面量与 JSX 文本节点。页面副标题
  写成 `{currentNav.desc}` 时 JSX 里并没有中文;而 `<p>说明句</p>` 里的中文
  又不在任何字符串字面量中。两边都要扫
- **阈值是 8 个汉字**。规则是「只保留标签、数值与操作动词」,一句 8 字的
  解释同样不该出现。真正的标签通常在 4 字以内
- **白名单是精确匹配**(`scripts/copy-allowlist.txt`)。状态、标签、空状态、
  加载提示与操作反馈逐条看过后登记。新写的解释句不在白名单里,会被报出来
  并让检查失败
- **不能用子串包含放行**。早先的版本把含「成功」「失败」「已过期」等词的
  句子整句放过,于是「旧条目仍然有效但已过期,需显式清空」这类解释句能通过
  检查。改成精确匹配后,这类句子会被报出来

当前输出为「未发现解释性可见文本」,汉字总数 7626。

---

## 6. 视觉设计验证结果

两屏已在 Stitch 生成完毕,与既有控制台同一项目、同一设计系统(design system `2085512806460739366`),页面色板与现有 `index.css` 完全一致(`#0B0D12` / `#151922` / `#6C8CFF` / `#3ED598` / `#F5B44C` / `#FF6B6B` / `#57C7FF`)。

| 屏 | screen | 校验 |
|---|---|---|
| 工作台 | `projects/4008427009384673676/screens/3fc8b93f88994fab975ae7d1466a9957` | 36 项组件全部存在 |
| 生成任务 | `projects/4008427009384673676/screens/6e9a6e0ec6c04f889a493c8ce747e4c9` | 28 项组件全部存在(另有同题变体 `bb8996e9338f4975b2ba757ff835dca8` 备选) |

结构校验方式:下载生成屏的 HTML 逐项核对。可见文本仅标签与数值(工作台 983 个汉字、生成任务 873 个),超过 14 字的中文串全部位于 HTML 注释内,属生成器备注,不会出现在可见界面。

像素级外观未做人工审阅:本环境无法接收图片,拿不到渲染结果的眼睛。可复现的
替代验证是进程级套件里的控制台段(`scripts/smoke/ui-check.js`)——真实浏览器
打开两屏,核对指标条、渠道卡片、异常区块、资源抽屉、账号状态归一化、冷却绝对
时间、余额面板、生成任务四个指标与产物缩略图都真的渲染出来(20 项)。这验证了
「该有的区块都在、该有的数值都对」,不验证像素级观感。

两屏的 Stitch 稿不在仓库里:它们在 Stitch 项目
`projects/4008427009384673676` 中,引用需要访问该项目的权限。仓库内可复现的
基准是上表的组件清单与本节的结构校验结论。

---

## 7. 实施顺序

| 阶段 | 内容 | 验收 |
|---|---|---|
| 1 | 归一化模型与映射层:`internal/mgmt/model.go` 实体、`states` 归一、`ResourceSpec` 声明与校验、快照调度、聚合端点、动作执行 | 假上游服务返回固定 JSON,归一化实体与动作全链路测试 |
| 2 | 任务面后端:`MediaSpec`、`generation_tasks` 表、生成端点、轮询调度器、产物本地化 | 同步生图与异步视频两条端到端测试(含重启恢复) |
| 3 | 插件升级:内置渠道补充 `resources` 与 `media` 声明 | manifest 回环测试;页面上出现账号池面板 |
| 4 | 前端:工作台、生成任务、抽屉、文案精简 | 对照 Stitch 稿逐屏核对;`bun run build` 与 `oxlint` 通过 |
| 5 | 全量回归 | `go test -race ./...` |

补充的两项:

- **路由规则按请求类型限定**(`RouteRule.RequestKinds`):一条把文本模型改写规则的规则
  若作用 于生成请求,生成会被送到文本模型上。空列表表示适用全部类型,既有规则行为不变。
- **客户端可查询与取消自己的任务**(`GET /v1/videos/{id}`、`POST /v1/videos/{id}/cancel`):
  客户端提交异步任务后拿到网关任务号,若无法查询,异步流程是断的。

审计后补齐的五项:

- **任务超时可达**:任务创建后超过跟踪时限进入 `expired` 并停止轮询。
  没有这条,一个上游永不响应的任务会永远被轮询。
- **产物容量上限**:产物目录超限时删最旧的任务产物,任务记录本身保留。
  上游产物地址有时效,磁盘不能无界增长。
- **每个资源按自己的 `interval` 刷新**:账号池可以每 30 秒看一次,用量桶一分钟一次,
  一个全局间隔会强迫所有资源跑在最快的节奏上。
- **余额作为第四种资源类型**(`type: "quota"`):余额回答「还剩多少」,账号池回答
  「哪个凭据能用」。额度重置与账号可用是两个独立事实,分别记录。
- **上游回报的消耗单独记录**(`consumed`):与网关自己的计价是两本账,分开才能发现偏差。

内存约束:产物本地化写入磁盘不驻留内存;轮询调度器单实例批量取任务;快照缓存每资源仅保留最新一份;缩略图展示用 URL 加载,解码交给浏览器。

### 7.1 可运行的验证

| 层次 | 命令 | 覆盖 |
|---|---|---|
| 单元与集成 | `go test -race ./...` | 归一化、任务生命周期、路由、计费、存储 |
| 静态检查 | `go vet ./...`、`gofmt -l cmd/ internal/` | 类型与格式 |
| 前端 | `cd web && tsc -b && oxlint && vite build` | 类型、lint、打包 |
| 文案规则 | `node scripts/check-copy.js` | 界面只保留标签、数值与操作动词 |
| 进程级 | `sh scripts/smoke/run.sh` | 真实二进制 + 真实 HTTP + 真实上游 + 真实浏览器 |

进程级套件分五段，共 99 项检查：

| 段 | 文件 | 覆盖 |
|---|---|---|
| 冒烟 | `scripts/smoke/smoke.js` | 插件从磁盘加载、密钥脱敏、文生文、文生图、**图生图**、异步视频提交、账号池归一化、动作执行与审计、工作台聚合（含 `resources` 与 `alerts`）、任务列表与统计、生成价格表、控制台首页 |
| 就绪检查 | `scripts/smoke/ready-check.js` | 端口被残留进程占住时，就绪探测是否会误报通过 |
| 重启恢复 | `scripts/smoke/restart.js` | 进程被 SIGKILL 后任务仍存在、上游绑定未丢失、重启后最终成功、进度到 100、状态变迁完整记录 |
| 独立核对 | `scripts/smoke/audit-check.js` | 用与审计相同的方式直接查接口：归一化的余额是否真的到达客户端、生成价格表是否有内置条目 |
| 控制台 | `scripts/smoke/ui-check.js` | 真实浏览器渲染：工作台指标条、渠道卡片、异常区块、资源抽屉标签页、账号状态归一化、冷却绝对时间、**余额面板**（剩余、已用、总额、重置时间）、生成任务四个指标、任务产物缩略图、**插件页命名归一化**（显示名为品牌名、ID 无连字符、分类标签可见、显示名互不相同） |

图生图与控制台渲染这两项是审计后补上的：接口存在不等于端到端可用，
页面存在不等于界面真的把数据画了出来。余额面板与生成价格表是第二轮审计
后补上的：归一化在服务端做完却没下发到界面，与没做归一化没有区别。
就绪检查是第三轮审计后补上的：套件在被测进程根本没服务时也报通过，
就等于没有验证。

两条规则让套件不会被残留进程骗过：

- **端口由系统分配**而不是写死。写死的端口会被上一轮遗留的进程占住，
  下一轮的报错（EADDRINUSE）与真正的原因无关。
- **就绪探测带本次运行独有的管理员令牌**。只探测 `/healthz` 是不够的：
  任何监听该端口的进程都会应答它。带令牌的请求只有本次的网关会应答，
  残留的网关会拒绝——于是套件如实报失败。日志里的横幅不能用作判据：
  它在监听器绑定之前就打印了。

---

## 8. 完整数据模型

### 8.1 模型分层

```mermaid
flowchart LR
  subgraph 已有模型
    Provider --> ApiKey
    Provider --> RouteRule
    ApiKey --> Project
    DecisionLog --> CostReport
  end
  subgraph 本次新增
    Account --> Availability
    Quota --> Availability
    Notice --> ResourceSnapshot
    Account --> ResourceSnapshot
    GenerationTask --> Artifact
    GenerationTask --> TaskEvent
    ManagementAction --> Account
  end
  Provider --> Resolution
  Provider --> GenerationTask
  Account --> ResourceSnapshot
```

设计边界:

- **请求模型**描述客户端意图,不绑定上游字段
- **路由模型**描述执行资源的选择,不承载任务状态
- **任务模型**描述生命周期与产物,不承载展示层聚合值
- **管理模型**描述上游快照,不参与对话请求体转换
- **私有字段**统一进入 `Extra`,不作为核心逻辑依赖

### 8.2 已有模型(保留)

| 模型 | 职责 | 本次扩展 |
|---|---|---|
| `Provider` | 上游执行资源 | `management_key`；生成能力与管理资源由插件声明（`driver.Spec`），渠道通过 driver 间接获得 |
| `ApiKey` / `Project` | 调用方与配额 | 不变 |
| `RouteRule` | 模型匹配、模型改写、候选渠道 | 可选 `request_kinds`,限定规则适用请求类型 |
| `DecisionLog` | 每次请求的路由与成本审计 | `request_kind`、`task_id` |
| `CostReport` | 成本聚合 | 新增按请求类型与生成类型的分组 |

### 8.3 请求与路由模型

请求类型枚举用于按能力筛选渠道:

```go
// internal/router/dispatcher.go

type RequestKind string

const (
	RequestKindChat      RequestKind = "chat"
	RequestKindEmbedding RequestKind = "embedding"
	RequestKindImage     RequestKind = "image"
	RequestKindVideo     RequestKind = "video"
)

// MediaKindOf maps a request kind to the generation capability it needs.
func MediaKindOf(kind RequestKind) (string, bool)
```

路由层复用既有的两个模型，不另立一套同义类型:

| 模型 | 位置 | 职责 |
|---|---|---|
| `Resolution` | `internal/router/dispatcher.go` | 路由输出：命中的规则、候选渠道、是否来自会话亲和、改写后的模型名 |
| `DecisionStep` | `internal/model/types.go` | 单次尝试的审计条目：渠道、动作（含拒绝原因）、状态码、耗时、出口协议、转换损失 |

`DecisionStep.Action` 记录候选被接受或拒绝的原因，因此"为什么没走这个渠道"
在审计日志里可见，不需要第二套候选结构。

生成类请求的输入在 `internal/proxy/generation.go` 中解析：只读取模型、提示词与
数量，其余字段原样转发上游，因此不存在需要持久化的"生成请求模型"。

准入规则按以下顺序计算,拒绝原因保持结构化:

1. 模型与 `request_kind` 支持（`ResolveForKind` 按生成能力筛选）
2. provider 状态、余额、熔断与限流
3. 协议能力(仅 chat / embedding)
4. 成本、延迟、权重与会话亲和排序

管理面的账号状态不直接进入 provider 级准入,除非该 provider 的全部账号均不可用,
且上游能够提供这个判断。

### 8.4 生成任务与产物模型

```go
// internal/gen/model.go

type TaskState string

const (
	TaskSubmitted TaskState = "submitted"
	TaskRunning   TaskState = "running"
	TaskSucceeded TaskState = "succeeded"
	TaskFailed    TaskState = "failed"
	TaskExpired   TaskState = "expired"
	TaskCancelled TaskState = "cancelled"
)

type UpstreamBinding struct {
	ProviderID string `json:"provider_id"`
	TaskID     string `json:"task_id"`
	PollPath   string `json:"poll_path"`
	CancelPath string `json:"cancel_path,omitempty"`
}

type Artifact struct {
	Type      string  `json:"type"` // image / video
	URL       string  `json:"url"`
	LocalPath string  `json:"local_path"`
	MIME      string  `json:"mime"`
	Duration  float64 `json:"duration,omitempty"`
	Bytes     int64   `json:"bytes,omitempty"`
	SHA256    string  `json:"sha256,omitempty"`
}

type ConsumedAmount struct {
	Amount   float64 `json:"amount"`
	Unit     string  `json:"unit"`             // points / credits / tokens / currency
	Currency string  `json:"currency,omitempty"`
}

type GenerationTask struct {
	ID             string          `json:"id"`
	RequestID      string          `json:"request_id"`
	Kind           RequestKind     `json:"kind"`
	Mode           string          `json:"mode"` // sync / async
	Model          string          `json:"model"`
	Prompt         string          `json:"prompt"`
	State          TaskState       `json:"state"`
	Progress       float64         `json:"progress"`
	Artifacts      []Artifact      `json:"artifacts"`
	Error          string          `json:"error"`
	Upstream       UpstreamBinding `json:"upstream"`
	ProviderID     string          `json:"provider_id"`
	ProviderName   string          `json:"provider_name"`
	APIKeyID       string          `json:"api_key_id"`
	CostUSD        float64         `json:"cost_usd"`
	CostKnown      bool            `json:"cost_known"`
	Consumed       *ConsumedAmount `json:"consumed,omitempty"`
	LatencyMs      int64           `json:"latency_ms"`
	PollCount      int             `json:"poll_count"`
	NextPollAt     *time.Time      `json:"next_poll_at"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	Extra          map[string]any  `json:"extra,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	FinishedAt     *time.Time      `json:"finished_at"`
}

type TaskEvent struct {
	TaskID    string     `json:"task_id"`
	From      TaskState  `json:"from"`
	To        TaskState  `json:"to"`
	Progress  float64    `json:"progress"`
	Message   string     `json:"message,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}
```

不变量:

- `Upstream.TaskID` 非空后,`ProviderID` 不再改变
- `Artifacts` 只在上游明确成功或提供部分产物时写入
- `State` 的变化必须同时写入 `TaskEvent`
- `Prompt` 截断 2000 字符;原始请求体不进入任务表

### 8.5 管理面模型

```go
// internal/mgmt/model.go

// AccountState 是跨上游统一的账号状态枚举。
type AccountState string

const (
	AccountReady    AccountState = "ready"
	AccountCooldown AccountState = "cooldown"
	AccountDisabled AccountState = "disabled"
	AccountError    AccountState = "error"
	AccountUnknown  AccountState = "unknown"
)

type Availability struct {
	State           AccountState `json:"state"`
	Reason          string       `json:"reason,omitempty"`
	Scope           string       `json:"scope,omitempty"` // account / model / provider
	NextAvailableAt *time.Time   `json:"next_available_at,omitempty"`
	ResetAt         *time.Time   `json:"reset_at,omitempty"`
	Policy          *ResetPolicy `json:"policy,omitempty"`
}

type ResetPolicy struct {
	Kind          string `json:"kind"` // fixed_window / rolling_window / exponential_backoff / manual
	PeriodSeconds int64  `json:"period_seconds,omitempty"`
	BackoffLevel  int    `json:"backoff_level,omitempty"`
}

type Account struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Provider     string         `json:"provider"`
	Availability Availability   `json:"availability"`
	Message      string         `json:"message,omitempty"`
	Success      int64          `json:"success"`
	Failed       int64          `json:"failed"`
	Plan         string         `json:"plan,omitempty"`
	Email        string         `json:"email,omitempty"`
	Extra        map[string]any `json:"extra,omitempty"`
}

type Quota struct {
	Kind      string     `json:"kind"` // currency / tokens / points / unlimited
	Total     float64    `json:"total"`
	Remaining float64    `json:"remaining"`
	Used      float64    `json:"used"`
	Currency  string     `json:"currency,omitempty"`
	ResetAt   *time.Time `json:"reset_at,omitempty"`
	// Policy 描述额度何时恢复，与 ResetAt 分开：额度可以按固定窗口重置，
	// 而 ResetAt 只是下一个重置时刻。
	Policy *ResetPolicy `json:"policy,omitempty"`
}

type UsageBucket struct {
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Success int64     `json:"success"`
	Failed  int64     `json:"failed"`
}

type Notice struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Level    string     `json:"level"` // info / warning / critical
	StartsAt *time.Time `json:"starts_at,omitempty"`
	EndsAt   *time.Time `json:"ends_at,omitempty"`
	Content  string     `json:"content,omitempty"`
}

type ResourceSnapshot struct {
	ProviderID string       `json:"provider_id"`
	ResourceID string       `json:"resource_id"`
	Title      string       `json:"title,omitempty"`
	Type       string       `json:"type"` // accounts / usage / notices / quota
	Accounts   []Account    `json:"accounts,omitempty"`
	Buckets    []UsageBucket `json:"buckets,omitempty"`
	Notices    []Notice     `json:"notices,omitempty"`
	Quota      *Quota       `json:"quota,omitempty"`
	Error      string       `json:"error,omitempty"`
	FetchedAt  time.Time    `json:"fetched_at"`
}
```

`Availability` 的规则:

- 上游给绝对截止时间:直接写入 `NextAvailableAt`
- 上游给相对秒数:以 `FetchedAt + seconds` 转成绝对时间
- 只有冷却状态:保留状态,时间为空
- `RemainingSeconds` 与"冷却至 + 剩余"由读取时计算,不持久化
- `ResetAt` 表示额度重置,`NextAvailableAt` 表示账号重新可用,两者独立

### 8.6 管理动作模型

```go
// internal/mgmt/action.go

type ManagementAction struct {
	ID         string         `json:"id"`
	Actor      string         `json:"actor"`
	ProviderID string         `json:"provider_id"`
	ResourceID string         `json:"resource_id"`
	ActionID   string         `json:"action_id"`
	EntityID   string         `json:"entity_id"`
	EntityName string         `json:"entity_name,omitempty"`
	StatusCode int            `json:"status_code"`
	Error      string         `json:"error,omitempty"`
	Request    map[string]any `json:"request,omitempty"` // 已脱敏
	CreatedAt  time.Time      `json:"created_at"`
}
```

### 8.7 存储与派生边界

| 数据 | 存储位置 | 生命周期 |
|---|---|---|
| `GenerationTask` / `TaskEvent` | SQLite | 持久化,按任务保留期清理 |
| `Artifact` | SQLite 元数据 + `data/media/` 文件 | 持久化,容量上限控制 |
| `ManagementAction` | SQLite | 持久化,审计保留期 |
| `Account` / `UsageBucket` / `Notice` | 内存 `ResourceSnapshot` | 刷新整体替换,重启重新拉取 |
| 路由结果 | `DecisionLog` 的决策链 | 持久化 |
| 生成请求原始体 | 请求生命周期内 | 不落库,按请求上限读取 |
| 剩余冷却秒数、账号统计、成功率 | 无 | 查询或渲染时计算 |

### 8.8 标识与时间

- 网关实体 id 使用 UUID,客户端任务号与上游任务号分开保存
- `request_id` 关联一次客户端调用;`task_id` 关联一次生成任务
- 所有时间持久化为 UTC,界面按本地时区显示
- 所有金额携带币种与 `cost_known`,未知价格不按零计

---

## 9. 已确定的取舍

- **prompt 入库**(截断 2000 字符):画廊的价值在于"这个图是怎么生成的",不存 prompt 画廊只剩图片墙。决策日志仍然不存对话原文,两张表的查询模式与敏感度不同
- **任务失败不自动重提交**:按次扣费的副作用决定了重试必须是人的决定
- **生成请求不走 IR**:字段无跨厂商语义,归一没有收益;网关的价值在生命周期管理
- **产物本地化默认开启**:上游 URL 时效性 + 个人部署单机磁盘可用;容量上限可配
- **回调(webhook)暂不支持**:个人部署通常没有稳定公网入口,轮询模式覆盖全部上游;协议映射已预留扩展位
