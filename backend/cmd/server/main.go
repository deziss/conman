package main

import (
	"conman-backend/internal/alerts"
	"conman-backend/internal/api"
	"conman-backend/internal/authz"
	"conman-backend/internal/buildinfo"
	"conman-backend/internal/config"
	"conman-backend/internal/events"
	"conman-backend/internal/license"
	"conman-backend/internal/logfanout"
	"conman-backend/internal/middleware"
	"conman-backend/internal/models"
	"conman-backend/internal/observability"
	"conman-backend/internal/service"
	"conman-backend/internal/tsdb"
	tsdbopen "conman-backend/internal/tsdb/open"
	"conman-backend/internal/workloads"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"conman-backend/internal/lease"
	"conman-backend/internal/replicas"
	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	chiMiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// handleVersion serves the public build version. An operator running an
// air-gapped fleet needs to confirm what is deployed before authenticating,
// and a supply-chain audit needs to match a running container to a release
// tag. It deliberately exposes only the version: no host details, paths, or
// runtime/driver versions.
func handleVersion(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]string{
		"app":     buildinfo.AppName,
		"version": buildinfo.Version,
	})
}

func ensureInitialAdmin(db *gorm.DB, email, password string) error {
	var existingAdmin models.User
	err := db.Where("role = ?", "admin").First(&existingAdmin).Error
	if err == nil {
		// ADMIN_PASSWORD is a bootstrap-only setting. Existing administrator
		// credentials must never be reset implicitly during a restart.
		return nil
	}
	if err != gorm.ErrRecordNotFound {
		return fmt.Errorf("check for existing administrator: %w", err)
	}

	if strings.TrimSpace(email) == "" {
		return fmt.Errorf("ADMIN_EMAIL must be set when initializing the first administrator")
	}
	if !config.IsStrongInitialAdminPassword(password) {
		return fmt.Errorf("no administrator exists; set ADMIN_PASSWORD to a strong password of at least 16 characters using at least three character classes")
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash initial administrator password: %w", err)
	}

	var user models.User
	err = db.Where("email = ?", email).First(&user).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return fmt.Errorf("check initial administrator email: %w", err)
	}
	if err == gorm.ErrRecordNotFound {
		user = models.User{
			Email:    email,
			Password: string(hashedPassword),
			FullName: "Admin User",
			Role:     "admin",
		}
		if err := db.Create(&user).Error; err != nil {
			return fmt.Errorf("create initial administrator: %w", err)
		}
		log.Printf("Seeded initial administrator account: %s", email)
		return nil
	}

	// If this configured address already belongs to a user but the database
	// has no administrator, the explicit bootstrap secret authorizes promoting
	// that account. This branch is never reached on subsequent restarts.
	user.Password = string(hashedPassword)
	user.Role = "admin"
	if err := db.Save(&user).Error; err != nil {
		return fmt.Errorf("promote initial administrator account: %w", err)
	}
	log.Printf("Promoted configured account to initial administrator: %s", email)
	return nil
}

// Shutdown timing. The total must stay inside the stop grace the deployment
// runtime gives the process — nothing in this repo sets stop_grace_period,
// terminationGracePeriodSeconds or TimeoutStopSec, so Docker's default 10s
// SIGKILL is the real outer deadline.
const (
	shutdownBudget      = 10 * time.Second
	shutdownDrainBudget = 3 * time.Second
)

// HTTP listener timing.
//
// WriteTimeout is the constraint that used to strangle stack import / export:
// it is applied to the connection's write deadline before the handler runs and
// covers the whole response, so a 30s value closed the connection while the
// agent was still cloning. It is derived from api.AgentProxyLongTimeout plus a
// margin for the response body, so the proxy gives up first and produces the
// useful error, and the listener only acts as the outer backstop.
//
// ReadTimeout has to rise with it: it bounds reading the request *body* too,
// and the import archive upload (up to 80 MiB) travels on the same connection
// as the commit that follows it.
//
// The alternative considered was dropping the global read/write deadlines and
// wrapping the fast routes in http.TimeoutHandler. That was rejected: this
// server also serves hijacked WebSocket upgrades (agent log/exec streams and
// the proxied agent sockets), and TimeoutHandler's ResponseWriter does not
// implement http.Hijacker — wrapping anything near those routes breaks them,
// and it buffers the response instead of streaming it. A global WriteTimeout
// is safe here precisely because the hijacked connections are unaffected by
// it: net/http returns early for a hijacked connection without resetting the
// deadline, and gorilla/websocket then clears the inherited deadlines itself
// (websocket/server.go, netConn.SetDeadline(time.Time{}) after Hijack), which
// is what keeps long-lived streams alive. Slow-loris exposure is covered by
// ReadHeaderTimeout rather than by a small WriteTimeout.
const (
	serverReadTimeout       = api.AgentProxyLongTimeout + 15*time.Second
	serverWriteTimeout      = api.AgentProxyLongTimeout + 15*time.Second
	serverReadHeaderTimeout = 10 * time.Second
	serverIdleTimeout       = 60 * time.Second
)

// newHTTPServer wires the listener timeouts into the server. It exists as a
// function rather than an inline literal so cmd/server's tests can assert the
// write deadline still clears the agent's git budget — an inline literal in
// main() is exactly the place a 30s quietly returns.
func newHTTPServer(port string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              ":" + port,
		Handler:           handler,
		ReadTimeout:       serverReadTimeout,
		WriteTimeout:      serverWriteTimeout,
		ReadHeaderTimeout: serverReadHeaderTimeout,
		IdleTimeout:       serverIdleTimeout,
	}
}

func main() {
	// 1. Load Config
	config.LoadConfig()

	// 2. Init Docker Client
	service.InitDockerClient()
	service.InitStatsCollector()

	// 3. Init Database (supports SQLite and PostgreSQL)
	var (
		db  *gorm.DB
		err error
	)
	switch config.AppConfig.DatabaseDriver {
	case "postgres":
		db, err = gorm.Open(postgres.Open(config.AppConfig.DatabaseDSN), &gorm.Config{})
		if err != nil {
			log.Fatal("Failed to connect to PostgreSQL:", err)
		}
		log.Println("Connected to PostgreSQL database")
	default:
		// glebarez/sqlite is the pure-Go driver (modernc), so one CGO_ENABLED=0
		// binary runs on Linux and Windows; gorm.io/driver/sqlite needs cgo and
		// only links on a host with a C toolchain.
		// DATABASE_URL pragmas use this driver's syntax: _pragma=busy_timeout(N),
		// not mattn's _busy_timeout=N, which this driver accepts then ignores.
		db, err = gorm.Open(sqlite.Open(config.AppConfig.DatabaseURL), &gorm.Config{})
		if err != nil {
			log.Fatal("Failed to connect to SQLite database:", err)
		}
		log.Println("Connected to SQLite database:", config.AppConfig.DatabaseURL)
	}

	// Configure connection pool
	if sqlDB, poolErr := db.DB(); poolErr == nil {
		sqlDB.SetMaxOpenConns(25)
		sqlDB.SetMaxIdleConns(5)
		sqlDB.SetConnMaxLifetime(5 * time.Minute)
	}

	// Auto Migrate
	err = db.AutoMigrate(&models.User{}, &models.APIKey{}, &models.Environment{}, &models.Agent{}, &models.Stack{}, &models.AgentSnapshot{}, &models.AlertRule{}, &models.AlertChannel{}, &models.AlertEvent{}, &models.LicenseCache{}, &models.Activity{}, &models.VulnerabilityReport{}, &models.Com0Delivery{}, &models.RuntimeEvent{}, &models.ControllerLease{}, &models.ReplicaGroup{})
	if err != nil {
		log.Fatal("Failed to migrate database:", err)
	}

	// Bootstrap only when the database has no administrator. A missing
	// ADMIN_PASSWORD is intentionally harmless for existing installations.
	if err := ensureInitialAdmin(db, config.AppConfig.AdminEmail, config.AppConfig.AdminPassword); err != nil {
		log.Fatal("Unable to initialize administrator account: ", err)
	}

	// 4. Init the agent history store. SQL (SQLite, PostgreSQL or TimescaleDB) is
	// the default; METRICS_* in internal/config selects it and its retention.
	retention, err := historyRetention()
	if err != nil {
		log.Fatal(err)
	}
	historyStore, err := tsdbopen.Open(tsdbopen.Settings{
		Backend:   config.AppConfig.MetricsBackend,
		DSN:       config.AppConfig.MetricsDatabaseDSN,
		Retention: retention,
	}, db, config.AppConfig.DatabaseDriver)
	if err != nil {
		log.Fatal("Failed to open metrics store: ", err)
	}
	if err := historyStore.Init(context.Background()); err != nil {
		log.Printf("Warning: metrics schema init failed: %v", err)
	}
	log.Printf("Agent history backend: %s", historyStore.Name())

	// 5. Init Casbin (Database Adapter)
	authz.InitCasbin(db)

	// 6. Init License Service
	licenseService := license.NewLicenseService(db)

	// 7. Setup Router (Chi)
	r := chi.NewRouter()

	// Middleware
	r.Use(middleware.RedactedLogger)
	r.Use(chiMiddleware.Recoverer)
	r.Use(observability.ChiMiddleware)

	// CORS
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   config.AppConfig.CorsOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"},
		AllowedHeaders:   []string{"Origin", "Content-Type", "Authorization", "Accept", "X-Master-Key", "X-API-Key", "X-Agent-Token"},
		ExposedHeaders:   []string{"Content-Length"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	// Handlers (hoisted for use by alert evaluator)
	activityService := service.NewActivityService(db)
	activityHandler := api.NewActivityHandler(activityService)
	service.InitScannerService(db, activityService)
	agentHandler := api.NewAgentHandler(db, historyStore, licenseService, activityService)

	// Runtime events (Namespaces history and live stream). The writer is
	// buffered; the stream reads the shared table and is woken by flushes and,
	// on PostgreSQL, by LISTEN/NOTIFY so other instances' events arrive too.
	eventRetention, err := events.ParseRetention(config.AppConfig.EventsRetention)
	if err != nil {
		log.Fatal(err)
	}
	runtimeEvents := events.NewStore(db, config.AppConfig.DatabaseDriver, events.Options{})
	eventStream := events.NewStream(db, config.AppConfig.DatabaseDriver, config.AppConfig.DatabaseDSN)
	runtimeEvents.SetNotifier(eventStream.Wake)
	agentHandler.SetRuntimeEvents(runtimeEvents)

	// SQLite is a single instance, so its in-memory agent state is authoritative
	// and fresher than the snapshot table. Any other driver reads the shared
	// snapshots so every instance returns the same scopes.
	var fleetSource workloads.FleetSource = workloads.DBFleet{DB: db}
	if config.AppConfig.DatabaseDriver != "postgres" {
		fleetSource = agentHandler
	}
	// Replica groups join the scope view so a group with no running container
	// still appears in its conman/<namespace> scope.
	readModel := workloads.NewReadModel(workloads.WithGroups{Source: fleetSource, Groups: workloads.DBGroups{DB: db}}, workloads.DBEvents{DB: db}, workloads.DefaultCacheTTL)
	scopesHandler := api.NewScopesHandler(db, readModel, eventStream)

	// Replica group controller (Pro+). Only the holder of the replica-controller
	// lease acts, so several backend instances can run it safely. The licence
	// check stops it acting when the feature is not entitled.
	replicaController := replicas.NewController(
		replicas.ListGroups(db), fleetSource, api.NewReplicaAgentClient(agentHandler),
		runtimeEvents, lease.New(db), replicas.NewHolderID(),
	)
	// Container exit and removal events reach the controller through the same
	// stream the Namespaces page uses, which on PostgreSQL carries every
	// instance's events, so the lease holder hears about all of them. The tick
	// stays as the fallback.
	replicaController.Stream = replicas.StreamSource{Stream: eventStream}
	replicaController.Entitled = func() bool {
		st := licenseService.GetState()
		return st != nil && st.HasFeature("replica_groups")
	}
	replicaGroupHandler := api.NewReplicaGroupHandler(db, agentHandler, fleetSource, replicaController)

	// Consolidated live logs (log_aggregation). Hubs are per instance; the
	// limits are validated at boot so a bad value stops the server.
	logBuffer, logIdleTTL, logMaxHubs, err := config.AppConfig.LogFanoutSettings()
	if err != nil {
		log.Fatal(err)
	}
	logFanout, err := logfanout.NewManager(logfanout.Config{
		BufferLines: logBuffer,
		IdleTTL:     logIdleTTL,
		MaxHubs:     logMaxHubs,
		Resolver:    api.NewLogResolver(readModel, agentHandler.LookupLogAgent),
		Dial:        agentHandler.DialLogStream,
		Local:       api.DockerLocalLogs,
	})
	if err != nil {
		log.Fatal(err)
	}
	scopesHandler.SetLogFanout(logFanout)

	// API v1 Group
	r.Route("/api/v1", func(r chi.Router) {
		// Handlers
		authHandler := api.NewAuthHandler(db)
		userHandler := api.NewUserHandler(db)
		containerHandler := api.NewContainerHandler()
		dockerHandler := api.NewDockerHandler()
		scannerHandler := api.NewScannerHandler()
		networkHandler := api.NewNetworkHandler()
		volumeHandler := api.NewVolumeHandler()
		environmentHandler := api.NewEnvironmentHandler(db)

		// Middleware Instance
		mw := middleware.NewMiddleware(db)

		// Stack Handler
		stackHandler := api.NewStackHandler(db)

		// Public Routes
		// security: per-IP token bucket (5 sustained login/s equivalent is
		// generous for real users; capacity 10 absorbs bursts) to blunt
		// credential brute-forcing. Previously this route was unthrottled.
		loginLimiter := middleware.NewRateLimiter(0.5, 10)
		r.With(loginLimiter.Middleware).Post("/auth/login", authHandler.Login)
		r.Post("/webhooks/stacks/{id}", stackHandler.WebhookDeploy)

		// com0 delivery callbacks. Mounted only when a signing secret exists:
		// the HMAC is the only authentication this route has, so an unconfigured
		// deployment gets no endpoint rather than an open one.
		com0Webhook := api.NewCom0WebhookHandler(db)
		if com0Webhook.Enabled() {
			com0Webhook.RegisterRoutes(r)
			log.Println("com0: delivery webhook enabled at /api/v1/webhooks/com0")
		}

		// Agent Routes (registration, heartbeat, report - secured with agent PSK)
		r.Group(func(r chi.Router) {
			r.Use(middleware.AgentAuthMiddleware)
			agentHandler.RegisterPublicRoutes(r)
		})

		// Protected Routes
		r.Group(func(r chi.Router) {
			r.Use(mw.AuthMiddleware)
			r.Use(middleware.NewLicenseMiddleware(licenseService))

			// License Management
			licenseHandler := api.NewLicenseHandler(licenseService)
			licenseHandler.RegisterRoutes(r, mw.RequirePermission)

			// User Management
			r.Route("/users", func(r chi.Router) {
				// Only Admin can list/create users
				r.Use(mw.RequirePermission("users", "write"))
				r.Get("/", userHandler.ListUsers)
				r.Post("/", userHandler.CreateUser)
				r.Put("/{id}", userHandler.UpdateUser)
			})

			environmentHandler.RegisterRoutes(r, mw.RequirePermission)

			// Profile / API Keys (Self Service) — programmatic API access is a Pro+ feature
			r.Route("/profile", func(r chi.Router) {
				r.Route("/keys", func(r chi.Router) {
					r.Use(middleware.RequireFeature("api"))
					r.Get("/", userHandler.ListAPIKeys)
					r.Post("/", userHandler.GenerateAPIKey)
					r.Delete("/{id}", userHandler.RevokeAPIKey)
				})
			})

			// Docker System
			r.Route("/docker", func(r chi.Router) {
				// Images Subgroup
				r.Group(func(r chi.Router) {
					r.Use(mw.RequirePermission("images", "read"))
					r.Get("/images", dockerHandler.ListImages)
					r.Get("/images/{id}", dockerHandler.InspectImage)
					r.Get("/system/info", dockerHandler.GetSystemInfo)
					r.Get("/system/df", middleware.RequireFeature("volume_sizes")(http.HandlerFunc(dockerHandler.GetSystemDF)).ServeHTTP)
					r.Get("/system/stats", dockerHandler.GetSystemStats)
					r.Get("/images/{id}/check-update", middleware.RequireFeature("update_check")(http.HandlerFunc(dockerHandler.CheckUpdate)).ServeHTTP)
					r.Get("/images/{id}/vulnerabilities", scannerHandler.GetImageVulnerabilities)

					r.Group(func(r chi.Router) {
						r.Use(mw.RequirePermission("images", "write"))
						r.Delete("/images/{id}", dockerHandler.RemoveImage)
						r.Post("/images/{id}/scan", scannerHandler.ScanImage)
						r.Post("/images/pull", dockerHandler.PullImage)
						r.Post("/prune/containers", dockerHandler.PruneContainers)
						r.Post("/prune/images", dockerHandler.PruneImages)
					})
				})

				// Containers Subgroup (Re-integrated correctly)
				r.Get("/containers", mw.RequirePermission("containers", "read")(http.HandlerFunc(containerHandler.ListContainers)).ServeHTTP)

				r.Route("/containers/{id}", func(r chi.Router) {
					r.Use(mw.RequirePermission("containers", "read"))
					r.Get("/", containerHandler.InspectContainer)
					r.Get("/logs", containerHandler.StreamLogs)
					r.Get("/stats", containerHandler.StreamStats)

					r.Group(func(r chi.Router) {
						r.Use(mw.RequirePermission("containers", "write"))
						r.Get("/exec", containerHandler.StreamExec)
						r.Post("/start", containerHandler.StartContainer)
						r.Post("/stop", containerHandler.StopContainer)
						r.Post("/pause", containerHandler.PauseContainer)
						r.Post("/unpause", containerHandler.UnpauseContainer)
						r.Post("/restart", containerHandler.RestartContainer)
						r.Delete("/", containerHandler.RemoveContainer)
						r.Get("/files", containerHandler.ListContainerFiles)
						r.Get("/files/download", middleware.RequireFeature("file_download")(http.HandlerFunc(containerHandler.DownloadContainerFile)).ServeHTTP)
						r.Post("/files/upload", containerHandler.UploadContainerFile)
						r.Post("/update", middleware.RequireFeature("live_tuning")(http.HandlerFunc(containerHandler.UpdateContainer)).ServeHTTP)
					})
				})

			})

			// Docker Networks
			r.Route("/docker/networks", func(r chi.Router) {
				r.Use(mw.RequirePermission("networks", "read"))
				r.Get("/", networkHandler.ListNetworks)

				r.Group(func(r chi.Router) {
					r.Use(mw.RequirePermission("networks", "write"))
					r.Post("/", networkHandler.CreateNetwork)
					r.Delete("/{id}", networkHandler.RemoveNetwork)
					r.Post("/{id}/duplicate", networkHandler.DuplicateNetwork)
					r.Post("/{id}/connect", networkHandler.ConnectContainer)
					r.Post("/{id}/disconnect", networkHandler.DisconnectContainer)
				})
			})

			// Docker Volumes
			r.Route("/docker/volumes", func(r chi.Router) {
				r.Use(mw.RequirePermission("volumes", "read"))
				r.Get("/", volumeHandler.ListVolumes)

				r.Group(func(r chi.Router) {
					r.Use(mw.RequirePermission("volumes", "write"))
					r.Post("/", volumeHandler.CreateVolume)
					r.Delete("/{name}", volumeHandler.RemoveVolume)
					r.Post("/prune", volumeHandler.PruneVolumes)
					r.Post("/{name}/browse", volumeHandler.BrowseVolume)
				})
			})

			// Stacks (Pro+) — stack configuration reads/writes are separated
			// from ordinary stack status reads so environment files stay private.
			stackHandler.RegisterRoutes(r, mw.RequirePermission, middleware.RequireFeature)

			// Agent Management (Multi-Host)
			agentHandler.RegisterRoutes(r, mw.RequirePermission, middleware.RequireFeature)

			// Namespaces / workloads view (community: all tiers)
			scopesHandler.RegisterRoutes(r, mw.RequirePermission, middleware.RequireFeature)

			// Docker Swarm services (Pro+): cluster view, scale, restart, rollback, logs.
			api.NewSwarmHandler(agentHandler).RegisterRoutes(r, mw.RequirePermission, middleware.RequireFeature)

			// Replica groups (Pro+): N copies of one container on chosen hosts.
			replicaGroupHandler.RegisterRoutes(r, mw.RequirePermission, middleware.RequireFeature)

			// Activity Log (Full-System Events, OOM Kills, User Audit) — Enterprise feature
			// The trail records logins (with IPs), API-key lifecycle and config
			// changes, so it is an admin-only view: the license feature flag
			// alone must not expose it to viewer/operator or API-key holders.
			r.Route("/activities", func(r chi.Router) {
				r.Use(middleware.RequireFeature("audit_logs"))
				r.Use(mw.RequirePermission("activities", "read"))
				r.Get("/", activityHandler.ListActivities)
				r.Get("/stats", activityHandler.GetStats)
			})

			// Alert Management (Standard)
			r.Group(func(r chi.Router) {
				alertHandler := api.NewAlertHandler(db)
				alertHandler.RegisterRoutes(r, mw.RequirePermission)

				// Read-only view of verified com0 delivery callbacks, so the UI
				// can show what happened after a message was queued.
				r.Get("/com0/deliveries", com0Webhook.HandleListDeliveries)
			})

			// Scanner & Trivy Lifecycle Management (trivy entitlement; included
			// in every plan today, gated so a plan can withdraw it).
			r.Group(func(r chi.Router) {
				scannerHandler := api.NewScannerHandler()
				scannerHandler.RegisterRoutes(r, mw.RequirePermission, middleware.RequireFeature)
			})
		})
	})

	// Health Check endpoint (public).
	// security: detail level is gated — anonymous callers get only
	// alive/not-alive; the per-subsystem statuses (which historically echoed
	// raw driver/DSN error strings) require authentication. Docker compose
	// healthchecks on localhost still get the full view.
	r.Get("/api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		status := "healthy"
		checks := map[string]string{}

		// Check database connectivity
		detail := healthDetailAllowed(r)
		sqlDB, err := db.DB()
		if err != nil {
			status = "unhealthy"
			if detail {
				checks["database"] = "error: " + err.Error()
			}
		} else if err := sqlDB.Ping(); err != nil {
			status = "unhealthy"
			if detail {
				checks["database"] = "error: " + err.Error()
			}
		} else {
			checks["database"] = "ok"
		}

		// Check Docker daemon connectivity
		dockerClient := service.GetDockerClient()
		if dockerClient == nil {
			if status == "healthy" {
				status = "degraded"
			}
			if detail {
				checks["docker"] = "error: client not initialized"
			}
		} else if _, err := dockerClient.Ping(r.Context()); err != nil {
			if status == "healthy" {
				status = "degraded"
			}
			if detail {
				checks["docker"] = "error (degraded)"
			}
		} else {
			checks["docker"] = "ok"
		}

		httpStatus := http.StatusOK
		if status == "unhealthy" {
			httpStatus = http.StatusServiceUnavailable
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(httpStatus)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status": status,
			"checks": checks,
		})
	})

	// Version endpoint (public).
	// An operator running an air-gapped fleet needs to confirm what is actually
	// deployed without authenticating first, and a supply-chain audit needs to
	// match a running container against a release tag. Deliberately exposes
	// only the build version: no host details, no paths, no runtime versions.
	r.Get("/api/v1/version", handleVersion)

	// Prometheus metrics endpoint.
	// security: metrics expose request rates, agent/container counts and
	// other infra shape, so they are no longer anonymous. Loopback callers
	// (a co-located Prometheus scraper, the compose monitoring stack) are
	// still allowed without credentials; everything else needs the master
	// key or an admin JWT/API key via X-Master-Key style checks below.
	if allowMetricsAny := config.AppConfig.MetricsPublic; allowMetricsAny {
		log.Printf("Warning: METRICS_PUBLIC=true — /metrics is served without authentication")
		r.Handle("/metrics", observability.MetricsHandler())
	} else {
		r.Handle("/metrics", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
				if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
					observability.MetricsHandler().ServeHTTP(w, r)
					return
				}
			}
			masterKey := r.Header.Get("X-Master-Key")
			if subtle.ConstantTimeCompare([]byte(masterKey), []byte(config.AppConfig.MasterAPIKey)) == 1 {
				observability.MetricsHandler().ServeHTTP(w, r)
				return
			}
			http.Error(w, "metrics require loopback or X-Master-Key", http.StatusForbidden)
		}))
	}

	// Serve static frontend files if STATIC_DIR is set
	if config.AppConfig.StaticDir != "" {
		staticDir := config.AppConfig.StaticDir
		log.Printf("Serving static files from: %s", staticDir)

		// Serve static assets
		fileServer := http.FileServer(http.Dir(staticDir))

		r.Get("/*", func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path

			// Check if file exists
			fullPath := filepath.Join(staticDir, path)
			if fi, err := os.Stat(fullPath); err == nil && !fi.IsDir() {
				// Static assets (JS/CSS/images) in /assets/ have content hashes, cache aggressively
				if strings.HasPrefix(path, "/assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				fileServer.ServeHTTP(w, r)
				return
			}

			// Static assets (JS/CSS/images) that don't exist should 404, not serve index.html
			if strings.HasPrefix(path, "/assets/") {
				http.NotFound(w, r)
				return
			}

			// For SPA routing: all other non-API paths serve index.html with no-cache headers
			// to ensure browsers immediately pick up new asset hashes on subsequent visits/reloads
			if !strings.HasPrefix(path, "/api") {
				w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
				w.Header().Set("Pragma", "no-cache")
				w.Header().Set("Expires", "0")
				http.ServeFile(w, r, filepath.Join(staticDir, "index.html"))
				return
			}

			// API route not found
			http.NotFound(w, r)
		})
	}

	// Graceful shutdown context
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Start License Service (background validation loop)
	go licenseService.Start(ctx)
	go runHistoryMaintenance(ctx, historyStore)

	// Start Alert Evaluator (background, respects shutdown)
	alertEvaluator := alerts.NewEvaluator(db, agentHandler)
	go alertEvaluator.Run(ctx)

	// Pull runtime events from scrape and hybrid agents (stops with ctx).
	go agentHandler.RunEventPoller(ctx)

	// Runtime event writer, live stream and retention (stop with ctx).
	go runtimeEvents.Run(ctx)
	go eventStream.Run(ctx)
	go events.RunRetention(ctx, db, eventRetention, time.Hour)

	// Replica group controller (stops with ctx and releases its lease).
	go replicaController.Run(ctx)

	// Auto-detect local host
	go service.DetectAndRegisterLocalAgent(db, agentHandler)

	// MCP over HTTP is opt-in (MCP_ENABLED). Without it /mcp is not routed.
	if config.AppConfig.MCPEnabled {
		if err := mountMCP(r, db); err != nil {
			log.Fatal(err)
		}
	}

	// Start Server with timeouts
	srv := newHTTPServer(config.AppConfig.Port, r)

	go func() {
		log.Printf("Server running on port %s", config.AppConfig.Port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal("Server error:", err)
		}
	}()

	<-ctx.Done()
	log.Println("Shutting down gracefully...")
	// One bounded budget for the whole shutdown, split between stopping the
	// listener and draining the agent write queue.
	//
	// It must stay inside the runtime's stop grace. Reusing a single context
	// for both phases is wrong, because srv.Shutdown routinely consumes nearly
	// all of it waiting for long-lived WebSocket connections to close, which
	// would hand the drain an already-expired context and drop every queued
	// report anyway; but two independent phases are wrong too, because their
	// sum is what the container runtime's SIGKILL is timed against.
	stopCtx, cancel := context.WithTimeout(context.Background(), shutdownBudget)
	defer cancel()

	listenCtx, listenCancel := context.WithTimeout(stopCtx, shutdownBudget-shutdownDrainBudget)
	shutdownErr := srv.Shutdown(listenCtx)
	listenCancel()
	if shutdownErr != nil {
		log.Printf("Shutdown error: %v", shutdownErr)
	}
	// Stop background pollers before draining writes so no new work races the exit.
	service.StopStatsCollector()

	// The listener got (shutdownBudget - shutdownDrainBudget), so stopCtx
	// always has the full reserve left. Keeping the two phases additive rather
	// than nesting the drain inside the parent deadline means the drain never
	// waits on an already-expired context, while the sum of both phases is
	// still exactly shutdownBudget.
	drainCtx, drainCancel := context.WithTimeout(context.Background(), shutdownDrainBudget)
	defer drainCancel()
	if err := historyStore.Close(); err != nil {
		log.Printf("Metrics store close error: %v", err)
	}
	if err := agentHandler.Close(drainCtx); err != nil {
		log.Printf("Agent write queue drain incomplete: %v", err)
	}
	log.Println("Server stopped")
}

// healthDetailAllowed reports whether the caller may see per-subsystem health
// details. Loopback callers (container healthchecks, local uptime probes) and
// master-key holders qualify; anonymous remote callers get status only.
func healthDetailAllowed(r *http.Request) bool {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return true
		}
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Master-Key")), []byte(config.AppConfig.MasterAPIKey)) == 1 {
		return true
	}
	return false
}

// historyRetention reads METRICS_RETENTION_* into a tsdb.Retention.
func historyRetention() (tsdb.Retention, error) {
	raw, err := config.ParseRetention(config.AppConfig.MetricsRetentionRaw)
	if err != nil {
		return tsdb.Retention{}, fmt.Errorf("METRICS_RETENTION_RAW: %w", err)
	}
	fiveMin, err := config.ParseRetention(config.AppConfig.MetricsRetention5m)
	if err != nil {
		return tsdb.Retention{}, fmt.Errorf("METRICS_RETENTION_5M: %w", err)
	}
	hourly, err := config.ParseRetention(config.AppConfig.MetricsRetention1h)
	if err != nil {
		return tsdb.Retention{}, fmt.Errorf("METRICS_RETENTION_1H: %w", err)
	}
	return tsdb.Retention{Raw: raw, FiveMinute: fiveMin, Hourly: hourly}, nil
}

// runHistoryMaintenance computes rollups and enforces retention every five
// minutes until ctx is cancelled. Several replicas may run it; the store's
// lock makes only one do the work at a time.
func runHistoryMaintenance(ctx context.Context, store tsdb.Store) {
	run := func() {
		runCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
		if err := store.RunMaintenance(runCtx); err != nil {
			log.Printf("History maintenance: %v", err)
		}
	}
	// Run once at boot so ranges served from rollups (24h and longer) are not
	// empty for the first five minutes after a restart.
	run()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}
