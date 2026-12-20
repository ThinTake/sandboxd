package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func lookupFrom(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := env[key]
		return value, ok
	}
}

func TestDefault(t *testing.T) {
	cfg := Default()

	if cfg.Server.Listen != ":8080" || cfg.Server.WorkspaceDir != "/workspace" || cfg.Server.LogDir != "/tmp/sandboxd-logs" {
		t.Errorf("unexpected server defaults: %+v", cfg.Server)
	}
	if cfg.Auth.Mode != AuthModeBearer || len(cfg.Auth.APIKeys) != 0 || cfg.Auth.SecureCookies || cfg.Auth.AllowQueryKey {
		t.Errorf("unexpected auth defaults: %+v", cfg.Auth)
	}
	if want := []string{"openid", "profile", "email"}; !reflect.DeepEqual(cfg.Auth.OIDC.Scopes, want) {
		t.Errorf("OIDC default scopes = %v, want %v", cfg.Auth.OIDC.Scopes, want)
	}
	if !cfg.Tools.Files.Enabled || !cfg.Tools.Files.AllowExternalPaths {
		t.Errorf("unexpected files defaults: %+v", cfg.Tools.Files)
	}
	if !cfg.Tools.Shell.Enabled || cfg.Tools.Shell.ShellBin != "/bin/bash" ||
		cfg.Tools.Shell.DefaultTimeoutMs != 120000 || cfg.Tools.Shell.MaxOutputBytes != 51200 {
		t.Errorf("unexpected shell defaults: %+v", cfg.Tools.Shell)
	}
	if len(cfg.Tools.Shell.ExtraPathDirs) != 0 {
		t.Errorf("unexpected shell extra_path_dirs default: %+v", cfg.Tools.Shell.ExtraPathDirs)
	}
	if !cfg.Tools.Code.Enabled || cfg.Tools.Code.DefaultTimeoutMs != 60000 {
		t.Errorf("unexpected code defaults: %+v", cfg.Tools.Code)
	}
	if want := []string{"python3", "node", "go", "rust", "bash"}; !reflect.DeepEqual(cfg.Tools.Code.Runtimes, want) {
		t.Errorf("runtimes = %v, want %v", cfg.Tools.Code.Runtimes, want)
	}
	if !cfg.Tools.WebUI.Enabled || cfg.Tools.WebUI.MaxTerminalTabs != 10 || cfg.Tools.WebUI.MaxUploadBytes != 0 {
		t.Errorf("unexpected web_ui defaults: %+v", cfg.Tools.WebUI)
	}
}

func TestLoadWithEnvOverrides(t *testing.T) {
	tests := []struct {
		name  string
		env   map[string]string
		check func(t *testing.T, cfg *Config)
	}{
		{
			name: "server",
			env: map[string]string{
				EnvServerListen:       ":9090",
				EnvServerWorkspaceDir: "/srv/workspace",
				EnvServerLogDir:       "/var/log/sandboxd",
			},
			check: func(t *testing.T, cfg *Config) {
				if cfg.Server.Listen != ":9090" || cfg.Server.WorkspaceDir != "/srv/workspace" || cfg.Server.LogDir != "/var/log/sandboxd" {
					t.Errorf("server overrides not applied: %+v", cfg.Server)
				}
			},
		},
		{
			name: "auth mode none",
			env:  map[string]string{EnvAuthMode: "none"},
			check: func(t *testing.T, cfg *Config) {
				if cfg.Auth.Mode != AuthModeNone {
					t.Errorf("auth mode = %q, want %q", cfg.Auth.Mode, AuthModeNone)
				}
			},
		},
		{
			name: "api key list trims and drops empties",
			env: map[string]string{
				EnvAPIKey: " key-one , key-two ,, ",
			},
			check: func(t *testing.T, cfg *Config) {
				want := []string{"key-one", "key-two"}
				if !reflect.DeepEqual(cfg.Auth.APIKeys, want) {
					t.Errorf("api keys = %q, want %q", cfg.Auth.APIKeys, want)
				}
			},
		},
		{
			name: "auth api keys alias",
			env: map[string]string{
				EnvAuthAPIKeys: "alias-key",
			},
			check: func(t *testing.T, cfg *Config) {
				if !reflect.DeepEqual(cfg.Auth.APIKeys, []string{"alias-key"}) {
					t.Errorf("api keys = %q", cfg.Auth.APIKeys)
				}
			},
		},
		{
			name: "auth flags",
			env: map[string]string{
				EnvAPIKey:            "test-key",
				EnvAuthSecureCookies: "true",
				EnvAuthAllowQueryKey: "true",
			},
			check: func(t *testing.T, cfg *Config) {
				if !cfg.Auth.SecureCookies || !cfg.Auth.AllowQueryKey {
					t.Errorf("auth flags not applied: %+v", cfg.Auth)
				}
			},
		},
		{
			name: "oidc",
			env: map[string]string{
				EnvAuthMode:                      "oidc",
				EnvAuthOIDCIssuer:                "https://idp.example.com",
				EnvAuthOIDCClientID:              "sandboxd",
				EnvAuthOIDCClientSecret:          "client-secret",
				EnvAuthOIDCPublicURL:             "https://sandbox.example.com/",
				EnvAuthOIDCScopes:                "openid, profile",
				EnvAuthOIDCMCPAudience:           "api://sandbox",
				EnvAuthOIDCMCPScopes:             "mcp:tools, mcp:write",
				EnvAuthOIDCPostLogoutRedirectURI: "https://sandbox.example.com/goodbye",
				EnvAuthOIDCBackchannelLogout:     "true",
			},
			check: func(t *testing.T, cfg *Config) {
				o := cfg.Auth.OIDC
				if o.Issuer != "https://idp.example.com" || o.ClientID != "sandboxd" || o.ClientSecret != "client-secret" {
					t.Errorf("OIDC identity overrides not applied: %+v", o)
				}
				if o.PublicURL != "https://sandbox.example.com" {
					t.Errorf("OIDC public_url = %q, want trailing slash trimmed", o.PublicURL)
				}
				if want := []string{"openid", "profile"}; !reflect.DeepEqual(o.Scopes, want) {
					t.Errorf("OIDC scopes = %v, want %v", o.Scopes, want)
				}
				if o.MCPAudience != "api://sandbox" {
					t.Errorf("OIDC mcp_audience = %q", o.MCPAudience)
				}
				if want := []string{"mcp:tools", "mcp:write"}; !reflect.DeepEqual(o.MCPScopes, want) {
					t.Errorf("OIDC mcp_scopes = %v, want %v", o.MCPScopes, want)
				}
				if o.PostLogoutRedirectURI != "https://sandbox.example.com/goodbye" || !o.BackchannelLogout {
					t.Errorf("OIDC logout overrides not applied: %+v", o)
				}
			},
		},
		{
			name: "oidc derived defaults",
			env: map[string]string{
				EnvAuthMode:          "oidc",
				EnvAuthOIDCIssuer:    "https://idp.example.com",
				EnvAuthOIDCClientID:  "sandboxd",
				EnvAuthOIDCPublicURL: "https://sandbox.example.com/",
			},
			check: func(t *testing.T, cfg *Config) {
				o := cfg.Auth.OIDC
				if o.MCPAudience != "https://sandbox.example.com/mcp" {
					t.Errorf("derived mcp_audience = %q", o.MCPAudience)
				}
				if o.PostLogoutRedirectURI != "https://sandbox.example.com/ui/login" {
					t.Errorf("derived post_logout_redirect_uri = %q", o.PostLogoutRedirectURI)
				}
				if want := []string{"openid", "profile", "email"}; !reflect.DeepEqual(o.Scopes, want) {
					t.Errorf("default scopes = %v, want %v", o.Scopes, want)
				}
			},
		},
		{
			name: "files",
			env: map[string]string{
				EnvToolsFilesEnabled:            "false",
				EnvToolsFilesAllowExternalPaths: "false",
			},
			check: func(t *testing.T, cfg *Config) {
				if cfg.Tools.Files.Enabled || cfg.Tools.Files.AllowExternalPaths {
					t.Errorf("files overrides not applied: %+v", cfg.Tools.Files)
				}
			},
		},
		{
			name: "shell",
			env: map[string]string{
				EnvToolsShellEnabled:          "false",
				EnvToolsShellBin:              "/bin/zsh",
				EnvToolsShellDefaultTimeoutMs: "5000",
				EnvToolsShellMaxOutputBytes:   "1024",
				EnvToolsShellExtraPathDirs:    "/home/agent/j2v-bin, /opt/bin",
			},
			check: func(t *testing.T, cfg *Config) {
				shell := cfg.Tools.Shell
				if shell.Enabled || shell.ShellBin != "/bin/zsh" || shell.DefaultTimeoutMs != 5000 || shell.MaxOutputBytes != 1024 {
					t.Errorf("shell overrides not applied: %+v", shell)
				}
				if want := []string{"/home/agent/j2v-bin", "/opt/bin"}; !reflect.DeepEqual(shell.ExtraPathDirs, want) {
					t.Errorf("shell extra_path_dirs = %v, want %v", shell.ExtraPathDirs, want)
				}
			},
		},
		{
			name: "code",
			env: map[string]string{
				EnvToolsCodeEnabled:          "false",
				EnvToolsCodeDefaultTimeoutMs: "1500",
				EnvToolsCodeRuntimes:         "python3, bash",
			},
			check: func(t *testing.T, cfg *Config) {
				code := cfg.Tools.Code
				if code.Enabled || code.DefaultTimeoutMs != 1500 {
					t.Errorf("code overrides not applied: %+v", code)
				}
				if want := []string{"python3", "bash"}; !reflect.DeepEqual(code.Runtimes, want) {
					t.Errorf("runtimes = %q, want %q", code.Runtimes, want)
				}
			},
		},
		{
			name: "web ui",
			env: map[string]string{
				EnvToolsWebUIEnabled:         "false",
				EnvToolsWebUIMaxTerminalTabs: "3",
				EnvToolsWebUIMaxUploadBytes:  "1048576",
			},
			check: func(t *testing.T, cfg *Config) {
				if cfg.Tools.WebUI.Enabled || cfg.Tools.WebUI.MaxTerminalTabs != 3 || cfg.Tools.WebUI.MaxUploadBytes != 1<<20 {
					t.Errorf("web_ui overrides not applied: %+v", cfg.Tools.WebUI)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := make(map[string]string, len(tt.env)+1)
			for key, value := range tt.env {
				env[key] = value
			}
			// Most cases exercise non-auth settings; give them a valid key so
			// the bearer-mode validation does not mask the override under test.
			if _, ok := env[EnvAuthMode]; !ok {
				if _, ok := env[EnvAPIKey]; !ok {
					if _, ok := env[EnvAuthAPIKeys]; !ok {
						env[EnvAPIKey] = "test-key"
					}
				}
			}

			cfg, err := LoadWithEnv("", lookupFrom(env))
			if err != nil {
				t.Fatalf("LoadWithEnv() error = %v", err)
			}
			tt.check(t, cfg)
		})
	}
}

func TestLoadYAMLThenEnvOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	yamlDoc := `
server:
  listen: ":9000"
  workspace_dir: "/srv/work"
auth:
  mode: "none"
tools:
  files:
    enabled: false
    allow_external_paths: false
  shell:
    shell_bin: "/bin/dash"
    default_timeout_ms: 1000
    extra_path_dirs: ["/home/agent/j2v-bin"]
  code:
    runtimes: ["python3"]
  web_ui:
    max_terminal_tabs: 2
    max_upload_bytes: 4096
`
	if err := os.WriteFile(path, []byte(yamlDoc), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadWithEnv(path, lookupFrom(map[string]string{
		EnvServerListen:             ":7070",
		EnvToolsFilesEnabled:        "true",
		EnvToolsWebUIEnabled:        "false",
		EnvToolsShellMaxOutputBytes: "2048",
		EnvToolsWebUIMaxUploadBytes: "8192",
	}))
	if err != nil {
		t.Fatalf("LoadWithEnv() error = %v", err)
	}

	if cfg.Server.Listen != ":7070" {
		t.Errorf("env should override YAML: listen = %q", cfg.Server.Listen)
	}
	if cfg.Server.WorkspaceDir != "/srv/work" {
		t.Errorf("YAML server.workspace_dir = %q", cfg.Server.WorkspaceDir)
	}
	if cfg.Auth.Mode != AuthModeNone {
		t.Errorf("YAML auth.mode = %q", cfg.Auth.Mode)
	}
	if !cfg.Tools.Files.Enabled || cfg.Tools.Files.AllowExternalPaths {
		t.Errorf("files config = %+v", cfg.Tools.Files)
	}
	if cfg.Tools.Shell.ShellBin != "/bin/dash" || cfg.Tools.Shell.DefaultTimeoutMs != 1000 || cfg.Tools.Shell.MaxOutputBytes != 2048 {
		t.Errorf("shell config = %+v", cfg.Tools.Shell)
	}
	if want := []string{"/home/agent/j2v-bin"}; !reflect.DeepEqual(cfg.Tools.Shell.ExtraPathDirs, want) {
		t.Errorf("shell extra_path_dirs = %v, want %v", cfg.Tools.Shell.ExtraPathDirs, want)
	}
	if want := []string{"python3"}; !reflect.DeepEqual(cfg.Tools.Code.Runtimes, want) {
		t.Errorf("runtimes = %q, want %q", cfg.Tools.Code.Runtimes, want)
	}
	if cfg.Tools.WebUI.Enabled || cfg.Tools.WebUI.MaxTerminalTabs != 2 {
		t.Errorf("web_ui config = %+v", cfg.Tools.WebUI)
	}
	if cfg.Tools.WebUI.MaxUploadBytes != 8192 {
		t.Errorf("env should override YAML max_upload_bytes: got %d, want 8192", cfg.Tools.WebUI.MaxUploadBytes)
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		env     map[string]string
		wantErr string
	}{
		{
			name:    "bearer without keys",
			env:     map[string]string{},
			wantErr: "no API keys",
		},
		{
			name:    "bearer with blank key",
			env:     map[string]string{EnvAPIKey: " , "},
			wantErr: "no API keys",
		},
		{
			name:    "bearer with example placeholder",
			env:     map[string]string{EnvAPIKey: "replace-with-a-long-random-secret"},
			wantErr: "placeholder",
		},
		{
			name:    "invalid auth mode",
			env:     map[string]string{EnvAuthMode: "oauth"},
			wantErr: "invalid",
		},
		{
			name:    "oidc missing issuer",
			env:     map[string]string{EnvAuthMode: "oidc", EnvAuthOIDCClientID: "sandboxd", EnvAuthOIDCPublicURL: "https://sandbox.example.com"},
			wantErr: "auth.oidc.issuer",
		},
		{
			name:    "oidc missing client id",
			env:     map[string]string{EnvAuthMode: "oidc", EnvAuthOIDCIssuer: "https://idp.example.com", EnvAuthOIDCPublicURL: "https://sandbox.example.com"},
			wantErr: "auth.oidc.client_id",
		},
		{
			name:    "oidc missing public url",
			env:     map[string]string{EnvAuthMode: "oidc", EnvAuthOIDCIssuer: "https://idp.example.com", EnvAuthOIDCClientID: "sandboxd"},
			wantErr: "auth.oidc.public_url",
		},
		{
			name: "oidc scopes missing openid",
			env: map[string]string{
				EnvAuthMode:          "oidc",
				EnvAuthOIDCIssuer:    "https://idp.example.com",
				EnvAuthOIDCClientID:  "sandboxd",
				EnvAuthOIDCPublicURL: "https://sandbox.example.com",
				EnvAuthOIDCScopes:    "profile, email",
			},
			wantErr: "openid",
		},
		{
			name: "oidc plain http non-loopback public url",
			env: map[string]string{
				EnvAuthMode:          "oidc",
				EnvAuthOIDCIssuer:    "https://idp.example.com",
				EnvAuthOIDCClientID:  "sandboxd",
				EnvAuthOIDCPublicURL: "http://sandbox.example.com",
			},
			wantErr: "https",
		},
		{
			name: "oidc invalid backchannel bool",
			env: map[string]string{
				EnvAuthMode:                  "oidc",
				EnvAuthOIDCIssuer:            "https://idp.example.com",
				EnvAuthOIDCClientID:          "sandboxd",
				EnvAuthOIDCPublicURL:         "https://sandbox.example.com",
				EnvAuthOIDCBackchannelLogout: "sometimes",
			},
			wantErr: "not a boolean",
		},
		{
			name:    "invalid boolean",
			env:     map[string]string{EnvToolsShellEnabled: "maybe"},
			wantErr: "not a boolean",
		},
		{
			name:    "invalid integer",
			env:     map[string]string{EnvToolsWebUIMaxTerminalTabs: "many"},
			wantErr: "not an integer",
		},
		{
			name:    "invalid max upload bytes",
			env:     map[string]string{EnvAuthMode: "none", EnvToolsWebUIMaxUploadBytes: "1MiB"},
			wantErr: "not an integer",
		},
		{
			name:    "negative max upload bytes",
			env:     map[string]string{EnvAuthMode: "none", EnvToolsWebUIMaxUploadBytes: "-1"},
			wantErr: "max_upload_bytes",
		},
		{
			name:    "empty listen",
			env:     map[string]string{EnvAuthMode: "none", EnvServerListen: " "},
			wantErr: "server.listen",
		},
		{
			name:    "missing explicit config file",
			path:    filepath.Join(t.TempDir(), "absent.yaml"),
			env:     map[string]string{EnvAuthMode: "none"},
			wantErr: "read config file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadWithEnv(tt.path, lookupFrom(tt.env))
			if err == nil {
				t.Fatal("LoadWithEnv() error = nil, want error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadRejectsNegativeMaxUploadBytesFromYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	doc := "auth:\n  mode: \"none\"\ntools:\n  web_ui:\n    max_upload_bytes: -5\n"
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := LoadWithEnv(path, lookupFrom(map[string]string{}))
	if err == nil {
		t.Fatal("LoadWithEnv() error = nil, want error")
	}
	if !strings.Contains(err.Error(), "max_upload_bytes") {
		t.Errorf("error = %q, want substring %q", err, "max_upload_bytes")
	}
}

func TestLoadUsesSANDBOXCONFIG(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("server:\n  listen: \":6060\"\nauth:\n  mode: \"none\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvConfigPath, path)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Server.Listen != ":6060" {
		t.Errorf("server.listen = %q, want :6060", cfg.Server.Listen)
	}
	if cfg.Auth.Mode != AuthModeNone {
		t.Errorf("auth.mode = %q, want none", cfg.Auth.Mode)
	}
}
