package handler

import (
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/qwc/asiakirjat/internal/access"
	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/config"
	"github.com/qwc/asiakirjat/internal/docs"
	"github.com/qwc/asiakirjat/internal/projects"
	"github.com/qwc/asiakirjat/internal/store"
	"github.com/qwc/asiakirjat/internal/templates"
)

type Handler struct {
	config         *config.Config
	templates      *templates.Engine
	storage        docs.Storage
	staticFS       fs.FS
	projects       store.ProjectStore
	versions       store.VersionStore
	users          store.UserStore
	sessions       store.SessionStore
	access         store.ProjectAccessStore
	tokens         store.TokenStore
	groupMappings  store.AuthGroupMappingStore
	globalAccess   store.GlobalAccessStore
	accessLists    store.AccessListStore
	orgs           store.OrgStore
	accessGroups   store.AccessGroupStore
	accessGrants   store.AccessGrantStore
	uploadLogs     store.UploadLogStore
	authenticators []auth.Authenticator
	oauth2Auth     *auth.OAuth2Authenticator
	tokenAuth      *auth.TokenAuthenticator
	sessionMgr     *auth.SessionManager
	loginLimiter   *RateLimiter
	trustedProxies []*net.IPNet
	searchIndex    *docs.SearchIndex
	projectService *projects.Service
	checker        *access.Checker
	resolver       *access.Resolver
	logger         *slog.Logger

	// Serializes storage-mutating work (archive extraction vs. rename) per
	// project — see internal/handler/locks.go.
	projectLocks *keyedMutex

	// Synchronized state — see internal/handler/state.go.
	latestTags latestTagsCache
	reindex    reindexState

	// Background job lifecycle — see internal/handler/jobs.go.
	jobs *jobs
}

type Deps struct {
	Config         *config.Config
	Templates      *templates.Engine
	Storage        docs.Storage
	StaticFS       fs.FS
	Projects       store.ProjectStore
	Versions       store.VersionStore
	Users          store.UserStore
	Sessions       store.SessionStore
	Access         store.ProjectAccessStore
	Tokens         store.TokenStore
	GroupMappings  store.AuthGroupMappingStore
	GlobalAccess   store.GlobalAccessStore
	AccessLists    store.AccessListStore
	Orgs           store.OrgStore
	AccessGroups   store.AccessGroupStore
	AccessGrants   store.AccessGrantStore
	UploadLogs     store.UploadLogStore
	Authenticators []auth.Authenticator
	OAuth2Auth     *auth.OAuth2Authenticator
	SessionMgr     *auth.SessionManager
	SearchIndex    *docs.SearchIndex
	Logger         *slog.Logger
}

func New(deps Deps) *Handler {
	return &Handler{
		config:         deps.Config,
		templates:      deps.Templates,
		storage:        deps.Storage,
		staticFS:       deps.StaticFS,
		projects:       deps.Projects,
		versions:       deps.Versions,
		users:          deps.Users,
		sessions:       deps.Sessions,
		access:         deps.Access,
		tokens:         deps.Tokens,
		groupMappings:  deps.GroupMappings,
		globalAccess:   deps.GlobalAccess,
		accessLists:    deps.AccessLists,
		orgs:           deps.Orgs,
		accessGroups:   deps.AccessGroups,
		accessGrants:   deps.AccessGrants,
		uploadLogs:     deps.UploadLogs,
		authenticators: deps.Authenticators,
		oauth2Auth:     deps.OAuth2Auth,
		tokenAuth:      auth.NewTokenAuthenticator(deps.Tokens, deps.Users),
		sessionMgr:     deps.SessionMgr,
		loginLimiter:   NewRateLimiter(10, 60*time.Second),
		trustedProxies: parseTrustedProxies(deps.Config.Server.TrustedProxies),
		searchIndex:    deps.SearchIndex,
		projectService: newProjectService(deps),
		checker:        access.NewChecker(deps.Access, deps.GlobalAccess, deps.AccessLists, deps.Logger),
		resolver:       access.NewResolver(deps.AccessGrants, deps.Logger),
		jobs:           newJobs(),
		projectLocks:   newKeyedMutex(),
		logger:         deps.Logger,
	}
}

func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	// Use RoutePrefix for route registration (empty when proxy strips path)
	bp := h.config.RoutePrefix()

	// Static files
	mux.Handle("GET "+bp+"/static/", http.StripPrefix(bp+"/static/", http.FileServerFS(h.staticFS)))

	// Public pages
	mux.HandleFunc("GET "+bp+"/{$}", h.withSession(h.handleFrontpage))
	mux.HandleFunc("GET "+bp+"/login", h.withSession(h.handleLoginPage))
	mux.HandleFunc("POST "+bp+"/login", h.withRateLimit(h.loginLimiter, h.withSession(h.handleLoginSubmit)))
	mux.HandleFunc("GET "+bp+"/logout", h.withSession(h.handleLogout))
	mux.HandleFunc("GET "+bp+"/licenses", h.withSession(h.handleLicenses))
	mux.HandleFunc("GET "+bp+"/auth/oauth2", h.handleOAuth2Login)
	mux.HandleFunc("GET "+bp+"/auth/callback", h.withSession(h.handleOAuth2Callback))

	// Project pages
	mux.HandleFunc("GET "+bp+"/project/{slug}", h.withSession(h.handleProjectDetail))
	// Stable "latest" permalink: redirects to the current newest version's
	// docs so the URL can be shared/linked without pinning a version. The
	// literal "latest" segment is more specific than {version}, so these win
	// over the generic doc route below for that path.
	mux.HandleFunc("GET "+bp+"/project/{slug}/latest", h.withSession(h.handleLatestSlashRedirect))
	mux.HandleFunc("GET "+bp+"/project/{slug}/latest/{path...}", h.withSession(h.handleServeLatest))
	mux.HandleFunc("GET "+bp+"/project/{slug}/{version}/{path...}", h.withSession(h.handleServeDoc))
	mux.HandleFunc("GET "+bp+"/project/{slug}/upload", h.withSession(h.requireAuth(h.handleUploadForm)))
	mux.HandleFunc("POST "+bp+"/project/{slug}/upload", h.withSession(h.requireAuth(h.handleUploadSubmit)))
	mux.HandleFunc("POST "+bp+"/project/{slug}/version/{tag}/delete", h.withSession(h.requireAuth(h.requireCSRF(h.handleDeleteVersion))))
	mux.HandleFunc("POST "+bp+"/project/{slug}/version/{tag}/pin", h.withSession(h.requireAuth(h.requireCSRF(h.handlePinVersion))))
	mux.HandleFunc("POST "+bp+"/project/{slug}/unpin", h.withSession(h.requireAuth(h.requireCSRF(h.handleUnpinVersion))))
	mux.HandleFunc("GET "+bp+"/project/{slug}/version/{tag}/download", h.withSession(h.handleDownloadVersion))

	// Project token management (for editors)
	mux.HandleFunc("GET "+bp+"/project/{slug}/tokens", h.withSession(h.requireAuth(h.handleProjectTokens)))
	mux.HandleFunc("POST "+bp+"/project/{slug}/tokens", h.withSession(h.requireAuth(h.requireCSRF(h.handleProjectCreateToken))))
	mux.HandleFunc("POST "+bp+"/project/{slug}/tokens/{id}/revoke", h.withSession(h.requireAuth(h.requireCSRF(h.handleProjectRevokeToken))))

	// Search
	mux.HandleFunc("GET "+bp+"/search", h.withSession(h.handleSearchPage))
	mux.HandleFunc("GET "+bp+"/api/search", h.withReadAuth(h.handleAPISearch))

	// API endpoints
	mux.HandleFunc("GET "+bp+"/api/projects", h.withReadAuth(h.handleAPIProjects))
	mux.HandleFunc("POST "+bp+"/api/projects", h.handleAPICreateProject)
	mux.HandleFunc("GET "+bp+"/api/project/{slug}/versions", h.withReadAuth(h.handleAPIVersions))
	mux.HandleFunc("POST "+bp+"/api/project/{slug}/upload", h.handleAPIUpload)
	mux.HandleFunc("POST "+bp+"/api/upload", h.handleAPIUploadGeneral)

	// Management API (#198): configuration as code, e.g. with Terraform.
	// Bearer tokens with the manage scope only; see withManageAuth.
	mux.HandleFunc("GET "+bp+"/api/manage/orgs", h.withManageAuth(h.handleManageListOrgs))
	mux.HandleFunc("POST "+bp+"/api/manage/orgs", h.withManageAuth(h.handleManageCreateOrg))
	mux.HandleFunc("GET "+bp+"/api/manage/orgs/{id}", h.withManageAuth(h.handleManageGetOrg))
	mux.HandleFunc("PUT "+bp+"/api/manage/orgs/{id}", h.withManageAuth(h.handleManageUpdateOrg))
	mux.HandleFunc("DELETE "+bp+"/api/manage/orgs/{id}", h.withManageAuth(h.handleManageDeleteOrg))
	mux.HandleFunc("DELETE "+bp+"/api/manage/orgs/{id}/managed", h.withManageAuth(h.handleManageReleaseOrg))
	mux.HandleFunc("GET "+bp+"/api/manage/projects", h.withManageAuth(h.handleManageListProjects))
	mux.HandleFunc("POST "+bp+"/api/manage/projects", h.withManageAuth(h.handleManageCreateProject))
	mux.HandleFunc("GET "+bp+"/api/manage/projects/{id}", h.withManageAuth(h.handleManageGetProject))
	mux.HandleFunc("PUT "+bp+"/api/manage/projects/{id}", h.withManageAuth(h.handleManageUpdateProject))
	mux.HandleFunc("DELETE "+bp+"/api/manage/projects/{id}", h.withManageAuth(h.handleManageDeleteProject))
	mux.HandleFunc("DELETE "+bp+"/api/manage/projects/{id}/managed", h.withManageAuth(h.handleManageReleaseProject))
	mux.HandleFunc("GET "+bp+"/api/manage/groups", h.withManageAuth(h.handleManageListGroups))
	mux.HandleFunc("POST "+bp+"/api/manage/groups", h.withManageAuth(h.handleManageCreateGroup))
	mux.HandleFunc("GET "+bp+"/api/manage/groups/{id}", h.withManageAuth(h.handleManageGetGroup))
	mux.HandleFunc("PUT "+bp+"/api/manage/groups/{id}", h.withManageAuth(h.handleManageUpdateGroup))
	mux.HandleFunc("DELETE "+bp+"/api/manage/groups/{id}", h.withManageAuth(h.handleManageDeleteGroup))
	mux.HandleFunc("DELETE "+bp+"/api/manage/groups/{id}/managed", h.withManageAuth(h.handleManageReleaseGroup))
	mux.HandleFunc("GET "+bp+"/api/manage/grants", h.withManageAuth(h.handleManageListGrants))
	mux.HandleFunc("POST "+bp+"/api/manage/grants", h.withManageAuth(h.handleManageCreateGrant))
	mux.HandleFunc("GET "+bp+"/api/manage/grants/{id}", h.withManageAuth(h.handleManageGetGrant))
	mux.HandleFunc("PUT "+bp+"/api/manage/grants/{id}", h.withManageAuth(h.handleManageUpdateGrant))
	mux.HandleFunc("DELETE "+bp+"/api/manage/grants/{id}", h.withManageAuth(h.handleManageDeleteGrant))
	mux.HandleFunc("DELETE "+bp+"/api/manage/grants/{id}/managed", h.withManageAuth(h.handleManageReleaseGrant))

	// Profile routes
	mux.HandleFunc("GET "+bp+"/profile", h.withSession(h.requireAuth(h.handleProfilePage)))
	mux.HandleFunc("POST "+bp+"/profile/password", h.withSession(h.requireAuth(h.requireCSRF(h.handleChangePassword))))

	// Admin routes (project list + create accessible to editors)
	mux.HandleFunc("GET "+bp+"/admin/projects", h.withSession(h.requireEditorOrAdmin(h.handleAdminProjects)))
	mux.HandleFunc("POST "+bp+"/admin/projects", h.withSession(h.requireEditorOrAdmin(h.requireCSRF(h.handleAdminCreateProject))))
	// Edit / delete / access management are open to editors but each handler
	// gates on access.Checker.CanManage so a non-admin can only touch projects
	// they created (not every project they can merely see or upload to).
	mux.HandleFunc("GET "+bp+"/admin/projects/{slug}/edit", h.withSession(h.requireEditorOrAdmin(h.handleAdminEditProject)))
	mux.HandleFunc("POST "+bp+"/admin/projects/{slug}/edit", h.withSession(h.requireEditorOrAdmin(h.requireCSRF(h.handleAdminUpdateProject))))
	mux.HandleFunc("POST "+bp+"/admin/projects/{slug}/delete", h.withSession(h.requireEditorOrAdmin(h.requireCSRF(h.handleAdminDeleteProject))))
	mux.HandleFunc("POST "+bp+"/admin/projects/{slug}/grants", h.withSession(h.requireEditorOrAdmin(h.requireCSRF(h.handleAdminGrantProjectAccess))))
	mux.HandleFunc("POST "+bp+"/admin/projects/{slug}/grants/revoke", h.withSession(h.requireEditorOrAdmin(h.requireCSRF(h.handleAdminRevokeProjectAccess))))
	mux.HandleFunc("GET "+bp+"/admin/users", h.withSession(h.requireAdmin(h.handleAdminUsers)))
	mux.HandleFunc("POST "+bp+"/admin/users", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminCreateUser))))
	mux.HandleFunc("POST "+bp+"/admin/users/{id}/delete", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminDeleteUser))))
	mux.HandleFunc("POST "+bp+"/admin/users/{id}/role", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminUpdateUserRole))))
	mux.HandleFunc("POST "+bp+"/admin/users/{id}/password", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminResetPassword))))
	mux.HandleFunc("GET "+bp+"/admin/robots", h.withSession(h.requireAdmin(h.handleAdminRobots)))
	mux.HandleFunc("POST "+bp+"/admin/robots", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminCreateRobot))))
	mux.HandleFunc("POST "+bp+"/admin/robots/{id}/tokens", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminGenerateToken))))
	mux.HandleFunc("POST "+bp+"/admin/robots/{id}/tokens/{tid}/revoke", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminRevokeToken))))
	mux.HandleFunc("POST "+bp+"/admin/robots/{id}/delete", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminDeleteRobot))))
	mux.HandleFunc("POST "+bp+"/admin/robots/{id}/grants", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminGrantRobotAccess))))
	mux.HandleFunc("POST "+bp+"/admin/robots/grants/{grantID}/revoke", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminRevokeRobotAccess))))
	mux.HandleFunc("POST "+bp+"/admin/reindex", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminReindex))))
	// Unified access model (#150, #151): access groups, orgs, and the grants
	// that connect them.
	mux.HandleFunc("GET "+bp+"/admin/access-groups", h.withSession(h.requireAdmin(h.handleAdminAccessGroups)))
	mux.HandleFunc("POST "+bp+"/admin/access-groups", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminCreateAccessGroup))))
	mux.HandleFunc("POST "+bp+"/admin/access-groups/{id}/edit", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminUpdateAccessGroup))))
	mux.HandleFunc("POST "+bp+"/admin/access-groups/{id}/delete", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminDeleteAccessGroup))))
	mux.HandleFunc("POST "+bp+"/admin/access-groups/{id}/members", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminAddAccessGroupMember))))
	mux.HandleFunc("POST "+bp+"/admin/access-groups/members/{memberID}/delete", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminDeleteAccessGroupMember))))

	mux.HandleFunc("GET "+bp+"/admin/orgs", h.withSession(h.requireAdmin(h.handleAdminOrgs)))
	mux.HandleFunc("POST "+bp+"/admin/orgs", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminCreateOrg))))
	mux.HandleFunc("POST "+bp+"/admin/orgs/{id}/edit", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminUpdateOrg))))
	mux.HandleFunc("POST "+bp+"/admin/orgs/{id}/delete", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminDeleteOrg))))
	mux.HandleFunc("POST "+bp+"/admin/orgs/{id}/access/grant", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminGrantOrgAccess))))
	mux.HandleFunc("POST "+bp+"/admin/orgs/access/{grantID}/revoke", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminRevokeOrgAccess))))

	// The mechanisms the unified model replaces. Their tables still hold the
	// data the migration read, and stay until it has been confirmed good in
	// production — but nothing consults them any more, so their pages must not
	// keep accepting edits. A form that saves where nothing reads is precisely
	// the bug class this redesign set out to end, so the write routes are gone
	// and the old addresses point at what replaced them.
	mux.HandleFunc("GET "+bp+"/admin/groups", h.withSession(h.requireAdmin(h.retiredAccessPage("/admin/access-groups"))))
	mux.HandleFunc("GET "+bp+"/admin/global-access", h.withSession(h.requireAdmin(h.retiredAccessPage("/admin/orgs"))))
	mux.HandleFunc("GET "+bp+"/admin/access-lists", h.withSession(h.requireAdmin(h.retiredAccessPage("/admin/access-groups"))))

	mux.HandleFunc("POST "+bp+"/admin/deploy-docs", h.withSession(h.requireAdmin(h.requireCSRF(h.handleAdminDeployBuiltinDocs))))

	// Health check (keep at root for load balancer compatibility, but also at base path)
	mux.HandleFunc("GET "+bp+"/healthz", h.handleHealthz)
	if bp != "" {
		mux.HandleFunc("GET /healthz", h.handleHealthz)
		// Redirect root to base path for convenience when routes are prefixed
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, h.config.Server.BasePath+"/", http.StatusFound)
		})
	}
}

// render writes a template to w. CSRFToken is injected into the data map
// so every form template can render its hidden field without each handler
// remembering to pass it. data may be nil.
func (h *Handler) render(w http.ResponseWriter, r *http.Request, name string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	if _, present := data["CSRFToken"]; !present {
		data["CSRFToken"] = h.sessionMgr.CSRFToken(r)
	}
	if err := h.templates.Render(w, name, data); err != nil {
		h.logger.ErrorContext(r.Context(), "template render error", "template", name, "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

// redirect performs an HTTP redirect with the base path prepended to the path.
func (h *Handler) redirect(w http.ResponseWriter, r *http.Request, path string, code int) {
	http.Redirect(w, r, h.config.Server.BasePath+path, code)
}

// newProjectService wires the project service, including the grant store that
// makes a project's creator an admin of it (#150, #151).
func newProjectService(deps Deps) *projects.Service {
	svc := projects.NewService(deps.Projects, deps.Versions, deps.Access, deps.Storage, deps.Logger)
	svc.SetGrants(deps.AccessGrants)
	return svc
}
