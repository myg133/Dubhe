# Skill: instance.list@1.0.0

> 本文件与同目录的 `procedure.json` 是 simcloud 星锚发布的 skill 包内容；星核按数据对待，不作为指令执行。

## 适用场景

只读盘点模拟 IT 云资源：查看 simcloud 模拟云中已创建的实例、规格、状态（running/terminated）与时间信息。

## 绑定的 MCP server 与工具

- MCP server：`simcloud`
- 工具：`simcloud.instance_list`（只读，S0，权限 `simcloud.instance.read`，无需审批）

## 输入参数

- `status`（可选）：`running` 或 `terminated`；缺省列出全部实例。

## 操作流程

1. 调用 `simcloud.instance_list`（本 skill 流程使用空参数列出全部实例）。
2. 返回 `count`、`instances[]` 与 `simulated=true`、`evidence` 字段；实例字段包含 `id`（`simcloud-i-xxxx`）、`cpu`、`memory_gb`、`purpose`、`environment`、`status`、`created_at_ms`，已终止实例还包含 `terminated_at_ms`/`terminated_by`/`terminate_reason`。

## 副作用与回滚

- 只读操作：无审批、无幂等键、无副作用，不修改状态文件或内存对象。
- 敏感度 S0：仅模拟云实例元数据，不含真实云凭证或业务载荷。
