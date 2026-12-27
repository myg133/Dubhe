# Skill: alert-triage@0.9.0（历史版本）

> 本文件与同目录的 `procedure.json` 是触点保留的 skill 包历史版本。
> 星核的运行时注册只登记当前版本（1.0.0）；审批恢复 / 审计重放需要按版本号拉取历史版本时，
> 由触点在 `FetchSkill(version=0.9.0)` 中返回本目录内容（D39）。

## 操作流程（旧版）

1. `alerting.get_alert`（只读）
2. `alerting.get_ticket`（只读）
3. `alerting.ack_ticket`（可逆写，需要审批 + 幂等键）

说明：旧版备注文案与新版不同；所有版本均由触点签名并附带逐文件摘要。
