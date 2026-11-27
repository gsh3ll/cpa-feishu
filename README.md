# cpa-feishu

CLIProxyAPI 原生动态库插件：把 **每日用量日报** 和 **账号异常提醒** 推送到飞书群机器人。

- 基于 CLIProxyAPI 插件 ABI（`usage_plugin` + `management_api`）。
- 通过 `usage.handle` 旁路收集请求用量，不改变任何请求和响应。
- 通过 `host.auth.list` 定时巡检账号状态。
- 通过 `host.http.do` 发送飞书消息，复用宿主的代理与传输策略。
- 数据落盘，服务重启后当日用量、日报时间点和账号快照不丢失。
- 自带管理面板（资源页）和 5 个管理 API，可手动测试、预览日报、立即巡检。

## 功能

### 每日用量日报

每天在配置的时间推送一张飞书卡片，包含：

- 请求总数、成功率、失败数、平均延迟
- 输入 / 输出 / 缓存 / 合计 Token
- 模型用量 Top N
- 提供商用量
- 账号用量 Top N
- 失败状态码分布

默认在 `09:00` 推送**昨天**的数据（按 `Asia/Shanghai` 计算）。日报时间点和目标日期会写入状态文件，服务重启后不会重复发送。

### 鉴权异常推送

只推送 **OAuth / API 凭证真正失效** 的情况，普通限流和冷却不打扰。

**账号巡检**（默认每 5 分钟）：

- OAuth 授权失效：`invalid_grant`、refresh token 失效、`unauthorized`
- API Key 无效、被撤销或过期
- 凭证进入 `error` 状态且不是限流/配额冷却
- `invalid_grant` 导致的凭证禁用
- 账号恢复（可选）
- 账号从宿主列表消失（被移除）

以下情况 **不会** 推送：

- HTTP `429` / `too many requests`
- quota、billing、rate limit、capacity、cooldown
- 管理员手动禁用（状态说明只是 `disabled`）
- 如果确实想接收冷却通知，可显式打开 `alerts.auth_cooling`

**鉴权失败**：

- 同一 `提供商 + 账号` 在统计窗口内连续返回 `401/403` 达到阈值
- 按账号聚合，同一账号不同模型不会拆成多张卡片
- `429` 一律忽略；`401/403` 响应体里明显是 quota/rate limit 的也忽略
- 默认只统计 `401/403`；需要时可自行扩展 `status_codes`
- 成功后自动清零，同类告警有冷却时间

## 构建

要求：

- Go 1.23+
- CGO 可用（macOS 安装 Xcode Command Line Tools 即可）

```bash
make build          # 输出 bin/cpa-feishu.dylib（Linux 为 .so）
make test
make vet
```

交叉编译说明：`-buildmode=c-shared` 需要 CGO。最简单的做法是在目标平台（或同架构机器）上构建；从 macOS 交叉编译 Linux 需要额外安装 Linux C 交叉工具链并设置 `CC`。

## 安装

把动态库放到 CLIProxyAPI 的插件目录：

```text
plugins/darwin/arm64/cpa-feishu.dylib
plugins/linux/amd64/cpa-feishu.so
plugins/linux/arm64/cpa-feishu.so
```

或者：

```bash
make install PLUGIN_DIR=/path/to/CLIProxyAPI/plugins/linux/amd64
```

> 插件 ID 来自文件名：`cpa-feishu.dylib` → `cpa-feishu`。

## 配置

参考 [`config.example.yaml`](./config.example.yaml)，合并进 CLIProxyAPI 的 `config.yaml`：

```yaml
plugins:
  enabled: true
  dir: "plugins"
  configs:
    cpa-feishu:
      enabled: true
      priority: 10
      webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/xxxx"
      secret: ""
      state_file: "cpa-feishu-state.json"
      daily_report:
        enabled: true
        time: "09:00"
        timezone: "Asia/Shanghai"
        report_for: "yesterday"
        top_n: 5
      alerts:
        enabled: true
        auth_cooling: false
        auth_check_interval: "5m"
        failure_threshold: 3
        failure_window: "15m"
        cooldown: "30m"
        status_codes: [401, 403]
```

完整字段说明：

| 字段 | 默认值 | 说明 |
| --- | --- | --- |
| `webhook` | 空 | 飞书自定义机器人 Webhook 地址 |
| `secret` | 空 | 机器人签名校验密钥 |
| `state_file` | `cpa-feishu-state.json` | 状态持久化路径，相对进程工作目录 |
| `retention_days` | `14` | 本地保留用量天数 |
| `daily_report.enabled` | `true` | 是否启用日报 |
| `daily_report.time` | `09:00` | 推送时间 |
| `daily_report.timezone` | `Asia/Shanghai` | 时区（已内嵌 tzdata） |
| `daily_report.report_for` | `yesterday` | `yesterday` / `today` |
| `daily_report.report_empty` | `false` | 无请求时是否发空日报 |
| `daily_report.top_n` | `5` | 排行数量 |
| `alerts.enabled` | `true` | 是否启用异常推送 |
| `alerts.auth_anomalies` | `true` | OAuth/API 鉴权异常推送，不含限流冷却 |
| `alerts.auth_cooling` | `false` | 账号冷却/重试等待推送（默认关闭） |
| `alerts.request_failures` | `true` | 连续失败推送 |
| `alerts.auth_recovery` | `true` | 账号恢复推送 |
| `alerts.notify_existing` | `true` | 首次巡检是否推送已有异常 |
| `alerts.auth_check_interval` | `5m` | 账号巡检间隔 |
| `alerts.failure_threshold` | `3` | 连续失败阈值 |
| `alerts.failure_window` | `15m` | 连续失败统计窗口 |
| `alerts.cooldown` | `30m` | 同类告警冷却 |
| `alerts.status_codes` | `[401,403]` | 触发鉴权失败告警的状态码，429 始终忽略 |
| `alerts.include_failure_body` | `true` | 告警附带失败响应摘要 |
| `log_level` | `info` | `debug` / `info` / `warn` / `error` |

### 飞书机器人

1. 打开飞书群 → 群设置 → 群机器人 → 添加机器人 → 自定义机器人。
2. 复制 Webhook 地址填到 `webhook`。
3. 如果开启了「签名校验」，把密钥填到 `secret`。
4. 在飞书里点击「测试」或调用插件的测试接口确认连通。

## 验证

启动 CLIProxyAPI 后：

```bash
# 查看插件状态（需要管理密钥）
curl -H "Authorization: Bearer $CPA_MANAGEMENT_KEY" \
  http://127.0.0.1:8317/v0/management/plugins

# 打开管理面板
open http://127.0.0.1:8317/v0/resource/plugins/cpa-feishu/status
```

`GET /v0/management/plugins` 应显示 `registered: true` 和 `effective_enabled: true`。

## 管理接口

以下接口都在 `/v0/management/plugins/cpa-feishu` 下，需要管理密钥。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/status` | 插件状态、今日用量、账号快照、连续失败 |
| `GET` | `/stats?date=YYYY-MM-DD` | 指定日期的原始用量数据 |
| `POST` | `/report?date=YYYY-MM-DD` | 立即发送日报，默认昨天 |
| `POST` | `/report?dry_run=1` | 只返回卡片 JSON，不发送 |
| `POST` | `/test` | 发送测试消息 |
| `POST` | `/check-auth` | 立即巡检账号并推送当前异常 |

示例：

```bash
curl -X POST -H "Authorization: Bearer $CPA_MANAGEMENT_KEY" \
  "http://127.0.0.1:8317/v0/management/plugins/cpa-feishu/report?date=2026-11-26"
```

资源页：

```text
http://127.0.0.1:8317/v0/resource/plugins/cpa-feishu/status
```

资源页会尝试读取同源管理中心保存的管理密钥；读取不到时在页面顶部手动输入即可。

## 实现说明

- `usage.handle` 只做内存聚合和状态更新，发送动作异步在后台完成，不阻塞请求链路。
- 日报与告警发送走 `host.http.do`，遵循宿主的代理、传输和日志策略。
- 插件每 15 秒检查一次日报时间点和账号巡检计划，发送失败 5 分钟后重试。
- 状态文件原子写入（先写临时文件再 rename），损坏时自动备份为 `.bak-<timestamp>` 并从空状态启动。
- 账号巡检失败时每小时最多记一次日志，不影响请求。
- 日志不会输出 webhook 完整地址、token 或凭证 JSON；状态接口中的 webhook 会做掩码。

## 目录

```text
abi.go          C ABI 与宿主回调桥接
app.go          生命周期、后台调度、日报触发
config.go       配置解析与默认值
usage.go        用量聚合、连续失败判定
alerts.go       账号巡检与告警事件
report.go       飞书卡片构建
feishu.go       Webhook 发送与签名
state.go        状态结构与持久化
management.go   管理 API
page.go         管理资源页
plugin_test.go  单元测试
```

## 已知限制

- 插件只统计安装并启用之后 `usage.handle` 收到的请求；安装前的历史用量不会补算。
- 账号巡检依赖 `host.auth.list` 回调；宿主版本过旧时会跳过巡检并在日志中提示。
- 飞书卡片使用 `interactive` 消息格式，群机器人必须允许发送卡片消息。
- 本插件是进程内原生代码，只应部署你自己信任的构建产物。

## License

MIT
