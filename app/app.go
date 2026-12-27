package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zerodha/kite-mcp-server/app/metrics"
	"github.com/zerodha/kite-mcp-server/internal/storage"
	"github.com/zerodha/kite-mcp-server/kc"
	"github.com/zerodha/kite-mcp-server/kc/instruments"
	"github.com/zerodha/kite-mcp-server/mcp"
	"github.com/zerodha/kite-mcp-server/oauth"
	"github.com/zerodha/kite-mcp-server/web"
)

// App represents the main application structure
type App struct {
	state            storage.State
	Config           *Config
	Version          string
	startTime        time.Time
	kcManager        *kc.Manager
	oauthServer      *oauth.Server
	jwtOauthHandlers *oauth.Handlers
	browserApprovals *mcp.BrowserApprovals
	logger           *slog.Logger
	metrics          *metrics.Manager
	rateLimiter      *web.RateLimiter
}

// Config holds the application configuration
type Config struct {
	SQLitePath             string
	KiteAPIKey             string
	KiteAPISecret          string
	KiteTradeAPIBaseURI    string
	AppPort                string
	AppHost                string
	ExcludedTools          string
	AdminSecretPath        string
	JWTSecret              string
	OAuthIssuer            string
	OAuthTokenTTL          string
	MCPSessionTimeout      string
	TrustedProxyCIDRs      []string
	DisableOAuthRateLimits bool
}

const (
	DefaultPort              = "8080"
	DefaultHost              = "localhost"
	DefaultOAuthTokenTTL     = "168h"
	DefaultMCPSessionTimeout = "24h"
)

func NewApp(logger *slog.Logger) *App {
	return &App{
		Config: &Config{
			SQLitePath:             os.Getenv("SQLITE_PATH"),
			KiteAPIKey:             os.Getenv("KITE_API_KEY"),
			KiteAPISecret:          os.Getenv("KITE_API_SECRET"),
			KiteTradeAPIBaseURI:    os.Getenv("KITE_TRADE_API_BASE_URI"),
			AppPort:                os.Getenv("APP_PORT"),
			AppHost:                os.Getenv("APP_HOST"),
			ExcludedTools:          os.Getenv("EXCLUDED_TOOLS"),
			AdminSecretPath:        os.Getenv("ADMIN_ENDPOINT_SECRET_PATH"),
			JWTSecret:              os.Getenv("JWT_SECRET"),
			OAuthIssuer:            os.Getenv("OAUTH_ISSUER"),
			OAuthTokenTTL:          os.Getenv("OAUTH_TOKEN_TTL"),
			MCPSessionTimeout:      os.Getenv("MCP_SESSION_TIMEOUT"),
			TrustedProxyCIDRs:      parseCSVEnv(os.Getenv("TRUSTED_PROXY_CIDRS")),
			DisableOAuthRateLimits: os.Getenv("DISABLE_OAUTH_RATE_LIMITS") == "true",
		},
		Version:   "v0.0.0",
		startTime: time.Now(),
		logger:    logger,
	}
}

func parseCSVEnv(value string) []string {
	if value == "" {
		return nil
	}

	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}
	return result
}

func (app *App) SetVersion(version string) {
	app.Version = version
}

func (app *App) LoadConfig() error {
	if app.Config.AppPort == "" {
		app.Config.AppPort = DefaultPort
	}
	if app.Config.AppHost == "" {
		app.Config.AppHost = DefaultHost
	}
	if port, err := strconv.Atoi(app.Config.AppPort); err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("APP_PORT must be an integer between 1 and 65535 (got %q)", app.Config.AppPort)
	}
	if app.Config.KiteAPIKey == "" || app.Config.KiteAPISecret == "" {
		return fmt.Errorf("KITE_API_KEY or KITE_API_SECRET is missing")
	}
	if trimmed := len(strings.TrimSpace(app.Config.JWTSecret)); trimmed < 32 {
		return fmt.Errorf("JWT_SECRET must be at least 32 bytes (got %d)", trimmed)
	}
	// Default OAuth issuer to local URL if not set
	if app.Config.OAuthIssuer == "" {
		app.Config.OAuthIssuer = "http://" + app.buildServerURL()
	}
	issuer, err := url.Parse(app.Config.OAuthIssuer)
	if err != nil || issuer.Hostname() == "" || !sameMCPOrigin(issuer, issuer) ||
		issuer.User != nil || (issuer.Path != "" && issuer.Path != "/") || issuer.RawQuery != "" || issuer.ForceQuery ||
		issuer.Fragment != "" || strings.Contains(app.Config.OAuthIssuer, "#") {
		return fmt.Errorf("OAUTH_ISSUER must be an HTTP or HTTPS origin without credentials, a path, a query, or a fragment")
	}
	app.Config.OAuthIssuer = strings.TrimSuffix(app.Config.OAuthIssuer, "/")
	if app.Config.OAuthTokenTTL == "" {
		app.Config.OAuthTokenTTL = DefaultOAuthTokenTTL
	}
	if _, err := time.ParseDuration(app.Config.OAuthTokenTTL); err != nil {
		return fmt.Errorf("invalid OAUTH_TOKEN_TTL: %w", err)
	}
	if tokenTTL, _ := time.ParseDuration(app.Config.OAuthTokenTTL); tokenTTL <= 0 {
		return fmt.Errorf("OAUTH_TOKEN_TTL must be greater than zero")
	} else if tokenTTL > kc.DefaultSessionDuration {
		return fmt.Errorf("OAUTH_TOKEN_TTL must not exceed the application grant lifetime of %s", kc.DefaultSessionDuration)
	}
	if app.Config.MCPSessionTimeout == "" {
		app.Config.MCPSessionTimeout = DefaultMCPSessionTimeout
	}
	if _, err := time.ParseDuration(app.Config.MCPSessionTimeout); err != nil {
		return fmt.Errorf("invalid MCP_SESSION_TIMEOUT: %w", err)
	}
	if sessionTimeout, _ := time.ParseDuration(app.Config.MCPSessionTimeout); sessionTimeout <= 0 {
		return fmt.Errorf("MCP_SESSION_TIMEOUT must be greater than zero")
	}
	for _, cidr := range app.Config.TrustedProxyCIDRs {
		if _, err := netip.ParsePrefix(cidr); err != nil {
			return fmt.Errorf("invalid TRUSTED_PROXY_CIDRS entry %q: %w", cidr, err)
		}
	}
	if app.Config.KiteTradeAPIBaseURI != "" {
		baseURI, err := url.Parse(app.Config.KiteTradeAPIBaseURI)
		if err != nil || baseURI.Hostname() == "" || baseURI.User != nil {
			return fmt.Errorf("KITE_TRADE_API_BASE_URI must be a valid URL without credentials")
		}
		host := baseURI.Hostname()
		loopback := strings.EqualFold(host, "localhost")
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil && ip.IsLoopback() {
			loopback = true
		}
		if baseURI.Scheme != "https" && !(baseURI.Scheme == "http" && loopback) {
			return fmt.Errorf("KITE_TRADE_API_BASE_URI must use HTTPS (HTTP is allowed only for loopback hosts)")
		}
	}
	if p := app.Config.AdminSecretPath; p != "" {
		if strings.TrimSpace(p) != p || strings.ContainsAny(p, "/?#") || strings.Contains(p, "..") {
			return fmt.Errorf("ADMIN_ENDPOINT_SECRET_PATH must be a single non-empty path segment without '/', '?', '#', or '..'")
		}
	}
	return nil
}

func (app *App) RunServer() error {
	url := app.buildServerURL()
	app.configureHTTPClient()
	mcpServer, err := app.initializeServices()
	if err != nil {
		return err
	}
	defer app.shutdownServices()
	srv := app.createHTTPServer(url)
	stop := app.setupGracefulShutdown(srv)
	defer stop()
	return app.startServer(srv, mcpServer, url)
}

func (app *App) buildServerURL() string {
	return net.JoinHostPort(app.Config.AppHost, app.Config.AppPort)
}

func (app *App) configureHTTPClient() {
	http.DefaultClient.Timeout = 30 * time.Second
}

func (app *App) initializeServices() (_ *mcpsdk.Server, err error) {
	defer func() {
		if err != nil {
			app.shutdownServices()
		}
	}()
	app.logger.Info("Initializing services...")
	tokenTTL, err := time.ParseDuration(app.Config.OAuthTokenTTL)
	if err != nil {
		return nil, fmt.Errorf("invalid OAUTH_TOKEN_TTL: %w", err)
	}
	if app.Config.SQLitePath != "" {
		key := hmac.New(sha256.New, []byte(app.Config.JWTSecret))
		_, _ = key.Write([]byte("kite-mcp/sqlite/v1\x00" + app.Config.OAuthIssuer + "\x00" + app.Config.KiteAPIKey))
		state, openErr := storage.OpenSQLite(app.Config.SQLitePath, key.Sum(nil))
		if openErr != nil {
			return nil, fmt.Errorf("open SQLite state: %w", openErr)
		}
		app.state = state
		app.logger.Info("SQLite state enabled")
	}
	// --- Instruments Manager ---
	instManager, err := instruments.New(instruments.Config{Logger: app.logger})
	if err != nil {
		return nil, fmt.Errorf("failed to create instruments manager: %w", err)
	}

	// --- Metrics & Rate Limiter ---
	app.metrics = metrics.New(metrics.Config{
		ServiceName:     "kite-mcp-server",
		AdminSecretPath: app.Config.AdminSecretPath,
		AutoCleanup:     true,
	})
	app.rateLimiter = web.NewRateLimiter(app.Config.TrustedProxyCIDRs...)
	if app.Config.DisableOAuthRateLimits {
		app.logger.Warn("OAuth IP rate limits disabled", "config", "DISABLE_OAUTH_RATE_LIMITS")
	}

	// --- Kite Connect Manager ---
	kcManager, err := kc.New(kc.Config{
		State:           app.state,
		APIKey:          app.Config.KiteAPIKey,
		APISecret:       app.Config.KiteAPISecret,
		KiteBaseURI:     app.Config.KiteTradeAPIBaseURI,
		Logger:          app.logger,
		Metrics:         app.metrics,
		Instruments:     instManager,
		SessionDuration: kc.DefaultSessionDuration,
	})
	if err != nil {
		instManager.Shutdown()
		return nil, fmt.Errorf("failed to create Kite Connect manager: %w", err)
	}
	app.kcManager = kcManager

	// --- JWT OAuth Server ---
	app.oauthServer = oauth.New(oauth.Config{
		State:             app.state,
		Issuer:            app.Config.OAuthIssuer,
		JWTSecret:         []byte(app.Config.JWTSecret),
		TokenTTL:          tokenTTL,
		SessionExpiry:     kcManager.SessionExpiry,
		TrustedProxyCIDRs: app.Config.TrustedProxyCIDRs,
		DisableRateLimits: app.Config.DisableOAuthRateLimits,
	})
	if err := app.oauthServer.RestoreState(); err != nil {
		return nil, fmt.Errorf("restore OAuth state: %w", err)
	}
	app.jwtOauthHandlers = oauth.NewHandlers(app.oauthServer, app.kcManager, app.logger)
	if err := app.jwtOauthHandlers.RestoreState(); err != nil {
		return nil, fmt.Errorf("restore consent state: %w", err)
	}

	app.logger.Info("Static docs site ready (moat-generated)")

	// --- MCP Server & Tools ---
	app.logger.Info("Creating MCP server and registering tools...")
	mcpServer, err := mcp.NewServerWithStorage(
		&mcpsdk.Implementation{Name: "Kite MCP Server", Version: app.Version}, app.state,
	)
	if err != nil {
		return nil, fmt.Errorf("restore native approvals: %w", err)
	}
	mcp.RegisterTools(mcpServer, kcManager, app.Config.ExcludedTools, app.logger)
	app.browserApprovals = mcp.NewBrowserApprovals(kcManager, app.oauthServer)
	if err := app.browserApprovals.RestoreState(); err != nil {
		return nil, fmt.Errorf("restore browser approvals: %w", err)
	}
	app.browserApprovals.Attach(mcpServer)

	app.logger.Info("All services initialized.")
	return mcpServer, nil
}

func (app *App) createHTTPServer(url string) *http.Server {
	return &http.Server{
		Addr:              url,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
		// SSE responses and native approval forms may stay open for minutes.
		// Bound request reads without imposing a response write deadline.
	}
}

func (app *App) setupGracefulShutdown(srv *http.Server) func() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		app.logger.Info("Shutting down server...")

		// Shutdown HTTP server
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			app.logger.Error("Server shutdown error", "error", err)
			_ = srv.Close()
		}
		app.logger.Info("Server shutdown complete")
	}()
	// Also release the signal registration and wait for HTTP draining when
	// ListenAndServe fails, or returns before Shutdown has finished.
	return func() {
		stop()
		<-done
	}
}

func (app *App) shutdownServices() {
	if app.kcManager != nil {
		app.kcManager.Shutdown()
	}
	if app.metrics != nil {
		app.metrics.Shutdown()
	}
	if app.rateLimiter != nil {
		app.rateLimiter.Shutdown()
	}
	if app.state != nil {
		if err := app.state.Close(); err != nil {
			app.logger.Error("State store close failed", "error", err)
		}
		app.state = nil
	}
}

func (app *App) setupMux() *http.ServeMux {
	mux := http.NewServeMux()
	if app.Config.AdminSecretPath != "" {
		mux.HandleFunc("/admin/", app.metrics.AdminHTTPHandler())
	}

	// Docs routes (moat-generated static site)
	mux.Handle("/", NewDocsHandler())

	if app.browserApprovals != nil {
		mux.Handle("/order-approvals/", app.browserApprovals)
	}

	// OAuth endpoints (JWT-based). Keep rate-limit rejections inside observation.
	observeOAuth := func(mode string, next http.Handler) http.Handler {
		return app.metrics.HTTPMiddleware("oauth_http", mode, next)
	}
	mux.Handle("/callback", observeOAuth("callback", http.HandlerFunc(app.jwtOauthHandlers.HandleCallback)))
	var authorize http.Handler = http.HandlerFunc(app.jwtOauthHandlers.HandleAuthorize)
	var token http.Handler = http.HandlerFunc(app.jwtOauthHandlers.HandleToken)
	if !app.Config.DisableOAuthRateLimits {
		authorize = app.rateLimiter.MiddlewareWithRejection(authorize, app.jwtOauthHandlers.HandleAuthorizeRateLimit)
		token = app.rateLimiter.Middleware(token)
	}
	mux.Handle("/authorize", observeOAuth("authorize", authorize))
	mux.Handle("/token", observeOAuth("token", token))
	mux.Handle("/.well-known/oauth-authorization-server", observeOAuth("discovery", http.HandlerFunc(app.jwtOauthHandlers.HandleDiscovery)))
	mux.Handle("/.well-known/oauth-protected-resource", observeOAuth("protected_resource", http.HandlerFunc(app.jwtOauthHandlers.HandleProtectedResourceMetadata)))
	mux.Handle("/register", observeOAuth("register", http.HandlerFunc(app.jwtOauthHandlers.HandleRegister)))
	return mux
}

func (app *App) serveHTTPServer(srv *http.Server) error {
	err := srv.ListenAndServe()
	if err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("HTTP server error: %w", err)
	}
	return nil
}

// securityHeaders wraps a handler with standard security headers.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// validateMCPOrigin checks every method, including SSE GET and OPTIONS.
// net/http.CrossOriginProtection exempts safe methods, so it cannot enforce
// the MCP transport's requirement by itself. Use the configured public issuer
// origin so TLS termination does not make valid HTTPS browser origins fail.
func validateMCPOrigin(publicURL string, next http.Handler) http.Handler {
	public, err := url.Parse(publicURL)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origins := r.Header.Values("Origin")
		if len(origins) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		var origin *url.URL
		var parseErr error
		if len(origins) == 1 {
			origin, parseErr = url.Parse(origins[0])
		}
		if err != nil || public == nil || public.Host == "" ||
			len(origins) != 1 || parseErr != nil || origin == nil || strings.Contains(origins[0], "#") ||
			(origin.Scheme != "http" && origin.Scheme != "https") ||
			origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" ||
			!sameMCPOrigin(origin, public) {
			http.Error(w, "Forbidden: invalid Origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Origin identity includes the effective port: HTTPS :443 and HTTP :80 are
// equivalent to omitting the port, while other ports remain distinct.
func sameMCPOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) int {
		if u.Port() != "" {
			value, err := strconv.Atoi(u.Port())
			if err != nil || value < 0 || value > 65535 {
				return -1
			}
			return value
		}
		if strings.HasSuffix(u.Host, ":") {
			return -1 // An explicit empty port is not a serialized Origin.
		}
		switch strings.ToLower(u.Scheme) {
		case "https":
			return 443
		case "http":
			return 80
		default:
			return -1
		}
	}
	aPort, bPort := port(a), port(b)
	return a.Hostname() != "" && strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) && aPort >= 0 && aPort == bPort
}

func (app *App) startServer(srv *http.Server, mcpServer *mcpsdk.Server, url string) error {
	app.logger.Info("Starting MCP server", "url", "http://"+srv.Addr+"/mcp")
	sessionTimeout, err := time.ParseDuration(app.Config.MCPSessionTimeout)
	if err != nil {
		return fmt.Errorf("invalid MCP_SESSION_TIMEOUT: %w", err)
	}
	streamable := mcp.NewHTTPHandler(
		mcpServer,
		&mcpsdk.StreamableHTTPOptions{
			Logger:         app.logger,
			SessionTimeout: sessionTimeout,
		},
	)
	mux := app.setupMux()
	mux.Handle("/mcp", validateMCPOrigin(app.Config.OAuthIssuer, app.oauthServer.Middleware(http.HandlerFunc(streamable.ServeHTTP))))
	srv.Handler = securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if storage.Check(app.state) != nil {
			http.Error(w, "Storage unavailable", http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	return app.serveHTTPServer(srv)
}
