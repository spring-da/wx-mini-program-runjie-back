package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheckReadiness(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"ready", http.StatusOK},
		{"not ready", http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			if err := checkReadiness(server.URL); (err == nil) != (tc.status == http.StatusOK) {
				t.Fatalf("probe returned %v with status %d", err, tc.status)
			}
		})
	}
}
