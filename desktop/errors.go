package desktop

import "errors"

const (
	ReasonDesktopUnavailable  = "desktop_unavailable"
	ReasonProcessNotAllowed   = "process_not_allowed"
	ReasonWindowUnowned       = "window_unowned"
	ReasonWindowNotVisible    = "window_not_visible"
	ReasonWindowChanged       = "window_changed"
	ReasonTargetNotAllowed    = "target_not_allowed"
	ReasonRegionViolation     = "region_violation"
	ReasonSecureDesktopActive = "secure_desktop_active"
	ReasonWindowNotForeground = "window_not_foreground"
	ReasonInvalidParams       = "invalid_params"
	ReasonTextRejected        = "text_rejected"
	ReasonLocalEstop          = "local_estop"
	ReasonLocalRateLimited    = "local_rate_limited"
	ReasonShadowModeReadOnly  = "shadow_mode_read_only"
	ReasonPermissionDenied    = "permission_denied"
	ReasonLocalAuditFailed    = "local_audit_failed"
	ReasonWhitelistIntegrity  = "whitelist_integrity_failed"
	ReasonApprovalRequired    = "approval_required"
	ReasonMethodNotAllowed    = "method_not_allowed"
)

type ToolError struct {
	Reason string
	Detail string
}

func (e *ToolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail == "" {
		return e.Reason
	}
	return e.Reason + ": " + e.Detail
}

func Err(reason, detail string) error {
	return &ToolError{Reason: reason, Detail: detail}
}

func ReasonCode(err error) string {
	if err == nil {
		return ""
	}
	var te *ToolError
	if errors.As(err, &te) {
		return te.Reason
	}
	return "error"
}
