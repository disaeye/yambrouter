# 部署指南 (Deployment)

> 本文档回答"把 YambRouter 跑起来，并让控制台里的功能真的可用"。
> 配置项的完整语义见 `02-capability-matrix.md`；本节只讲部署时的取舍与陷阱。

- 最后核对：与 `Dockerfile` / `Makefile` / `internal/config/config.go` 逐项对齐

---

## 1. 交付形态

单一静态二进制（`CGO_ENABLED=0`，纯 Go，无动态依赖），前端经 `embed.FS` 内嵌。
因此**镜像里没有 Node、没有前端产物目录**，只有一个可执行文件。

```bash
make build      # 先构建前端（web/dist），再编译二进制到 bin/yambrouter
make docker     # 多阶段构建镜像
```

生产镜像基于 `alpine`，以 `nobody` 运行，只挂载一个卷。

---

## 2. 运行时可写路径（最容易踩的坑）

进程只写三个位置，**都必须在可写卷上**：

| 路径 | 内容 | 默认值 |
|---|---|---|
| `<db>` | SQLite 数据库（渠道、密钥、账本、审计） | `yambrouter.db`（相对 cwd） |
| `plugin_dir` | 渠道插件 manifest | `plugins`（相对 cwd） |
| `media_dir` | 生成产物归档 | 数据库同级的 `media/` |

产物目录有容量上限（默认 2 GiB），超限删最旧的任务产物；上限与任务跟踪时限
可配：`media_max_bytes` 与 `generation_task_ttl`（环境变量是
`YAMBROUTER_MEDIA_MAX_BYTES` 与 `YAMBROUTER_GENERATION_TASK_TTL`）。

生成类请求的计价用另一张价格表：图片按件、视频按秒。它的内置条目覆盖
主流模型，所以新装的环境直接报得出金额而不是「未定价」。要改价有两个办法：
在控制台的「成本统计 → 生成价格表」里改（改完立刻生效），或指定
`media_price_table_path` 指向一个 JSON 文件（格式与令牌价格表一致，
`{"currency":"USD","entries":[{"kind":"image","model":"seedream-4.0","rates":{"per_item":0.03}}]}`）。
文件里的条目覆盖内置条目，未覆盖的仍走内置值。环境变量是
`YAMBROUTER_MEDIA_PRICE_TABLE`。

**相对路径是相对进程工作目录解析的**。在容器里工作目录是 `/`，而 `/` 由 root 拥有、
进程以 `nobody` 运行，因此：

- 官方镜像**显式设定了**这两个变量到可写卷：
  `YAMBROUTER_DB=/data/yambrouter.db`、`YAMBROUTER_PLUGIN_DIR=/data/plugins`，
  并在构建时预建目录、chown 给 `nobody`。
- **若你自行构建镜像或改用别的启动方式**（systemd、K8s 裸容器、只读根文件系统），
  必须自己保证插件目录可写，否则控制台的「保存插件」会失败并报
  `cannot write manifest ... permission denied`。

自托管非容器部署建议：

```bash
./yambrouter \
  -db /var/lib/yambrouter/yambrouter.db \
  -admin-token "$TOKEN"
# 并用配置文件或环境变量指定插件目录：
#   YAMBROUTER_PLUGIN_DIR=/var/lib/yambrouter/plugins
```

> 用只读根文件系统（K8s `readOnlyRootFilesystem: true`）时，把 `/data` 挂成
> `emptyDir` 或 PVC，并确认 `plugin_dir` 指向它。否则除插件外，审计日志写入也会失败。

---

## 3. 环境变量

| 变量 | 作用 | 默认 |
|---|---|---|
| `YAMBROUTER_PORT` | 监听端口 | `8899` |
| `YAMBROUTER_DB` | SQLite 路径 | `yambrouter.db` |
| `YAMBROUTER_ADMIN_TOKEN` | **单个**管理员令牌（旧式） | 空（控制面开放） |
| `YAMBROUTER_MEMORY_LIMIT_MB` | 设置 `GOMEMLIMIT` | `0`（不限） |
| `YAMBROUTER_DEFAULT_MODEL` | 请求未带 model 时的兜底 | 内置值 |
| `YAMBROUTER_PLUGIN_DIR` | 插件 manifest 目录 | `plugins` |
| `YAMBROUTER_PRICE_TABLE` | 覆盖内置模型单价表 | 空（用内置表） |

更细的配置（多管理员令牌、提示词策略、内容护栏、响应缓存）写在 **JSON 配置文件**里，
用 `-config <path>` 指定；`SIGHUP` 可热重载其中的热值。

---

## 4. 安全上线检查表

按影响面排序，**建议逐条确认**：

1. **设置管理员凭据** —— 不设令牌时控制面（`/api/v1/*`）是开放的，仅适用于可信内网。
   生产环境请设 `YAMBROUTER_ADMIN_TOKEN`，或更好：用配置文件的 `admin_tokens`
   建**具名令牌**（按 SHA-256 摘要存储，可单独撤销、可归因）。
2. **给令牌加二次验证** —— `require_totp: true` 创建令牌，或用
   `require_admin_totp: true` 强制所有令牌必须带 TOTP，缺失则拒绝启动。
3. **只读令牌给监控** —— Grafana / 巡检脚本用 `scope: "readonly"`，
   只读令牌对写操作返回 403，避免监控系统持有完全控制权。
4. **控制面不要直接暴露公网** —— 数据面（`/v1/*`）按客户端 key 鉴权，
   但控制面是管理员权限。用反代或内网限制来源。
5. **考虑启用护栏** —— `guardrail_rules` 可拦截/脱敏泄露的密钥与内网地址。
   默认**不放行任何拦截**（未配置即完全不干预），需要显式配置。
6. **审计保留** —— `log_retention_hours` 控制审计日志保留（默认 7 天）。

---

## 5. 反代注意事项

| 事项 | 说明 |
|---|---|
| **SSE 流式** | 必须关闭响应缓冲（nginx `proxy_buffering off`），否则流式输出会被攒成一坨 |
| **WebSocket** | 使用 `GET /v1/responses/ws` 时需允许 `Upgrade`；该端点**不走**管理鉴权中间件，由客户端 key 鉴权 |
| `X-Accel-Buffering` | 网关已对 SSE 响应设置该头（nginx 会据此禁用缓冲） |
| 超时 | 长响应可能超过默认 60s，需相应放宽 `proxy_read_timeout` |
| 客户端 IP | 需要按来源限流或审计真实 IP 时，在前置代理设置 `X-Forwarded-For`，
并在渠道上开启「保留客户端 IP」 |

---

## 6. 部署后自检

```bash
# 进程与数据面
curl -f http://localhost:8899/healthz
curl -f http://localhost:8899/readyz      # 会探测数据库
curl -s http://localhost:8899/metrics | head

# 控制面可达性（应返回 401 或 200，取决于是否配置令牌）
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:8899/api/v1/overview

# 插件目录可写（关键：容器下最常出问题的一项）
curl -s -X POST -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  -d '{"dry_run":true,"spec":{"driver":"probe_tmp","display_name":"Probe","category":"proxy","auth":{"scheme":"none"}}}' \
  http://localhost:8899/api/v1/plugins
# dry_run 不会落盘；若无报错，再实际保存一次以确认可写，随后删除：
#   POST /api/v1/plugins（不带 dry_run）→ DELETE /api/v1/plugins/probe_tmp
```

`GET /api/v1/plugins` 会返回 `dir`（当前插件目录）与 `errors`（加载失败的文件），
是在客户现场排查"插件为什么不生效"的第一个入口。

---

## 7. 升级

数据库迁移在启动时自动完成（新增列/表均为幂等 `ALTER`/`CREATE IF NOT EXISTS`），
直接替换二进制并重启即可。插件 manifest 与数据库都在可写卷上，因此
**重建容器不会丢失渠道与插件配置**——前提是卷正确挂载。

---

## 8. 本机调试部署（yambrouter.mysour.world）

当前本机的实际部署方式，记录下来以免每次重新排查：

```
公网 https://yambrouter.mysour.world/
      ↓ 1panel openresty（含 WAF），proxy_pass http://127.0.0.1:8899
本地 127.0.0.1:8899  ← ./bin/yambrouter -config ./config.json
      cwd: /home/ubuntu/workspace/code/yambrouter
      日志: /tmp/yambrouter.log
```

配置见仓库根目录 `config.json`（已加入 .gitignore），含具名管理员令牌与插件目录。

### 更新与重启

```bash
cd /home/ubuntu/workspace/code/yambrouter

# 1) 构建（前端 embed 进二进制，必须先构建前端）
cd web && bun install --frozen-lockfile && bun run build && cd ..
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/yambrouter ./cmd/server

# 2) 停止旧进程并确认端口释放
kill "$(pgrep -f 'bin/yambrouter')" ; sleep 2
ss -ltn | grep -q ':8899 ' && pkill -9 -f bin/yambrouter

# 3) 启动
setsid nohup ./bin/yambrouter -config ./config.json > /tmp/yambrouter.log 2>&1 < /dev/null &
sleep 3 && tail -5 /tmp/yambrouter.log

# 4) 验证（含新端点与旧 bug 修复）
curl -sf http://localhost:8899/healthz
curl -s -o /dev/null -w '%{http_code}\n' -H 'X-Admin-Token: <token>' http://localhost:8899/api/v1/plugins
# 未匹配的 API 路径应返回 404（旧版本会返回 200 空体）
curl -s -o /dev/null -w '%{http_code}\n' -H 'X-Admin-Token: <token>' http://localhost:8899/api/v1/nope
```

> 该进程此前由 omp daemon 启动（`restart: "no"`，无自动拉起）。omp 已不再使用，
> 因此现在由上面的命令直接管理；替换二进制不会影响已运行的进程（Linux 语义），
> 但需重启才会生效。

> **安全提醒**：本机调试用的令牌是弱口令且 WAF 之外仍可访问 `/api/v1/*`。
> 若这个域名对外开放，请换成强令牌并考虑启用 `require_admin_totp`。
