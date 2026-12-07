package server

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultRequestLogPageSize = 20
	maxRequestLogPageSize     = 100
)

func (s *Server) handleAdminRequestLogs(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r, "audit", r.Method)
	if !ok {
		return
	}
	query, err := s.requestLogQueryForUser(user, r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	// The page response keeps carrying the range-wide summary (independent of the
	// status filter) because the API key detail view reads these counters from this
	// endpoint instead of calling /api/admin/audit/requests/summary.
	page, err := s.store.QueryRequestLogs(query)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !s.canViewGlobalOperations(user) {
		for index := range page.Data {
			page.Data[index].ProviderCostUSD = 0
		}
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleAdminRequestLogSummary(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireAdmin(w, r, "audit", r.Method)
	if !ok {
		return
	}
	query, err := s.requestLogQueryForUser(user, r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	summary, err := s.store.QueryRequestLogSummary(query)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) requestLogQueryForUser(user AdminUser, r *http.Request) (RequestLogQuery, error) {
	page, err := positiveRequestLogQueryInt(r.URL.Query().Get("page"), 1)
	if err != nil {
		return RequestLogQuery{}, err
	}
	pageSize, err := positiveRequestLogQueryInt(r.URL.Query().Get("page_size"), defaultRequestLogPageSize)
	if err != nil {
		return RequestLogQuery{}, err
	}
	if pageSize > maxRequestLogPageSize {
		pageSize = maxRequestLogPageSize
	}
	if page-1 > int(^uint(0)>>1)/pageSize {
		return RequestLogQuery{}, NewHTTPError(http.StatusBadRequest, "invalid_request", "page offset is too large")
	}
	since, err := parseRequestLogQueryTime("since", r.URL.Query().Get("since"))
	if err != nil {
		return RequestLogQuery{}, err
	}
	until, err := parseRequestLogQueryTime("until", r.URL.Query().Get("until"))
	if err != nil {
		return RequestLogQuery{}, err
	}
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		return RequestLogQuery{}, NewHTTPError(http.StatusBadRequest, "invalid_request", "since must be before or equal to until")
	}
	timeRange := strings.TrimSpace(r.URL.Query().Get("time_range"))
	if timeRange != "" && timeRange != "all" {
		return RequestLogQuery{}, NewHTTPError(http.StatusBadRequest, "invalid_request", "time_range must be all when provided")
	}
	query := RequestLogQuery{
		Page:      page,
		PageSize:  pageSize,
		Status:    strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status"))),
		Keyword:   strings.TrimSpace(r.URL.Query().Get("q")),
		ModelName: strings.TrimSpace(r.URL.Query().Get("model")),
		Since:     since,
		Until:     until,
		Global:    s.canViewGlobalOperations(user),
	}
	if query.Status == "" {
		query.Status = "all"
	}
	if query.Status != "all" && query.Status != "ok" && query.Status != "error" {
		return RequestLogQuery{}, NewHTTPError(http.StatusBadRequest, "invalid_request", "status must be all, ok, or error")
	}
	if query.Since.IsZero() && query.Until.IsZero() && timeRange != "all" {
		query.Until = time.Now().UTC()
		query.Since = query.Until.Add(-24 * time.Hour)
	}
	apiKeyID := strings.TrimSpace(r.URL.Query().Get("api_key_id"))
	if apiKeyID != "" {
		key, err := s.findAPIKey(apiKeyID)
		if err != nil {
			return RequestLogQuery{}, err
		}
		if !s.canAccessAPIKey(user, key) {
			return RequestLogQuery{}, NewHTTPError(http.StatusForbidden, "api_key_forbidden", "API key is not available for this user")
		}
		query.Global = false
		query.ProjectIDs = nil
		query.APIKeyIDs = []string{apiKeyID}
		return query, nil
	}
	if query.Global {
		return query, nil
	}
	if normalizeAdminRole(user.Role) == "team_leader" {
		query.ProjectIDs = trueMapKeys(s.visibleProjectIDSet(user))
	}
	query.APIKeyIDs = trueMapKeys(s.visibleAPIKeyIDSet(user))
	return query, nil
}

func parseRequestLogQueryTime(name, value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, NewHTTPError(http.StatusBadRequest, "invalid_request", name+" must be an RFC3339 timestamp")
	}
	return parsed.UTC(), nil
}

func positiveRequestLogQueryInt(value string, fallback int) (int, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 1 {
		return 0, NewHTTPError(http.StatusBadRequest, "invalid_request", "page and page_size must be positive integers")
	}
	return parsed, nil
}

func trueMapKeys(values map[string]bool) []string {
	keys := make([]string, 0, len(values))
	for key, include := range values {
		if include {
			keys = append(keys, key)
		}
	}
	return keys
}
