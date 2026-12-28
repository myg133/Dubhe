# 天枢 · Dubhe 自锚设计草案（Self-Anchor）

> 状态：设计草案（2026-12-28 12:47 原文，实现前设计留档）· 2026-12-28 已由 R-18 落地（DEC-133）
> 依据：用户 2026-12-28 12:34/12:39 决定——星锚细分四类；**自锚做进系统本身，锚天枢 · Dubhe 自身运行时，与宿主操作系统无关**
> 关联：`docs/architecture-v7.md` §0.1 / §5.2 / §5.6 / §13 D51；`docs/design/system-design.md` §3.2.11 / §10 DEC-132·DEC-133；`docs/design/roadmap.md` §1.4 R-18（已完成待核对）
> 实现状态（2026-12-28 更新）：R-18 已落地（DEC-133，用户 2026-12-28 13:06 批准「自锚实现 + 失陷隔离两者一刀」），本文保留为实现前设计草案，实装口径以 SD DEC-133 为准。实装差异：touchpoint_id=`self-anchor`（草案预留 `self`）；独立签名密钥 `data_dir/self_anchor.key`；两套内建 skill `self-ops@1.0.0`（只读）与 `self-ops-restart@1.0.0`（受控重启链）分开承载只读与写；dev 单机自重启原语为同 exe 脱离中继 `-restart-relay-parent`（生产仍需 OS 级看门狗）；PG 存储大小仅可达性检测（`db_bytes=0`）；无 attestation、态势回滚未实现、吊销/隔离不跨实例传播。验证与边界见 SD §9.1 DEV-21 / §9.4 / DEC-133 与 `var/r18-evidence/`。
> 原文口径：概念保留不等于实现承诺（设计时点表述）；正文 §0–§5 含「未实现/不排期/草案」等时点措辞，实装状态以本段与 SD DEC-133 为准；本文不含任何密钥、令牌或私钥值。

## 0. 结论速览

| 维度 | 草案结论 |
| --- | --- |
| 定位 | 随产品内置的第一等内建星锚（接入形态轴「内置锚」）；管理对象是 **Agent OS 自身运行时足印**，不是宿主操作系统；宿主 OS 归 OS 锚舱段 |
| 管理对象 | agentd 进程/服务、Temporal、存储库（bbolt/PG）、证书、日志、var/ 磁盘水位、南向/北向端口健康（只读统计，不碰业务数据与密钥） |
| 事件源 | 6 类：进程存活、端口探活、磁盘水位、日志增长率、证书（复用 `security.cert_monitor` 事件）、存储库大小；沿用 CTR-S-04 `Event` 模型与现有 schema 模式 |
| 工具集（self-ops） | 最小只读 4 个：`selfops.status` / `selfops.processes` / `selfops.disk` / `selfops.log_tail`；受控写 1 个：`selfops.restart_runtime`（受控自重启） |
| 自重启收敛链 | 审批 → 下发 → PEP 幂等 → 写前落盘 → 重启 → 启动恢复补全幂等表与签名回执 → 重试同键重放 / 对账 / 启动扫描收敛 → 仍不明进 `unknown` 人工判定；不自动重试写操作 |
| PEP 白名单 | 工具清单、权限、重启目标、审批要求由平台定死；系统方配置与 skill 包不能增删改 |
| 边界 | **脑死亡场景（agentd 死透）自锚无能为力**：触点无大脑，兜底是 OS 级看门狗（Windows 服务恢复策略 / systemd `Restart=always`）；自锚只覆盖星核活着时的自身足印管理 |
| 多实例 | 每实例一个自锚还是中心一个，列为待定（草案默认每实例一个，各管本实例足印） |
| 实现范围 | 粗估 19–29 人日（含测试与文档，不含环境与生产服务托管）；列为 roadmap §1.4 候选增量 **R-18**，**不排期** |

## 1. 定位

### 1.1 是什么

**自锚（Self Anchor）** 是星锚按锚定对象细分的一类（v7 §5.2，DEC-132）：与 **OS 锚**（锚操作系统）、**中间件锚**（锚 Redis/PGSQL 等 infra 层）、**业务锚**（锚 ERP/OA 等应用层）并列。它是**随产品内置的第一等内建锚**（接入形态轴「内置锚」），锚定对象是 **Agent OS 自身运行时足印**，不是宿主操作系统。

1. **内建**：随产品交付、随星核运行时同生命周期，不单独部署、不由系统方配置 skill 包；但保留星锚一等语义——能力清单登记、治理关口、PEP、幂等键、签名回执、对账与审计，**不是绕过治理的后门**。
2. **锚自身运行时**：只管 Agent OS 自己跑起来所需的进程、存储、证书、日志、磁盘与端口（见 §1.2）；不持有业务系统操作知识，不调用业务工具。
3. **与宿主 OS 解耦**：宿主操作系统的单元、服务、journal、主机资源归 **OS 锚**（例如 cabin1-vm 上的 `osops` 5 工具与 `os-systemd`/`os-journal` 事件源）；自锚不重复 OS 锚的职责，换宿主 OS 不改变自锚的管理对象定义（实现层允许用小型平台适配器查询服务状态，概念与契约不绑定具体 OS）。
4. **与星核同生共死**：自锚不是外部看门狗；agentd 死透时自锚也失能，兜底在 OS 级看门狗（§5.1）。
5. **尚未实现**：目前只有本设计草案；实现登记为 roadmap §1.4 候选 R-18，**不排期**。

### 1.2 管理对象（Agent OS 自身运行时足印）

| 对象 | 具体内容 | 观测渠道（设计） | 不在自锚范围 |
| --- | --- | --- | --- |
| agentd 进程/服务 | 星核运行时主进程、版本、启动时间、运行状态 | 自锚活体自检 + 服务状态查询（平台适配）；自身死透不可自报（§5.1） | 宿主 OS 其他服务（OS 锚） |
| Temporal | Temporal 服务可达性、端口健康、worker/任务队列健康（只读） | 端口探活 + 配置的进程/健康检查 | Temporal 内部数据修复、宿主机调度 |
| 存储库 | bbolt `core.db` 文件大小/桶条目数/审计链状态；PostgreSQL 连接可达、库大小、关键表计数（只读统计） | 复用 `GET /api/admin/storage/stats`（CTR-H-33）同源只读统计或存储驱动只读接口 | 备份/恢复/迁移、SQL 调优（运维流程） |
| 证书 | CA、南向、北向、触点客户端证书的到期/可读状态 | **复用 `security.cert_monitor`**（`governance.cert_expiry`、漏斗计数 `cert_expiry_warning`/`cert_expiry_critical`） | 证书签发与自动续签（`scripts/cert-rotate` 人工 runbook） |
| 日志 | 配置日志文件的大小与增长率（bytes/min），不含日志正文 | 文件 stat 差分 | 日志正文分析、SIEM 归集 |
| var/ 磁盘水位 | 承载 `var/`（数据目录）卷的总量/已用/可用/使用率与目录占用 | 文件系统统计（Go 标准库/平台适配） | 宿主 OS 根盘与其他挂载点（OS 锚） |
| 南向/北向端口健康 | 配置的 `core.listen`（南向 gRPC/mTLS，默认 7443）、`northbound.listen`（默认 7545）、控制面回环端口（默认 7544，可选） | 本地 TCP/TLS 探活（超时与连续失败阈值；不发业务请求、不带凭证） | 防火墙/路由配置（OS/网络运维） |

共同约束：只做只读统计；不采集业务数据；不读取日志正文（仅 `selfops.log_tail` 经治理按需读有限行）；不读取或输出密钥、私钥、DSN、令牌。

### 1.3 与 OS 锚的分界（cabin1 示例）

- cabin1-vm 现有 `osops`（5 工具、`os-systemd`/`os-journal` 事件源）是 **OS 锚、外挂形态**：管宿主 VM 的 systemd 单元、journal 与主机资源。
- 自锚若在 cabin1 落地：管 `agentd`/Temporal/`var/cabin1`/`core.db`/证书/7443/7545；OS 锚负责宿主级看门狗把死掉的进程拉起来，自锚负责「星核活着时的自身足印管理」。
- 同一卷盘被两边同时观测不冲突：OS 锚报宿主根盘，自锚报承载 `var/` 的数据目录卷；职责与处置流程分开。

## 2. 事件源设计

### 2.1 沿用现有事件模型

- 自锚是星锚一类，事件走**同一条**南向上行 `Event`（CTR-S-04）：`event_id, touchpoint_id, source, schema_id, schema_version, cursor, dedup_key, priority, sensitivity, occurred_at_ms, payload, trace_id, replay, entity_id, event_type`；每 `(touchpoint_id, source)` 游标严格递增，经 L0 去重、事件日志、漏斗/L1/触发器，不新增第二套事件通道或传输。
- 事件源在能力清单 `events[]` 登记（`source, schema_id, schema_version, priority_default, sensitivity_default, estimated_events_per_min, local_processing`），沿用现有配置字段模式：`kind`、`interval_ms`、`schema_id`、`schema_version`、`priority_default`、`sensitivity_default`、`quota_per_min`、`local_processing`（阈值另列在自锚配置 §3.4）。
- 生成原则：**状态迁移才发事件**（进入异常/严重/恢复），加可选周期重发（`reemit_interval_ms`，默认 15 分钟）让长期未恢复的异常保持可见；同一状态不按每次轮询刷屏。`dedup_key` 由 `source + entity_id + state + 周期桶` 生成（草案：`sha256(source|entity_id|state|floor(occurred_at_ms/reemit_interval_ms))`），最终契约在实现时登记 SD §8.2/§8.6。
- 敏感度：默认 `S1`（运维遥测，不含业务数据与密钥；与现有 `os.*` 事件一致），所有事件显式标注；缺省仍按 DEC-11 最严 `S3` fail-closed。payload 不含日志正文、密钥、私钥、DSN、令牌。

### 2.2 事件源清单

| 事件源（source） | kind（草案） | 默认间隔 | schema_id（v1） | 触发条件 | 默认优先级 | entity_id |
| --- | --- | --- | --- | --- | --- | --- |
| `self-process` 进程存活 | `self-process-poll` | 10s | `self.process.unavailable` / `self.process.recovered` | 配置的运行时进程连续 3 次缺失/探活失败；恢复时发 recovered | HIGH | `<role>:<name>`，如 `temporal:temporal` |
| `self-port` 端口探活 | `self-port-probe` | 15s | `self.port.unhealthy` / `self.port.recovered` | 连续 3 次探活失败（单次超时 2s）；恢复时发 recovered | HIGH | `port:<name>`，如 `port:south` |
| `self-disk` 磁盘水位 | `self-disk-poll` | 60s | `self.disk.watermark` / `self.disk.recovered` | 数据目录所在卷使用率 ≥ `warn_pct`（80）→ warn；≥ `critical_pct`（90）→ critical；回落到 warn 以下 → recovered | NORMAL（warn）/ HIGH（critical） | `disk:<volume>`，如 `disk:data_dir` |
| `self-log` 日志增长率 | `self-log-growth-poll` | 60s | `self.log.growth_anomaly` / `self.log.growth_recovered` | 配置日志文件增长率 ≥ `growth_bytes_per_min`（默认 1 MiB/min）持续 2 个窗口，或单文件 ≥ `max_file_bytes`（默认 512 MiB）；恢复时发 recovered | NORMAL | `log:<name>` |
| `self-cert` 证书 | `self-cert-bridge`（复用 `security.cert_monitor`） | 随 `security.cert_monitor.check_interval_ms`（默认 6h） | `self.cert.expiring` / `self.cert.recovered` | 复用 `security.cert_monitor` 的 `governance.cert_expiry` 结果：warning/critical/expired/unreadable 产生事件，恢复产生 recovered | HIGH / CRITICAL | `cert:<name>` |
| `self-store` 存储库大小 | `self-store-poll` | 300s | `self.store.pressure` / `self.store.unavailable` / `self.store.recovered` | 存储库不可达 → unavailable；大小或小时增长率越阈值 → pressure；恢复 → recovered | HIGH / NORMAL | `store:<name>`，如 `store:core` |

说明：

- **进程存活**只监视 Agent OS 运行时进程（Temporal、配置的配套进程）与自身活体自检；**agentd 自身死透无法自报**（§5.1），由 OS 级看门狗负责；不枚举宿主全部进程。
- **端口探活**只探配置的自身监听端口与 Temporal 端口；纯 TCP/TLS 连接，不调用需鉴权接口、不发送令牌。
- **证书**不另起扫描器：复用 `security.cert_monitor` 的配置、巡检结果、治理告警、审计与漏斗计数；自锚仅把结果桥接为自锚事件（携带证书名、角色、到期时间、剩余天数、状态）；若 `security.cert_monitor` 未启用，本事件源同步不可用（不另起扫描器，配置校验提示）。
- **存储库大小**复用 CTR-H-33 同源只读统计（bbolt 文件字节/桶条目数/审计链；PostgreSQL 库大小/连接可达），不查业务明细、不输出 DSN/凭据。
- **日志增长率**只做文件 stat 差分，不读、不上传日志正文；正文只经 `selfops.log_tail` 受控读取。

### 2.3 事件 schema 草案

沿用 CTR-S-04 信封；`schema_id` 与 `event_type` 同名，`schema_version="1"`。事件示例（草案；`touchpoint_id` 建议预留 `self`，最终命名待定）：

```json
{"event_id":"evt-6f2c9d41-a8b0","touchpoint_id":"self","source":"self-disk","cursor":7,"schema_id":"self.disk.watermark","schema_version":"1","event_type":"self.disk.watermark","entity_id":"disk:data_dir","dedup_key":"sha256:5b1d…","priority":"HIGH","sensitivity":"S1","occurred_at_ms":1798464000000,"trace_id":"9c2a…","replay":false,"payload":{"type":"self.disk.watermark","volume":"data_dir","path_alias":"var","total_bytes":107374182400,"used_bytes":98200000000,"free_bytes":9174182400,"used_pct":91.5,"level":"critical","warn_pct":80,"critical_pct":90}}
```

各事件 payload 必填字段（草案）：

| schema_id | 必填 payload 字段 | 备注 |
| --- | --- | --- |
| `self.process.unavailable` / `self.process.recovered` | `type, name, role, state(unavailable\|recovered), last_seen_ms, consecutive_failures`；可选 `pid, reason` | 只含运行时进程角色与状态 |
| `self.port.unhealthy` / `self.port.recovered` | `type, name, address, protocol(tcp\|tls), ok, latency_ms, consecutive_failures, error_class` | `error_class` 枚举如 `connect_refused`/`timeout`/`tls_failed`/`other`；不含证书内容 |
| `self.disk.watermark` / `self.disk.recovered` | `type, volume, path_alias, total_bytes, used_bytes, free_bytes, used_pct, level(warn\|critical\|recovered), warn_pct, critical_pct` | `path_alias` 为配置别名，不暴露敏感绝对路径 |
| `self.log.growth_anomaly` / `self.log.growth_recovered` | `type, name, size_bytes, growth_bytes_per_min, window_ms, threshold_bytes_per_min, exceeded_windows` | 只含大小与速率，不含日志行 |
| `self.cert.expiring` / `self.cert.recovered` | `type, name, role, state(warning\|critical\|expired\|unreadable\|recovered), days_left, warn_days, not_after_ms` | 复用 `security.cert_monitor` 结果；不含私钥/密钥路径内容 |
| `self.store.pressure` / `self.store.unavailable` / `self.store.recovered` | `type, name, driver(bbolt\|postgres), reachable, db_bytes, growth_bytes_per_hour, level(warn\|critical\|recovered)`；可选 `audit_chain_valid, bucket_count` | 只读统计，不含 key/正文/DSN |

### 2.4 采集与上报

- 采集在自锚进程内按源独立 goroutine 运行，单源超时互不阻塞；每源有界队列，沿用星锚游标/去重/信用背压语义。
- 断线重连按既有 `Welcome.acked_cursors` 续传；自锚游标、未确认队列、幂等表与回执持久化在平台存储的独立命名空间（与星核同库分区或独立库，实现时定），重启不丢。
- 事件只在状态迁移与重发周期产生，避免把轮询噪声灌进漏斗；治理阈值告警路径（`security.cert_monitor`、存储等）继续复用现有治理告警、漏斗计数与审计，不另造一套。

## 3. 工具集设计（self-ops）

`self-ops` 是 `osops` 的自锚版：工具名、契约、白名单由平台定义，不随系统方配置；所有调用走既有星核治理关口（`PrepareStep`/`AuthorizeCommand`）与自锚本地 PEP。

### 3.1 工具清单

| 工具 | 类别 | 副作用 / 审批 | 权限 scope | 敏感度 | 幂等 | 输入（草案） | 输出要点 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `selfops.status` | 只读 | `READ_ONLY`；无审批 | `selfops.read` | S1 | 是 | `{}` | 版本、启动时间/uptime、各组件健康摘要（agentd/Temporal/存储/证书/端口/事件源）；不含密钥、DSN、令牌 |
| `selfops.processes` | 只读 | `READ_ONLY`；无审批 | `selfops.read` | S1 | 是 | `{}` | 仅配置的 Agent OS 运行时进程：`name/role/pid/state/started_at_ms`；不返回任意宿主进程 |
| `selfops.disk` | 只读 | `READ_ONLY`；无审批 | `selfops.read` | S1 | 是 | `{}` | 数据目录卷与 `var/` 占用、日志目录大小、存储库文件大小、水位状态 |
| `selfops.log_tail` | 只读 | `READ_ONLY`；无审批 | `selfops.read` | S2 | 是 | `{name(白名单日志名), lines(默认 50, 上限 200), max_bytes(上限 65536)}` | 从平台配置的日志白名单读尾部 N 行；截断超长行/字节；拒绝任意路径与符号链接；不返回密钥字段 |
| `selfops.restart_runtime` | 受控写 | `REVERSIBLE_WRITE`；写默认审批（1 名非请求人审批人），审批不可关闭；幂等 | `selfops.restart` | S1 | 是 | `{target(平台固定枚举，草案仅 "agentd"), reason?(≤200 字符)}` | 写前落盘幂等记录后调用平台重启原语；目标白名单固定；结果回执/对账见 §3.3 |

- 只读四件套是「自身状态 / 进程列表 / 磁盘 / 日志尾部」，不提供任意文件读、任意命令执行、任意 PID 信号。
- `selfops.restart_runtime` 只接受平台固定目标白名单（草案 `agentd`；是否纳入 Temporal 等运行时组件见 §5.4），不接受任意服务名、路径、参数或命令行；不提供 shell。
- `selfops.log_tail` 仅在日志白名单内读取尾部有限行；返回内容按 S2 敏感度治理与审批可见性裁剪；日志写入侧继续遵守「不落密钥/令牌」的既有约束。

### 3.2 PEP 白名单与治理

1. **平台定死**：自锚能力清单（工具清单、副作用、权限、敏感度、幂等、回滚声明、重启目标枚举、审批要求、每小时重启次数上限）由平台代码常量生成；配置与 skill 包不能新增/修改/删除工具，不能放宽审批或改目标枚举。系统方配置只允许观测参数（间隔、阈值、日志文件别名等，见 §3.4）。
2. **本地 PEP 顺序**（同 SD §3.2.6 第 5 步，fail-closed）：① `RequesterToken` 验签、受众=自锚、`act=agentos-core`、未过期、`issued_at` 不超前 5 分钟；② 工具在固定清单中，读命令不得指向写工具；③ `scope` 覆盖工具权限；④ 敏感度不超令牌上限；⑤ `args_digest=DigestJSON(params)`；⑥ 写操作必须带 `idempotency_key`：同键同摘要 → 返回原已签名回执（幂等命中，不重复执行）、同键不同摘要 → `denied/idempotency_key_conflict`、在途同键不同 `command_id` → `allowed/outcome=unknown/reason=in_progress`；⑦ 写操作必须有审批凭证（签名、工具、`args_digest`、`idempotency_key`、task/run/step、过期、审批人数；无凭证 → 上行 `ApprovalRequest` 并回 `needs_approval/approval_required`，不执行、不写幂等表）；⑧ `deadline_ms` 未过；⑨ 执行工具。
3. **审批与急停/接管**：`selfops.restart_runtime` 为可逆写，按 DEC-10 需 1 名非请求人审批人，审批凭证与 `args_digest`/`idempotency_key` 绑定，审批摘要写明「自重启将短暂中断星核运行时，在途任务由 Temporal 恢复，未闭环步骤按 MS-02 对账」；急停/手动接管经既有治理关口阻断下发（`estop_active`/`takeover_active`）。
4. **权限归属**：`selfops.read`、`selfops.restart` 只授予平台运维类请求人/触发器（具体角色映射实现时按 `security.control.roles` 与 `approvers` 落 SD 配置契约，草案不新增角色名）。

### 3.3 受控自重启的整条收敛链

自重启的特殊性：执行者是星核运行时自身，执行动作会终止当前进程、断开南向连接并丢掉内存态。收敛依赖三件事——**写前持久化的幂等记录**、**外置状态（Temporal/存储）**、**MS-02 的重试/对账/unknown 机制**（SD §3.2.6、§3.6、§6.5；DEC-24..32）。

**幂等记录（草案 `SelfIdemRecord`）**：`idempotency_key, args_digest, command_id, task_id, run_id, step_id, target, state(in_progress|restart_issued|executed|failed), boot_id_before, boot_id_after?, requested_at_ms, finished_at_ms?, result_json?, receipt_id?, receipt_json?`；`boot_id` 为进程启动标识（启动随机 nonce + pid/启动时间，草案）。记录在触发重启**之前** fsync 落盘。

**收敛链（按顺序）**：

| 步骤 | 星核侧 | 自锚侧 | 结果/证据 |
| --- | --- | --- | --- |
| 1 治理与审批 | `AuthorizeCommand` 复检急停/接管/权限 `selfops.restart`/敏感度/预算/`args_digest`；`approval.mode=precheck` 默认创建审批并挂起；合格审批人（非请求人）批准后发凭证；`pep` 模式由触点 PEP 发起 `ApprovalRequest` | 无凭证写命令回 `needs_approval`，不执行、不写幂等表 | 审批记录 pending → approved；审计 `approval`；`args_digest` 绑定 |
| 2 下发 | 构造 `Command{action:"write", tool_name:"selfops.restart_runtime", params:{target,reason}, idempotency_key=sha256("idem\|task\|run\|step")}`；步骤落 `dispatched` | 按 `command_seq_window` 收令并上行 `Ack`（收到） | 步骤 `dispatched → acked`；同一 Activity 重试复用同一幂等键 |
| 3 PEP 与幂等查表 | 等待回执 | 按 §3.2 校验；查幂等表：未命中→继续；`executed`/`failed`→返回原签名回执（幂等重放，不再执行）；`in_progress`/`restart_issued`→`allowed/outcome=unknown/reason=in_progress`（不并发重复执行）；同键不同摘要→`denied/idempotency_key_conflict` | 幂等命中不产生第二次副作用 |
| 4 写前落盘与触发 | 连接可能在此后断开 | 先写 `in_progress` 记录并 fsync；调用平台固定重启原语（Windows 服务恢复/受管服务或 systemd `Restart=always` 触发重启），受理后更新 `restart_issued` 并 fsync；随后优雅退出（停收新命令、落盘、关连接）。若原语被拒且进程仍在：置 `failed`，回签名回执 `outcome=failed`（无副作用） | 记录先于副作用存在：**有记录才可能有重启；无记录就不可能已重启** |
| 5 重启后启动恢复 | 连接断开（心跳超时/流关闭），步骤仍 `dispatched`/`acked`；Temporal 工作流与状态在外置存储 | 进程由看门狗拉起；自锚启动读未终态记录：当前 `boot_id != boot_id_before` 且启动稳定（通过就绪宽限期）→ 置 `executed`，写 `boot_id_after`/新 pid/完成时间，生成并持久化签名回执（同 `idempotency_key`/`args_digest`，`outcome=succeeded`，`result_json` 标 `restarted=true`）；`boot_id` 未变→保持 `in_progress` 交对账/人工 | 启动恢复补全幂等表与回执；状态不丢 |
| 6a 重放收敛（同键重试） | Activity 重试（`command.max_attempts` 默认 3，同幂等键）到达后，自锚 PEP 命中 `executed` → 返回原签名回执（不再次重启）；星核验签、绑定核对后步骤 `succeeded` | 返回原回执 `idempotent_replay` | 常见路径：重连后同键重试即收敛 |
| 6b 对账收敛（Receipt 缺失/超时） | 重试耗尽 → `ReconcileStep` 下发 `Command{action:"reconcile", params:{idempotency_key}}`；`in_progress` 在 `reconcile.in_progress_max_wait_ms`（默认 30000）内按 `reconcile.poll_interval_ms`（默认 200）轮询；`executed` 取原回执推进终态；`not_executed` 按失败处理；不自动重试写操作 | 查在途表/幂等表：在途→`in_progress`；已落幂等表→`reconcile_status=executed` + 原回执；未命中→`not_executed` | 回执丢失或进程重启在途均可对账收敛 |
| 6c 启动扫描收敛 | 星核自身重启后启动扫描未闭环步骤（`dispatched`/`acked`/`reconciling`）自动发起对账（`startup_reconcile` 审计）；成功推进终态、失败进入 unknown | 同 6b 回答对账 | 覆盖「执行者=星核自身」的启动恢复路径 |
| 7 结果不明 → unknown 人工判定 | 对账轮询超时仍 `in_progress`（例如记录存在但无法证明新启动：`boot_id` 未变且迟迟未重启），或回执/对账均无法判定 → 步骤/任务 `unknown`，`unknown_queue` 状态 `pending_manual_reconciliation`，任务 `failed/manual_reconciliation_required`；**不自动重试写操作、不二次重启**；经 `POST /hub/v1/unknown/resolve`（`executed`/`not_executed`）人工判定并写审计 | 保持记录原状态，不猜测；等待人工判定或下次对账 | 控制台展示「结果待确认 / 待人工判定」（DEC-131 术语）；判定后按既有 unknown 流程收尾 |

补充分支：

- **重启原语前置检查（fail-closed）**：工具执行前确认自身运行在可被拉起的受管形态（服务管理器/编排）或其重启原语可用；若不存在（例如脚本启动、退出后无人拉起），直接拒绝 `restart_unavailable`，**不杀进程、不写副作用**——避免「自杀了却没人拉起」。
- **命令未达自锚**（下发前连接断）：无幂等记录 → 重启后同键重试时按未命中执行一次；因记录先于副作用落盘，不存在「已重启但无记录」导致重复重启的窗口。
- **回执已签但传输丢失**：同键重试或对账只返回原回执，不重复执行。
- **触发被拒/执行失败**：置 `failed` 并回失败回执（失败终态也写幂等表，同键重放原失败回执，不自动重试写）。
- **重启风暴防护**：平台固定上限（草案每小时最多 3 次自重启/冷却窗），超限直接拒绝并在审计记录，防止故障循环中反复重启。
- **审计**：沿用既有 `command`/`reconcile`/`approval` 审计与哈希链，自锚重启记录（请求/触发/完成/失败）写入审计 detail，不新增哈希链字段；不输出密钥或令牌。

### 3.4 配置清单（草案，未实现）

| 配置项（草案） | 默认（草案） | 说明 | 是否平台固定 |
| --- | --- | --- | --- |
| `self_anchor.enabled` | `false` | 功能开关；R-18 实现前不生效、不注册 | 平台 |
| `self_anchor.touchpoint_id` | 预留（草案 `self`） | 内置星锚身份，不得与外部星锚冲突 | 平台 |
| `self_anchor.sources.process.{enabled,interval_ms,processes[]}` | `true / 10000 / [temporal]` | 仅 Agent OS 运行时进程名单 | 部分平台 |
| `self_anchor.sources.port.{enabled,interval_ms,timeout_ms,probes[]}` | `true / 15000 / 2000 / 取自自身监听配置` | 默认探自身监听端口与 Temporal，不写死端口 | 观测参数可配 |
| `self_anchor.sources.disk.{enabled,interval_ms,warn_pct,critical_pct}` | `true / 60000 / 80 / 90` | 只统计承载 `var/` 的数据目录卷 | 观测参数可配 |
| `self_anchor.sources.log.{enabled,interval_ms,growth_bytes_per_min,max_file_bytes,log_files[]}` | `true / 60000 / 1048576 / 536870912 / 配置日志别名` | 仅 stat 文件大小，不读正文 | 观测参数可配 |
| `self_anchor.sources.cert` | 复用 `security.cert_monitor` | 不新增扫描器与配置段 | 复用现有 |
| `self_anchor.sources.store.{enabled,interval_ms,warn_bytes,critical_bytes,growth_bytes_per_hour}` | `true / 300000 / 1 GiB / 4 GiB / …`（草案，待实测定） | 只读统计，复用 CTR-H-33 同源数据 | 观测参数可配 |
| `self_anchor.tools.whitelist / permissions / approval / restart_targets[] / restart_rate_limit` | 平台常量（草案目标 `agentd`，3 次/小时） | **系统方配置与 skill 包不可增删改** | 平台固定 |

## 4. 实现范围估算（不实现）

| 工作项 | 内容 | 粗估（人日） |
| --- | --- | --- |
| 内置锚骨架与契约登记 | 预留 `touchpoint_id`、能力清单固定生成、内置通道/回环接入、PEP 固定白名单、独立命名空间幂等/回执/游标表、配置 schema 与校验、SD 契约主表补录 | 4–6 |
| 事件源六类 | 进程存活、端口探活、磁盘水位、日志增长率、证书桥接（复用 `security.cert_monitor`）、存储库大小；状态迁移/重发/去重/敏感度/单测 | 4–6 |
| self-ops 工具集 | 4 只读 + 1 受控写：输入校验、边界截断、日志白名单、只读统计、工具契约声明、审计接入 | 3–5 |
| 受控自重启收敛链 | 审批/凭证接入、幂等记录写前落盘、平台重启原语（Windows 服务恢复 / systemd `Restart=always` 适配）、启动恢复补全、同键重放/对账/启动扫描/unknown 集成、重启上限与 E2E（含 kill/断线注入） | 5–8 |
| 测试、验收与文档 | 单测、故障注入 E2E、配置校验、验收记录、SD/roadmap/设计 HTML 同步 | 3–4 |
| **合计** | 粗估，含测试与文档，不含等待用户时间、不含生产环境托管与多实例中心视图 | **19–29 人日** |

实现前置条件（待满足后再谈排期）：① 目标部署形态具备 OS 级看门狗（Windows 服务恢复策略 / systemd `Restart=always` / 生产编排 liveness）；② 多实例自锚形态有结论；③ SD 契约主表登记新 touchpoint、事件 schema、工具契约、配置与错误码；④ 用户确认排期。

**Roadmap 登记**：`docs/design/roadmap.md` §1.4 候选增量 **R-18（自锚实现）**，状态「候选，不排期」；触发条件建议：首舱段稳定运行后出现 Agent OS 自身运行时足印治理需求，且 OS 级看门狗与多实例形态已明确。

## 5. 边界（诚实）

### 5.1 脑死亡场景：自锚无能为力

**agentd 死透（进程不存在、启动即崩、僵死不可调度、宿主机断电）时，自锚随星核同生共死——触点无大脑，无法自检、无法上报事件、无法回应对账，也无法自己把自己拉起来。** 兜底必须是 **OS 级看门狗**：

| 场景 | 自锚能否处理 | 兜底 |
| --- | --- | --- |
| agentd 崩溃/被 kill -9 | 不能（自锚同进程同死） | Windows 服务恢复策略（SCM Recovery：失败后重启服务、设置重置周期与重启次数）或 systemd `Restart=always`（配 `RestartSec`、`StartLimitBurst`）；生产容器编排 liveness/restartPolicy。拉起后状态由 Temporal + 外置存储恢复（MS-04 重启 E2E 已验）；自锚重启后按 §3.3 启动恢复收敛未终态记录与回执 |
| agentd 僵死/假死（进程在但事件循环卡死） | 不能保证（同进程可能无响应） | 进程外健康探针（TCP/HTTP `/healthz`）配合服务管理器/编排 liveness 重启；自锚不是外部监督者 |
| 宿主机断电/内核故障 | 不能 | 基础设施重启 + 服务管理器自动拉起 + 外置存储恢复 |
| 星核活着但自身足印异常（磁盘水位、端口、日志增长、存储库大小、证书、配套进程） | 能：事件上报 + 只读诊断 + 经审批的受控自重启 | 治理告警/审批/审计；超越阈值或审批拒绝按治理流程处置 |

诚实声明：当前 cabin1 开发形态的 `agentd` 由脚本启动（`var/cabin1/start-core.ps1`），尚未注册为受管 OS 服务；上述 Windows 服务恢复策略/systemd `Restart=always` 是部署侧兜底，需在 R-18 实现或生产部署时一并落地，不属于自锚自身能力。自锚只覆盖**星核活着时**的自身足印管理。

### 5.2 多实例部署

多实例部署时自锚是**每实例一个（各管本实例足印）还是中心一个（聚合管理）**，列为待定；草案默认每实例一个（最小惊讶、不新增跨实例控制面），若需跨实例汇聚视图另行设计，不阻塞单实例首版。

### 5.3 不做清单

- 宿主 OS 单元/服务/journal/主机资源与 OS 级看门狗（OS 锚与部署侧职责）。
- 业务系统接入与业务操作（业务锚）；业务数据读取。
- 证书自动续签（复用 `security.cert_monitor` 告警 + `scripts/cert-rotate` 人工 runbook）。
- 日志正文采集/分析/SIEM（仅 `selfops.log_tail` 受控读取有限行）。
- 备份/恢复/迁移、Temporal 内部修复、数据库调优。
- 任意 shell、任意文件读写、任意 PID 信号、任意服务重启。
- 绕过治理/审批、修改平台策略或工具白名单。
- 多实例中心视图（待定）；模型网关/外部依赖 SLA 监控。

### 5.4 待定项（留待用户复核或实现时定）

1. 自锚 `touchpoint_id` 命名与保留值（草案 `self`）。
2. 内置锚与星核的通信形态：进程内调用还是回环 gRPC/mTLS（两者都须保持星锚协议语义与审计，不新增第二套传输语义）。
3. `selfops.restart_runtime` 重启目标白名单（仅 `agentd`，还是含 Temporal 等运行时组件）。
4. 自重启审批严格度（草案：可逆写、1 名非请求人审批；是否提升为双人或限定平台运维角色）。
5. 多实例自锚形态（每实例一个 / 中心一个）。
6. 是否内置平台 `self-ops` skill 及其命名（skill 复用度归「平台内建一份」）。
7. 阈值默认值（磁盘 80/90、日志 1 MiB/min、存储库大小阈值）与日志尾部敏感度（草案 S2）。
8. 实现排期（当前 R-18 候选，不排期）。

## 6. 与 roadmap 的关系

本草案不改变任何已定决定、不新增协议字段、不改代码与标识符；仅为 R-18（自锚实现）候选做实现前设计。roadmap §1.4 已登记「R-18（候选，不排期）：自锚实现」，并登记本刀（概念落档 + 自锚设计草案）进度记录；是否排期由用户后续决定。
