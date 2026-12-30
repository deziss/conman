package main

import (
	"fmt"
	"log"
	"net"
	"net/http"

	"conman-backend/internal/buildinfo"
	"conman-backend/internal/config"
	"conman-backend/internal/mcp"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

// mountMCP registers POST /mcp on the root router. It is called only when
// MCP_ENABLED is set. Tool calls go back through the same router over a
// loopback listener, so every REST check applies to them. The listener binds
// 127.0.0.1 on a random port and is used by this process only. It must be
// called after all routes are registered and before the main server starts.
func mountMCP(r chi.Router, db *gorm.DB) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("mcp: loopback listener: %w", err)
	}
	h := mcp.New(mcp.Options{
		DB:          db,
		Base:        "http://" + ln.Addr().String(),
		AllowWrites: config.AppConfig.MCPAllowWrites,
		Version:     buildinfo.Version,
	})
	r.Handle("/mcp", h)
	go func() {
		if err := http.Serve(ln, r); err != nil {
			log.Printf("mcp: loopback listener stopped: %v", err)
		}
	}()
	log.Printf("MCP endpoint enabled at /mcp (writes: %t)", config.AppConfig.MCPAllowWrites)
	return nil
}
