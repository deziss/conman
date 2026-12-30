// Package mcp exposes a read-mostly subset of conman's REST API as MCP tools
// over Streamable HTTP (POST /mcp, stateless, JSON answers).
//
// Nothing here re-implements an authorisation rule. A tool call is sent back
// through the application's own router (loopback) with the caller's API key,
// so RequirePermission, RequireFeature, the licence middleware and every
// per-user or per-host restriction of the matching REST route apply unchanged.
// The only checks this package adds are the ones MCP itself needs: which
// credentials are accepted on /mcp, the Origin and size limits, and masking of
// secrets in what comes back.
package mcp

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"conman-backend/internal/models"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// MaxBodyBytes caps one JSON-RPC request.
const MaxBodyBytes = 1 << 20

// Options configures the endpoint.
type Options struct {
	DB *gorm.DB
	// Base is the address of this same router on loopback, used to send tool
	// calls through the REST routes (for example http://127.0.0.1:41235).
	Base        string
	AllowWrites bool
	Version     string
}

// Handler serves /mcp.
type Handler struct {
	db          *gorm.DB
	base        string
	allowWrites bool
	version     string
	calls       *restClient
}

// New builds the handler. It does not listen on anything.
func New(o Options) *Handler {
	return &Handler{
		db:          o.DB,
		base:        strings.TrimRight(o.Base, "/"),
		allowWrites: o.AllowWrites,
		version:     o.Version,
		calls:       newRESTClient(strings.TrimRight(o.Base, "/")),
	}
}

// ServeHTTP authenticates the caller, applies the Origin and size rules, and
// hands the JSON-RPC message to the MCP SDK.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	key, ok := bearerOrAPIKey(r)
	if !ok {
		unauthorized(w)
		return
	}
	if err := h.checkKey(key); err != nil {
		unauthorized(w)
		return
	}
	if !originAllowed(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	h.sdkHandler(key).ServeHTTP(w, r)
}

// sdkHandler builds a stateless SDK handler whose tools carry this caller's key.
// Building it per request keeps the key out of shared state.
func (h *Handler) sdkHandler(key string) http.Handler {
	srv := mcp.NewServer(&mcp.Implementation{Name: "conman", Version: h.version}, nil)
	c := &caller{h: h, key: key}
	c.register(srv)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true,
			// A reverse proxy on the same machine reaches us on loopback with the site's own
			// Host, which the SDK would refuse. The key and originAllowed cover DNS rebinding.
			DisableLocalhostProtection: true})
}

// checkKey accepts an active user API key. It never accepts the master key or
// a JWT: those are not API keys and never reach this lookup.
func (h *Handler) checkKey(key string) error {
	if key == "" || h.db == nil {
		return errors.New("no key")
	}
	// A silent session: gorm's error logger prints the SQL, and the SQL holds the key.
	var k models.APIKey
	db := h.db.Session(&gorm.Session{Logger: logger.Discard})
	if err := db.Where("key = ?", key).First(&k).Error; err != nil {
		return err
	}
	if k.ExpiresAt != 0 && k.ExpiresAt < time.Now().Unix() {
		return errors.New("expired")
	}
	return nil
}

// bearerOrAPIKey reads `Authorization: Bearer <key>` and falls back to the
// X-API-Key header that the REST API uses. The key is never read from the URL.
func bearerOrAPIKey(r *http.Request) (string, bool) {
	if auth := r.Header.Get("Authorization"); auth != "" {
		scheme, tok, found := strings.Cut(auth, " ")
		if !found || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(tok) == "" {
			return "", false
		}
		return strings.TrimSpace(tok), true
	}
	if k := r.Header.Get("X-API-Key"); k != "" {
		return k, true
	}
	return "", false
}

// originAllowed refuses a browser page from another origin (DNS rebinding).
// Requests without an Origin header, which non-browser clients send, pass.
func originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "missing or invalid API key", http.StatusUnauthorized)
}
