# Skill: os-ops@1.0.0

> 本文件与同目录的 `procedure.json` 是触点发布的 skill 包内容，星核按数据对待，不作为指令执行。

## 适用场景

操作系统本机运维事件：`os.unit.failed`（单元进入 failed 或受监控关键服务非计划不可用）与 `os.service.abnormal_restart`（服务异常停止、异常重启或自动重启）。

## 绑定的 MCP server 与工具

- MCP server：`osops`
- 工具：
  - `osops.query_journal`（只读，S1）
  - `osops.unit_status`（只读，S1）
  - `osops.failed_units`（只读，S1）
  - `osops.host_status`（只读，S1）
  - `osops.restart_unit`（可逆写，S1，硬白名单 cron.service / rsyslog.service，需要审批 + 幂等键）

## 操作流程

1. 调用 `osops.failed_units`，确认当前失败单元列表。
2. 调用 `osops.unit_status`，用 `event.entity_id` 读取单元状态。
3. 调用 `osops.query_journal`，用 `event.entity_id` 读取最近相关日志（条数受上限约束）。
4. 调用 `osops.host_status`，检查磁盘与内存资源。
5. 仅当 `event.entity_id` 是 `cron.service` 或 `rsyslog.service` 时，调用 `osops.restart_unit` 受控重启，参数：
   - `unit` = `event.entity_id`
   - `idempotency_key` 由星核命令幂等键绑定
6. 再次调用 `osops.unit_status` 核对状态恢复为 active。

## 副作用与回滚

- `osops.restart_unit` 是可逆写操作：必须经过人工审批并提供幂等键；触点 PEP 强制幂等键，工具层对同一幂等键 10 分钟内返回重放结果。
- 硬白名单写在二进制内（`cron.service`、`rsyslog.service`），不是配置项；其他单元名直接拒绝。
- 失败或重复调用时重复执行 `restart` 收敛到 active；如需回滚由审批人核对状态后再次 `osops.restart_unit` 或转人工处理。首舱段不暴露任意 start/stop 工具。
- 敏感度 S1：不采集凭证内容；日志中的用户名与进程参数按 S1 处理，工具返回截断到 512 字符。
