package server

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Native clients are registered by platform administrators as generic
// resources. The resource ID is the OAuth client_id, and the redirect URI is
// a loopback http URL whose port the client chooses per sign-in (RFC 8252
// section 7.3).

const (
	nativeClientResourceKind     = "native-clients"
	nativeClientRedirectURIField = "redirect_uri"
	consolePublicURLField        = "console_public_url"
)

var nativeClientIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func validateNativeClientMutation(creating bool, req AdminResource) error {
	if creating && req.ID != "" && !nativeClientIDPattern.MatchString(req.ID) {
		return NewHTTPError(http.StatusBadRequest, "invalid_native_client_id", "Client ID must be 1-64 letters, digits, dots, underscores or hyphens and start with a letter or digit")
	}
	if creating || req.Fields != nil {
		if _, ok := parseNativeClientRedirectURI(stringField(req.Fields, nativeClientRedirectURIField)); !ok {
			return NewHTTPError(http.StatusBadRequest, "invalid_native_client_redirect_uri", "Redirect URI must be an http loopback URL without query or fragment, such as http://127.0.0.1/callback")
		}
	}
	return nil
}

func parseNativeClientRedirectURI(raw string) (*url.URL, bool) {
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "http" || target.Opaque != "" || target.User != nil ||
		target.RawQuery != "" || target.ForceQuery || target.Fragment != "" || !isOAuthLoopbackHost(target.Hostname()) {
		return nil, false
	}
	return target, true
}

// nativeClientRedirectMatches reports whether a requested redirect URI equals
// the registered one in everything but the port.
func nativeClientRedirectMatches(registered string, requested string) bool {
	want, ok := parseNativeClientRedirectURI(registered)
	if !ok {
		return false
	}
	got, ok := parseNativeClientRedirectURI(requested)
	return ok && strings.EqualFold(want.Hostname(), got.Hostname()) && want.EscapedPath() == got.EscapedPath()
}

// nativeClient returns the registered client and whether it is active. A
// failed read is an error, never an unknown client.
func (s *Server) nativeClient(clientID string) (AdminResource, bool, error) {
	clients, err := s.store.ListResourcesChecked(nativeClientResourceKind)
	if err != nil {
		return AdminResource{}, false, err
	}
	for _, client := range clients {
		if client.ID == clientID {
			return client, client.Status == StatusActive, nil
		}
	}
	return AdminResource{}, false, nil
}

func validateConsolePublicURLSetting(fields map[string]any) error {
	raw := strings.TrimSpace(stringField(fields, consolePublicURLField))
	if raw == "" {
		return nil
	}
	target, err := url.Parse(raw)
	if err != nil || (target.Scheme != "https" && target.Scheme != "http") || target.Host == "" ||
		target.User != nil || target.RawQuery != "" || target.Fragment != "" {
		return NewHTTPError(http.StatusBadRequest, "invalid_console_public_url", "Console public URL must be an absolute http or https URL without query or fragment")
	}
	return nil
}

// consolePageURL returns the absolute URL of a console page. The configured
// console public URL keeps its path for sub-path deployments; otherwise the
// console origin is derived as for password reset links.
func (s *Server) consolePageURL(r *http.Request, page string) string {
	settings, _ := s.findResource("settings", gatewaySettingsID)
	if configured := strings.TrimSpace(stringField(settings.Fields, consolePublicURLField)); configured != "" {
		return strings.TrimRight(configured, "/") + page
	}
	origin, ok := normalizedOAuthOrigin(canonicalOAuthReturnURL(s.config, r), false)
	if !ok {
		origin = "http://localhost:3000"
	}
	return origin + page
}
