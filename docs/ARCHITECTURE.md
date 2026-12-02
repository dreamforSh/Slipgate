# Slipgate 架构设计说明

Slipgate 融合 [Linksyncx](../Linksyncx) 的企业级多平台网关与计费体系，以及 **虚拟机全拟真订阅转 API（VM-Slot）** 能力，严格保持 **Go + Zig + Bun (TypeScript) + Vue 3** 四层双平面技术栈，并支持单服务一键启动。

## 1. 双平面与三模式执行路由

- **DataPlane（热路径）**：`Client -> slipgate-net (Go) <-> slipgate-core (Zig) -> [Stealth-HTTP | VM-Slot (slipgate-guestd) | Direct-API]`
  - `/v1/*`、`/v1beta/*`、`/mcp/*` 请求**严禁经过 TypeScript 中间件**。
  - Go 与 Zig 通过定长 10 字节帧头的多路复用二进制 IPC 协议通信（Linux 默认 UDS，Windows/开发模式使用 `127.0.0.1:19081`）。
  - **三种上游执行模式**：
    1. `stealth_http`：Go `uTLS + mihomo` 拟真传输（适用于 OpenAI / Gemini / Grok / Antigravity 及轻量池）。
    2. `vm_slot`：在全隔离 KVM/Docker 槽位内运行官方原生 CLI 进程与 Zig 守护进程 `slipgate-guestd`（VirtIO-Vsock / UDS 通信，支持单槽 20 路 Subagent 并发与硬件指纹固化）。
    3. `direct_api`：直连用户或渠道配置的官方 API Key 端点（不占用 OAuth 或 VM 槽位）。
- **ControlPlane（管理与商业路径）**：`Browser / PayHook -> slipgate-net (Go) -> slipgate-bff (Bun TS)`
  - `/api/*`、`/webhooks/*`、`/oauth/*` 由 `slipgate-net` 反向代理至 `slipgate-bff`。
  - 静态页面 `/` 由 `slipgate-net` 内嵌 `apps/web-vue` 编译产物直接服务。

## 2. 单服务 Supervisor 启动模型

`slipgate`（Go 主进程）集成了内置进程监管器 `internal/supervisor`：
1. 顺序拉起 `slipgate-core`（Zig 数据面引擎）和 `slipgate-bff`（Bun 编译产物或脚本进程）；
2. 聚合子进程 `[core]` / `[bff]` 日志流至统一标准输出；
3. `/readyz` 同时探活 Zig IPC（`FramePing -> FramePong`）与 Bun BFF（`GET /api/v1/health`）；
4. 收到 `SIGINT` / `SIGTERM` 后先优雅排空边缘 HTTP 请求，再逆序停止子进程。

## 3. VM 完全拟真体系与 `slipgate-guestd`（纯 Zig 实现）

1. **硬件指纹不可变守卫（`net.vm_hardware_personas`）**：
   - 每个槽位生成并持久化唯一 `SMBIOS UUID`、网卡 `MAC`、CPU 拓扑、时区、可选加密 DoH 解析器，以及 32 位小写非全零十六进制 `guest_machine_id`。
   - `vmslot.Manager` 禁止在已创建槽位上篡改 `guest_machine_id`（返回 `ErrImmutableMachineID`）。
2. **1 槽 1 独立出口与 Fail-Closed 熔断**：
   - 每个活跃 `vm_slot` 必须绑定健康且不重叠的 `ClashNodeID` 与 `ExitIP`（`ErrSharedSlotEgress`）。
   - 普通账号可以按节点容量共用一个 Clash 出口（`max_accounts`：跟随 `SLIPGATE_MAX_ACCOUNTS_PER_EXIT_IP` 默认值、不限或上限 N；按出口 IP 计数，取同 IP 各节点中最小的容量，影子账号不占名额）。VM 槽位会通过 `clashpool.Manager.ReserveExclusive` 预留自己的出口：其他账号已在用的出口不能预留（`ErrExitShared`）；预留后，其他主账号无论容量多少都不能绑定这个出口或同 IP 的节点（`ErrExitReserved`）。
   - 每个账号只解析到一个节点；`clashpool.Manager.ResolveDialTarget` 在节点停用、熔断、漂移未确认或缺失时立即返回 `ErrExitCircuitOpen`，**绝不退化为宿主机直连**。共用同一节点的所有账号会一起被熔断。隐藏节点只是不出现在列表、选择器和自动分配中，路由不受影响。
   - 出口 IP 漂移后，管理员确认新出口（`ConfirmExitDrift`）时会重新做与绑定相同的跨节点检查：新 IP 已被其他账号的 VM 槽位独占（`ErrExitReserved`）、本节点的 VM 槽位会与同 IP 其他节点的账号共用（`ErrExitShared`），或同 IP 主账号总数超过各节点中最小的容量（`ErrExitCapacityExceeded`）时，拒绝确认并返回 409 `exit_conflict`（列出冲突账号），节点保持熔断，直到账号迁走或容量调整。只涉及本节点自身的超额（例如调低默认容量后）不阻止确认。
3. **20 路 Subagent 并发与 Native Handoff 锁**：
   - `slipgate-guestd` 在客机内部维护最多 20 路官方进程并发席位（`SlotQuotaWindow`）。
   - 开启原生工具交接（`native_handoff_enabled`）时，一旦首个可见工具字节（`onVisibleToolDelta`）交付调用方，即锁定当前槽位禁止换槽重试，并将重复 `tool_result` 与过期续接明确保留为 `409` / `410`。
4. **5h / 7d 窗口对齐与账号级累计**：
   - `core.account_window_quotas` 按官方 5 小时滚动窗口和 7 天硬限同步基点百分比（`watermark_bps = 9500` 提前冷却切换）；历史累计 Token 与成本锚定至 `account_id`，KVM 跨机迁移或日志清理不丢失统计。
5. **零提示词注入（Zero-Injection）与进槽前风控**：
   - Zig `risk_gate.zig` 在出站前执行协议清洗、内部 CLI 工具防泄漏拦截（`CleanseMode.zero`）、蒸馏特征检测与可配置脱敏。
   - 违规设备/会话按 **10 分钟 → 24 小时 → 永久** 阶梯封禁；**普通上游 HTTP 400 不计入违规次数**。
6. **显式种子核对、遥测开关与无 Agent SSH KVM 迁移**：
   - 控制面按槽内实际配置文件显式读写并支持切换遥测开关（`enabled` / `isolated` / `disabled`）。
   - Go 通过无 Agent SSH 纳管多台 VPS 节点；仅 `kvm_qemu` 槽在排空所有活跃 Subagent 席位（`ActiveSubagents == 0`）后可执行跨节点迁移或内存扩容。

## 4. 数据库单写者隔离（PostgreSQL Schemas）

| Schema | 唯一写者 | 核心表 |
| :--- | :--- | :--- |
| `core.*` | `slipgate-core` (Zig) | `groups`, `accounts`, `composite_routes`, `api_keys`, `quota_wallets`, `ledger_entries`, `usage_logs`, `account_window_quotas`, `risk_ban_records`, `refusal_cache` |
| `net.*` | `slipgate-net` (Go) | `clash_subscriptions`, `clash_nodes`, `tls_profiles`, `proxy_bindings`, `node_traffic_daily`, `cluster_nodes`, `vm_slots`, `vm_hardware_personas`, `vm_migration_jobs` |
| `commerce.*` | `slipgate-bff` (Bun TS) | `users`, `auth_identities`, `passkeys`, `payment_orders`, `outbox_events`, `subscriptions`, `redeem_codes`, `portal_settings` |

所有金额均采用 `i128` 定点纳美元（`1 USD = 1,000,000,000 nano-USD`），PostgreSQL 中以 `NUMERIC(39, 0)` 存储。

## 5. `slipgate-bff` 控制面存储与过渡适配器边界

- **双模持久化（`ControlStore`）**：配置 `DATABASE_URL` 时启用纯 JS `PostgresControlStore`（保证 `bun build --compile` 在 Alpine musl 下零原生依赖编译）；未配置或单元测试场景自动回退 `MemoryControlStore`。
- **过渡期单写者边界**：在 Zig `CoreControlService` RPC 就绪前，`PostgresControlStore` 通过统一 `ControlStore` 接口维护账号池与 API Key 元数据（凭据使用 WebCrypto `AES-256-GCM` 密文落库，API Key 仅签发时返回明文并用 `SHA-256` 存摘要），所有余额变动同步写入 `commerce.outbox_events`，便于后续平滑切换至 Zig RPC。
