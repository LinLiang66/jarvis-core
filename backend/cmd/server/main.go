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

	"github.com/joho/godotenv"

	"jarvis-core/backend/internal/config"
	"jarvis-core/backend/internal/database"
	"jarvis-core/backend/internal/pkg/logx"
	"jarvis-core/backend/internal/router"
)

func main() {
	_ = godotenv.Load()
	cfg := config.Load()
	logx.Init(cfg.LogLevel)

	appCtx, appCancel := context.WithCancel(context.Background())
	defer appCancel()

	app, err := database.Open(appCtx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	engine, flushOpenPlatform := router.Setup(appCtx, cfg, app)

	srv := &http.Server{
		Addr:    cfg.Addr,
		Handler: engine,
	}

	go func() {
		log.Printf("Go backend listening on %s (db=%s)", cfg.Addr, app.Driver)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-sigCtx.Done()
	log.Println("shutdown signal received, draining...")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown: %v", err)
	}

	// 停接流量后再取消后台任务，避免强杀丢缓冲；随后 Flush 兜底。
	appCancel()
	flushOpenPlatform()
	log.Println("shutdown complete")
}
