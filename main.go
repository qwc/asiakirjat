package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/qwc/asiakirjat/internal/access"
	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/config"
	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/docs"
	"github.com/qwc/asiakirjat/internal/docs/builtin"
	"github.com/qwc/asiakirjat/internal/handler"
	"github.com/qwc/asiakirjat/internal/logging"
	"github.com/qwc/asiakirjat/internal/projects"
	"github.com/qwc/asiakirjat/internal/store"
	sqlstore "github.com/qwc/asiakirjat/internal/store/sql"
	"github.com/qwc/asiakirjat/internal/templates"
)

// version is set via ldflags at build time.
var version = "dev"

//go:embed static
var staticFiles embed.FS

func main() {
	configPath := flag.String("config", "config.yaml", "path to config file")
	flag.Parse()

	// Set the version for built-in docs
	builtin.Version = version

	// Load config first so we can use log_level
	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("loading config", "error", err)
		os.Exit(1)
	}

	logLevel, levelErr := logging.ParseLevel(cfg.Server.LogLevel)
	hostname, _ := os.Hostname()
	logger, err := logging.New(os.Stdout, logLevel, cfg.Server.LogFormat, logging.Service{
		Version:  version,
		Instance: cfg.Server.InstanceName,
		Node:     hostname,
	})
	if err != nil {
		slog.Error("invalid server.log_format", "error", err)
		os.Exit(1)
	}
	if levelErr != nil {
		// Lenient, as before: a typo in the level should not keep the server down.
		logger.Warn("defaulting to info", "error", levelErr)
	}
	slog.SetDefault(logger)

	// Ensure database directory exists (SQLite needs it before opening)
	if dbDir := sqliteDataDir(cfg.Database.Driver, cfg.Database.DSN); dbDir != "" {
		if err := ensureDir(dbDir, "database"); err != nil {
			logger.Error("preparing database directory", "error", err)
			os.Exit(1)
		}
		if abs, err := filepath.Abs(dbDir); err == nil {
			logger.Info("database directory ready", "path", abs)
		}
	}

	// Open database
	db, dialect, err := database.Open(cfg.Database.Driver, cfg.Database.DSN)
	if err != nil {
		logger.Error("opening database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	// Run migrations
	if err := database.RunMigrations(db, dialect); err != nil {
		logger.Error("running migrations", "error", err)
		os.Exit(1)
	}

	// Initialize stores
	projectStore := sqlstore.NewProjectStore(db)
	versionStore := sqlstore.NewVersionStore(db)
	userStore := sqlstore.NewUserStore(db)
	sessionStore := sqlstore.NewSessionStore(db)
	accessStore := sqlstore.NewProjectAccessStore(db)
	tokenStore := sqlstore.NewTokenStore(db)
	groupMappingStore := sqlstore.NewAuthGroupMappingStore(db)
	globalAccessStore := sqlstore.NewGlobalAccessStore(db)
	accessListStore := sqlstore.NewAccessListStore(db)
	uploadLogStore := sqlstore.NewUploadLogStore(db)
	orgStore := sqlstore.NewOrgStore(db)
	accessGroupStore := sqlstore.NewAccessGroupStore(db)
	accessGrantStore := sqlstore.NewAccessGrantStore(db)

	// Fold the four old access mechanisms into groups and grants (#150, #151).
	// Guarded by a marker in app_meta: it runs once on the first start after
	// the upgrade and never again, so a grant an admin later revokes stays
	// revoked.
	if err := sqlstore.MigrateAccessModel(context.Background(), db, logger); err != nil {
		logger.Error("migrating access model", "error", err)
		os.Exit(1)
	}

	// Robots stop being blanket instance editors and become grant subjects
	// like everyone else (#155). Runs after the access migration, because it
	// grants on the organizations that one creates.
	if err := sqlstore.MigrateRobotSubjects(context.Background(), db, logger); err != nil {
		logger.Error("migrating robot subjects", "error", err)
		os.Exit(1)
	}

	// Give api_tokens.scopes the meaning it always looked like it had, writing
	// what each existing token could already do (#155).
	if err := sqlstore.MigrateTokenScopes(context.Background(), db, logger); err != nil {
		logger.Error("migrating token scopes", "error", err)
		os.Exit(1)
	}

	// Initialize storage
	storage := docs.NewFilesystemStorage(cfg.Storage.BasePath)

	// Ensure storage directory exists
	if err := ensureDir(cfg.Storage.BasePath, "storage"); err != nil {
		logger.Error("preparing storage directory", "error", err)
		os.Exit(1)
	}
	if abs, err := filepath.Abs(cfg.Storage.BasePath); err == nil {
		logger.Info("storage directory ready", "path", abs)
	}

	// Repair projects whose documentation directory no longer matches their
	// slug, left behind by renames that predate the fix for issue #122. This
	// is a no-op on healthy installations.
	projectService := projects.NewService(projectStore, versionStore, accessStore, storage, logger)
	projectService.SetGrants(accessGrantStore)
	if repaired, err := projectService.ReconcileStorage(context.Background()); err != nil {
		logger.Error("reconciling project storage", "error", err)
	} else if repaired > 0 {
		logger.Info("repaired project storage directories", "count", repaired)
	}

	// Leftovers of uploads interrupted by a crash or restart (#162).
	removed, err := storage.CleanStaleStaging(time.Hour)
	for _, path := range removed {
		logger.Info("removed leftover of an interrupted upload", "path", path)
	}
	if err != nil {
		logger.Warn("cleaning up leftovers of interrupted uploads", "error", err)
	}

	// Initialize search index
	searchIndex, err := docs.NewSearchIndex(cfg.Storage.BasePath)
	if err != nil {
		logger.Error("opening search index", "error", err)
		os.Exit(1)
	}
	defer searchIndex.Close()

	// Initialize auth
	csrfSecret, err := auth.GenerateCSRFSecret()
	if err != nil {
		logger.Error("generating CSRF secret", "error", err)
		os.Exit(1)
	}
	sessionMgr := auth.NewSessionManager(
		sessionStore, userStore,
		cfg.Auth.Session.CookieName,
		cfg.Auth.Session.MaxAge,
		cfg.Auth.Session.Secure,
		csrfSecret,
	)

	// A broken pattern would refuse every re-upload or none; stop instead.
	if err := projects.ValidateImmutablePattern(cfg.Projects.ImmutablePattern); err != nil {
		logger.Error("invalid projects.immutable_pattern", "error", err)
		os.Exit(1)
	}

	builtinAuth := auth.NewBuiltinAuthenticator(userStore)
	authenticators := []auth.Authenticator{builtinAuth}

	// Add LDAP authenticator if enabled
	var ldapAuth *auth.LDAPAuthenticator
	if cfg.Auth.LDAP.Enabled {
		if err := auth.ValidateLDAPConfig(cfg.Auth.LDAP); err != nil {
			logger.Error("invalid LDAP config", "error", err)
			os.Exit(1)
		}
		ldapAuth = auth.NewLDAPAuthenticator(cfg.Auth.LDAP, userStore, logger)
		ldapAuth.SetStores(accessStore, groupMappingStore, globalAccessStore, accessListStore)
		ldapAuth.SetAccessGroups(accessGroupStore)
		authenticators = append(authenticators, ldapAuth)
		logger.Info("LDAP authentication enabled", "url", cfg.Auth.LDAP.URL)
	}

	// Add OAuth2 authenticator if enabled
	var oauth2Auth *auth.OAuth2Authenticator
	if cfg.Auth.OAuth2.Enabled {
		if err := auth.ValidateOAuth2Config(cfg.Auth.OAuth2); err != nil {
			logger.Error("invalid OAuth2 config", "error", err)
			os.Exit(1)
		}
		oauth2Auth = auth.NewOAuth2Authenticator(cfg.Auth.OAuth2, userStore, logger)
		oauth2Auth.SetStores(accessStore, groupMappingStore, globalAccessStore, accessListStore)
		oauth2Auth.SetAccessGroups(accessGroupStore)
		authenticators = append(authenticators, oauth2Auth)
		logger.Info("OAuth2 authentication enabled")

	}

	// Sync global access config (access.private section)
	syncGlobalAccessConfig(context.Background(), logger, globalAccessStore, cfg)

	// Create initial admin user if no users exist
	ensureInitialAdmin(logger, userStore, cfg)

	// Make the management token from the environment valid, or revoke the
	// one an earlier start made if it is no longer set.
	switch result, err := auth.EnsureManagementToken(context.Background(), userStore, tokenStore, cfg.Auth.ManagementToken); {
	case err != nil:
		logger.Error("setting up the management token", "error", err,
			"hint", "fix or unset auth.management_token (ASIAKIRJAT_MANAGEMENT_TOKEN) and restart")
		os.Exit(1)
	case result != auth.ManagementTokenNone && result != auth.ManagementTokenUnchanged:
		logger.Info("management token "+string(result), "user", auth.ManagementRobot)
	}

	// Initialize templates
	templates.SetVersion(version)
	templates.SetBasePath(cfg.Server.BasePath)
	templates.SetBranding(templates.Branding{
		AppName:   cfg.Branding.AppName,
		LogoURL:   cfg.Branding.LogoURL,
		CustomCSS: cfg.Branding.CustomCSS,
	})
	tmpl, err := templates.New()
	if err != nil {
		logger.Error("loading templates", "error", err)
		os.Exit(1)
	}

	// Extract static sub-filesystem
	staticFS, err := fs.Sub(staticFiles, "static")
	if err != nil {
		logger.Error("creating static sub-fs", "error", err)
		os.Exit(1)
	}

	// Apply the access declared in config.yaml. Rows it writes are tagged
	// 'config' and reconciled against the file on every startup, so deleting an
	// entry revokes it; anything added in the admin UI is left alone.
	if err := access.NewConfigSync(accessGroupStore, accessGrantStore, orgStore, projectStore, userStore, logger).
		Apply(context.Background(), cfg); err != nil {
		logger.Error("applying access config", "error", err)
	}

	// Initialize handler
	h := handler.New(handler.Deps{
		Config:         cfg,
		Templates:      tmpl,
		Storage:        storage,
		StaticFS:       staticFS,
		Projects:       projectStore,
		Versions:       versionStore,
		Users:          userStore,
		Sessions:       sessionStore,
		Access:         accessStore,
		Tokens:         tokenStore,
		GroupMappings:  groupMappingStore,
		GlobalAccess:   globalAccessStore,
		AccessLists:    accessListStore,
		Orgs:           orgStore,
		AccessGroups:   accessGroupStore,
		AccessGrants:   accessGrantStore,
		UploadLogs:     uploadLogStore,
		Authenticators: authenticators,
		OAuth2Auth:     oauth2Auth,
		SessionMgr:     sessionMgr,
		SearchIndex:    searchIndex,
		Logger:         logger,
	})

	// Start the periodic background workers (retention, session cleanup,
	// rate-limit cleanup). All run under h.jobs and drain on shutdown.
	h.StartBackgroundWorkers()

	// Register routes
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	// Wrap with middleware
	var httpHandler http.Handler = mux
	httpHandler = handler.SecurityHeadersMiddleware(cfg.RoutePrefix(), httpHandler)
	httpHandler = handler.RecoveryMiddleware(logger, httpHandler)
	httpHandler = h.RequestLog(httpHandler)

	// Start server
	server := &http.Server{
		Addr:    cfg.ListenAddr(),
		Handler: httpHandler,
	}

	// Graceful shutdown: stop accepting new requests, then drain in-flight
	// background jobs (indexing, retention sweeps, cleanup tickers) before
	// the process exits.
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		logger.Info("shutting down server")
		server.Shutdown(context.Background())
		logger.Info("draining background jobs")
		h.StopBackgroundJobs()
	}()

	logger.Info("starting server", "address", cfg.ListenAddr())
	if err := server.ListenAndServe(); err != http.ErrServerClosed {
		logger.Error("server error", "error", err)
		os.Exit(1)
	}
}

// syncGlobalAccessConfig converts access.private config rules to database records.
func syncGlobalAccessConfig(ctx context.Context, logger *slog.Logger, globalAccess store.GlobalAccessStore, cfg *config.Config) {
	var rules []database.GlobalAccess

	// Viewers
	for _, u := range cfg.Access.Private.Viewers.Users {
		rules = append(rules, database.GlobalAccess{
			SubjectType: "user", SubjectIdentifier: u, Role: "viewer",
		})
	}
	for _, g := range cfg.Access.Private.Viewers.LDAPGroups {
		rules = append(rules, database.GlobalAccess{
			SubjectType: "ldap_group", SubjectIdentifier: g, Role: "viewer",
		})
	}
	for _, g := range cfg.Access.Private.Viewers.OAuth2Groups {
		rules = append(rules, database.GlobalAccess{
			SubjectType: "oauth2_group", SubjectIdentifier: g, Role: "viewer",
		})
	}

	// Editors
	for _, u := range cfg.Access.Private.Editors.Users {
		rules = append(rules, database.GlobalAccess{
			SubjectType: "user", SubjectIdentifier: u, Role: "editor",
		})
	}
	for _, g := range cfg.Access.Private.Editors.LDAPGroups {
		rules = append(rules, database.GlobalAccess{
			SubjectType: "ldap_group", SubjectIdentifier: g, Role: "editor",
		})
	}
	for _, g := range cfg.Access.Private.Editors.OAuth2Groups {
		rules = append(rules, database.GlobalAccess{
			SubjectType: "oauth2_group", SubjectIdentifier: g, Role: "editor",
		})
	}

	if len(rules) > 0 {
		if err := globalAccess.SyncFromConfig(ctx, rules); err != nil {
			logger.ErrorContext(ctx, "syncing global access config", "error", err)
			return
		}
		logger.InfoContext(ctx, "synced global access config", "rules", len(rules))
	}

	// User-type rules need no resolution step here: access.Checker matches
	// them by username at check time, so they apply to users created after
	// startup too. Group rules are resolved into grants by the LDAP/OAuth2
	// login sync.
}

// minInitialAdminPasswordLen is the minimum acceptable length for the
// initial admin password. 12 is the audit's recommended floor (M-9).
const minInitialAdminPasswordLen = 12

// insecureInitialAdminPasswords lists obvious default values we refuse
// outright. "changeme" comes from config.yaml.example; "admin" is the
// fallback default in config.Defaults() — both have shown up unchanged
// in real deployments.
var insecureInitialAdminPasswords = map[string]bool{
	"changeme": true,
	"admin":    true,
	"password": true,
}

// isInsecureInitialAdminPassword reports whether the initial-admin
// password is one we refuse to start with: empty, on the explicit
// banned-defaults list, or below the minimum length. Pure function so
// it's testable without booting main.
// ensureDir creates a directory Asiakirjat needs to write into, reporting why
// it could not. Startup failures here are configuration problems — a volume
// mounted over the path arrives owned by another user, or the filesystem is
// read-only — and this is the last point at which they can still be named.
// Letting the error through to the database driver instead yields
// SQLITE_CANTOPEN, which the driver renders as "unable to open database file:
// out of memory (14)" and sends the reader looking for a memory leak.
func ensureDir(path, purpose string) error {
	if err := os.MkdirAll(path, 0755); err != nil {
		return fmt.Errorf("creating %s directory %q: %w", purpose, path, err)
	}
	return nil
}

// sqliteDataDir reports the directory holding the SQLite database, or "" when
// there is no directory to create: a non-SQLite driver, an in-memory database,
// or a bare filename in the working directory.
//
// The driver check matters. PostgreSQL and MySQL DSNs are connection strings,
// not paths, so running one through filepath.Dir would have us creating a
// directory named after a fragment of a DSN — with the password in its name.
func sqliteDataDir(driver, dsn string) string {
	if database.DetectDialect(driver) != database.DialectSQLite {
		return ""
	}

	// SQLite accepts file: URIs with query parameters; neither belongs in a path.
	path := strings.TrimPrefix(dsn, "file:")
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	if path == "" || strings.HasPrefix(path, ":") {
		return "" // :memory: and friends
	}

	switch dir := filepath.Dir(path); dir {
	case "", ".", string(filepath.Separator):
		return ""
	default:
		return dir
	}
}

func isInsecureInitialAdminPassword(pw string) bool {
	if insecureInitialAdminPasswords[pw] {
		return true
	}
	if len(pw) < minInitialAdminPasswordLen {
		return true
	}
	return false
}

func ensureInitialAdmin(logger *slog.Logger, users store.UserStore, cfg *config.Config) {
	ctx := context.Background()

	count, err := users.Count(ctx)
	if err != nil {
		logger.ErrorContext(ctx, "counting users", "error", err)
		return
	}

	if count > 0 {
		return
	}

	pw := cfg.Auth.InitialAdmin.Password
	if isInsecureInitialAdminPassword(pw) {
		logger.ErrorContext(ctx, "refusing to create initial admin with insecure password",
			"reason", "password is empty, an obvious default, or shorter than the minimum",
			"min_length", minInitialAdminPasswordLen,
			"hint", "set auth.initial_admin.password to a strong value (or ASIAKIRJAT_ADMIN_PASSWORD env var) and restart")
		os.Exit(1)
	}

	hash, err := auth.HashPassword(pw)
	if err != nil {
		logger.ErrorContext(ctx, "hashing initial admin password", "error", err)
		return
	}

	admin := &database.User{
		Username:   cfg.Auth.InitialAdmin.Username,
		Email:      "",
		Password:   &hash,
		AuthSource: "builtin",
		Role:       "admin",
	}

	if err := users.Create(ctx, admin); err != nil {
		logger.ErrorContext(ctx, "creating initial admin", "error", err)
		return
	}

	logger.InfoContext(ctx, "created initial admin user", "user", admin.Username)
}
