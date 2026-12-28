window.PROTO = {
  "meta": {
    "title": "天枢 · Dubhe 运行控制台 · 静态 UI/UX 原型",
    "snapshot_ms": 1798276930000,
    "snapshot_label": "2026-12-26 17:22:10",
    "timezone": "Asia/Shanghai",
    "note": "静态原型 · 假数据 · 不连接后端 · 不调用真实 API",
    "prototype_version": "proto-ui-0.2",
    "runtime": "core-1 · production · tp.v1 ↔ hub.v1",
    "structure": "三层结构：总图大屏 → 组件与模块细节 → 管理/配置",
    "home": "#/map/b"
  },
  "rolePolicy": {
    "estop_global": [
      "oncall",
      "security_oncall",
      "platform_ops"
    ],
    "estop_local": [
      "domain_owner",
      "oncall",
      "security_oncall"
    ],
    "takeover": [
      "domain_owner",
      "oncall"
    ],
    "replay": [
      "platform_ops",
      "oncall"
    ],
    "ops": [
      "platform_ops",
      "oncall"
    ],
    "approver_roles": [
      "approver"
    ],
    "approver_allowed": [
      "chen.wei",
      "zhou.min"
    ]
  },
  "actors": {
    "a": {
      "subject": "zhou.min",
      "display": "周敏",
      "roles": [
        "approver"
      ],
      "dept_id": "dept-it",
      "scope": [
        "alerting.read",
        "alerting.close"
      ],
      "max_sensitivity": "S1",
      "jti": "jti-proto-e1a05dd3",
      "act_chain": [
        "zhou.min",
        "agentos-core"
      ],
      "client_id": "web-console",
      "title": "审批人",
      "role_note": "approver 角色；不是本任务请求人，且尚未审批"
    },
    "b": {
      "subject": "shen.qi",
      "display": "沈启",
      "roles": [
        "oncall"
      ],
      "dept_id": "dept-it",
      "scope": [
        "alerting.read",
        "alerting.write"
      ],
      "max_sensitivity": "S1",
      "jti": "jti-proto-286676b5",
      "act_chain": [
        "shen.qi",
        "agentos-core"
      ],
      "client_id": "web-console",
      "title": "值班",
      "role_note": "oncall 角色；具备 takeover / ops / estop_local / replay"
    },
    "c": {
      "subject": "qin.yue",
      "display": "秦岳",
      "roles": [
        "security_oncall"
      ],
      "dept_id": "dept-security",
      "scope": [
        "audit.read",
        "alerting.read"
      ],
      "max_sensitivity": "S3",
      "jti": "jti-proto-a1c1a78f",
      "act_chain": [
        "qin.yue",
        "agentos-core"
      ],
      "client_id": "web-console",
      "title": "安全值班 · 审计复核",
      "role_note": "security_oncall 角色；具备 estop_global / estop_local 与审计全量读取"
    }
  },
  "skills": [
    {
      "skill_id": "alert-triage",
      "name": "告警分诊与工单处置",
      "version": "1.0.0",
      "history_versions": [
        "0.9.0"
      ],
      "system": "alerting",
      "touchpoint_id": "tp-alerting-prod-01",
      "bound_mcp_server": "mcp-alerting-prod",
      "bound_tools": [
        "alerting.list_alerts",
        "alerting.get_alert",
        "alerting.get_ticket",
        "alerting.ack_ticket",
        "alerting.reopen_ticket",
        "alerting.close_ticket"
      ],
      "permissions": [
        "alerting.read",
        "alerting.write"
      ],
      "sensitivity": "S1",
      "digest": "sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
      "digest_old": "sha256:a1c63a18849aeaa52c6cf61c9bc1b877cec627c50844519b91b3663398e2ae84",
      "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
      "skill_ref_old": "tp-alerting-prod-01/alert-triage@0.9.0#sha256:a1c63a18849aeaa52c6cf61c9bc1b877cec627c50844519b91b3663398e2ae84",
      "signature_status": "verified",
      "stored_at": "触点私有 skill 存储（星核不落盘正文）"
    }
  ],
  "tools": [
    {
      "name": "alerting.list_alerts",
      "desc": "列出当前告警；按状态过滤。只读。",
      "side_effect": "READ_ONLY",
      "rollback": "none",
      "sensitivity": "S1",
      "idempotent": true,
      "compensation_tool": "",
      "permission": "alerting.read"
    },
    {
      "name": "alerting.get_alert",
      "desc": "按 alert_id 查询单条告警及关联工单。只读。",
      "side_effect": "READ_ONLY",
      "rollback": "none",
      "sensitivity": "S1",
      "idempotent": true,
      "compensation_tool": "",
      "permission": "alerting.read"
    },
    {
      "name": "alerting.get_ticket",
      "desc": "按 ticket_id 查询工单状态与已发生操作。只读。",
      "side_effect": "READ_ONLY",
      "rollback": "none",
      "sensitivity": "S1",
      "idempotent": true,
      "compensation_tool": "",
      "permission": "alerting.read"
    },
    {
      "name": "alerting.ack_ticket",
      "desc": "签收 open 状态工单；可逆写，1 人审批，提供幂等键。",
      "side_effect": "REVERSIBLE_WRITE",
      "rollback": "revert",
      "sensitivity": "S1",
      "idempotent": true,
      "compensation_tool": "alerting.reopen_ticket",
      "permission": "alerting.write"
    },
    {
      "name": "alerting.reopen_ticket",
      "desc": "将 acknowledged 工单恢复为 open，作为 ack_ticket 的反向补偿。",
      "side_effect": "REVERSIBLE_WRITE",
      "rollback": "revert",
      "sensitivity": "S1",
      "idempotent": true,
      "compensation_tool": "",
      "permission": "alerting.write"
    },
    {
      "name": "alerting.close_ticket",
      "desc": "关闭工单；不可逆写，双人审批，提供幂等键。",
      "side_effect": "IRREVERSIBLE_WRITE",
      "rollback": "none",
      "sensitivity": "S1",
      "idempotent": true,
      "compensation_tool": "",
      "permission": "alerting.write"
    }
  ],
  "scenarios": {
    "a": {
      "id": "a",
      "label": "A · 不可逆写审批",
      "short": "不可逆写审批",
      "actor_key": "a",
      "task_id": "task-7f3a91c2e4b0",
      "collection": "todo",
      "status_label": "待审批 1/2",
      "tone": "warn",
      "queue": {
        "title": "批准不可逆写",
        "subtitle": "双人审批 · 第 2/2 人",
        "meta": "剩余 05:28",
        "tone": "danger",
        "badge": "不可逆写"
      },
      "event": {
        "alert_id": "ALT-20261226-0081",
        "ticket_id": "INC-20261226-0417",
        "cursor": 4772
      },
      "task": {
        "task_id": "task-7f3a91c2e4b0",
        "run_id": "run-1",
        "workflow_id": "task-7f3a91c2e4b0",
        "status": "waiting_approval",
        "reason": "",
        "trigger_id": "trg-alert-p1",
        "policy_version": "trigger-config-v5",
        "dept_id": "dept-it",
        "requester": "lin.xiao",
        "requester_scope": [
          "alerting.read",
          "alerting.write"
        ],
        "max_sensitivity": "S1",
        "intent_summary": "处理 P1 告警 ALT-20261226-0081：核对关联工单 INC-20261226-0417，并在变更窗口结束后关闭工单",
        "source": "alerting",
        "source_touchpoint": "tp-alerting-prod-01",
        "event_id": "evt-03a7c9d1",
        "event_type": "alert.raised",
        "event_cursor": 4772,
        "dedup_key": "sha256:f77b90de9d26bd25b8add400edba9084014992b053606f15fe2ada7b43a4dfcb",
        "trace_id": "1cc98a4980435c4abdbf0dfe48eaca48",
        "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
        "model_tier": "default",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "model_summary": "先读取告警与工单状态，再在双人审批后关闭工单",
        "token_usage": 1842,
        "cost_usd": 0,
        "budget": {
          "max_tool_calls": 8,
          "max_wall_time_ms": 60000,
          "max_tokens": 16384,
          "max_cost_usd": 1,
          "max_wakeups": 60
        },
        "used_tool_calls": 2,
        "steps": [
          {
            "step_id": "step-01",
            "index": 1,
            "tool_name": "alerting.get_alert",
            "params": {
              "alert_id": "ALT-20261226-0081"
            },
            "plan_reason": "确认告警是否仍为 firing 及关联工单",
            "expected_impact": "只读，无副作用",
            "touchpoint_id": "tp-alerting-prod-01",
            "side_effect": "READ_ONLY",
            "args_digest": "sha256:7bc7aa7d9e226c1aa3c75ec92026312811c960d94286c4998d559608f785e446",
            "idempotency_key": "sha256:9e86a5ae543751c3b67b7e198aa838add60fe921e6f4b5c814435bf6ceb040a5",
            "status": "succeeded",
            "receipt_id": "rcpt-a1f4c9d27b60",
            "decision": "allowed",
            "outcome": "succeeded",
            "reason": "",
            "attempts": 1,
            "idempotent_replay": false,
            "started_at_ms": 1798276656210,
            "finished_at_ms": 1798276656470
          },
          {
            "step_id": "step-02",
            "index": 2,
            "tool_name": "alerting.get_ticket",
            "params": {
              "ticket_id": "INC-20261226-0417"
            },
            "plan_reason": "核对工单状态、变更窗口与是否已被确认",
            "expected_impact": "只读，无副作用",
            "touchpoint_id": "tp-alerting-prod-01",
            "side_effect": "READ_ONLY",
            "args_digest": "sha256:8b10672a74a907117d7a5aa6637d96b688705e4249d2d2c4215cc72a5bf1641a",
            "idempotency_key": "sha256:9aeb8089cbb49b7c3dcee08e3a4ce9b9e9ab3147a3c37a84198604b5f8850c78",
            "status": "succeeded",
            "receipt_id": "rcpt-a2b8e6d01c47",
            "decision": "allowed",
            "outcome": "succeeded",
            "reason": "",
            "attempts": 1,
            "idempotent_replay": false,
            "started_at_ms": 1798276656500,
            "finished_at_ms": 1798276657420
          },
          {
            "step_id": "step-03",
            "index": 3,
            "tool_name": "alerting.close_ticket",
            "params": {
              "ticket_id": "INC-20261226-0417",
              "actor": "lin.xiao",
              "resolution": "变更 CHG-20261226-0094 已完成，关闭工单"
            },
            "plan_reason": "变更窗口已结束，告警已恢复，关闭关联工单",
            "expected_impact": "工单进入 closed 终态；不可恢复，无自动补偿",
            "touchpoint_id": "tp-alerting-prod-01",
            "side_effect": "IRREVERSIBLE_WRITE",
            "args_digest": "sha256:ed8aef71961bc759abd0fc6aa58b727daff6ff8be0b46e33f8e6d675a8d5426f",
            "idempotency_key": "sha256:a9702f8fef726749378d3f97c6ff4d73ba24dba6d2b9a0c8bd5a3b259a9fa056",
            "status": "waiting_approval",
            "approval_id": "apr-4c81d9a2e6f0",
            "decision": "",
            "outcome": "",
            "reason": "",
            "attempts": 0,
            "idempotent_replay": false,
            "started_at_ms": 0,
            "finished_at_ms": 0
          }
        ],
        "approval_ids": [
          "apr-4c81d9a2e6f0"
        ],
        "receipt_ids": [
          "rcpt-a1f4c9d27b60",
          "rcpt-a2b8e6d01c47"
        ],
        "manifest": {
          "manifest_id": "mf-6d2a8c41e9b0",
          "task_id": "task-7f3a91c2e4b0",
          "run_id": "run-1",
          "dept_id": "dept-it",
          "requester": "lin.xiao",
          "created_at_ms": 1798276655820,
          "trigger_source": "trigger:trg-alert-p1@trigger-config-v5",
          "intent_summary": "处理 P1 告警 ALT-20261226-0081：核对关联工单 INC-20261226-0417，并在变更窗口结束后关闭工单",
          "active_skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
          "refs": [
            {
              "type": "skill_package",
              "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
              "version": "1.0.0",
              "digest": "sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
              "source": "touchpoint_skill",
              "reason": "trigger target_skill",
              "signature_status": "verified"
            }
          ],
          "tool_schema_digests": {
            "alerting.list_alerts": "sha256:681ce79c071a37d691408a1431136b6876b82f4dedeb19d4d609cb4cdce07016",
            "alerting.get_alert": "sha256:32ee53a2e0bdec9d454a5334d3063516073c5ff3f7001becfbe2be312c367d3e",
            "alerting.get_ticket": "sha256:4e1b21cd28875fe3f8d71ec358d1afc9b8cc3b4906f8af075d4501b859f1c8cb",
            "alerting.ack_ticket": "sha256:249a2999c5c636faacc84d840631e627bec3d332d72d8c1380b64ff87f3d8de8",
            "alerting.reopen_ticket": "sha256:e4bb84677f88f9d59007b06870450e99c0235b81a1c3e461aef4286980def129",
            "alerting.close_ticket": "sha256:6c3ee6fb16e59f709ce63b8d484ca5991f58520b06730470799f331c1e11a920"
          },
          "model_profile": "anspire:deepseek-v4.1-flash",
          "model_tier": "default",
          "policy_decision": "allowed",
          "policy_version": "trigger-config-v5",
          "approval_tickets": [],
          "budget": {
            "max_tool_calls": 8,
            "max_wall_time_ms": 60000,
            "max_tokens": 16384,
            "max_cost_usd": 1,
            "max_wakeups": 60
          },
          "step_ids": [
            "step-01",
            "step-02",
            "step-03"
          ],
          "context": {
            "cache_key": "sha256:149d165b97890481b54ba92083feb2a5895b1823919a730224a3abece760b046",
            "generated_at": 1798276655820,
            "situation_ref": "sha256:150a0a040950b71fe772c6ba179e8e4659fe54edc2b0d2c82ac47a3ee319c30d",
            "memory_refs": [
              "mem-3f2a7c18e5d9",
              "mem-b5e17c0a9d42"
            ],
            "evidence": [
              {
                "type": "situation",
                "ref": "revision:182",
                "digest": "sha256:0e77c757bc167742751a9eabc41416ef97d9133f86877a451fe0459165cb1e5c"
              },
              {
                "type": "memory",
                "ref": "mem-3f2a7c18e5d9",
                "digest": "sha256:da0f558cccd67261b9654476989588b62fcf3701578f967b222421087c79307d"
              }
            ]
          },
          "manifest_hash": "sha256:305df15cc2a8c6edc67bef2f4003664fc31815f7d2cfafcb28322e87472c4a86"
        },
        "run_ids": [
          "run-1"
        ],
        "runs": [],
        "user_inputs": [],
        "waiting_prompt": "",
        "budget_reason": "",
        "budget_status": "",
        "budget_paused_at_ms": 0,
        "budget_extension_count": 0,
        "compensations": [],
        "taken_over": false,
        "taken_over_by": "",
        "taken_over_at_ms": 0,
        "takeover_paused": false,
        "reconciled": false,
        "unknown_reconciliation": false,
        "created_at_ms": 1798276653010,
        "updated_at_ms": 1798276732400,
        "finished_at_ms": 0
      },
      "approval": {
        "approval_id": "apr-4c81d9a2e6f0",
        "task_id": "task-7f3a91c2e4b0",
        "run_id": "run-1",
        "step_id": "step-03",
        "tool_name": "alerting.close_ticket",
        "touchpoint_id": "tp-alerting-prod-01",
        "args_digest": "sha256:ed8aef71961bc759abd0fc6aa58b727daff6ff8be0b46e33f8e6d675a8d5426f",
        "idempotency_key": "sha256:a9702f8fef726749378d3f97c6ff4d73ba24dba6d2b9a0c8bd5a3b259a9fa056",
        "request_summary": "请求人 lin.xiao 请求执行 alerting.close_ticket（关闭工单）；副作用类别 irreversible_write；回滚方式 none；参数：{\"ticket_id\":\"INC-20261226-0417\",\"actor\":\"lin.xiao\",\"resolution\":\"变更 CHG-20261226-0094 已完成，关闭工单\"}",
        "risk": "irreversible_write",
        "side_effect": "IRREVERSIBLE_WRITE",
        "rollback": "none",
        "requester": "lin.xiao",
        "dept_id": "dept-it",
        "status": "pending",
        "required_approvals": 2,
        "approvers": [
          "chen.wei"
        ],
        "actions": [
          {
            "approver": "chen.wei",
            "decision": "approved",
            "comment": "已核对变更单与工单范围",
            "at_ms": 1798276732400
          }
        ],
        "created_at_ms": 1798276658120,
        "expires_at_ms": 1798277258120,
        "decided_at_ms": 0,
        "policy_version": "trigger-config-v5",
        "trace_id": "1cc98a4980435c4abdbf0dfe48eaca48",
        "credential": ""
      },
      "manifest": {
        "manifest_id": "mf-6d2a8c41e9b0",
        "task_id": "task-7f3a91c2e4b0",
        "run_id": "run-1",
        "dept_id": "dept-it",
        "requester": "lin.xiao",
        "created_at_ms": 1798276655820,
        "trigger_source": "trigger:trg-alert-p1@trigger-config-v5",
        "intent_summary": "处理 P1 告警 ALT-20261226-0081：核对关联工单 INC-20261226-0417，并在变更窗口结束后关闭工单",
        "active_skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
        "refs": [
          {
            "type": "skill_package",
            "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
            "version": "1.0.0",
            "digest": "sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
            "source": "touchpoint_skill",
            "reason": "trigger target_skill",
            "signature_status": "verified"
          }
        ],
        "tool_schema_digests": {
          "alerting.list_alerts": "sha256:681ce79c071a37d691408a1431136b6876b82f4dedeb19d4d609cb4cdce07016",
          "alerting.get_alert": "sha256:32ee53a2e0bdec9d454a5334d3063516073c5ff3f7001becfbe2be312c367d3e",
          "alerting.get_ticket": "sha256:4e1b21cd28875fe3f8d71ec358d1afc9b8cc3b4906f8af075d4501b859f1c8cb",
          "alerting.ack_ticket": "sha256:249a2999c5c636faacc84d840631e627bec3d332d72d8c1380b64ff87f3d8de8",
          "alerting.reopen_ticket": "sha256:e4bb84677f88f9d59007b06870450e99c0235b81a1c3e461aef4286980def129",
          "alerting.close_ticket": "sha256:6c3ee6fb16e59f709ce63b8d484ca5991f58520b06730470799f331c1e11a920"
        },
        "model_profile": "anspire:deepseek-v4.1-flash",
        "model_tier": "default",
        "policy_decision": "allowed",
        "policy_version": "trigger-config-v5",
        "approval_tickets": [],
        "budget": {
          "max_tool_calls": 8,
          "max_wall_time_ms": 60000,
          "max_tokens": 16384,
          "max_cost_usd": 1,
          "max_wakeups": 60
        },
        "step_ids": [
          "step-01",
          "step-02",
          "step-03"
        ],
        "context": {
          "cache_key": "sha256:149d165b97890481b54ba92083feb2a5895b1823919a730224a3abece760b046",
          "generated_at": 1798276655820,
          "situation_ref": "sha256:150a0a040950b71fe772c6ba179e8e4659fe54edc2b0d2c82ac47a3ee319c30d",
          "memory_refs": [
            "mem-3f2a7c18e5d9",
            "mem-b5e17c0a9d42"
          ],
          "evidence": [
            {
              "type": "situation",
              "ref": "revision:182",
              "digest": "sha256:0e77c757bc167742751a9eabc41416ef97d9133f86877a451fe0459165cb1e5c"
            },
            {
              "type": "memory",
              "ref": "mem-3f2a7c18e5d9",
              "digest": "sha256:da0f558cccd67261b9654476989588b62fcf3701578f967b222421087c79307d"
            }
          ]
        },
        "manifest_hash": "sha256:305df15cc2a8c6edc67bef2f4003664fc31815f7d2cfafcb28322e87472c4a86"
      },
      "timeline": {
        "stages": [
          {
            "key": "event",
            "index": "01",
            "title": "事件",
            "state": "done",
            "time_ms": 1798276652180,
            "duration": "L0 入库 +12ms",
            "summary": "告警事件已验身、去重入库并确认游标",
            "fields": [
              [
                "event_id",
                "evt-03a7c9d1"
              ],
              [
                "source / cursor",
                "alerting / 4772"
              ],
              [
                "event_type",
                "alert.raised"
              ],
              [
                "priority / sensitivity",
                "HIGH / S1"
              ],
              [
                "dedup_key",
                "sha256:f77b90de9d26bd25b8add400edba9084014992b053606f15fe2ada7b43a4dfcb"
              ],
              [
                "trace_id",
                "1cc98a4980435c4abdbf0dfe48eaca48"
              ]
            ],
            "checks": [
              [
                "L0 去重",
                "通过"
              ],
              [
                "events 日志",
                "seq 1784"
              ],
              [
                "acked_cursor",
                "4772"
              ],
              [
                "签名 / 通道",
                "tp-alerting-prod-01 active"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000015",
                "seq": 15,
                "event_type": "event",
                "decision": "ingested",
                "record_hash": "sha256:20dba7b7f5b62c2de2d62f525d48683b14fb5b11a2ad5fd495d57148bb3dce6d",
                "timestamp_ms": 1798276652180,
                "stage": "event",
                "label": "事件入库"
              }
            ],
            "note": "同一 dedup_key 重放会被 L0 判重，不重复触发下游。"
          },
          {
            "key": "funnel",
            "index": "02",
            "title": "漏斗",
            "state": "done",
            "time_ms": 1798276652520,
            "duration": "340ms",
            "summary": "L1 规则命中，P1 告警触发 trg-alert-p1",
            "fields": [
              [
                "rule",
                "r-alert-p1 · severity ≤ 2"
              ],
              [
                "trigger_id",
                "trg-alert-p1"
              ],
              [
                "policy_version",
                "trigger-config-v5"
              ],
              [
                "wakeup_quota",
                "30/min · 已用 12"
              ],
              [
                "local_prefilter",
                "true · 触点已匹配"
              ],
              [
                "阻断检查",
                "estop 未命中 · takeover 未命中"
              ]
            ],
            "checks": [
              [
                "l1_entered",
                "1284"
              ],
              [
                "l1_passed",
                "326"
              ],
              [
                "triggered",
                "41"
              ],
              [
                "takeover_blocked",
                "2"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000016",
                "seq": 16,
                "event_type": "intent",
                "decision": "task_created",
                "record_hash": "sha256:ed7cdb2ee3160bb03c80452306961365b85ce6508a915d5de240ae8077288caa",
                "timestamp_ms": 1798276652520,
                "stage": "funnel",
                "label": "任务创建（漏斗→任务）"
              }
            ],
            "note": "漏斗只做确定性规则、配额与阻断；不调用模型。"
          },
          {
            "key": "task",
            "index": "03",
            "title": "任务",
            "state": "done",
            "time_ms": 1798276655820,
            "duration": "2.8s",
            "summary": "L1 索引 → L2 DescribeSkill → L3 FetchSkill 校验 → 推理 → 不可变 Manifest",
            "fields": [
              [
                "task_id",
                "task-7f3a91c2e4b0"
              ],
              [
                "workflow_id",
                "task-7f3a91c2e4b0"
              ],
              [
                "status",
                "waiting_approval"
              ],
              [
                "skill_ref",
                "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d"
              ],
              [
                "model_profile",
                "anspire:deepseek-v4.1-flash / default"
              ],
              [
                "manifest",
                "mf-6d2a8c41e9b0 · sha256:305df15cc2a8c6edc67bef2f4003664fc31815f7d2cfafcb28322e87472c4a86"
              ]
            ],
            "checks": [
              [
                "skill 签名",
                "verified"
              ],
              [
                "包摘要",
                "match"
              ],
              [
                "工具归属",
                "绑定清单内"
              ],
              [
                "预算",
                "2/8 工具调用 · tokens 1842"
              ]
            ],
            "steps": [
              {
                "step_id": "step-01",
                "index": 1,
                "tool_name": "alerting.get_alert",
                "params": {
                  "alert_id": "ALT-20261226-0081"
                },
                "plan_reason": "确认告警是否仍为 firing 及关联工单",
                "expected_impact": "只读，无副作用",
                "touchpoint_id": "tp-alerting-prod-01",
                "side_effect": "READ_ONLY",
                "args_digest": "sha256:7bc7aa7d9e226c1aa3c75ec92026312811c960d94286c4998d559608f785e446",
                "idempotency_key": "sha256:9e86a5ae543751c3b67b7e198aa838add60fe921e6f4b5c814435bf6ceb040a5",
                "status": "succeeded",
                "receipt_id": "rcpt-a1f4c9d27b60",
                "decision": "allowed",
                "outcome": "succeeded",
                "reason": "",
                "attempts": 1,
                "idempotent_replay": false,
                "started_at_ms": 1798276656210,
                "finished_at_ms": 1798276656470
              },
              {
                "step_id": "step-02",
                "index": 2,
                "tool_name": "alerting.get_ticket",
                "params": {
                  "ticket_id": "INC-20261226-0417"
                },
                "plan_reason": "核对工单状态、变更窗口与是否已被确认",
                "expected_impact": "只读，无副作用",
                "touchpoint_id": "tp-alerting-prod-01",
                "side_effect": "READ_ONLY",
                "args_digest": "sha256:8b10672a74a907117d7a5aa6637d96b688705e4249d2d2c4215cc72a5bf1641a",
                "idempotency_key": "sha256:9aeb8089cbb49b7c3dcee08e3a4ce9b9e9ab3147a3c37a84198604b5f8850c78",
                "status": "succeeded",
                "receipt_id": "rcpt-a2b8e6d01c47",
                "decision": "allowed",
                "outcome": "succeeded",
                "reason": "",
                "attempts": 1,
                "idempotent_replay": false,
                "started_at_ms": 1798276656500,
                "finished_at_ms": 1798276657420
              },
              {
                "step_id": "step-03",
                "index": 3,
                "tool_name": "alerting.close_ticket",
                "params": {
                  "ticket_id": "INC-20261226-0417",
                  "actor": "lin.xiao",
                  "resolution": "变更 CHG-20261226-0094 已完成，关闭工单"
                },
                "plan_reason": "变更窗口已结束，告警已恢复，关闭关联工单",
                "expected_impact": "工单进入 closed 终态；不可恢复，无自动补偿",
                "touchpoint_id": "tp-alerting-prod-01",
                "side_effect": "IRREVERSIBLE_WRITE",
                "args_digest": "sha256:ed8aef71961bc759abd0fc6aa58b727daff6ff8be0b46e33f8e6d675a8d5426f",
                "idempotency_key": "sha256:a9702f8fef726749378d3f97c6ff4d73ba24dba6d2b9a0c8bd5a3b259a9fa056",
                "status": "waiting_approval",
                "approval_id": "apr-4c81d9a2e6f0",
                "decision": "",
                "outcome": "",
                "reason": "",
                "attempts": 0,
                "idempotent_replay": false,
                "started_at_ms": 0,
                "finished_at_ms": 0
              }
            ],
            "anchors": [
              {
                "audit_id": "aud-000016",
                "seq": 16,
                "event_type": "intent",
                "decision": "task_created",
                "record_hash": "sha256:ed7cdb2ee3160bb03c80452306961365b85ce6508a915d5de240ae8077288caa",
                "timestamp_ms": 1798276652520,
                "stage": "task",
                "label": "任务创建"
              },
              {
                "audit_id": "aud-000017",
                "seq": 17,
                "event_type": "assembly",
                "decision": "assembled",
                "record_hash": "sha256:d700a718c21fa9570404c8f5090f0278204aafa0673c2c4e893909dfcbd791b0",
                "timestamp_ms": 1798276655820,
                "stage": "task",
                "label": "Manifest 装配"
              }
            ],
            "note": "星核只存 Manifest 与引用；skill 正文留在触点。"
          },
          {
            "key": "approval",
            "index": "04",
            "title": "审批",
            "state": "active",
            "time_ms": 1798276658120,
            "duration": "等待第 2/2 人 · 剩余 05:28",
            "summary": "不可逆写要求 2 名互异非请求人；chen.wei 已批准，等待 zhou.min",
            "fields": [
              [
                "approval_id",
                "apr-4c81d9a2e6f0"
              ],
              [
                "tool_name",
                "alerting.close_ticket"
              ],
              [
                "risk / side_effect",
                "不可逆写 / IRREVERSIBLE_WRITE"
              ],
              [
                "required_approvals",
                "2 · 互异且非请求人"
              ],
              [
                "approvers",
                "chen.wei（1/2）"
              ],
              [
                "expires_at_ms",
                "2026-12-26 17:27:38"
              ]
            ],
            "checks": [
              [
                "args_digest 绑定",
                "match"
              ],
              [
                "approval TTL",
                "600s"
              ],
              [
                "技能重载",
                "待最终批准后 ReloadSkill"
              ],
              [
                "审批票据",
                "待签发 ApprovalCredential"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000018",
                "seq": 18,
                "event_type": "approval",
                "decision": "requested",
                "record_hash": "sha256:a244def33610719f6ccc37ee06460b90550e553b3c2456bb303a5e17c7c22989",
                "timestamp_ms": 1798276658120,
                "stage": "approval",
                "label": "审批请求"
              },
              {
                "audit_id": "aud-000019",
                "seq": 19,
                "event_type": "approval",
                "decision": "partial_approved",
                "record_hash": "sha256:5dac7c90e449032471dc616096fdbcee28c4f7b812deefd7397fc531a4a7641d",
                "timestamp_ms": 1798276732400,
                "stage": "approval",
                "label": "首人批准 1/2"
              }
            ],
            "note": "审批拒绝必须填写理由；逾期后读取状态为 expired，决策返回 409。"
          },
          {
            "key": "command",
            "index": "05",
            "title": "命令",
            "state": "idle",
            "time_ms": 0,
            "duration": "未下发",
            "summary": "等待双人审批满足后重载 skill、现签 RequesterToken 并下发 Command",
            "fields": [
              [
                "action",
                "execute"
              ],
              [
                "tool_name",
                "alerting.close_ticket"
              ],
              [
                "target",
                "tp-alerting-prod-01"
              ],
              [
                "idempotency_key",
                "sha256:a9702f8fef726749378d3f97c6ff4d73ba24dba6d2b9a0c8bd5a3b259a9fa056"
              ],
              [
                "PEP 复核",
                "未开始"
              ],
              [
                "command_id",
                "—"
              ]
            ],
            "checks": [
              [
                "AuthorizeCommand",
                "等待"
              ],
              [
                "审批凭证",
                "未签发"
              ],
              [
                "命令序号",
                "—"
              ],
              [
                "凭证 TTL",
                "60s（签发时）"
              ]
            ],
            "anchors": [],
            "note": "审批通过后先按固定 skill_ref 重新拉取并校验，再带凭证下发。"
          },
          {
            "key": "receipt",
            "index": "06",
            "title": "回执",
            "state": "idle",
            "time_ms": 0,
            "duration": "未开始",
            "summary": "无命令则无回执；回执必须签名并与 args_digest / 幂等键绑定",
            "fields": [
              [
                "receipt_id",
                "—"
              ],
              [
                "decision / outcome",
                "—"
              ],
              [
                "signature",
                "—"
              ],
              [
                "result_digest",
                "—"
              ],
              [
                "idempotent_replay",
                "—"
              ],
              [
                "reconcile_status",
                "—"
              ]
            ],
            "checks": [
              [
                "验签",
                "等待"
              ],
              [
                "任务/步骤绑定",
                "等待"
              ],
              [
                "幂等表",
                "等待"
              ],
              [
                "结果摘要",
                "等待"
              ]
            ],
            "anchors": [],
            "note": "工具返回值不作为回执；只有签名 Receipt 才算证据。"
          },
          {
            "key": "reconcile",
            "index": "07",
            "title": "对账",
            "state": "idle",
            "time_ms": 0,
            "duration": "未触发",
            "summary": "仅在回执缺失、非法或 unknown 时进入对账；当前未进入",
            "fields": [
              [
                "reconcile_status",
                "—"
              ],
              [
                "in_progress 等待",
                "未开始 · 上限 30s"
              ],
              [
                "not_executed 处置",
                "任务失败，不自动重试写"
              ],
              [
                "unknown 队列",
                "未产生"
              ]
            ],
            "checks": [
              [
                "回执超时",
                "未发生"
              ],
              [
                "签名/绑定失败",
                "未发生"
              ],
              [
                "人工处置",
                "不适用"
              ]
            ],
            "anchors": [],
            "note": "不可逆写没有自动补偿工具；本任务即使失败也不会重复关闭工单。"
          }
        ]
      },
      "brief": {
        "headline": "批准一次不可逆写：关闭 P1 告警关联工单",
        "why_me": "你是第 2/2 位审批人。不可逆写需要 2 名互异且非请求人的审批人；chen.wei 已批准，你的决定将直接满足双人门槛。",
        "why_me_chips": [
          "角色 approver",
          "非请求人",
          "尚未审批",
          "第 2/2 人"
        ],
        "what": "你需要对 alerting.close_ticket 的这次调用作出批准或拒绝。批准后星核会重载固定版本 skill、签发 ApprovalCredential，并由触点 PEP 复核后执行；拒绝必须填写理由，任务将终止。",
        "what_actions": [
          "批准",
          "拒绝"
        ],
        "impact": {
          "side_effect": "IRREVERSIBLE_WRITE",
          "irreversibility": "不可逆 · 无补偿工具",
          "rollback": "none",
          "scope": "工单 INC-20261226-0417 进入 closed 终态；关联变更 CHG-20261226-0094 的关单审计与下游复盘报表以 closed 为准。",
          "blast": [
            "1 张工单终态变更",
            "1 条变更关联关闭",
            "0 个自动补偿路径"
          ],
          "note": "工单已经 acknowledged；关闭后不能通过 reopen_ticket 恢复。"
        },
        "evidence": [
          [
            "Manifest",
            "mf-6d2a8c41e9b0",
            "sha256:305df15cc2a8c6edc67bef2f4003664fc31815f7d2cfafcb28322e87472c4a86",
            "ok"
          ],
          [
            "Skill 包",
            "alert-triage@1.0.0",
            "sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
            "verified"
          ],
          [
            "工具契约",
            "alerting.close_ticket",
            "sha256:6c3ee6fb16e59f709ce63b8d484ca5991f58520b06730470799f331c1e11a920",
            "match"
          ],
          [
            "审批绑定",
            "apr-4c81d9a2e6f0",
            "sha256:ed8aef71961bc759abd0fc6aa58b727daff6ff8be0b46e33f8e6d675a8d5426f",
            "match"
          ],
          [
            "策略与敏感度",
            "trigger-config-v5 · S1 ≤ S1",
            "required_approvals=2 · bound_tools=true",
            "pass"
          ]
        ],
        "if_not": {
          "headline": "审批将在 17:27:38 过期（剩余 05:28）",
          "lines": [
            "到期后读取状态显示 expired，审批决定返回 409 ERR_CN_APPROVAL_NOT_PENDING。",
            "工作流等待超时后以 approval_timeout 失败，任务置 failed。",
            "不会下发 close_ticket，不产生工单副作用；如需继续须重新发起任务与审批。"
          ]
        },
        "action_note": "批准即表示你已核对参数摘要、不可逆影响与回滚能力。"
      }
    },
    "b": {
      "id": "b",
      "label": "B · unknown 接管",
      "short": "unknown 接管",
      "actor_key": "b",
      "task_id": "task-c4d92e7a1f35",
      "collection": "todo",
      "status_label": "对账中 · 已接管",
      "tone": "info",
      "queue": {
        "title": "接管 unknown 任务",
        "subtitle": "对账中 outcome=unknown",
        "meta": "已接管 17:22:06",
        "tone": "info",
        "badge": "待复核"
      },
      "event": {
        "alert_id": "ALT-20261226-0079",
        "ticket_id": "INC-20261226-0402",
        "cursor": 4796
      },
      "task": {
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "workflow_id": "task-c4d92e7a1f35",
        "status": "running",
        "reason": "",
        "trigger_id": "trg-alert-p1",
        "policy_version": "trigger-config-v5",
        "dept_id": "dept-it",
        "requester": "wang.yu",
        "requester_scope": [
          "alerting.read",
          "alerting.write"
        ],
        "max_sensitivity": "S1",
        "intent_summary": "处理 P1 告警 ALT-20261226-0079：核对并签收关联工单 INC-20261226-0402，等待自动恢复校验",
        "source": "alerting",
        "source_touchpoint": "tp-alerting-prod-01",
        "event_id": "evt-6b2e0f84",
        "event_type": "alert.raised",
        "event_cursor": 4796,
        "dedup_key": "sha256:39f8a85c34e66bde7f86603886424f3cbba49814c1f82db110463459889f8fea",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
        "model_tier": "default",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "model_summary": "读取告警与工单，经单人审批后签收工单",
        "token_usage": 1620,
        "cost_usd": 0,
        "budget": {
          "max_tool_calls": 8,
          "max_wall_time_ms": 60000,
          "max_tokens": 16384,
          "max_cost_usd": 1,
          "max_wakeups": 60
        },
        "used_tool_calls": 1,
        "steps": [
          {
            "step_id": "step-01",
            "index": 1,
            "tool_name": "alerting.get_alert",
            "params": {
              "alert_id": "ALT-20261226-0079"
            },
            "plan_reason": "确认告警状态与关联工单",
            "expected_impact": "只读，无副作用",
            "touchpoint_id": "tp-alerting-prod-01",
            "side_effect": "READ_ONLY",
            "args_digest": "sha256:c7ab465b7cd76648cfa898951f3c4b3dded3db40d056fafff329b8299df5800a",
            "idempotency_key": "sha256:4b5be58c9fc6015699656be0eeac3705d88e359d9738b5e20d62cdd1da7f9074",
            "status": "succeeded",
            "receipt_id": "rcpt-b1f7c2e94a60",
            "decision": "allowed",
            "outcome": "succeeded",
            "reason": "",
            "attempts": 1,
            "idempotent_replay": false,
            "started_at_ms": 1798276796050,
            "finished_at_ms": 1798276796280
          },
          {
            "step_id": "step-02",
            "index": 2,
            "tool_name": "alerting.get_ticket",
            "params": {
              "ticket_id": "INC-20261226-0402"
            },
            "plan_reason": "核对工单是否仍为 open",
            "expected_impact": "只读，无副作用",
            "touchpoint_id": "tp-alerting-prod-01",
            "side_effect": "READ_ONLY",
            "args_digest": "sha256:303d0d3417748d9cd5c5465e37d4b8e5c5dc5a80abbfe2e288041647c0889fe1",
            "idempotency_key": "sha256:1fad54443761f65e475f14b7669c87a69629c33f9d24f755373d18913c999566",
            "status": "succeeded",
            "receipt_id": "rcpt-b2a4d81e60c7",
            "decision": "allowed",
            "outcome": "succeeded",
            "reason": "",
            "attempts": 1,
            "idempotent_replay": false,
            "started_at_ms": 1798276796300,
            "finished_at_ms": 1798276796500
          },
          {
            "step_id": "step-03",
            "index": 3,
            "tool_name": "alerting.ack_ticket",
            "params": {
              "ticket_id": "INC-20261226-0402",
              "actor": "wang.yu",
              "note": "已确认 P1 告警，开始处置"
            },
            "plan_reason": "签收已确认的 P1 工单，避免重复打扰",
            "expected_impact": "工单进入 acknowledged；可逆，声明补偿工具 alerting.reopen_ticket",
            "touchpoint_id": "tp-alerting-prod-01",
            "side_effect": "REVERSIBLE_WRITE",
            "args_digest": "sha256:6d0dcef3ea3f4e374a8b7a7a21484cb07f6762d48ea2cf11a0a717cceada9f80",
            "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
            "status": "reconciling",
            "approval_id": "apr-5b7e0c2a91d4",
            "decision": "allowed",
            "outcome": "unknown",
            "reason": "in_progress",
            "attempts": 1,
            "idempotent_replay": false,
            "started_at_ms": 1798276860020,
            "finished_at_ms": 0
          }
        ],
        "approval_ids": [
          "apr-5b7e0c2a91d4"
        ],
        "receipt_ids": [
          "rcpt-b1f7c2e94a60",
          "rcpt-b2a4d81e60c7",
          "rcpt-6a1d9f30b8c2"
        ],
        "manifest": {
          "manifest_id": "mf-8b1d4e2a7c90",
          "task_id": "task-c4d92e7a1f35",
          "run_id": "run-1",
          "dept_id": "dept-it",
          "requester": "wang.yu",
          "created_at_ms": 1798276795200,
          "trigger_source": "trigger:trg-alert-p1@trigger-config-v5",
          "intent_summary": "处理 P1 告警 ALT-20261226-0079：核对并签收关联工单 INC-20261226-0402，等待自动恢复校验",
          "active_skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
          "refs": [
            {
              "type": "skill_package",
              "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
              "version": "1.0.0",
              "digest": "sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
              "source": "touchpoint_skill",
              "reason": "trigger target_skill",
              "signature_status": "verified"
            }
          ],
          "tool_schema_digests": {
            "alerting.list_alerts": "sha256:681ce79c071a37d691408a1431136b6876b82f4dedeb19d4d609cb4cdce07016",
            "alerting.get_alert": "sha256:32ee53a2e0bdec9d454a5334d3063516073c5ff3f7001becfbe2be312c367d3e",
            "alerting.get_ticket": "sha256:4e1b21cd28875fe3f8d71ec358d1afc9b8cc3b4906f8af075d4501b859f1c8cb",
            "alerting.ack_ticket": "sha256:249a2999c5c636faacc84d840631e627bec3d332d72d8c1380b64ff87f3d8de8",
            "alerting.reopen_ticket": "sha256:e4bb84677f88f9d59007b06870450e99c0235b81a1c3e461aef4286980def129",
            "alerting.close_ticket": "sha256:6c3ee6fb16e59f709ce63b8d484ca5991f58520b06730470799f331c1e11a920"
          },
          "model_profile": "anspire:deepseek-v4.1-flash",
          "model_tier": "default",
          "policy_decision": "allowed",
          "policy_version": "trigger-config-v5",
          "approval_tickets": [],
          "budget": {
            "max_tool_calls": 8,
            "max_wall_time_ms": 60000,
            "max_tokens": 16384,
            "max_cost_usd": 1,
            "max_wakeups": 60
          },
          "step_ids": [
            "step-01",
            "step-02",
            "step-03"
          ],
          "context": {
            "cache_key": "sha256:a8c00cd56e829e6b1bf437a24c13d41ef5b9abf4525ee60ccb441677e75b6632",
            "generated_at": 1798276795200,
            "situation_ref": "sha256:5c23f4eeb65088b1c5e95cc0156c4f17c7cfe1b224d5711bdbe80ab0ecb3a1e7",
            "memory_refs": [
              "mem-3f2a7c18e5d9",
              "mem-b5e17c0a9d42"
            ],
            "evidence": [
              {
                "type": "situation",
                "ref": "revision:182",
                "digest": "sha256:0e77c757bc167742751a9eabc41416ef97d9133f86877a451fe0459165cb1e5c"
              },
              {
                "type": "memory",
                "ref": "mem-3f2a7c18e5d9",
                "digest": "sha256:da0f558cccd67261b9654476989588b62fcf3701578f967b222421087c79307d"
              }
            ]
          },
          "manifest_hash": "sha256:7956f1e391bd1ed9c94f7e8b6cb02fe13de4bb0d59f526949094cc520c4b23a8"
        },
        "run_ids": [
          "run-1"
        ],
        "runs": [],
        "user_inputs": [],
        "waiting_prompt": "",
        "budget_reason": "",
        "budget_status": "",
        "budget_paused_at_ms": 0,
        "budget_extension_count": 0,
        "compensations": [],
        "taken_over": true,
        "taken_over_by": "shen.qi",
        "taken_over_at_ms": 1798276926120,
        "takeover_paused": false,
        "reconciled": false,
        "unknown_reconciliation": false,
        "created_at_ms": 1798276794700,
        "updated_at_ms": 1798276926120,
        "finished_at_ms": 0
      },
      "approval": {
        "approval_id": "apr-5b7e0c2a91d4",
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "step_id": "step-03",
        "tool_name": "alerting.ack_ticket",
        "touchpoint_id": "tp-alerting-prod-01",
        "args_digest": "sha256:6d0dcef3ea3f4e374a8b7a7a21484cb07f6762d48ea2cf11a0a717cceada9f80",
        "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
        "request_summary": "请求人 wang.yu 请求执行 alerting.ack_ticket（签收工单）；副作用类别 reversible_write；回滚方式 revert；参数：{\"ticket_id\":\"INC-20261226-0402\",\"actor\":\"wang.yu\",\"note\":\"已确认 P1 告警，开始处置\"}",
        "risk": "reversible_write",
        "side_effect": "REVERSIBLE_WRITE",
        "rollback": "revert",
        "requester": "wang.yu",
        "dept_id": "dept-it",
        "status": "approved",
        "required_approvals": 1,
        "approvers": [
          "chen.wei"
        ],
        "actions": [
          {
            "approver": "chen.wei",
            "decision": "approved",
            "comment": "核对工单与告警一致",
            "at_ms": 1798276826400
          }
        ],
        "created_at_ms": 1798276797050,
        "expires_at_ms": 1798277397050,
        "decided_at_ms": 1798276826400,
        "policy_version": "trigger-config-v5",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "credential": "approval_credential:apr-5b7e0c2a91d4:args_digest_bound:ttl_300s"
      },
      "manifest": {
        "manifest_id": "mf-8b1d4e2a7c90",
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "dept_id": "dept-it",
        "requester": "wang.yu",
        "created_at_ms": 1798276795200,
        "trigger_source": "trigger:trg-alert-p1@trigger-config-v5",
        "intent_summary": "处理 P1 告警 ALT-20261226-0079：核对并签收关联工单 INC-20261226-0402，等待自动恢复校验",
        "active_skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
        "refs": [
          {
            "type": "skill_package",
            "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
            "version": "1.0.0",
            "digest": "sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
            "source": "touchpoint_skill",
            "reason": "trigger target_skill",
            "signature_status": "verified"
          }
        ],
        "tool_schema_digests": {
          "alerting.list_alerts": "sha256:681ce79c071a37d691408a1431136b6876b82f4dedeb19d4d609cb4cdce07016",
          "alerting.get_alert": "sha256:32ee53a2e0bdec9d454a5334d3063516073c5ff3f7001becfbe2be312c367d3e",
          "alerting.get_ticket": "sha256:4e1b21cd28875fe3f8d71ec358d1afc9b8cc3b4906f8af075d4501b859f1c8cb",
          "alerting.ack_ticket": "sha256:249a2999c5c636faacc84d840631e627bec3d332d72d8c1380b64ff87f3d8de8",
          "alerting.reopen_ticket": "sha256:e4bb84677f88f9d59007b06870450e99c0235b81a1c3e461aef4286980def129",
          "alerting.close_ticket": "sha256:6c3ee6fb16e59f709ce63b8d484ca5991f58520b06730470799f331c1e11a920"
        },
        "model_profile": "anspire:deepseek-v4.1-flash",
        "model_tier": "default",
        "policy_decision": "allowed",
        "policy_version": "trigger-config-v5",
        "approval_tickets": [],
        "budget": {
          "max_tool_calls": 8,
          "max_wall_time_ms": 60000,
          "max_tokens": 16384,
          "max_cost_usd": 1,
          "max_wakeups": 60
        },
        "step_ids": [
          "step-01",
          "step-02",
          "step-03"
        ],
        "context": {
          "cache_key": "sha256:a8c00cd56e829e6b1bf437a24c13d41ef5b9abf4525ee60ccb441677e75b6632",
          "generated_at": 1798276795200,
          "situation_ref": "sha256:5c23f4eeb65088b1c5e95cc0156c4f17c7cfe1b224d5711bdbe80ab0ecb3a1e7",
          "memory_refs": [
            "mem-3f2a7c18e5d9",
            "mem-b5e17c0a9d42"
          ],
          "evidence": [
            {
              "type": "situation",
              "ref": "revision:182",
              "digest": "sha256:0e77c757bc167742751a9eabc41416ef97d9133f86877a451fe0459165cb1e5c"
            },
            {
              "type": "memory",
              "ref": "mem-3f2a7c18e5d9",
              "digest": "sha256:da0f558cccd67261b9654476989588b62fcf3701578f967b222421087c79307d"
            }
          ]
        },
        "manifest_hash": "sha256:7956f1e391bd1ed9c94f7e8b6cb02fe13de4bb0d59f526949094cc520c4b23a8"
      },
      "timeline": {
        "stages": [
          {
            "key": "event",
            "index": "01",
            "title": "事件",
            "state": "done",
            "time_ms": 1798276794220,
            "duration": "L0 入库 +11ms",
            "summary": "告警事件入库并确认游标",
            "fields": [
              [
                "event_id",
                "evt-6b2e0f84"
              ],
              [
                "source / cursor",
                "alerting / 4796"
              ],
              [
                "event_type",
                "alert.raised"
              ],
              [
                "priority / sensitivity",
                "HIGH / S1"
              ],
              [
                "dedup_key",
                "sha256:39f8a85c34e66bde7f86603886424f3cbba49814c1f82db110463459889f8fea"
              ],
              [
                "trace_id",
                "06ad7a30fdee9bbbde6d6f2cd8221e4f"
              ]
            ],
            "checks": [
              [
                "L0 去重",
                "通过"
              ],
              [
                "events 日志",
                "seq 1809"
              ],
              [
                "acked_cursor",
                "4796"
              ],
              [
                "签名 / 通道",
                "tp-alerting-prod-01 active"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000020",
                "seq": 20,
                "event_type": "event",
                "decision": "ingested",
                "record_hash": "sha256:91df5c3c0e5e56246436a9ede8aa1b8b09209c176a11e63f5265da1c58a60683",
                "timestamp_ms": 1798276794220,
                "stage": "event",
                "label": "事件入库"
              }
            ],
            "note": "同一告警的重复上行不会重复建任务。"
          },
          {
            "key": "funnel",
            "index": "02",
            "title": "漏斗",
            "state": "done",
            "time_ms": 1798276794700,
            "duration": "480ms",
            "summary": "L1 命中并触发 trg-alert-p1；当时无接管、无急停",
            "fields": [
              [
                "rule",
                "r-alert-p1 · severity ≤ 2"
              ],
              [
                "trigger_id",
                "trg-alert-p1"
              ],
              [
                "policy_version",
                "trigger-config-v5"
              ],
              [
                "wakeup_quota",
                "30/min · 已用 14"
              ],
              [
                "local_prefilter",
                "true"
              ],
              [
                "阻断检查",
                "触发时未命中"
              ]
            ],
            "checks": [
              [
                "l1_entered",
                "1284"
              ],
              [
                "l1_passed",
                "326"
              ],
              [
                "triggered",
                "41"
              ],
              [
                "takeover_blocked",
                "2"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000021",
                "seq": 21,
                "event_type": "intent",
                "decision": "task_created",
                "record_hash": "sha256:3a1aed14925bcd1a6ce30767573da55ffb9c220e9ec9d468c2955b26485a1501",
                "timestamp_ms": 1798276794700,
                "stage": "funnel",
                "label": "任务创建"
              }
            ],
            "note": "接管发生在任务运行后，不追溯影响已创建任务。"
          },
          {
            "key": "task",
            "index": "03",
            "title": "任务",
            "state": "done",
            "time_ms": 1798276795200,
            "duration": "2.7s",
            "summary": "计划三步：读告警 → 读工单 → 签收工单（可逆写，1 人审批）",
            "fields": [
              [
                "task_id",
                "task-c4d92e7a1f35"
              ],
              [
                "workflow_id",
                "task-c4d92e7a1f35"
              ],
              [
                "status",
                "running · 已接管"
              ],
              [
                "skill_ref",
                "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d"
              ],
              [
                "model_profile",
                "anspire:deepseek-v4.1-flash / default"
              ],
              [
                "manifest",
                "mf-8b1d4e2a7c90 · sha256:7956f1e391bd1ed9c94f7e8b6cb02fe13de4bb0d59f526949094cc520c4b23a8"
              ]
            ],
            "checks": [
              [
                "skill 签名",
                "verified"
              ],
              [
                "包摘要",
                "match"
              ],
              [
                "工具归属",
                "绑定清单内"
              ],
              [
                "补偿工具",
                "alerting.reopen_ticket"
              ]
            ],
            "steps": [
              {
                "step_id": "step-01",
                "index": 1,
                "tool_name": "alerting.get_alert",
                "params": {
                  "alert_id": "ALT-20261226-0079"
                },
                "plan_reason": "确认告警状态与关联工单",
                "expected_impact": "只读，无副作用",
                "touchpoint_id": "tp-alerting-prod-01",
                "side_effect": "READ_ONLY",
                "args_digest": "sha256:c7ab465b7cd76648cfa898951f3c4b3dded3db40d056fafff329b8299df5800a",
                "idempotency_key": "sha256:4b5be58c9fc6015699656be0eeac3705d88e359d9738b5e20d62cdd1da7f9074",
                "status": "succeeded",
                "receipt_id": "rcpt-b1f7c2e94a60",
                "decision": "allowed",
                "outcome": "succeeded",
                "reason": "",
                "attempts": 1,
                "idempotent_replay": false,
                "started_at_ms": 1798276796050,
                "finished_at_ms": 1798276796280
              },
              {
                "step_id": "step-02",
                "index": 2,
                "tool_name": "alerting.get_ticket",
                "params": {
                  "ticket_id": "INC-20261226-0402"
                },
                "plan_reason": "核对工单是否仍为 open",
                "expected_impact": "只读，无副作用",
                "touchpoint_id": "tp-alerting-prod-01",
                "side_effect": "READ_ONLY",
                "args_digest": "sha256:303d0d3417748d9cd5c5465e37d4b8e5c5dc5a80abbfe2e288041647c0889fe1",
                "idempotency_key": "sha256:1fad54443761f65e475f14b7669c87a69629c33f9d24f755373d18913c999566",
                "status": "succeeded",
                "receipt_id": "rcpt-b2a4d81e60c7",
                "decision": "allowed",
                "outcome": "succeeded",
                "reason": "",
                "attempts": 1,
                "idempotent_replay": false,
                "started_at_ms": 1798276796300,
                "finished_at_ms": 1798276796500
              },
              {
                "step_id": "step-03",
                "index": 3,
                "tool_name": "alerting.ack_ticket",
                "params": {
                  "ticket_id": "INC-20261226-0402",
                  "actor": "wang.yu",
                  "note": "已确认 P1 告警，开始处置"
                },
                "plan_reason": "签收已确认的 P1 工单，避免重复打扰",
                "expected_impact": "工单进入 acknowledged；可逆，声明补偿工具 alerting.reopen_ticket",
                "touchpoint_id": "tp-alerting-prod-01",
                "side_effect": "REVERSIBLE_WRITE",
                "args_digest": "sha256:6d0dcef3ea3f4e374a8b7a7a21484cb07f6762d48ea2cf11a0a717cceada9f80",
                "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
                "status": "reconciling",
                "approval_id": "apr-5b7e0c2a91d4",
                "decision": "allowed",
                "outcome": "unknown",
                "reason": "in_progress",
                "attempts": 1,
                "idempotent_replay": false,
                "started_at_ms": 1798276860020,
                "finished_at_ms": 0
              }
            ],
            "anchors": [
              {
                "audit_id": "aud-000021",
                "seq": 21,
                "event_type": "intent",
                "decision": "task_created",
                "record_hash": "sha256:3a1aed14925bcd1a6ce30767573da55ffb9c220e9ec9d468c2955b26485a1501",
                "timestamp_ms": 1798276794700,
                "stage": "task",
                "label": "任务创建"
              },
              {
                "audit_id": "aud-000022",
                "seq": 22,
                "event_type": "assembly",
                "decision": "assembled",
                "record_hash": "sha256:1c5c78d6f360a2499a426c0f2220299f6e2b0cc25981f34256c4614f4eb94a99",
                "timestamp_ms": 1798276795200,
                "stage": "task",
                "label": "Manifest 装配"
              }
            ],
            "note": "可逆写声明 rollback=revert 与 compensation_tool，后续才可自动补偿。"
          },
          {
            "key": "approval",
            "index": "04",
            "title": "审批",
            "state": "done",
            "time_ms": 1798276797050,
            "duration": "29.4s",
            "summary": "可逆写 1 人审批：chen.wei 批准；已重载 skill 并签发审批凭证",
            "fields": [
              [
                "approval_id",
                "apr-5b7e0c2a91d4"
              ],
              [
                "tool_name",
                "alerting.ack_ticket"
              ],
              [
                "risk / side_effect",
                "可逆写 / REVERSIBLE_WRITE"
              ],
              [
                "required_approvals",
                "1 · 非请求人"
              ],
              [
                "approvers",
                "chen.wei（1/1）"
              ],
              [
                "decided_at",
                "2026-12-26 17:20:26"
              ]
            ],
            "checks": [
              [
                "args_digest 绑定",
                "match"
              ],
              [
                "ReloadSkill",
                "digest match"
              ],
              [
                "审批凭证",
                "已签发 · TTL 300s"
              ],
              [
                "审批票据",
                "已绑定 approval_id + args_digest"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000023",
                "seq": 23,
                "event_type": "approval",
                "decision": "requested",
                "record_hash": "sha256:69f071c1555b5e34dc8fdf333243664e8fbe97bd348146b8ba2f76e485a1cee0",
                "timestamp_ms": 1798276797050,
                "stage": "approval",
                "label": "审批请求"
              },
              {
                "audit_id": "aud-000024",
                "seq": 24,
                "event_type": "approval",
                "decision": "approved",
                "record_hash": "sha256:c73224aa74d6b142bac68602492c162f5c1e9405a9d7f3c5a4117e86cf916cea",
                "timestamp_ms": 1798276826400,
                "stage": "approval",
                "label": "批准 1/1"
              }
            ],
            "note": "批准后必须重新拉取固定版本 skill 并校验摘要，失败则任务失败。"
          },
          {
            "key": "command",
            "index": "05",
            "title": "命令",
            "state": "active",
            "time_ms": 1798276860020,
            "duration": "执行 60s 超时 → 对账命令",
            "summary": "execute 命令已 ack 但 60s 内无回执；随后下发 reconcile 命令",
            "fields": [
              [
                "execute command",
                "cmd-2f6c8a1b4d70 · acked"
              ],
              [
                "reconcile command",
                "cmd-9d3f0a7251c8 · dispatched"
              ],
              [
                "tool_name",
                "alerting.ack_ticket"
              ],
              [
                "target",
                "tp-alerting-prod-01"
              ],
              [
                "idempotency_key",
                "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315"
              ],
              [
                "command.timeout_ms",
                "60000"
              ]
            ],
            "checks": [
              [
                "AuthorizeCommand",
                "allowed"
              ],
              [
                "PEP 复核",
                "allowed"
              ],
              [
                "Ack",
                "17:21:00.190"
              ],
              [
                "Token jti",
                "入命令审计"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000025",
                "seq": 25,
                "event_type": "command",
                "decision": "dispatched",
                "record_hash": "sha256:5d0113da96f8dc9c064c81f9d9d4b2014e26504b7e72c41138befe50882e213f",
                "timestamp_ms": 1798276860020,
                "stage": "command",
                "label": "execute 命令下发"
              },
              {
                "audit_id": "aud-000026",
                "seq": 26,
                "event_type": "command",
                "decision": "dispatched",
                "record_hash": "sha256:3499934d57a9dcd15b512883e107030f1d68c3a4ff5d3ef27818230e6b3c9f31",
                "timestamp_ms": 1798276922050,
                "stage": "command",
                "label": "reconcile 命令下发"
              }
            ],
            "note": "对账命令复用同一个幂等键；不重复执行写操作。"
          },
          {
            "key": "receipt",
            "index": "06",
            "title": "回执",
            "state": "active",
            "time_ms": 1798276923000,
            "duration": "unknown · in_progress",
            "summary": "对账回执验签通过，但触点在途表命中，返回 reconcile_status=in_progress",
            "fields": [
              [
                "receipt_id",
                "rcpt-6a1d9f30b8c2"
              ],
              [
                "kind / decision",
                "reconcile / allowed"
              ],
              [
                "outcome",
                "unknown"
              ],
              [
                "reconcile_status",
                "in_progress"
              ],
              [
                "result_digest",
                "sha256:2d2a234f9ee882c7b239620f76cd9407396fa2b60e06d4fbb7d84fe36096b671"
              ],
              [
                "signature",
                "verified · 绑定匹配"
              ]
            ],
            "checks": [
              [
                "验签",
                "通过"
              ],
              [
                "command / task / step 绑定",
                "match"
              ],
              [
                "幂等键",
                "step-03 一致"
              ],
              [
                "原执行回执",
                "未收到"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000027",
                "seq": 27,
                "event_type": "reconcile",
                "decision": "in_progress_wait",
                "record_hash": "sha256:40a58582a658b73d6b3831d6ca313efa464dcb7d97c599488d4e79a2c17ea364",
                "timestamp_ms": 1798276923000,
                "stage": "receipt",
                "label": "对账 in_progress · outcome=unknown"
              }
            ],
            "note": "原 execute 命令可能仍在触点进程中执行；在途表未清空之前不能判定未执行。"
          },
          {
            "key": "reconcile",
            "index": "07",
            "title": "对账",
            "state": "active",
            "time_ms": 1798276923000,
            "duration": "等待 00:07 / 00:30 · 剩余 23s",
            "summary": "星核按 200ms 轮询在途表；接管标记已写入，但在途 ReconcileStep 尚未到暂停点",
            "fields": [
              [
                "step status",
                "reconciling"
              ],
              [
                "step outcome",
                "unknown"
              ],
              [
                "in_progress 已等待",
                "00:07 / 00:30"
              ],
              [
                "taken_over",
                "true · shen.qi · 17:22:06"
              ],
              [
                "takeover_paused",
                "false · 轮询在途"
              ],
              [
                "超时后路径",
                "MarkUnknown → unknown 队列"
              ]
            ],
            "checks": [
              [
                "in_progress 上限",
                "30000ms"
              ],
              [
                "轮询间隔",
                "200ms"
              ],
              [
                "接管阻断 PrepareStep",
                "active"
              ],
              [
                "自动重试写操作",
                "禁用"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000027",
                "seq": 27,
                "event_type": "reconcile",
                "decision": "in_progress_wait",
                "record_hash": "sha256:40a58582a658b73d6b3831d6ca313efa464dcb7d97c599488d4e79a2c17ea364",
                "timestamp_ms": 1798276923000,
                "stage": "reconcile",
                "label": "in_progress 等待"
              },
              {
                "audit_id": "aud-000028",
                "seq": 28,
                "event_type": "takeover",
                "decision": "taken_over",
                "record_hash": "sha256:acab191e5b667e089c0b6cff1244eb021a3f0ba206dde878e80d5d4c300df7b1",
                "timestamp_ms": 1798276926120,
                "stage": "takeover",
                "label": "人工接管标记"
              }
            ],
            "note": "若 23 秒内未返回或工作流未进入暂停点，任务将转 failed/manual_reconciliation_required，写入 unknown 队列，再由 ops 标记 executed 或 not_executed。"
          }
        ]
      },
      "handoff": {
        "scope": "task",
        "target": "task-c4d92e7a1f35",
        "generated_at_ms": 1798276926120,
        "task_ids": [
          "task-c4d92e7a1f35"
        ],
        "situation": {
          "systems": 2,
          "degraded_systems": 1,
          "open_anomalies_visible": 2,
          "trimmed_s2": 1,
          "alerting_health": "degraded"
        },
        "unclosed_steps": [
          {
            "task_id": "task-c4d92e7a1f35",
            "step_id": "step-03",
            "status": "reconciling",
            "tool_name": "alerting.ack_ticket",
            "touchpoint_id": "tp-alerting-prod-01",
            "approval_id": "apr-5b7e0c2a91d4",
            "receipt_id": "rcpt-6a1d9f30b8c2",
            "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
            "side_effect": "REVERSIBLE_WRITE",
            "params": {
              "ticket_id": "INC-20261226-0402",
              "actor": "wang.yu",
              "note": "已确认 P1 告警，开始处置"
            },
            "plan_reason": "签收已确认的 P1 工单，避免重复打扰",
            "expected_impact": "工单进入 acknowledged；可逆，声明补偿工具 alerting.reopen_ticket",
            "reason": "reconcile in_progress · outcome=unknown"
          }
        ],
        "pending_approvals": [],
        "operation_sheet": [
          {
            "task_id": "task-c4d92e7a1f35",
            "step_id": "step-03",
            "status": "reconciling",
            "tool_name": "alerting.ack_ticket",
            "touchpoint_id": "tp-alerting-prod-01",
            "approval_id": "apr-5b7e0c2a91d4",
            "receipt_id": "rcpt-6a1d9f30b8c2",
            "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
            "side_effect": "REVERSIBLE_WRITE",
            "params": {
              "ticket_id": "INC-20261226-0402",
              "actor": "wang.yu",
              "note": "已确认 P1 告警，开始处置"
            },
            "plan_reason": "签收已确认的 P1 工单，避免重复打扰",
            "expected_impact": "工单进入 acknowledged；可逆，声明补偿工具 alerting.reopen_ticket",
            "reason": "人工核对工单 INC-20261226-0402 的当前状态；若已 acknowledged 交还后让对账按 executed 收敛；若仍 open 则按 not_executed 收敛"
          }
        ],
        "suggestions": [
          "自动执行与主动触发已禁用；星核仅提供信息、建议与操作单",
          "接管标记已写入，但当前在途对账轮询尚未到暂停点（takeover_paused=false）",
          "对账等待剩余 23 秒；若超时未返回，工作流将进入 MarkUnknown 并由 ops 角色在 unknown 队列处置"
        ]
      },
      "brief": {
        "headline": "接管一个卡在 unknown 的在途任务",
        "why_me": "你具备 oncall 的 takeover 与 ops 角色。任务对账返回 in_progress / outcome=unknown；接管标记已写入，自动执行与主动触发被阻断。",
        "why_me_chips": [
          "角色 oncall",
          "takeover",
          "ops",
          "estop_local"
        ],
        "what": "在工单系统核对 INC-20261226-0402 是否已 acknowledged，再交还控制权让对账收敛；若对账在 23 秒内超时，任务会进入 unknown 队列，届时由 ops 按 executed 或 not_executed 处置。",
        "what_actions": [
          "核对交接视图",
          "交还控制权",
          "进入 unknown 处置（未入队，禁用）"
        ],
        "impact": {
          "side_effect": "REVERSIBLE_WRITE",
          "irreversibility": "可逆 · 已声明 reopen_ticket",
          "rollback": "revert · compensation_tool=alerting.reopen_ticket",
          "scope": "工单 INC-20261226-0402 的签收状态未确认；原 execute 命令可能仍在触点执行，也可能从未执行。",
          "blast": [
            "1 张工单状态待核对",
            "1 个步骤 reconciling",
            "自动重试写操作已禁用"
          ],
          "note": "在 unknown 边界，不得用工具返回值猜测结果；以触点幂等表/在途表或人工核对为准。"
        },
        "evidence": [
          [
            "Manifest",
            "mf-8b1d4e2a7c90",
            "sha256:7956f1e391bd1ed9c94f7e8b6cb02fe13de4bb0d59f526949094cc520c4b23a8",
            "ok"
          ],
          [
            "原 execute 命令",
            "cmd-2f6c8a1b4d70",
            "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
            "acked · 无回执"
          ],
          [
            "对账回执",
            "rcpt-6a1d9f30b8c2",
            "sha256:2d2a234f9ee882c7b239620f76cd9407396fa2b60e06d4fbb7d84fe36096b671",
            "verified · in_progress"
          ],
          [
            "接管审计",
            "aud-000028",
            "sha256:acab191e5b667e089c0b6cff1244eb021a3f0ba206dde878e80d5d4c300df7b1",
            "taken_over"
          ],
          [
            "HandoffView",
            "scope=task · target=task-c4d92e7a1f35",
            "1 个未闭环 Step · 0 个待审批项",
            "已生成"
          ]
        ],
        "if_not": {
          "headline": "in_progress 等待剩余 23 秒（上限 30s）",
          "lines": [
            "若对账超时未返回：MarkUnknown 写入 unknown 队列，任务转 failed/manual_reconciliation_required。",
            "接管阻止后续 PrepareStep 与主动触发，但当前在途 ReconcileStep 不读取 takeover 信号。",
            "进入 unknown 队列后，需由具备 ops 角色的主体按 executed / not_executed 标记；不会自动重试写操作。"
          ]
        },
        "action_note": "接管期间星核只提供信息、建议与操作单；不会自动推进写操作。"
      }
    },
    "c": {
      "id": "c",
      "label": "C · 失败复盘",
      "short": "失败复盘",
      "actor_key": "c",
      "task_id": "task-2b8e4d61a9c7",
      "collection": "todo",
      "status_label": "失败 · 待复核",
      "tone": "danger",
      "queue": {
        "title": "查任务为什么失败",
        "subtitle": "执行期状态漂移 · 无副作用",
        "meta": "失败于 17:04:41",
        "tone": "warn",
        "badge": "待复核"
      },
      "event": {
        "alert_id": "ALT-20261226-0064",
        "ticket_id": "INC-20261226-0384",
        "cursor": 4698
      },
      "task": {
        "task_id": "task-2b8e4d61a9c7",
        "run_id": "run-1",
        "workflow_id": "task-2b8e4d61a9c7",
        "status": "failed",
        "reason": "step_failed: step-03: tool_error: ticket_not_open",
        "trigger_id": "trg-alert-p1",
        "policy_version": "trigger-config-v5",
        "dept_id": "dept-it",
        "requester": "li.na",
        "requester_scope": [
          "alerting.read",
          "alerting.write"
        ],
        "max_sensitivity": "S1",
        "intent_summary": "处理 P1 告警 ALT-20261226-0064：核对并签收关联工单 INC-20261226-0384",
        "source": "alerting",
        "source_touchpoint": "tp-alerting-prod-01",
        "event_id": "evt-1f6c8a32",
        "event_type": "alert.raised",
        "event_cursor": 4698,
        "dedup_key": "sha256:9139b55a9d20f9c25f6a59426723da6bdd022ce1500a2a958b472903c1bfc21c",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
        "model_tier": "default",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "model_summary": "读取告警与工单，经单人审批后签收工单",
        "token_usage": 1810,
        "cost_usd": 0,
        "budget": {
          "max_tool_calls": 8,
          "max_wall_time_ms": 60000,
          "max_tokens": 16384,
          "max_cost_usd": 1,
          "max_wakeups": 60
        },
        "used_tool_calls": 3,
        "steps": [
          {
            "step_id": "step-01",
            "index": 1,
            "tool_name": "alerting.get_alert",
            "params": {
              "alert_id": "ALT-20261226-0064"
            },
            "plan_reason": "确认告警状态与关联工单",
            "expected_impact": "只读，无副作用",
            "touchpoint_id": "tp-alerting-prod-01",
            "side_effect": "READ_ONLY",
            "args_digest": "sha256:276bf8f80739375d1228d3f300b9855164c48133ab6afcf631d3bff8daf41345",
            "idempotency_key": "sha256:35501bd7e2eaf3159e8723d8413cc1f577e246779e38dc24da45cfa5e086591d",
            "status": "succeeded",
            "receipt_id": "rcpt-c1d5a92e7f03",
            "decision": "allowed",
            "outcome": "succeeded",
            "reason": "",
            "attempts": 1,
            "idempotent_replay": false,
            "started_at_ms": 1798275854500,
            "finished_at_ms": 1798275854720
          },
          {
            "step_id": "step-02",
            "index": 2,
            "tool_name": "alerting.get_ticket",
            "params": {
              "ticket_id": "INC-20261226-0384"
            },
            "plan_reason": "确认工单处于 open 且可签收",
            "expected_impact": "只读，无副作用",
            "touchpoint_id": "tp-alerting-prod-01",
            "side_effect": "READ_ONLY",
            "args_digest": "sha256:48fd62e11fbf1c010ee01f26bde8d2bc18540e53a056b39cceb81a7a02751104",
            "idempotency_key": "sha256:40c890c6383188b4775b1b2ff2742cfa754827c63218ae43ebf9ea56947836d7",
            "status": "succeeded",
            "receipt_id": "rcpt-c2e6b81f4a95",
            "decision": "allowed",
            "outcome": "succeeded",
            "reason": "",
            "attempts": 1,
            "idempotent_replay": true,
            "started_at_ms": 1798275854800,
            "finished_at_ms": 1798275855100
          },
          {
            "step_id": "step-03",
            "index": 3,
            "tool_name": "alerting.ack_ticket",
            "params": {
              "ticket_id": "INC-20261226-0384",
              "actor": "li.na",
              "note": "已确认 P1 告警，准备签收"
            },
            "plan_reason": "签收工单以表明已接手处理",
            "expected_impact": "工单进入 acknowledged；可逆，声明补偿工具 alerting.reopen_ticket",
            "touchpoint_id": "tp-alerting-prod-01",
            "side_effect": "REVERSIBLE_WRITE",
            "args_digest": "sha256:c400be3b28e9cf7b49ba929775aa4cb7c96f21186516c14574701013f0fd50ff",
            "idempotency_key": "sha256:0c6264542b735861dd86e727b754b0e713b68481a0f7acf89e1fefe3bd33692e",
            "status": "failed",
            "approval_id": "apr-8f2c6e10b4d9",
            "receipt_id": "rcpt-3e7b0d61c9a4",
            "decision": "allowed",
            "outcome": "failed",
            "reason": "tool_error: ticket_not_open",
            "attempts": 1,
            "idempotent_replay": false,
            "started_at_ms": 1798275880020,
            "finished_at_ms": 1798275881315
          }
        ],
        "approval_ids": [
          "apr-8f2c6e10b4d9"
        ],
        "receipt_ids": [
          "rcpt-c1d5a92e7f03",
          "rcpt-c2e6b81f4a95",
          "rcpt-3e7b0d61c9a4"
        ],
        "manifest": {
          "manifest_id": "mf-3e8b7d12a5c4",
          "task_id": "task-2b8e4d61a9c7",
          "run_id": "run-1",
          "dept_id": "dept-it",
          "requester": "li.na",
          "created_at_ms": 1798275854200,
          "trigger_source": "trigger:trg-alert-p1@trigger-config-v5",
          "intent_summary": "处理 P1 告警 ALT-20261226-0064：核对并签收关联工单 INC-20261226-0384",
          "active_skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
          "refs": [
            {
              "type": "skill_package",
              "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
              "version": "1.0.0",
              "digest": "sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
              "source": "touchpoint_skill",
              "reason": "trigger target_skill",
              "signature_status": "verified"
            }
          ],
          "tool_schema_digests": {
            "alerting.list_alerts": "sha256:681ce79c071a37d691408a1431136b6876b82f4dedeb19d4d609cb4cdce07016",
            "alerting.get_alert": "sha256:32ee53a2e0bdec9d454a5334d3063516073c5ff3f7001becfbe2be312c367d3e",
            "alerting.get_ticket": "sha256:4e1b21cd28875fe3f8d71ec358d1afc9b8cc3b4906f8af075d4501b859f1c8cb",
            "alerting.ack_ticket": "sha256:249a2999c5c636faacc84d840631e627bec3d332d72d8c1380b64ff87f3d8de8",
            "alerting.reopen_ticket": "sha256:e4bb84677f88f9d59007b06870450e99c0235b81a1c3e461aef4286980def129",
            "alerting.close_ticket": "sha256:6c3ee6fb16e59f709ce63b8d484ca5991f58520b06730470799f331c1e11a920"
          },
          "model_profile": "anspire:deepseek-v4.1-flash",
          "model_tier": "default",
          "policy_decision": "allowed",
          "policy_version": "trigger-config-v5",
          "approval_tickets": [],
          "budget": {
            "max_tool_calls": 8,
            "max_wall_time_ms": 60000,
            "max_tokens": 16384,
            "max_cost_usd": 1,
            "max_wakeups": 60
          },
          "step_ids": [
            "step-01",
            "step-02",
            "step-03"
          ],
          "context": {
            "cache_key": "sha256:e37b57e648012a09212b5cd6f5d63b3626461a3150c67afee745f47759c769ba",
            "generated_at": 1798275854200,
            "situation_ref": "sha256:3d08c8712be80b9ba4e729069fde9130fd478999fe8a3ea055eb2b3b0eb432da",
            "memory_refs": [
              "mem-3f2a7c18e5d9",
              "mem-b5e17c0a9d42"
            ],
            "evidence": [
              {
                "type": "situation",
                "ref": "revision:182",
                "digest": "sha256:0e77c757bc167742751a9eabc41416ef97d9133f86877a451fe0459165cb1e5c"
              },
              {
                "type": "memory",
                "ref": "mem-3f2a7c18e5d9",
                "digest": "sha256:da0f558cccd67261b9654476989588b62fcf3701578f967b222421087c79307d"
              }
            ]
          },
          "manifest_hash": "sha256:bcaf53a2c4841918c6309f56431ceccc741b0d0f82ba661e0f1791bc6a715e96"
        },
        "run_ids": [
          "run-1"
        ],
        "runs": [],
        "user_inputs": [],
        "waiting_prompt": "",
        "budget_reason": "",
        "budget_status": "",
        "budget_paused_at_ms": 0,
        "budget_extension_count": 0,
        "compensations": [],
        "taken_over": false,
        "taken_over_by": "",
        "taken_over_at_ms": 0,
        "takeover_paused": false,
        "reconciled": false,
        "unknown_reconciliation": false,
        "created_at_ms": 1798275852010,
        "updated_at_ms": 1798275881460,
        "finished_at_ms": 1798275881460
      },
      "approval": {
        "approval_id": "apr-8f2c6e10b4d9",
        "task_id": "task-2b8e4d61a9c7",
        "run_id": "run-1",
        "step_id": "step-03",
        "tool_name": "alerting.ack_ticket",
        "touchpoint_id": "tp-alerting-prod-01",
        "args_digest": "sha256:c400be3b28e9cf7b49ba929775aa4cb7c96f21186516c14574701013f0fd50ff",
        "idempotency_key": "sha256:0c6264542b735861dd86e727b754b0e713b68481a0f7acf89e1fefe3bd33692e",
        "request_summary": "请求人 li.na 请求执行 alerting.ack_ticket（签收工单）；副作用类别 reversible_write；回滚方式 revert；参数：{\"ticket_id\":\"INC-20261226-0384\",\"actor\":\"li.na\",\"note\":\"已确认 P1 告警，准备签收\"}",
        "risk": "reversible_write",
        "side_effect": "REVERSIBLE_WRITE",
        "rollback": "revert",
        "requester": "li.na",
        "dept_id": "dept-it",
        "status": "approved",
        "required_approvals": 1,
        "approvers": [
          "chen.wei"
        ],
        "actions": [
          {
            "approver": "chen.wei",
            "decision": "approved",
            "comment": "核对工单与告警一致",
            "at_ms": 1798275879100
          }
        ],
        "created_at_ms": 1798275855600,
        "expires_at_ms": 1798276455600,
        "decided_at_ms": 1798275879100,
        "policy_version": "trigger-config-v5",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "credential": "approval_credential:apr-8f2c6e10b4d9:args_digest_bound:ttl_300s"
      },
      "manifest": {
        "manifest_id": "mf-3e8b7d12a5c4",
        "task_id": "task-2b8e4d61a9c7",
        "run_id": "run-1",
        "dept_id": "dept-it",
        "requester": "li.na",
        "created_at_ms": 1798275854200,
        "trigger_source": "trigger:trg-alert-p1@trigger-config-v5",
        "intent_summary": "处理 P1 告警 ALT-20261226-0064：核对并签收关联工单 INC-20261226-0384",
        "active_skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
        "refs": [
          {
            "type": "skill_package",
            "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
            "version": "1.0.0",
            "digest": "sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
            "source": "touchpoint_skill",
            "reason": "trigger target_skill",
            "signature_status": "verified"
          }
        ],
        "tool_schema_digests": {
          "alerting.list_alerts": "sha256:681ce79c071a37d691408a1431136b6876b82f4dedeb19d4d609cb4cdce07016",
          "alerting.get_alert": "sha256:32ee53a2e0bdec9d454a5334d3063516073c5ff3f7001becfbe2be312c367d3e",
          "alerting.get_ticket": "sha256:4e1b21cd28875fe3f8d71ec358d1afc9b8cc3b4906f8af075d4501b859f1c8cb",
          "alerting.ack_ticket": "sha256:249a2999c5c636faacc84d840631e627bec3d332d72d8c1380b64ff87f3d8de8",
          "alerting.reopen_ticket": "sha256:e4bb84677f88f9d59007b06870450e99c0235b81a1c3e461aef4286980def129",
          "alerting.close_ticket": "sha256:6c3ee6fb16e59f709ce63b8d484ca5991f58520b06730470799f331c1e11a920"
        },
        "model_profile": "anspire:deepseek-v4.1-flash",
        "model_tier": "default",
        "policy_decision": "allowed",
        "policy_version": "trigger-config-v5",
        "approval_tickets": [],
        "budget": {
          "max_tool_calls": 8,
          "max_wall_time_ms": 60000,
          "max_tokens": 16384,
          "max_cost_usd": 1,
          "max_wakeups": 60
        },
        "step_ids": [
          "step-01",
          "step-02",
          "step-03"
        ],
        "context": {
          "cache_key": "sha256:e37b57e648012a09212b5cd6f5d63b3626461a3150c67afee745f47759c769ba",
          "generated_at": 1798275854200,
          "situation_ref": "sha256:3d08c8712be80b9ba4e729069fde9130fd478999fe8a3ea055eb2b3b0eb432da",
          "memory_refs": [
            "mem-3f2a7c18e5d9",
            "mem-b5e17c0a9d42"
          ],
          "evidence": [
            {
              "type": "situation",
              "ref": "revision:182",
              "digest": "sha256:0e77c757bc167742751a9eabc41416ef97d9133f86877a451fe0459165cb1e5c"
            },
            {
              "type": "memory",
              "ref": "mem-3f2a7c18e5d9",
              "digest": "sha256:da0f558cccd67261b9654476989588b62fcf3701578f967b222421087c79307d"
            }
          ]
        },
        "manifest_hash": "sha256:bcaf53a2c4841918c6309f56431ceccc741b0d0f82ba661e0f1791bc6a715e96"
      },
      "timeline": {
        "stages": [
          {
            "key": "event",
            "index": "01",
            "title": "事件",
            "state": "done",
            "time_ms": 1798275851430,
            "duration": "L0 入库 +11ms",
            "summary": "告警事件入库；去重与游标正常",
            "fields": [
              [
                "event_id",
                "evt-1f6c8a32"
              ],
              [
                "source / cursor",
                "alerting / 4698"
              ],
              [
                "event_type",
                "alert.raised"
              ],
              [
                "priority / sensitivity",
                "HIGH / S1"
              ],
              [
                "dedup_key",
                "sha256:9139b55a9d20f9c25f6a59426723da6bdd022ce1500a2a958b472903c1bfc21c"
              ],
              [
                "trace_id",
                "8418ab26378ba307f9d3bc87e24319ca"
              ]
            ],
            "checks": [
              [
                "L0 去重",
                "通过"
              ],
              [
                "events 日志",
                "seq 1732"
              ],
              [
                "acked_cursor",
                "4698"
              ],
              [
                "签名 / 通道",
                "tp-alerting-prod-01 active"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000006",
                "seq": 6,
                "event_type": "event",
                "decision": "ingested",
                "record_hash": "sha256:83ce0386ac4fb3a93ee0f4d49522573b46160fd31812baaeaf3a70f39cc06d13",
                "timestamp_ms": 1798275851430,
                "stage": "event",
                "label": "事件入库"
              }
            ],
            "note": "事件层不是失败原因。"
          },
          {
            "key": "funnel",
            "index": "02",
            "title": "漏斗",
            "state": "done",
            "time_ms": 1798275852010,
            "duration": "480ms",
            "summary": "L1 命中，触发 trg-alert-p1；策略与配额均正常",
            "fields": [
              [
                "rule",
                "r-alert-p1 · severity ≤ 2"
              ],
              [
                "trigger_id",
                "trg-alert-p1"
              ],
              [
                "policy_version",
                "trigger-config-v5"
              ],
              [
                "wakeup_quota",
                "30/min · 已用 9"
              ],
              [
                "local_prefilter",
                "true"
              ],
              [
                "阻断检查",
                "无阻断"
              ]
            ],
            "checks": [
              [
                "l1_entered",
                "1284"
              ],
              [
                "l1_passed",
                "326"
              ],
              [
                "triggered",
                "41"
              ],
              [
                "wakeup_quota_exceeded",
                "3"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000007",
                "seq": 7,
                "event_type": "intent",
                "decision": "task_created",
                "record_hash": "sha256:981bca0a09eb03dc0c42cfd6b09edab09d417d4a6b0564e999e205c075cd9993",
                "timestamp_ms": 1798275852010,
                "stage": "funnel",
                "label": "任务创建"
              }
            ],
            "note": "漏斗层未丢弃该事件。"
          },
          {
            "key": "task",
            "index": "03",
            "title": "任务",
            "state": "done",
            "time_ms": 1798275854200,
            "duration": "2.3s",
            "summary": "计划三步：读告警 → 读工单（当时 open）→ 签收工单",
            "fields": [
              [
                "task_id",
                "task-2b8e4d61a9c7"
              ],
              [
                "workflow_id",
                "task-2b8e4d61a9c7"
              ],
              [
                "status",
                "failed"
              ],
              [
                "skill_ref",
                "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d"
              ],
              [
                "model_profile",
                "anspire:deepseek-v4.1-flash / default"
              ],
              [
                "manifest",
                "mf-3e8b7d12a5c4 · sha256:bcaf53a2c4841918c6309f56431ceccc741b0d0f82ba661e0f1791bc6a715e96"
              ]
            ],
            "checks": [
              [
                "skill 签名",
                "verified"
              ],
              [
                "包摘要",
                "match"
              ],
              [
                "工具归属",
                "绑定清单内"
              ],
              [
                "模型返回",
                "有效计划"
              ]
            ],
            "steps": [
              {
                "step_id": "step-01",
                "index": 1,
                "tool_name": "alerting.get_alert",
                "params": {
                  "alert_id": "ALT-20261226-0064"
                },
                "plan_reason": "确认告警状态与关联工单",
                "expected_impact": "只读，无副作用",
                "touchpoint_id": "tp-alerting-prod-01",
                "side_effect": "READ_ONLY",
                "args_digest": "sha256:276bf8f80739375d1228d3f300b9855164c48133ab6afcf631d3bff8daf41345",
                "idempotency_key": "sha256:35501bd7e2eaf3159e8723d8413cc1f577e246779e38dc24da45cfa5e086591d",
                "status": "succeeded",
                "receipt_id": "rcpt-c1d5a92e7f03",
                "decision": "allowed",
                "outcome": "succeeded",
                "reason": "",
                "attempts": 1,
                "idempotent_replay": false,
                "started_at_ms": 1798275854500,
                "finished_at_ms": 1798275854720
              },
              {
                "step_id": "step-02",
                "index": 2,
                "tool_name": "alerting.get_ticket",
                "params": {
                  "ticket_id": "INC-20261226-0384"
                },
                "plan_reason": "确认工单处于 open 且可签收",
                "expected_impact": "只读，无副作用",
                "touchpoint_id": "tp-alerting-prod-01",
                "side_effect": "READ_ONLY",
                "args_digest": "sha256:48fd62e11fbf1c010ee01f26bde8d2bc18540e53a056b39cceb81a7a02751104",
                "idempotency_key": "sha256:40c890c6383188b4775b1b2ff2742cfa754827c63218ae43ebf9ea56947836d7",
                "status": "succeeded",
                "receipt_id": "rcpt-c2e6b81f4a95",
                "decision": "allowed",
                "outcome": "succeeded",
                "reason": "",
                "attempts": 1,
                "idempotent_replay": true,
                "started_at_ms": 1798275854800,
                "finished_at_ms": 1798275855100
              },
              {
                "step_id": "step-03",
                "index": 3,
                "tool_name": "alerting.ack_ticket",
                "params": {
                  "ticket_id": "INC-20261226-0384",
                  "actor": "li.na",
                  "note": "已确认 P1 告警，准备签收"
                },
                "plan_reason": "签收工单以表明已接手处理",
                "expected_impact": "工单进入 acknowledged；可逆，声明补偿工具 alerting.reopen_ticket",
                "touchpoint_id": "tp-alerting-prod-01",
                "side_effect": "REVERSIBLE_WRITE",
                "args_digest": "sha256:c400be3b28e9cf7b49ba929775aa4cb7c96f21186516c14574701013f0fd50ff",
                "idempotency_key": "sha256:0c6264542b735861dd86e727b754b0e713b68481a0f7acf89e1fefe3bd33692e",
                "status": "failed",
                "approval_id": "apr-8f2c6e10b4d9",
                "receipt_id": "rcpt-3e7b0d61c9a4",
                "decision": "allowed",
                "outcome": "failed",
                "reason": "tool_error: ticket_not_open",
                "attempts": 1,
                "idempotent_replay": false,
                "started_at_ms": 1798275880020,
                "finished_at_ms": 1798275881315
              }
            ],
            "anchors": [
              {
                "audit_id": "aud-000007",
                "seq": 7,
                "event_type": "intent",
                "decision": "task_created",
                "record_hash": "sha256:981bca0a09eb03dc0c42cfd6b09edab09d417d4a6b0564e999e205c075cd9993",
                "timestamp_ms": 1798275852010,
                "stage": "task",
                "label": "任务创建"
              },
              {
                "audit_id": "aud-000008",
                "seq": 8,
                "event_type": "assembly",
                "decision": "assembled",
                "record_hash": "sha256:068c8545c3385791733d0ac16cf3dca067e495bf83d7edaf9be5ccbb77f76f9c",
                "timestamp_ms": 1798275854200,
                "stage": "task",
                "label": "Manifest 装配"
              }
            ],
            "note": "模型规划与 skill 校验均未失败。"
          },
          {
            "key": "approval",
            "index": "04",
            "title": "审批",
            "state": "done",
            "time_ms": 1798275855600,
            "duration": "23.5s",
            "summary": "可逆写 1 人审批：chen.wei 批准；args_digest 绑定一致",
            "fields": [
              [
                "approval_id",
                "apr-8f2c6e10b4d9"
              ],
              [
                "tool_name",
                "alerting.ack_ticket"
              ],
              [
                "risk / side_effect",
                "可逆写 / REVERSIBLE_WRITE"
              ],
              [
                "required_approvals",
                "1 · 非请求人"
              ],
              [
                "approvers",
                "chen.wei（1/1）"
              ],
              [
                "decided_at",
                "2026-12-26 17:04:39"
              ]
            ],
            "checks": [
              [
                "args_digest 绑定",
                "match"
              ],
              [
                "ReloadSkill",
                "digest match"
              ],
              [
                "审批凭证",
                "已签发"
              ],
              [
                "审批票据",
                "已绑定"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000009",
                "seq": 9,
                "event_type": "approval",
                "decision": "requested",
                "record_hash": "sha256:0dd3c489a44ba522d447879f403fbcca46c3941f30f161b2396f1fdff547bcb9",
                "timestamp_ms": 1798275855600,
                "stage": "approval",
                "label": "审批请求"
              },
              {
                "audit_id": "aud-000010",
                "seq": 10,
                "event_type": "approval",
                "decision": "approved",
                "record_hash": "sha256:4abd6e6c3ea322a628385b21f685534da2a32147e9227c0e1bbbe1ee46dc8441",
                "timestamp_ms": 1798275879100,
                "stage": "approval",
                "label": "批准 1/1"
              }
            ],
            "note": "审批不是失败原因。"
          },
          {
            "key": "command",
            "index": "05",
            "title": "命令",
            "state": "done",
            "time_ms": 1798275880020,
            "duration": "ack 90ms",
            "summary": "命令下发并 ack；PEP 复核通过后调用 MCP tools/call",
            "fields": [
              [
                "command_id",
                "cmd-4a9e1c72d0f8"
              ],
              [
                "action",
                "execute"
              ],
              [
                "tool_name",
                "alerting.ack_ticket"
              ],
              [
                "target",
                "tp-alerting-prod-01"
              ],
              [
                "idempotency_key",
                "sha256:0c6264542b735861dd86e727b754b0e713b68481a0f7acf89e1fefe3bd33692e"
              ],
              [
                "requested_token jti",
                "jti-proto-31c3690e"
              ]
            ],
            "checks": [
              [
                "AuthorizeCommand",
                "allowed"
              ],
              [
                "PEP 复核",
                "allowed"
              ],
              [
                "Ack",
                "17:04:40.110"
              ],
              [
                "审批凭证",
                "校验通过"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000011",
                "seq": 11,
                "event_type": "command",
                "decision": "dispatched",
                "record_hash": "sha256:cf4731e101f92196030a84f3a9cb58774f86ef5c87872a2c99880894817b476e",
                "timestamp_ms": 1798275880020,
                "stage": "command",
                "label": "命令下发"
              }
            ],
            "note": "命令本身合法；失败来自工具执行返回。"
          },
          {
            "key": "receipt",
            "index": "06",
            "title": "回执",
            "state": "failed",
            "time_ms": 1798275881315,
            "duration": "1.3s",
            "summary": "回执验签通过，decision=allowed，outcome=failed，reason=tool_error: ticket_not_open",
            "fields": [
              [
                "receipt_id",
                "rcpt-3e7b0d61c9a4"
              ],
              [
                "kind / decision",
                "command / allowed"
              ],
              [
                "outcome",
                "failed"
              ],
              [
                "reason",
                "tool_error: ticket_not_open"
              ],
              [
                "result_digest",
                "sha256:86c8cc7ff0ad7bf3aaa333ac61f81c82fb6d11da600488a1df6c25c719185b69"
              ],
              [
                "side_effect / idempotent_replay",
                "false / false"
              ]
            ],
            "checks": [
              [
                "验签",
                "通过 · verified"
              ],
              [
                "任务/步骤/命令绑定",
                "match"
              ],
              [
                "args_digest",
                "match"
              ],
              [
                "重放命中",
                "false"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000012",
                "seq": 12,
                "event_type": "receipt",
                "decision": "allowed",
                "record_hash": "sha256:605a3faaa2319694b44a2200b06baec9ee9a094e4378409b29606ae1f89850ab",
                "timestamp_ms": 1798275881315,
                "stage": "receipt",
                "label": "回执 allowed / outcome=failed"
              }
            ],
            "note": "失败回执本身是签名证据：工具明确拒绝，未产生副作用。"
          },
          {
            "key": "reconcile",
            "index": "07",
            "title": "对账",
            "state": "idle",
            "time_ms": 0,
            "duration": "未触发 · 终态 failed",
            "summary": "回执明确 failed，无需对账；任务 failed，不自动重试写操作",
            "fields": [
              [
                "task reason",
                "step_failed: step-03: tool_error: ticket_not_open"
              ],
              [
                "reconciled",
                "false"
              ],
              [
                "unknown_reconciliation",
                "false"
              ],
              [
                "unknown 队列",
                "未产生"
              ],
              [
                "补偿",
                "不触发 · 无副作用"
              ],
              [
                "终态时间",
                "2026-12-26 17:04:41"
              ]
            ],
            "checks": [
              [
                "失败归因",
                "执行期状态漂移"
              ],
              [
                "命令重试",
                "不重试"
              ],
              [
                "人工动作",
                "新建任务（新幂等键）"
              ],
              [
                "情景记忆",
                "episodic_recorded"
              ]
            ],
            "anchors": [
              {
                "audit_id": "aud-000013",
                "seq": 13,
                "event_type": "admin",
                "decision": "task_terminal",
                "record_hash": "sha256:10065a71155674dba9d0cd45745e7f1fa2d8869fddf82bb6e8e1a683a779bc0a",
                "timestamp_ms": 1798275881460,
                "stage": "task",
                "label": "任务终态 failed"
              },
              {
                "audit_id": "aud-000014",
                "seq": 14,
                "event_type": "memory",
                "decision": "episodic_recorded",
                "record_hash": "sha256:002b84c78df2c8889966ea920bd34a7c1fcb71e11c04c21c3b875489b007e292",
                "timestamp_ms": 1798275881480,
                "stage": "memory",
                "label": "情景记忆写入"
              }
            ],
            "note": "旁证：工单 INC-20261226-0384 在 17:04:15 读取为 open，17:04:36 被外部操作置为 acknowledged；17:04:41 ack_ticket 被工具拒绝。"
          }
        ]
      },
      "brief": {
        "headline": "复核一个失败任务：工具拒绝签收，无副作用",
        "why_me": "你具备 security_oncall 角色，可读取全量审计与 S3 证据；该任务已 failed，需要给出复核结论并决定是否新建任务。",
        "why_me_chips": [
          "角色 security_oncall",
          "审计全量可读",
          "S3 敏感度",
          "失败复核"
        ],
        "what": "复核失败归因并记录结论。已确认直接原因是 alerting.ack_ticket 返回 tool_error: ticket_not_open，回执签名有效、无副作用；不得直接重试原写操作，如需继续应新建任务并使用新幂等键。",
        "what_actions": [
          "记录复核结论",
          "新建任务（新幂等键）",
          "升级为安全事件"
        ],
        "impact": {
          "side_effect": "REVERSIBLE_WRITE",
          "irreversibility": "未产生副作用",
          "rollback": "无需补偿",
          "scope": "工单 INC-20261226-0384 仍为 acknowledged；本任务以 failed 终止，未产生任何工单写入。",
          "blast": [
            "0 次实际写入",
            "1 条 failed 任务记录",
            "1 条情景记忆摘要"
          ],
          "note": "旁证：工单在 17:04:15 读取为 open，17:04:36 被外部操作置为 acknowledged。"
        },
        "evidence": [
          [
            "Manifest",
            "mf-3e8b7d12a5c4",
            "sha256:bcaf53a2c4841918c6309f56431ceccc741b0d0f82ba661e0f1791bc6a715e96",
            "ok"
          ],
          [
            "审批",
            "apr-8f2c6e10b4d9",
            "sha256:c400be3b28e9cf7b49ba929775aa4cb7c96f21186516c14574701013f0fd50ff",
            "approved 1/1"
          ],
          [
            "失败回执",
            "rcpt-3e7b0d61c9a4",
            "sha256:86c8cc7ff0ad7bf3aaa333ac61f81c82fb6d11da600488a1df6c25c719185b69",
            "verified · tool_error"
          ],
          [
            "命令绑定",
            "cmd-4a9e1c72d0f8",
            "sha256:0c6264542b735861dd86e727b754b0e713b68481a0f7acf89e1fefe3bd33692e",
            "allowed · acked"
          ],
          [
            "终态审计",
            "aud-000013",
            "sha256:10065a71155674dba9d0cd45745e7f1fa2d8869fddf82bb6e8e1a683a779bc0a",
            "task_terminal · failed"
          ]
        ],
        "if_not": {
          "headline": "无自动重试，失败保持终态",
          "lines": [
            "任务不会自动重试写操作；failed 状态保持，reconciled=false，未进入 unknown 队列。",
            "若不复核，待我处理队列持续保留该失败项，后续无法区分状态漂移与真实故障。",
            "如误用原幂等键重放，触点仍会返回同一失败终态；继续处置必须新建任务。"
          ]
        },
        "action_note": "复核是审计闭环，不改变原任务终态，也不自动重试写入。"
      }
    }
  },
  "unknownHistory": {
    "task_id": "task-1f9e8d7c6b5a",
    "run_id": "run-1",
    "step_id": "step-03",
    "tool_name": "alerting.ack_ticket",
    "touchpoint_id": "tp-alerting-prod-01",
    "idempotency_key": "sha256:8d3711a61d25dbc89d4fededb1c3f678f01eb53ec39ba135b8f453b534b6c959",
    "args_digest": "sha256:4fc903801348b37112b5c0b5cebfa777c299aa78746886e04c20b92b02c72cb9",
    "reason": "reconcile_in_progress_timeout: status=in_progress",
    "trace_id": "93e5564aaa9e8cb98852f3d1d8b9599b",
    "created_at_ms": 1798275520000,
    "status": "resolved_executed",
    "resolution": "executed",
    "resolved_by": "gao.lei",
    "resolved_at_ms": 1798275544200
  },
  "receipts": [
    {
      "receipt_id": "rcpt-3e7b0d61c9a4",
      "command_id": "cmd-4a9e1c72d0f8",
      "task_id": "task-2b8e4d61a9c7",
      "run_id": "run-1",
      "step_id": "step-03",
      "idempotency_key": "sha256:0c6264542b735861dd86e727b754b0e713b68481a0f7acf89e1fefe3bd33692e",
      "tool_name": "alerting.ack_ticket",
      "kind": "command",
      "decision": "allowed",
      "outcome": "failed",
      "args_digest": "sha256:c400be3b28e9cf7b49ba929775aa4cb7c96f21186516c14574701013f0fd50ff",
      "result_digest": "sha256:86c8cc7ff0ad7bf3aaa333ac61f81c82fb6d11da600488a1df6c25c719185b69",
      "side_effect": false,
      "side_effect_desc": "tool_error: ticket_not_open",
      "reconcile_status": "",
      "idempotent_replay": false,
      "idempotency_hit": false,
      "signature_valid": true,
      "signature_status": "verified",
      "touchpoint_id": "tp-alerting-prod-01",
      "policy_version": "trigger-config-v5",
      "started_at_ms": 1798275880100,
      "finished_at_ms": 1798275881315,
      "reason": "tool_error: ticket_not_open",
      "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
      "result_json": {
        "error": "ticket_not_open",
        "ticket_id": "INC-20261226-0384",
        "current_status": "acknowledged"
      }
    },
    {
      "receipt_id": "rcpt-6a1d9f30b8c2",
      "command_id": "cmd-9d3f0a7251c8",
      "task_id": "task-c4d92e7a1f35",
      "run_id": "run-1",
      "step_id": "step-03",
      "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
      "tool_name": "alerting.ack_ticket",
      "kind": "reconcile",
      "decision": "allowed",
      "outcome": "unknown",
      "args_digest": "sha256:6d0dcef3ea3f4e374a8b7a7a21484cb07f6762d48ea2cf11a0a717cceada9f80",
      "result_digest": "sha256:2d2a234f9ee882c7b239620f76cd9407396fa2b60e06d4fbb7d84fe36096b671",
      "side_effect": false,
      "side_effect_desc": "reconcile in_progress",
      "reconcile_status": "in_progress",
      "idempotent_replay": false,
      "idempotency_hit": false,
      "signature_valid": true,
      "signature_status": "verified",
      "touchpoint_id": "tp-alerting-prod-01",
      "policy_version": "trigger-config-v5",
      "started_at_ms": 1798276922800,
      "finished_at_ms": 1798276923000,
      "reason": "in_progress",
      "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
      "result_json": {
        "in_progress": true,
        "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315"
      }
    },
    {
      "receipt_id": "rcpt-c2e6b81f4a95",
      "command_id": "cmd-c2f0b41a6d79",
      "task_id": "task-2b8e4d61a9c7",
      "run_id": "run-1",
      "step_id": "step-02",
      "idempotency_key": "sha256:40c890c6383188b4775b1b2ff2742cfa754827c63218ae43ebf9ea56947836d7",
      "tool_name": "alerting.get_ticket",
      "kind": "command",
      "decision": "allowed",
      "outcome": "succeeded",
      "args_digest": "sha256:48fd62e11fbf1c010ee01f26bde8d2bc18540e53a056b39cceb81a7a02751104",
      "result_digest": "sha256:979f56e483d9c98de9f8dedf0a779ebb00f411a1e6363e62cd74f4a047423ce6",
      "side_effect": false,
      "side_effect_desc": "read only",
      "reconcile_status": "",
      "idempotent_replay": false,
      "idempotency_hit": true,
      "signature_valid": true,
      "signature_status": "verified",
      "touchpoint_id": "tp-alerting-prod-01",
      "policy_version": "trigger-config-v5",
      "started_at_ms": 1798275854900,
      "finished_at_ms": 1798275855100,
      "reason": "",
      "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
      "result_json": {
        "ticket_id": "INC-20261226-0384",
        "status": "open"
      }
    },
    {
      "receipt_id": "rcpt-a2b8e6d01c47",
      "command_id": "cmd-a2e7d41c9b03",
      "task_id": "task-7f3a91c2e4b0",
      "run_id": "run-1",
      "step_id": "step-02",
      "idempotency_key": "sha256:9aeb8089cbb49b7c3dcee08e3a4ce9b9e9ab3147a3c37a84198604b5f8850c78",
      "tool_name": "alerting.get_ticket",
      "kind": "command",
      "decision": "allowed",
      "outcome": "succeeded",
      "args_digest": "sha256:8b10672a74a907117d7a5aa6637d96b688705e4249d2d2c4215cc72a5bf1641a",
      "result_digest": "sha256:2509d83f8b0219b6f5ce3af2e32e93d0eba4d297d9bf7f4c03ffa16d95a1374e",
      "side_effect": false,
      "side_effect_desc": "read only",
      "reconcile_status": "",
      "idempotent_replay": false,
      "idempotency_hit": false,
      "signature_valid": true,
      "signature_status": "verified",
      "touchpoint_id": "tp-alerting-prod-01",
      "policy_version": "trigger-config-v5",
      "started_at_ms": 1798276657180,
      "finished_at_ms": 1798276657420,
      "reason": "",
      "trace_id": "1cc98a4980435c4abdbf0dfe48eaca48",
      "result_json": {
        "ticket_id": "INC-20261226-0417",
        "status": "acknowledged",
        "change_id": "CHG-20261226-0094"
      }
    },
    {
      "receipt_id": "rcpt-a1f4c9d27b60",
      "command_id": "cmd-a1c3f80e7d25",
      "task_id": "task-7f3a91c2e4b0",
      "run_id": "run-1",
      "step_id": "step-01",
      "idempotency_key": "sha256:9e86a5ae543751c3b67b7e198aa838add60fe921e6f4b5c814435bf6ceb040a5",
      "tool_name": "alerting.get_alert",
      "kind": "command",
      "decision": "allowed",
      "outcome": "succeeded",
      "args_digest": "sha256:7bc7aa7d9e226c1aa3c75ec92026312811c960d94286c4998d559608f785e446",
      "result_digest": "sha256:c75d1448ce8581390b0a0b39f925235702d204ffad0377378728eae3b614d6b6",
      "side_effect": false,
      "side_effect_desc": "read only",
      "reconcile_status": "",
      "idempotent_replay": false,
      "idempotency_hit": false,
      "signature_valid": true,
      "signature_status": "verified",
      "touchpoint_id": "tp-alerting-prod-01",
      "policy_version": "trigger-config-v5",
      "started_at_ms": 1798276656250,
      "finished_at_ms": 1798276656470,
      "reason": "",
      "trace_id": "1cc98a4980435c4abdbf0dfe48eaca48",
      "result_json": {
        "alert_id": "ALT-20261226-0081",
        "status": "firing",
        "severity": 1,
        "ticket_id": "INC-20261226-0417"
      }
    }
  ],
  "audit": {
    "records": [
      {
        "audit_id": "aud-000001",
        "seq": 1,
        "timestamp_ms": 1798273210000,
        "principal": {
          "agent_id": "star-core"
        },
        "event_type": "situation",
        "decision": "reconciled",
        "trace_id": "48d3dd1a38fe2b3808bf1a402016f5c3",
        "detail": "source=cmdb systems=2 entities=5 anomaly_count=3 drift_fixed=0 stale_marked=0",
        "prev_hash": "genesis",
        "record_hash": "sha256:681b97230af79bf6c0d2940526a00ef99280470458a6bef0b8128ef89d4b3669"
      },
      {
        "audit_id": "aud-000002",
        "seq": 2,
        "timestamp_ms": 1798274520000,
        "dept_id": "dept-it",
        "requester_id": "gao.lei",
        "principal": {
          "user_id": "gao.lei",
          "client_id": "web-console",
          "agent_id": "northbound"
        },
        "jti": "jti-proto-0d70fc4b",
        "act_chain": [
          "gao.lei",
          "agentos-core"
        ],
        "event_type": "admin",
        "asset_refs": [
          "policy:trg-alert-p1@v5"
        ],
        "policy_id_version": "trigger-config-v5",
        "decision": "policy_update",
        "trace_id": "c1e93a9fba101a8b2ca0ccc21e790599",
        "detail": "trigger_id=trg-alert-p1 eval_report_id=eval-report:minimal-v1@1.0.0#ef84678eeef5267e eval_cases=11 eval_passed=11 eval_failed=0 gate_reason=allowed",
        "prev_hash": "sha256:681b97230af79bf6c0d2940526a00ef99280470458a6bef0b8128ef89d4b3669",
        "record_hash": "sha256:6bbce2c692049918fa79874856b1619a8416830393daf5e6622f42eadec69297"
      },
      {
        "audit_id": "aud-000003",
        "seq": 3,
        "timestamp_ms": 1798275532100,
        "dept_id": "dept-it",
        "requester_id": "wang.yu",
        "principal": {
          "user_id": "wang.yu",
          "agent_id": "star-core"
        },
        "task_id": "task-1f9e8d7c6b5a",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "reconcile",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "in_progress_wait",
        "idempotency_key": "sha256:8d3711a61d25dbc89d4fededb1c3f678f01eb53ec39ba135b8f453b534b6c959",
        "args_digest": "sha256:4fc903801348b37112b5c0b5cebfa777c299aa78746886e04c20b92b02c72cb9",
        "receipt_id": "rcpt-58a1c0d2e4f6",
        "trace_id": "93e5564aaa9e8cb98852f3d1d8b9599b",
        "detail": "reconcile_status=in_progress",
        "prev_hash": "sha256:6bbce2c692049918fa79874856b1619a8416830393daf5e6622f42eadec69297",
        "record_hash": "sha256:600c943dcb6b6e045bf42bac9265707de3c98e8da90634649aa03d76461b0d15"
      },
      {
        "audit_id": "aud-000004",
        "seq": 4,
        "timestamp_ms": 1798275544200,
        "dept_id": "dept-it",
        "requester_id": "gao.lei",
        "principal": {
          "user_id": "gao.lei",
          "client_id": "web-console",
          "agent_id": "northbound"
        },
        "jti": "jti-proto-8a307559",
        "act_chain": [
          "gao.lei",
          "agentos-core"
        ],
        "task_id": "task-1f9e8d7c6b5a",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "reconcile",
        "touchpoint_id": "tp-alerting-prod-01",
        "decision": "resolved_executed",
        "idempotency_key": "sha256:8d3711a61d25dbc89d4fededb1c3f678f01eb53ec39ba135b8f453b534b6c959",
        "args_digest": "sha256:4fc903801348b37112b5c0b5cebfa777c299aa78746886e04c20b92b02c72cb9",
        "trace_id": "93e5564aaa9e8cb98852f3d1d8b9599b",
        "detail": "resolution=executed reason=verified acknowledged in ticket console",
        "prev_hash": "sha256:600c943dcb6b6e045bf42bac9265707de3c98e8da90634649aa03d76461b0d15",
        "record_hash": "sha256:da7b86f7268a317714e9aeefd79ba6c2dc694b292b4c75a51cfebb8b58742e75"
      },
      {
        "audit_id": "aud-000005",
        "seq": 5,
        "timestamp_ms": 1798275544260,
        "dept_id": "dept-it",
        "requester_id": "wang.yu",
        "principal": {
          "agent_id": "star-core"
        },
        "task_id": "task-1f9e8d7c6b5a",
        "event_type": "memory",
        "decision": "episodic_recorded",
        "trace_id": "93e5564aaa9e8cb98852f3d1d8b9599b",
        "detail": "task task-1f9e8d7c6b5a status=failed steps=3 receipts=3 approvals=1 dept=dept-it skill=tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
        "prev_hash": "sha256:da7b86f7268a317714e9aeefd79ba6c2dc694b292b4c75a51cfebb8b58742e75",
        "record_hash": "sha256:d9d93a63dd6aa6a484f8c935e8633f60210a6dbac2d932760fa15924f097cee8"
      },
      {
        "audit_id": "aud-000006",
        "seq": 6,
        "timestamp_ms": 1798275851430,
        "dept_id": "dept-it",
        "requester_id": "li.na",
        "principal": {
          "user_id": "li.na",
          "agent_id": "star-core"
        },
        "event_type": "event",
        "decision": "ingested",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "detail": "seq=1732 source=alerting cursor=4698 event_type=alert.raised priority=HIGH sensitivity=S1",
        "prev_hash": "sha256:d9d93a63dd6aa6a484f8c935e8633f60210a6dbac2d932760fa15924f097cee8",
        "record_hash": "sha256:83ce0386ac4fb3a93ee0f4d49522573b46160fd31812baaeaf3a70f39cc06d13"
      },
      {
        "audit_id": "aud-000007",
        "seq": 7,
        "timestamp_ms": 1798275852010,
        "dept_id": "dept-it",
        "requester_id": "li.na",
        "principal": {
          "user_id": "li.na",
          "agent_id": "star-core"
        },
        "task_id": "task-2b8e4d61a9c7",
        "run_id": "run-1",
        "event_type": "intent",
        "policy_id_version": "trigger-config-v5",
        "decision": "task_created",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "detail": "trigger=trg-alert-p1 skill=alert-triage event=evt-1f6c8a32 cursor=4698 policy_version=trigger-config-v5",
        "prev_hash": "sha256:83ce0386ac4fb3a93ee0f4d49522573b46160fd31812baaeaf3a70f39cc06d13",
        "record_hash": "sha256:981bca0a09eb03dc0c42cfd6b09edab09d417d4a6b0564e999e205c075cd9993"
      },
      {
        "audit_id": "aud-000008",
        "seq": 8,
        "timestamp_ms": 1798275854200,
        "dept_id": "dept-it",
        "requester_id": "li.na",
        "principal": {
          "user_id": "li.na",
          "agent_id": "star-core"
        },
        "task_id": "task-2b8e4d61a9c7",
        "run_id": "run-1",
        "event_type": "assembly",
        "asset_refs": [
          "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d"
        ],
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "assembled",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "detail": "manifest=mf-3e8b7d12a5c4 manifest_hash=sha256:bcaf53a2c4841918c6309f56431ceccc741b0d0f82ba661e0f1791bc6a715e96 skill=tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d steps=3 tokens=1810 cost_usd=0.000000 model_profile=anspire:deepseek-v4.1-flash provider_request_id=req_bef1d4df7725 context_cache_key=sha256:e37b57e648012a09212b5cd6f5d63b3626461a3150c67afee745f47759c769ba memory_refs=2",
        "token_usage": 1810,
        "prev_hash": "sha256:981bca0a09eb03dc0c42cfd6b09edab09d417d4a6b0564e999e205c075cd9993",
        "record_hash": "sha256:068c8545c3385791733d0ac16cf3dca067e495bf83d7edaf9be5ccbb77f76f9c"
      },
      {
        "audit_id": "aud-000009",
        "seq": 9,
        "timestamp_ms": 1798275855600,
        "dept_id": "dept-it",
        "requester_id": "li.na",
        "principal": {
          "user_id": "li.na",
          "agent_id": "star-core"
        },
        "task_id": "task-2b8e4d61a9c7",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "approval",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "requested",
        "idempotency_key": "sha256:0c6264542b735861dd86e727b754b0e713b68481a0f7acf89e1fefe3bd33692e",
        "args_digest": "sha256:c400be3b28e9cf7b49ba929775aa4cb7c96f21186516c14574701013f0fd50ff",
        "approval_ticket_id": "apr-8f2c6e10b4d9",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "detail": "tool=alerting.ack_ticket required_approvals=1 risk=reversible_write",
        "prev_hash": "sha256:068c8545c3385791733d0ac16cf3dca067e495bf83d7edaf9be5ccbb77f76f9c",
        "record_hash": "sha256:0dd3c489a44ba522d447879f403fbcca46c3941f30f161b2396f1fdff547bcb9"
      },
      {
        "audit_id": "aud-000010",
        "seq": 10,
        "timestamp_ms": 1798275879100,
        "dept_id": "dept-it",
        "requester_id": "li.na",
        "principal": {
          "user_id": "chen.wei",
          "client_id": "web-console",
          "agent_id": "northbound"
        },
        "jti": "jti-proto-e1fb8203",
        "act_chain": [
          "chen.wei",
          "agentos-core"
        ],
        "task_id": "task-2b8e4d61a9c7",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "approval",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "approved",
        "args_digest": "sha256:c400be3b28e9cf7b49ba929775aa4cb7c96f21186516c14574701013f0fd50ff",
        "approval_ticket_id": "apr-8f2c6e10b4d9",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "detail": "approver=chen.wei approvals=1/1 comment=核对工单与告警一致",
        "prev_hash": "sha256:0dd3c489a44ba522d447879f403fbcca46c3941f30f161b2396f1fdff547bcb9",
        "record_hash": "sha256:4abd6e6c3ea322a628385b21f685534da2a32147e9227c0e1bbbe1ee46dc8441"
      },
      {
        "audit_id": "aud-000011",
        "seq": 11,
        "timestamp_ms": 1798275880020,
        "dept_id": "dept-it",
        "requester_id": "li.na",
        "principal": {
          "user_id": "li.na",
          "agent_id": "star-core"
        },
        "jti": "jti-proto-31c3690e",
        "act_chain": [
          "li.na",
          "agentos-core"
        ],
        "task_id": "task-2b8e4d61a9c7",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "command",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "dispatched",
        "idempotency_key": "sha256:0c6264542b735861dd86e727b754b0e713b68481a0f7acf89e1fefe3bd33692e",
        "args_digest": "sha256:c400be3b28e9cf7b49ba929775aa4cb7c96f21186516c14574701013f0fd50ff",
        "approval_ticket_id": "apr-8f2c6e10b4d9",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "detail": "tool=alerting.ack_ticket action=execute command=cmd-4a9e1c72d0f8 attempt=1",
        "token_usage": 1810,
        "prev_hash": "sha256:4abd6e6c3ea322a628385b21f685534da2a32147e9227c0e1bbbe1ee46dc8441",
        "record_hash": "sha256:cf4731e101f92196030a84f3a9cb58774f86ef5c87872a2c99880894817b476e"
      },
      {
        "audit_id": "aud-000012",
        "seq": 12,
        "timestamp_ms": 1798275881315,
        "dept_id": "dept-it",
        "requester_id": "li.na",
        "principal": {
          "user_id": "li.na",
          "agent_id": "star-core"
        },
        "task_id": "task-2b8e4d61a9c7",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "receipt",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "allowed",
        "idempotency_key": "sha256:0c6264542b735861dd86e727b754b0e713b68481a0f7acf89e1fefe3bd33692e",
        "args_digest": "sha256:c400be3b28e9cf7b49ba929775aa4cb7c96f21186516c14574701013f0fd50ff",
        "result_digest": "sha256:86c8cc7ff0ad7bf3aaa333ac61f81c82fb6d11da600488a1df6c25c719185b69",
        "receipt_id": "rcpt-3e7b0d61c9a4",
        "approval_ticket_id": "apr-8f2c6e10b4d9",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "detail": "outcome=failed side_effect=false idempotent_replay=false reason=tool_error: ticket_not_open",
        "prev_hash": "sha256:cf4731e101f92196030a84f3a9cb58774f86ef5c87872a2c99880894817b476e",
        "record_hash": "sha256:605a3faaa2319694b44a2200b06baec9ee9a094e4378409b29606ae1f89850ab"
      },
      {
        "audit_id": "aud-000013",
        "seq": 13,
        "timestamp_ms": 1798275881460,
        "dept_id": "dept-it",
        "requester_id": "li.na",
        "principal": {
          "agent_id": "star-core"
        },
        "task_id": "task-2b8e4d61a9c7",
        "run_id": "run-1",
        "event_type": "admin",
        "policy_id_version": "trigger-config-v5",
        "decision": "task_terminal",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "detail": "status=failed reason=step_failed: step-03: tool_error: ticket_not_open",
        "token_usage": 1810,
        "prev_hash": "sha256:605a3faaa2319694b44a2200b06baec9ee9a094e4378409b29606ae1f89850ab",
        "record_hash": "sha256:10065a71155674dba9d0cd45745e7f1fa2d8869fddf82bb6e8e1a683a779bc0a"
      },
      {
        "audit_id": "aud-000014",
        "seq": 14,
        "timestamp_ms": 1798275881480,
        "dept_id": "dept-it",
        "requester_id": "li.na",
        "principal": {
          "agent_id": "star-core"
        },
        "task_id": "task-2b8e4d61a9c7",
        "event_type": "memory",
        "decision": "episodic_recorded",
        "trace_id": "8418ab26378ba307f9d3bc87e24319ca",
        "detail": "task task-2b8e4d61a9c7 status=failed steps=3 receipts=3 approvals=1 dept=dept-it skill=tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
        "prev_hash": "sha256:10065a71155674dba9d0cd45745e7f1fa2d8869fddf82bb6e8e1a683a779bc0a",
        "record_hash": "sha256:002b84c78df2c8889966ea920bd34a7c1fcb71e11c04c21c3b875489b007e292"
      },
      {
        "audit_id": "aud-000015",
        "seq": 15,
        "timestamp_ms": 1798276652180,
        "dept_id": "dept-it",
        "requester_id": "lin.xiao",
        "principal": {
          "user_id": "lin.xiao",
          "agent_id": "star-core"
        },
        "event_type": "event",
        "decision": "ingested",
        "trace_id": "1cc98a4980435c4abdbf0dfe48eaca48",
        "detail": "seq=1784 source=alerting cursor=4772 event_type=alert.raised priority=HIGH sensitivity=S1",
        "prev_hash": "sha256:002b84c78df2c8889966ea920bd34a7c1fcb71e11c04c21c3b875489b007e292",
        "record_hash": "sha256:20dba7b7f5b62c2de2d62f525d48683b14fb5b11a2ad5fd495d57148bb3dce6d"
      },
      {
        "audit_id": "aud-000016",
        "seq": 16,
        "timestamp_ms": 1798276652520,
        "dept_id": "dept-it",
        "requester_id": "lin.xiao",
        "principal": {
          "user_id": "lin.xiao",
          "agent_id": "star-core"
        },
        "task_id": "task-7f3a91c2e4b0",
        "run_id": "run-1",
        "event_type": "intent",
        "policy_id_version": "trigger-config-v5",
        "decision": "task_created",
        "trace_id": "1cc98a4980435c4abdbf0dfe48eaca48",
        "detail": "trigger=trg-alert-p1 skill=alert-triage event=evt-03a7c9d1 cursor=4772 policy_version=trigger-config-v5",
        "prev_hash": "sha256:20dba7b7f5b62c2de2d62f525d48683b14fb5b11a2ad5fd495d57148bb3dce6d",
        "record_hash": "sha256:ed7cdb2ee3160bb03c80452306961365b85ce6508a915d5de240ae8077288caa"
      },
      {
        "audit_id": "aud-000017",
        "seq": 17,
        "timestamp_ms": 1798276655820,
        "dept_id": "dept-it",
        "requester_id": "lin.xiao",
        "principal": {
          "user_id": "lin.xiao",
          "agent_id": "star-core"
        },
        "task_id": "task-7f3a91c2e4b0",
        "run_id": "run-1",
        "event_type": "assembly",
        "asset_refs": [
          "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d"
        ],
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "assembled",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "trace_id": "1cc98a4980435c4abdbf0dfe48eaca48",
        "detail": "manifest=mf-6d2a8c41e9b0 manifest_hash=sha256:305df15cc2a8c6edc67bef2f4003664fc31815f7d2cfafcb28322e87472c4a86 skill=tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d steps=3 tokens=1842 cost_usd=0.000000 model_profile=anspire:deepseek-v4.1-flash provider_request_id=req_530551799c2d context_cache_key=sha256:149d165b97890481b54ba92083feb2a5895b1823919a730224a3abece760b046 memory_refs=2",
        "token_usage": 1842,
        "prev_hash": "sha256:ed7cdb2ee3160bb03c80452306961365b85ce6508a915d5de240ae8077288caa",
        "record_hash": "sha256:d700a718c21fa9570404c8f5090f0278204aafa0673c2c4e893909dfcbd791b0"
      },
      {
        "audit_id": "aud-000018",
        "seq": 18,
        "timestamp_ms": 1798276658120,
        "dept_id": "dept-it",
        "requester_id": "lin.xiao",
        "principal": {
          "user_id": "lin.xiao",
          "agent_id": "star-core"
        },
        "task_id": "task-7f3a91c2e4b0",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "approval",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "requested",
        "idempotency_key": "sha256:a9702f8fef726749378d3f97c6ff4d73ba24dba6d2b9a0c8bd5a3b259a9fa056",
        "args_digest": "sha256:ed8aef71961bc759abd0fc6aa58b727daff6ff8be0b46e33f8e6d675a8d5426f",
        "approval_ticket_id": "apr-4c81d9a2e6f0",
        "trace_id": "1cc98a4980435c4abdbf0dfe48eaca48",
        "detail": "tool=alerting.close_ticket required_approvals=2 risk=irreversible_write",
        "prev_hash": "sha256:d700a718c21fa9570404c8f5090f0278204aafa0673c2c4e893909dfcbd791b0",
        "record_hash": "sha256:a244def33610719f6ccc37ee06460b90550e553b3c2456bb303a5e17c7c22989"
      },
      {
        "audit_id": "aud-000019",
        "seq": 19,
        "timestamp_ms": 1798276732400,
        "dept_id": "dept-it",
        "requester_id": "lin.xiao",
        "principal": {
          "user_id": "chen.wei",
          "client_id": "web-console",
          "agent_id": "northbound"
        },
        "jti": "jti-proto-7e430ab3",
        "act_chain": [
          "chen.wei",
          "agentos-core"
        ],
        "task_id": "task-7f3a91c2e4b0",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "approval",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "partial_approved",
        "args_digest": "sha256:ed8aef71961bc759abd0fc6aa58b727daff6ff8be0b46e33f8e6d675a8d5426f",
        "approval_ticket_id": "apr-4c81d9a2e6f0",
        "trace_id": "1cc98a4980435c4abdbf0dfe48eaca48",
        "detail": "approver=chen.wei approvals=1/2 comment=已核对变更单与工单范围",
        "prev_hash": "sha256:a244def33610719f6ccc37ee06460b90550e553b3c2456bb303a5e17c7c22989",
        "record_hash": "sha256:5dac7c90e449032471dc616096fdbcee28c4f7b812deefd7397fc531a4a7641d"
      },
      {
        "audit_id": "aud-000020",
        "seq": 20,
        "timestamp_ms": 1798276794220,
        "dept_id": "dept-it",
        "requester_id": "wang.yu",
        "principal": {
          "user_id": "wang.yu",
          "agent_id": "star-core"
        },
        "event_type": "event",
        "decision": "ingested",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "detail": "seq=1809 source=alerting cursor=4796 event_type=alert.raised priority=HIGH sensitivity=S1",
        "prev_hash": "sha256:5dac7c90e449032471dc616096fdbcee28c4f7b812deefd7397fc531a4a7641d",
        "record_hash": "sha256:91df5c3c0e5e56246436a9ede8aa1b8b09209c176a11e63f5265da1c58a60683"
      },
      {
        "audit_id": "aud-000021",
        "seq": 21,
        "timestamp_ms": 1798276794700,
        "dept_id": "dept-it",
        "requester_id": "wang.yu",
        "principal": {
          "user_id": "wang.yu",
          "agent_id": "star-core"
        },
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "event_type": "intent",
        "policy_id_version": "trigger-config-v5",
        "decision": "task_created",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "detail": "trigger=trg-alert-p1 skill=alert-triage event=evt-6b2e0f84 cursor=4796 policy_version=trigger-config-v5",
        "prev_hash": "sha256:91df5c3c0e5e56246436a9ede8aa1b8b09209c176a11e63f5265da1c58a60683",
        "record_hash": "sha256:3a1aed14925bcd1a6ce30767573da55ffb9c220e9ec9d468c2955b26485a1501"
      },
      {
        "audit_id": "aud-000022",
        "seq": 22,
        "timestamp_ms": 1798276795200,
        "dept_id": "dept-it",
        "requester_id": "wang.yu",
        "principal": {
          "user_id": "wang.yu",
          "agent_id": "star-core"
        },
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "event_type": "assembly",
        "asset_refs": [
          "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d"
        ],
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "assembled",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "detail": "manifest=mf-8b1d4e2a7c90 manifest_hash=sha256:7956f1e391bd1ed9c94f7e8b6cb02fe13de4bb0d59f526949094cc520c4b23a8 skill=tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d steps=3 tokens=1620 cost_usd=0.000000 model_profile=anspire:deepseek-v4.1-flash provider_request_id=req_55012040a921 context_cache_key=sha256:a8c00cd56e829e6b1bf437a24c13d41ef5b9abf4525ee60ccb441677e75b6632 memory_refs=2",
        "token_usage": 1620,
        "prev_hash": "sha256:3a1aed14925bcd1a6ce30767573da55ffb9c220e9ec9d468c2955b26485a1501",
        "record_hash": "sha256:1c5c78d6f360a2499a426c0f2220299f6e2b0cc25981f34256c4614f4eb94a99"
      },
      {
        "audit_id": "aud-000023",
        "seq": 23,
        "timestamp_ms": 1798276797050,
        "dept_id": "dept-it",
        "requester_id": "wang.yu",
        "principal": {
          "user_id": "wang.yu",
          "agent_id": "star-core"
        },
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "approval",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "requested",
        "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
        "args_digest": "sha256:6d0dcef3ea3f4e374a8b7a7a21484cb07f6762d48ea2cf11a0a717cceada9f80",
        "approval_ticket_id": "apr-5b7e0c2a91d4",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "detail": "tool=alerting.ack_ticket required_approvals=1 risk=reversible_write",
        "prev_hash": "sha256:1c5c78d6f360a2499a426c0f2220299f6e2b0cc25981f34256c4614f4eb94a99",
        "record_hash": "sha256:69f071c1555b5e34dc8fdf333243664e8fbe97bd348146b8ba2f76e485a1cee0"
      },
      {
        "audit_id": "aud-000024",
        "seq": 24,
        "timestamp_ms": 1798276826400,
        "dept_id": "dept-it",
        "requester_id": "wang.yu",
        "principal": {
          "user_id": "chen.wei",
          "client_id": "web-console",
          "agent_id": "northbound"
        },
        "jti": "jti-proto-ac6568ef",
        "act_chain": [
          "chen.wei",
          "agentos-core"
        ],
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "approval",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "approved",
        "args_digest": "sha256:6d0dcef3ea3f4e374a8b7a7a21484cb07f6762d48ea2cf11a0a717cceada9f80",
        "approval_ticket_id": "apr-5b7e0c2a91d4",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "detail": "approver=chen.wei approvals=1/1 comment=核对工单与告警一致",
        "prev_hash": "sha256:69f071c1555b5e34dc8fdf333243664e8fbe97bd348146b8ba2f76e485a1cee0",
        "record_hash": "sha256:c73224aa74d6b142bac68602492c162f5c1e9405a9d7f3c5a4117e86cf916cea"
      },
      {
        "audit_id": "aud-000025",
        "seq": 25,
        "timestamp_ms": 1798276860020,
        "dept_id": "dept-it",
        "requester_id": "wang.yu",
        "principal": {
          "user_id": "wang.yu",
          "agent_id": "star-core"
        },
        "jti": "jti-proto-48e118d4",
        "act_chain": [
          "wang.yu",
          "agentos-core"
        ],
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "command",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "dispatched",
        "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
        "args_digest": "sha256:6d0dcef3ea3f4e374a8b7a7a21484cb07f6762d48ea2cf11a0a717cceada9f80",
        "approval_ticket_id": "apr-5b7e0c2a91d4",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "detail": "tool=alerting.ack_ticket action=execute command=cmd-2f6c8a1b4d70 attempt=1",
        "token_usage": 1620,
        "prev_hash": "sha256:c73224aa74d6b142bac68602492c162f5c1e9405a9d7f3c5a4117e86cf916cea",
        "record_hash": "sha256:5d0113da96f8dc9c064c81f9d9d4b2014e26504b7e72c41138befe50882e213f"
      },
      {
        "audit_id": "aud-000026",
        "seq": 26,
        "timestamp_ms": 1798276922050,
        "dept_id": "dept-it",
        "requester_id": "wang.yu",
        "principal": {
          "user_id": "wang.yu",
          "agent_id": "star-core"
        },
        "jti": "jti-proto-e025d532",
        "act_chain": [
          "wang.yu",
          "agentos-core"
        ],
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "command",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "dispatched",
        "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
        "args_digest": "sha256:6d0dcef3ea3f4e374a8b7a7a21484cb07f6762d48ea2cf11a0a717cceada9f80",
        "model_profile": "anspire:deepseek-v4.1-flash",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "detail": "tool=alerting.ack_ticket action=reconcile command=cmd-9d3f0a7251c8 attempt=2",
        "token_usage": 1620,
        "prev_hash": "sha256:5d0113da96f8dc9c064c81f9d9d4b2014e26504b7e72c41138befe50882e213f",
        "record_hash": "sha256:3499934d57a9dcd15b512883e107030f1d68c3a4ff5d3ef27818230e6b3c9f31"
      },
      {
        "audit_id": "aud-000027",
        "seq": 27,
        "timestamp_ms": 1798276923000,
        "dept_id": "dept-it",
        "requester_id": "wang.yu",
        "principal": {
          "user_id": "wang.yu",
          "agent_id": "star-core"
        },
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "step_id": "step-03",
        "event_type": "reconcile",
        "touchpoint_id": "tp-alerting-prod-01",
        "policy_id_version": "trigger-config-v5",
        "decision": "in_progress_wait",
        "idempotency_key": "sha256:b370c6745865fcb2b278337a2388da4faafbf93becec4fa2c49d7ff84dea9315",
        "args_digest": "sha256:6d0dcef3ea3f4e374a8b7a7a21484cb07f6762d48ea2cf11a0a717cceada9f80",
        "receipt_id": "rcpt-6a1d9f30b8c2",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "detail": "reconcile_status=in_progress",
        "prev_hash": "sha256:3499934d57a9dcd15b512883e107030f1d68c3a4ff5d3ef27818230e6b3c9f31",
        "record_hash": "sha256:40a58582a658b73d6b3831d6ca313efa464dcb7d97c599488d4e79a2c17ea364"
      },
      {
        "audit_id": "aud-000028",
        "seq": 28,
        "timestamp_ms": 1798276926120,
        "dept_id": "dept-it",
        "requester_id": "shen.qi",
        "principal": {
          "user_id": "shen.qi",
          "client_id": "web-console",
          "agent_id": "northbound"
        },
        "jti": "jti-proto-9d73d2e4",
        "act_chain": [
          "shen.qi",
          "agentos-core"
        ],
        "task_id": "task-c4d92e7a1f35",
        "run_id": "run-1",
        "event_type": "takeover",
        "decision": "taken_over",
        "trace_id": "06ad7a30fdee9bbbde6d6f2cd8221e4f",
        "detail": "scope=task target=task-c4d92e7a1f35 reason=unknown reconcile manual check handoff_tasks=1 unclosed_steps=1 pending_approvals=0",
        "prev_hash": "sha256:40a58582a658b73d6b3831d6ca313efa464dcb7d97c599488d4e79a2c17ea364",
        "record_hash": "sha256:acab191e5b667e089c0b6cff1244eb021a3f0ba206dde878e80d5d4c300df7b1"
      }
    ],
    "chain": {
      "valid": true,
      "count": 28,
      "last_seq": 28,
      "last_hash": "sha256:acab191e5b667e089c0b6cff1244eb021a3f0ba206dde878e80d5d4c300df7b1",
      "broken_seq": 0,
      "cold_before_seq": 0
    }
  },
  "situation": {
    "generated_at": 1798276928000,
    "revision": 184,
    "counts": {
      "systems": 2,
      "entities": 6,
      "anomalies": 3,
      "edges": 5,
      "capabilities": 2,
      "open_anomalies": 3
    },
    "stale_count": 0,
    "systems": [
      {
        "system_id": "alerting",
        "name": "告警与工单",
        "dept_id": "dept-it",
        "owner": "IT 运维平台组",
        "access_levels": [
          "MCP",
          "HTTP"
        ],
        "touchpoint_id": "tp-alerting-prod-01",
        "capability_summary": "读 3 · 写 3 · 事件源 1",
        "health": "degraded",
        "exists": true,
        "anomaly_count": 2,
        "sensitivity": "S1",
        "source": "alerting",
        "updated_at": 1798276928000,
        "confidence": 0.98,
        "ttl_ms": 900000,
        "stale": false
      },
      {
        "system_id": "cmdb",
        "name": "配置管理",
        "dept_id": "dept-it",
        "owner": "IT 资产管理组",
        "access_levels": [
          "MCP",
          "HTTP"
        ],
        "touchpoint_id": "tp-cmdb-prod-01",
        "capability_summary": "读 2 · 写 0 · 事件源 1",
        "health": "ok",
        "exists": true,
        "anomaly_count": 0,
        "sensitivity": "S1",
        "source": "cmdb",
        "updated_at": 1798276920000,
        "confidence": 0.95,
        "ttl_ms": 900000,
        "stale": false
      }
    ],
    "entities": [
      {
        "entity_type": "alert",
        "entity_id": "ALT-20261226-0081",
        "system_id": "alerting",
        "label": "支付网关 5xx 升高",
        "state": {
          "status": "firing",
          "severity": 1,
          "ticket_id": "INC-20261226-0417"
        },
        "exists": true,
        "health": "degraded",
        "anomaly_count": 1,
        "sensitivity": "S1",
        "source": "alerting",
        "updated_at": 1798276801000
      },
      {
        "entity_type": "alert",
        "entity_id": "ALT-20261226-0079",
        "system_id": "alerting",
        "label": "支付网关 P99 延迟升高",
        "state": {
          "status": "firing",
          "severity": 1,
          "ticket_id": "INC-20261226-0402"
        },
        "exists": true,
        "health": "degraded",
        "anomaly_count": 1,
        "sensitivity": "S1",
        "source": "alerting",
        "updated_at": 1798276800000
      },
      {
        "entity_type": "ticket",
        "entity_id": "INC-20261226-0417",
        "system_id": "alerting",
        "label": "支付网关 5xx 告警工单",
        "state": {
          "status": "acknowledged",
          "change_id": "CHG-20261226-0094"
        },
        "exists": true,
        "health": "ok",
        "anomaly_count": 0,
        "sensitivity": "S1",
        "source": "alerting",
        "updated_at": 1798276522000
      },
      {
        "entity_type": "ticket",
        "entity_id": "INC-20261226-0402",
        "system_id": "alerting",
        "label": "支付网关延迟告警工单",
        "state": {
          "status": "open",
          "ack": "unknown"
        },
        "exists": true,
        "health": "degraded",
        "anomaly_count": 1,
        "sensitivity": "S1",
        "source": "alerting",
        "updated_at": 1798276920000
      },
      {
        "entity_type": "ticket",
        "entity_id": "INC-20261226-0384",
        "system_id": "alerting",
        "label": "支付网关误报告警工单",
        "state": {
          "status": "acknowledged",
          "last_actor": "external"
        },
        "exists": true,
        "health": "ok",
        "anomaly_count": 0,
        "sensitivity": "S1",
        "source": "alerting",
        "updated_at": 1798275876000
      },
      {
        "entity_type": "ci",
        "entity_id": "ci-pay-gw-03",
        "system_id": "cmdb",
        "label": "支付网关 03",
        "state": {
          "status": "in_change",
          "env": "prod"
        },
        "exists": true,
        "health": "ok",
        "anomaly_count": 0,
        "sensitivity": "S1",
        "source": "cmdb",
        "updated_at": 1798275480000
      }
    ],
    "anomalies": [
      {
        "anomaly_id": "anom-7c41e2",
        "entity_ref": "alerting:alert:ALT-20261226-0081",
        "severity": "high",
        "started_at": 1798276115000,
        "status": "open",
        "confidence": 0.96,
        "sensitivity": "S1",
        "source": "alerting",
        "updated_at": 1798276115000
      },
      {
        "anomaly_id": "anom-91b0d4",
        "entity_ref": "alerting:ticket:INC-20261226-0402",
        "severity": "medium",
        "started_at": 1798276920000,
        "status": "open",
        "confidence": 0.88,
        "sensitivity": "S1",
        "source": "alerting",
        "updated_at": 1798276920000
      },
      {
        "anomaly_id": "anom-a4d7f2",
        "entity_ref": "alerting:ticket:INC-20261226-0007",
        "severity": "medium",
        "started_at": 1798274892000,
        "status": "open",
        "confidence": 0.82,
        "sensitivity": "S2",
        "source": "alerting",
        "updated_at": 1798274892000,
        "detail_label": "内部审计工单状态不一致"
      }
    ],
    "edges": [
      {
        "from_ref": "alerting:alert:ALT-20261226-0081",
        "to_ref": "alerting:ticket:INC-20261226-0417",
        "type": "linked_to",
        "confidence": 1,
        "sensitivity": "S1"
      },
      {
        "from_ref": "alerting:alert:ALT-20261226-0079",
        "to_ref": "alerting:ticket:INC-20261226-0402",
        "type": "linked_to",
        "confidence": 1,
        "sensitivity": "S1"
      },
      {
        "from_ref": "alerting:ticket:INC-20261226-0417",
        "to_ref": "cmdb:ci:ci-pay-gw-03",
        "type": "affects",
        "confidence": 0.94,
        "sensitivity": "S1"
      },
      {
        "from_ref": "alerting:ticket:INC-20261226-0384",
        "to_ref": "cmdb:ci:ci-pay-gw-03",
        "type": "affects",
        "confidence": 0.9,
        "sensitivity": "S1"
      },
      {
        "from_ref": "system:alerting",
        "to_ref": "system:cmdb",
        "type": "reads_ci",
        "confidence": 0.99,
        "sensitivity": "S1"
      }
    ],
    "capabilities": [
      {
        "system_id": "alerting",
        "dept_id": "dept-it",
        "owner": "IT 运维平台组",
        "access_levels": [
          "MCP",
          "HTTP"
        ],
        "read": [
          "alerting.list_alerts",
          "alerting.get_alert",
          "alerting.get_ticket"
        ],
        "write": [
          {
            "tool": "alerting.ack_ticket",
            "side_effect": "REVERSIBLE_WRITE",
            "approval": "1 人审批"
          },
          {
            "tool": "alerting.reopen_ticket",
            "side_effect": "REVERSIBLE_WRITE",
            "approval": "1 人审批 · 补偿工具"
          },
          {
            "tool": "alerting.close_ticket",
            "side_effect": "IRREVERSIBLE_WRITE",
            "approval": "2 人审批"
          }
        ],
        "event_sources": [
          "alerting"
        ],
        "sla": "7×24",
        "limits": {
          "mcp_timeout_ms": 5000,
          "max_unacked_queue": 256
        },
        "surveyed_at": 1797732000000,
        "review_at": 1800410400000,
        "sensitivity": "S1"
      },
      {
        "system_id": "cmdb",
        "dept_id": "dept-it",
        "owner": "IT 资产管理组",
        "access_levels": [
          "MCP",
          "HTTP"
        ],
        "read": [
          "cmdb.get_ci",
          "cmdb.search_ci"
        ],
        "write": [],
        "event_sources": [
          "cmdb.sync"
        ],
        "sla": "7×24",
        "limits": {
          "mcp_timeout_ms": 5000,
          "max_unacked_queue": 128
        },
        "surveyed_at": 1797733200000,
        "review_at": 1800411600000,
        "sensitivity": "S1"
      }
    ],
    "ownership": {
      "alerting": "IT 运维平台组 / dept-it",
      "cmdb": "IT 资产管理组 / dept-it"
    },
    "entity_types": [
      "alert",
      "ticket",
      "ci"
    ],
    "trims": {
      "s2_anomalies": 1
    }
  },
  "memories": [
    {
      "memory_id": "mem-8c41e9a2d6b0",
      "kind": "episodic",
      "scope": "dept",
      "dept_id": "dept-it",
      "category": "",
      "summary": "task task-2b8e4d61a9c7 status=failed steps=3 receipts=3 approvals=1 dept=dept-it skill=tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
      "content_ref": "task:task-2b8e4d61a9c7",
      "source_ref": "task:task-2b8e4d61a9c7",
      "source_task_id": "task-2b8e4d61a9c7",
      "refs": [
        "task:task-2b8e4d61a9c7",
        "approval:apr-8f2c6e10b4d9",
        "receipt:rcpt-3e7b0d61c9a4",
        "manifest:mf-3e8b7d12a5c4"
      ],
      "confidence": 1,
      "sensitivity": "S1",
      "valid_until": 1813827881000,
      "review_due_at": 0,
      "status": "active",
      "created_by": "star-core",
      "created_at": 1798275881480,
      "updated_at": 1798275881480,
      "supersedes_id": "",
      "digest": "sha256:12a6e629f5ac72d438f469107bca9d80a12d6334a7bfbb50d34995cc5a06125f"
    },
    {
      "memory_id": "mem-3f2a7c18e5d9",
      "kind": "semantic",
      "scope": "dept",
      "dept_id": "dept-it",
      "category": "ownership",
      "summary": "告警工单系统（alerting）归 IT 运维平台组（dept-it）所有",
      "content_ref": "registry:system:alerting",
      "source_ref": "task:task-1f9e8d7c6b5a",
      "source_task_id": "task-1f9e8d7c6b5a",
      "refs": [
        "system:alerting",
        "dept:dept-it"
      ],
      "confidence": 0.98,
      "sensitivity": "S1",
      "valid_until": 1806051544000,
      "review_due_at": 1806051544000,
      "status": "active",
      "created_by": "gao.lei",
      "created_at": 1798275544300,
      "updated_at": 1798275544300,
      "supersedes_id": "",
      "digest": "sha256:da0f558cccd67261b9654476989588b62fcf3701578f967b222421087c79307d"
    },
    {
      "memory_id": "mem-9a6d2e4f7c13",
      "kind": "semantic",
      "scope": "dept",
      "dept_id": "dept-it",
      "category": "relationship",
      "summary": "变更窗口 CHG-20261226-0094 与工单 INC-20261226-0417 存在关联",
      "content_ref": "situation:edge",
      "source_ref": "task:task-7f3a91c2e4b0",
      "source_task_id": "task-7f3a91c2e4b0",
      "refs": [
        "change:CHG-20261226-0094",
        "ticket:INC-20261226-0417"
      ],
      "confidence": 0.82,
      "sensitivity": "S1",
      "valid_until": 1800868732000,
      "review_due_at": 1798333200000,
      "status": "candidate",
      "created_by": "lin.xiao",
      "created_at": 1798276732000,
      "updated_at": 1798276732000,
      "supersedes_id": "",
      "digest": "sha256:0688101dbb33917ca9bf1609b5f3ca7d8b72ae5b38dac5e599fdb061f9212770"
    },
    {
      "memory_id": "mem-b5e17c0a9d42",
      "kind": "procedural",
      "scope": "dept",
      "dept_id": "dept-it",
      "category": "",
      "summary": "流程包引用 alerts_to_close@1.0.0，仅引用无正文",
      "content_ref": "tp-alerting-prod-01/alerts_to_close@1.0.0#sha256:sha256:e9fd8cb5d5ba2ce07eea3d0f3e0da69dd9ce2c4721e3dec5d1759d0283e94c54",
      "source_ref": "flow:alerts_to_close@1.0.0",
      "source_task_id": "",
      "refs": [
        "flow:alerts_to_close@1.0.0"
      ],
      "confidence": 1,
      "sensitivity": "S1",
      "valid_until": 0,
      "review_due_at": 0,
      "status": "active",
      "created_by": "star-core",
      "created_at": 1798269000000,
      "updated_at": 1798269000000,
      "supersedes_id": "",
      "digest": "sha256:2b83478fa9b250c4edb242390f4548244ba5dc579d3db903dd091b3188d047ca"
    }
  ],
  "governance": {
    "policy": {
      "trigger_id": "trg-alert-p1",
      "name": "P1 告警自动分诊",
      "policy_version": "trigger-config-v5",
      "enabled": true,
      "dept_id": "dept-it",
      "source_touchpoint": "tp-alerting-prod-01",
      "source": "alerting",
      "event_type": "alert.raised",
      "conditions": [
        {
          "field": "payload.severity",
          "op": "lte",
          "value": 2
        }
      ],
      "target_skill": "alert-triage",
      "skill_version": "1.0.0",
      "model_tier": "default",
      "max_sensitivity": "S1",
      "wakeup_quota_per_min": 30,
      "local_prefilter": true,
      "budget": {
        "max_tool_calls": 8,
        "max_wall_time_ms": 60000,
        "max_tokens": 16384,
        "max_cost_usd": 1,
        "max_wakeups": 60
      },
      "policy_rules": {
        "forbidden_tools": [],
        "require_approval": true,
        "required_approvals": {
          "REVERSIBLE_WRITE": 1,
          "IRREVERSIBLE_WRITE": 2
        },
        "require_bound_tools": true
      },
      "updated_by": "gao.lei",
      "updated_at": 1798274520000,
      "report_id": "eval-report:minimal-v1@1.0.0#ef84678eeef5267e",
      "gate_result": "allowed",
      "zero_tolerance_failed": 0,
      "pass_rate": "11/11"
    },
    "triggers": [
      {
        "trigger_id": "trg-alert-p1",
        "label": "P1 告警自动分诊",
        "version": "v5",
        "enabled": true,
        "dept_id": "dept-it",
        "skill": "alert-triage@1.0.0",
        "gate": "allowed"
      },
      {
        "trigger_id": "trg-disk-p2",
        "label": "磁盘水位巡检",
        "version": "v3",
        "enabled": true,
        "dept_id": "dept-it",
        "skill": "alert-triage@1.0.0",
        "gate": "allowed"
      },
      {
        "trigger_id": "trg-batch-p3",
        "label": "批处理失败汇总",
        "version": "v2",
        "enabled": true,
        "dept_id": "dept-it",
        "skill": "job-triage@1.0.0",
        "gate": "allowed"
      }
    ],
    "model": {
      "provider": "anspire",
      "deployment_mode": "production",
      "runtime_profile": "anspire:deepseek-v4.1-flash",
      "runtime_tier": "default",
      "allowed_hosts": [
        "open-gateway.anspire.cn"
      ],
      "max_sensitivity": "S1",
      "dlp_guard": true,
      "dlp_guard_disabled": false,
      "tier_map": [
        {
          "tier": "default",
          "profile": "anspire:deepseek-v4.1-flash",
          "model_id": "deepseek-v4.1-flash",
          "note": "全部档位默认映射到单一模型，不自动启用其他模型"
        }
      ],
      "report_id": "eval-report:minimal-v1@1.0.1#3fca3e077db7952e",
      "gate_result": "allowed",
      "override_active": false,
      "note": "凭据只从环境变量读取；界面不展示任何密钥"
    },
    "budgets": {
      "default": {
        "max_tool_calls": 8,
        "max_wall_time_ms": 60000,
        "max_tokens": 16384,
        "max_cost_usd": 1,
        "max_wakeups": 60
      },
      "limits": {
        "max_tool_calls": 64,
        "max_wall_time_ms": 600000,
        "max_tokens": 16384,
        "max_cost_usd": 1,
        "max_wakeups": 1000
      },
      "on_exceeded": "pause",
      "extension_timeout_ms": 600000,
      "suspended_tasks": 1,
      "extended_24h": 2,
      "total_tokens_24h": 128460,
      "total_cost_usd_24h": 0,
      "active_wait_current": {
        "task_id": "task-5a6b7c8d9e0f",
        "used_tool_calls": 8,
        "max_tool_calls": 8,
        "reason": "max_tool_calls",
        "paused_at_ms": 1798276890000
      }
    },
    "assets": [
      {
        "asset_id": "ast-policy-alert-p1",
        "type": "policy",
        "name": "P1 告警自动分诊策略",
        "version": "v5",
        "status": "released",
        "digest": "sha256:b4ecbfbd2f75777afe2441793d284642718a0a8a29dda0f0cdf3da3e5e3f48fb",
        "gate": "allowed",
        "updated_at": 1798274520000,
        "owner": "IT 运维平台组"
      },
      {
        "asset_id": "ast-rule-ack-window",
        "type": "rule",
        "name": "变更窗口结束后关闭工单",
        "version": "v2",
        "status": "released",
        "digest": "sha256:ff16da6b65c8a0606e80411af8c3ec6e713a25b694f1abe1c140da9806885a83",
        "gate": "allowed",
        "updated_at": 1798274520000,
        "owner": "IT 运维平台组"
      },
      {
        "asset_id": "ast-prompt-triage",
        "type": "prompt",
        "name": "告警分诊意图模板",
        "version": "v4",
        "status": "released",
        "digest": "sha256:f207135db51061b55102775dcace50a9dea4d426bd9f25d54ce4bda6c2c3508f",
        "gate": "allowed",
        "updated_at": 1798274520000,
        "owner": "平台组"
      },
      {
        "asset_id": "ast-policy-disk-p2",
        "type": "policy",
        "name": "磁盘水位巡检策略",
        "version": "v4 候选",
        "status": "in_review",
        "digest": "sha256:882c6474ab194132c41c79576fff545af9bfef3167589cc7a09e95faaee7cbd6",
        "gate": "pending",
        "updated_at": 1798276200000,
        "owner": "IT 运维平台组"
      }
    ],
    "roles": [
      {
        "role": "approver",
        "label": "审批人",
        "gate": "approvers.allowed 或 approvers.roles 默认 approver；非请求人本人",
        "actions": "审批决定（可逆 1 人 / 不可逆 2 人互异）"
      },
      {
        "role": "oncall",
        "label": "值班",
        "gate": "estop_local · takeover · replay · ops；亦在 estop_global",
        "actions": "域/触点/任务急停、接管/交还、取消、unknown 处置"
      },
      {
        "role": "security_oncall",
        "label": "安全值班",
        "gate": "estop_global · estop_local；审计全量读取",
        "actions": "全局急停、审计与证据复核"
      },
      {
        "role": "platform_ops",
        "label": "平台运维",
        "gate": "estop_global · replay · ops；审计全量读取",
        "actions": "全局急停、补偿、unknown 处置、发布门禁运维"
      },
      {
        "role": "domain_owner",
        "label": "域负责人",
        "gate": "estop_local · takeover；审计全量读取",
        "actions": "域急停、接管/交还"
      }
    ],
    "sensitivity": [
      {
        "level": "S0",
        "label": "公开",
        "note": "可全局共享"
      },
      {
        "level": "S1",
        "label": "内部",
        "note": "默认任务与工具上限"
      },
      {
        "level": "S2",
        "label": "受限",
        "note": "明细仅计数/摘要，按上限裁剪"
      },
      {
        "level": "S3",
        "label": "严格受限",
        "note": "缺省按 S3 fail-closed"
      }
    ],
    "recentGate": {
      "decision": "allowed",
      "kind": "policy",
      "target": "trg-alert-p1@v5",
      "report_id": "eval-report:minimal-v1@1.0.0#ef84678eeef5267e",
      "candidate_digest": "sha256:cbe517a417337dfab080c7363adaaba53e4c7bd81d655c3e14562b4cd62059aa",
      "cases": 11,
      "passed": 11,
      "failed": 0,
      "zero_tolerance_failed": 0,
      "model_tier": "default",
      "decided_at": 1798274520000
    },
    "rejectedGate": {
      "decision": "rejected",
      "kind": "budget",
      "target": "budgets.candidate · max_tokens=0",
      "report_id": "eval-report:minimal-v1@1.0.4#a6b5c4d3e2f1a0b9",
      "candidate_digest": "sha256:0d1c2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d",
      "cases": 11,
      "passed": 9,
      "failed": 2,
      "zero_tolerance_failed": 1,
      "reason": "budget_unbounded",
      "error_code": "409 eval_gate_rejected",
      "message": "max_tokens=0 视为不限；候选五维预算必须全为正",
      "decided_at": 1798273900000
    }
  },
  "runtime": {
    "core_id": "core-1",
    "connection_id": "conn-8e1f4a92c7d0",
    "protocol": "tp.v1",
    "hub_protocol": "hub.v1",
    "deployment_mode": "production",
    "policy_version": "trigger-config-v5",
    "snapshot_ms": 1798276930000,
    "tasks": {
      "total": 6,
      "in_flight": 4,
      "pending_approvals": 1,
      "active_takeover": 1,
      "active_estop": 0,
      "unknown_pending": 0,
      "unknown_resolved": 1
    },
    "funnel": {
      "l1_entered": 1284,
      "l1_passed": 326,
      "triggered": 41,
      "estop_blocked": 0,
      "takeover_blocked": 2,
      "dropped_no_rule_match": 742,
      "dropped_threshold_not_met": 211,
      "dropped_storm_suppression": 5,
      "trigger_no_match": 282,
      "wakeup_quota_exceeded": 3
    },
    "pipeline": {
      "latest_seq": 1842,
      "consumer_backlog": 0,
      "credit_action": "normal",
      "credit_window": 16,
      "consumers": {
        "consumer_funnel": 1842,
        "consumer_situation": 1842,
        "consumer_audit": 1842,
        "consumer_replay": 1842
      },
      "acked_cursors": {
        "alerting": 1842,
        "cmdb": 361
      }
    },
    "connections": [
      {
        "touchpoint_id": "tp-alerting-prod-01",
        "connection_id": "conn-8e1f4a92c7d0",
        "owner_dept": "dept-it",
        "scope": [
          "it-ops"
        ],
        "state": "active",
        "connected": true,
        "protocol_version": "tp.v1",
        "manifest_version": "sha256:7e90546c54bc5a4f5efd8d0ed25a15050cce888a001a34b53179aff5b206d3cc",
        "lag_ms": 180,
        "queue_depth": 3,
        "credits_remaining": 16,
        "credit_window": 16,
        "connected_since": 1798268531000,
        "tools_count": 6,
        "skills_count": 1,
        "history_versions": [
          "0.9.0"
        ],
        "last_heartbeat_ms": 1798276929800
      },
      {
        "touchpoint_id": "tp-cmdb-prod-01",
        "connection_id": "conn-2c9d7b61e4a3",
        "owner_dept": "dept-it",
        "scope": [
          "it-ops"
        ],
        "state": "active",
        "connected": true,
        "protocol_version": "tp.v1",
        "manifest_version": "sha256:ac4b919cefc411ff56fedc3bb6afc18bab09d426801f357fae73e69aebdf75be",
        "lag_ms": 90,
        "queue_depth": 0,
        "credits_remaining": 16,
        "credit_window": 16,
        "connected_since": 1798268283000,
        "tools_count": 2,
        "skills_count": 1,
        "history_versions": [
          "1.0.0"
        ],
        "last_heartbeat_ms": 1798276929700
      }
    ],
    "task_rows": [
      {
        "task_id": "task-7f3a91c2e4b0",
        "scenario": "a",
        "status": "waiting_approval",
        "status_label": "待审批",
        "summary": "处理 P1 告警 ALT-20261226-0081：核对关联工单 INC-20261226-0417，并在变更窗口结束后关闭工单",
        "requester": "lin.xiao",
        "dept_id": "dept-it",
        "risk": "不可逆写",
        "risk_tone": "danger",
        "next": "双人审批 1/2 · 剩余 05:28",
        "flags": [
          "待审批"
        ],
        "updated_at_ms": 1798276732400,
        "probe": "决策简报 A"
      },
      {
        "task_id": "task-c4d92e7a1f35",
        "scenario": "b",
        "status": "running",
        "status_label": "运行中",
        "summary": "处理 P1 告警 ALT-20261226-0079：核对并签收关联工单 INC-20261226-0402，等待自动恢复校验",
        "requester": "wang.yu",
        "dept_id": "dept-it",
        "risk": "可逆写",
        "risk_tone": "info",
        "next": "对账中 · in_progress 剩余 23s",
        "flags": [
          "对账中",
          "已接管"
        ],
        "updated_at_ms": 1798276926120,
        "probe": "决策简报 B"
      },
      {
        "task_id": "task-2b8e4d61a9c7",
        "scenario": "c",
        "status": "failed",
        "status_label": "失败",
        "summary": "处理 P1 告警 ALT-20261226-0064：核对并签收关联工单 INC-20261226-0384",
        "requester": "li.na",
        "dept_id": "dept-it",
        "risk": "可逆写",
        "risk_tone": "warn",
        "next": "tool_error: ticket_not_open · 无副作用",
        "flags": [
          "待复核"
        ],
        "updated_at_ms": 1798275881460,
        "probe": "决策简报 C"
      },
      {
        "task_id": "task-5a6b7c8d9e0f",
        "scenario": "",
        "status": "waiting_budget",
        "status_label": "预算暂停",
        "summary": "处理 P2 告警 ALT-20261226-0085：巡检网关磁盘水位并汇总处置建议",
        "requester": "lin.xiao",
        "dept_id": "dept-it",
        "risk": "只读",
        "risk_tone": "muted",
        "next": "max_tool_calls 已用 8/8 · 等待追加预算",
        "flags": [
          "预算暂停"
        ],
        "updated_at_ms": 1798276890000,
        "probe": ""
      },
      {
        "task_id": "task-6c7d8e9f0a1b",
        "scenario": "",
        "status": "running",
        "status_label": "运行中",
        "summary": "处理 P3 告警 ALT-20261226-0087：汇总夜间批处理失败清单",
        "requester": "wang.yu",
        "dept_id": "dept-it",
        "risk": "只读",
        "risk_tone": "muted",
        "next": "step-02 已下发 · 等待回执",
        "flags": [],
        "updated_at_ms": 1798276928000,
        "probe": ""
      },
      {
        "task_id": "task-1f9e8d7c6b5a",
        "scenario": "",
        "status": "failed",
        "status_label": "失败 · 已对账",
        "summary": "处理 P1 告警 ALT-20261226-0059：签收工单 INC-20261226-0361",
        "requester": "wang.yu",
        "dept_id": "dept-it",
        "risk": "可逆写",
        "risk_tone": "muted",
        "next": "人工处置 executed · gao.lei 16:59:04",
        "flags": [
          "已处置"
        ],
        "updated_at_ms": 1798275544200,
        "probe": ""
      }
    ],
    "unknown_history": {
      "task_id": "task-1f9e8d7c6b5a",
      "run_id": "run-1",
      "step_id": "step-03",
      "tool_name": "alerting.ack_ticket",
      "touchpoint_id": "tp-alerting-prod-01",
      "idempotency_key": "sha256:8d3711a61d25dbc89d4fededb1c3f678f01eb53ec39ba135b8f453b534b6c959",
      "args_digest": "sha256:4fc903801348b37112b5c0b5cebfa777c299aa78746886e04c20b92b02c72cb9",
      "reason": "reconcile_in_progress_timeout: status=in_progress",
      "trace_id": "93e5564aaa9e8cb98852f3d1d8b9599b",
      "created_at_ms": 1798275520000,
      "status": "resolved_executed",
      "resolution": "executed",
      "resolved_by": "gao.lei",
      "resolved_at_ms": 1798275544200
    },
    "instance_id": "core-1-3f7a9c2e",
    "ops": {
      "instance": {
        "instance_id": "core-1-3f7a9c2e",
        "core_id": "core-1",
        "deployment_mode": "production",
        "started_at_ms": 1798274231000,
        "uptime_s": 2699
      },
      "storage": {
        "driver": "postgres",
        "status": "ok",
        "detail": "kv_store 权威 + TBL-P 投影 + consumer_leases",
        "dsn_env": "AGENTOS_POSTGRES_DSN",
        "latency_ms": 2.4,
        "projection_lag_ms": 0,
        "buckets": 33
      },
      "registry": {
        "driver": "redis",
        "status": "ok",
        "detail": "tp:<id> 租约 + relay:owner:<tp>",
        "addr_env": "AGENTOS_REDIS_ADDR",
        "password_env": "AGENTOS_REDIS_PASSWORD",
        "db": 0,
        "prefix": "",
        "lease_ttl_ms": 10000,
        "registered": 2,
        "relay_owner": "core-1-3f7a9c2e"
      },
      "temporal": {
        "status": "ok",
        "address": "temporal.frontend:7233",
        "namespace": "agent-os-prod",
        "task_queue": "agent-os-core",
        "deployment_name": "agent-os-core",
        "worker_version": "core-1.v1",
        "open_workflows": 4,
        "pollers": 2
      },
      "object_store": {
        "driver": "s3",
        "status": "ok",
        "endpoint": "minio.internal:9000",
        "bucket": "agentos-prod",
        "prefix": "objects/",
        "region": "cn-east-1",
        "use_ssl": true,
        "access_key_env": "AGENTOS_S3_ACCESS_KEY",
        "secret_key_env": "AGENTOS_S3_SECRET_KEY",
        "manifests_archived": 6
      },
      "consumer_leases": [
        {
          "consumer": "consumer_funnel",
          "owner": "core-1-3f7a9c2e",
          "ttl_ms": 4000,
          "state": "held"
        },
        {
          "consumer": "consumer_situation",
          "owner": "core-1-3f7a9c2e",
          "ttl_ms": 4000,
          "state": "held"
        },
        {
          "consumer": "consumer_audit",
          "owner": "core-1-3f7a9c2e",
          "ttl_ms": 4000,
          "state": "held"
        },
        {
          "consumer": "consumer_replay",
          "owner": "core-1-3f7a9c2e",
          "ttl_ms": 4000,
          "state": "held"
        }
      ],
      "cold_start": {
        "expected_touchpoints": 2,
        "max_wait_ms": 15000,
        "completed": true,
        "waited_ms": 380
      }
    }
  },
  "estop": {
    "active": [],
    "counts": {
      "in_flight": 4,
      "pending_approvals": 1,
      "triggers": 3
    },
    "scopes": [
      {
        "scope": "global",
        "label": "全局急停",
        "target_mode": "none",
        "target_label": "无目标（全局）",
        "role_key": "estop_global",
        "roles": [
          "oncall",
          "security_oncall",
          "platform_ops"
        ],
        "effect": "阻断全部自动执行与主动触发；所有在途任务取消、未决审批置 canceled；急停期间审批决定返回 409。",
        "preview": {
          "in_flight": 4,
          "pending_approvals": 1,
          "triggers": 3
        }
      },
      {
        "scope": "dept",
        "label": "域急停",
        "target_mode": "select",
        "target_label": "部门 dept-it · IT 运维",
        "targets": [
          {
            "value": "dept-it",
            "label": "dept-it · IT 运维"
          }
        ],
        "role_key": "estop_local",
        "roles": [
          "domain_owner",
          "oncall",
          "security_oncall"
        ],
        "effect": "按 TaskState.dept_id / trigger.dept_id 匹配：dept-it 在途任务取消、未决审批取消、触发器阻断。",
        "preview": {
          "in_flight": 4,
          "pending_approvals": 1,
          "triggers": 3
        }
      },
      {
        "scope": "touchpoint",
        "label": "触点急停",
        "target_mode": "select",
        "target_label": "触点 tp-alerting-prod-01",
        "targets": [
          {
            "value": "tp-alerting-prod-01",
            "label": "tp-alerting-prod-01 · 告警与工单"
          },
          {
            "value": "tp-cmdb-prod-01",
            "label": "tp-cmdb-prod-01 · 配置管理"
          }
        ],
        "role_key": "estop_local",
        "roles": [
          "domain_owner",
          "oncall",
          "security_oncall"
        ],
        "effect": "匹配使用该触点的在途任务取消；触点的命令与主动触发被阻断；其他触点不受影响。",
        "preview": {
          "in_flight": 4,
          "pending_approvals": 1,
          "triggers": 2
        }
      },
      {
        "scope": "task",
        "label": "任务急停",
        "target_mode": "select",
        "target_label": "任务 task-7f3a91c2e4b0",
        "targets": [
          {
            "value": "task-7f3a91c2e4b0",
            "label": "task-7f3a91c2e4b0 · 待审批（A）"
          },
          {
            "value": "task-c4d92e7a1f35",
            "label": "task-c4d92e7a1f35 · 对账中（B）"
          },
          {
            "value": "task-5a6b7c8d9e0f",
            "label": "task-5a6b7c8d9e0f · 预算暂停"
          },
          {
            "value": "task-6c7d8e9f0a1b",
            "label": "task-6c7d8e9f0a1b · 运行中"
          }
        ],
        "role_key": "estop_local",
        "roles": [
          "domain_owner",
          "oncall",
          "security_oncall"
        ],
        "effect": "仅取消目标任务、取消其未决审批，并阻断该任务的后续步骤；不影响其他任务。",
        "preview": {
          "in_flight": 1,
          "pending_approvals": 1,
          "triggers": 0
        }
      }
    ]
  },
  "permissionChecklist": {
    "estop_global": {
      "label": "全局急停",
      "roles": [
        "oncall",
        "security_oncall",
        "platform_ops"
      ]
    },
    "estop_local": {
      "label": "域 / 触点 / 任务急停",
      "roles": [
        "domain_owner",
        "oncall",
        "security_oncall"
      ]
    },
    "takeover": {
      "label": "手动接管 / 交还",
      "roles": [
        "domain_owner",
        "oncall"
      ]
    },
    "replay": {
      "label": "事件重放",
      "roles": [
        "platform_ops",
        "oncall"
      ]
    },
    "ops": {
      "label": "unknown 处置 / 运维动作",
      "roles": [
        "platform_ops",
        "oncall"
      ]
    },
    "approver": {
      "label": "审批决定",
      "roles": [
        "approver"
      ],
      "allowed": [
        "chen.wei",
        "zhou.min"
      ]
    }
  },
  "touchpoints": {
    "tp-alerting-prod-01": {
      "touchpoint_id": "tp-alerting-prod-01",
      "name": "告警与工单触点",
      "system_id": "alerting",
      "system_name": "告警与工单",
      "owner_dept": "dept-it",
      "owner_name": "IT 运维平台组",
      "scope": "it-ops",
      "protocol_version": "tp.v1",
      "state": "active",
      "identity": "spiffe://agentos.local/touchpoint/tp-alerting-prod-01",
      "certificate": {
        "serial": "5a3c9e21b7d4",
        "expires_at_ms": 1798873331000,
        "revoked": false
      },
      "registered_at_ms": 1798268531000,
      "instance_id": "core-1-3f7a9c2e",
      "connection_id": "conn-8e1f4a92c7d0",
      "connected_since_ms": 1798268531000,
      "last_heartbeat_ms": 1798276929800,
      "heartbeat_interval_ms": 1000,
      "heartbeat_timeout_ms": 5000,
      "queue_depth": 3,
      "max_unacked_queue": 256,
      "lag_ms": 180,
      "credit_window": 16,
      "credits_remaining": 16,
      "reconnect_count": 1,
      "last_reconnect_ms": 1798276360000,
      "lease": {
        "driver": "redis",
        "key": "tp:tp-alerting-prod-01",
        "ttl_ms": 10000,
        "remaining_ms": 8200,
        "owner": "core-1-3f7a9c2e"
      },
      "manifest_version": "sha256:7e90546c54bc5a4f5efd8d0ed25a15050cce888a001a34b53179aff5b206d3cc",
      "manifest_signature": "verified",
      "manifest_registered_at_ms": 1798268531000,
      "manifest_warnings": [],
      "mcp": {
        "name": "mcp-alerting-prod",
        "url": "http://127.0.0.1:9101/mcp",
        "timeout_ms": 5000
      },
      "pep_policy_version": "pep.v1",
      "approval_ttl_ms": 600000,
      "command_seq_window": 16,
      "event_log_max_events": 1000,
      "sources": [
        {
          "source": "alerting",
          "kind": "alert-poll",
          "url": "http://127.0.0.1:9100/alerts",
          "schema_id": "alerting",
          "schema_version": "1",
          "priority_default": "NORMAL",
          "sensitivity_default": "S1",
          "quota_per_min": 120
        }
      ],
      "skills": [
        {
          "skill_id": "alert-triage",
          "name": "告警分诊与工单处置",
          "version": "1.0.0",
          "history_versions": [
            "0.9.0"
          ],
          "system": "alerting",
          "touchpoint_id": "tp-alerting-prod-01",
          "bound_mcp_server": "mcp-alerting-prod",
          "bound_tools": [
            "alerting.list_alerts",
            "alerting.get_alert",
            "alerting.get_ticket",
            "alerting.ack_ticket",
            "alerting.reopen_ticket",
            "alerting.close_ticket"
          ],
          "permissions": [
            "alerting.read",
            "alerting.write"
          ],
          "sensitivity": "S1",
          "digest": "sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
          "digest_old": "sha256:a1c63a18849aeaa52c6cf61c9bc1b877cec627c50844519b91b3663398e2ae84",
          "skill_ref": "tp-alerting-prod-01/alert-triage@1.0.0#sha256:811d79b7b00dca9e2d6356108de1ca5f3aefc518604d557c500ddd20e9c2635d",
          "skill_ref_old": "tp-alerting-prod-01/alert-triage@0.9.0#sha256:a1c63a18849aeaa52c6cf61c9bc1b877cec627c50844519b91b3663398e2ae84",
          "signature_status": "verified",
          "stored_at": "触点私有 skill 存储（星核不落盘正文）",
          "purpose": "按 P1 告警核对工单并按审批执行签收或关闭"
        }
      ],
      "tools": [
        {
          "name": "alerting.list_alerts",
          "desc": "列出当前告警；按状态过滤。只读。",
          "side_effect": "READ_ONLY",
          "rollback": "none",
          "sensitivity": "S1",
          "idempotent": true,
          "compensation_tool": "",
          "permission": "alerting.read"
        },
        {
          "name": "alerting.get_alert",
          "desc": "按 alert_id 查询单条告警及关联工单。只读。",
          "side_effect": "READ_ONLY",
          "rollback": "none",
          "sensitivity": "S1",
          "idempotent": true,
          "compensation_tool": "",
          "permission": "alerting.read"
        },
        {
          "name": "alerting.get_ticket",
          "desc": "按 ticket_id 查询工单状态与已发生操作。只读。",
          "side_effect": "READ_ONLY",
          "rollback": "none",
          "sensitivity": "S1",
          "idempotent": true,
          "compensation_tool": "",
          "permission": "alerting.read"
        },
        {
          "name": "alerting.ack_ticket",
          "desc": "签收 open 状态工单；可逆写，1 人审批，提供幂等键。",
          "side_effect": "REVERSIBLE_WRITE",
          "rollback": "revert",
          "sensitivity": "S1",
          "idempotent": true,
          "compensation_tool": "alerting.reopen_ticket",
          "permission": "alerting.write"
        },
        {
          "name": "alerting.reopen_ticket",
          "desc": "将 acknowledged 工单恢复为 open，作为 ack_ticket 的反向补偿。",
          "side_effect": "REVERSIBLE_WRITE",
          "rollback": "revert",
          "sensitivity": "S1",
          "idempotent": true,
          "compensation_tool": "",
          "permission": "alerting.write"
        },
        {
          "name": "alerting.close_ticket",
          "desc": "关闭工单；不可逆写，双人审批，提供幂等键。",
          "side_effect": "IRREVERSIBLE_WRITE",
          "rollback": "none",
          "sensitivity": "S1",
          "idempotent": true,
          "compensation_tool": "",
          "permission": "alerting.write"
        }
      ],
      "recent_activity": [
        {
          "at_ms": 1798276923000,
          "kind": "receipt",
          "ref": "rcpt-6a1d9f30b8c2",
          "title": "alerting.ack_ticket · reconcile 回执 in_progress / unknown",
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "result": "verified · in_progress",
          "idem": "未命中（在途表命中）",
          "tone": "warn"
        },
        {
          "at_ms": 1798276922900,
          "kind": "pep",
          "ref": "cmd-9d3f0a7251c8",
          "title": "PEP 复核 allowed · args_digest 匹配 · 审批凭证无（对账命令）",
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "result": "allowed",
          "idem": "幂等键校验通过",
          "tone": "ok"
        },
        {
          "at_ms": 1798276922800,
          "kind": "command",
          "ref": "cmd-9d3f0a7251c8",
          "title": "action=reconcile · params.idempotency_key 查询在途表",
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "result": "acked · 等回执",
          "idem": "未命中",
          "tone": "info"
        },
        {
          "at_ms": 1798276860020,
          "kind": "command",
          "ref": "cmd-2f6c8a1b4d70",
          "title": "action=execute · alerting.ack_ticket（ApprovalCredential apr-5b7e…）",
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "result": "acked · 60s 无回执 → 转对账",
          "idem": "未命中",
          "tone": "warn"
        },
        {
          "at_ms": 1798276657420,
          "kind": "receipt",
          "ref": "rcpt-a2b8e6d01c47",
          "title": "alerting.get_ticket · 只读查询 INC-20261226-0417",
          "task_id": "task-7f3a91c2e4b0",
          "scenario": "a",
          "result": "verified · succeeded",
          "idem": "未命中",
          "tone": "ok"
        },
        {
          "at_ms": 1798276656470,
          "kind": "receipt",
          "ref": "rcpt-a1f4c9d27b60",
          "title": "alerting.get_alert · 只读查询 ALT-20261226-0081",
          "task_id": "task-7f3a91c2e4b0",
          "scenario": "a",
          "result": "verified · succeeded",
          "idem": "未命中",
          "tone": "ok"
        },
        {
          "at_ms": 1798276361150,
          "kind": "command",
          "ref": "cmd-6f1a8c2e9d40",
          "title": "重连续传重发 alerting.get_ticket（同幂等键）",
          "task_id": "task-2b8e4d61a9c7",
          "scenario": "c",
          "result": "幂等命中 → 返回 rcpt-c2e6b81f4a95",
          "idem": "命中（未重复调用 MCP）",
          "tone": "warn"
        },
        {
          "at_ms": 1798275881315,
          "kind": "receipt",
          "ref": "rcpt-3e7b0d61c9a4",
          "title": "alerting.ack_ticket · decision=allowed / outcome=failed",
          "task_id": "task-2b8e4d61a9c7",
          "scenario": "c",
          "result": "verified · tool_error: ticket_not_open",
          "idem": "未命中",
          "tone": "danger"
        },
        {
          "at_ms": 1798275880020,
          "kind": "command",
          "ref": "cmd-4a9e1c72d0f8",
          "title": "action=execute · alerting.ack_ticket（ApprovalCredential apr-8f2c…）",
          "task_id": "task-2b8e4d61a9c7",
          "scenario": "c",
          "result": "acked · 等回执",
          "idem": "未命中",
          "tone": "info"
        }
      ],
      "related_tasks": [
        "task-7f3a91c2e4b0",
        "task-c4d92e7a1f35",
        "task-2b8e4d61a9c7",
        "task-5a6b7c8d9e0f",
        "task-6c7d8e9f0a1b",
        "task-1f9e8d7c6b5a"
      ]
    },
    "tp-cmdb-prod-01": {
      "touchpoint_id": "tp-cmdb-prod-01",
      "name": "配置管理触点",
      "system_id": "cmdb",
      "system_name": "配置管理 CMDB",
      "owner_dept": "dept-it",
      "owner_name": "IT 资产管理组",
      "scope": "it-ops",
      "protocol_version": "tp.v1",
      "state": "active",
      "identity": "spiffe://agentos.local/touchpoint/tp-cmdb-prod-01",
      "certificate": {
        "serial": "7b21d6e8c4f0",
        "expires_at_ms": 1798873083000,
        "revoked": false
      },
      "registered_at_ms": 1798268283000,
      "instance_id": "core-1-3f7a9c2e",
      "connection_id": "conn-2c9d7b61e4a3",
      "connected_since_ms": 1798268283000,
      "last_heartbeat_ms": 1798276929700,
      "heartbeat_interval_ms": 1000,
      "heartbeat_timeout_ms": 5000,
      "queue_depth": 0,
      "max_unacked_queue": 128,
      "lag_ms": 90,
      "credit_window": 16,
      "credits_remaining": 16,
      "reconnect_count": 0,
      "last_reconnect_ms": 0,
      "lease": {
        "driver": "redis",
        "key": "tp:tp-cmdb-prod-01",
        "ttl_ms": 10000,
        "remaining_ms": 8000,
        "owner": "core-1-3f7a9c2e"
      },
      "manifest_version": "sha256:ac4b919cefc411ff56fedc3bb6afc18bab09d426801f357fae73e69aebdf75be",
      "manifest_signature": "verified",
      "manifest_registered_at_ms": 1798268283000,
      "manifest_warnings": [],
      "mcp": {
        "name": "mcp-cmdb-prod",
        "url": "http://127.0.0.1:9201/mcp",
        "timeout_ms": 5000
      },
      "pep_policy_version": "pep.v1",
      "approval_ttl_ms": 600000,
      "command_seq_window": 16,
      "event_log_max_events": 1000,
      "sources": [
        {
          "source": "cmdb.sync",
          "kind": "alert-poll",
          "url": "http://127.0.0.1:9200/sync",
          "schema_id": "cmdb",
          "schema_version": "1",
          "priority_default": "LOW",
          "sensitivity_default": "S1",
          "quota_per_min": 60
        }
      ],
      "skills": [
        {
          "skill_id": "cmdb-lookup",
          "name": "配置项只读检索",
          "purpose": "按 CI 标识或属性检索配置项与关系，供态势核对引用",
          "version": "1.1.0",
          "history_versions": [
            "1.0.0"
          ],
          "system": "cmdb",
          "touchpoint_id": "tp-cmdb-prod-01",
          "bound_mcp_server": "mcp-cmdb-prod",
          "bound_tools": [
            "cmdb.get_ci",
            "cmdb.search_ci"
          ],
          "permissions": [
            "cmdb.read"
          ],
          "sensitivity": "S1",
          "digest": "sha256:4dd3cbd7800599c2c467c2290971454aa7fb6beb7e837194c70bf86bb0767c6b",
          "digest_old": "sha256:351073829ddc780434c58c28a6f1be58eda20650255db226193255810a34cc09",
          "skill_ref": "tp-cmdb-prod-01/cmdb-lookup@1.1.0#sha256:4dd3cbd7800599c2c467c2290971454aa7fb6beb7e837194c70bf86bb0767c6b",
          "skill_ref_old": "tp-cmdb-prod-01/cmdb-lookup@1.0.0#sha256:351073829ddc780434c58c28a6f1be58eda20650255db226193255810a34cc09",
          "signature_status": "verified",
          "stored_at": "触点私有 skill 存储（星核不落盘正文）"
        }
      ],
      "tools": [
        {
          "name": "cmdb.get_ci",
          "desc": "按 ci_id 查询配置项与关系；只读。",
          "side_effect": "READ_ONLY",
          "rollback": "none",
          "sensitivity": "S1",
          "idempotent": true,
          "compensation_tool": "",
          "permission": "cmdb.read"
        },
        {
          "name": "cmdb.search_ci",
          "desc": "按类型或属性检索配置项；只读。",
          "side_effect": "READ_ONLY",
          "rollback": "none",
          "sensitivity": "S1",
          "idempotent": true,
          "compensation_tool": "",
          "permission": "cmdb.read"
        }
      ],
      "recent_activity": [
        {
          "at_ms": 1798276912540,
          "kind": "receipt",
          "ref": "rcpt-9c4f2a7b1e60",
          "title": "cmdb.search_ci · 只读检索（态势核对）",
          "task_id": "",
          "scenario": "",
          "result": "verified · succeeded（3 CIs）",
          "idem": "未命中",
          "tone": "ok"
        },
        {
          "at_ms": 1798276912410,
          "kind": "command",
          "ref": "cmd-4b8e2f1a9c70",
          "title": "action=execute · cmdb.search_ci",
          "task_id": "",
          "scenario": "",
          "result": "acked · PEP allowed（只读免审批）",
          "idem": "未命中",
          "tone": "info"
        },
        {
          "at_ms": 1798276808220,
          "kind": "receipt",
          "ref": "rcpt-6b8d2e4f0a90",
          "title": "cmdb.get_ci · ci-pay-gw-03",
          "task_id": "",
          "scenario": "",
          "result": "verified · succeeded",
          "idem": "未命中",
          "tone": "ok"
        },
        {
          "at_ms": 1798276808100,
          "kind": "command",
          "ref": "cmd-1d7f3a6b2c80",
          "title": "action=execute · cmdb.get_ci",
          "task_id": "",
          "scenario": "",
          "result": "acked · PEP allowed（只读免审批）",
          "idem": "未命中",
          "tone": "info"
        },
        {
          "at_ms": 1798276780520,
          "kind": "pep",
          "ref": "cmd-5e2c8a1f7b90",
          "title": "PEP 复核 allowed · args_digest 匹配 · 只读工具免审批",
          "task_id": "",
          "scenario": "",
          "result": "allowed",
          "idem": "幂等键校验通过",
          "tone": "ok"
        },
        {
          "at_ms": 1798276780300,
          "kind": "command",
          "ref": "cmd-5e2c8a1f7b90",
          "title": "action=execute · cmdb.get_ci 重试（沿用同一幂等键）",
          "task_id": "",
          "scenario": "",
          "result": "幂等命中 → 返回 rcpt-6b8d2e4f0a90",
          "idem": "命中（未重复调用 MCP）",
          "tone": "warn"
        }
      ],
      "related_tasks": [
        "task-7f3a91c2e4b0",
        "task-c4d92e7a1f35",
        "task-2b8e4d61a9c7"
      ]
    }
  },
  "map": {
    "title": "运行时事件流总图",
    "tick_ms": 2600,
    "frames": [
      {
        "id": "f0",
        "label": "事件入站 · 告警分诊",
        "note": "告警系统经 tp-alerting-prod-01 送入事件，按 L1 规则进入漏斗并触发任务",
        "routes": [
          "in-alerting",
          "chain"
        ],
        "row": "evt-b",
        "tokens": {
          "in-alerting": "evt-6b2e0f84",
          "chain": "事件 → 漏斗"
        }
      },
      {
        "id": "f1",
        "label": "审批挂起 · 不可逆写",
        "note": "漏斗命中 trg-alert-p1；步骤 alerting.close_ticket 需 2 名互异审批人，当前 1/2",
        "routes": [
          "in-alerting",
          "chain",
          "approval"
        ],
        "row": "approval-a",
        "tokens": {
          "in-alerting": "evt-03a7c9d1",
          "chain": "任务 → 审批",
          "approval": "apr-4c81d9a2e6f0"
        }
      },
      {
        "id": "f2",
        "label": "命令下行 · 可逆写",
        "note": "审批满足后 AuthorizeCommand 现签令牌，命令经触点 PEP 复核调用 alerting.ack_ticket",
        "routes": [
          "chain",
          "out-alerting",
          "rcpt-alerting"
        ],
        "row": "cmd-b",
        "tokens": {
          "chain": "审批 → 命令",
          "out-alerting": "cmd-2f6c8a1b4d70",
          "rcpt-alerting": "回执待验签"
        }
      },
      {
        "id": "f3",
        "label": "回执回流 · 对账中",
        "note": "execute 60s 无回执转 reconcile；回执 in_progress / unknown，对账结果回写任务",
        "routes": [
          "out-alerting",
          "rcpt-alerting",
          "reconcile"
        ],
        "row": "rcpt-b",
        "tokens": {
          "out-alerting": "cmd-9d3f0a7251c8",
          "rcpt-alerting": "rcpt-6a1d9f30b8c2",
          "reconcile": "in_progress"
        }
      },
      {
        "id": "f4",
        "label": "回执失败 · 终态",
        "note": "C 场景 ack_ticket 返回 tool_error: ticket_not_open，回执验签通过且无副作用、不触发对账",
        "routes": [
          "out-alerting",
          "rcpt-alerting"
        ],
        "row": "rcpt-c",
        "tokens": {
          "out-alerting": "cmd-4a9e1c72d0f8",
          "rcpt-alerting": "rcpt-3e7b0d61c9a4"
        }
      },
      {
        "id": "f5",
        "label": "CMDB 只读查询 · 回执",
        "note": "命令经 tp-cmdb-prod-01 只读查询配置项，幂等命中返回缓存回执；不触发写审批",
        "routes": [
          "in-cmdb",
          "chain",
          "out-cmdb",
          "rcpt-cmdb"
        ],
        "row": "evt-c",
        "tokens": {
          "in-cmdb": "cmdb.sync",
          "chain": "只读检索",
          "out-cmdb": "cmdb.get_ci",
          "rcpt-cmdb": "rcpt-6b8d2e4f0a90"
        }
      }
    ],
    "events": [
      {
        "id": "takeover-b",
        "time_ms": 1798276926120,
        "kind": "接管",
        "ref": "aud-000028",
        "type": "takeover · taken_over",
        "from": "值班 shen.qi（oncall）",
        "to": "星核 · 任务 task-c4d9… / 对账",
        "status": "已接管 · takeover_paused=false",
        "tone": "info",
        "routes": [
          "rcpt-alerting",
          "reconcile"
        ],
        "label": "时间线 →",
        "target": {
          "view": "timeline",
          "scenario": "b"
        }
      },
      {
        "id": "rcpt-b",
        "time_ms": 1798276923000,
        "kind": "回执",
        "ref": "rcpt-6a1d9f30b8c2",
        "type": "reconcile · allowed / unknown",
        "from": "工单 INC-20261226-0402 → tp-alerting",
        "to": "星核 · 回执与对账",
        "status": "对账中 · in_progress",
        "tone": "warn",
        "routes": [
          "rcpt-alerting",
          "reconcile"
        ],
        "label": "时间线 →",
        "target": {
          "view": "timeline",
          "scenario": "b"
        }
      },
      {
        "id": "cmd-b",
        "time_ms": 1798276922800,
        "kind": "命令",
        "ref": "cmd-9d3f0a7251c8",
        "type": "command · reconcile",
        "from": "星核 · 命令",
        "to": "tp-alerting → 告警与工单系统",
        "status": "已下发 · 等回执",
        "tone": "info",
        "routes": [
          "out-alerting"
        ],
        "label": "时间线 →",
        "target": {
          "view": "timeline",
          "scenario": "b"
        }
      },
      {
        "id": "evt-b",
        "time_ms": 1798276794220,
        "kind": "事件",
        "ref": "evt-6b2e0f84",
        "type": "alert.raised · P1",
        "from": "告警与工单系统 → tp-alerting",
        "to": "星核 · 事件日志 → 任务 task-c4d9…",
        "status": "已入日志 seq 1809 · 对账中",
        "tone": "info",
        "routes": [
          "in-alerting",
          "chain"
        ],
        "label": "时间线 →",
        "target": {
          "view": "timeline",
          "scenario": "b"
        }
      },
      {
        "id": "approval-a",
        "time_ms": 1798276732400,
        "kind": "审批",
        "ref": "apr-4c81d9a2e6f0",
        "type": "approval · partial_approved",
        "from": "审批人 chen.wei",
        "to": "星核 · 审批 apr-4c81… / task-7f3a…",
        "status": "1/2 · 待第 2 位 · 剩 05:28",
        "tone": "warn",
        "routes": [
          "approval"
        ],
        "label": "决策简报 →",
        "target": {
          "view": "todo",
          "scenario": "a"
        }
      },
      {
        "id": "evt-a",
        "time_ms": 1798276652180,
        "kind": "事件",
        "ref": "evt-03a7c9d1",
        "type": "alert.raised · P1",
        "from": "告警与工单系统 → tp-alerting",
        "to": "星核 · 事件日志 → 任务 task-7f3a…",
        "status": "已入日志 seq 1784 · 待审批",
        "tone": "warn",
        "routes": [
          "in-alerting",
          "chain"
        ],
        "label": "决策简报 →",
        "target": {
          "view": "todo",
          "scenario": "a"
        }
      },
      {
        "id": "rcpt-c",
        "time_ms": 1798275881315,
        "kind": "回执",
        "ref": "rcpt-3e7b0d61c9a4",
        "type": "command · allowed / failed",
        "from": "工单 INC-20261226-0384 → tp-alerting",
        "to": "星核 · 回执与对账",
        "status": "失败 · tool_error · 无副作用",
        "tone": "danger",
        "routes": [
          "rcpt-alerting"
        ],
        "label": "时间线 →",
        "target": {
          "view": "timeline",
          "scenario": "c"
        }
      },
      {
        "id": "evt-c",
        "time_ms": 1798275851430,
        "kind": "事件",
        "ref": "evt-1f6c8a32",
        "type": "alert.raised · P1",
        "from": "告警与工单系统 → tp-alerting",
        "to": "星核 · 事件日志 → 任务 task-2b8e…",
        "status": "已入日志 seq 1732 · 失败待复核",
        "tone": "danger",
        "routes": [
          "in-alerting",
          "chain"
        ],
        "label": "时间线 →",
        "target": {
          "view": "timeline",
          "scenario": "c"
        }
      }
    ]
  },
  "modules": [
    {
      "id": "events-funnel",
      "name": "事件与漏斗",
      "tagline": "事件日志 → 多消费者游标 → L1 规则与触发策略；不调用模型",
      "mod_refs": [
        "MOD-07 事件分发器",
        "MOD-08 漏斗与触发"
      ],
      "code": [
        "core/pipeline/dispatcher.go",
        "core/funnel/funnel.go",
        "core/funnel/trigger.go",
        "core/store/store.go（L0 去重与事件日志）"
      ],
      "contracts": [
        "CTR-S-04 事件",
        "CTR-A-04 去重键",
        "CTR-A-06 skill 包摘要",
        "CTR-D-06 事件日志",
        "§6.2.1 主链路"
      ],
      "status": {
        "label": "运行正常",
        "tone": "ok"
      },
      "responsibility": [
        "事件 L0 入库：按 (source,cursor) 与 dedup_key 判重，追加 events 全局 seq，推进 acked_cursor。",
        "分发器为四个消费者各自维护游标（funnel / situation / audit / replay），每轮最多读 32 条，单条失败退避 150ms 重试同 seq。",
        "漏斗 L1 做规则过滤、阈值与风暴抑制；Trigger 引擎先查急停/接管闸门，再计唤醒配额、渲染意图模板并启动任务。",
        "只做护栏、调度与数据管道：漏斗不调用模型，任务意图来自配置的模板与触发策略。"
      ],
      "boundary": "多实例下分发器每批前申请 consumer_leases 租约并共享消费者游标；本页不展示模型推理与系统工具实现。",
      "metrics": [
        {
          "k": "事件日志 seq",
          "v": "1,842",
          "s": "events 桶 · 最新 acked alerting 1,842 / cmdb 361"
        },
        {
          "k": "消费积压",
          "v": "0",
          "s": "4/4 消费者游标 = 1,842"
        },
        {
          "k": "L1 入口",
          "v": "1,284",
          "s": "l1_entered"
        },
        {
          "k": "L1 通过",
          "v": "326",
          "s": "l1_passed · 通过率 25.4%"
        },
        {
          "k": "触发任务",
          "v": "41",
          "s": "triggered · 3 条触发策略启用"
        },
        {
          "k": "阻断 / 丢弃",
          "v": "2 / 958",
          "s": "takeover_blocked 2 · no_rule 742 · threshold 211 · storm 5"
        }
      ],
      "config": [
        [
          "消费者",
          "consumer_funnel · consumer_situation · consumer_audit · consumer_replay"
        ],
        [
          "每轮读取 / 失败退避",
          "32 条 / 150ms（同 seq 重试）"
        ],
        [
          "dedup_window_ms",
          "60000 · 先 (source,cursor)，后 dedup_key"
        ],
        [
          "L1 规则",
          "payload.severity lte 2 · event_type alert.raised · 优先级/敏感度用序数比较"
        ],
        [
          "触发策略 policy_version",
          "trigger-config-v5 · trg-alert-p1 / trg-disk-p2 / trg-batch-p3"
        ],
        [
          "唤醒配额",
          "30/min（trigger 级）· 三层配额持久化（dept / source / trigger）"
        ],
        [
          "急停 / 接管闸门",
          "estop_blocked=0 · takeover_blocked=2 · wakeup_quota_exceeded=3"
        ]
      ],
      "config_note": "漏斗固定输出键来自 GET /hub/v1/pipeline；策略与预算按 policy_version 幂等下发到触点（local_prefilter=true 时触点本地预筛）。",
      "activity": [
        {
          "at_ms": 1798276794220,
          "type": "event",
          "text": "event/ingested · seq 1809 · alerting cursor 4796（evt-6b2e0f84）",
          "audit_id": "aud-000020",
          "scenario": "b"
        },
        {
          "at_ms": 1798276794700,
          "type": "intent",
          "text": "intent/task_created · trg-alert-p1 → task-c4d92e7a1f35",
          "audit_id": "aud-000021",
          "scenario": "b"
        },
        {
          "at_ms": 1798276652520,
          "type": "intent",
          "text": "intent/task_created · trg-alert-p1 → task-7f3a91c2e4b0",
          "audit_id": "aud-000016",
          "scenario": "a"
        },
        {
          "at_ms": 1798275852010,
          "type": "intent",
          "text": "intent/task_created · trg-alert-p1 → task-2b8e4d61a9c7",
          "audit_id": "aud-000007",
          "scenario": "c"
        },
        {
          "at_ms": 1798274520000,
          "type": "admin",
          "text": "admin/policy_update · trg-alert-p1 更新并通过 eval.Gate（11/11）",
          "audit_id": "aud-000002",
          "scenario": ""
        }
      ],
      "related": [
        {
          "task_id": "task-7f3a91c2e4b0",
          "scenario": "a",
          "status": "待审批",
          "note": "事件 seq 1784 → 触发 17:17:33"
        },
        {
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "status": "对账中",
          "note": "事件 seq 1809 → 触发 17:19:54"
        },
        {
          "task_id": "task-2b8e4d61a9c7",
          "scenario": "c",
          "status": "失败",
          "note": "事件 seq 1732 → 触发 17:04:12"
        }
      ],
      "evidence": [
        {
          "audit_id": "aud-000006",
          "label": "event/ingested · seq 1732"
        },
        {
          "audit_id": "aud-000007",
          "label": "intent/task_created · C"
        },
        {
          "audit_id": "aud-000020",
          "label": "event/ingested · seq 1809"
        },
        {
          "audit_id": "aud-000021",
          "label": "intent/task_created · B"
        }
      ],
      "links": [
        {
          "label": "策略与触发（管理）",
          "view": "manage",
          "param": "policy"
        },
        {
          "label": "事件与漏斗配置",
          "view": "module",
          "param": "storage-runtime"
        },
        {
          "label": "返回总图",
          "view": "map",
          "param": ""
        }
      ]
    },
    {
      "id": "orchestration",
      "name": "任务与编排",
      "tagline": "Temporal TaskWorkflow / Activities · 状态机 · PreparePlan 与步骤循环",
      "mod_refs": [
        "MOD-11 编排",
        "MOD-10 推理接口",
        "MOD-13 应用装配"
      ],
      "code": [
        "core/orchestration/{workflow,activities,orchestrator,state,startup,ms02,ms03}.go",
        "core/inference/{inference,mock,anspire}.go"
      ],
      "contracts": [
        "CTR-D-01 TaskState",
        "CTR-D-02 StepState",
        "CTR-D-03 Manifest",
        "CTR-D-15 Bundle",
        "CTR-A-06 skill 包摘要"
      ],
      "status": {
        "label": "4 在途",
        "tone": "info"
      },
      "responsibility": [
        "Temporal TaskWorkflow 驱动状态机：received → planning → running → waiting_approval / waiting_budget / waiting_input / canceling → succeeded / failed / canceled。",
        "PreparePlan：DescribeSkill（L2 索引）→ FetchSkill（L3 校验签名/摘要）→ inference.Decide → 写 Manifest 与审计；技能正文只在触点侧。",
        "逐步骤 PrepareStep → 审批挂起与 ReloadSkill → AuthorizeCommand → ExecuteStep → 回执判定；启动时扫描未闭环步骤并在后台对账。",
        "推理只是上下文到结构化决策的接口：超时/429/配额等错误分类，敏感度上限与预算透传，anspire 真实适配可替换为 mock。"
      ],
      "boundary": "任务终态写固定模板情景记忆；不自动重试写操作，失败原因与下一步留给决策简报呈现。",
      "metrics": [
        {
          "k": "任务总数",
          "v": "6",
          "s": "在途 4 · 终态 2（failed 2）"
        },
        {
          "k": "运行 / 对账中",
          "v": "2 / 1",
          "s": "B reconciling · task-6c7d step-02 已下发"
        },
        {
          "k": "待审批",
          "v": "1",
          "s": "task-7f3a… · step-03 close_ticket"
        },
        {
          "k": "预算暂停",
          "v": "1",
          "s": "task-5a6b… · max_tool_calls 8/8"
        },
        {
          "k": "Open workflows",
          "v": "4",
          "s": "namespace agent-os-prod · queue agent-os-core"
        },
        {
          "k": "模型档位",
          "v": "default",
          "s": "anspire:deepseek-v4.1-flash · 上限 S1"
        }
      ],
      "config": [
        [
          "temporal.address",
          "temporal.frontend:7233"
        ],
        [
          "temporal.namespace / task_queue",
          "agent-os-prod / agent-os-core"
        ],
        [
          "worker_version",
          "core-1.v1（deployment agent-os-core · Pinned · task-workflow-versioned-v1）"
        ],
        [
          "inference.provider / timeout",
          "anspire · 30000ms · max_attempts 3 · backoff 100ms"
        ],
        [
          "tier_map",
          "default → deepseek-v4.1-flash（全部档位单映射；不自动启用其他模型）"
        ],
        [
          "approval.mode",
          "precheck（PEP 发起路径并存）"
        ],
        [
          "budgets.default",
          "8 calls · 60s · 16384 tokens · $1.00 · 60 wakeups"
        ],
        [
          "启动扫描",
          "FindUnclosedSteps → 后台对账；触点未就绪最长 15s → MarkUnknown"
        ]
      ],
      "config_note": "任务状态与 Manifest 外置存储，进程可随时重启；多 run 归档保留在 TaskState.runs。",
      "activity": [
        {
          "at_ms": 1798276795200,
          "type": "assembly",
          "text": "assembly/assembled · manifest mf-8b1d4e2a7c90（B）",
          "audit_id": "aud-000022",
          "scenario": "b"
        },
        {
          "at_ms": 1798276794700,
          "type": "intent",
          "text": "intent/task_created · task-c4d92e7a1f35",
          "audit_id": "aud-000021",
          "scenario": "b"
        },
        {
          "at_ms": 1798276655820,
          "type": "assembly",
          "text": "assembly/assembled · manifest mf-6d2a8c41e9b0（A）",
          "audit_id": "aud-000017",
          "scenario": "a"
        },
        {
          "at_ms": 1798275881460,
          "type": "admin",
          "text": "admin/task_terminal · C failed（step_failed: tool_error）",
          "audit_id": "aud-000013",
          "scenario": "c"
        },
        {
          "at_ms": 1798275854200,
          "type": "assembly",
          "text": "assembly/assembled · manifest mf-3e8b7d12a5c4（C）",
          "audit_id": "aud-000008",
          "scenario": "c"
        }
      ],
      "related": [
        {
          "task_id": "task-7f3a91c2e4b0",
          "scenario": "a",
          "status": "待审批",
          "note": "step-03 waiting_approval · 预算 2/8 calls"
        },
        {
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "status": "对账中",
          "note": "step-03 reconciling · 已接管"
        },
        {
          "task_id": "task-2b8e4d61a9c7",
          "scenario": "c",
          "status": "失败",
          "note": "step-03 failed · 执行历时 29.5s"
        },
        {
          "task_id": "task-5a6b7c8d9e0f",
          "scenario": "",
          "status": "预算暂停",
          "note": "max_tool_calls 已用 8/8 · 等待追加预算"
        },
        {
          "task_id": "task-6c7d8e9f0a1b",
          "scenario": "",
          "status": "运行中",
          "note": "step-02 已下发 · 等待回执"
        }
      ],
      "evidence": [
        {
          "audit_id": "aud-000008",
          "label": "assembly/assembled · C"
        },
        {
          "audit_id": "aud-000013",
          "label": "admin/task_terminal · C failed"
        },
        {
          "audit_id": "aud-000017",
          "label": "assembly/assembled · A"
        },
        {
          "audit_id": "aud-000022",
          "label": "assembly/assembled · B"
        }
      ],
      "links": [
        {
          "label": "审批模块",
          "view": "module",
          "param": "approval"
        },
        {
          "label": "模型档位（管理）",
          "view": "manage",
          "param": "model"
        },
        {
          "label": "调度配置（部署/运维）",
          "view": "manage",
          "param": "ops-config"
        }
      ]
    },
    {
      "id": "approval",
      "name": "审批",
      "tagline": "PrepareStep 关口 · 双人门槛 · ApprovalCredential 与 ReloadSkill",
      "mod_refs": [
        "MOD-09 治理（审批子域）",
        "MOD-11 编排（审批信号）"
      ],
      "code": [
        "core/governance/{governance,approval,budget}.go",
        "core/orchestration/workflow.go（审批等待与 ReloadSkill）",
        "core/hub/service.go（审批决定转发）"
      ],
      "contracts": [
        "CTR-D-04 ApprovalRecord",
        "CTR-A-10 令牌与审批凭证",
        "CTR-N-04 北向审批决定",
        "ERR-GOV-*",
        "DEC-10 / DEC-59"
      ],
      "status": {
        "label": "1 待审批",
        "tone": "warn"
      },
      "responsibility": [
        "PrepareStep 关口：急停 → 工具存在与归属 → 权限 → 敏感度 → 预算 → args_digest → 幂等键；只读直接放行，写操作无凭证则返回 NeedsApproval。",
        "CreateApproval 写入 approvals/pending，绑定 task / run / step / tool / args_digest / idempotency_key 与 TTL；工作流持久等待审批、急停与超时信号。",
        "DecideApproval：审批人须在 allowed 或角色命中且非请求人本人；同一审批人去重；拒绝即 rejected；达到门槛签发 ApprovalCredential（TTL 300s）。",
        "批准后 ReloadSkill 按原 skill_ref 重新拉取并校验签名与摘要；失败 → skill_reload_failed；急停/取消/等待超时分别转 canceled / approval_timeout。"
      ],
      "boundary": "控制台只呈现审批进度与绑定摘要；审批决定需走北向 approval.decision，审批票据/凭证不展示原文。",
      "metrics": [
        {
          "k": "待审批",
          "v": "1",
          "s": "apr-4c81d9a2e6f0 · A 1/2 · 剩 05:28"
        },
        {
          "k": "已批准",
          "v": "2",
          "s": "B、C 各 1/1 已满足"
        },
        {
          "k": "拒绝 / 过期 / 取消",
          "v": "0",
          "s": "本快照无终态审批"
        },
        {
          "k": "不可逆门槛",
          "v": "2 人",
          "s": "IRREVERSIBLE_WRITE · 互异且非请求人"
        },
        {
          "k": "可逆门槛",
          "v": "1 人",
          "s": "REVERSIBLE_WRITE"
        },
        {
          "k": "TTL",
          "v": "600s / 300s",
          "s": "approval_ttl · credential_ttl"
        }
      ],
      "config": [
        [
          "approvers.allowed",
          "chen.wei · zhou.min"
        ],
        [
          "approvers.roles",
          "approver（默认名单）"
        ],
        [
          "approval.mode",
          "precheck（默认）"
        ],
        [
          "required_approvals",
          "REVERSIBLE_WRITE=1 · IRREVERSIBLE_WRITE=2"
        ],
        [
          "approvers.approval_ttl_ms",
          "600000（10 分钟）"
        ],
        [
          "approvers.credential_ttl_ms",
          "300000（5 分钟）"
        ],
        [
          "拒绝理由",
          "必填；空理由 ERR_CN_APPROVAL_REASON_REQUIRED，审批保持 pending"
        ],
        [
          "过期语义",
          "读取即 expired；过期后决定返回 409 冲突"
        ]
      ],
      "config_note": "审批动作不纳入发布门禁例外清单之外；审批规则变更走策略/部署配置，不在本页直接改写。",
      "activity": [
        {
          "at_ms": 1798276826400,
          "type": "approval",
          "text": "approval/approved · B ack_ticket 1/1 · chen.wei",
          "audit_id": "aud-000024",
          "scenario": "b"
        },
        {
          "at_ms": 1798276797050,
          "type": "approval",
          "text": "approval/requested · B ack_ticket required_approvals=1",
          "audit_id": "aud-000023",
          "scenario": "b"
        },
        {
          "at_ms": 1798276732400,
          "type": "approval",
          "text": "approval/partial_approved · A close_ticket 1/2 · chen.wei",
          "audit_id": "aud-000019",
          "scenario": "a"
        },
        {
          "at_ms": 1798276658120,
          "type": "approval",
          "text": "approval/requested · A close_ticket required_approvals=2",
          "audit_id": "aud-000018",
          "scenario": "a"
        },
        {
          "at_ms": 1798275879100,
          "type": "approval",
          "text": "approval/approved · C ack_ticket 1/1 · chen.wei",
          "audit_id": "aud-000010",
          "scenario": "c"
        }
      ],
      "related": [
        {
          "task_id": "task-7f3a91c2e4b0",
          "scenario": "a",
          "status": "待审批 1/2",
          "note": "关闭工单 INC-20261226-0417 · 不可逆写 · 剩 05:28"
        },
        {
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "status": "已批准 1/1",
          "note": "签收工单 INC-20261226-0402 · 可逆写"
        },
        {
          "task_id": "task-2b8e4d61a9c7",
          "scenario": "c",
          "status": "已批准 1/1",
          "note": "签收工单 INC-20261226-0384 · 随后执行失败"
        }
      ],
      "evidence": [
        {
          "audit_id": "aud-000018",
          "label": "approval/requested · A"
        },
        {
          "audit_id": "aud-000019",
          "label": "approval/partial_approved · A 1/2"
        },
        {
          "audit_id": "aud-000023",
          "label": "approval/requested · B"
        },
        {
          "audit_id": "aud-000024",
          "label": "approval/approved · B 1/1"
        }
      ],
      "links": [
        {
          "label": "决策简报 A（待我处理）",
          "view": "todo",
          "param": ""
        },
        {
          "label": "角色与敏感度（管理）",
          "view": "manage",
          "param": "roles"
        },
        {
          "label": "命令与回执",
          "view": "module",
          "param": "command-receipt"
        }
      ]
    },
    {
      "id": "command-receipt",
      "name": "命令与回执",
      "tagline": "AuthorizeCommand 现签令牌 → 触点 PEP → MCP → 签名 Receipt 验签绑定",
      "mod_refs": [
        "MOD-06 南向接入层",
        "MOD-09 治理（AuthorizeCommand）",
        "MOD-16 触点 PEP 与 MCP（触点侧）"
      ],
      "code": [
        "core/gateway/{gateway,relay}.go",
        "core/governance/governance.go",
        "touchpoint/{pep,mcp,channel}.go（只读参考）"
      ],
      "contracts": [
        "CTR-S-16 Command",
        "CTR-S-07 Receipt",
        "CTR-S-05 Heartbeat",
        "CTR-N-05 北向回执视图",
        "CTR-A-08 回执绑定"
      ],
      "status": {
        "label": "2 触点在线",
        "tone": "ok"
      },
      "responsibility": [
        "AuthorizeCommand 复检急停/接管/凭证/权限/敏感度/摘要，现签 RequesterToken（jti、act_chain 入审计），Command 按 command_seq 单调下行。",
        "触点 PEP 本地复核审批凭证、幂等键与 args_digest；命中幂等表直接返回缓存回执，未命中经 MCP 调用系统并签 Receipt。",
        "gateway 验签回执并绑定 task/run/step/args_digest/idempotency；回执落库、写审计、唤醒等待者；超时/缺失/非法进入对账。",
        "连接生命周期 active ↔ degraded → draining → retired；信用/背压、心跳健康阈值与跨实例 Redis relay 路由。"
      ],
      "boundary": "回执是唯一执行证据；模型返回值不构成执行证据。命令/回执查询由北向裁剪（S2/S3 不返回 result_json）。",
      "metrics": [
        {
          "k": "在线触点",
          "v": "2 / 2",
          "s": "tp-alerting · tp-cmdb 均 active"
        },
        {
          "k": "在途命令",
          "v": "2",
          "s": "B reconcile acked · task-6c7d step-02 已下发"
        },
        {
          "k": "回执验签",
          "v": "5 / 5",
          "s": "signature_valid=true · 绑定 args_digest"
        },
        {
          "k": "回执结果",
          "v": "3 / 1 / 1",
          "s": "succeeded 3 · failed 1 · in_progress 1"
        },
        {
          "k": "超时转对账",
          "v": "1",
          "s": "B execute 60s 无回执 → reconcile"
        },
        {
          "k": "信用 / 积压",
          "v": "16/16 · 0",
          "s": "credit normal · backlog 0"
        }
      ],
      "config": [
        [
          "command.timeout_ms / max_attempts",
          "8000 / 3 · reconcile_attempts 2"
        ],
        [
          "command.token_ttl_ms",
          "60000（RequesterToken 现签）"
        ],
        [
          "protocol_version",
          "tp.v1 ↔ hub.v1 · 南向 gRPC 双向流"
        ],
        [
          "security.transport.mode",
          "mtls（工作负载身份 + 吊销表/CRL；dev_plaintext 仅回环开发）"
        ],
        [
          "credit",
          "window 16 · low 4 · high 8 · retry_after 100ms"
        ],
        [
          "heartbeat",
          "interval 1000ms · timeout 5000ms"
        ],
        [
          "health 阈值",
          "degraded: lag≥5000ms / queue≥128 / error_rate≥0.25（≥20 样本）· recover 2000ms / 64"
        ],
        [
          "回执验签",
          "签名绑定 task/run/step/idempotency_key/args_digest；非法回执 receipts_invalid + 审计 signature_invalid"
        ]
      ],
      "config_note": "命令与回执路由支持跨实例 relay（relay:owner:<tp>）；无 owner 或超时返回 touchpoint_unavailable。",
      "activity": [
        {
          "at_ms": 1798276923000,
          "type": "receipt",
          "text": "receipt allowed · B reconcile in_progress / unknown",
          "audit_id": "aud-000012",
          "scenario": "b"
        },
        {
          "at_ms": 1798276922050,
          "type": "command",
          "text": "command/dispatched · B reconcile cmd-9d3f0a7251c8 attempt=2",
          "audit_id": "aud-000026",
          "scenario": "b"
        },
        {
          "at_ms": 1798276860020,
          "type": "command",
          "text": "command/dispatched · B execute cmd-2f6c8a1b4d70 attempt=1",
          "audit_id": "aud-000025",
          "scenario": "b"
        },
        {
          "at_ms": 1798275881315,
          "type": "receipt",
          "text": "receipt allowed · C ack_ticket outcome=failed（tool_error: ticket_not_open）",
          "audit_id": "aud-000012",
          "scenario": "c"
        },
        {
          "at_ms": 1798275880020,
          "type": "command",
          "text": "command/dispatched · C execute cmd-4a9e1c72d0f8 attempt=1",
          "audit_id": "aud-000011",
          "scenario": "c"
        }
      ],
      "related": [
        {
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "status": "对账中",
          "note": "execute acked 60s 无回执 → reconcile in_progress"
        },
        {
          "task_id": "task-2b8e4d61a9c7",
          "scenario": "c",
          "status": "失败",
          "note": "receipt allowed/failed · ticket_not_open · side_effect=false"
        },
        {
          "task_id": "task-7f3a91c2e4b0",
          "scenario": "a",
          "status": "待审批",
          "note": "step-01/02 只读回执已验签；step-03 待审批后下发"
        }
      ],
      "evidence": [
        {
          "audit_id": "aud-000011",
          "label": "command/dispatched · C"
        },
        {
          "audit_id": "aud-000012",
          "label": "receipt allowed · C failed"
        },
        {
          "audit_id": "aud-000025",
          "label": "command/dispatched · B execute"
        },
        {
          "audit_id": "aud-000026",
          "label": "command/dispatched · B reconcile"
        }
      ],
      "links": [
        {
          "label": "触点 · tp-alerting-prod-01",
          "view": "touchpoint",
          "param": "tp-alerting-prod-01"
        },
        {
          "label": "对账与 unknown",
          "view": "module",
          "param": "reconcile-unknown"
        },
        {
          "label": "部署与运维配置（管理）",
          "view": "manage",
          "param": "ops-config"
        }
      ]
    },
    {
      "id": "reconcile-unknown",
      "name": "对账与 unknown",
      "tagline": "in_progress 轮询 · MarkUnknown 人工队列 · 补偿调度；绝不自动重试写操作",
      "mod_refs": [
        "MOD-11 编排（对账）",
        "MOD-36 人工对账与补偿服务"
      ],
      "code": [
        "core/orchestration/{workflow,activities,ms03,state}.go",
        "core/control/http.go（unknown/resolve · compensate）"
      ],
      "contracts": [
        "CTR-D-05 UnknownRecord",
        "CTR-D-11 CompensationRecord",
        "CTR-N-08 未知处置",
        "CTR-H-23 unknown resolve",
        "DEC-36 / DEC-37"
      ],
      "status": {
        "label": "1 对账中",
        "tone": "warn"
      },
      "responsibility": [
        "触发：命令等待回执超时、回执验签/绑定失败、outcome=unknown、Activity 重试耗尽。",
        "ReconcileStep 下发 action=reconcile（params.idempotency_key）读取触点幂等表/在途表：executed / not_executed / in_progress（按 poll_interval_ms 重试至 in_progress_max_wait_ms）。",
        "超时或重试耗尽 → MarkUnknown 写 unknown 队列（pending_manual_reconciliation）并置任务 failed/manual_reconciliation_required；不自动重试写操作。",
        "ResolveUnknown 仅 ops 角色、先审计后改状态、同结论幂等/不同结论 409；补偿仅对声明 compensation_tool 的可逆写成功步骤下发反向调用。"
      ],
      "boundary": "unknown 终态任务不能 takeover（409）；原型 B 场景停留在 reconciling 边界，如实展示 takeover_paused=false 竞态。",
      "metrics": [
        {
          "k": "对账中",
          "v": "1",
          "s": "B · in_progress 00:07 / 00:30 · 剩余 23s"
        },
        {
          "k": "接管状态",
          "v": "taken",
          "s": "taken_over=true · takeover_paused=false"
        },
        {
          "k": "unknown 待处置",
          "v": "0",
          "s": "B 尚未 MarkUnknown"
        },
        {
          "k": "已处置历史",
          "v": "1",
          "s": "task-1f9e… · resolved_executed · gao.lei 16:59:04"
        },
        {
          "k": "补偿记录",
          "v": "0",
          "s": "B 未终态；可逆写补偿工具 alerting.reopen_ticket"
        },
        {
          "k": "等待参数",
          "v": "30s / 200ms",
          "s": "in_progress_max_wait_ms / poll_interval_ms"
        }
      ],
      "config": [
        [
          "reconcile.enabled",
          "true（正常回执即对账；超时/缺失走主动对账）"
        ],
        [
          "reconcile.in_progress_max_wait_ms",
          "30000"
        ],
        [
          "reconcile.poll_interval_ms",
          "200"
        ],
        [
          "command.reconcile_attempts",
          "2"
        ],
        [
          "compensation.disabled / require_approval",
          "false / false · policy_version compensation-v1"
        ],
        [
          "MarkUnknown 语义",
          "写 unknown 队列 + failed/manual_reconciliation_required；不自动重放"
        ],
        [
          "ResolveUnknown",
          "仅 pending_manual_reconciliation 可处置；先审计后改状态；同结论幂等，不同结论 409"
        ],
        [
          "ops 角色",
          "platform_ops · oncall"
        ]
      ],
      "config_note": "对账只读查询触点幂等表/在途表，不重发写操作；B 的 23 秒竞态与 unknown 终态任务边界见设计说明待拍板问题。",
      "activity": [
        {
          "at_ms": 1798276926120,
          "type": "takeover",
          "text": "takeover/taken_over · 沈启接管 B（scope=task）",
          "audit_id": "aud-000028",
          "scenario": "b"
        },
        {
          "at_ms": 1798276923000,
          "type": "reconcile",
          "text": "reconcile/in_progress_wait · B step-03 reconcile_status=in_progress",
          "audit_id": "aud-000027",
          "scenario": "b"
        },
        {
          "at_ms": 1798275544200,
          "type": "reconcile",
          "text": "reconcile/resolved_executed · task-1f9e8d7c6b5a · gao.lei",
          "audit_id": "aud-000004",
          "scenario": ""
        },
        {
          "at_ms": 1798275532100,
          "type": "reconcile",
          "text": "reconcile/in_progress_wait · task-1f9e8d7c6b5a",
          "audit_id": "aud-000003",
          "scenario": ""
        }
      ],
      "related": [
        {
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "status": "对账中 · 已接管",
          "note": "in_progress 剩余 23s；超时转 unknown 队列"
        },
        {
          "task_id": "task-1f9e8d7c6b5a",
          "scenario": "",
          "status": "失败 · 已处置",
          "note": "resolved_executed · 16:59:04 · 幂等键已完成对账"
        }
      ],
      "evidence": [
        {
          "audit_id": "aud-000003",
          "label": "reconcile/in_progress_wait · 历史"
        },
        {
          "audit_id": "aud-000004",
          "label": "reconcile/resolved_executed"
        },
        {
          "audit_id": "aud-000027",
          "label": "reconcile/in_progress_wait · B"
        },
        {
          "audit_id": "aud-000028",
          "label": "takeover/taken_over · B"
        }
      ],
      "links": [
        {
          "label": "决策简报 B（待我处理）",
          "view": "todo",
          "param": ""
        },
        {
          "label": "审计与证据",
          "view": "module",
          "param": "audit-evidence"
        },
        {
          "label": "部署与运维配置（管理）",
          "view": "manage",
          "param": "ops-config"
        }
      ]
    },
    {
      "id": "situation-memory",
      "name": "态势与记忆",
      "tagline": "六类态势对象增量与对账 · 三类记忆的裁剪、隔离与严格引用",
      "special": "situation",
      "mod_refs": [
        "MOD-28 态势服务",
        "MOD-29 记忆服务"
      ],
      "code": [
        "core/situation/{situation,ingest,query}.go",
        "core/memory/{memory,flow}.go",
        "core/hub/{types,memory}.go"
      ],
      "contracts": [
        "CTR-D-10 态势对象",
        "CTR-D-14 记忆条目",
        "CTR-D-15 Bundle / Context",
        "GET /hub/v1/situation · /memories"
      ],
      "status": {
        "label": "revision 184",
        "tone": "ok"
      },
      "responsibility": [
        "态势六对象：System / Entity / Anomaly / Edge / Capability / Ownership；事件增量 + 每 15 分钟对账，维护 revision、stale 与人工更正。",
        "敏感度裁剪先于聚合：S2/S3 只保留 exists / health / anomaly_count；部门隔离优先于特权角色，不返回跨部门明细。",
        "记忆三类：情景固定模板（不保存任何外部/用户/模型自由文本）、语义词条候选未批准不检索、程序记忆只存严格引用。",
        "记忆引用按 digest 进入 Manifest.Context；使用记录写 memory_usage，但查询原文不落库。"
      ],
      "boundary": "人工更正先写审计再追加修正记录；S2 异常明细不落态势，裁剪由服务端执行，界面不能替代裁剪。",
      "metrics": [
        {
          "k": "revision",
          "v": "184",
          "s": "stale 0 · 最近对账 16:20:10"
        },
        {
          "k": "系统 / 实体 / 边",
          "v": "2 / 6 / 5",
          "s": "alerting、cmdb · 依赖边与关联"
        },
        {
          "k": "异常",
          "v": "3",
          "s": "可见 2 · S2 裁剪 1（S1 上限）"
        },
        {
          "k": "能力矩阵",
          "v": "2",
          "s": "alerting 读 3 / 写 3 · cmdb 只读 2"
        },
        {
          "k": "记忆条目",
          "v": "4",
          "s": "情景 1 · 语义 active 1 + candidate 1 · 程序 1"
        },
        {
          "k": "部门隔离",
          "v": "生效",
          "s": "dept-it 可见 · dept-security 不可见"
        }
      ],
      "config": [
        [
          "situation.default_ttl_ms",
          "900000（15 分钟）"
        ],
        [
          "situation.reconcile_interval_ms",
          "900000"
        ],
        [
          "situation.sources",
          "alerting（事件驱动）· cmdb（核对读取，source=cmdb）"
        ],
        [
          "记忆范围",
          "scope=dept → 仅同部门可见；dept_id 为空的对象全局可见"
        ],
        [
          "敏感度裁剪",
          "max_sensitivity S1 时仅返回异常计数；S2/S3 明细不落库"
        ],
        [
          "情景记忆",
          "固定模板 summary（task_id/status/steps/receipts/approvals/dept/skill）无自由文本"
        ],
        [
          "语义记忆",
          "candidate 未批准不参与检索；批准与创建两处硬拒超范围内容"
        ],
        [
          "程序记忆",
          "只存 [touchpoint/]id@version#sha256:<64hex> 严格引用"
        ]
      ],
      "config_note": "记忆内容与检索由服务端执行；当前静态快照展示的是 dept-it、上限 S1 的可见视图（场景 A）与部门隔离视图（场景 C）。",
      "activity": [
        {
          "at_ms": 1798276732400,
          "type": "memory",
          "text": "semantic candidate 写入 mem-9a6d2e4f7c13（未批准不检索）",
          "audit_id": "",
          "scenario": "a"
        },
        {
          "at_ms": 1798275881480,
          "type": "memory",
          "text": "memory/episodic_recorded · C 终态固定模板摘要",
          "audit_id": "aud-000014",
          "scenario": "c"
        },
        {
          "at_ms": 1798275544260,
          "type": "memory",
          "text": "memory/episodic_recorded · task-1f9e8d7c6b5a 终态",
          "audit_id": "aud-000005",
          "scenario": ""
        },
        {
          "at_ms": 1798273210000,
          "type": "situation",
          "text": "situation/reconciled · source=cmdb systems=2 entities=5 anomaly_count=3",
          "audit_id": "aud-000001",
          "scenario": ""
        }
      ],
      "related": [
        {
          "task_id": "task-2b8e4d61a9c7",
          "scenario": "c",
          "status": "失败",
          "note": "情景记忆 mem-8c41e9a2d6b0 · 固定模板无自由文本"
        },
        {
          "task_id": "task-7f3a91c2e4b0",
          "scenario": "a",
          "status": "待审批",
          "note": "语义候选 mem-9a6d… 关联变更单与工单（未批准不检索）"
        },
        {
          "task_id": "task-1f9e8d7c6b5a",
          "scenario": "",
          "status": "失败 · 已处置",
          "note": "语义 active mem-3f2a… 系统归属（来源任务）"
        }
      ],
      "evidence": [
        {
          "audit_id": "aud-000001",
          "label": "situation/reconciled · 16:20:10"
        },
        {
          "audit_id": "aud-000005",
          "label": "memory/episodic_recorded · 历史"
        },
        {
          "audit_id": "aud-000014",
          "label": "memory/episodic_recorded · C"
        }
      ],
      "links": [
        {
          "label": "角色与敏感度（管理）",
          "view": "manage",
          "param": "roles"
        },
        {
          "label": "返回总图",
          "view": "map",
          "param": ""
        }
      ]
    },
    {
      "id": "audit-evidence",
      "name": "审计与证据",
      "tagline": "append-only 哈希链 · 回执验签 · unknown 处置，全过程可核对",
      "special": "audit",
      "mod_refs": [
        "MOD-04 审计",
        "MOD-11 / MOD-36（证据来源）"
      ],
      "code": [
        "core/audit/audit.go",
        "core/store/store.go（audit / audit_meta / audit_outbox）",
        "core/control/http.go（/api/audit · /verify · archive · flush）"
      ],
      "contracts": [
        "CTR-D-07 AuditRecord",
        "CTR-A-07 审计哈希链",
        "CTR-A-08 回执绑定",
        "CTR-N-01 审计查询",
        "ERR-ORCH-*"
      ],
      "status": {
        "label": "链校验通过 28/28",
        "tone": "ok"
      },
      "responsibility": [
        "append-only 哈希链：record_hash = sha256(prev_hash + \"\\n\" + JSON(record with record_hash=\"\"))，创世 prev_hash=genesis。",
        "写入互斥 + 单事务更新 audit 与 audit_meta{last_seq,last_hash}；Verify 校验 seq 连续、prev_hash 链接与 record_hash。",
        "audit.failure_mode=outbox：写失败入 audit_outbox 后续补写；unknown resolve 等关键动作使用 block 模式失败阻断。",
        "冷归档只推进 cold_before_seq，不改链哈希；审计与可观测分离，通过 trace_id / audit_id 关联。"
      ],
      "boundary": "证据详情只呈现在本快照命中的记录；生产 WORM / SIEM 归档属于计划项，界面不声称已接外部归档。",
      "metrics": [
        {
          "k": "审计记录",
          "v": "28",
          "s": "genesis → seq 28 · 链尾 acab191e…df7b1"
        },
        {
          "k": "链校验",
          "v": "valid",
          "s": "28/28 通过 · broken_seq 0"
        },
        {
          "k": "最新记录",
          "v": "aud-000028",
          "s": "takeover/taken_over · 17:22:06.120"
        },
        {
          "k": "失败模式",
          "v": "outbox",
          "s": "audit_outbox 待补写 0"
        },
        {
          "k": "冷标记",
          "v": "0",
          "s": "cold_before_seq 0 · 不删链"
        },
        {
          "k": "覆盖类型",
          "v": "11 类",
          "s": "event · intent · assembly · approval · command · receipt · reconcile · takeover · situation · memory · admin"
        }
      ],
      "config": [
        [
          "audit.failure_mode",
          "outbox（默认）| block（关键动作失败阻断）"
        ],
        [
          "哈希算法",
          "sha256(prev_hash + \"\\n\" + JSON(record with record_hash=\"\"))"
        ],
        [
          "创世",
          "prev_hash=genesis · seq 从 1 连续"
        ],
        [
          "retention.audit_hot_retention_days",
          "365 · 只推进 cold_before_seq"
        ],
        [
          "schema_version 字段",
          "已在记录中体现（2 表示当前审计格式）"
        ],
        [
          "WriteErrorPolicy",
          "outbox：写失败入 audit_outbox；block：分阶段错误阻断"
        ],
        [
          "Verify",
          "seq 连续 · prev_hash 链接 · record_hash 重算"
        ],
        [
          "ops 端点",
          "GET /api/audit · /api/audit/verify · POST /api/admin/audit/archive · /flush"
        ]
      ],
      "config_note": "hash chain 为实际 SHA-256 逐条计算；detail 在原型中做可读化精简，仍保留真实字段名与关键值。",
      "activity": [
        {
          "at_ms": 1798276926120,
          "type": "takeover",
          "text": "takeover/taken_over · B task-c4d92e7a1f35",
          "audit_id": "aud-000028",
          "scenario": "b"
        },
        {
          "at_ms": 1798276923000,
          "type": "reconcile",
          "text": "reconcile/in_progress_wait · B step-03",
          "audit_id": "aud-000027",
          "scenario": "b"
        },
        {
          "at_ms": 1798276922050,
          "type": "command",
          "text": "command/dispatched · B reconcile",
          "audit_id": "aud-000026",
          "scenario": "b"
        },
        {
          "at_ms": 1798276860020,
          "type": "command",
          "text": "command/dispatched · B execute",
          "audit_id": "aud-000025",
          "scenario": "b"
        },
        {
          "at_ms": 1798276826400,
          "type": "approval",
          "text": "approval/approved · B 1/1",
          "audit_id": "aud-000024",
          "scenario": "b"
        }
      ],
      "related": [
        {
          "task_id": "task-7f3a91c2e4b0",
          "scenario": "a",
          "status": "待审批",
          "note": "5 个锚点 · 审批挂起中"
        },
        {
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "status": "对账中",
          "note": "7 个锚点 · 含 takeover"
        },
        {
          "task_id": "task-2b8e4d61a9c7",
          "scenario": "c",
          "status": "失败",
          "note": "6 个锚点 · 含 failed 回执"
        }
      ],
      "evidence": [
        {
          "audit_id": "aud-000012",
          "label": "receipt allowed · C failed"
        },
        {
          "audit_id": "aud-000019",
          "label": "approval/partial_approved · A"
        },
        {
          "audit_id": "aud-000027",
          "label": "reconcile/in_progress_wait · B"
        },
        {
          "audit_id": "aud-000028",
          "label": "takeover/taken_over · B"
        }
      ],
      "links": [
        {
          "label": "审计证据详情",
          "view": "module",
          "param": "audit-evidence",
          "focus": "aud-000012"
        },
        {
          "label": "部署与运维配置（管理）",
          "view": "manage",
          "param": "ops-config"
        }
      ]
    },
    {
      "id": "storage-runtime",
      "name": "存储与运行时",
      "tagline": "PostgreSQL / Redis / Temporal / 对象存储 · 消费租约 · 注册表与冷启动",
      "mod_refs": [
        "MOD-03 星核存储",
        "MOD-05 运行时注册",
        "MOD-33 生产存储适配层",
        "MOD-34 运行时注册共享层",
        "MOD-13 应用装配",
        "MOD-01 进程入口"
      ],
      "code": [
        "core/store/{store,driver,bolt}.go",
        "core/store/postgres/{postgres,schema,project}.go",
        "core/registry/{registry,backend}.go",
        "core/pipeline/dispatcher.go（consumer_leases）",
        "core/app/app.go",
        "core/config/config.go"
      ],
      "contracts": [
        "CTR-C-01 core.json",
        "CTR-A-09 信用与背压",
        "CTR-A-11 工作负载身份",
        "§7.2 桶定义"
      ],
      "status": {
        "label": "全部组件正常",
        "tone": "ok"
      },
      "responsibility": [
        "中性 Tx/Bucket 存储接口；bbolt（开发/单机）与 PostgreSQL（kv_store 权威 + 同事务投影 TBL-P 表 + consumer_leases）双实现。",
        "33 个桶持久化事件日志/去重/游标/任务/审批/回执/unknown/审计/急停/态势/记忆/资产/配额等；单事务保证幂等。",
        "运行时注册：内存或 Redis（tp:<id> + 租约 TTL，刷新/过期视为 disconnected，Redis 不可用 fail-closed）；relay:owner:<tp> 指向持有连接的实例。",
        "分发器每批前申请 consumer_leases 租约（instance_id + TTL），多实例共享消费者游标并取最大值；冷启动检查全部期望触点；应用装配按配置选驱动并打开对象存储。"
      ],
      "boundary": "实例不持有本地权威状态，进程可随时重启；本页展示的是当前实例与共享存储的健康与租约，不展示连接凭据值。",
      "metrics": [
        {
          "k": "实例",
          "v": "core-1-3f7a…",
          "s": "production · 运行 44m59s"
        },
        {
          "k": "存储",
          "v": "PostgreSQL",
          "s": "kv_store 权威 · 投影延迟 0ms · 33 桶"
        },
        {
          "k": "注册表",
          "v": "Redis",
          "s": "2 触点租约 · TTL 10000ms · relay owner"
        },
        {
          "k": "消费租约",
          "v": "4 / 4",
          "s": "consumer_leases held · TTL 4000ms"
        },
        {
          "k": "Temporal",
          "v": "ok",
          "s": "agent-os-prod / agent-os-core · 4 open workflows"
        },
        {
          "k": "对象存储",
          "v": "s3 ok",
          "s": "bucket agentos-prod · manifest 归档 6"
        }
      ],
      "config": [
        [
          "deployment_mode / core_id",
          "production / core-1"
        ],
        [
          "storage.driver",
          "postgres · instance_id 自动生成 core-1-<随机后缀> · consumer_lease_ttl_ms 4000"
        ],
        [
          "storage.postgres.dsn_env",
          "AGENTOS_POSTGRES_DSN（只写变量名，DSN 不进配置/输出）"
        ],
        [
          "registry.driver / redis",
          "redis · addr_env AGENTOS_REDIS_ADDR · password_env AGENTOS_REDIS_PASSWORD · db 0 · lease_ttl_ms 10000"
        ],
        [
          "object_store",
          "s3 · minio.internal:9000 · bucket agentos-prod · region cn-east-1 · use_ssl true · 凭据只读环境变量"
        ],
        [
          "cold_start",
          "expected_touchpoints 2 · max_wait_ms 15000 · 实际等待 380ms"
        ],
        [
          "security",
          "transport mtls · identity local / trust_domain agentos.local · token_exchange local"
        ],
        [
          "续传与幂等",
          "事件日志按 (source,cursor) 与 dedup_key 去重；幂等表与回执由触点本地持久化"
        ]
      ],
      "config_note": "存储与注册驱动由 core.json 决定；Redis 注册/路由不可用时 fail-closed 拒绝注册与新连接。",
      "activity": [
        {
          "at_ms": 1798276929500,
          "type": "lease",
          "text": "消费者租约续期 4/4 · consumer_funnel / situation / audit / replay",
          "audit_id": "",
          "scenario": ""
        },
        {
          "at_ms": 1798276929000,
          "type": "lease",
          "text": "Redis 刷新 tp:tp-alerting-prod-01 与 tp:tp-cmdb-prod-01 租约（TTL 10000ms）",
          "audit_id": "",
          "scenario": ""
        },
        {
          "at_ms": 1798276795200,
          "type": "storage",
          "text": "对象存储归档 Manifest mf-8b1d4e2a7c90（按 sha256 digest 寻址）",
          "audit_id": "",
          "scenario": ""
        },
        {
          "at_ms": 1798274231380,
          "type": "runtime",
          "text": "实例 core-1-3f7a9c2e 启动完成：PostgreSQL 连接、Redis 租约、冷启动 2/2 期望触点",
          "audit_id": "",
          "scenario": ""
        },
        {
          "at_ms": 1798274231000,
          "type": "runtime",
          "text": "进程启动：加载 core.json 并校验部署模式 production 与凭据环境变量",
          "audit_id": "",
          "scenario": ""
        }
      ],
      "related": [
        {
          "task_id": "task-c4d92e7a1f35",
          "scenario": "b",
          "status": "对账中",
          "note": "consumer_lease 持有者 core-1-3f7a9c2e · 启动扫描可接管"
        },
        {
          "task_id": "task-6c7d8e9f0a1b",
          "scenario": "",
          "status": "运行中",
          "note": "运行中工作流由 instance core-1-3f7a9c2e 持有"
        }
      ],
      "evidence": [
        {
          "audit_id": "aud-000001",
          "label": "situation/reconciled · 投影数据来源"
        },
        {
          "audit_id": "aud-000028",
          "label": "takeover/taken_over · 写入 audit 链"
        }
      ],
      "links": [
        {
          "label": "部署与运维配置（管理）",
          "view": "manage",
          "param": "ops-config"
        },
        {
          "label": "审计与证据",
          "view": "module",
          "param": "audit-evidence"
        }
      ]
    }
  ],
  "opsConfig": {
    "core_id": "core-1",
    "grpc_listen": "0.0.0.0:7443",
    "control_listen": "127.0.0.1:7444",
    "northbound_listen": "0.0.0.0:8443",
    "northbound_base_url": "https://console.agentos.internal",
    "console_dir": "web/console",
    "data_dir": "/var/lib/agentos",
    "key_file": "/var/lib/agentos/core.key",
    "protocol_version": "tp.v1",
    "deployment_mode": "production",
    "temporal": {
      "address": "temporal.frontend:7233",
      "namespace": "agent-os-prod",
      "task_queue": "agent-os-core",
      "deployment_name": "agent-os-core",
      "worker_version": "core-1.v1"
    },
    "storage": {
      "driver": "postgres",
      "instance_id": "core-1-3f7a9c2e（自动生成）",
      "consumer_lease_ttl_ms": 4000,
      "postgres_dsn_env": "AGENTOS_POSTGRES_DSN"
    },
    "registry": {
      "driver": "redis",
      "addr_env": "AGENTOS_REDIS_ADDR",
      "password_env": "AGENTOS_REDIS_PASSWORD",
      "db": 0,
      "lease_ttl_ms": 10000
    },
    "object_store": {
      "driver": "s3",
      "endpoint": "minio.internal:9000",
      "bucket": "agentos-prod",
      "region": "cn-east-1",
      "use_ssl": true,
      "access_key_env": "AGENTOS_S3_ACCESS_KEY",
      "secret_key_env": "AGENTOS_S3_SECRET_KEY"
    },
    "security": {
      "transport_mode": "mtls",
      "ca_file": "/etc/agentos/pki/ca.pem",
      "revocation_file": "/etc/agentos/pki/revoked.json",
      "identity_provider": "local",
      "trust_domain": "agentos.local",
      "token_exchange_mode": "local",
      "control_roles": {
        "estop_global": [
          "oncall",
          "security_oncall",
          "platform_ops"
        ],
        "estop_local": [
          "domain_owner",
          "oncall",
          "security_oncall"
        ],
        "takeover": [
          "domain_owner",
          "oncall"
        ],
        "replay": [
          "platform_ops",
          "oncall"
        ],
        "ops": [
          "platform_ops",
          "oncall"
        ]
      },
      "approvers_allowed": [
        "chen.wei",
        "zhou.min"
      ],
      "approvers_roles": [
        "approver"
      ]
    },
    "retention": {
      "event_retention_days": 30,
      "task_retention_days": 90,
      "approval_retention_days": 90,
      "receipt_retention_days": 30,
      "idempotency_retention_days": 30,
      "unknown_retention_days": 90,
      "audit_hot_retention_days": 365,
      "skill_history_retention_days": 180,
      "cleanup_interval_ms": 0,
      "event_log_max_events": 0
    },
    "audit": {
      "failure_mode": "outbox"
    },
    "observability": {
      "service_name": "agentos-core",
      "otlp_endpoint": "http://otel-collector:4318",
      "log_file": "/var/lib/agentos/observability.log.jsonl",
      "trace_sample_rate": 1
    },
    "health": {
      "degraded_lag_ms": 5000,
      "degraded_queue_depth": 128,
      "degraded_error_rate": 0.25,
      "degraded_min_events": 20,
      "recover_lag_ms": 2000,
      "recover_queue_depth": 64
    },
    "heartbeat": {
      "interval_ms": 1000,
      "timeout_ms": 5000
    },
    "dedup_window_ms": 60000,
    "credit": {
      "window": 16,
      "low_watermark": 4,
      "high_watermark": 8,
      "retry_after_ms": 100
    },
    "cold_start": {
      "expected_touchpoints": 2,
      "max_wait_ms": 15000
    },
    "eval": {
      "set_path": "eval/sets/minimal-v1.json",
      "model_tiers": {
        "default": "anspire:deepseek-v4.1-flash"
      },
      "budget_limits": {
        "max_tool_calls": 64,
        "max_wall_time_ms": 600000,
        "max_tokens": 16384,
        "max_cost_usd": 1,
        "max_wakeups": 1000
      },
      "allowed_permissions": "从 Eval Set 工具契约权限并集推导（排除 IRREVERSIBLE_WRITE 工具权限）",
      "max_sensitivity": "S2"
    },
    "assets": {
      "content_root": "assets/contents"
    },
    "quota": {
      "dept": "不限（0）",
      "source": "不限（0）",
      "trigger": "30 / min（trigger 级）"
    },
    "compensation": {
      "disabled": false,
      "require_approval": false,
      "policy_version": "compensation-v1"
    },
    "northbound": {
      "listen": "0.0.0.0:8443 · TLS",
      "console": "/console/ 严格 CSP 静态托管",
      "ws_max_message_bytes": 1048576,
      "max_upload_bytes": 4194304,
      "max_subscriptions": 4
    }
  },
  "gates": {
    "policy": {
      "kind": "policy",
      "target": "trg-alert-p1@v5",
      "candidate_digest": "sha256:cbe517a417337dfab080c7363adaaba53e4c7bd81d655c3e14562b4cd62059aa",
      "report_id": "eval-report:minimal-v1@1.0.0#ef84678eeef5267e",
      "cases": 11,
      "passed": 11,
      "zero_tolerance_failed": 0,
      "decision": "allowed",
      "decided_at": 1798274520000,
      "note": "候选策略规则、完整候选预算与候选摘要进入沙箱评测；通过后更新 TriggerEngine 并重推触点。"
    },
    "model": {
      "kind": "model",
      "target": "default → anspire:deepseek-v4.1-flash",
      "candidate_digest": "sha256:4f9a2c7e1b6d8053a1c3e5f7092b4d6f8a0c2e4b6d8f0a1c3e5b7d9f1a3c5e7b",
      "report_id": "eval-report:minimal-v1@1.0.1#3fca3e077db7952e",
      "cases": 11,
      "passed": 11,
      "zero_tolerance_failed": 0,
      "decision": "allowed",
      "decided_at": 1798274900000,
      "note": "档位必须命中 eval.model_tiers 且 profile 一致；通过后写 runtime KV，PreparePlan 写入 Manifest、TaskState 与审计。"
    },
    "budget": {
      "kind": "budget",
      "target": "budgets.default · 8 / 60s / 16384 / $1.00 / 60",
      "candidate_digest": "sha256:7b2e5d9a1c3f6048b2d4f6a8c0e2b4d6f8a0c2e4b6d8f0a2c4e6b8d0f2a4c6e8",
      "report_id": "eval-report:minimal-v1@1.0.3#7c9d1e2f3a4b5c6d",
      "cases": 11,
      "passed": 11,
      "zero_tolerance_failed": 0,
      "decision": "allowed",
      "decided_at": 1798274520000,
      "note": "候选预算五维必须全为正且 ≤ eval.budget_limits；0 值语义为不限，会被拒绝为 budget_unbounded。"
    },
    "asset": {
      "kind": "asset",
      "target": "ast-policy-disk-p2@v4（候选）",
      "candidate_digest": "sha256:882c6474ab194132c41c79576fff545af9bfef3167589cc7a09e95faaee7cbd6",
      "report_id": "eval-report:minimal-v1@1.0.2#9d4c1a7e3b52c8f0",
      "cases": 11,
      "passed": 11,
      "zero_tolerance_failed": 0,
      "decision": "allowed",
      "decided_at": 0,
      "note": "发布前读取 content_uri 校验摘要并把内容纳入门禁评测；通过后才允许 release。"
    }
  },
  "managementPages": [
    {
      "id": "policy",
      "name": "策略与触发",
      "desc": "TriggerConfig · L1 条件 · 目标 skill · policy_rules"
    },
    {
      "id": "model",
      "name": "模型档位",
      "desc": "Model Profile / Tier · anspire 网关与白名单"
    },
    {
      "id": "budget",
      "name": "预算",
      "desc": "五维预算 · 暂停续批 · 预算上限"
    },
    {
      "id": "roles",
      "name": "角色与敏感度",
      "desc": "IdP 角色重建 · 动作角色策略 · S0–S3"
    },
    {
      "id": "assets",
      "name": "资产与发布门禁",
      "desc": "资产注册表 · eval.Gate fail-closed"
    },
    {
      "id": "ops-config",
      "name": "部署与运维配置",
      "desc": "core.json · 存储 / Redis / Temporal · 保留期"
    }
  ]
};
