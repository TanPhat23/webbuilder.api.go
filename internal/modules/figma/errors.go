package figma

import "net/http"

// CodedError is an import failure the client can act on. Code is sent as the
// response's `error` field; the editor maps it to a message.
type CodedError struct {
	Code   string
	Status int
}

func (e *CodedError) Error() string { return e.Code }

var (
	ErrBadRequest    = &CodedError{"figma_bad_request", http.StatusBadRequest}
	ErrTokenInvalid  = &CodedError{"figma_token_invalid", http.StatusBadRequest}
	ErrNoAccess      = &CodedError{"figma_no_access", http.StatusForbidden}
	ErrNodeNotFound  = &CodedError{"figma_node_not_found", http.StatusNotFound}
	ErrNotConnected  = &CodedError{"figma_not_connected", http.StatusConflict}
	ErrTooLarge      = &CodedError{"figma_too_large", http.StatusRequestEntityTooLarge}
	ErrTooManyAssets = &CodedError{"figma_too_many_assets", http.StatusRequestEntityTooLarge}
	ErrRateLimited   = &CodedError{"figma_rate_limited", http.StatusTooManyRequests}
	ErrUnavailable   = &CodedError{"integration_unavailable", http.StatusServiceUnavailable}
	ErrTimeout       = &CodedError{"figma_timeout", http.StatusGatewayTimeout}
)
