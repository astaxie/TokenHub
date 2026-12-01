package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGatewayModelAccessKeyRebindRequiresTenantSignature(t *testing.T) {
	store, _, created := newGatewayModelAccessKeyRebindFixture(t)
	app := NewWithConfig(store, Config{IntegrationToken: "integration_token", IntegrationContextSecret: "tenant_context_secret", SecretKey: "test_secret"}).Handler()
	path := "/api/internal/model-access-keys/" + created.Data.ID + "/project"
	for _, tenantID := range []string{"", "tenant_02", "tenant_01"} {
		body, err := json.Marshal(gatewayModelAccessKeyRebindPayload())
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer integration_token")
		request.Header.Set("Content-Type", "application/json")
		if tenantID != "" {
			request.Header.Set("X-Integration-Tenant-Id", tenantID)
			request.Header.Set("X-Integration-Tenant-Signature", gatewayIntegrationTenantSignature("tenant_context_secret", http.MethodPost, path, tenantID))
		}
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if tenantID == "tenant_01" {
			if response.Code != http.StatusOK {
				t.Fatalf("signed rebind rejected: %d %s", response.Code, response.Body.String())
			}
		} else if response.Code != http.StatusUnauthorized && response.Code != http.StatusForbidden {
			t.Fatalf("missing or foreign tenant signature accepted: tenant=%q status=%d body=%s", tenantID, response.Code, response.Body.String())
		}
	}
}
