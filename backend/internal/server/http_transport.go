package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) recordAdminAudit(r *http.Request, user AdminUser, action string, resourceType string, resourceID string, before any, after any) {
	s.recordAdminAuditWithStatus(r, user, action, resourceType, resourceID, "success", "", before, after)
}

func (s *Server) recordAdminAuditWithStatus(r *http.Request, user AdminUser, action string, resourceType string, resourceID string, status string, message string, before any, after any) {
	s.store.RecordAuditEvent(AuditEvent{
		ActorUserID:    user.ID,
		ActorName:      user.Name,
		ActorRole:      user.Role,
		Action:         action,
		ResourceType:   resourceType,
		ResourceID:     resourceID,
		Status:         status,
		Message:        message,
		BeforeSnapshot: auditSnapshotJSON(before),
		AfterSnapshot:  auditSnapshotJSON(after),
		IP:             s.clientIP(r),
		UserAgent:      r.UserAgent(),
	})
}

func snapshotJSON(value any) string {
	if value == nil {
		return ""
	}
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(data)
}

func auditSnapshotJSON(value any) string {
	if value == nil {
		return ""
	}
	return snapshotJSON(redactAuditPayload(value))
}

func redactAuditEventsForResponse(events []AuditEvent) []AuditEvent {
	redacted := make([]AuditEvent, len(events))
	for index, event := range events {
		event.BeforeSnapshot = redactStoredAuditSnapshot(event.BeforeSnapshot)
		event.AfterSnapshot = redactStoredAuditSnapshot(event.AfterSnapshot)
		if isAlertDeliveryAuditEvent(event) {
			event.BeforeSnapshot = redactAlertDeliveryAuditSnapshot(event.BeforeSnapshot)
			event.AfterSnapshot = redactAlertDeliveryAuditSnapshot(event.AfterSnapshot)
		}
		redacted[index] = event
	}
	return redacted
}

func redactStoredAuditSnapshot(snapshot string) string {
	if strings.TrimSpace(snapshot) == "" {
		return ""
	}
	var decoded any
	if err := json.Unmarshal([]byte(snapshot), &decoded); err != nil {
		return ""
	}
	return auditSnapshotJSON(decoded)
}

func stringifyCSV(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return strings.Trim(snapshotJSON(typed), `"`)
	}
}

func bearerToken(r *http.Request) string {
	auth := r.Header.Get("authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
}

// errEmptyRequestBody marks a request that carried no JSON value at all. It renders
// as a 400 so strict endpoints reject it, but decodeJSONOptional recognizes it and
// treats an absent body as acceptable.
var errEmptyRequestBody = NewHTTPError(http.StatusBadRequest, "invalid_request", "request body is required")

// decodeJSON decodes the request body into target using the global JSON body limit.
func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, target any) error {
	return s.decodeJSONLimit(w, r, target, s.config.MaxJSONRequestBytes)
}

// decodeJSONOptional behaves like decodeJSON but treats a completely empty body as
// success, leaving target at its zero value. Used by endpoints whose JSON body is
// optional.
func (s *Server) decodeJSONOptional(w http.ResponseWriter, r *http.Request, target any) error {
	if err := s.decodeJSONLimit(w, r, target, s.config.MaxJSONRequestBytes); err != nil && !errors.Is(err, errEmptyRequestBody) {
		return err
	}
	return nil
}

// decodeJSONLimit decodes the request body into target, rejecting bodies larger
// than limit with a 413 instead of silently truncating. http.MaxBytesReader caps the
// total bytes read at limit and aborts the read early once it is exceeded, so an
// over-limit request is rejected without reading the rest of the body. Note that
// encoding/json buffers the full top-level value before unmarshalling, so worst-case
// memory per in-flight request is still on the order of limit; the ceiling
// (maxConfigurableRequestBytes) and conservative defaults bound that. A non-positive
// limit falls back to the default so a zero-value Config (e.g. in tests) still
// enforces a sane ceiling.
func (s *Server) decodeJSONLimit(w http.ResponseWriter, r *http.Request, target any, limit int64) error {
	defer r.Body.Close()
	if limit <= 0 {
		limit = defaultMaxJSONRequestBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return decodeJSONError(err, limit)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return NewHTTPError(http.StatusBadRequest, "invalid_request", "request body must contain a single JSON value")
		}
		return decodeJSONError(err, limit)
	}
	return nil
}

func decodeJSONError(err error, limit int64) error {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return NewHTTPError(http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("request body exceeds %d bytes", limit))
	}
	if errors.Is(err, io.EOF) {
		return errEmptyRequestBody
	}
	return NewHTTPError(http.StatusBadRequest, "invalid_request", err.Error())
}

// isPayloadTooLarge reports whether a decode error is the typed 413 returned when a
// request body exceeds its configured limit. Handlers that otherwise replace decode
// failures with a bespoke 400 use this to let the 413 payload-too-large contract
// through unchanged, keeping the 400 only for malformed or invalid payloads.
func isPayloadTooLarge(err error) bool {
	if err == nil {
		return false
	}
	return AsHTTPError(err).Status == http.StatusRequestEntityTooLarge
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	httpErr := AsHTTPError(err)
	requestID := errorResponseHeaders(w, err)
	errorPayload := map[string]any{
		"message": httpErr.Message,
		"type":    httpErr.Code,
		"code":    httpErr.Code,
	}
	if httpErr.Details != nil {
		errorPayload["details"] = httpErr.Details
	}
	writeJSON(w, httpErr.Status, map[string]any{
		"error":      errorPayload,
		"request_id": requestID,
	})
}

func writeRateLimitHeaders(header http.Header, values map[string]string) {
	for key, value := range values {
		if strings.TrimSpace(value) != "" {
			header.Set(key, value)
		}
	}
}

// errorResponseHeaders installs the headers every error response carries and
// returns the request ID its body has to repeat. Retry-After among them: the
// upstream already said how long to wait, and answering 429 without it leaves the
// caller guessing.
func errorResponseHeaders(w http.ResponseWriter, err error) string {
	requestID := strings.TrimSpace(w.Header().Get("x-request-id"))
	if requestID == "" {
		requestID = NewID("req")
	}
	w.Header().Set("x-request-id", requestID)
	writeRateLimitHeaders(w.Header(), AsHTTPError(err).Headers)
	if retryAfter := providerErrorRetryAfter(err); retryAfter > 0 &&
		AsHTTPError(err).Status == http.StatusTooManyRequests &&
		w.Header().Get("retry-after") == "" {
		w.Header().Set("retry-after", strconv.Itoa(int(math.Ceil(retryAfter.Seconds()))))
	}
	return requestID
}

func (s *Server) recordRequestPayload(requestID string, requestPayload any, responsePayload any) {
	record, _, _ := s.auditPayloadRecord(requestPayload, responsePayload)
	s.store.RecordRequestPayload(requestID, record)
}

// auditPayloadRecord renders both snapshot directions once under the
// configured audit limits. The full bodies go to chunk storage; the previews
// bound the legacy inline columns and trace exports.
func (s *Server) auditPayloadRecord(requestPayload any, responsePayload any) (RequestPayloadRecord, string, string) {
	requestBody, requestTruncated := renderAuditPayload(requestPayload, s.auditLimits)
	responseBody, responseTruncated := renderAuditPayload(responsePayload, s.auditLimits)
	requestPreview := truncateAuditPreview(requestBody, s.auditLimits)
	responsePreview := truncateAuditPreview(responseBody, s.auditLimits)
	return RequestPayloadRecord{
		RequestBody:       requestBody,
		RequestPreview:    requestPreview,
		RequestTruncated:  requestTruncated,
		ResponseBody:      responseBody,
		ResponsePreview:   responsePreview,
		ResponseTruncated: responseTruncated,
	}, requestPreview, responsePreview
}

func redactAuditPayload(value any) any {
	raw, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return value
	}
	return redactAuditValue(decoded)
}

func redactAuditValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if isSensitiveAuditKey(key) {
				out[key] = "[redacted]"
				continue
			}
			out[key] = redactAuditValue(item)
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, redactAuditValue(item))
		}
		return out
	default:
		return value
	}
}

func isSensitiveAuditKey(key string) bool {
	normalized := strings.NewReplacer("_", "", "-", "", ".", "").Replace(strings.ToLower(key))
	switch normalized {
	case "authorization", "apikey", "apitoken", "accesstoken", "refreshtoken", "clientsecret", "secretkey", "password", "token", "secret",
		"bottoken", "telegrambottoken", "whatsappaccesstoken", "smtppassword", "signsecret", "dingtalksecret", "webhookurl", "url",
		"idtoken", "oauthtoken", "sessiontoken", "sessionjson", "credentialblob", "privatekey", "cookie", "setcookie":
		return true
	default:
		return strings.Contains(normalized, "authorization") || strings.Contains(normalized, "password") || strings.Contains(normalized, "secret")
	}
}

func auditErrorPayload(err error, requestID string) map[string]any {
	httpErr := AsHTTPError(err)
	errorPayload := map[string]any{
		"message": httpErr.Message,
		"type":    httpErr.Code,
		"code":    httpErr.Code,
	}
	if httpErr.Details != nil {
		errorPayload["details"] = httpErr.Details
	}
	return map[string]any{
		"error":      errorPayload,
		"request_id": requestID,
	}
}

func auditStreamPayload(status int, code string, err error) map[string]any {
	payload := map[string]any{
		"stream":      true,
		"captured":    false,
		"status_code": status,
	}
	if err != nil {
		payload["error"] = map[string]any{
			"message": errorMessage(err),
			"type":    code,
			"code":    code,
		}
	}
	return payload
}

func statusAndCode(err error) (int, string) {
	if err == nil {
		return http.StatusOK, ""
	}
	httpErr := AsHTTPError(err)
	return httpErr.Status, httpErr.Code
}

func (s *Server) clientIP(r *http.Request) string {
	remoteIP := requestRemoteIP(r)
	if !ipMatchesTrustedProxy(remoteIP, s.config.TrustedProxyCIDRs) {
		return remoteIP
	}
	forwarded := strings.Split(r.Header.Get("x-forwarded-for"), ",")
	parsed := make([]string, 0, len(forwarded))
	for _, value := range forwarded {
		value = strings.TrimSpace(value)
		ip := net.ParseIP(value)
		if value == "" || ip == nil {
			return remoteIP
		}
		parsed = append(parsed, ip.String())
	}
	for index := len(parsed) - 1; index >= 0; index-- {
		if !ipMatchesTrustedProxy(parsed[index], s.config.TrustedProxyCIDRs) {
			return parsed[index]
		}
	}
	if len(parsed) > 0 {
		return parsed[0]
	}
	return remoteIP
}

func requestRemoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.Trim(strings.TrimSpace(r.RemoteAddr), "[]")
}

func ipMatchesTrustedProxy(rawIP string, trusted []string) bool {
	ip := net.ParseIP(strings.TrimSpace(rawIP))
	if ip == nil {
		return false
	}
	for _, entry := range trusted {
		entry = strings.TrimSpace(entry)
		if candidate := net.ParseIP(entry); candidate != nil && candidate.Equal(ip) {
			return true
		}
		if _, network, err := net.ParseCIDR(entry); err == nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

func isDevEnvironment(environment string) bool {
	switch strings.ToLower(strings.TrimSpace(environment)) {
	case "dev", "development", "local", "test":
		return true
	}
	return false
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")

		// Determine allowed origins: use explicit config if set, otherwise derive from PublicBaseURL
		allowedOrigins := s.config.CORSAllowedOrigins
		if len(allowedOrigins) == 0 && s.config.PublicBaseURL != "" {
			// The public base URL may carry the deployment path prefix, while a
			// browser Origin never does. An unparsable value must stay in the
			// list so the dev convenience branch cannot start authorizing it.
			allowedOrigins = []string{s.config.PublicBaseURL}
			if origin, ok := normalizedOAuthOrigin(s.config.PublicBaseURL, false); ok {
				allowedOrigins = []string{origin}
			}
		}

		// If request has Origin header and we have an allowed origins list, validate it
		if origin != "" && len(allowedOrigins) > 0 {
			allowed := false
			for _, allowedOrigin := range allowedOrigins {
				if origin == strings.TrimSpace(allowedOrigin) {
					allowed = true
					break
				}
			}
			if allowed {
				w.Header().Set("access-control-allow-origin", origin)
				w.Header().Set("access-control-allow-credentials", "true")
				w.Header().Add("Vary", "Origin")
			} else {
				// Origin not in allowlist, deny credentials but allow simple requests
				w.Header().Set("access-control-allow-origin", "*")
			}
		} else if origin != "" && isDevEnvironment(s.config.Environment) {
			// Dev environment without an allowlist: echo origin with credentials
			// for convenience. Never do this in production, where an explicit
			// allowlist (or PublicBaseURL) is required to authorize credentials.
			w.Header().Set("access-control-allow-origin", origin)
			w.Header().Set("access-control-allow-credentials", "true")
			w.Header().Add("Vary", "Origin")
		} else {
			// No Origin header, or production with no configured allowlist:
			// allow simple cross-origin requests but never credentials.
			w.Header().Set("access-control-allow-origin", "*")
			if origin != "" {
				w.Header().Add("Vary", "Origin")
			}
		}

		w.Header().Set("access-control-allow-methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
		allowHeaders := "authorization,content-type"
		if reqHeaders := r.Header.Get("access-control-request-headers"); reqHeaders != "" {
			seen := map[string]bool{"authorization": true, "content-type": true}
			for _, h := range strings.Split(reqHeaders, ",") {
				h = strings.ToLower(strings.TrimSpace(h))
				if h != "" && !seen[h] {
					allowHeaders += "," + h
					seen[h] = true
				}
			}
		}
		w.Header().Set("access-control-allow-headers", allowHeaders)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAdminSystemDBStatus(w http.ResponseWriter, r *http.Request) {
	// Verify administrator permissions.
	if _, ok := s.requireAdmin(w, r, "system", r.Method); !ok {
		return
	}

	// Retrieve the database status.
	status, err := s.store.GetDatabaseStatus()
	if err != nil {
		log.Printf("[tokenhub] failed to get database status: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	// Return the JSON response.
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(status); err != nil {
		log.Printf("[tokenhub] failed to encode database status response: %v", err)
	}
}
