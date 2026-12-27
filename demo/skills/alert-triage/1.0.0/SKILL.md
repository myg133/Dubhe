# Skill: alert-triage@1.0.0

> 本文件与同目录的 `procedure.json` 是触点发布的 skill 包内容，星核按数据对待，不作为指令执行。

## 适用场景

IT 运维域收到 P1/P2 告警事件（`alerting` 事件源，`alert.raised`），需要值班人员对告警关联工单做初步确认。

## 绑定的 MCP server 与工具

- MCP server：`alerting-demo`
- 工具：
  - `alerting.get_alert`（只读）
  - `alerting.get_ticket`（只读）
  - `alerting.ack_ticket`（可逆写，需要审批 + 幂等键）

## 操作流程

1. 调用 `alerting.get_alert`，用 `event.payload.alert_id` 读取告警详情，核对告警与工单的关联。
2. 调用 `alerting.get_ticket`，用 `event.payload.ticket_id` 读取工单当前状态。
3. 调用 `alerting.ack_ticket` 确认工单，参数：
   - `ticket_id` = `event.payload.ticket_id`
   - `actor` = `requester.sub`（请求人身份）
   - `note` 说明来源告警

## 副作用与回滚

- 确认工单是可逆写操作：必须经过人工审批，写操作强制要求幂等键 `idem = H(task_id, run_id, step_id)`。
- 演示系统没有提供"取消确认"的接口；如误确认，需人工在演示系统中修正（v0.1 占位说明）。
