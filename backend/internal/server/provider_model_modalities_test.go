package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
)

func TestAdminProviderModelPatchModalities(t *testing.T) {
	store := NewMemoryStore()
	t.Cleanup(func() { _ = store.Close() })
	handler := New(store).Handler()
	text := []string{"text"}
	images := []string{"text", "image"}
	audio := []string{"audio"}
	tests := []struct {
		name    string
		patch   map[string]any
		inputs  []string
		outputs []string
	}{
		{"replace input", map[string]any{"input_modalities": images}, images, text},
		{"replace output", map[string]any{"output_modalities": audio}, text, audio},
		{"replace both", map[string]any{"input_modalities": images, "output_modalities": audio}, images, audio},
		{"omit both", map[string]any{"display_name": "Updated"}, text, text},
		{"clear input", map[string]any{"input_modalities": []string{}}, []string{}, text},
		{"clear output", map[string]any{"output_modalities": []string{}}, text, []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			model := store.AddProviderModel(ProviderModel{
				ProviderID: "test-provider", UpstreamModel: tc.name,
				InputModalities: text, OutputModalities: text,
			})
			resp := doJSON(t, handler, http.MethodPatch, "/api/admin/provider-models/"+model.ID, tc.patch, "")
			if resp.Code != http.StatusOK {
				t.Fatalf("PATCH returned %d: %s", resp.Code, resp.Body)
			}
			var result, persisted ProviderModel
			if err := json.Unmarshal([]byte(resp.Body), &result); err != nil {
				t.Fatal(err)
			}
			if err := store.db.First(&persisted, "id = ?", model.ID).Error; err != nil {
				t.Fatal(err)
			}
			for source, got := range map[string]ProviderModel{"response": result, "database": persisted} {
				if !slices.Equal(got.InputModalities, tc.inputs) || !slices.Equal(got.OutputModalities, tc.outputs) {
					t.Errorf("%s modalities = %v / %v, want %v / %v", source, got.InputModalities, got.OutputModalities, tc.inputs, tc.outputs)
				}
			}
		})
	}
}
