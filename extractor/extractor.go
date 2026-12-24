package extractor

import (
	"context"
	"encoding"
	"encoding/xml"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/suryakencana007/espresso/v2/internal/bodylimit"
	"github.com/suryakencana007/espresso/v2/internal/validatehook"
)

// defaultBodyLimit is the fallback body cap when no Router-scoped
// WithJSONBodyLimit is configured — matches espresso.MaxPayloadSize
// (1 MB). Kept as a local constant so the extractor package stays a leaf
// with no back-edge to the root; the value is verified by an
// import-direction test in the root package.
const defaultBodyLimit int64 = 1 * 1024 * 1024

type fieldInfo struct {
	index    int
	name     string
	required bool
	kind     reflect.Kind
}

var structFieldCache sync.Map

func getCachedFields(t reflect.Type, tagName string) []fieldInfo {
	key := fmt.Sprintf("%p|%s", t, tagName)

	if cached, ok := structFieldCache.Load(key); ok {
		return cached.([]fieldInfo) //nolint:errcheck // type guaranteed by LoadOrStore
	}

	fields := buildFieldInfo(t, tagName)
	cached, _ := structFieldCache.LoadOrStore(key, fields)
	return cached.([]fieldInfo) //nolint:errcheck // type guaranteed by LoadOrStore
}

func buildFieldInfo(t reflect.Type, tagName string) []fieldInfo {
	fields := make([]fieldInfo, 0)
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		tag := field.Tag.Get(tagName)
		if tag == "" || tag == "-" {
			continue
		}

		parts := strings.Split(tag, ",")
		name := parts[0]
		required := len(parts) > 1 && parts[1] == "required"

		fields = append(fields, fieldInfo{
			index:    i,
			name:     name,
			required: required,
			kind:     field.Type.Kind(),
		})
	}
	return fields
}

// QueryExtractor extracts URL query parameters into a struct.
// Uses struct tags with `query:"name"` to map query params to struct fields.
// Supports required fields with `query:"name,required"`.
type QueryExtractor[T any] struct {
	Data T
}

// Extract populates the struct from URL query parameters.
func (q *QueryExtractor[T]) Extract(r *http.Request) error {
	if err := extractStructTags(&q.Data, r.URL.Query(), "query"); err != nil {
		return err
	}
	return validatehook.Run(&q.Data)
}

// Reset clears the extractor data for reuse.
func (q *QueryExtractor[T]) Reset() {
	var zero T
	q.Data = zero
}

// FormExtractor extracts application/x-www-form-urlencoded data.
// Similar to QueryExtractor but reads from request body for POST/PUT forms.
type FormExtractor[T any] struct {
	Data T
}

// Extract populates the struct from form data in the request body.
func (f *FormExtractor[T]) Extract(r *http.Request) error {
	defer func() { _, _ = io.Copy(io.Discard, r.Body); _ = r.Body.Close() }()
	if err := r.ParseForm(); err != nil {
		return err
	}
	if err := extractStructTags(&f.Data, r.Form, "form"); err != nil {
		return err
	}
	return validatehook.Run(&f.Data)
}

// Reset clears the extractor data for reuse.
func (f *FormExtractor[T]) Reset() {
	var zero T
	f.Data = zero
}

// FileInfo contains metadata about an uploaded file.
type FileInfo struct {
	Filename string
	Size     int64
	Header   textproto.MIMEHeader
}

// MultipartExtractor extracts multipart/form-data including file uploads.
// Uses struct tags with `form:"name"` for regular fields and `file:"name"` for files.
// Supports required fields with `form:"name,required"` and `file:"name,required"`.
type MultipartExtractor[T any] struct {
	Data T
}

// Extract populates the struct from multipart form data.
func (m *MultipartExtractor[T]) Extract(r *http.Request) error {
	defer func() { _, _ = io.Copy(io.Discard, r.Body); _ = r.Body.Close() }()

	if err := r.ParseMultipartForm(32 << 20); err != nil { // 32 MB max memory
		return err
	}

	if r.MultipartForm == nil {
		return nil
	}

	if err := extractStructTagsFromMultipart(&m.Data, r.MultipartForm); err != nil {
		return err
	}
	return validatehook.Run(&m.Data)
}

// Reset clears the extractor data for reuse.
func (m *MultipartExtractor[T]) Reset() {
	var zero T
	m.Data = zero
}

// Multipart is a type alias for MultipartExtractor[T].
type Multipart[T any] = MultipartExtractor[T]

// FileExtractor extracts a single file from multipart form data.
// Use for handlers that accept a single file upload.
type FileExtractor struct {
	File FileInfo
}

// Extract reads the file from the multipart form.
// The form field name must be "file" or specified via `file:"fieldname"` tag.
func (f *FileExtractor) Extract(r *http.Request) error {
	defer func() { _, _ = io.Copy(io.Discard, r.Body); _ = r.Body.Close() }()

	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return err
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()

	f.File = FileInfo{
		Filename: header.Filename,
		Size:     header.Size,
		Header:   header.Header,
	}

	return nil
}

// Reset clears the extractor data for reuse.
func (f *FileExtractor) Reset() {
	f.File = FileInfo{}
}

// File is a type alias for FileExtractor.
type File = FileExtractor

// FilesExtractor extracts multiple files from multipart form data.
type FilesExtractor struct {
	Files []FileInfo
}

// Extract reads all files from the multipart form.
// The form field name must be "files" or specified via `files:"fieldname"` tag.
func (f *FilesExtractor) Extract(r *http.Request) error {
	defer func() { _, _ = io.Copy(io.Discard, r.Body); _ = r.Body.Close() }()

	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return err
	}

	if r.MultipartForm == nil || r.MultipartForm.File == nil {
		return nil
	}

	headers, ok := r.MultipartForm.File["files"]
	if !ok {
		return nil
	}

	f.Files = make([]FileInfo, 0, len(headers))
	for _, header := range headers {
		f.Files = append(f.Files, FileInfo{
			Filename: header.Filename,
			Size:     header.Size,
			Header:   header.Header,
		})
	}

	return nil
}

// Reset clears the extractor data for reuse.
func (f *FilesExtractor) Reset() {
	f.Files = nil
}

// Files is a type alias for FilesExtractor.
type Files = FilesExtractor

// PathExtractor extracts path parameters from the URL.
// Uses Go 1.22+ r.PathValue() for native path parameter extraction.
type PathExtractor[T any] struct{ Data T }

// Extract populates the struct from URL path parameters.
func (p *PathExtractor[T]) Extract(r *http.Request) error {
	if err := extractStructTagsPathParams(&p.Data, r, "path"); err != nil {
		return err
	}
	return validatehook.Run(&p.Data)
}

// Reset clears the extractor data for reuse.
func (p *PathExtractor[T]) Reset() {
	var zero T
	p.Data = zero
}

// HeaderExtractor extracts HTTP headers into a struct.
// Uses struct tags with `header:"name"` to map headers to struct fields.
type HeaderExtractor[T any] struct {
	Data T
}

// Extract populates the struct from HTTP headers.
func (h *HeaderExtractor[T]) Extract(r *http.Request) error {
	if err := extractStructTagsFromHeaders(&h.Data, r.Header); err != nil {
		return err
	}
	return validatehook.Run(&h.Data)
}

// Reset clears the extractor data for reuse.
func (h *HeaderExtractor[T]) Reset() {
	var zero T
	h.Data = zero
}

// CookieExtractor extracts HTTP cookies into a struct.
// Uses struct tags with `cookie:"name"` to map cookies to struct fields.
// Supports required fields with `cookie:"name,required"`.
type CookieExtractor[T any] struct {
	Data T
}

// Extract populates the struct from HTTP cookies.
func (c *CookieExtractor[T]) Extract(r *http.Request) error {
	if err := extractStructTagsFromCookies(&c.Data, r.Cookies()); err != nil {
		return err
	}
	return validatehook.Run(&c.Data)
}

// Reset clears the extractor data for reuse.
func (c *CookieExtractor[T]) Reset() {
	var zero T
	c.Data = zero
}

// Cookie is a type alias for CookieExtractor[T].
type Cookie[T any] = CookieExtractor[T]

// RawBodyExtractor extracts the raw request body as bytes.
// Reset retains the backing array for slices ≤ 64 KiB so repeated
// requests hitting the same pooled handler amortize the allocation; a
// previous godoc line claiming shared pooled byte-slices is dropped
// because the framework does not maintain any such pool — retention is
// purely per-pooled-handler on the sync.Pool of RawBodyExtractor structs.
type RawBodyExtractor struct {
	Data []byte
}

// Extract reads the raw request body into Data, capped at the router's
// configured JSON body limit (Router.WithJSONBodyLimit, default 1 MB).
// Bodies larger than the cap return an error wrapping
// bodylimit.ErrBodyTooLarge; writeExtractError in the root package
// translates that sentinel to a 413 Payload Too Large envelope.
func (rb *RawBodyExtractor) Extract(r *http.Request) error {
	defer func() { _, _ = io.Copy(io.Discard, r.Body); _ = r.Body.Close() }()

	limit := bodylimit.From(r.Context(), defaultBodyLimit)
	data, err := bodylimit.ReadAllLimited(r.Body, limit)
	if err != nil {
		return err
	}
	rb.Data = data
	return nil
}

// Reset clears the extractor data for reuse.
// Releases large buffers back to pool to prevent memory bloat.
func (rb *RawBodyExtractor) Reset() {
	if cap(rb.Data) > 64*1024 {
		rb.Data = nil
	} else {
		rb.Data = rb.Data[:0]
	}
}

// RawBodyWithHeadersExtractor extracts the raw request body alongside
// structured headers in a single read pass. Useful for webhook receivers
// that verify HMAC against the unparsed payload while reading provider-
// specific signature headers.
//
// The H type uses the same `header:"Name,required"` struct-tag convention
// as HeaderExtractor[T]. Body is the unmodified request body — the
// framework never decodes it, so HMAC computations operate on bytes the
// sender produced.
//
// Example:
//
//	type GitHubHeaders struct {
//	    Signature string `header:"X-Hub-Signature-256,required"`
//	    Event     string `header:"X-GitHub-Event,required"`
//	}
//
//	func handle(ctx context.Context, req *extractor.RawBodyWithHeaders[GitHubHeaders]) (espresso.Status, error) {
//	    if !verifyHMAC(req.Body, req.Headers.Signature, secret) {
//	        return 0, espresso.ErrUnauthorized("invalid signature")
//	    }
//	    // dispatch on req.Headers.Event...
//	    return espresso.Status(http.StatusNoContent), nil
//	}
type RawBodyWithHeadersExtractor[H any] struct {
	Body    []byte
	Headers H
}

// Extract reads the raw body and populates Headers from the request's
// HTTP headers. Body is read first (bounded by Router.WithJSONBodyLimit,
// default 1 MB) so a header-extraction failure still drains the body
// (matching RawBodyExtractor's drain-and-close behavior). Bodies larger
// than the cap return bodylimit.ErrBodyTooLarge (via %w wrap) → 413.
func (rb *RawBodyWithHeadersExtractor[H]) Extract(r *http.Request) error {
	defer func() { _, _ = io.Copy(io.Discard, r.Body); _ = r.Body.Close() }()

	limit := bodylimit.From(r.Context(), defaultBodyLimit)
	body, err := bodylimit.ReadAllLimited(r.Body, limit)
	if err != nil {
		return err
	}
	rb.Body = body

	if err := extractStructTagsFromHeaders(&rb.Headers, r.Header); err != nil {
		return err
	}
	// Auto-validate Headers — Body stays raw bytes for HMAC verification.
	return validatehook.Run(&rb.Headers)
}

// Reset clears both fields for sync.Pool reuse. Releases large body
// buffers (>64KB) to prevent memory bloat, mirroring RawBodyExtractor.
func (rb *RawBodyWithHeadersExtractor[H]) Reset() {
	if cap(rb.Body) > 64*1024 {
		rb.Body = nil
	} else {
		rb.Body = rb.Body[:0]
	}
	var zero H
	rb.Headers = zero
}

// XMLExtractor extracts and decodes XML request body.
type XMLExtractor[T any] struct {
	Data T
}

// Extract decodes XML from the request body into Data. Reads the body
// under the router's WithJSONBodyLimit cap (default 1 MB); over-limit
// bodies return bodylimit.ErrBodyTooLarge → 413 without invoking the
// XML parser at all. Pre-reading the body before Unmarshal is the
// pattern that keeps this consistent with RawBody's over-limit handling.
func (x *XMLExtractor[T]) Extract(r *http.Request) error {
	defer func() { _, _ = io.Copy(io.Discard, r.Body); _ = r.Body.Close() }()

	limit := bodylimit.From(r.Context(), defaultBodyLimit)
	data, err := bodylimit.ReadAllLimited(r.Body, limit)
	if err != nil {
		return err
	}
	if err := xml.Unmarshal(data, &x.Data); err != nil {
		return err
	}
	return validatehook.Run(&x.Data)
}

// Reset clears the extractor data for reuse.
func (x *XMLExtractor[T]) Reset() {
	var zero T
	x.Data = zero
}

// WriteResponse writes the XML response to the HTTP response writer.
func (x *XMLExtractor[T]) WriteResponse(w http.ResponseWriter) error {
	// Marshal before committing the status line so a payload that cannot be
	// encoded does not leave a truncated response behind. (xml.Marshal + the
	// header is byte-identical to xml.Header + xml.NewEncoder(w).Encode.)
	body, err := xml.Marshal(x.Data)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/xml")
	status := 0
	if s, ok := any(x.Data).(interface{ StatusCode() int }); ok {
		status = s.StatusCode()
	}
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if _, err := w.Write([]byte(xml.Header)); err != nil {
		return err
	}
	_, err = w.Write(body)
	return err
}

// Query is a type alias for QueryExtractor[T].
type Query[T any] = QueryExtractor[T]

// Form is a type alias for FormExtractor[T].
type Form[T any] = FormExtractor[T]

// Path is a type alias for PathExtractor[T].
type Path[T any] = PathExtractor[T]

// Header is a type alias for HeaderExtractor[T].
type Header[T any] = HeaderExtractor[T]

// XML is a type alias for XMLExtractor[T].
type XML[T any] = XMLExtractor[T]

// RawBody is a type alias for RawBodyExtractor.
type RawBody = RawBodyExtractor

// RawBodyWithHeaders is a type alias for RawBodyWithHeadersExtractor[H].
type RawBodyWithHeaders[H any] = RawBodyWithHeadersExtractor[H]

// PathParamsKey is the context key for path parameters.
type PathParamsKey = struct{}

// PathParams stores path parameter key-value pairs.
type PathParams map[string]string

// SetPathParams stores path parameters in the request context.
func SetPathParams(r *http.Request, params PathParams) *http.Request {
	ctx := context.WithValue(r.Context(), PathParamsKey{}, params)
	return r.WithContext(ctx)
}

// GetPathParams retrieves path parameters from the request context.
func GetPathParams(r *http.Request) PathParams {
	params, _ := r.Context().Value(PathParamsKey{}).(PathParams)
	if params == nil {
		return make(PathParams)
	}
	return params
}

func extractStructTags[T any](target *T, values map[string][]string, tagName string) error {
	targetVal := reflect.ValueOf(target).Elem()
	targetType := targetVal.Type()

	fields := getCachedFields(targetType, tagName)

	for _, fi := range fields {
		fieldVal := targetVal.Field(fi.index)
		if !fieldVal.CanSet() {
			continue
		}

		vals, ok := values[fi.name]
		if !ok || len(vals) == 0 {
			if fi.required {
				fieldErr := RequiredFieldError(fi.name, tagName)
				return &fieldErr
			}
			continue
		}

		if err := setValueFromString(fieldVal, vals[0]); err != nil {
			return err
		}
	}

	return nil
}

func extractStructTagsFromMultipart[T any](target *T, form *multipart.Form) error {
	targetVal := reflect.ValueOf(target).Elem()
	targetType := targetVal.Type()

	if err := extractFormFields(targetVal, targetType, form); err != nil {
		return err
	}

	return extractFileFields(targetVal, targetType, form)
}

func extractFormFields(targetVal reflect.Value, targetType reflect.Type, form *multipart.Form) error {
	fields := getCachedFields(targetType, "form")
	for _, fi := range fields {
		fieldVal := targetVal.Field(fi.index)
		if !fieldVal.CanSet() {
			continue
		}

		vals, ok := form.Value[fi.name]
		if !ok || len(vals) == 0 {
			if fi.required {
				fieldErr := RequiredFieldError(fi.name, "form")
				return &fieldErr
			}
			continue
		}

		if err := setValueFromString(fieldVal, vals[0]); err != nil {
			return err
		}
	}
	return nil
}

func extractFileFields(targetVal reflect.Value, targetType reflect.Type, form *multipart.Form) error {
	fileFields := getCachedFields(targetType, "file")
	for _, fi := range fileFields {
		fieldVal := targetVal.Field(fi.index)
		if !fieldVal.CanSet() {
			continue
		}

		headers, ok := form.File[fi.name]
		if !ok || len(headers) == 0 {
			if fi.required {
				fieldErr := RequiredFieldError(fi.name, "file")
				return &fieldErr
			}
			continue
		}

		// Check if field is FileInfo, []FileInfo, or string (filename)
		switch fieldVal.Kind() {
		case reflect.Struct:
			if fieldVal.Type() == reflect.TypeFor[FileInfo]() {
				fieldVal.Set(reflect.ValueOf(FileInfo{
					Filename: headers[0].Filename,
					Size:     headers[0].Size,
					Header:   headers[0].Header,
				}))
			}
		case reflect.Slice:
			if fieldVal.Type().Elem() == reflect.TypeFor[FileInfo]() {
				files := make([]FileInfo, 0, len(headers))
				for _, header := range headers {
					files = append(files, FileInfo{
						Filename: header.Filename,
						Size:     header.Size,
						Header:   header.Header,
					})
				}
				fieldVal.Set(reflect.ValueOf(files))
			}
		case reflect.String:
			fieldVal.SetString(headers[0].Filename)
		}
	}
	return nil
}

func extractStructTagsPathParams[T any](target *T, r *http.Request, tagName string) error {
	targetVal := reflect.ValueOf(target).Elem()
	targetType := targetVal.Type()

	fields := getCachedFields(targetType, tagName)

	for _, fi := range fields {
		fieldVal := targetVal.Field(fi.index)
		if !fieldVal.CanSet() {
			continue
		}

		val := r.PathValue(fi.name)
		if val == "" {
			if fi.required {
				fieldErr := RequiredFieldError(fi.name, tagName)
				return &fieldErr
			}
			continue
		}

		if err := setValueFromString(fieldVal, val); err != nil {
			return err
		}
	}

	return nil
}

func extractStructTagsFromHeaders[T any](target *T, headers http.Header) error {
	targetVal := reflect.ValueOf(target).Elem()
	targetType := targetVal.Type()

	fields := getCachedFields(targetType, "header")

	for _, fi := range fields {
		fieldVal := targetVal.Field(fi.index)
		if !fieldVal.CanSet() {
			continue
		}

		val := headers.Get(fi.name)
		if val == "" {
			if fi.required {
				fieldErr := RequiredFieldError(fi.name, "header")
				return &fieldErr
			}
			continue
		}

		if err := setValueFromString(fieldVal, val); err != nil {
			return err
		}
	}

	return nil
}

func extractStructTagsFromCookies[T any](target *T, cookies []*http.Cookie) error {
	targetVal := reflect.ValueOf(target).Elem()
	targetType := targetVal.Type()

	fields := getCachedFields(targetType, "cookie")

	cookieMap := make(map[string]string, len(cookies))
	for _, cookie := range cookies {
		cookieMap[cookie.Name] = cookie.Value
	}

	for _, fi := range fields {
		fieldVal := targetVal.Field(fi.index)
		if !fieldVal.CanSet() {
			continue
		}

		val, ok := cookieMap[fi.name]
		if !ok {
			if fi.required {
				fieldErr := RequiredFieldError(fi.name, "cookie")
				return &fieldErr
			}
			continue
		}

		if err := setValueFromString(fieldVal, val); err != nil {
			return err
		}
	}

	return nil
}

func setValueFromString(v reflect.Value, s string) error {
	switch v.Kind() {
	case reflect.String:
		v.SetString(s)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return &TypeConversionError{
				Field:    "",
				Expected: "integer",
				Actual:   "invalid integer format",
				Value:    s,
			}
		}
		v.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return &TypeConversionError{
				Field:    "",
				Expected: "unsigned integer",
				Actual:   "invalid unsigned integer format",
				Value:    s,
			}
		}
		v.SetUint(n)
	case reflect.Float32, reflect.Float64:
		n, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return &TypeConversionError{
				Field:    "",
				Expected: "float",
				Actual:   "invalid float format",
				Value:    s,
			}
		}
		v.SetFloat(n)
	case reflect.Bool:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return &TypeConversionError{
				Field:    "",
				Expected: "boolean",
				Actual:   "invalid boolean format",
				Value:    s,
			}
		}
		v.SetBool(b)
	default:
		// A kind with no parser of its own may still read itself, such as a UUID.
		// The kinds above keep theirs, whatever methods their type has.
		if ok, err := setText(v, s); ok {
			return err
		}
		return &UnsupportedTypeError{
			Field:    "",
			Expected: "string, int, uint, float, or bool",
			Actual:   v.Type().String(),
		}
	}
	return nil
}

// setText fills v with its UnmarshalText, and reports whether it has one. A nil
// pointer is set only when the text could be read.
func setText(v reflect.Value, s string) (bool, error) {
	target := v
	switch {
	case v.Kind() == reflect.Pointer:
		target = reflect.New(v.Type().Elem())
	case v.CanAddr():
		target = v.Addr()
	}
	u, ok := target.Interface().(encoding.TextUnmarshaler)
	if !ok {
		return false, nil
	}
	if err := u.UnmarshalText([]byte(s)); err != nil {
		name := v.Type().String()
		return true, &TypeConversionError{Expected: name, Actual: "invalid " + name, Value: s}
	}
	if v.Kind() == reflect.Pointer {
		v.Set(target)
	}
	return true, nil
}

// TypeConversionError represents a failed string-to-type conversion during extraction.
type TypeConversionError struct {
	Field    string
	Expected string
	Actual   string
	Value    any
}

func (e *TypeConversionError) Error() string {
	if e.Field != "" {
		return fmt.Sprintf("field '%s': cannot convert %v to %s", e.Field, e.Value, e.Expected)
	}
	return fmt.Sprintf("cannot convert %v to %s", e.Value, e.Expected)
}

// ToFieldError converts TypeConversionError to a generic FieldError.
func (e *TypeConversionError) ToFieldError() FieldError {
	return FieldError{
		Field:   e.Field,
		Message: fmt.Sprintf("expected %s, got %s", e.Expected, e.Actual),
		Value:   e.Value,
	}
}

// UnsupportedTypeError represents an unsupported destination field type.
type UnsupportedTypeError struct {
	Field    string
	Expected string
	Actual   string
}

func (e *UnsupportedTypeError) Error() string {
	if e.Field != "" {
		return fmt.Sprintf("field '%s': unsupported type %s (expected %s)", e.Field, e.Actual, e.Expected)
	}
	return fmt.Sprintf("unsupported type: %s (expected %s)", e.Actual, e.Expected)
}

// ToFieldError converts UnsupportedTypeError to a generic FieldError.
func (e *UnsupportedTypeError) ToFieldError() FieldError {
	return FieldError{
		Field:   e.Field,
		Message: fmt.Sprintf("unsupported type: %s (expected %s)", e.Actual, e.Expected),
	}
}

// FieldError represents a single extraction or validation error for one field.
type FieldError struct {
	Field   string
	Message string
	Value   any
	Path    string
}

func (fe FieldError) Error() string {
	if fe.Path != "" {
		return fe.Path + "." + fe.Field + ": " + fe.Message
	}
	return fe.Field + ": " + fe.Message
}

// FieldErrors is a collection of FieldError values.
type FieldErrors []FieldError

func (fe FieldErrors) Error() string {
	if len(fe) == 0 {
		return "validation errors"
	}
	if len(fe) == 1 {
		return fe[0].Message
	}
	return fmt.Sprintf("%d validation errors", len(fe))
}

// ToValidationErrors converts FieldErrors into JSON-friendly validation errors.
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

// AddFieldError appends a new field error and returns the appended item.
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

// NewFieldErrors creates an empty FieldErrors collection.
func NewFieldErrors() *FieldErrors {
	return &FieldErrors{}
}

// RequiredFieldError creates an error for a missing required field.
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

// InvalidTypeError creates an error for a field with invalid type/value shape.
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

// ValidationError is a minimal field error structure for API responses.
type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}
