package simcloud

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	StatusRunning    = "running"
	StatusTerminated = "terminated"
	BackendMemory    = "simcloud-memory"
	BackendStateFile = "simcloud-state-file"
	MaxCPU           = 64
	MaxMemoryGB      = 512
	MaxPurposeRunes  = 128
	MaxReasonRunes   = 256
	MaxActorRunes    = 128
)

var (
	ErrInvalidSpec       = errors.New("simcloud: invalid spec")
	ErrInvalidStatus     = errors.New("simcloud: invalid status filter")
	ErrNotFound          = errors.New("simcloud: instance not found")
	ErrAlreadyTerminated = errors.New("simcloud: instance already terminated")
)

var validEnvironments = map[string]bool{"dev": true, "test": true, "staging": true, "prod": true}

type Spec struct {
	CPU         int    `json:"cpu"`
	MemoryGB    int    `json:"memory_gb"`
	Purpose     string `json:"purpose"`
	Environment string `json:"environment"`
}

type Instance struct {
	ID              string `json:"id"`
	CPU             int    `json:"cpu"`
	MemoryGB        int    `json:"memory_gb"`
	Purpose         string `json:"purpose"`
	Environment     string `json:"environment"`
	Status          string `json:"status"`
	CreatedAtMs     int64  `json:"created_at_ms"`
	CreatedBy       string `json:"created_by,omitempty"`
	TerminatedAtMs  int64  `json:"terminated_at_ms,omitempty"`
	TerminatedBy    string `json:"terminated_by,omitempty"`
	TerminateReason string `json:"terminate_reason,omitempty"`
}

type persistedState struct {
	Seq       int64      `json:"seq"`
	Instances []Instance `json:"instances"`
}

type Cloud struct {
	mu        sync.Mutex
	statePath string
	seq       int64
	instances map[string]*Instance
	now       func() time.Time
}

func New(statePath string) (*Cloud, error) {
	statePath = strings.TrimSpace(statePath)
	c := &Cloud{statePath: statePath, instances: map[string]*Instance{}, now: time.Now}
	if statePath == "" {
		return c, nil
	}
	raw, err := os.ReadFile(statePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, nil
		}
		return nil, fmt.Errorf("simcloud: read state %s: %w", statePath, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return c, nil
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("simcloud: decode state %s: %w", statePath, err)
	}
	c.seq = st.Seq
	for _, inst := range st.Instances {
		if inst.ID == "" {
			continue
		}
		cp := inst
		c.instances[cp.ID] = &cp
	}
	return c, nil
}

func (c *Cloud) Backend() string {
	if c.statePath == "" {
		return BackendMemory
	}
	return BackendStateFile
}

func (c *Cloud) StatePath() string { return c.statePath }

func normalizeSpec(spec Spec) (Spec, error) {
	if spec.CPU < 1 || spec.CPU > MaxCPU {
		return Spec{}, fmt.Errorf("%w: cpu must be between 1 and %d", ErrInvalidSpec, MaxCPU)
	}
	if spec.MemoryGB < 1 || spec.MemoryGB > MaxMemoryGB {
		return Spec{}, fmt.Errorf("%w: memory_gb must be between 1 and %d", ErrInvalidSpec, MaxMemoryGB)
	}
	purpose := strings.TrimSpace(spec.Purpose)
	if purpose == "" || utf8.RuneCountInString(purpose) > MaxPurposeRunes || hasControlRune(purpose) {
		return Spec{}, fmt.Errorf("%w: purpose must be 1-%d printable characters", ErrInvalidSpec, MaxPurposeRunes)
	}
	env := strings.ToLower(strings.TrimSpace(spec.Environment))
	if !validEnvironments[env] {
		return Spec{}, fmt.Errorf("%w: environment must be one of dev, test, staging, prod", ErrInvalidSpec)
	}
	return Spec{CPU: spec.CPU, MemoryGB: spec.MemoryGB, Purpose: purpose, Environment: env}, nil
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func cleanActor(actor string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" || utf8.RuneCountInString(actor) > MaxActorRunes || hasControlRune(actor) {
		return ""
	}
	return actor
}

func cleanReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" || hasControlRune(reason) {
		return ""
	}
	if utf8.RuneCountInString(reason) > MaxReasonRunes {
		reason = string([]rune(reason)[:MaxReasonRunes])
	}
	return reason
}

func (c *Cloud) nextIDLocked() string {
	for {
		c.seq++
		id := fmt.Sprintf("simcloud-i-%04x", c.seq)
		if _, exists := c.instances[id]; !exists {
			return id
		}
	}
}

func (c *Cloud) sortedLocked() []Instance {
	out := make([]Instance, 0, len(c.instances))
	for _, inst := range c.instances {
		out = append(out, *inst)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAtMs != out[j].CreatedAtMs {
			return out[i].CreatedAtMs < out[j].CreatedAtMs
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (c *Cloud) persistLocked() error {
	if c.statePath == "" {
		return nil
	}
	state := persistedState{Seq: c.seq, Instances: c.sortedLocked()}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("simcloud: encode state: %w", err)
	}
	dir := filepath.Dir(c.statePath)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("simcloud: create state dir: %w", err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".simcloud-state-*")
	if err != nil {
		return fmt.Errorf("simcloud: create temp state: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("simcloud: write state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("simcloud: close temp state: %w", err)
	}
	if err := os.Rename(tmpName, c.statePath); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("simcloud: commit state: %w", err)
	}
	return nil
}

func (c *Cloud) Create(spec Spec, actor string) (Instance, error) {
	norm, err := normalizeSpec(spec)
	if err != nil {
		return Instance{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	nowMs := c.now().UnixMilli()
	inst := Instance{
		ID: c.nextIDLocked(), CPU: norm.CPU, MemoryGB: norm.MemoryGB, Purpose: norm.Purpose,
		Environment: norm.Environment, Status: StatusRunning, CreatedAtMs: nowMs, CreatedBy: cleanActor(actor),
	}
	c.instances[inst.ID] = &inst
	if err := c.persistLocked(); err != nil {
		delete(c.instances, inst.ID)
		c.seq--
		return Instance{}, err
	}
	return inst, nil
}

func (c *Cloud) Get(id string) (Instance, error) {
	id = strings.TrimSpace(id)
	c.mu.Lock()
	defer c.mu.Unlock()
	inst, ok := c.instances[id]
	if !ok {
		return Instance{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return *inst, nil
}

func (c *Cloud) List(status string) ([]Instance, error) {
	filter := strings.ToLower(strings.TrimSpace(status))
	if filter != "" && filter != StatusRunning && filter != StatusTerminated {
		return nil, fmt.Errorf("%w: %s", ErrInvalidStatus, status)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	all := c.sortedLocked()
	out := make([]Instance, 0, len(all))
	for _, inst := range all {
		if filter != "" && inst.Status != filter {
			continue
		}
		out = append(out, inst)
	}
	return out, nil
}

func (c *Cloud) Terminate(id, actor, reason string) (Instance, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Instance{}, fmt.Errorf("%w: instance_id is required", ErrNotFound)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	inst, ok := c.instances[id]
	if !ok {
		return Instance{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if inst.Status == StatusTerminated {
		return Instance{}, fmt.Errorf("%w: %s", ErrAlreadyTerminated, id)
	}
	prev := *inst
	inst.Status = StatusTerminated
	inst.TerminatedAtMs = c.now().UnixMilli()
	inst.TerminatedBy = cleanActor(actor)
	inst.TerminateReason = cleanReason(reason)
	if err := c.persistLocked(); err != nil {
		*inst = prev
		return Instance{}, err
	}
	return *inst, nil
}
