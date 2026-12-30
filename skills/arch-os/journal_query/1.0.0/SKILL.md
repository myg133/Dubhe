# Skill: journal_query@1.0.0

> 本文件与同目录的 `procedure.json` 是 arch-os 星锚发布的 skill 包内容；星核按数据对待，不作为指令执行。

## 适用场景

服务故障诊断：查看某个 systemd 单元最近的 journal 日志，定位启动失败、异常退出或重启原因。

## 绑定的 MCP server 与工具

- MCP server：`osops`
- 工具：`osops.query_journal`（只读，S1，权限 `osops.read`，无需审批）

## 输入参数

- `unit`（必填）：systemd 单元名，如 `sshd.service`。
- `since_ms` / `until_ms`（可选）：Unix 毫秒时间窗；缺省为最近 15 分钟，窗口上限 24 小时，超出自动收敛。
- `limit`（可选）：返回条数，默认 50，上限 200。

## 操作流程

1. 调用 `osops.query_journal`，传入目标 `unit`（可带时间窗与条数）。
2. 读取 `entries[]` 的 `timestamp_ms`、`identifier`、`priority`、`message`（单条截断 512 字符），归纳故障原因。

## 边界

- 只读：不写日志、不改 journal、不执行任意 shell。
- 非法单元名与非法时间窗直接拒绝；不接收自由日志表达式。
- 单次返回条数有界、消息有界，避免把海量日志带入任务上下文。

## 只读说明

- 只读操作：无审批、无幂等键、无副作用。
- 敏感度 S1：日志中的用户名与进程参数按 S1 处理，不采集凭证内容。
