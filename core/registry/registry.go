package registry

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type TouchpointInfo struct {
	TouchpointID     string
	Kind             string
	Builtin          bool
	Quarantined      bool
	QuarantineReason string
	QuarantinedAtMs  int64
	OwnerDept        string
	Scope            string
	PublicKey        ed25519.PublicKey
	Manifest         *pb.CapabilityManifest
	ManifestVersion  string
	Tools            map[string]*pb.ToolContract
	Skills           []*pb.SkillIndex
	EventSources     []*pb.EventSource
	Connected        bool
	ConnectionID     string
	RegisteredAtMs   int64
	Warnings         []string
}

var ErrStaleConnection = errors.New("registry: stale connection")

type Registry struct {
	backend     registryBackend
	quarantines *quarantineRegistry
}

func New() *Registry {
	return &Registry{backend: newMemoryBackend(), quarantines: &quarantineRegistry{data: map[string]QuarantineState{}}}
}

func NewRedis(addr, password string, db int, prefix string, leaseTTL time.Duration) (*Registry, error) {
	if addr == "" {
		return nil, errors.New("registry: redis addr is required")
	}
	client := redis.NewClient(&redis.Options{Addr: addr, Password: password, DB: db})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("registry: redis ping %s: %w", addr, err)
	}
	return &Registry{backend: newRedisBackend(client, prefix, leaseTTL), quarantines: &quarantineRegistry{data: map[string]QuarantineState{}}}, nil
}

const (
	DefaultSensitivity = "S3"
)

var metaToolVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?(\+([0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*))?$`)

func validMetaToken(s string) bool {
	if s == "" {
		return false
	}
	n := 0
	for _, r := range s {
		n++
		if n > 64 {
			return false
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			continue
		}
		if n == 1 || (r != '.' && r != '_' && r != ':' && r != '-') {
			return false
		}
	}
	return n > 0
}

func validateMetaList(field string, values []string) error {
	if len(values) > 32 {
		return fmt.Errorf("%s exceeds 32 entries", field)
	}
	for _, v := range values {
		if !validMetaToken(v) {
			return fmt.Errorf("%s contains invalid value %q", field, v)
		}
	}
	return nil
}

func validateToolContractMetadata(t *pb.ToolContract) error {
	if t.ToolVersion != "" && (len(t.ToolVersion) > 64 || !metaToolVersionPattern.MatchString(t.ToolVersion)) {
		return fmt.Errorf("tool_version %q is not valid semver", t.ToolVersion)
	}
	if err := validateMetaList("tags", t.Tags); err != nil {
		return err
	}
	return validateBoundedToolPolicy(t)
}

func validateSkillIndexMetadata(s *pb.SkillIndex) error {
	if s.Category != "" && !validMetaToken(s.Category) {
		return fmt.Errorf("category %q is invalid", s.Category)
	}
	if err := validateMetaList("tags", s.Tags); err != nil {
		return err
	}
	return validateMetaList("triggers", s.Triggers)
}

func QualifiedToolID(tpID string, tool *pb.ToolContract) string {
	if tool == nil {
		return ""
	}
	parts := make([]string, 0, 3)
	for _, p := range []string{tpID, tool.McpServer, tool.Name} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "/")
}

func ValidateManifest(m *pb.CapabilityManifest, touchpointID string) (normalized *pb.CapabilityManifest, warnings []string, err error) {
	if m == nil {
		return nil, nil, errors.New("manifest is nil")
	}
	if m.TouchpointId == "" || m.TouchpointId != touchpointID {
		return nil, nil, fmt.Errorf("manifest touchpoint_id %q does not match hello touchpoint_id %q", m.TouchpointId, touchpointID)
	}
	if m.OwnerDept == "" {
		return nil, nil, errors.New("manifest owner_dept is required (no owner-less touchpoint)")
	}
	if m.ProtocolVersion == "" {
		return nil, nil, errors.New("manifest protocol_version is required")
	}
	if len(m.Tools) == 0 {
		return nil, nil, errors.New("manifest must declare at least one tool")
	}
	norm := proto.Clone(m).(*pb.CapabilityManifest)
	seenTool := map[string]bool{}
	norm.Tools = make([]*pb.ToolContract, 0, len(m.Tools))
	for _, t := range m.Tools {
		if t == nil || t.Name == "" {
			return nil, nil, errors.New("tool with empty name")
		}
		if seenTool[t.Name] {
			return nil, nil, fmt.Errorf("duplicate tool name %q", t.Name)
		}
		seenTool[t.Name] = true
		c := proto.Clone(t).(*pb.ToolContract)
		if err := validateToolContractMetadata(c); err != nil {
			return nil, nil, fmt.Errorf("tool %s: %w", c.Name, err)
		}
		if c.Description == "" {
			warnings = append(warnings, fmt.Sprintf("tool %s: missing description -> defaulted", c.Name))
			c.Description = "(missing description; treated as strictest by registration contract)"
		}
		if c.InputSchema == "" {
			warnings = append(warnings, fmt.Sprintf("tool %s: missing input schema -> defaulted", c.Name))
			c.InputSchema = `{"type":"object","additionalProperties":true}`
		}
		if c.SideEffect == pb.ToolContract_SIDE_EFFECT_UNSPECIFIED {
			warnings = append(warnings, fmt.Sprintf("tool %s: missing side_effect -> treated as IRREVERSIBLE_WRITE", c.Name))
			c.SideEffect = pb.ToolContract_IRREVERSIBLE_WRITE
		}
		if len(c.Permissions) == 0 {
			warnings = append(warnings, fmt.Sprintf("tool %s: missing permissions -> treated as strictest (approval required)", c.Name))
		}
		if c.Sensitivity == "" {
			warnings = append(warnings, fmt.Sprintf("tool %s: missing sensitivity -> defaulted S3", c.Name))
			c.Sensitivity = DefaultSensitivity
		}
		if c.Rollback == "" {
			warnings = append(warnings, fmt.Sprintf("tool %s: missing rollback -> defaulted none", c.Name))
			c.Rollback = "none"
		}
		norm.Tools = append(norm.Tools, c)
	}
	seenSkill := map[string]bool{}
	norm.Skills = make([]*pb.SkillIndex, 0, len(m.Skills))
	for _, s := range m.Skills {
		if s == nil || s.SkillId == "" || s.Version == "" {
			return nil, nil, errors.New("skill index entry missing skill_id or version")
		}
		if len(s.BoundTools) == 0 {
			return nil, nil, fmt.Errorf("skill %s: bound_tools is required (skill must bind MCP tools)", s.SkillId)
		}
		for _, bt := range s.BoundTools {
			if !seenTool[bt] {
				return nil, nil, fmt.Errorf("skill %s: bound tool %q not declared in manifest tools", s.SkillId, bt)
			}
		}
		if s.Digest == "" {
			return nil, nil, fmt.Errorf("skill %s: digest is required", s.SkillId)
		}
		if seenSkill[s.SkillId] {
			return nil, nil, fmt.Errorf("duplicate skill_id %q", s.SkillId)
		}
		if err := validateSkillIndexMetadata(s); err != nil {
			return nil, nil, fmt.Errorf("skill %s: %w", s.SkillId, err)
		}
		seenSkill[s.SkillId] = true
		norm.Skills = append(norm.Skills, proto.Clone(s).(*pb.SkillIndex))
	}
	if len(m.Events) == 0 {
		return nil, nil, errors.New("manifest must declare at least one event source")
	}
	norm.Events = make([]*pb.EventSource, 0, len(m.Events))
	seenSrc := map[string]bool{}
	for _, e := range m.Events {
		if e == nil || e.Source == "" {
			return nil, nil, errors.New("event source with empty name")
		}
		if seenSrc[e.Source] {
			return nil, nil, fmt.Errorf("duplicate event source %q", e.Source)
		}
		seenSrc[e.Source] = true
		ec := proto.Clone(e).(*pb.EventSource)
		if ec.SensitivityDefault == "" {
			warnings = append(warnings, fmt.Sprintf("event source %s: missing sensitivity_default -> defaulted S3", ec.Source))
			ec.SensitivityDefault = DefaultSensitivity
		}
		norm.Events = append(norm.Events, ec)
	}
	return norm, warnings, nil
}

func (r *Registry) Register(info *TouchpointInfo) error {
	if r == nil || r.backend == nil {
		return errors.New("registry unavailable")
	}
	return r.backend.register(info)
}

func (r *Registry) SetConnected(tpID string, connected bool, connID string) error {
	if r == nil || r.backend == nil {
		return errors.New("registry unavailable")
	}
	return r.backend.setConnected(tpID, connected, connID)
}

func (r *Registry) Remove(tpID string) error {
	if r == nil || r.backend == nil {
		return errors.New("registry unavailable")
	}
	return r.backend.remove(tpID)
}

func (r *Registry) Get(tpID string) (*TouchpointInfo, bool) {
	if r == nil || r.backend == nil {
		return nil, false
	}
	info, ok, err := r.backend.get(tpID)
	if err != nil {
		return nil, false
	}
	if ok && info != nil {
		return r.overlayQuarantine(info), true
	}
	if qinfo := r.quarantinedInfo(tpID); qinfo != nil {
		return qinfo, true
	}
	return nil, false
}

func (r *Registry) GetWithError(tpID string) (*TouchpointInfo, bool, error) {
	if r == nil || r.backend == nil {
		return nil, false, errors.New("registry unavailable")
	}
	info, ok, err := r.backend.get(tpID)
	if err != nil || ok {
		if ok {
			r.overlayQuarantine(info)
		}
		return info, ok, err
	}
	if qinfo := r.quarantinedInfo(tpID); qinfo != nil {
		return qinfo, true, nil
	}
	return nil, false, nil
}

func (r *Registry) PublicKey(tpID string) (ed25519.PublicKey, error) {
	info, ok, err := r.GetWithError(tpID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("touchpoint %s not registered", tpID)
	}
	return info.PublicKey, nil
}

func (r *Registry) All() []*TouchpointInfo {
	if r == nil || r.backend == nil {
		return nil
	}
	out, err := r.backend.all()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, info := range out {
		if info == nil {
			continue
		}
		seen[info.TouchpointID] = true
		r.overlayQuarantine(info)
	}
	out = append(out, r.quarantinedInfos(seen)...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].TouchpointID < out[j].TouchpointID })
	return out
}

func (r *Registry) AllExpectedActive(expected []string) bool {
	if len(expected) == 0 {
		return true
	}
	if r == nil || r.backend == nil {
		return false
	}
	for _, id := range expected {
		if r.IsQuarantined(id) {
			return false
		}
		info, ok, err := r.backend.get(id)
		if err != nil || !ok || !info.Connected {
			return false
		}
	}
	return true
}

func (r *Registry) RefreshLease(tpID string, ttl time.Duration) error {
	if r == nil || r.backend == nil {
		return errors.New("registry unavailable")
	}
	return r.backend.refreshLease(tpID, ttl)
}

func (r *Registry) FindTool(toolName string) (tpID string, tool *pb.ToolContract, ok bool) {
	return r.FindToolOn("", toolName)
}

func (r *Registry) FindToolOn(tpID, toolName string) (ownerID string, tool *pb.ToolContract, ok bool) {
	if r == nil || r.backend == nil {
		return "", nil, false
	}
	if tpID != "" {
		if info, exists, err := r.backend.get(tpID); err == nil && exists {
			if t, found := info.Tools[toolName]; found {
				return tpID, t, true
			}
		}
	}
	infos, err := r.backend.all()
	if err != nil {
		return "", nil, false
	}
	ids := make([]string, 0, len(infos))
	byID := map[string]*TouchpointInfo{}
	for _, info := range infos {
		if info == nil {
			continue
		}
		ids = append(ids, info.TouchpointID)
		byID[info.TouchpointID] = info
	}
	sort.Strings(ids)
	for _, id := range ids {
		if t, exists := byID[id].Tools[toolName]; exists {
			return id, t, true
		}
	}
	return "", nil, false
}

func (r *Registry) FindSkill(tpID, skillID string) (owner string, idx *pb.SkillIndex, ok bool) {
	if r == nil || r.backend == nil {
		return "", nil, false
	}
	var infos []*TouchpointInfo
	if tpID != "" {
		info, exists, err := r.backend.get(tpID)
		if err != nil || !exists {
			return "", nil, false
		}
		infos = []*TouchpointInfo{info}
	} else {
		all, err := r.backend.all()
		if err != nil {
			return "", nil, false
		}
		infos = all
	}
	for _, info := range infos {
		if info == nil {
			continue
		}
		for _, s := range info.Skills {
			if s.SkillId == skillID {
				return info.TouchpointID, s, true
			}
		}
	}
	return "", nil, false
}

func SkillBoundTools(idx *pb.SkillIndex) map[string]bool {
	out := map[string]bool{}
	if idx == nil {
		return out
	}
	for _, t := range idx.BoundTools {
		out[t] = true
	}
	return out
}

func ToolSchemaDigest(t *pb.ToolContract) string {
	if t == nil {
		return ""
	}
	return sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%s|%s|%v|%s|%s",
		t.Name, t.Description, t.InputSchema, t.OutputSchema, t.SideEffect.String(), t.Idempotent, t.Sensitivity, t.CompensationTool)))
}
