# YamBRouter

YamBRouter 是一款面向现代多大模型、多上游渠道的高可用、轻量级智能 AI 网关与路由平台。

它提供工业级的协议双向透明转换、智能模型路由、会话亲和保持、速率与并发限制、熔断自愈、多租户额度账本，并内置基于 React 19 + Tailwind CSS 4 的单页管理控制台。

---

## 🌟 核心特性

- 🚀 **单二进制极简交付**：后端 Go + 前端 React 静态资源内嵌 (`embed.FS`)，纯 Go 嵌入式 SQLite 存储，零外部数据库依赖，开箱即用。
- 🔄 **四协议自由混搭**：OpenAI Chat / OpenAI Responses (Codex) / Anthropic Messages / Gemini Contents 共 4 种协议族，**入口与出口任意组合（16/16 全通）**，双向 SSE 实时转码。自研 IR 归一层保证转换损失显式上报，字段绝不静默丢失。
- 🎯 **智能路由与调度引擎**：支持正则通配规则、按优先级主备 Failover、权重轮询分流、长会话粘性保持 (Session Affinity) 及模型动态别名映射。
- 🧩 **渠道类型插件化**：上游渠道类型不是写死的枚举，而是自描述插件。新增/覆盖渠道只需放入一个 `plugins/*.json` 声明文件（鉴权方式、探测路径、余额字段映射均可声明），**无需修改代码、无需重新编译**；特殊协议仍可用 Go 实现 `Driver` 接口，两种插件在注册表中完全等价。
- 🛡️ **工业级多层高可用容灾**：Provider 级滑动窗口速率限制 (RPM)、在途并发限制、三态智能熔断器、自适应 `Retry-After` 退避与透明故障秒级重试。
- 🌐 **传输隔离与代理池**：按渠道隔离独立的 HTTP 连接池，完整支持配置 HTTP、HTTPS、SOCKS5 代理路由 (`proxy_url`)。
- 💳 **多租户 API Key 与账本体系**：双阶段原子 Token 预扣与精准结算，额度使用量独立于审计日志生命周期持久化。
- 📊 **可视化运维大盘**：内置实时 Dashboard、渠道健康监控、延迟测速、余额同步、可视化路由模拟器、决策全链路审计日志与 Prometheus `/metrics` 导出。
- 🧭 **运维中心**：**请求追踪瀑布图**（每请求/每上游尝试/每协议转换，含重试链与转换损失）、**响应缓存**统计与开关、**控制面令牌**管理（作用域 + TOTP 配对 + 一次性恢复码）。
- 📈 **成本报表**：按模型/渠道/密钥展示实际花费与占比，价格表可在页面直接编辑；**未定价请求显式告警**（明确标注总额未包含它们），点击即可补价。
- 💰 **真实成本与智能调度**：内置模型单价表（可配置覆盖），按请求输出金额与分项；支持按**成本**或**延迟**选路（`X-Yamb-Routing-Strategy`），优先级始终优先。未知价格标记为 unknown 而非按 0 计。
- ⚡ **精确匹配响应缓存**：相同请求直接命中，省下上游调用与费用（默认关闭）。命中不计上游费用，且**策略执行后才入库**——被拦截/脱敏的响应绝不入缓存。
- 🧩 **提示词策略与内容护栏**：网关侧统一注入 system prompt 与变量替换（保留损失记账、不破坏 prompt cache 断点）；内容护栏支持 block / redact / flag 及外部分类器 Hook，默认放行。
- 👥 **多项目共享配额**：按项目（团队）设定 token / 金额预算、RPM、并发与过期；密钥增发**无法绕过**团队预算，删除项目仅解绑密钥。
- 🔍 **请求追踪与决策对比**：每请求 / 每尝试 / 每转换的 span（零依赖，含 Grafana 看板模板）；从审计日志一键对比"实际决策 vs 当前配置"。
- 🔌 **Responses 协议 WebSocket**：`GET /v1/responses/ws`，复用全部 HTTP 语义（鉴权、限额、路由、故障转移、计费）。
- 🔐 **控制面加固**：具名管理员令牌（仅存摘要）、admin / readonly 作用域、**TOTP 二次验证**（RFC 6238）与恢复码、暴力破解锁定、操作可归因到具体令牌。
- 🧩 **插件全生命周期可视化**：控制台「渠道插件」页可新增、编辑、覆盖内置、删除、校验与重载渠道类型，**保存后立即生效**（无需重启）；manifest 加载失败在页面显式告警，不再只藏在启动日志里。
- 🖥 **统一工作台**：所有渠道的余额、账号池、冷却倒计时与维护公告集中在首页；上游特有的信息由插件声明字段映射，**网关归一为统一模型**，无需为每个厂商写一套页面代码。余额与账号池是两类实体：前者回答「还剩多少」，后者回答「哪个凭据能用」。
- 🧪 **对话调试台**：控制台内置一个真实的下游客户端——选 Anthropic / OpenAI / Responses 入口协议，填网关令牌即可对话；支持流式 SSE、工具调用回环、图像输入、会话粘性、并发连发与自定义请求体，右侧同步展示真实请求体、事件流与审计决策（选中渠道、重试链、费用）。
- 🖼 **生成任务面**：文生图 / 图生图 / 文生视频，同步与异步任务同一套实体；持久化状态机、指数退避轮询、**重启后继续跟踪**、产物本地化归档、幂等提交、按件计价；产物目录有容量上限，超限删最旧，任务有跟踪时限，超时进入 `expired`。
- 🎨 **生成计价**：图片按件、视频按秒，内置主流模型价格表，新装环境直接报得出金额而不是一律「未定价」；价格可在控制台「生成价格表」页改（立刻生效），未命中的模型仍显式标注而不当作免费。
- 🔧 **上游管理动作**：清除冷却、禁用账号等操作直接在控制台触发，动作记入审计可追溯到操作者与实体。

---

## 📖 文档

| 文档 | 内容 |
|---|---|
| [docs/00-product.md](./docs/00-product.md) | 产品愿景与设计原则 |
| [docs/01-architecture.md](./docs/01-architecture.md) | 代码架构：分层、请求生命周期、并发模型 |
| [docs/02-capability-matrix.md](./docs/02-capability-matrix.md) | 能力地图：协议矩阵与功能域完成度 |
| [docs/03-roadmap.md](./docs/03-roadmap.md) | 待办清单与完成状态 |
| [docs/04-protocol-ir.md](./docs/04-protocol-ir.md) | 协议归一层设计规范 |
| [docs/05-deployment.md](./docs/05-deployment.md) | 部署指南：可写路径、环境变量、安全上线检查表、反代注意事项、自检命令 |
| [plugins/README.md](./plugins/README.md) | 渠道插件开发指南（控制台操作 + 声明式清单字段全集与示例） |
| [docs/06-workbench-design.md](./docs/06-workbench-design.md) | 工作台平台化设计：三个平面、归一化数据模型、完整数据模型与实施顺序 |
| [docs/07-frontend-experience-redesign.md](./docs/07-frontend-experience-redesign.md) | 前端体验与视觉重构：信息架构、页面方案、交互规范、组件组织与实施验收 |
| [deploy/grafana/yambrouter-dashboard.json](./deploy/grafana/yambrouter-dashboard.json) | Grafana 看板模板（14 面板） |

---

## ⚡ 快速开始

### 方式 1：直接运行预编译二进制
```bash
./yambrouter -port 8899 -db ./data/yambrouter.db -admin-token "your-admin-token"
```

### 方式 2：使用 Docker 容器部署
```bash
docker run -d \
  --name yambrouter \
  -p 8899:8899 \
  -v $(pwd)/data:/data \
  -e YAMBROUTER_ADMIN_TOKEN="your-admin-token" \
  yambrouter:latest
```

> 镜像已把数据库与插件目录都指向 `/data`（`YAMBROUTER_DB`、`YAMBROUTER_PLUGIN_DIR`），
> 因此挂载 `/data` 即可，控制台新增的插件会持久化在该卷上。
> **自建镜像或使用只读根文件系统时请留意这一点**——插件目录必须可写，
> 详见 [部署指南](./docs/05-deployment.md#2-运行时可写路径最容易踩的坑)。

启动后访问：
- **Web 控制台**：`http://localhost:8899`
- **OpenAI 兼容端点**：`http://localhost:8899/v1/chat/completions`
- **Anthropic 兼容端点**：`http://localhost:8899/v1/messages`
- **Prometheus 指标端点**：`http://localhost:8899/metrics`
