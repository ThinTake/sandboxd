package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWebUIRoutesAbsentWhenDisabled(t *testing.T) {
	cfg := testConfig()
	cfg.Tools.WebUI.Enabled = false
	handler, err := newRouter(cfg)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}

	requests := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/terminals"},
		{http.MethodPost, "/api/v1/terminals"},
		{http.MethodGet, "/api/v1/terminals/abc/ws"},
		{http.MethodGet, "/api/v1/files"},
		{http.MethodGet, "/api/v1/files/content?path=x"},
	}
	for _, tt := range requests {
		req := httptest.NewRequest(tt.method, tt.path, nil)
		req.Header.Set("Authorization", "Bearer "+testAPIKey)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s with web UI disabled status = %d, want 404", tt.method, tt.path, rec.Code)
		}
	}
}

func TestWebUIRoutesRequireAuthWhenEnabled(t *testing.T) {
	cfg := testConfig()
	cfg.Tools.WebUI.Enabled = true
	handler, err := newRouter(cfg)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}

	for _, path := range []string{"/api/v1/terminals", "/api/v1/files"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without auth status = %d, want 401", path, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/terminals", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/v1/terminals with auth status = %d, want 200", rec.Code)
	}
}
