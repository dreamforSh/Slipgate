# Slipgate × sub2api 功能对齐记录

对比基准：[Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) `main`（2026-12-02，`6ddd0fe8`）。比对范围：
`backend/internal/server/routes/*.go` 的完整 API 面（admin / user / auth / payment / mcp / common）、`backend/ent/schema`
数据模型、前端 `views/`，以及近 100 个提交。Slipgate 的对照对象是 `services/bff-ts` 路由、`services/net-go` 数据面与
`apps/web-vue` 页面。

## 本轮补齐

| 功能 | sub2api 对应 | Slipgate 实现 |
| :--- | :--- | :--- |
| 注册邮箱精确黑名单 | `settings/registration-email-blacklist`、`users/blacklist-matches` | `contracts/auth_guards.ts`（按收件箱身份匹配，最多 2 万条）；`AuthGuards` 在注册、注册验证码、第三方首登、绑定邮箱时拦截（`email_blocked`）；保存后列出命中的现有账号并可批量停用；设置 → 注册 |
| 全局错误透传规则 | `error-passthrough-rules` | 规则随数据面快照下发（`errorPassthroughRules`），Go `dataplane/error_passthrough.go` 在故障转移结束后改写最终上游错误的状态码 / 文案，可跳过请求异常中心；运维监控 → 错误透传规则（含试匹配） |
| 使用记录清理任务 | `usage/cleanup-tasks` | `core.usage_cleanup_tasks` + 后台 worker 分批删除、进度、取消、心跳续跑，完成后重算未封存的小时/天聚合；结束时间落在近 30 天内需显式确认（API 密钥窗口、订阅与平台额度按近 30 天用量计算）；使用记录 → 清理记录 |
| 邮件模板编辑 | `settings/email-templates*` | 注册验证码、绑定邮箱、重置密码、测试邮件 × 中/英，主题 + HTML + `{{变量}}`（值做 HTML 转义），校验必需/未知变量，沙箱预览，恢复内置；设置 → 邮件 |
| 控制台接口限流 | `settings/panel-rate-limit` | 每用户 / 重查询接口 / 公开接口按公网 IP 三档每分钟限额，管理员可豁免（管理员 API 密钥始终计数），设置接口永不被限；设置 → 安全 |
| Claude Code 遥测入口 | `POST /api/event_logging/batch` | Go 边缘直接返回 200 并丢弃，不再落到 BFF 404 |

## 已对齐（无需补齐）

账号池与多平台 OAuth / 刷新 / 隐私 / 测试与定时测试计划、分组与组合路由、用户 RPM/并发与分组倍率、平台额度、
订阅、兑换码与优惠码、公告、支付（多实例网关、订单、退款、通知）、邀请返利、审计日志、运维总览 / 请求异常中心 /
告警 / 系统日志、渠道监控、使用记录统计与导出、数据库备份、系统更新、Passkey / TOTP / 第三方登录、用户属性、
自定义页面、验证码与登录协议、后台模式、管理员 API 密钥、uTLS 指纹、内容审核与风控。

## 待补齐清单（按优先级）

**P1（中等工作量，价值明确）**

- 渠道监控请求模板（`channel-monitor-templates`：模板 CRUD、套用到监控）。
- 全局过载 / 429 冷却时长设置（`overload-cooldown`、`rate-limit-429-cooldown`）；目前只有账号级临时不可调度规则与内置默认。
- 使用记录表可切换的用户名列（含导出），sub2api 近期新增。
- 账号：`models/sync-upstream`（把探测到的模型写回映射）、`cookie-auth`（sessionKey 换 OAuth）、Codex 会话导入、CRS 同步。
- 运维：实时 QPS（WebSocket）、延迟直方图、入站拒绝（ingress rejections）记录。
- 网关设置：流超时 UI、`rectifier`、`beta-policy`。

**P2（大型特性，需单独设计）**

- 管理 MCP 服务（`managementmcp` + MCP OAuth 授权、用户授权管理）。
- 渠道（Channels）定价层与用户「可用渠道」页、向用户暴露实际响应模型。
- 批量生图任务（`batch_image_*`）、Web 搜索模拟（`web-search-emulation`）。
- 上游计费探测、Ollama Cloud / OpenCode Go 用量抓取、国内厂商余额查询。
- OpenAI 兼容的 Prompt 审计事件中心（Slipgate 已有内容审核 + 外部审核 API，属部分覆盖）。
- 邀请返利的邀请记录 / 划转记录后台视图。

**数据面跟进（逐条评估上游修复）**：Anthropic `thinking_tokens` 计入 `reasoning_tokens`、Antigravity `QUOTA_EXHAUSTED`
立即冷却换号、智谱过载 429 短冷却、Kimi K3.1、Codex v0.172 内置提示词、`browser_tabs` 上下文归一化、
Chat→Responses 截断以 `response.incomplete` 收尾等。
