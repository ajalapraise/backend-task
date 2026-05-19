// Source Asia backend assignment — single HTTP service serving both
// Part 1 (rate-limited request API) and Part 2 (product catalog) on one port.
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

	"github.com/source-asia/backend-assignment/internal/httpapi"
	"github.com/source-asia/backend-assignment/internal/products"
	"github.com/source-asia/backend-assignment/internal/ratelimit"
)

func main() {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}

	limiter := ratelimit.New(5, time.Minute)
	store := products.NewStore()

	mux := http.NewServeMux()
	httpapi.Register(mux, limiter, store)

	srv := &http.Server{
		Addr:              addr,
		Handler:           httpapi.LoggingMiddleware(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Graceful shutdown on SIGINT / SIGTERM.
	done := make(chan struct{})
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		log.Println("shutdown requested")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Printf("graceful shutdown failed: %v", err)
		}
		close(done)
	}()

	log.Printf("listening on %s", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server error: %v", err)
	}
	<-done
	log.Println("bye")
}
