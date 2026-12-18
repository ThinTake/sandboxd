package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ThinTake/sandboxd/internal/tools/shell"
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
		{"uninstall", api.handleToolchainUninstall, "/api/v1/toolchains/go/uninstall"},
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

func TestToolchainInstallRejectsBadVersionAndName(t *testing.T) {
	group := shell.NewGroup(shell.Options{
		WorkspaceDir: t.TempDir(),
		LogDir:       t.TempDir(),
		ScriptsDir:   t.TempDir(),
	})
	api := &API{toolchains: group}

	bad := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/toolchains/go/install", strings.NewReader(`{"version":"../evil"}`))
	req.SetPathValue("name", "go")
	api.handleToolchainInstall(bad, req)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("bad version status = %d, want 400 (body %s)", bad.Code, bad.Body.String())
	}

	unknown := httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/toolchains/python/install", strings.NewReader(`{}`))
	req.SetPathValue("name", "python")
	api.handleToolchainInstall(unknown, req)
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown toolchain status = %d, want 404 (body %s)", unknown.Code, unknown.Body.String())
	}

	oversized := httptest.NewRecorder()
	huge := `{"version":"` + strings.Repeat("1", maxToolchainInstallBodyBytes+100) + `"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/toolchains/go/install", strings.NewReader(huge))
	req.SetPathValue("name", "go")
	api.handleToolchainInstall(oversized, req)
	if oversized.Code != http.StatusBadRequest {
		t.Fatalf("oversized body status = %d, want 400 (body %s)", oversized.Code, oversized.Body.String())
	}
}
