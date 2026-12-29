package bridge

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"agentos/shared/sign"
)

func certPinnedClient(timeout time.Duration, certFP string) *http.Client {
	tlsCfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}
	tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return errors.New("peer presented no certificate")
		}
		if strings.TrimSpace(certFP) == "" {
			return errors.New("invite code carries no certificate fingerprint")
		}
		if CertFingerprint(rawCerts[0]) != certFP {
			return errors.New("peer certificate fingerprint mismatch")
		}
		return nil
	}
	return &http.Client{Timeout: timeout, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
}

func (b *Bridge) postJoinJSON(client *http.Client, endpoint, path string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(b.ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var be BridgeError
		_ = json.Unmarshal(data, &be)
		if be.Code == "" {
			be.Code = ErrInternal
		}
		if be.Message == "" {
			be.Message = strings.TrimSpace(string(data))
		}
		return &remoteError{Status: resp.StatusCode, Code: be.Code, Message: truncate(be.Message, 240)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode %s response: %w", path, err)
	}
	return nil
}

func (b *Bridge) StartJoin(actor string, in JoinStartInput) (map[string]any, error) {
	in.Endpoint = strings.TrimRight(strings.TrimSpace(in.Endpoint), "/")
	in.InviteCode = strings.TrimSpace(in.InviteCode)
	in.Note = strings.TrimSpace(in.Note)
	in.OriginEndpoint = strings.TrimRight(strings.TrimSpace(in.OriginEndpoint), "/")
	if !validEndpointURL(in.Endpoint, b.bc, b.cfg) {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "endpoint must be a valid http(s) URL")
	}
	payload, perr := ParseInviteCode(in.InviteCode)
	if perr != nil {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "invite code is malformed")
	}
	depts := normalizeDepts(in.AllowedDepts)
	if len(depts) == 0 || len(depts) > 20 {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "allowed_depts must contain 1-20 entries")
	}
	for _, d := range depts {
		if !validDeptToken(d) {
			return nil, adminErr(http.StatusBadRequest, "bad_request", "allowed_depts contains invalid department identifier")
		}
	}
	maxSens := strings.ToUpper(strings.TrimSpace(in.MaxSensitivity))
	if maxSens == "" {
		maxSens = b.bc.MaxSensitivity
	}
	if !validSensitivityValue(maxSens) {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "max_sensitivity must be S0, S1, S2 or S3")
	}
	if len(in.Note) > 512 {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "note is too long")
	}
	if in.OriginEndpoint == "" {
		in.OriginEndpoint = strings.TrimRight(strings.TrimSpace(b.cfg.NorthboundBaseURL), "/")
	}
	if !validEndpointURL(in.OriginEndpoint, b.bc, b.cfg) {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "origin endpoint is not configured; set northbound_base_url or pass origin_endpoint")
	}
	u, _ := url.Parse(in.Endpoint)
	if strings.EqualFold(u.Scheme, "https") && strings.TrimSpace(payload.CertFP) == "" {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "invite code carries no certificate fingerprint for https endpoint")
	}
	client := certPinnedClient(time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond+2*time.Second, payload.CertFP)
	reqBody := JoinRequestBody{
		ProtocolVersion: ProtocolVersion, InviteCode: in.InviteCode,
		OriginCoreID: strings.TrimSpace(b.cfg.CoreID), OriginBridgeID: b.bc.BridgeID,
		OriginEndpoint: in.OriginEndpoint, OriginPublicKey: sign.EncodePublicKey(b.PublicKey()),
		OriginCAPEM: b.transportCAPEM(), AllowedDepts: depts, MaxSensitivity: maxSens,
		Note: in.Note, Requester: actor,
	}
	var resp JoinRequestResponse
	if err := b.postJoinJSON(client, in.Endpoint, "/hub/v1/bridge/join/request", reqBody, &resp); err != nil {
		msg := err.Error()
		var re *remoteError
		if errors.As(err, &re) {
			status := http.StatusBadGateway
			switch re.Status {
			case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict, http.StatusTooManyRequests:
				status = re.Status
				if status == http.StatusUnauthorized || status == http.StatusForbidden {
					status = http.StatusBadRequest
				}
			}
			return nil, &AdminError{Status: status, Code: "peer_rejected", Message: "peer rejected join request: " + re.Message}
		}
		return nil, adminErr(http.StatusBadGateway, "peer_unreachable", "cannot reach peer stargate: "+truncate(msg, 200))
	}
	if !resp.Accepted || strings.TrimSpace(resp.RequestID) == "" || strings.TrimSpace(resp.PollToken) == "" {
		return nil, adminErr(http.StatusBadGateway, "bad_response", "peer returned an invalid join response")
	}
	nowMs := b.nowMs()
	rec := joinOutRecord{
		RequestID: resp.RequestID, PollToken: resp.PollToken, Endpoint: in.Endpoint,
		CertFP: payload.CertFP, InviteID: payload.ID, AllowedDepts: depts, MaxSensitivity: maxSens,
		Note: in.Note, OriginEndpoint: in.OriginEndpoint, RequestedBy: actor,
		Status: JoinStatePending, CreatedAtMs: nowMs, UpdatedAtMs: nowMs,
	}
	if perr2 := b.kvPutJSON(joinOutKey(rec.RequestID), rec); perr2 != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist join request failed")
	}
	b.auditAdmin(actor, "bridge_join_started", map[string]string{
		"request_id": rec.RequestID, "invite_id": rec.InviteID, "endpoint": rec.Endpoint,
		"allowed_depts": strings.Join(depts, ","), "max_sensitivity": maxSens,
	})
	return map[string]any{
		"ok": true, "request_id": rec.RequestID, "status": JoinStatePending,
		"invite_id": rec.InviteID, "endpoint": rec.Endpoint,
		"allowed_depts": rec.AllowedDepts, "max_sensitivity": rec.MaxSensitivity,
		"created_at_ms": rec.CreatedAtMs,
	}, nil
}

func (b *Bridge) runJoinPoller() {
	interval := time.Duration(b.bc.PollIntervalMs) * time.Millisecond
	if interval < 300*time.Millisecond {
		interval = 300 * time.Millisecond
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-b.ctx.Done():
			return
		case <-tick.C:
		}
		b.pollJoinsOnce()
	}
}

func (b *Bridge) pollJoinsOnce() {
	for _, raw := range b.kvList("bridge:join_out:") {
		var rec joinOutRecord
		if json.Unmarshal([]byte(raw), &rec) != nil || rec.Status != JoinStatePending {
			continue
		}
		b.pollJoinOnce(&rec)
	}
}

func (b *Bridge) pollJoinOnce(rec *joinOutRecord) {
	client := certPinnedClient(time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond+2*time.Second, rec.CertFP)
	var resp JoinStatusResponse
	err := b.postJoinJSON(client, rec.Endpoint, "/hub/v1/bridge/join/status", JoinStatusQuery{RequestID: rec.RequestID, PollToken: rec.PollToken}, &resp)
	if err != nil {
		reason := truncate(err.Error(), 160)
		var re *remoteError
		if errors.As(err, &re) && re.Code == ErrJoinNotFound {
			rec.Status = JoinStateRejected
			rec.Reason = "request_not_found"
			rec.UpdatedAtMs = b.nowMs()
			_ = b.kvPutJSON(joinOutKey(rec.RequestID), *rec)
			b.auditAdmin(rec.RequestedBy, "bridge_join_rejected", map[string]string{"request_id": rec.RequestID, "reason": "request_not_found"})
			return
		}
		if rec.LastError != reason {
			rec.LastError = reason
			rec.UpdatedAtMs = b.nowMs()
			_ = b.kvPutJSON(joinOutKey(rec.RequestID), *rec)
		}
		return
	}
	switch resp.Status {
	case JoinStatePending:
		if rec.LastError != "" {
			rec.LastError = ""
			rec.UpdatedAtMs = b.nowMs()
			_ = b.kvPutJSON(joinOutKey(rec.RequestID), *rec)
		}
	case JoinStateApproved:
		if aerr := b.applyApprovedJoin(rec, resp); aerr != nil {
			reason := truncate(aerr.Error(), 160)
			if rec.LastError != reason {
				rec.LastError = reason
				rec.UpdatedAtMs = b.nowMs()
				_ = b.kvPutJSON(joinOutKey(rec.RequestID), *rec)
			}
		}
	case JoinStateRejected:
		rec.Status = JoinStateRejected
		rec.Reason = resp.Reason
		rec.LastError = ""
		rec.UpdatedAtMs = b.nowMs()
		_ = b.kvPutJSON(joinOutKey(rec.RequestID), *rec)
		b.auditAdmin(rec.RequestedBy, "bridge_join_rejected", map[string]string{
			"request_id": rec.RequestID, "invite_id": rec.InviteID, "reason": truncate(resp.Reason, 160),
		})
	}
}

func (b *Bridge) applyApprovedJoin(rec *joinOutRecord, resp JoinStatusResponse) error {
	if strings.TrimSpace(resp.PeerBridgeID) == "" || strings.TrimSpace(resp.PeerPublicKey) == "" {
		return errors.New("approved response missing peer identity")
	}
	en := true
	spec := PeerSpec{
		PeerID: resp.PeerBridgeID, CoreID: resp.PeerCoreID, Endpoint: rec.Endpoint,
		PublicKey: resp.PeerPublicKey, AllowedDepts: resp.AllowedDepts, MaxSensitivity: resp.MaxSensitivity,
		Note: rec.Note, Enabled: &en,
	}
	if len(spec.AllowedDepts) == 0 {
		spec.AllowedDepts = rec.AllowedDepts
	}
	if strings.TrimSpace(spec.MaxSensitivity) == "" {
		spec.MaxSensitivity = rec.MaxSensitivity
	}
	if strings.TrimSpace(resp.PeerCAPEM) != "" {
		if perr := validateCertPEM([]byte(resp.PeerCAPEM)); perr != nil {
			return errors.New("peer ca pem invalid")
		}
		path, werr := b.writePeerCAFile(spec.PeerID, []byte(resp.PeerCAPEM))
		if werr != nil {
			return werr
		}
		spec.CAFile = path
	} else {
		_ = os.Remove(b.peerCAPath(spec.PeerID))
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	extra := map[string]string{"join_request_id": rec.RequestID}
	if b.peerByID(spec.PeerID) == nil {
		if _, aerr := b.addPeerLocked(rec.RequestedBy, spec, PeerOriginInvite, rec.RequestID, extra); aerr != nil {
			return aerr
		}
	} else {
		patch := PeerPatch{
			CoreID: &spec.CoreID, Endpoint: &spec.Endpoint, PublicKey: &spec.PublicKey, CAFile: &spec.CAFile,
			AllowedDepts: &spec.AllowedDepts, MaxSensitivity: &spec.MaxSensitivity, Note: &spec.Note, Enabled: &en,
		}
		if _, uerr := b.updatePeerLocked(rec.RequestedBy, spec.PeerID, patch, extra); uerr != nil {
			return uerr
		}
	}
	rec.Status = JoinStateApproved
	rec.PeerID = spec.PeerID
	rec.CoreID = spec.CoreID
	rec.Reason = ""
	rec.LastError = ""
	rec.UpdatedAtMs = b.nowMs()
	if perr := b.kvPutJSON(joinOutKey(rec.RequestID), *rec); perr != nil {
		return perr
	}
	b.auditAdmin(rec.RequestedBy, "bridge_join_completed", map[string]string{
		"request_id": rec.RequestID, "invite_id": rec.InviteID, "peer_id": spec.PeerID, "core_id": spec.CoreID,
		"public_key_fingerprint": KeyFingerprint(b.peerByID(spec.PeerID).publicKey()),
	})
	return nil
}
