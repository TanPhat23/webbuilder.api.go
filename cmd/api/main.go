package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"my-go-app/internal/app"
	"my-go-app/internal/auth"
	"my-go-app/internal/database"
	"my-go-app/internal/modules/appdata"
	"my-go-app/internal/modules/users"
	"my-go-app/internal/modules/webhooks"
	"my-go-app/internal/platform/email"
	"my-go-app/internal/platform/security"
	"my-go-app/internal/platform/storage"
	"my-go-app/internal/realtime"
	"my-go-app/internal/realtime/domain/entity"
	"my-go-app/pkg/configs"
	"my-go-app/pkg/middleware"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/compress"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/helmet"
	"github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"github.com/joho/godotenv"
	"gorm.io/gorm"
)

func main() {
	// Load environment variables from .env file
	err := godotenv.Load(".env")
	if err != nil {
		log.Println("Warning: Could not load .env file, using system environment variables")
	}
	if err := middleware.ValidateAuthEnv(); err != nil {
		log.Fatal(err)
	}
	if _, err := configs.AllowedOrigins(); err != nil {
		log.Fatal(err)
	}
	if err := webhooks.ValidateWebhookEnv(); err != nil {
		log.Fatal(err)
	}

	authCfg, err := auth.LoadConfigFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	var tokenVerifier auth.TokenVerifier
	if authCfg.Issuer != "" {
		v, vErr := auth.NewZitadelVerifier(authCfg)
		if vErr != nil {
			log.Fatal("Invalid Zitadel auth configuration:", vErr)
		}
		tokenVerifier = v
	}

	// Initialize database connection
	db, err := database.Connect()
	if err != nil {
		log.Fatal("Failed to initialize database connection pool:", err)
	}
	if err := database.MigrateUp(context.Background()); err != nil {
		log.Fatal("Failed to apply database migrations:", err)
	}

	// Initialize Email service
	emailService := email.NewEmailService()

	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:3000" // Default for development
	}

	// Initialize object storage (Railway Bucket / MinIO S3)
	var objectStorage storage.ObjectStorage
	if storageSvc, storageErr := storage.NewS3StorageService(); storageErr != nil {
		log.Println("Warning: Object storage service not initialized:", storageErr)
		log.Println("Image upload functionality will not be available")
	} else {
		objectStorage = storageSvc
	}

	configs.InitLogging()

	fiberApp := fiber.New(configs.Fiber())
	fiberApp.Use(recover.New())
	fiberApp.Use(requestid.New())
	fiberApp.Use(middleware.ServerTiming())
	fiberApp.Use(helmet.New())
	fiberApp.Use(cors.New(configs.CORS()))
	fiberApp.Use(newAPIRateLimiter())
	fiberApp.Use(logger.New(configs.Logger()))
	fiberApp.Use(compress.New(compress.Config{
		Level: compress.LevelBestSpeed, // Fast compression for better performance
	}))

	fiberApp.Get("/health", func(c fiber.Ctx) error { return c.SendString("OK") })

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Collaborative editing (/ws/:project) runs in this same process. If it
	// cannot start (e.g. Redis is down) the REST API still comes up.
	userRepo := users.NewRepository(db)
	wsUserFetcher := func(fetchCtx context.Context, userID string) (*entity.User, error) {
		u, uErr := userRepo.GetByID(fetchCtx, userID)
		if uErr != nil {
			return nil, uErr
		}
		return &entity.User{
			ID:        u.Id,
			Email:     u.Email,
			FirstName: u.FirstName,
			LastName:  u.LastName,
			ImageUrl:  u.ImageUrl,
			CreatedAt: u.CreatedAt,
			UpdatedAt: u.UpdatedAt,
		}, nil
	}
	redisClient, shutdownRealtime, err := realtime.Mount(ctx, fiberApp, realtime.WithUserFetcher(wsUserFetcher))
	if err != nil {
		log.Println("ERROR: realtime WebSocket disabled:", err)
	} else {
		defer shutdownRealtime()
	}

	var appDataSvc *appdata.Service
	var adminDB *gorm.DB
	if adminURL := os.Getenv("APP_DATABASE_URL"); adminURL != "" {
		svc, err := appdata.Open(context.Background(), appdata.ServiceConfig{
			AdminURL:  adminURL,
			PooledURL: os.Getenv("APP_DATABASE_POOLED_URL"),
			LoginRole: os.Getenv("APP_DATABASE_LOGIN_ROLE"),
		})
		if err != nil {
			log.Println("Warning: app database unavailable, app data routes will answer 503:", err)
		} else {
			appDataSvc = svc
			adminDB = svc.Migrator.DB
		}
	}

	var sealer security.Sealer
	if box, boxErr := security.NewSecretBoxFromEnv(); boxErr == nil {
		sealer = box
	} else {
		log.Println("Warning: integration encryption disabled:", boxErr)
	}

	var userInfoFetcher auth.UserInfoFetcher
	if authCfg.UserInfoURL != "" {
		userInfoFetcher = auth.NewUserInfoClient(authCfg.UserInfoURL, redisClient, nil)
	}

	composed := app.New(app.Deps{
		DB:                db,
		AdminDB:           adminDB,
		AppData:           appDataSvc,
		Redis:             redisClient,
		Storage:           objectStorage,
		Email:             emailService,
		Sealer:            sealer,
		InvitationBaseURL: baseURL,
		Verifier:          tokenVerifier,
		UserInfo:          userInfoFetcher,
	})
	defer composed.Close()

	composed.Start(ctx)
	composed.RegisterRoutes(fiberApp)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	go func() {
		<-ctx.Done()
		_ = fiberApp.ShutdownWithContext(context.Background())
	}()
	if err := fiberApp.Listen(":"+port, fiber.ListenConfig{
		EnablePrefork:   false,
		ListenerNetwork: fiber.NetworkTCP,
	}); err != nil {
		log.Fatal("Server failed:", err)
	}
}
