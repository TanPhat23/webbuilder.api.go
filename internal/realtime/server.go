// Package realtime serves the collaborative editing WebSocket (`/ws/:project`)
// from inside the API process, so one server handles both REST and realtime.
package realtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/gofiber/fiber/v3"
	goredis "github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"my-go-app/internal/auth"
	"my-go-app/internal/realtime/config"
	"my-go-app/internal/realtime/delivery/http/middleware"
	"my-go-app/internal/realtime/delivery/ws/handlers"
	"my-go-app/internal/realtime/pkg/database"
	"my-go-app/internal/realtime/pkg/redis"
	"my-go-app/internal/realtime/repository"
	"my-go-app/internal/realtime/usecase"
	ulogger "my-go-app/internal/realtime/utils/logger"
)

func validateRuntimeConfig(cfg *config.Config) error {
	if cfg == nil || !cfg.DevMode {
		return nil
	}
	if auth.IsProdEnv() {
		return errors.New("DEV_MODE=true is forbidden in production/staging")
	}
	return nil
}

type mountOptions struct {
	userFetcher middleware.WSUserFetcher
}

// MountOption customizes realtime.Mount.
type MountOption func(*mountOptions)

// WithUserFetcher configures the DB-backed user lookup for /ws ticket profiles.
func WithUserFetcher(fetcher middleware.WSUserFetcher) MountOption {
	return func(o *mountOptions) {
		o.userFetcher = fetcher
	}
}

// Mount connects the realtime engine's own PostgreSQL and Redis clients, starts
// its persistence worker and registers the /ws routes on app. It returns a
// shared Redis client and a function that stops the worker, flushes pending
// pages and closes its clients.
//
// The realtime engine keeps its own *gorm.DB: it shares tables with the API but
// maps columns with a different naming strategy, so the two must not share one.
func Mount(ctx context.Context, app *fiber.App, opts ...MountOption) (*goredis.Client, func(), error) {
	var mOpts mountOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&mOpts)
		}
	}
	lg := ulogger.Default()

	cfg, err := config.Load()
	if err != nil {
		return nil, nil, fmt.Errorf("realtime config: %w", err)
	}
	if err := validateRuntimeConfig(cfg); err != nil {
		return nil, nil, fmt.Errorf("realtime config: %w", err)
	}

	db, err := database.NewPostgresConnection(database.Config{
		URL:      cfg.Database.URL,
		Host:     cfg.Database.Host,
		Port:     cfg.Database.Port,
		User:     cfg.Database.User,
		Password: cfg.Database.Password,
		DBName:   cfg.Database.Name,
		SSLMode:  cfg.Database.SSLMode,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("realtime database: %w", err)
	}

	rdb, err := redis.NewRedisClient(redis.Config{
		URL:      cfg.Redis.URL,
		Host:     cfg.Redis.Host,
		Port:     cfg.Redis.Port,
		Password: cfg.Redis.Password,
		DB:       cfg.Redis.DB,
	})
	if err != nil {
		closeDB(db)
		return nil, nil, fmt.Errorf("realtime redis: %w", err)
	}

	repos := repository.New(db, rdb)
	useCases := usecase.New(repos, lg)

	workerCtx, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		useCases.Persist.Start(workerCtx)
	}()

	wsHandler := handlers.NewHandler(useCases, rdb, lg)
	// Dev mode skips JWT checks (every client is DEV_USER_ID), so project access
	// is skipped too, unless REALTIME_ENFORCE_ACCESS=true.
	if !cfg.DevMode || os.Getenv("REALTIME_ENFORCE_ACCESS") == "true" {
		wsHandler.SetAccessChecker(useCases.Logic)
	}
	wsHandler.SetPageChecker(repos.ElementRepo)
	wsHandler.SetAllowedOrigins(cfg.AllowedOrigins)
	app.Use("/ws", middleware.AuthWithRedis(cfg, rdb, mOpts.userFetcher))
	wsHandler.RegisterRoutes(app)

	return rdb, func() {
		stopWorker()
		<-workerDone
		flushCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := useCases.Persist.Flush(flushCtx); err != nil {
			lg.Errorf("realtime: final flush failed: %v", err)
		}
		closeRedis(rdb)
		closeDB(db)
	}, nil
}

func closeRedis(rdb *goredis.Client) { _ = rdb.Close() }

func closeDB(db *gorm.DB) {
	if sqlDB, err := db.DB(); err == nil {
		_ = sqlDB.Close()
	}
}
