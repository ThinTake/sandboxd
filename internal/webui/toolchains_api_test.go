package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestToolchainEndpointsUnavailableWithoutShellGroup(t *testing.T) {
	api := &API{} // no toolchains wired: every endpoint must 503, not panic
	cases := []struct {
		name    string
		handler http.HandlerFunc
		path    string
	}{
		{"list", api.handleToolchainList, "/api/v1/toolchains"},
		{"install", api.handleToolchainInstall, "/api/v1/toolchains/go/install"},
		{"job", api.handleToolchainJob, "/api/v1/toolchains/jobs/abc"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		// Path values are normally set by the mux; handlers check the
		// nil-toolchains branch before reading them.
		tc.handler(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: status = %d, want 503 (body %s)", tc.name, rec.Code, rec.Body.String())
		}
	}
}
