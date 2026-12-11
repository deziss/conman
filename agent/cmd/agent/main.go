package main

import (
	"conman-agent/internal/logdriver"
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"conman-agent/internal/agent"
)

func main() {
	// containerd starts this binary as a log driver (binary:// URI). That mode
	// must not load server config or start the agent.
	if len(os.Args) > 1 && os.Args[1] == logdriver.Subcommand {
		os.Exit(logdriver.Main(os.Args[2:]))
	}
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	log.Println("🚀 Starting Conman Agent...")

	// Load configuration from environment
	cfg, err := agent.LoadConfig()
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	log.Printf("Agent ID: %s", cfg.AgentID)
	log.Printf("Agent Name: %s", cfg.AgentName)
	log.Printf("Server URL: %s", cfg.ServerURL)
	log.Printf("Mode: %s", cfg.Mode)

	// Create agent instance
	a, err := agent.New(cfg)
	if err != nil {
		log.Fatalf("Failed to create agent: %v", err)
	}

	// Setup graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	// Start agent
	go func() {
		if err := a.Run(ctx); err != nil {
			log.Printf("Agent error: %v", err)
			cancel()
		}
	}()

	log.Println("✅ Agent started successfully")

	// Wait for shutdown signal
	<-sigCh
	log.Println("🛑 Shutting down agent...")

	// Cancel the run context first so collector/event/push goroutines stop
	// before we close the runtime, avoiding RPCs against a closed client.
	cancel()

	// Give agent time to cleanup
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	if err := a.Shutdown(shutdownCtx); err != nil {
		log.Printf("Error during shutdown: %v", err)
	}

	log.Println("👋 Agent stopped")
}
