// Package config loads sandboxd configuration from defaults, an optional YAML
// file, and SANDBOX_* environment variable overrides, in that order.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// DefaultConfigPath is consulted when SANDBOX_CONFIG is not set.
	DefaultConfigPath = "/etc/sandboxd/config.yaml"
	// EnvConfigPath names the environment variable holding the config file path.
	EnvConfigPath = "SANDBOX_CONFIG"

	// AuthModeBearer enables API key / session cookie authentication.
	AuthModeBearer = "bearer"
	// AuthModeOIDC enables OpenID Connect login and OAuth 2.1 access tokens.
	AuthModeOIDC = "oidc"
	// AuthModeNone disables authentication. It is intended for local development only.
	AuthModeNone = "none"
)

// Environment variable names for every supported override.
const (
	EnvServerListen       = "SANDBOX_SERVER_LISTEN"
	EnvServerWorkspaceDir = "SANDBOX_SERVER_WORKSPACE_DIR"
	EnvServerLogDir       = "SANDBOX_SERVER_LOG_DIR"

	EnvAuthMode          = "SANDBOX_AUTH_MODE"
	EnvAPIKey            = "SANDBOX_API_KEY"       // comma-separated list
	EnvAuthAPIKeys       = "SANDBOX_AUTH_API_KEYS" // alias for EnvAPIKey
	EnvAuthSecureCookies = "SANDBOX_AUTH_SECURE_COOKIES"
	EnvAuthAllowQueryKey = "SANDBOX_AUTH_ALLOW_QUERY_KEY"

	EnvAuthOIDCIssuer                = "SANDBOX_AUTH_OIDC_ISSUER"
	EnvAuthOIDCClientID              = "SANDBOX_AUTH_OIDC_CLIENT_ID"
	EnvAuthOIDCClientSecret          = "SANDBOX_AUTH_OIDC_CLIENT_SECRET"
	EnvAuthOIDCPublicURL             = "SANDBOX_AUTH_OIDC_PUBLIC_URL"
	EnvAuthOIDCScopes                = "SANDBOX_AUTH_OIDC_SCOPES" // comma-separated list
	EnvAuthOIDCMCPAudience           = "SANDBOX_AUTH_OIDC_MCP_AUDIENCE"
	EnvAuthOIDCMCPScopes             = "SANDBOX_AUTH_OIDC_MCP_SCOPES" // comma-separated list
	EnvAuthOIDCPostLogoutRedirectURI = "SANDBOX_AUTH_OIDC_POST_LOGOUT_REDIRECT_URI"
	EnvAuthOIDCBackchannelLogout     = "SANDBOX_AUTH_OIDC_BACKCHANNEL_LOGOUT"

	EnvToolsFilesEnabled            = "SANDBOX_TOOLS_FILES_ENABLED"
	EnvToolsFilesAllowExternalPaths = "SANDBOX_TOOLS_FILES_ALLOW_EXTERNAL_PATHS"

	EnvToolsShellEnabled          = "SANDBOX_TOOLS_SHELL_ENABLED"
	EnvToolsShellBin              = "SANDBOX_TOOLS_SHELL_BIN"
	EnvToolsShellDefaultTimeoutMs = "SANDBOX_TOOLS_SHELL_DEFAULT_TIMEOUT_MS"
	EnvToolsShellMaxOutputBytes   = "SANDBOX_TOOLS_SHELL_MAX_OUTPUT_BYTES"
	EnvToolsShellExtraPathDirs    = "SANDBOX_TOOLS_SHELL_EXTRA_PATH_DIRS" // comma-separated list

	EnvToolsCodeEnabled          = "SANDBOX_TOOLS_CODE_ENABLED"
	EnvToolsCodeDefaultTimeoutMs = "SANDBOX_TOOLS_CODE_DEFAULT_TIMEOUT_MS"
	EnvToolsCodeRuntimes         = "SANDBOX_TOOLS_CODE_RUNTIMES" // comma-separated list

	EnvToolsWebUIEnabled         = "SANDBOX_TOOLS_WEB_UI_ENABLED"
	EnvToolsWebUIMaxTerminalTabs = "SANDBOX_TOOLS_WEB_UI_MAX_TERMINAL_TABS"
	EnvToolsWebUIMaxUploadBytes  = "SANDBOX_TOOLS_WEB_UI_MAX_UPLOAD_BYTES"
)

// Config is the root of the sandboxd configuration tree. Its shape mirrors
// config.example.yaml.
type Config struct {
	Server ServerConfig `yaml:"server"`
	Auth   AuthConfig   `yaml:"auth"`
	Tools  ToolsConfig  `yaml:"tools"`
}

// ServerConfig holds HTTP listener and filesystem locations.
type ServerConfig struct {
	Listen       string `yaml:"listen"`
	WorkspaceDir string `yaml:"workspace_dir"`
	LogDir       string `yaml:"log_dir"`
}

// AuthConfig selects the authentication mode and its credentials.
type AuthConfig struct {
	Mode          string     `yaml:"mode"`
	APIKeys       []string   `yaml:"api_keys"`
	SecureCookies bool       `yaml:"secure_cookies"`
	AllowQueryKey bool       `yaml:"allow_query_key"`
	OIDC          OIDCConfig `yaml:"oidc"`
}

// OIDCConfig configures OAuth 2.1 / OpenID Connect authentication.
type OIDCConfig struct {
	Issuer                string   `yaml:"issuer"`
	ClientID              string   `yaml:"client_id"`
	ClientSecret          string   `yaml:"client_secret"`
	PublicURL             string   `yaml:"public_url"`
	Scopes                []string `yaml:"scopes"`
	MCPAudience           string   `yaml:"mcp_audience"`
	MCPScopes             []string `yaml:"mcp_scopes"`
	PostLogoutRedirectURI string   `yaml:"post_logout_redirect_uri"`
	BackchannelLogout     bool     `yaml:"backchannel_logout"`
}

// ToolsConfig toggles and tunes the MCP tool groups and the embedded web UI.
type ToolsConfig struct {
	Files FilesConfig `yaml:"files"`
	Shell ShellConfig `yaml:"shell"`
	Code  CodeConfig  `yaml:"code"`
	WebUI WebUIConfig `yaml:"web_ui"`
}

// FilesConfig configures the files tool group.
type FilesConfig struct {
	Enabled            bool `yaml:"enabled"`
	AllowExternalPaths bool `yaml:"allow_external_paths"`
}

// ShellConfig configures the shell tool group.
type ShellConfig struct {
	Enabled          bool   `yaml:"enabled"`
	ShellBin         string `yaml:"shell_bin"`
	DefaultTimeoutMs int    `yaml:"default_timeout_ms"`
	MaxOutputBytes   int    `yaml:"max_output_bytes"`
	// ExtraPathDirs are directories prepended to PATH for every process
	// sandboxd spawns for the agent (shell tool, code_run, terminals).
	// They seed the runtime store in internal/agentenv at startup and can
	// be changed live from the web UI, which persists its own value; see
	// that package for precedence. Empty means inherit the daemon's PATH
	// unchanged.
	ExtraPathDirs []string `yaml:"extra_path_dirs"`
}

// CodeConfig configures the code execution tool group.
type CodeConfig struct {
	Enabled          bool     `yaml:"enabled"`
	DefaultTimeoutMs int      `yaml:"default_timeout_ms"`
	Runtimes         []string `yaml:"runtimes"`
}

// WebUIConfig configures the embedded web UI, PTY terminal tabs, and uploads.
type WebUIConfig struct {
	Enabled         bool  `yaml:"enabled"`
	MaxTerminalTabs int   `yaml:"max_terminal_tabs"`
	MaxUploadBytes  int64 `yaml:"max_upload_bytes"` // per-file upload cap; 0 means unlimited
}

// Default returns the built-in configuration (matching config.example.yaml).
func Default() *Config {
	return &Config{
		Server: ServerConfig{
			Listen:       ":8080",
			WorkspaceDir: "/workspace",
			LogDir:       "/tmp/sandboxd-logs",
		},
		Auth: AuthConfig{
			Mode:    AuthModeBearer,
			APIKeys: []string{},
			OIDC: OIDCConfig{
				Scopes: []string{"openid", "profile", "email"},
			},
		},
		Tools: ToolsConfig{
			Files: FilesConfig{
				Enabled:            true,
				AllowExternalPaths: true,
			},
			Shell: ShellConfig{
				Enabled:          true,
				ShellBin:         "/bin/bash",
				DefaultTimeoutMs: 120000,
				MaxOutputBytes:   51200,
				ExtraPathDirs:    []string{},
			},
			Code: CodeConfig{
				Enabled:          true,
				DefaultTimeoutMs: 60000,
				Runtimes:         []string{"python3", "node", "go", "rust", "bash"},
			},
			WebUI: WebUIConfig{
				Enabled:         true,
				MaxTerminalTabs: 10,
				MaxUploadBytes:  0, // unlimited
			},
		},
	}
}

// Load resolves the config path (SANDBOX_CONFIG, or DefaultConfigPath when it
// exists) and loads configuration using the process environment.
func Load() (*Config, error) {
	path := strings.TrimSpace(os.Getenv(EnvConfigPath))
	if path == "" {
		if info, err := os.Stat(DefaultConfigPath); err == nil && !info.IsDir() {
			path = DefaultConfigPath
		}
	}
	return LoadWithEnv(path, os.LookupEnv)
}

// LoadWithEnv loads defaults, then the YAML file at path (when non-empty),
// then environment overrides resolved through lookup. It validates the result,
// so a bearer-mode config without API keys fails here.
func LoadWithEnv(path string, lookup func(string) (string, bool)) (*Config, error) {
	cfg := Default()

	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config file %q: %w", path, err)
		}
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse config file %q: %w", path, err)
		}
	}

	if lookup == nil {
		lookup = os.LookupEnv
	}
	if err := applyEnv(cfg, lookup); err != nil {
		return nil, err
	}
	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate enforces the invariants required to start the daemon.
func (c *Config) Validate() error {
	switch c.Auth.Mode {
	case AuthModeBearer:
		if len(c.Auth.APIKeys) == 0 {
			return errors.New(`config: auth.mode is "bearer" but no API keys are configured (set auth.api_keys or SANDBOX_API_KEY)`)
		}
		for i, key := range c.Auth.APIKeys {
			trimmed := strings.TrimSpace(key)
			if trimmed == "" {
				return fmt.Errorf("config: auth.api_keys[%d] is empty", i)
			}
			if trimmed == "replace-with-a-long-random-secret" {
				return fmt.Errorf("config: auth.api_keys[%d] uses the example placeholder; set a real random secret", i)
			}
		}
	case AuthModeOIDC:
		o := c.Auth.OIDC
		if strings.TrimSpace(o.Issuer) == "" {
			return errors.New("config: auth.mode is \"oidc\" but auth.oidc.issuer is empty (set SANDBOX_AUTH_OIDC_ISSUER)")
		}
		if strings.TrimSpace(o.ClientID) == "" {
			return errors.New("config: auth.mode is \"oidc\" but auth.oidc.client_id is empty (set SANDBOX_AUTH_OIDC_CLIENT_ID)")
		}
		if strings.TrimSpace(o.PublicURL) == "" {
			return errors.New("config: auth.mode is \"oidc\" but auth.oidc.public_url is empty (set SANDBOX_AUTH_OIDC_PUBLIC_URL)")
		}
		if err := validateAbsoluteURL("auth.oidc.issuer", o.Issuer); err != nil {
			return err
		}
		if err := validateAbsoluteURL("auth.oidc.public_url", o.PublicURL); err != nil {
			return err
		}
		if o.PostLogoutRedirectURI != "" {
			if err := validateAbsoluteURL("auth.oidc.post_logout_redirect_uri", o.PostLogoutRedirectURI); err != nil {
				return err
			}
		}
		if !containsString(o.Scopes, "openid") {
			return errors.New("config: auth.oidc.scopes must include \"openid\"")
		}
	case AuthModeNone:
		// Dev-only mode; no credentials required.
	default:
		return fmt.Errorf("config: auth.mode %q is invalid (must be %q, %q, or %q)", c.Auth.Mode, AuthModeBearer, AuthModeOIDC, AuthModeNone)
	}
	if strings.TrimSpace(c.Server.Listen) == "" {
		return errors.New("config: server.listen must not be empty")
	}
	if strings.TrimSpace(c.Server.WorkspaceDir) == "" {
		return errors.New("config: server.workspace_dir must not be empty")
	}
	if c.Tools.WebUI.MaxUploadBytes < 0 {
		return fmt.Errorf("config: tools.web_ui.max_upload_bytes must not be negative (got %d; 0 means unlimited)", c.Tools.WebUI.MaxUploadBytes)
	}
	return nil
}

func (c *Config) normalize() {
	c.Auth.Mode = strings.TrimSpace(c.Auth.Mode)
	c.Auth.APIKeys = normalizeList(c.Auth.APIKeys)
	o := &c.Auth.OIDC
	o.Issuer = strings.TrimSpace(o.Issuer)
	o.ClientID = strings.TrimSpace(o.ClientID)
	o.ClientSecret = strings.TrimSpace(o.ClientSecret)
	o.PublicURL = strings.TrimRight(strings.TrimSpace(o.PublicURL), "/")
	o.Scopes = normalizeList(o.Scopes)
	if len(o.Scopes) == 0 {
		o.Scopes = []string{"openid", "profile", "email"}
	}
	o.MCPAudience = strings.TrimSpace(o.MCPAudience)
	if o.MCPAudience == "" && o.PublicURL != "" {
		o.MCPAudience = o.PublicURL + "/mcp"
	}
	o.MCPScopes = normalizeList(o.MCPScopes)
	o.PostLogoutRedirectURI = strings.TrimSpace(o.PostLogoutRedirectURI)
	if o.PostLogoutRedirectURI == "" && o.PublicURL != "" {
		o.PostLogoutRedirectURI = o.PublicURL + "/ui/login"
	}
	c.Tools.Shell.ExtraPathDirs = normalizeList(c.Tools.Shell.ExtraPathDirs)
	c.Tools.Code.Runtimes = normalizeList(c.Tools.Code.Runtimes)
}

func validateAbsoluteURL(field, raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !u.IsAbs() || u.Host == "" {
		return fmt.Errorf("config: %s must be an absolute URL", field)
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return fmt.Errorf("config: %s must use https (plain http is allowed only for loopback)", field)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func normalizeList(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func applyEnv(c *Config, lookup func(string) (string, bool)) error {
	if v, ok := lookup(EnvServerListen); ok {
		c.Server.Listen = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvServerWorkspaceDir); ok {
		c.Server.WorkspaceDir = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvServerLogDir); ok {
		c.Server.LogDir = strings.TrimSpace(v)
	}

	if v, ok := lookup(EnvAuthMode); ok {
		c.Auth.Mode = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvAuthAPIKeys); ok {
		c.Auth.APIKeys = splitList(v)
	}
	if v, ok := lookup(EnvAPIKey); ok {
		// SANDBOX_API_KEY is the documented name and wins over the alias.
		c.Auth.APIKeys = splitList(v)
	}
	if v, ok := lookup(EnvAuthSecureCookies); ok {
		if err := setBool(&c.Auth.SecureCookies, EnvAuthSecureCookies, v); err != nil {
			return err
		}
	}
	if v, ok := lookup(EnvAuthAllowQueryKey); ok {
		if err := setBool(&c.Auth.AllowQueryKey, EnvAuthAllowQueryKey, v); err != nil {
			return err
		}
	}
	if v, ok := lookup(EnvAuthOIDCIssuer); ok {
		c.Auth.OIDC.Issuer = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvAuthOIDCClientID); ok {
		c.Auth.OIDC.ClientID = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvAuthOIDCClientSecret); ok {
		c.Auth.OIDC.ClientSecret = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvAuthOIDCPublicURL); ok {
		c.Auth.OIDC.PublicURL = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvAuthOIDCScopes); ok {
		c.Auth.OIDC.Scopes = splitList(v)
	}
	if v, ok := lookup(EnvAuthOIDCMCPAudience); ok {
		c.Auth.OIDC.MCPAudience = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvAuthOIDCMCPScopes); ok {
		c.Auth.OIDC.MCPScopes = splitList(v)
	}
	if v, ok := lookup(EnvAuthOIDCPostLogoutRedirectURI); ok {
		c.Auth.OIDC.PostLogoutRedirectURI = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvAuthOIDCBackchannelLogout); ok {
		if err := setBool(&c.Auth.OIDC.BackchannelLogout, EnvAuthOIDCBackchannelLogout, v); err != nil {
			return err
		}
	}

	if v, ok := lookup(EnvToolsFilesEnabled); ok {
		if err := setBool(&c.Tools.Files.Enabled, EnvToolsFilesEnabled, v); err != nil {
			return err
		}
	}
	if v, ok := lookup(EnvToolsFilesAllowExternalPaths); ok {
		if err := setBool(&c.Tools.Files.AllowExternalPaths, EnvToolsFilesAllowExternalPaths, v); err != nil {
			return err
		}
	}

	if v, ok := lookup(EnvToolsShellEnabled); ok {
		if err := setBool(&c.Tools.Shell.Enabled, EnvToolsShellEnabled, v); err != nil {
			return err
		}
	}
	if v, ok := lookup(EnvToolsShellBin); ok {
		c.Tools.Shell.ShellBin = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvToolsShellDefaultTimeoutMs); ok {
		if err := setInt(&c.Tools.Shell.DefaultTimeoutMs, EnvToolsShellDefaultTimeoutMs, v); err != nil {
			return err
		}
	}
	if v, ok := lookup(EnvToolsShellMaxOutputBytes); ok {
		if err := setInt(&c.Tools.Shell.MaxOutputBytes, EnvToolsShellMaxOutputBytes, v); err != nil {
			return err
		}
	}
	if v, ok := lookup(EnvToolsShellExtraPathDirs); ok {
		c.Tools.Shell.ExtraPathDirs = splitList(v)
	}

	if v, ok := lookup(EnvToolsCodeEnabled); ok {
		if err := setBool(&c.Tools.Code.Enabled, EnvToolsCodeEnabled, v); err != nil {
			return err
		}
	}
	if v, ok := lookup(EnvToolsCodeDefaultTimeoutMs); ok {
		if err := setInt(&c.Tools.Code.DefaultTimeoutMs, EnvToolsCodeDefaultTimeoutMs, v); err != nil {
			return err
		}
	}
	if v, ok := lookup(EnvToolsCodeRuntimes); ok {
		c.Tools.Code.Runtimes = splitList(v)
	}

	if v, ok := lookup(EnvToolsWebUIEnabled); ok {
		if err := setBool(&c.Tools.WebUI.Enabled, EnvToolsWebUIEnabled, v); err != nil {
			return err
		}
	}
	if v, ok := lookup(EnvToolsWebUIMaxTerminalTabs); ok {
		if err := setInt(&c.Tools.WebUI.MaxTerminalTabs, EnvToolsWebUIMaxTerminalTabs, v); err != nil {
			return err
		}
	}
	if v, ok := lookup(EnvToolsWebUIMaxUploadBytes); ok {
		if err := setInt64(&c.Tools.WebUI.MaxUploadBytes, EnvToolsWebUIMaxUploadBytes, v); err != nil {
			return err
		}
	}

	return nil
}

func setBool(dst *bool, name, value string) error {
	parsed, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("config: %s=%q is not a boolean: %w", name, value, err)
	}
	*dst = parsed
	return nil
}

func setInt(dst *int, name, value string) error {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("config: %s=%q is not an integer: %w", name, value, err)
	}
	*dst = parsed
	return nil
}

func setInt64(dst *int64, name, value string) error {
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return fmt.Errorf("config: %s=%q is not an integer: %w", name, value, err)
	}
	*dst = parsed
	return nil
}

func splitList(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return normalizeList(strings.Split(value, ","))
}
