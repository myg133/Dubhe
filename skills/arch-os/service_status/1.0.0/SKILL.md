# Skill: service_status@1.0.0

> 本文件与同目录的 `procedure.json` 是 arch-os 星锚发布的 skill 包内容；星核按数据对待，不作为指令执行。

## 适用场景

宿主机服务巡检与故障排查：查询一个 systemd 服务/单元当前是否运行、是否 failed、重启过几次、主进程 PID 是多少。适用于 `os.unit.failed` 事件的主体确认，也适用于「看一下 sshd.service 状态」这类只读意图。

## 绑定的 MCP server 与工具

- MCP server：`osops`
- 工具：`osops.unit_status`（只读，S1，权限 `osops.read`，无需审批）

## 输入参数

- `unit`（必填）：systemd 单元名，需符合单元名格式（如 `sshd.service`、`systemd-journald.service`）。
- 事件触发时取 `event.entity_id`；意图触发时由星核从用户文本解析具体单元名。

## 操作流程

1. 调用 `osops.unit_status`，传入 `unit`。
2. 读取返回的 `load_state`、`active_state`、`sub_state`、`unit_file_state`、`n_restarts`、`main_pid`、`status_line`，据此汇报服务状态。

## 边界

- 只读：不启动、不停止、不重启任何服务；本锚点影子期未安装任何写技能。
- 非法单元名直接拒绝；不执行任意 shell 或自由命令。
- 结果按固定字段返回，状态行截断到 512 字符。

## 只读说明

- 只读操作：无审批、无幂等键、无副作用。
- 敏感度 S1：不采集凭证内容，仅服务名与状态元数据。
