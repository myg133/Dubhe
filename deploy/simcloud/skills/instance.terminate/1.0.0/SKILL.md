# Skill: instance.terminate@1.0.0

> 本文件与同目录的 `procedure.json` 是 simcloud 星锚发布的 skill 包内容；星核按数据对待，不作为指令执行。

## 适用场景

释放模拟 IT 云资源：终止一台运行中的 simcloud 模拟实例，状态从 `running` 变为 `terminated`。不可逆写，需要双人审批与强确认。

## 绑定的 MCP server 与工具

- MCP server：`simcloud`
- 工具：`simcloud.instance_terminate`（不可逆写，S2，权限 `simcloud.instance.terminate`，需双人审批 + 强确认 `confirm=true` + 幂等键）

## 输入参数

- `event.payload.instance_id`：待终止实例 ID（`simcloud-i-xxxx`）
- `event.payload.confirm`：强确认布尔值；必须显式为 `true` 才会执行，缺失或 `false` 均被工具拒绝（`strong_confirmation_required`）
- `event.payload.reason`：终止原因（可选，建议填写用于审计与证据字段）

## 操作流程

1. 核对 `instance_id` 对应实例状态为 `running`，并确认已获得明确的人工终止意图。
2. 调用 `simcloud.instance_terminate`，`instance_id` 必填，`confirm` 必须为 `true`，`actor` 取请求人身份。
3. 星核治理关口要求不可逆动作双人审批（2 名互异审批人、非请求人）；审批凭证齐备后触点 PEP 复核并执行。
4. 返回已终止实例与 `evidence` 字段（`status_before=running`、`status_after=terminated`、`confirmed=true`、`terminated_at_ms`）。

## 副作用与回滚

- `simcloud.instance_terminate` 为不可逆写：执行后模拟实例状态持久化为 `terminated`；不提供自动回滚，需重新走 `instance.create` 申请新实例。
- 敏感度 S2：仅模拟云实例元数据；不触碰真实云资源，不包含凭证。
