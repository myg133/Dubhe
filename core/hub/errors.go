package hub

import "fmt"

const (
	CodeAuthInvalid          = "ERR_CN_AUTH_INVALID"
	CodeForbidden            = "ERR_CN_FORBIDDEN"
	CodeTaskNotFound         = "ERR_CN_TASK_NOT_FOUND"
	CodeApprovalNotPending   = "ERR_CN_APPROVAL_NOT_PENDING"
	CodeApprovalArgsMismatch = "ERR_CN_APPROVAL_ARGS_MISMATCH"
	CodeApprovalForbidden    = "ERR_CN_APPROVAL_FORBIDDEN"
	CodeApprovalReasonNeeded = "ERR_CN_APPROVAL_REASON_REQUIRED"
	CodeIdempotencyConflict  = "ERR_CN_IDEMPOTENCY_CONFLICT"
	CodeRateLimited          = "ERR_CN_RATE_LIMITED"
	CodeUnsupportedType      = "ERR_CN_UNSUPPORTED_TYPE"
	CodePayloadTooLarge      = "ERR_CN_PAYLOAD_TOO_LARGE"
	CodeStreamUnavailable    = "ERR_CN_STREAM_UNAVAILABLE"
	CodeInternal             = "ERR_CN_INTERNAL"
	CodeTakeoverForbidden    = "ERR_CN_TAKEOVER_FORBIDDEN"
	CodeCancelNotAllowed     = "ERR_CN_CANCEL_NOT_ALLOWED"
	CodeAttachmentInvalid    = "ERR_CN_ATTACHMENT_INVALID"
	CodeNotFound             = "ERR_CN_NOT_FOUND"
	CodeConflict             = "ERR_CN_CONFLICT"
	CodeEstreamGap           = "ERR_CN_ESTREAM_GAP"
	CodeSubscriptionLimit    = "ERR_CN_SUBSCRIPTION_LIMIT"
	CodeInferenceUnavailable = "ERR_CN_MODEL_UNAVAILABLE"
	CodeMemoryOutOfScope     = "ERR_CN_MEMORY_OUT_OF_SCOPE"
	CodeMemoryForbidden      = "ERR_CN_MEMORY_FORBIDDEN"
	CodeMemoryNotFound       = "ERR_CN_MEMORY_NOT_FOUND"
	CodeCallbackRejected     = "ERR_CN_CALLBACK_REJECTED"
)

type HubError struct {
	Code          string         `json:"code"`
	ErrAlias      string         `json:"error,omitempty"`
	Message       string         `json:"message"`
	Status        int            `json:"http_status,omitempty"`
	Retryable     bool           `json:"retryable"`
	RetryAfterMs  int            `json:"retry_after_ms,omitempty"`
	Approval      map[string]any `json:"approval,omitempty"`
	CorrelationID string         `json:"correlation_id,omitempty"`
}

func (e *HubError) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + ": " + e.Message
}

func ErrorStatus(code string) int {
	switch code {
	case CodeAuthInvalid:
		return 401
	case CodeForbidden, CodeApprovalForbidden, CodeTakeoverForbidden, CodeMemoryForbidden:
		return 403
	case CodeTaskNotFound, CodeNotFound, CodeMemoryNotFound:
		return 404
	case CodeApprovalNotPending, CodeApprovalArgsMismatch, CodeIdempotencyConflict, CodeCancelNotAllowed, CodeConflict, CodeEstreamGap:
		return 409
	case CodeRateLimited, CodeSubscriptionLimit:
		return 429
	case CodePayloadTooLarge:
		return 413
	case CodeApprovalReasonNeeded, CodeMemoryOutOfScope, CodeCallbackRejected:
		return 400
	case CodeStreamUnavailable, CodeInferenceUnavailable:
		return 503
	case CodeUnsupportedType, CodeAttachmentInvalid:
		return 400
	default:
		return 500
	}
}

func ErrorRetryable(code string) bool {
	switch code {
	case CodeRateLimited, CodeStreamUnavailable, CodeInferenceUnavailable, CodeInternal, CodeEstreamGap, CodeSubscriptionLimit:
		return true
	default:
		return false
	}
}

func NewError(code, msg string) *HubError {
	return &HubError{Code: code, ErrAlias: code, Message: msg, Status: ErrorStatus(code), Retryable: ErrorRetryable(code)}
}

func Errorf(code, format string, args ...any) *HubError {
	return NewError(code, fmt.Sprintf(format, args...))
}
