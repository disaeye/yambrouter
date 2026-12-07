# 渠道插件 (Channel Plugins)

本目录用于**在不重新编译二进制的前提下**新增或覆盖上游渠道类型。

> **推荐在控制台操作**：打开「渠道插件」页即可新增、编辑、覆盖、删除，
> **保存后立即生效**，无需登录服务器、无需手写 JSON、无需重启。
> 本目录中的 JSON 文件是同一份定义在磁盘上的形态，适合版本管理与批量投放；
> 两种方式等价，可混用（控制台写入的就是这里的文件）。

## 方式一：控制台（推荐）

1. 侧栏进入 **渠道插件**
2. 点「新增插件」，填写标识、类别、默认地址、出口协议、鉴权方式、探测路径；
   上游若提供余额接口，在「余额查询」中用字段路径声明取值位置
3. 点「校验」确认无误，再点「保存并生效」

想改内置渠道（例如让它走内网镜像）：在列表中点该内置项的「覆盖」，改完保存；
删除该文件即恢复出厂默认。

想用别的工具投放文件（配置管理、边车）：写好 JSON 后点页面的「重载目录」，
或调用 `POST /api/v1/plugins/reload`。

## 方式二：直接写文件

每个 `*.json` 文件定义一个渠道插件。文件名建议与 `driver` 同名（控制台即如此写）。

```bash
# 以内置渠道为模板（含完整字段）
curl -s -H "X-Admin-Token: $TOKEN" \
  'http://localhost:8899/api/v1/drivers?raw=manifest' | jq '.items[0]' > plugins/mycompany.json
# 编辑后重载，无需重启
curl -s -X POST -H "X-Admin-Token: $TOKEN" http://localhost:8899/api/v1/plugins/reload
```

## 控制台 API

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/v1/plugins` | 列表（含内置/外部标记、来源文件、**加载错误**、目录、计数） |
| GET | `/api/v1/plugins/{id}` | 单个插件完整定义 |
| POST | `/api/v1/plugins` | 新建/编辑（`previous_id` 改名，`dry_run` 预演不落盘） |
| POST | `/api/v1/plugins/validate` | 校验并回报将采用的默认值与目标文件名 |
| POST | `/api/v1/plugins/reload` | 重新读取插件目录 |
| DELETE | `/api/v1/plugins/{id}` | 删除外部插件（回报受影响渠道数） |

写操作需要 `admin` 作用域令牌；`readonly` 令牌会被拒绝（403）。

## 工作台与生成任务接口

插件声明的 `resources` 与 `media` 在控制台由这些接口驱动：

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/v1/workbench` | 渠道卡片、账号统计、今日请求与成本、资源列表、告警 |
| GET | `/api/v1/providers/{id}/resources/{rid}` | 归一化结果（账号、用量桶、公告、余额） |
| POST | `/api/v1/providers/{id}/resources/{rid}/refresh` | 强制刷新 |
| POST | `/api/v1/providers/{id}/actions/{aid}` | 执行动作，body 携带规范实体 |
| GET | `/api/v1/management/actions` | 管理动作审计记录 |
| GET | `/api/v1/media` | 生成任务列表（过滤 kind/state/model/provider_id/range） |
| GET | `/api/v1/media/stats` | 生成页头的计数与成功率 |
| GET | `/api/v1/media/{id}` | 单个任务（含状态变迁） |
| POST | `/api/v1/media` | 控制台提交生成任务 |
| POST | `/api/v1/media/{id}/retry` | 手动重试（创建新任务） |
| POST | `/api/v1/media/{id}/cancel` | 取消任务 |

## 字段说明

| 字段 | 必填 | 说明 |
|---|:---:|---|
| `driver` | ✅ | 唯一标识，小写字母/数字/`_`，会写入渠道的 driver 字段 |
| `display_name` | ✅ | 控制台显示名，填品牌名本身 |
| `category` | | `official` / `tokenplan` / `aggregator` / `selfhosted` / `generic` |
| `default_protocol` | | 默认出口协议，如 `openai.chat`、`anthropic.messages` |
| `default_base_url` | | 新建渠道时的默认地址（自托管中转可留空，由运维填写） |
| `default_endpoints` | | 能力面：该渠道接受的出口协议列表 |
| `default_models` | | 默认模型列表，`*` 表示全部 |
| `description` | | 控制台说明文字 |
| `auth` | | 鉴权方式，见下 |
| `probe` | | 健康检查端点 |
| `quota` | | 余额查询映射，见下 |
| `models` | | 模型列表拉取声明，见下 |
| `quota_mode` | | 额度模式固定值，见下 |
| `resources` | | 上游管理资源（账号池、用量、公告），见下 |
| `media` | | 生成能力（生图、生视频），见下 |
| `management_key_required` | | 需要独立的管理密钥（管理接口与推理密钥不同时） |
| `brand_color` | | 控制台徽标颜色 |

### 命名规则

**`driver`（标识）**：小写字母、数字，单词之间用 `_` 分隔。不能以 `_` 开头、
结尾或连续出现。校验时不合规直接报错，不会静默接受。

`new_api`、`one_api` 这样带下划线的写法是规范；连字符不允许。

**`display_name`（显示名）**：填品牌名本身，不加定位后缀。

渠道处在什么位置由 `category` 表达，控制台在插件卡片上单独显示分类标签，
所以显示名里不需要再重复一遍。写 `DeepSeek` 而不是 `DeepSeek 官方 API`；
写 `CliProxyAPI` 而不是 `CliProxyAPI 本地代理`。

定位说明写在 `description` 里，它在卡片上单独一行。

品牌名本身带后缀的照原样写：`Antigravity Manager` 的 `Manager` 是产品名的一部分。

**`category`（分类）**：五个固定值之一，控制台按它分组并配色。

| 取值 | 含义 | 控制台标签 |
|---|---|---|
| `official` | 厂商一方 API | 官方直连 |
| `tokenplan` | 厂商订阅套餐 | 官方套餐 |
| `aggregator` | 第三方多厂商聚合 | 聚合平台 |
| `selfhosted` | 使用者自己部署的中转或代理 | 自建中转 |
| `generic` | 通用兼容端点 | 通用兼容 |

自建的开源中转与本地 / 反向代理是同一类东西：都是使用者自己部署、自己指向上游
的软件，因此合并为 `selfhosted` 一个分类。旧版本写下的 `opensource` 与 `proxy`
仍能加载，它们会被归一化到这个分类。

### auth（凭据放置方式）

| scheme | 行为 |
|---|---|
| `bearer` | `Authorization: Bearer <key>`（默认） |
| `x-api-key` | `x-api-key: <key>`，并自动带 `anthropic-version: 2023-06-01` |
| `header` | 自定义头，需同时给 `header`，可选 `prefix` |
| `query` | 拼到查询串，需给 `query_param`（默认 `key`） |
| `none` | 不发送凭据（本地代理） |

### probe（健康检查）

| 字段 | 说明 |
|---|---|
| `path` | 追加到 base_url 后的路径；留空表示不做探测 |
| `strip_v1` | 拼接前去掉 base_url 结尾的 `/v1`（管理接口常不在 `/v1` 下） |

### quota（余额查询，声明式字段映射）

厂商余额接口的 JSON 结构各不相同。`quota` 用**路径语法**描述取值位置，因此新厂商通常无需写代码：

- `data.total_credits` — 嵌套对象
- `balance_infos[0].currency` — 数组元素

| 字段 | 说明 |
|---|---|
| `path` | 余额接口路径 |
| `type` | `currency` / `tokens` / `points` / `unlimited` |
| `currency` | 默认币种；`currency_path` 可从响应中读取 |
| `scale` | 原始值除数（如 New-API 点数 → 美元：`500000`） |
| `total` / `remaining` / `used` | 三个金额字段的取值路径 |
| `derive` | 缺失金额的推导方式：`total=remaining+used`、`remaining=total-used`、`used=total-remaining` |
| `unlimited` | 布尔路径，为真表示无限额度 |
| `available` | 布尔路径，为假表示欠费 |
| `success` / `message` | 响应级成功标志与错误文案路径（标志为假时报错而非记为零余额） |
| `expires_at` / `expires_at_ms` / `reset_at` | 时间戳路径 |

### models（模型列表拉取）

上游的模型列表接口形状几乎一致，只有两种：OpenAI / Anthropic 兼容端点返回
`{"data":[{"id":...}]}`，Gemini 原生端点返回 `{"models":[{"name":"models/x"}]}`。
不声明 `models` 时按渠道能力面自动选择：纯 Gemini 渠道用原生路径与
`models[].name`（含 `models/` 前缀剥离），其余用 `/v1/models` + `data[].id`。
只有形状特殊的上游才需要声明：

```json
"models": {"path": "/api/models", "items_path": "list[].id", "strip_prefix": "vendor/", "limit": 200}
```

| 字段 | 说明 |
|---|---|
| `path` | 模型列表接口，默认 `/v1/models` |
| `items_path` | 名称在响应里的位置，默认 `data[].id`；指向对象时依次读 `id` / `name` / `model` 键 |
| `strip_prefix` | 从每个名称剥掉的前缀（Gemini 的 `models/`） |
| `strip_v1` | 拼接前去掉 base_url 结尾的 `/v1` |
| `auth` | 覆盖默认鉴权 |
| `limit` | 清单长度上限，默认 500 |

拉取动作在控制台渠道表单的「支持模型」处触发，勾选确认后才写入字段；
上游报错时错误原样展示，不会写入任何内容。

### quota_mode（额度模式）

额度模式描述渠道的额度怎么算、耗尽了网关怎么办。它与分类是两件事：同一套自建
中转在不同部署上可能按量、可能包月、也可能不限量，所以它由插件声明或者使用
者在每个渠道上选，而不是从分类推断。

| 取值 | 含义 | 耗尽后的网关行为 |
|---|---|---|
| `payg` | 按量计费，余额随使用递减 | 停止选中该渠道，直到使用者充值 |
| `plan` | 订阅套餐，额度按周期恢复 | 暂停该渠道，周期到达后自动重新可用 |
| `unlimited` | 网关不判断额度 | 从不因额度跳过该渠道 |

不声明 `quota_mode` 时：官方与聚合插件若带余额接口则按 `payg` 处理；自建插件
默认为 `unlimited`，使用者在渠道表单里自行选择。

官方厂商的条款不留选择余地时，插件应当直接声明：

```json
"quota_mode": "payg"
```

### resources（上游管理资源）

上游管理接口提供的都是**实体列表**，控制台把它归一成账号、用量桶、公告三类，
外加余额这种单值资源，插件只需声明「取哪个路径」与「哪个词算哪种状态」。

| 字段 | 说明 |
|---|---|
| `id` | 资源标识，插件内唯一（如 `accounts`） |
| `title` | 控制台显示名 |
| `type` | `accounts` / `usage` / `notices` / `quota` |
| `fetch.path` | 接口路径 |
| `fetch.items_path` | 列表在响应里的位置；留空表示响应本身是数组（`quota` 不读列表） |
| `fetch.strip_v1` | 拼接前去掉 base_url 结尾的 `/v1` |
| `fetch.auth` | 覆盖默认鉴权（管理密钥通常与推理密钥不同） |
| `mapping` | 上游字段到规范字段的映射，见下 |
| `actions` | 可在控制台执行的行内动作 |
| `interval` | 后台刷新间隔（秒）；每个资源按自己的间隔计时，不共用一个全局间隔 |

`mapping` 支持的规范字段：

| 字段 | 说明 |
|---|---|
| `id` / `name` / `provider` / `email` / `plan` | 标识与展示字段 |
| `state.path` | 上游状态字段路径 |
| `state.states` | 状态词 → 规范状态（`ready` / `cooldown` / `disabled` / `error`） |
| `state.bool` | 布尔字段 → 状态（如 `disabled` 字段为真即 `disabled`） |
| `cooldown_until` / `next_available_at` | 冷却截止时间（绝对时间） |
| `next_available_seconds` | 冷却剩余秒数；网关会转成绝对时间 |
| `success` / `failed` | 计数 |
| `message` | 状态说明 |
| `title` / `level` / `starts_at` / `ends_at` / `content` | 公告字段 |
| `start` / `end` | 用量桶的时间边界 |
| `quota_kind` / `quota_currency` | 余额种类（`currency` / `tokens` / `points`）与币种 |
| `quota_total` / `quota_remaining` / `quota_used` | 余额的三个金额路径 |
| `quota_reset_at` / `quota_expires_at` | 额度重置与过期时间（绝对时间） |
| `quota_unlimited` | 布尔路径，为真表示无限额度 |
| `quota_scale` | 原始值除数 |
| `reset_policy_kind` | 重置方式（`fixed_window` / `rolling_window` / `backoff`） |
| `reset_policy_period_seconds` | 重置周期（秒） |
| `reset_policy_backoff_level` | 退避级别 |

**路径与字面量的区别**：带 `quota_total` / `quota_remaining` / `quota_used` /
`quota_reset_at` / `quota_expires_at` / `quota_unlimited` 的是**路径**，指向上游
响应里的取值位置；`quota_kind` / `quota_currency` / `reset_policy_kind` /
`reset_policy_period_seconds` / `reset_policy_backoff_level` 是**字面量**，直接
写进规范模型，不从上游读。

因此 `quota_kind` 写 `"currency"` 而不能写 `"kind"`——后者会被当作字面量
`kind`，界面上就会显示 `kind` 而不是 `currency`。余额金额同理：写
`"quota_total": "balance_infos[0].total_balance"` 才能取到金额，写
`"quota_total": "total_balance"` 在嵌套响应里取不到。

`quota_kind` 留空时默认为 `currency`，`quota_currency` 留空时默认为 `USD`。
`quota_used` 留空且总额与剩余都有时，网关按 `已用 = 总额 - 剩余` 推导。

额度重置与账号可用是**两个独立事实**：账号可能已经能用而额度尚未恢复，
因此 `quota_reset_at` 与 `next_available_at` 分别记录。

取不到任何金额时网关会报错，而不是记成零余额——零余额会让一个可用渠道看起来已耗尽。

动作：

| 字段 | 说明 |
|---|---|
| `id` / `label` | 动作标识与按钮文字 |
| `method` / `path` | 上游接口 |
| `body` | 请求体；字符串中的 `$id`、`$name` 取当前行的规范字段 |
| `confirm` | 执行前要求确认 |
| `tone` | `danger` 表示危险动作 |

`$id` 引用的是**归一化后的**实体标识，不是上游字段名，因此动作与上游解耦。

### media（生成能力）

生成类接口没有跨厂商统一标准。请求体直通上游，响应侧按声明的路径取值并归一。

| 字段 | 说明 |
|---|---|
| `kinds` | 支持的类型：`image` / `video` |
| `image.mode` | `sync` 或 `async` |
| `image.path` / `image.edit_path` | 生图与图生图路径 |
| `image.artifacts` / `image.artifacts_b64` | 产物地址与 base64 产物的路径 |
| `video.mode` | `sync` 或 `async` |
| `video.path` / `video.task_id` | 提交路径与上游任务号字段 |
| `video.poll.path` | 轮询路径，`{task_id}` 会被替换 |
| `video.poll.status` | 上游状态字段路径 |
| `video.poll.status_map` | 状态词 → 规范状态（`running` / `succeeded` / `failed`） |
| `video.poll.artifacts` | 产物地址路径 |
| `video.poll.progress` | 进度百分比路径 |
| `video.cancel.path` | 取消接口路径 |
| `consumed.amount` | 上游回报的本次消耗数额的路径 |
| `consumed.unit` | 消耗单位（`points` / `credits` / `tokens` / `currency`） |
| `consumed.currency` | 金额单位，仅当 `unit` 为 `currency` 时有意义 |

路径支持数组通配：`data[].url`、`data.videos[*].url`。

`consumed` 与网关自己的计价是两本账，分开记录才能发现计费偏差；不声明则不记录，
网关不会去猜。

### 完整示例：带余额查询的聚合平台

```json
{
  "driver": "acme",
  "display_name": "Acme AI",
  "category": "aggregator",
  "description": "多厂商聚合路由，可读取美元 Credits 余额与消耗",
  "default_protocol": "openai.chat",
  "default_base_url": "https://api.acme.example/v1",
  "default_endpoints": ["openai.chat", "anthropic.messages"],
  "auth": { "scheme": "bearer" },
  "probe": { "path": "/v1/models" },
  "quota": {
    "path": "/v1/billing",
    "type": "currency",
    "currency": "USD",
    "total": "data.limit",
    "used": "data.spent",
    "derive": "remaining=total-used"
  }
}
```

### 完整示例：带账号池与生图能力的本地代理

```json
{
  "driver": "cpa_like",
  "display_name": "CPA 类",
  "category": "selfhosted",
  "description": "本地 CLI 逆向 / 桥接代理进程，账号池由上游自行调度",
  "default_protocol": "openai.chat",
  "default_base_url": "http://127.0.0.1:8317",
  "default_endpoints": ["openai.chat"],
  "auth": { "scheme": "none" },
  "probe": { "path": "/v1/models" },
  "management_key_required": true,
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
        "cooldown_until": "quota_cooldown_until",
        "success": "success",
        "failed": "failed"
      },
      "actions": [
        {
          "id": "reset-cooldown",
          "label": "清除冷却",
          "method": "POST",
          "path": "/v0/management/reset-quota",
          "body": { "auth_index": "$id" },
          "confirm": true
        }
      ],
      "interval": 30
    }
  ],
  "media": {
    "kinds": ["image"],
    "image": {
      "mode": "sync",
      "path": "/v1/images/generations",
      "artifacts": "data[].url"
    }
  }
}
```

## 行为说明

- **可覆盖内置渠道**：若 `driver` 与内置渠道同名，本目录的定义**优先生效**，可用于把内置渠道指向内网镜像，无需重新编译。
- **失败隔离**：单个文件格式错误只会被记录并跳过，不影响其他插件与内置渠道启动。
- **严格解析**：出现未知字段会直接报错，避免拼写错误被静默忽略、以为配置已生效。
- **需要写代码的场景**：若上游既不是标准 HTTP JSON、也不符合上述任何模式（如需多步握手、非 JSON 响应、特殊签名），请在 `internal/driver/` 下用 Go 实现 `Driver` 接口；两种插件在注册表中完全等价，路由层不区分。
