package config

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// WorkspaceConfig describes one publishing domain and its hostnames.
type WorkspaceConfig struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	BaseDomain           string   `json:"base_domain"`
	PublishHost          string   `json:"publish_host"`
	ShareHost            string   `json:"share_host"`
	ClassificationPolicy string   `json:"classification_policy"` // permissive | confirm | restrictive
	SecurityProfile      string   `json:"security_profile"`      // static | interactive | confidential
	FrameAncestors       []string `json:"frame_ancestors,omitempty"`
}

// Config holds all runtime configuration. All hostnames are configurable.
type Config struct {
	DataDir             string
	Addr                string
	Dev                 bool
	AdminHosts          []string
	Workspaces          []WorkspaceConfig
	OIDCIssuer          string
	OIDCClientID        string
	OIDCClientSecret    string
	OIDCRedirectURL     string
	BootstrapAdminEmail string
	InactivityInterval  time.Duration
	MaxUploadBytes      int64
	TempURLTTL          time.Duration
	SessionTTL          time.Duration
	SnapshotRetention   time.Duration
	ExportDir           string
}

func DefaultWorkspaces() []WorkspaceConfig {
	return []WorkspaceConfig{
		{
			ID: "photography", Name: "Workspace Photography",
			BaseDomain:  "reisinger.pictures",
			PublishHost: "publish.reisinger.pictures", ShareHost: "share.reisinger.pictures",
			ClassificationPolicy: "confirm", SecurityProfile: "confidential",
		},
		{
			ID: "all-the-rest", Name: "Workspace All the Rest",
			BaseDomain:  "all-the.rest",
			PublishHost: "publish.all-the.rest", ShareHost: "share.all-the.rest",
			ClassificationPolicy: "permissive", SecurityProfile: "interactive",
		},
	}
}

func Load() (Config, error) {
	cfg := Config{
		DataDir:             env("SPACES_DATA_DIR", "./data"),
		Addr:                env("SPACES_ADDR", ":8080"),
		Dev:                 envBool("SPACES_DEV", false),
		OIDCIssuer:          os.Getenv("SPACES_OIDC_ISSUER"),
		OIDCClientID:        os.Getenv("SPACES_OIDC_CLIENT_ID"),
		OIDCClientSecret:    os.Getenv("SPACES_OIDC_CLIENT_SECRET"),
		OIDCRedirectURL:     os.Getenv("SPACES_OIDC_REDIRECT_URL"),
		BootstrapAdminEmail: os.Getenv("SPACES_ADMIN_BOOTSTRAP_EMAIL"),
		MaxUploadBytes:      envInt64("SPACES_MAX_UPLOAD_BYTES", 2<<30),
		ExportDir:           filepath.Join(env("SPACES_DATA_DIR", "./data"), "exports"),
	}
	var err error
	if cfg.InactivityInterval, err = envDuration("SPACES_INACTIVITY_INTERVAL", 5*time.Minute); err != nil {
		return cfg, err
	}
	if cfg.TempURLTTL, err = envDuration("SPACES_TEMP_URL_TTL", 10*time.Minute); err != nil {
		return cfg, err
	}
	if cfg.SessionTTL, err = envDuration("SPACES_SESSION_TTL", 24*time.Hour); err != nil {
		return cfg, err
	}
	if cfg.SnapshotRetention, err = envDuration("SPACES_SNAPSHOT_RETENTION", 0); err != nil {
		return cfg, err
	}
	cfg.AdminHosts = splitNonEmpty(env("SPACES_ADMIN_HOSTS", "spaces.all-the.rest"))
	if cfg.Dev {
		cfg.AdminHosts = append(cfg.AdminHosts, "127.0.0.1:8080", "localhost:8080", "localhost", "127.0.0.1")
	}
	if raw := os.Getenv("SPACES_WORKSPACES"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg.Workspaces); err != nil {
			return cfg, fmt.Errorf("SPACES_WORKSPACES: %w", err)
		}
	} else {
		cfg.Workspaces = DefaultWorkspaces()
	}
	for i := range cfg.Workspaces {
		ancestors, err := validateFrameAncestors(cfg.Dev, cfg.Workspaces[i].FrameAncestors)
		if err != nil {
			return cfg, err
		}
		cfg.Workspaces[i].FrameAncestors = ancestors
	}
	if cfg.OIDCIssuer != "" && (cfg.OIDCClientID == "" || cfg.OIDCClientSecret == "") {
		return cfg, fmt.Errorf("OIDC enabled but client id/secret missing")
	}
	return cfg, nil
}

// validateFrameAncestors normalizes and validates exact-origin frame-ancestors entries.
// An empty list means framing is denied. Only https origins are allowed in production;
// http origins are additionally accepted in dev mode for local iframe tests.
func validateFrameAncestors(dev bool, entries []string) ([]string, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(entries))
	for _, raw := range entries {
		invalid := func(reason string) error {
			return fmt.Errorf("SPACES_WORKSPACES: invalid frame_ancestors entry %q: %s", raw, reason)
		}
		if raw == "" || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "* \t\r\n") {
			return nil, invalid("expected exact origin")
		}
		u, err := url.Parse(raw)
		if err != nil {
			return nil, invalid(err.Error())
		}
		if u.Opaque != "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
			return nil, invalid("only scheme and host[:port] are allowed")
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "https" && !(dev && scheme == "http") {
			return nil, invalid("scheme must be https")
		}
		host := strings.ToLower(u.Host)
		hostname := u.Hostname()
		if hostname == "" {
			return nil, invalid("invalid host")
		}
		if strings.Contains(hostname, ":") {
			// Bracketed IPv6 literal only.
			if !strings.HasPrefix(u.Host, "[") || net.ParseIP(hostname) == nil {
				return nil, invalid("invalid host")
			}
		} else {
			// Reject CSP metacharacters and any non-DNS characters in the authority.
			for _, r := range hostname {
				if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-') {
					return nil, invalid("invalid host")
				}
			}
		}
		if strings.HasSuffix(host, ":") {
			return nil, invalid("invalid port")
		}
		if port := u.Port(); port != "" {
			for _, r := range port {
				if r < '0' || r > '9' {
					return nil, invalid("invalid port")
				}
			}
		}
		out = append(out, scheme+"://"+host)
	}
	return out, nil
}

// IsAdminHost reports whether the given HTTP Host belongs to the management origin.
func (c Config) IsAdminHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	// Strip port for configured domain names, but keep host:port matches for dev.
	for _, h := range c.AdminHosts {
		if strings.EqualFold(h, host) {
			return true
		}
	}
	plain := host
	if i := strings.LastIndex(plain, ":"); i > 0 && plain[i+1:] != "" {
		// only strip numeric port
		port := plain[i+1:]
		allDigits := true
		for _, r := range port {
			if r < '0' || r > '9' {
				allDigits = false
			}
		}
		if allDigits {
			plain = plain[:i]
		}
	}
	for _, h := range c.AdminHosts {
		if strings.EqualFold(h, plain) {
			return true
		}
	}
	return false
}

// WorkspaceByHost resolves a workspace via its publish or share host.
func (c Config) WorkspaceByHost(host string) (WorkspaceConfig, string) {
	host = strings.ToLower(host)
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	for _, w := range c.Workspaces {
		if strings.EqualFold(w.PublishHost, host) {
			return w, "publish"
		}
		if strings.EqualFold(w.ShareHost, host) {
			return w, "share"
		}
	}
	return WorkspaceConfig{}, ""
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	return v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
}

func envInt64(key string, def int64) int64 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	var n int64
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
		return def
	}
	return n
}

func envDuration(key string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def, fmt.Errorf("%s: %w", key, err)
	}
	return d, nil
}

func splitNonEmpty(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
