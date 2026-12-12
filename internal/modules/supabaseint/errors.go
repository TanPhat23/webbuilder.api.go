package supabaseint

import (
	"fmt"
	"net/http"
)

// CodedError maps a domain failure to an HTTP status and machine-readable error code.
type CodedError struct {
	Status int
	Code   string
	Detail string
}

func (e *CodedError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Detail)
	}
	return e.Code
}

var (
	ErrUnavailable = &CodedError{
		Status: http.StatusServiceUnavailable,
		Code:   "supabase_integration_unavailable",
		Detail: "Supabase OAuth is not configured on this server",
	}
	ErrNotConnected = &CodedError{
		Status: http.StatusPreconditionRequired,
		Code:   "supabase_not_connected",
		Detail: "Connect your Supabase account first",
	}
	ErrTokenExpired = &CodedError{
		Status: http.StatusUnauthorized,
		Code:   "supabase_token_expired",
		Detail: "Your Supabase connection expired; please reconnect",
	}
	ErrForbiddenScope = &CodedError{
		Status: http.StatusForbidden,
		Code:   "supabase_insufficient_scope",
		Detail: "Supabase denied access (HTTP 403). In your Supabase OAuth App settings, enable Organizations (Read), Projects (Read), API Keys (Read), and Auth (Read & Write), then Disconnect and Reconnect.",
	}
	ErrInvalidState = &CodedError{
		Status: http.StatusBadRequest,
		Code:   "supabase_invalid_state",
		Detail: "OAuth state is invalid or expired; please try connecting again",
	}
	ErrInvalidProjectRef = &CodedError{
		Status: http.StatusBadRequest,
		Code:   "supabase_invalid_project_ref",
		Detail: "Invalid Supabase project reference",
	}
	ErrNoPublicKey = &CodedError{
		Status: http.StatusBadGateway,
		Code:   "supabase_public_key_missing",
		Detail: "Could not find a public anon or publishable API key for this Supabase project",
	}
	ErrUpstream = &CodedError{
		Status: http.StatusBadGateway,
		Code:   "supabase_upstream_error",
		Detail: "Supabase Management API request failed",
	}
)
