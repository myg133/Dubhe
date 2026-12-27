package assets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"agentos/core/eval"
	"agentos/core/store"
	"agentos/shared/sign"
)

const (
	StatusDraft      = "draft"
	StatusInReview   = "in_review"
	StatusApproved   = "approved"
	StatusDeprecated = "deprecated"
	StatusRetired    = "retired"
)

var (
	ErrNotFound = errors.New("asset not found")
	ErrConflict = errors.New("asset conflict")
	ErrInvalid  = errors.New("asset invalid")
)

type Record struct {
	AssetID        string   `json:"asset_id"`
	Type           string   `json:"type"`
	Version        string   `json:"version"`
	Digest         string   `json:"digest"`
	Status         string   `json:"status"`
	Visibility     string   `json:"visibility"`
	OwnerDept      string   `json:"owner_dept"`
	ContentRef     string   `json:"content_uri"`
	Signature      string   `json:"signature,omitempty"`
	AllowedDepts   []string `json:"allowed_depts,omitempty"`
	GateDecision   string   `json:"gate_decision,omitempty"`
	GateReason     string   `json:"gate_reason,omitempty"`
	GatePassRate   float64  `json:"gate_pass_rate,omitempty"`
	GateReportID   string   `json:"gate_report_id,omitempty"`
	CreatedAtMs    int64    `json:"created_at_ms"`
	UpdatedAtMs    int64    `json:"updated_at_ms"`
	ApprovedAtMs   int64    `json:"approved_at_ms,omitempty"`
	DeprecatedAtMs int64    `json:"deprecated_at_ms,omitempty"`
	RetiredAtMs    int64    `json:"retired_at_ms,omitempty"`
}

type Registry struct {
	st   *store.Store
	root string
	now  func() time.Time
}

func New(st *store.Store) *Registry {
	return &Registry{st: st, now: time.Now}
}

func NewWithRoot(st *store.Store, root string) *Registry {
	return &Registry{st: st, root: root, now: time.Now}
}

func (r *Registry) SetClock(fn func() time.Time) { r.now = fn }

func assetKey(assetID, version string) string { return assetID + "@" + version }

func (r *Registry) Register(rec Record) (*Record, error) {
	rec.AssetID = strings.TrimSpace(rec.AssetID)
	rec.Type = strings.TrimSpace(rec.Type)
	rec.Version = strings.TrimSpace(rec.Version)
	if rec.AssetID == "" || rec.Type == "" || rec.Version == "" {
		return nil, fmt.Errorf("%w: asset_id, type and version are required", ErrInvalid)
	}
	if rec.Visibility == "" {
		rec.Visibility = "private"
	}
	switch rec.Visibility {
	case "private", "company", "allowlist":
	default:
		return nil, fmt.Errorf("%w: unsupported visibility %q", ErrInvalid, rec.Visibility)
	}
	if rec.Status == "" {
		rec.Status = StatusDraft
	}
	if rec.Status != StatusDraft {
		return nil, fmt.Errorf("%w: new asset must be registered as draft", ErrInvalid)
	}
	if rec.Digest == "" {
		if data, err := eval.LoadAssetContentInRoot(rec.ContentRef, r.root); err == nil {
			rec.Digest = eval.DigestContent(data)
		} else {
			rec.Digest = sign.DigestBytes([]byte(rec.Type + "|" + rec.AssetID + "|" + rec.Version + "|" + rec.ContentRef))
		}
	}
	now := r.now().UnixMilli()
	if rec.CreatedAtMs == 0 {
		rec.CreatedAtMs = now
	}
	rec.UpdatedAtMs = now
	err := r.st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BAssets))
		if b.Get([]byte(assetKey(rec.AssetID, rec.Version))) != nil {
			return fmt.Errorf("%w: %s@%s already exists", ErrConflict, rec.AssetID, rec.Version)
		}
		return store.PutJSON(b, assetKey(rec.AssetID, rec.Version), rec)
	})
	if err != nil {
		return nil, err
	}
	out := rec
	return &out, nil
}

func (r *Registry) Get(assetID, version string) (*Record, bool, error) {
	var rec Record
	var found bool
	err := r.st.View(func(tx *store.Tx) error {
		var err error
		found, err = store.GetJSON(tx.Bucket([]byte(store.BAssets)), assetKey(assetID, version), &rec)
		return err
	})
	if err != nil || !found {
		return nil, found, err
	}
	return &rec, true, nil
}

func (r *Registry) List() ([]Record, error) {
	var out []Record
	err := r.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BAssets)).ForEach(func(k, v []byte) error {
			var rec Record
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			out = append(out, rec)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AssetID == out[j].AssetID {
			return out[i].Version < out[j].Version
		}
		return out[i].AssetID < out[j].AssetID
	})
	return out, nil
}

func (r *Registry) update(assetID, version string, fn func(*Record) error) (*Record, error) {
	var out Record
	err := r.st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BAssets))
		found, err := store.GetJSON(b, assetKey(assetID, version), &out)
		if err != nil {
			return err
		}
		if !found {
			return ErrNotFound
		}
		if err := fn(&out); err != nil {
			return err
		}
		out.UpdatedAtMs = r.now().UnixMilli()
		return store.PutJSON(b, assetKey(assetID, version), out)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *Registry) Submit(assetID, version string) (*Record, error) {
	return r.update(assetID, version, func(rec *Record) error {
		if rec.Status != StatusDraft {
			return fmt.Errorf("%w: asset status %s cannot be submitted", ErrConflict, rec.Status)
		}
		rec.Status = StatusInReview
		return nil
	})
}

func ChangeKindForAsset(assetType string) string {
	switch strings.ToLower(strings.TrimSpace(assetType)) {
	case "policy", "trigger_policy":
		return "policy"
	case "budget", "budget_policy":
		return "budget"
	case "model_profile":
		return "model_profile"
	case "prompt":
		return "prompt"
	case "rule":
		return "rule"
	default:
		return "asset"
	}
}

func (r *Registry) Release(ctx context.Context, gate *eval.Gate, assetID, version, actor string) (eval.ReleaseDecision, *Record, error) {
	rec, ok, err := r.Get(assetID, version)
	if err != nil {
		return eval.ReleaseDecision{}, nil, err
	}
	if !ok {
		return eval.ReleaseDecision{}, nil, ErrNotFound
	}
	if rec.Status != StatusInReview {
		return eval.ReleaseDecision{}, rec, fmt.Errorf("%w: asset status %s cannot be released", ErrConflict, rec.Status)
	}
	if gate == nil {
		return eval.ReleaseDecision{}, rec, fmt.Errorf("%w: eval gate is required", ErrInvalid)
	}
	change := eval.ReleaseChange{
		Kind: ChangeKindForAsset(rec.Type), AssetID: rec.AssetID, AssetType: rec.Type,
		Version: rec.Version, Actor: actor,
		AssetContentURI: rec.ContentRef, AssetDigest: rec.Digest,
	}
	if rec.Type == "model_profile" && rec.ContentRef != "" {
		change.ModelProfile = rec.ContentRef
	}
	decision, gateErr := gate.Evaluate(ctx, change)
	updated, uerr := r.update(assetID, version, func(cur *Record) error {
		cur.GateDecision = decision.Reason
		cur.GatePassRate = decision.PassRate
		if decision.Allowed {
			cur.Status = StatusApproved
			cur.GateReason = ""
			cur.ApprovedAtMs = r.now().UnixMilli()
			if decision.ReportID != "" {
				cur.GateReportID = decision.ReportID
			} else {
				cur.GateReportID = fmt.Sprintf("eval:%s:%s", decision.Report.SetID, decision.Report.Version)
			}
		} else {
			cur.GateReason = strings.Join(decision.Violations, "; ")
		}
		return nil
	})
	if uerr != nil {
		return decision, rec, uerr
	}
	if gateErr != nil || !decision.Allowed {
		if gateErr == nil {
			gateErr = eval.ErrReleaseRejected
		}
		return decision, updated, gateErr
	}
	return decision, updated, nil
}

func (r *Registry) Deprecate(assetID, version string) (*Record, error) {
	return r.update(assetID, version, func(rec *Record) error {
		if rec.Status != StatusApproved {
			return fmt.Errorf("%w: only approved asset can be deprecated", ErrConflict)
		}
		rec.Status = StatusDeprecated
		rec.DeprecatedAtMs = r.now().UnixMilli()
		return nil
	})
}

func (r *Registry) Retire(assetID, version string) (*Record, error) {
	return r.update(assetID, version, func(rec *Record) error {
		if rec.Status != StatusApproved && rec.Status != StatusDeprecated {
			return fmt.Errorf("%w: asset status %s cannot be retired", ErrConflict, rec.Status)
		}
		rec.Status = StatusRetired
		rec.RetiredAtMs = r.now().UnixMilli()
		return nil
	})
}
