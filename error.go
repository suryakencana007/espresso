package espresso

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/suryakencana007/espresso/v2/internal/bodylimit"
	"github.com/suryakencana007/espresso/v2/internal/errorenvelope"
	httpmiddleware "github.com/suryakencana007/espresso/v2/middleware/http"
	servicemiddleware "github.com/suryakencana007/espresso/v2/middleware/service"
)

// ============================================
// CircuitBreaker Error Types
// ============================================

// CircuitBreakerError is the canonical rejected-by-open-circuit error.
// It is a type alias for servicemiddleware.CircuitBreakerError so that
// translateLayerError and user code both see the same underlying type
// (previously each package defined its own struct, and the root's type
// was orphan-imported nowhere — a foot-gun waiting for a divergent method).
type CircuitBreakerError = servicemiddleware.CircuitBreakerError

// NewCircuitBreakerError constructs a *CircuitBreakerError. Retained as a
// root-package convenience so callers do not have to import the
// servicemiddleware package just to build one.
func NewCircuitBreakerError(serviceName string, state servicemiddleware.CircuitState, message string) *CircuitBreakerError {
	return servicemiddleware.NewCircuitBreakerError(serviceName, state, message)
}

// IsCircuitBreakerError reports whether err is a *CircuitBreakerError.
// Delegates to servicemiddleware.IsCircuitBreakerError so both entry points
// resolve against the same canonical type via errors.As.
func IsCircuitBreakerError(err error) bool {
	return servicemiddleware.IsCircuitBreakerError(err)
}

// ============================================
// Structured Error Type
// ============================================

// Error is Espresso's structured error type for HTTP responses.
// Handlers can return *Error to produce a consistent JSON error response
// with proper HTTP status code, machine-readable code, and optional details.
//
// Use the builder methods (WithCode, WithDetail, Wrap) to populate fields.
//
// Example:
//
//	return espresso.NewError(http.StatusNotFound, "project not found").
//	    WithCode("PROJECT_NOT_FOUND").
//	    WithDetail("projectId", id)
type Error struct {
	// StatusCode is the HTTP status code to return. Required.
	StatusCode int `json:"-"`

	// Code is a machine-readable error code (e.g., "PROJECT_NOT_FOUND").
	// Intended for programmatic error handling by clients.
	Code string `json:"code"`

	// Message is a human-readable error message.
	Message string `json:"message"`

	// Details contains additional error context (e.g., field validation errors).
	// Rendered as JSON object. Omitted if nil.
	Details map[string]any `json:"details,omitempty"`

	// Internal is an error wrapped by this Error for logging purposes.
	// Never exposed in the JSON response. Access via Unwrap().
	Internal error `json:"-"`

	// requestID stores a manually set request ID for backward compatibility.
	// Prefer relying on automatic request ID injection via RequestIDMiddleware.
	requestID string

	// headers holds response headers attached via WithHeader. They are applied
	// on the error path only, immediately before the status line is written,
	// and are never serialized into the JSON body.
	headers http.Header
}

// NewError creates a new Error with the given HTTP status code and message.
// Use builder methods to add code, details, and internal errors.
//
// Example:
//
//	return espresso.NewError(http.StatusNotFound, "project not found").
//	    WithCode("PROJECT_NOT_FOUND").
//	    WithDetail("projectId", id)
func NewError(statusCode int, message string) *Error {
	return &Error{
		StatusCode: statusCode,
		Code:       defaultCodeForStatus(statusCode),
		Message:    message,
	}
}

// WithCode sets the error code and returns the Error for chaining.
func (e *Error) WithCode(code string) *Error {
	e.Code = code
	return e
}

// WithDetail adds a key-value pair to the Details map and returns the Error.
func (e *Error) WithDetail(key string, value any) *Error {
	if e.Details == nil {
		e.Details = make(map[string]any)
	}
	e.Details[key] = value
	return e
}

// WithDetails replaces the Details map and returns the Error.
func (e *Error) WithDetails(details map[string]any) *Error {
	e.Details = details
	return e
}

// Wrap attaches an internal error that will be logged but not exposed to
// the client. Use for wrapping underlying errors (e.g., database errors).
func (e *Error) Wrap(err error) *Error {
	e.Internal = err
	return e
}

// WithRequestID sets the request ID on the error for backward compatibility.
// Prefer relying on automatic request ID injection via RequestIDMiddleware.
func (e *Error) WithRequestID(requestID string) *Error {
	e.requestID = requestID
	return e
}

// WithHeader attaches a response header to the error and returns the Error for
// chaining. The header is written on the error path, before the status line.
// Repeated calls with the same key replace the previously set value (Set
// semantics), matching WithCode/WithDetail; use WithHeaderAdd to append
// instead of replace.
//
// Use it for headers the HTTP status implies, such as Retry-After on a 429:
//
//	return espresso.ErrTooManyRequests("too many attempts").
//	    WithCode("TOO_MANY_REQUESTS").
//	    WithHeader("Retry-After", "30")
//
// Reserved headers the server owns are ignored so a handler cannot corrupt
// framing or emit hop-by-hop headers: Content-Type, Content-Length,
// Transfer-Encoding, Connection, Keep-Alive, Proxy-Authenticate,
// Proxy-Authorization, TE, Trailer, and Upgrade. Matching is case-insensitive.
func (e *Error) WithHeader(key, value string) *Error {
	if isReservedHeader(key) {
		return e
	}
	if e.headers == nil {
		e.headers = make(http.Header)
	}
	e.headers.Set(key, value)
	return e
}

// WithHeaderAdd appends a value for key instead of replacing any previously
// attached values, so one error can carry multiple headers of the same name —
// for example several Set-Cookie lines or WWW-Authenticate challenges:
//
//	return espresso.ErrUnauthorized("authentication required").
//	    WithHeader("WWW-Authenticate", `Bearer realm="api"`).
//	    WithHeaderAdd("WWW-Authenticate", `Basic realm="api"`)
//
// The same reserved-header rules as WithHeader apply. A later WithHeader call
// with the same key replaces every value accumulated by WithHeaderAdd.
func (e *Error) WithHeaderAdd(key, value string) *Error {
	if isReservedHeader(key) {
		return e
	}
	if e.headers == nil {
		e.headers = make(http.Header)
	}
	e.headers.Add(key, value)
	return e
}

// Error implements the error interface.
// Returns a string representation suitable for logging, including the
// internal error if present.
func (e *Error) Error() string {
	if e.Internal != nil {
		return fmt.Sprintf("%d %s: %s (internal: %v)", e.StatusCode, e.Code, e.Message, e.Internal)
	}
	return fmt.Sprintf("%d %s: %s", e.StatusCode, e.Code, e.Message)
}

// Unwrap returns the internal wrapped error, if any.
// Supports errors.Is and errors.As.
func (e *Error) Unwrap() error {
	return e.Internal
}

// WriteResponse implements IntoResponse by writing a structured JSON error response.
// The response format is: {"error": {"code": "...", "message": "...", ...}}.
func (e *Error) WriteResponse(w http.ResponseWriter) error {
	writeErrorResponse(w, nil, e)
	return nil
}

// errorResponse is the JSON wrapper for error responses: {"error": {...}}.
// It is the same shape errorenvelope.Write emits; kept so decoding helpers and
// tests can unmarshal the envelope through the root package.
type errorResponse struct {
	Error errorBody `json:"error"`
}

// errorBody is the inner error object of the canonical envelope. It is a type
// alias for the cycle-safe leaf type so the root package and middleware/http
// serialize the exact same shape. The field order, tags, and omitempty rules
// live in internal/errorenvelope.Body; the externally observable JSON is
// unchanged (guarded by TestWithLayers_ExtractorErrorReturnsStructuredJSON).
type errorBody = errorenvelope.Body

// reservedHeaders are response headers the framework owns or that must not be
// set per response: the former would corrupt the envelope, and the latter are
// hop-by-hop (RFC 9110 §7.6.1) and would be dropped by intermediaries anyway.
var reservedHeaders = map[string]struct{}{
	"connection":          {},
	"content-length":      {},
	"content-type":        {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},
}

// isReservedHeader reports whether key names a header that WithHeader must not
// set. Matching is case-insensitive per HTTP field-name rules.
func isReservedHeader(key string) bool {
	_, reserved := reservedHeaders[strings.ToLower(strings.TrimSpace(key))]
	return reserved
}

// applyErrorHeaders copies the headers attached to err onto w. It must run
// before the status line is written; errorenvelope.Write then sets Content-Type
// afterwards, so the content type stays writer-owned even if a caller somehow
// bypasses isReservedHeader.
func applyErrorHeaders(w http.ResponseWriter, err *Error) {
	for key, values := range err.headers {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
}

// writeErrorResponse writes the error as a JSON response by delegating to the
// shared envelope writer. If r is non-nil, the request ID is automatically
// included from context. Routing through errorenvelope.Write keeps this byte-
// identical to the panic/auth/rate-limit paths in middleware/http.
func writeErrorResponse(w http.ResponseWriter, r *http.Request, err *Error) {
	applyErrorHeaders(w, err)
	errorenvelope.Write(w, err.StatusCode, errorBody{
		Code:      err.Code,
		Message:   err.Message,
		Details:   err.Details,
		RequestID: requestIDFromContext(r, err),
	})
}

// requestIDFromContext extracts the request ID from the request context,
// falling back to the error's manually set request ID.
func requestIDFromContext(r *http.Request, err *Error) string {
	if r != nil {
		if id := httpmiddleware.GetRequestID(r.Context()); id != "" {
			return id
		}
	}
	return err.requestID
}

// writeHandlerError writes an appropriate error response for a handler error.
// A handler-returned *Error keeps its explicit status. Known service-layer
// errors are mapped to their contract status via translateLayerError.
// Anything else is wrapped as a 500 Internal Server Error.
func writeHandlerError(w http.ResponseWriter, r *http.Request, err error) {
	// The application sees every error first, an *Error too, so that it can log it
	// or keep an internal message from the client.
	if to, ok := r.Context().Value(handlerErrorsKey{}).(func(*http.Request, error) *Error); ok {
		if mapped := to(r, err); mapped != nil {
			writeErrorResponse(w, r, mapped)
			return
		}
	}
	var espErr *Error
	if errors.As(err, &espErr) {
		writeErrorResponse(w, r, espErr)
		return
	}
	if mapped, ok := translateLayerError(err); ok {
		writeErrorResponse(w, r, mapped)
		return
	}
	wrapped := ErrInternal("internal server error").Wrap(err)
	writeErrorResponse(w, r, wrapped)
}

// translateLayerError converts known service-layer error types into a
// structured *Error with the correct HTTP status. Returns (nil, false) when
// err is not a recognized layer error, leaving the caller's 500 fallback
// intact. Circuit-breaker and timeout are classified before the generic
// validation check so a layer error wrapping a deadline is mapped once,
// deterministically.
func translateLayerError(err error) (*Error, bool) {
	// Open circuit breaker → 503. The CircuitBreakerLayer returns
	// *servicemiddleware.CircuitBreakerError, so the servicemiddleware matcher
	// is the correct one (the espresso.CircuitBreakerError type is distinct).
	if servicemiddleware.IsCircuitBreakerError(err) {
		return ErrServiceUnavailable("service temporarily unavailable").Wrap(err), true
	}

	// TimeoutLayer deadline → 503.
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrServiceUnavailable("request timed out").Wrap(err), true
	}

	// TimeoutLayer surfaced context.Canceled (parent context canceled while
	// a call was in-flight) → 503. Previously mapped to 500 via the fallback,
	// which reads as an internal error when the actual cause is a client or
	// caller disconnect. 503 matches the DeadlineExceeded classification
	// above; both indicate the service could not complete the request.
	if errors.Is(err, context.Canceled) {
		return ErrServiceUnavailable("request canceled").Wrap(err), true
	}

	// ValidationLayer → 400 with preserved field detail when available.
	// ErrValidation is a value type, so errors.As targets the value.
	var ve servicemiddleware.ErrValidation
	if errors.As(err, &ve) {
		var fe FieldErrors
		if errors.As(ve.Err, &fe) {
			return ValidationErrors(fe.ToValidationErrors()).Wrap(err), true
		}
		return ErrBadRequest(ve.Err.Error()).WithCode("VALIDATION_ERROR").Wrap(err), true
	}

	return nil, false
}

// writeExtractError writes an appropriate error response for a request
// extraction error. If the error is a *Error, it's used directly. If it
// matches the bodylimit.ErrBodyTooLarge sentinel (returned by extractors
// that read the request body under a configured cap), it's translated to
// a 413 Payload Too Large envelope. Otherwise it's wrapped as a 400 Bad
// Request.
func writeExtractError(w http.ResponseWriter, r *http.Request, err error) {
	writeErrorResponse(w, r, extractError(r, err))
}

// extractError is the answer to a request an extractor refused: the
// application's wording when ExtractErrors gives one.
func extractError(r *http.Request, err error) *Error {
	var espErr, cause *Error
	switch {
	case errors.As(err, &espErr):
		cause = espErr
	case errors.Is(err, bodylimit.ErrBodyTooLarge):
		espErr = ErrRequestEntityTooLarge(err.Error())
		cause = ErrRequestEntityTooLarge(err.Error()).Wrap(err)
	default:
		espErr = ErrBadRequest(err.Error())
		cause = ErrBadRequest(err.Error()).Wrap(err)
	}
	if mapped := mappedExtractError(r, cause); mapped != nil {
		return mapped
	}
	return espErr
}

// ============================================
// Common Error Constructors
// ============================================

// ErrBadRequest creates a 400 Bad Request error.
func ErrBadRequest(message string) *Error {
	return NewError(http.StatusBadRequest, message).WithCode("BAD_REQUEST")
}

// ErrUnauthorized creates a 401 Unauthorized error.
func ErrUnauthorized(message string) *Error {
	return NewError(http.StatusUnauthorized, message).WithCode("UNAUTHORIZED")
}

// ErrForbidden creates a 403 Forbidden error.
func ErrForbidden(message string) *Error {
	return NewError(http.StatusForbidden, message).WithCode("FORBIDDEN")
}

// ErrNotFound creates a 404 Not Found error.
func ErrNotFound(message string) *Error {
	return NewError(http.StatusNotFound, message).WithCode("NOT_FOUND")
}

// ErrConflict creates a 409 Conflict error.
func ErrConflict(message string) *Error {
	return NewError(http.StatusConflict, message).WithCode("CONFLICT")
}

// ErrPreconditionFailed creates a 412 Precondition Failed error.
// Use when a request precondition is not met — for example, missing
// prerequisite infrastructure (a Kubernetes CRD not installed), an
// If-Match header that doesn't match, or a required feature flag
// that is disabled.
func ErrPreconditionFailed(message string) *Error {
	return NewError(http.StatusPreconditionFailed, message).WithCode("PRECONDITION_FAILED")
}

// ErrRequestEntityTooLarge creates a 413 Payload Too Large error.
// Framework extractors emit this when the request body exceeds the
// configured cap set via Router.WithJSONBodyLimit; handlers can return
// it directly when their own I/O paths need the same shape.
func ErrRequestEntityTooLarge(message string) *Error {
	return NewError(http.StatusRequestEntityTooLarge, message).WithCode("PAYLOAD_TOO_LARGE")
}

// ErrUnprocessableEntity creates a 422 Unprocessable Entity error.
// Typically used for validation failures.
func ErrUnprocessableEntity(message string) *Error {
	return NewError(http.StatusUnprocessableEntity, message).WithCode("UNPROCESSABLE_ENTITY")
}

// ErrTooManyRequests creates a 429 Too Many Requests error.
func ErrTooManyRequests(message string) *Error {
	return NewError(http.StatusTooManyRequests, message).WithCode("TOO_MANY_REQUESTS")
}

// ErrInternal creates a 500 Internal Server Error.
func ErrInternal(message string) *Error {
	return NewError(http.StatusInternalServerError, message).WithCode("INTERNAL")
}

// ErrServiceUnavailable creates a 503 Service Unavailable error.
func ErrServiceUnavailable(message string) *Error {
	return NewError(http.StatusServiceUnavailable, message).WithCode("SERVICE_UNAVAILABLE")
}

// ============================================
// Validation Errors
// ============================================

// ValidationError represents a single field validation error.
type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ValidationErrors creates a 400 Bad Request error with validation details.
func ValidationErrors(errs []ValidationError) *Error {
	return ErrBadRequest("One or more fields failed validation").
		WithCode("VALIDATION_ERROR").
		WithDetail("errors", errs)
}

// ============================================
// Field Errors
// ============================================

// FieldError represents a single field validation error with path support.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
	Value   any    `json:"value,omitempty"`
	Path    string `json:"path,omitempty"`
}

// Error implements the error interface for FieldError.
func (fe FieldError) Error() string {
	if fe.Path != "" {
		return fe.Path + "." + fe.Field + ": " + fe.Message
	}
	return fe.Field + ": " + fe.Message
}

// FieldErrors is a collection of field validation errors.
type FieldErrors []FieldError

// Error implements the error interface.
func (fe FieldErrors) Error() string {
	if len(fe) == 0 {
		return "validation errors"
	}
	if len(fe) == 1 {
		return fe[0].Message
	}
	return fmt.Sprintf("%d validation errors", len(fe))
}

// ToValidationErrors converts FieldErrors to ValidationError slice.
func (fe FieldErrors) ToValidationErrors() []ValidationError {
	validationErrors := make([]ValidationError, len(fe))
	for i, e := range fe {
		validationErrors[i] = ValidationError{
			Field:   e.Field,
			Message: e.Message,
		}
	}
	return validationErrors
}

// AddFieldError adds a field error to the collection.
func (fe *FieldErrors) AddFieldError(field, message string, value any, path ...string) *FieldError {
	var p string
	if len(path) > 0 {
		p = path[0]
	}
	fieldErr := FieldError{
		Field:   field,
		Message: message,
		Value:   value,
		Path:    p,
	}
	*fe = append(*fe, fieldErr)
	return &fieldErr
}

// NewFieldErrors creates a new FieldErrors collection.
func NewFieldErrors() *FieldErrors {
	return &FieldErrors{}
}

// RequiredFieldError creates a field error for required field missing.
func RequiredFieldError(field string, path ...string) FieldError {
	var p string
	if len(path) > 0 {
		p = path[0]
	}
	return FieldError{
		Field:   field,
		Message: "required field is missing",
		Path:    p,
	}
}

// InvalidTypeError creates a field error for type mismatch.
func InvalidTypeError(field string, expected, actual string, value any, path ...string) FieldError {
	var p string
	if len(path) > 0 {
		p = path[0]
	}
	return FieldError{
		Field:   field,
		Message: fmt.Sprintf("expected %s, got %s", expected, actual),
		Value:   value,
		Path:    p,
	}
}

// RangeError creates a field error for value out of range.
func RangeError(field string, min, max any, value any, path ...string) FieldError {
	var p string
	if len(path) > 0 {
		p = path[0]
	}
	return FieldError{
		Field:   field,
		Message: fmt.Sprintf("value must be between %v and %v", min, max),
		Value:   value,
		Path:    p,
	}
}

// LengthError creates a field error for length constraints.
func LengthError(field string, minLen, maxLen int, value any, path ...string) FieldError {
	var p string
	if len(path) > 0 {
		p = path[0]
	}
	msg := fmt.Sprintf("length must be between %d and %d characters", minLen, maxLen)
	if minLen == maxLen {
		msg = fmt.Sprintf("length must be exactly %d characters", minLen)
	}
	return FieldError{
		Field:   field,
		Message: msg,
		Value:   value,
		Path:    p,
	}
}

// PatternError creates a field error for pattern mismatch.
func PatternError(field, pattern string, value any, path ...string) FieldError {
	var p string
	if len(path) > 0 {
		p = path[0]
	}
	return FieldError{
		Field:   field,
		Message: fmt.Sprintf("must match pattern: %s", pattern),
		Value:   value,
		Path:    p,
	}
}

// CustomValidationError creates a custom validation error.
func CustomValidationError(field, message string, value any, path ...string) FieldError {
	var p string
	if len(path) > 0 {
		p = path[0]
	}
	return FieldError{
		Field:   field,
		Message: message,
		Value:   value,
		Path:    p,
	}
}

// ============================================
// Error Handler Configuration
// ============================================

// ErrorHandlerConfig configures how errors are handled and presented.
type ErrorHandlerConfig struct {
	// IncludeStackTrace includes stack traces in error responses (development mode)
	IncludeStackTrace bool
	// IncludeDetails includes error details in responses
	IncludeDetails bool
	// DefaultMessage is used when error message should not be exposed
	DefaultMessage string
	// OnError is called when an error occurs (for logging/metrics)
	OnError func(err error, statusCode int)
}

// DefaultErrorHandlerConfig provides sensible defaults.
var DefaultErrorHandlerConfig = ErrorHandlerConfig{
	IncludeStackTrace: false,
	IncludeDetails:    true,
	DefaultMessage:    "An error occurred",
}

// defaultCodeForStatus returns a default error code for an HTTP status.
// Used when NewError is called directly without a code.
func defaultCodeForStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "BAD_REQUEST"
	case http.StatusUnauthorized:
		return "UNAUTHORIZED"
	case http.StatusForbidden:
		return "FORBIDDEN"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusConflict:
		return "CONFLICT"
	case http.StatusPreconditionFailed:
		return "PRECONDITION_FAILED"
	case http.StatusRequestEntityTooLarge:
		return "PAYLOAD_TOO_LARGE"
	case http.StatusUnprocessableEntity:
		return "UNPROCESSABLE_ENTITY"
	case http.StatusTooManyRequests:
		return "TOO_MANY_REQUESTS"
	case http.StatusInternalServerError:
		return "INTERNAL"
	case http.StatusServiceUnavailable:
		return "SERVICE_UNAVAILABLE"
	default:
		return "ERROR"
	}
}
