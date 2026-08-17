package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"freightcoord/internal/service"
	"freightcoord/internal/store"
	httphandler "freightcoord/internal/transport/http"
	"freightcoord/internal/worker"
)

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	Addr         string
	DataPath     string
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

func loadConfig() Config {
	addr := os.Getenv("FREIGHT_ADDR")
	if addr == "" {
		addr = ":52958"
	}
	dataPath := os.Getenv("FREIGHT_DATA_PATH")
	if dataPath == "" {
		dataPath = "/tmp/freightcoord-state.json"
	}
	return Config{
		Addr:         addr,
		DataPath:     dataPath,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
	}
}

func main() {
	cfg := loadConfig()

	st, err := store.New(cfg.DataPath)
	if err != nil {
		log.Fatalf("failed to init store: %v", err)
	}

	coord := service.New(st, nil)
	handler := httphandler.New(coord)

	wkr := worker.New(coord, worker.DefaultOptions())
	wkr.Start()
	defer wkr.Stop()

	server := &http.Server{
		Addr:         cfg.Addr,
		Handler:      httphandler.Logging(httphandler.Recovery(handler)),
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("freightcoord listening on %s (data=%s)", cfg.Addr, cfg.DataPath)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutdown signal received, draining...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("graceful shutdown failed: %v", err)
	}
	log.Println("server stopped")
}
