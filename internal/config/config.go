package config

import (
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Database  DatabaseConfig  `yaml:"database"`
	Auth      AuthConfig      `yaml:"auth"`
	Access    AccessConfig    `yaml:"access"`
	Storage   StorageConfig   `yaml:"storage"`
	Retention RetentionConfig `yaml:"retention"`
	Branding  BrandingConfig  `yaml:"branding"`
	Projects  ProjectsConfig  `yaml:"projects"`
}

type ProjectsConfig struct {
	AutoCreate bool `yaml:"auto_create" env:"ASIAKIRJAT_PROJECTS_AUTO_CREATE"`
	// ImmutablePattern is the default immutable-version pattern for projects
	// that do not set their own (issue #158). Empty means every version may
	// be re-uploaded.
	ImmutablePattern string `yaml:"immutable_pattern" env:"ASIAKIRJAT_PROJECTS_IMMUTABLE_PATTERN"`
}

// DefaultVersionKeepPattern is the instance-wide rule for which versions
// retention keeps: a release number, optionally prefixed with "v" — v1.2.3,
// 2.0.0. Anything else (release candidates, dated builds, branch names) is
// subject to the retention period. A project can override it with its own
// pattern in the admin UI (issue #127).
const DefaultVersionKeepPattern = `^v?\d+\.\d+\.\d+$`

type RetentionConfig struct {
	NonSemverDays int `yaml:"nonsemver_days" env:"ASIAKIRJAT_RETENTION_NONSEMVER_DAYS"`
	// KeepPattern is the default version keep pattern for projects that do
	// not set their own. Empty means "keep anything version-shaped", the
	// looser pre-#127 rule.
	KeepPattern string `yaml:"keep_pattern" env:"ASIAKIRJAT_RETENTION_KEEP_PATTERN"`
}

type BrandingConfig struct {
	AppName   string `yaml:"app_name" env:"ASIAKIRJAT_BRANDING_APP_NAME"`     // Custom app name displayed in navbar
	LogoURL   string `yaml:"logo_url" env:"ASIAKIRJAT_BRANDING_LOGO_URL"`     // URL or path to custom logo
	CustomCSS string `yaml:"custom_css" env:"ASIAKIRJAT_BRANDING_CUSTOM_CSS"` // Path to custom CSS file
}

type ServerConfig struct {
	Address        string `yaml:"address" env:"ASIAKIRJAT_SERVER_ADDRESS"`
	Port           int    `yaml:"port" env:"ASIAKIRJAT_SERVER_PORT"`
	BasePath       string `yaml:"base_path" env:"ASIAKIRJAT_SERVER_BASE_PATH"`
	ProxyStripPath bool   `yaml:"proxy_strip_path" env:"ASIAKIRJAT_SERVER_PROXY_STRIP_PATH"`
	LogLevel       string `yaml:"log_level" env:"ASIAKIRJAT_LOG_LEVEL"`
	// LogFormat is text (default), json, or ecs: JSON with Elastic Common
	// Schema field names, for shipping to an ELK stack.
	LogFormat string `yaml:"log_format" env:"ASIAKIRJAT_LOG_FORMAT"`
	// InstanceName tells this instance's log lines apart from those of other
	// Asiakirjat instances shipped to the same log store.
	InstanceName string `yaml:"instance_name" env:"ASIAKIRJAT_INSTANCE_NAME"`
	// TrustedProxies is a comma-separated list of CIDR ranges or single IPs
	// whose X-Forwarded-For headers are honored when deriving the client IP
	// (used by rate limiters). Empty (default) means the header is ignored
	// and the connecting RemoteAddr is always used.
	TrustedProxies string `yaml:"trusted_proxies" env:"ASIAKIRJAT_SERVER_TRUSTED_PROXIES"`
}

type DatabaseConfig struct {
	Driver string `yaml:"driver" env:"ASIAKIRJAT_DB_DRIVER"`
	DSN    string `yaml:"dsn" env:"ASIAKIRJAT_DB_DSN"`
}

type AuthConfig struct {
	InitialAdmin InitialAdminConfig `yaml:"initial_admin"`
	Session      SessionConfig      `yaml:"session"`
	LDAP         LDAPConfig         `yaml:"ldap"`
	OAuth2       OAuth2Config       `yaml:"oauth2"`
	// ManagementToken, when set, is made a valid management API token at
	// startup, so a tool such as Terraform can administer an instance nobody
	// has signed in to (#198). Changing it rotates the token; clearing it
	// revokes it. Belongs in a Secret, not in config.yaml.
	ManagementToken string `yaml:"management_token" env:"ASIAKIRJAT_MANAGEMENT_TOKEN"`
}

type InitialAdminConfig struct {
	Username string `yaml:"username" env:"ASIAKIRJAT_ADMIN_USERNAME"`
	Password string `yaml:"password" env:"ASIAKIRJAT_ADMIN_PASSWORD"`
}

type SessionConfig struct {
	CookieName string `yaml:"cookie_name" env:"ASIAKIRJAT_SESSION_COOKIE_NAME"`
	MaxAge     int    `yaml:"max_age" env:"ASIAKIRJAT_SESSION_MAX_AGE"`
	Secure     bool   `yaml:"secure" env:"ASIAKIRJAT_SESSION_SECURE"`
}

type LDAPConfig struct {
	Enabled         bool               `yaml:"enabled" env:"ASIAKIRJAT_LDAP_ENABLED"`
	URL             string             `yaml:"url" env:"ASIAKIRJAT_LDAP_URL"`
	SkipVerify      bool               `yaml:"skip_verify" env:"ASIAKIRJAT_LDAP_SKIP_VERIFY"`
	BindDN          string             `yaml:"bind_dn" env:"ASIAKIRJAT_LDAP_BIND_DN"`
	BindPassword    string             `yaml:"bind_password" env:"ASIAKIRJAT_LDAP_BIND_PASSWORD"`
	BaseDN          string             `yaml:"base_dn" env:"ASIAKIRJAT_LDAP_BASE_DN"`
	UserFilter      string             `yaml:"user_filter" env:"ASIAKIRJAT_LDAP_USER_FILTER"`
	AdminGroup      string             `yaml:"admin_group" env:"ASIAKIRJAT_LDAP_ADMIN_GROUP"`
	EditorGroup     string             `yaml:"editor_group" env:"ASIAKIRJAT_LDAP_EDITOR_GROUP"`
	ViewerGroup     string             `yaml:"viewer_group" env:"ASIAKIRJAT_LDAP_VIEWER_GROUP"`
	RecursiveGroups bool               `yaml:"recursive_groups" env:"ASIAKIRJAT_LDAP_RECURSIVE_GROUPS"`
	GroupPrefix     string             `yaml:"group_prefix" env:"ASIAKIRJAT_LDAP_GROUP_PREFIX"`
	// RecursiveGroupsMode picks how nested groups are resolved: "walk" (the
	// default) follows memberOf one group at a time, "ad" asks Active
	// Directory for the whole chain in one query.
	RecursiveGroupsMode string `yaml:"recursive_groups_mode" env:"ASIAKIRJAT_LDAP_RECURSIVE_GROUPS_MODE"`
	// GroupBaseDN is where the "ad" mode searches for groups. Empty means the
	// domain the user's DN is in.
	GroupBaseDN string `yaml:"group_base_dn" env:"ASIAKIRJAT_LDAP_GROUP_BASE_DN"`
	ProjectGroups   []AuthGroupMapping `yaml:"project_groups"`
}

type OAuth2Config struct {
	Enabled       bool               `yaml:"enabled" env:"ASIAKIRJAT_OAUTH2_ENABLED"`
	ClientID      string             `yaml:"client_id" env:"ASIAKIRJAT_OAUTH2_CLIENT_ID"`
	ClientSecret  string             `yaml:"client_secret" env:"ASIAKIRJAT_OAUTH2_CLIENT_SECRET"`
	AuthURL       string             `yaml:"auth_url" env:"ASIAKIRJAT_OAUTH2_AUTH_URL"`
	TokenURL      string             `yaml:"token_url" env:"ASIAKIRJAT_OAUTH2_TOKEN_URL"`
	UserInfoURL   string             `yaml:"userinfo_url" env:"ASIAKIRJAT_OAUTH2_USERINFO_URL"`
	RedirectURL   string             `yaml:"redirect_url" env:"ASIAKIRJAT_OAUTH2_REDIRECT_URL"`
	Scopes        string             `yaml:"scopes" env:"ASIAKIRJAT_OAUTH2_SCOPES"`
	GroupsClaim   string             `yaml:"groups_claim" env:"ASIAKIRJAT_OAUTH2_GROUPS_CLAIM"`
	AdminGroup    string             `yaml:"admin_group" env:"ASIAKIRJAT_OAUTH2_ADMIN_GROUP"`
	EditorGroup   string             `yaml:"editor_group" env:"ASIAKIRJAT_OAUTH2_EDITOR_GROUP"`
	ViewerGroup   string             `yaml:"viewer_group" env:"ASIAKIRJAT_OAUTH2_VIEWER_GROUP"`
	ProjectGroups []AuthGroupMapping `yaml:"project_groups"`
}

// AuthGroupMapping represents a mapping from an auth group to project access
type AuthGroupMapping struct {
	Group   string `yaml:"group"`   // LDAP DN or OAuth group name
	Project string `yaml:"project"` // Project slug
	Role    string `yaml:"role"`    // "viewer" or "editor"
}

type StorageConfig struct {
	BasePath string `yaml:"base_path" env:"ASIAKIRJAT_STORAGE_PATH"`
}

// AccessConfig declares access in config.yaml, mirroring the model the admin
// UI edits: groups say who people are, grants say what they may do and where.
//
// What this section declares is owned by the file: rows it wrote are
// reconciled against it on every startup, so deleting an entry here revokes
// it. Anything added through the admin UI is left alone.
type AccessConfig struct {
	// Private is the retired instance-wide rule for "private" visibility.
	// Read only to warn about it; see internal/access/configsync.go.
	Private PrivateAccessConfig `yaml:"private"`

	Groups []AccessGroupConfig `yaml:"groups"`
	Grants []AccessGrantConfig `yaml:"grants"`
}

// AccessGroupConfig is a named set of people.
type AccessGroupConfig struct {
	Name        string                    `yaml:"name"`
	Description string                    `yaml:"description"`
	Members     []AccessGroupMemberConfig `yaml:"members"`
}

// AccessGroupMemberConfig names exactly one subject: a user by username, or an
// LDAP or OAuth2 group by its identifier.
type AccessGroupMemberConfig struct {
	User        string `yaml:"user"`
	LDAPGroup   string `yaml:"ldap_group"`
	OAuth2Group string `yaml:"oauth2_group"`
}

// AccessGrantConfig gives a group or a user a role on an org or a project.
// Exactly one subject and exactly one scope, matching the access_grants table.
type AccessGrantConfig struct {
	Group   string `yaml:"group"`   // access group name
	User    string `yaml:"user"`    // username
	Org     string `yaml:"org"`     // org slug
	Project string `yaml:"project"` // project slug
	Role    string `yaml:"role"`    // viewer, editor or admin
}

// PrivateAccessConfig defines who can access private-visibility projects.
type PrivateAccessConfig struct {
	Viewers AccessRuleConfig `yaml:"viewers"`
	Editors AccessRuleConfig `yaml:"editors"`
}

// AccessRuleConfig lists users and groups that receive a particular access level.
type AccessRuleConfig struct {
	Users        []string `yaml:"users"`
	LDAPGroups   []string `yaml:"ldap_groups"`
	OAuth2Groups []string `yaml:"oauth2_groups"`
}

func Defaults() Config {
	return Config{
		Server: ServerConfig{
			Address: "0.0.0.0",
			Port:    8080,
		},
		Database: DatabaseConfig{
			Driver: "sqlite",
			DSN:    "data/asiakirjat.db",
		},
		Auth: AuthConfig{
			InitialAdmin: InitialAdminConfig{
				Username: "admin",
				Password: "admin",
			},
			Session: SessionConfig{
				CookieName: "asiakirjat_session",
				MaxAge:     86400,
				Secure:     false,
			},
		},
		Storage: StorageConfig{
			BasePath: "data/projects",
		},
		Retention: RetentionConfig{
			KeepPattern: DefaultVersionKeepPattern,
		},
	}
}

func Load(path string) (*Config, error) {
	cfg := Defaults()

	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				return nil, fmt.Errorf("reading config file: %w", err)
			}
			// Config file not found — continue with defaults
		} else {
			if err := yaml.Unmarshal(data, &cfg); err != nil {
				return nil, fmt.Errorf("parsing config file: %w", err)
			}
		}
	}

	applyEnvOverrides(&cfg)

	// Normalize base_path: must start with / if non-empty, must not end with /
	if cfg.Server.BasePath != "" {
		cfg.Server.BasePath = strings.TrimSuffix(cfg.Server.BasePath, "/")
		if !strings.HasPrefix(cfg.Server.BasePath, "/") {
			cfg.Server.BasePath = "/" + cfg.Server.BasePath
		}
	}

	return &cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	applyEnvToStruct(reflect.ValueOf(cfg).Elem())
}

func applyEnvToStruct(v reflect.Value) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		fieldVal := v.Field(i)

		if fieldVal.Kind() == reflect.Struct {
			applyEnvToStruct(fieldVal)
			continue
		}

		envTag := field.Tag.Get("env")
		if envTag == "" {
			continue
		}

		envVal, ok := os.LookupEnv(envTag)
		if !ok {
			continue
		}

		switch fieldVal.Kind() {
		case reflect.String:
			fieldVal.SetString(envVal)
		case reflect.Int:
			if n, err := strconv.Atoi(envVal); err == nil {
				fieldVal.SetInt(int64(n))
			}
		case reflect.Bool:
			fieldVal.SetBool(strings.EqualFold(envVal, "true") || envVal == "1")
		}
	}
}

func (c *Config) ListenAddr() string {
	return fmt.Sprintf("%s:%d", c.Server.Address, c.Server.Port)
}

// RoutePrefix returns the prefix to use for HTTP route registration.
// When ProxyStripPath is true (reverse proxy strips the base path),
// routes are registered at root. Otherwise routes include the base path.
func (c *Config) RoutePrefix() string {
	if c.Server.ProxyStripPath {
		return ""
	}
	return c.Server.BasePath
}
