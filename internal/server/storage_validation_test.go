package server_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const storageValidationFlowID = "11111111-1111-4111-8111-111111111111"

func validatorStatus(t *testing.T, method, target, body string) int {
	t.Helper()
	s := mustNew(t, baseDeps(t))
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer any-token")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec.Code
}

// TC-SB-074: values that the validator rejects
func TestRequestValidator_StorageParameters(t *testing.T) {
	segments := "/tams/v1/flows/" + storageValidationFlowID + "/segments"
	storage := "/tams/v1/flows/" + storageValidationFlowID + "/storage"

	rejected := []struct {
		name, method, target, body string
	}{
		{"empty accept_storage_ids", http.MethodGet, segments + "?accept_storage_ids=", ""},
		{"uppercase accept_storage_ids", http.MethodGet, segments + "?accept_storage_ids=6F1C3A52-9B0E-5D7A-8C41-2E9F0B7D1A33", ""},
		{"version 7 accept_storage_ids", http.MethodGet, segments + "?accept_storage_ids=01890a5d-ac96-774b-bcce-b302099a8057", ""},
		{"storage_id not a uuid", http.MethodPost, storage, `{"limit": 1, "storage_id": "not-a-uuid"}`},
	}
	for _, tc := range rejected {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			if got := validatorStatus(t, tc.method, tc.target, tc.body); got != http.StatusBadRequest {
				t.Fatalf("status=%d, want 400", got)
			}
		})
	}

	passed := []struct{ name, target string }{
		{"lowercase version 5 accept_storage_ids", segments + "?accept_storage_ids=6f1c3a52-9b0e-5d7a-8c41-2e9f0b7d1a33"},
		{"empty accept_get_urls", segments + "?accept_get_urls="},
	}
	for _, tc := range passed {
		t.Run("passes "+tc.name, func(t *testing.T) {
			if got := validatorStatus(t, http.MethodGet, tc.target, ""); got == http.StatusBadRequest {
				t.Fatalf("status=400, validator must pass this value")
			}
		})
	}
}
