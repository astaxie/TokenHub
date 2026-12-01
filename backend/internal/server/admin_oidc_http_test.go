package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestManagedOIDCURLAcceptsHTTPAndHTTPS(t *testing.T) {
	for _, test := range []struct {
		name, target string
		want         bool
	}{
		{"https", "https://idp.example.test/jwks", true},
		{"loopback", "http://127.0.0.1:8080/jwks", true},
		{"http hostname", "http://idp.example.test/jwks", true},
		{"http private address", "http://192.168.66.56:8080/jwks", true},
		{"http public address", "http://203.0.113.1/jwks", true},
		{"http ipv6", "http://[2001:db8::1]:8080/jwks", true},
		{"http custom port", "http://idp.example.test:8080/jwks", true},
		{"http different host", "http://other.example.test/jwks", true},
		{"http query", "http://idp.example.test/jwks?key=value", true},
		{"surrounding whitespace", " http://IDP.example.test:80/jwks ", true},
		{"credentials", "http://user:pass@idp.example.test/jwks", false},
		{"fragment", "http://idp.example.test/jwks#key", false},
		{"unsupported scheme", "ftp://idp.example.test/jwks", false},
		{"missing host", "http:///jwks", false},
		{"relative URL", "/jwks", false},
		{"malformed URL", "http://idp.example.test:invalid/jwks", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := validGatewayManagedOIDCURL(test.target); got != test.want {
				t.Fatalf("URL valid = %v, want %v", got, test.want)
			}
		})
	}
}

func TestManagedOIDCHTTPProviderRetainsIdentityRequirements(t *testing.T) {
	provider := managedGatewayProvider()
	provider.Fields["issuer_url"] = "http://idp.example.test"
	provider.Fields["authorize_url"] = "http://idp.example.test/authorize"
	provider.Fields["token_url"] = "http://idp.example.test/token"
	provider.Fields["userinfo_url"] = "http://idp.example.test/userinfo"
	provider.Fields["jwks_url"] = "http://idp.example.test/jwks"
	if !validGatewayManagedProvider(provider) {
		t.Fatal("HTTP OIDC provider was rejected")
	}
	delete(provider.Fields, "gateway_principal_claim")
	if validGatewayManagedProvider(provider) {
		t.Fatal("HTTP provider bypassed principal claim validation")
	}
}

func TestManagedOIDCHTTPDiscoveryValidatesKeyURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": "http://idp.example.test", "jwks_uri": r.URL.Query().Get("jwks_uri")})
	}))
	defer server.Close()
	provider := managedGatewayProvider()
	provider.Fields["issuer_url"] = "http://idp.example.test"
	provider.Fields["discovery_url"] = server.URL
	delete(provider.Fields, "jwks_url")
	for _, test := range []struct {
		name, target string
		want         bool
	}{
		{"http same host", "http://idp.example.test/jwks", true},
		{"http different host and port", "http://other.example.test:8080/jwks", true},
		{"https", "https://other.example.test/jwks", true},
		{"unsupported scheme", "ftp://idp.example.test/jwks", false},
		{"missing host", "http:///jwks", false},
		{"credentials", "http://user:pass@idp.example.test/jwks", false},
		{"fragment", "http://idp.example.test/jwks#key", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider.Fields["discovery_url"] = server.URL + "?jwks_uri=" + url.QueryEscape(test.target)
			got, err := managedOIDCJWKSURL(t.Context(), provider)
			if test.want {
				if err != nil || got != test.target {
					t.Fatalf("discovery key URL = %q, err=%v", got, err)
				}
			} else if err == nil {
				t.Fatalf("discovery accepted invalid key URL %q", test.target)
			}
		})
	}
}
