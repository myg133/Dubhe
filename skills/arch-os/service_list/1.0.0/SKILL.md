# Skill: service_list@1.0.0

> 本文件与同目录的 `procedure.json` 是 arch-os 星锚发布的 skill 包内容；星核按数据对待，不作为指令执行。

## 适用场景

宿主机服务盘点：列出 systemd 管理的服务单元及其当前状态，用于概览哪些服务在运行、哪些失败或未激活。

## 绑定的 MCP server 与工具

- MCP server：`osops`
- 工具：`osops.service_list`（只读，S1，权限 `osops.read`，无需审批）

## 输入参数

- `limit`（可选）：返回条数，默认 100，上限 200；超出上限按上限截断。

## 操作流程

1. 调用 `osops.service_list`（可带 `limit`）。
2. 读取 `total`、`count`、`truncated` 与 `units[]`，按需汇报运行中/失败/未激活的服务。

## 边界

- 只读：不接受任意 shell 或自由过滤表达式，只返回固定字段的有界清单。
- 清单超长时截断并以 `truncated=true` 标注；`total` 为完整单元数。

## 只读说明

- 只读操作：无审批、无幂等键、无副作用。
- 敏感度 S1：仅服务名、状态与描述元数据。
