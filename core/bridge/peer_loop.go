package bridge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

func (b *Bridge) attemptHello(parent context.Context, pr *peerRuntime) error {
	ctx, cancel := context.WithTimeout(parent, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	defer cancel()
	req := HelloRequest{ProtocolVersion: ProtocolVersion, CoreID: b.cfg.CoreID, BridgeID: b.bc.BridgeID, Catalog: b.Catalog()}
	req.Capabilities = b.bridgeCapabilities()
	req.CardVersion, req.CardDigest = b.cardRefForPeer(pr.config().PeerID)
	var resp HelloResponse
	if err := b.doPeerJSON(ctx, pr, http.MethodPost, "/hub/v1/bridge/hello", req, &resp); err != nil {
		return err
	}
	if !resp.Accepted || resp.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("hello rejected: %s", resp.RejectReason)
	}
	cp := resp.Catalog
	pr.mu.Lock()
	pr.catalog = &cp
	pr.catalogVersion = cp.CatalogVersion
	pr.lastHeartbeatMs = b.nowMs()
	pr.lastAttemptAtMs = pr.lastHeartbeatMs
	pr.peerCapabilities = append([]string(nil), resp.Capabilities...)
	pr.peerCardVersion = resp.CardVersion
	pr.peerCardDigest = resp.CardDigest
	pr.mu.Unlock()
	b.persistCatalog(pr.config().PeerID, &cp)
	b.pullPeerCardIfSupported(pr, resp.Capabilities, resp.CardVersion)
	return nil
}

func (b *Bridge) pullPeerCardIfSupported(pr *peerRuntime, caps []string, cardVersion int64) {
	if !b.bc.Federation.Enabled {
		return
	}
	if !containsString(caps, CapCardV1) && cardVersion <= 0 {
		return
	}
	_, _ = b.FetchCapabilityCard(pr.config().PeerID)
}

func (b *Bridge) attemptHeartbeat(parent context.Context, pr *peerRuntime) error {
	ctx, cancel := context.WithTimeout(parent, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	defer cancel()
	var resp HeartbeatResponse
	if err := b.doPeerJSON(ctx, pr, http.MethodPost, "/hub/v1/bridge/heartbeat", map[string]any{}, &resp); err != nil {
		return err
	}
	if !resp.OK {
		return errors.New("heartbeat rejected")
	}
	pr.mu.Lock()
	pr.lastHeartbeatMs = b.nowMs()
	cv := pr.catalogVersion
	prevDigest := pr.peerCardDigest
	prevVersion := pr.peerCardVersion
	if resp.CardDigest != "" {
		pr.peerCardDigest = resp.CardDigest
		pr.peerCardVersion = resp.CardVersion
	}
	pr.mu.Unlock()
	if resp.CatalogVersion != "" && resp.CatalogVersion != cv {
		return b.attemptHello(parent, pr)
	}
	if b.bc.Federation.Enabled && resp.CardDigest != "" && (resp.CardDigest != prevDigest || resp.CardVersion != prevVersion || b.peerCardNeedsFetch(pr.config().PeerID)) {
		_, _ = b.FetchCapabilityCard(pr.config().PeerID)
	}
	return nil
}

func (b *Bridge) runPeerLoop(ctx context.Context, pr *peerRuntime) {
	tickMs := b.bc.CrossIntervalMs
	if tickMs > 100 {
		tickMs = 100
	}
	if tickMs < 10 {
		tickMs = 10
	}
	tick := time.NewTicker(time.Duration(tickMs) * time.Millisecond)
	defer tick.Stop()
	backoff := time.Duration(b.bc.ReconnectMinMs) * time.Millisecond
	maxBackoff := time.Duration(b.bc.ReconnectMaxMs) * time.Millisecond
	nextAttempt := int64(0)
	lastCross := int64(0)
	lastSit := int64(0)
	sitEvery := b.bc.CrossIntervalMs * 5
	if sitEvery < 1000 {
		sitEvery = 1000
	}
	heartbeatEvery := b.bc.HeartbeatIntervalMs
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if !pr.config().IsEnabled() {
			continue
		}
		pr.mu.Lock()
		state := pr.state
		pr.mu.Unlock()
		if state == PeerStateQuarantined {
			lastCross = 0
			lastSit = 0
			nextAttempt = 0
			backoff = time.Duration(b.bc.ReconnectMinMs) * time.Millisecond
			continue
		}
		nowMs := b.nowMs()
		if state != PeerStateConnected {
			if nowMs < nextAttempt {
				continue
			}
			if err := b.attemptHello(ctx, pr); err != nil {
				nextAttempt = b.nowMs() + backoff.Milliseconds()
				b.setPeerState(pr, PeerStateDisconnected, classifyRemoteErr(err))
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}
			backoff = time.Duration(b.bc.ReconnectMinMs) * time.Millisecond
			b.setPeerState(pr, PeerStateConnected, "")
			lastCross = 0
			lastSit = 0
			continue
		}
		pr.mu.Lock()
		lastHb := pr.lastHeartbeatMs
		pr.mu.Unlock()
		if nowMs-lastHb >= heartbeatEvery {
			if err := b.attemptHeartbeat(ctx, pr); err != nil {
				nextAttempt = b.nowMs() + backoff.Milliseconds()
				b.setPeerState(pr, PeerStateDisconnected, classifyRemoteErr(err))
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}
		}
		if nowMs-lastCross >= b.bc.CrossIntervalMs {
			lastCross = nowMs
			b.crossEventsToPeer(pr)
		}
		if nowMs-lastSit >= sitEvery {
			lastSit = nowMs
			b.pullSituation(pr)
		}
	}
}
