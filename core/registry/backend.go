package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

type registryBackend interface {
	register(info *TouchpointInfo) error
	setConnected(tpID string, connected bool, connID string) error
	remove(tpID string) error
	get(tpID string) (*TouchpointInfo, bool, error)
	all() ([]*TouchpointInfo, error)
	refreshLease(tpID string, ttl time.Duration) error
}

func cloneInfo(in *TouchpointInfo) *TouchpointInfo {
	if in == nil {
		return nil
	}
	out := *in
	out.PublicKey = append([]byte(nil), in.PublicKey...)
	if in.Manifest != nil {
		out.Manifest = proto.Clone(in.Manifest).(*pb.CapabilityManifest)
	}
	out.Tools = map[string]*pb.ToolContract{}
	for k, v := range in.Tools {
		if v != nil {
			out.Tools[k] = proto.Clone(v).(*pb.ToolContract)
		}
	}
	out.Skills = make([]*pb.SkillIndex, 0, len(in.Skills))
	for _, s := range in.Skills {
		if s != nil {
			out.Skills = append(out.Skills, proto.Clone(s).(*pb.SkillIndex))
		}
	}
	out.EventSources = make([]*pb.EventSource, 0, len(in.EventSources))
	for _, e := range in.EventSources {
		if e != nil {
			out.EventSources = append(out.EventSources, proto.Clone(e).(*pb.EventSource))
		}
	}
	out.Warnings = append([]string(nil), in.Warnings...)
	return &out
}

type memoryBackend struct {
	mu  sync.RWMutex
	tps map[string]*TouchpointInfo
}

func newMemoryBackend() *memoryBackend {
	return &memoryBackend{tps: map[string]*TouchpointInfo{}}
}

func staleConnectionError(info *TouchpointInfo) error {
	return fmt.Errorf("%w %s registration rejected for %s", ErrStaleConnection, info.ConnectionID, info.TouchpointID)
}

func (m *memoryBackend) register(info *TouchpointInfo) error {
	if info == nil || info.TouchpointID == "" {
		return errors.New("registry: touchpoint_id is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.tps[info.TouchpointID]; ok && cur != nil {
		if cur.ConnectionID != info.ConnectionID && cur.Connected && info.RegisteredAtMs <= cur.RegisteredAtMs {
			return staleConnectionError(info)
		}
	}
	m.tps[info.TouchpointID] = cloneInfo(info)
	return nil
}

func (m *memoryBackend) setConnected(tpID string, connected bool, connID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if info, ok := m.tps[tpID]; ok {
		if !connected && connID != "" && info.ConnectionID != connID {
			return nil
		}
		info.Connected = connected
		info.ConnectionID = connID
	}
	return nil
}

func (m *memoryBackend) remove(tpID string) error {
	m.mu.Lock()
	delete(m.tps, tpID)
	m.mu.Unlock()
	return nil
}

func (m *memoryBackend) get(tpID string) (*TouchpointInfo, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	info, ok := m.tps[tpID]
	if !ok {
		return nil, false, nil
	}
	return cloneInfo(info), true, nil
}

func (m *memoryBackend) all() ([]*TouchpointInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*TouchpointInfo, 0, len(m.tps))
	for _, info := range m.tps {
		out = append(out, cloneInfo(info))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TouchpointID < out[j].TouchpointID })
	return out, nil
}

func (m *memoryBackend) refreshLease(tpID string, ttl time.Duration) error {
	return nil
}

type storedTouchpoint struct {
	TouchpointID    string          `json:"touchpoint_id"`
	Kind            string          `json:"kind,omitempty"`
	Builtin         bool            `json:"builtin,omitempty"`
	OwnerDept       string          `json:"owner_dept"`
	Scope           string          `json:"scope"`
	PublicKey       []byte          `json:"public_key"`
	ManifestJSON    json.RawMessage `json:"manifest,omitempty"`
	ManifestVersion string          `json:"manifest_version"`
	Connected       bool            `json:"connected"`
	ConnectionID    string          `json:"connection_id"`
	RegisteredAtMs  int64           `json:"registered_at_ms"`
	Warnings        []string        `json:"warnings,omitempty"`
}

type redisBackend struct {
	client   *redis.Client
	prefix   string
	leaseTTL time.Duration

	mu    sync.Mutex
	local map[string]*TouchpointInfo
}

func newRedisBackend(client *redis.Client, prefix string, leaseTTL time.Duration) *redisBackend {
	if leaseTTL <= 0 {
		leaseTTL = 10 * time.Second
	}
	return &redisBackend{client: client, prefix: prefix, leaseTTL: leaseTTL, local: map[string]*TouchpointInfo{}}
}

func (r *redisBackend) storeLocal(info *TouchpointInfo) {
	if info == nil || info.TouchpointID == "" {
		return
	}
	r.mu.Lock()
	if r.local == nil {
		r.local = map[string]*TouchpointInfo{}
	}
	r.local[info.TouchpointID] = cloneInfo(info)
	r.mu.Unlock()
}

func (r *redisBackend) loadLocal(tpID string) *TouchpointInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.local == nil {
		return nil
	}
	return cloneInfo(r.local[tpID])
}

func (r *redisBackend) dropLocal(tpID string) {
	r.mu.Lock()
	delete(r.local, tpID)
	r.mu.Unlock()
}

func (r *redisBackend) key(tpID string) string {
	return r.prefix + "tp:" + tpID
}

func (r *redisBackend) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Second)
}

func encodeTouchpoint(info *TouchpointInfo) ([]byte, error) {
	st := storedTouchpoint{
		TouchpointID: info.TouchpointID, Kind: info.Kind, Builtin: info.Builtin, OwnerDept: info.OwnerDept, Scope: info.Scope,
		PublicKey: append([]byte(nil), info.PublicKey...), ManifestVersion: info.ManifestVersion,
		Connected: info.Connected, ConnectionID: info.ConnectionID,
		RegisteredAtMs: info.RegisteredAtMs, Warnings: append([]string(nil), info.Warnings...),
	}
	if info.Manifest != nil {
		raw, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(info.Manifest)
		if err != nil {
			return nil, err
		}
		st.ManifestJSON = raw
	}
	return json.Marshal(st)
}

func decodeTouchpoint(raw []byte) (*TouchpointInfo, error) {
	var st storedTouchpoint
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	out := &TouchpointInfo{
		TouchpointID: st.TouchpointID, Kind: st.Kind, Builtin: st.Builtin, OwnerDept: st.OwnerDept, Scope: st.Scope,
		PublicKey: st.PublicKey, ManifestVersion: st.ManifestVersion,
		Connected: st.Connected, ConnectionID: st.ConnectionID,
		RegisteredAtMs: st.RegisteredAtMs, Warnings: st.Warnings,
		Tools: map[string]*pb.ToolContract{},
	}
	if len(st.ManifestJSON) > 0 && string(st.ManifestJSON) != "null" {
		m := &pb.CapabilityManifest{}
		unmarshalOpts := protojson.UnmarshalOptions{DiscardUnknown: true}
		if err := unmarshalOpts.Unmarshal(st.ManifestJSON, m); err != nil {
			return nil, err
		}
		out.Manifest = m
		out.Skills = m.Skills
		out.EventSources = m.Events
		for _, t := range m.Tools {
			out.Tools[t.Name] = t
		}
	}
	return out, nil
}

var registerScript = redis.NewScript(`
local curRaw = redis.call('GET', KEYS[1])
if not curRaw then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
  return 1
end
local ok, cur = pcall(cjson.decode, curRaw)
if not ok or type(cur) ~= 'table' then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
  return 2
end
local curConn = cur.connection_id or ''
local newConn = ARGV[3]
if curConn == newConn then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
  return 1
end
local curReg = tonumber(cur.registered_at_ms) or 0
local newReg = tonumber(ARGV[4]) or 0
if cur.connected == true and newReg <= curReg then
  return 0
end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
return 1
`)

func (r *redisBackend) register(info *TouchpointInfo) error {
	if info == nil || info.TouchpointID == "" {
		return errors.New("registry: touchpoint_id is required")
	}
	if r == nil || r.client == nil {
		return errors.New("registry: redis client unavailable")
	}
	raw, err := encodeTouchpoint(info)
	if err != nil {
		return err
	}
	ms := r.leaseTTL.Milliseconds()
	if ms <= 0 {
		ms = 1
	}
	ctx, cancel := r.ctx()
	defer cancel()
	res, err := registerScript.Run(ctx, r.client, []string{r.key(info.TouchpointID)}, string(raw), ms, info.ConnectionID, info.RegisteredAtMs).Int()
	if err != nil {
		return err
	}
	if res == 0 {
		return staleConnectionError(info)
	}
	r.storeLocal(info)
	return nil
}

func (r *redisBackend) get(tpID string) (*TouchpointInfo, bool, error) {
	if r == nil || r.client == nil {
		return nil, false, errors.New("registry: redis client unavailable")
	}
	ctx, cancel := r.ctx()
	defer cancel()
	raw, err := r.client.Get(ctx, r.key(tpID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("registry: redis get %s: %w", tpID, err)
	}
	info, err := decodeTouchpoint(raw)
	if err != nil {
		return nil, false, err
	}
	return info, true, nil
}

func (r *redisBackend) setConnected(tpID string, connected bool, connID string) error {
	if r == nil || r.client == nil {
		return errors.New("registry: redis client unavailable")
	}
	ctx, cancel := r.ctx()
	defer cancel()
	key := r.key(tpID)
	var updated *TouchpointInfo
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		updated = nil
		err := r.client.Watch(ctx, func(tx *redis.Tx) error {
			raw, err := tx.Get(ctx, key).Bytes()
			if errors.Is(err, redis.Nil) {
				return nil
			}
			if err != nil {
				return err
			}
			info, err := decodeTouchpoint(raw)
			if err != nil {
				return err
			}
			if connected {
				if !info.Connected || info.ConnectionID != connID {
					info.Connected = true
					if connID != "" {
						info.ConnectionID = connID
					}
					newRaw, err := encodeTouchpoint(info)
					if err != nil {
						return err
					}
					if _, err := tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
						pipe.Set(ctx, key, newRaw, r.leaseTTL)
						return nil
					}); err != nil {
						return err
					}
				}
				updated = info
				return nil
			}
			if connID != "" && info.ConnectionID != connID {
				return nil
			}
			if info.Connected || info.ConnectionID != "" {
				info.Connected = false
				info.ConnectionID = ""
				newRaw, err := encodeTouchpoint(info)
				if err != nil {
					return err
				}
				if _, err := tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
					pipe.Set(ctx, key, newRaw, r.leaseTTL)
					return nil
				}); err != nil {
					return err
				}
			}
			updated = info
			return nil
		}, key)
		if err == nil {
			if updated != nil {
				r.storeLocal(updated)
			}
			return nil
		}
		if errors.Is(err, redis.TxFailedErr) {
			lastErr = err
			continue
		}
		return err
	}
	return lastErr
}

func (r *redisBackend) remove(tpID string) error {
	if r == nil || r.client == nil {
		return errors.New("registry: redis client unavailable")
	}
	ctx, cancel := r.ctx()
	defer cancel()
	if err := r.client.Del(ctx, r.key(tpID)).Err(); err != nil {
		return err
	}
	r.dropLocal(tpID)
	return nil
}

func (r *redisBackend) all() ([]*TouchpointInfo, error) {
	if r == nil || r.client == nil {
		return nil, errors.New("registry: redis client unavailable")
	}
	ctx, cancel := r.ctx()
	defer cancel()
	pattern := r.prefix + "tp:*"
	var keys []string
	iter := r.client.Scan(ctx, 0, pattern, 100).Iterator()
	for iter.Next(ctx) {
		keys = append(keys, iter.Val())
	}
	if err := iter.Err(); err != nil {
		return nil, fmt.Errorf("registry: redis scan: %w", err)
	}
	out := make([]*TouchpointInfo, 0, len(keys))
	for _, k := range keys {
		raw, err := r.client.Get(ctx, k).Bytes()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("registry: redis get %s: %w", k, err)
		}
		info, err := decodeTouchpoint(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TouchpointID < out[j].TouchpointID })
	return out, nil
}

var refreshLeaseScript = redis.NewScript(`
local v = redis.call('PEXPIRE', KEYS[1], ARGV[1])
if v == 1 then return 1 end
if ARGV[3] == '' then return 0 end
local ok = redis.call('SET', KEYS[1], ARGV[3], 'PX', ARGV[2], 'NX')
if ok then return 2 end
return 0
`)

func (r *redisBackend) refreshLease(tpID string, ttl time.Duration) error {
	if r == nil || r.client == nil {
		return errors.New("registry: redis client unavailable")
	}
	if ttl <= 0 {
		ttl = r.leaseTTL
	}
	raw := ""
	if local := r.loadLocal(tpID); local != nil {
		encoded, err := encodeTouchpoint(local)
		if err != nil {
			return err
		}
		raw = string(encoded)
	}
	ms := ttl.Milliseconds()
	if ms <= 0 {
		ms = 1
	}
	ctx, cancel := r.ctx()
	defer cancel()
	res, err := refreshLeaseScript.Run(ctx, r.client, []string{r.key(tpID)}, ms, ms, raw).Int()
	if err != nil {
		return err
	}
	if res == 0 {
		return fmt.Errorf("registry: lease refresh failed for %s: key missing and no local record", tpID)
	}
	return nil
}
