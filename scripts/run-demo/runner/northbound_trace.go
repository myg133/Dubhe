package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/shared/identity"
)

func (d *demo) northboundTrace() (string, error) {
	if d.idpSigner == nil {
		return "", errors.New("local idp signer unavailable")
	}
	resp, code, err := d.demoAPI("POST", "/api/alerts", map[string]any{
		"title": "北向意图演示工单", "severity": 4, "service": "checkout-api",
	})
	if err != nil || (code != 200 && code != 201) {
		return "", fmt.Errorf("create P4 alert for northbound intent failed (code=%d): %v", code, err)
	}
	alertID := asStr(asMap(resp["alert"])["id"])
	ticketID := asStr(asMap(resp["ticket"])["id"])
	traceID := strings.ReplaceAll(uuid.NewString(), "-", "")
	spanID := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	traceparent := "00-" + traceID + "-" + spanID + "-01"
	mint := func(subject, dept string, roles, scope []string, maxSens string) (string, error) {
		return d.idpSigner.Sign(identity.Claims{
			Issuer: "agentos-local-idp", Subject: subject, Audience: []string{"agentos"},
			ExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
			DeptID:    dept, Roles: roles, Scope: scope, MaxSensitivity: maxSens,
			JTI: "jti-north-" + subject + "-" + uuid.NewString()[:8],
		})
	}
	reqToken, err := mint("north-alice", "it-ops", []string{"requester"}, []string{"alerting.read", "alerting.ticket.ack"}, "S1")
	if err != nil {
		return traceID, err
	}
	intentBody := map[string]any{
		"text":            "处置北向意图：确认工单 " + ticketID,
		"idempotency_key": "north-" + uuid.NewString()[:8],
		"task_hint": map[string]any{
			"skill_id": "alert-triage", "touchpoint_id": "tp-demo",
			"context": map[string]any{"alert_id": alertID, "ticket_id": ticketID},
		},
	}
	intentResp, intentCode, err := d.doJSON("POST", "http://"+d.northAddr+"/hub/v1/intents", intentBody, map[string]string{
		"Authorization": "Bearer " + reqToken, "traceparent": traceparent,
	})
	if err != nil || intentCode != 200 {
		return traceID, fmt.Errorf("northbound intent failed (code=%d): %v %v", intentCode, err, intentResp)
	}
	taskID := asStr(intentResp["task_id"])
	if taskID == "" {
		return traceID, fmt.Errorf("northbound intent returned empty task_id: %v", intentResp)
	}
	if err := waitFor(20*time.Second, 150*time.Millisecond, "northbound task waiting approval", func() (bool, error) {
		m, c, e := d.api("GET", "/api/tasks/"+taskID, nil)
		if e != nil || c != 200 {
			return false, nil
		}
		if asStr(m["status"]) == "waiting_approval" {
			return true, nil
		}
		if asStr(m["status"]) == "failed" {
			return false, fmt.Errorf("northbound task failed early: %s", asStr(m["reason"]))
		}
		return false, nil
	}); err != nil {
		return traceID, err
	}
	var approval map[string]any
	if err := waitFor(10*time.Second, 100*time.Millisecond, "northbound task approval pending", func() (bool, error) {
		approvals, c, e := d.api("GET", "/api/approvals?status=pending", nil)
		if e != nil || c != 200 {
			return false, nil
		}
		for _, it := range asList(approvals["approvals"]) {
			am := asMap(it)
			if asStr(am["task_id"]) == taskID {
				approval = am
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		return traceID, err
	}
	approvalID := asStr(approval["approval_id"])
	argsDigest := asStr(approval["args_digest"])
	approverToken, err := mint("oncall-lead", "it-ops", []string{"approver"}, []string{"alerting.read", "alerting.ticket.ack"}, "S1")
	if err != nil {
		return traceID, err
	}
	decResp, decCode, err := d.doJSON("POST", "http://"+d.northAddr+"/hub/v1/approvals/"+approvalID+"/decision", map[string]any{
		"args_digest": argsDigest, "decision": "approved", "comment": "北向演示审批",
	}, map[string]string{
		"Authorization": "Bearer " + approverToken, "traceparent": traceparent,
	})
	if err != nil || decCode != 200 || asStr(decResp["status"]) != "approved" {
		return traceID, fmt.Errorf("northbound approval failed (code=%d): %v %v", decCode, err, decResp)
	}
	if err := waitFor(25*time.Second, 150*time.Millisecond, "northbound task succeeded", func() (bool, error) {
		m, c, e := d.api("GET", "/api/tasks/"+taskID, nil)
		if e != nil || c != 200 {
			return false, nil
		}
		if asStr(m["status"]) == "succeeded" {
			return true, nil
		}
		if asStr(m["status"]) == "failed" {
			return false, fmt.Errorf("northbound task failed: %s", asStr(m["reason"]))
		}
		return false, nil
	}); err != nil {
		return traceID, err
	}
	tk, _, _ := d.demoAPI("GET", "/api/tickets/"+ticketID, nil)
	if asStr(tk["status"]) != "acknowledged" || len(asList(tk["actions"])) != 1 {
		return traceID, fmt.Errorf("northbound ticket %s unexpected: status=%s actions=%d", ticketID, asStr(tk["status"]), len(asList(tk["actions"])))
	}
	info("北向入口 POST /hub/v1/intents（Bearer IdP 令牌，traceparent 头）→ 任务 %s → 北向审批 %s → 工单 %s status=%s actions=%d",
		taskID, approvalID, ticketID, asStr(tk["status"]), len(asList(tk["actions"])))
	return traceID, nil
}
