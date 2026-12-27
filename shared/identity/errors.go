package identity

import (
	"errors"
	"fmt"
)

const (
	CodeMTLSHandshake              = "ERR_AUTH_MTLS_HANDSHAKE"
	CodeWorkloadIdentityMismatch   = "ERR_AUTH_WORKLOAD_IDENTITY_MISMATCH"
	CodeCertRevoked                = "ERR_AUTH_CERT_REVOKED"
	CodeTokenExchangeFailed        = "ERR_AUTH_TOKEN_EXCHANGE_FAILED"
	CodeAudienceMismatch           = "ERR_AUTH_AUDIENCE_MISMATCH"
	CodeScopeEscalation            = "ERR_AUTH_SCOPE_ESCALATION"
	CodeBreakglassRequired         = "ERR_AUTH_BREAKGLASS_REQUIRED"
	CodeBreakglassExpired          = "ERR_AUTH_BREAKGLASS_EXPIRED"
	CodeAdminMTLSRequired          = "ERR_AUTH_ADMIN_MTLS_REQUIRED"
	CodeControlTokenInvalid        = "ERR_AUTH_CONTROL_TOKEN_INVALID"
	CodeRoleForbidden              = "ERR_AUTH_ROLE_FORBIDDEN"
	CodeIdentityProviderNotReady   = "ERR_AUTH_TOKEN_EXCHANGE_FAILED"
	CodeWorkloadIdentityNotPresent = "ERR_AUTH_WORKLOAD_IDENTITY_MISMATCH"
)

type AuthError struct {
	Code   string
	Reason string
	Err    error
}

func (e *AuthError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Reason, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Reason)
}

func (e *AuthError) Unwrap() error { return e.Err }

func NewAuthError(code, reason string) *AuthError {
	return &AuthError{Code: code, Reason: reason}
}

func WrapAuthError(code, reason string, err error) *AuthError {
	return &AuthError{Code: code, Reason: reason, Err: err}
}

func ErrorCode(err error) string {
	var ae *AuthError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}
