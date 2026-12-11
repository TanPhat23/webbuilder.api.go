package main

import (
	"context"
	"log"
	"my-go-app/internal/database"
	"my-go-app/internal/modules/appdata"
	"my-go-app/internal/modules/commerce"
	"my-go-app/internal/modules/payments"
	"my-go-app/internal/platform/events"
	"my-go-app/internal/platform/security"
	"my-go-app/internal/realtime"
	"my-go-app/internal/routes"
	"my-go-app/internal/services"
	"my-go-app/pkg/configs"
	"my-go-app/pkg/middleware"
	"os"
	"os/signal"
	"syscall"

	"github.com/clerk/clerk-sdk-go/v2"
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
	if err := services.ValidateWebhookEnv(); err != nil {
		log.Fatal(err)
	}
	//Set Clerk API key from environment variable
	clerk.SetKey(os.Getenv("CLERK_SECRET_KEY"))

	// Initialize database connection
	db, err := database.Connect()
	if err != nil {
		log.Fatal("Failed to initialize database connection pool:", err)
	}
	if err := database.MigrateUp(context.Background()); err != nil {
		log.Fatal("Failed to apply database migrations:", err)
	}

	repos := database.NewRepositories(db)

	// Initialize Email service
	emailService := services.NewEmailService()

	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:3000" // Default for development
	}
	invitationService := services.NewInvitationService(repos.InvitationRepository, repos.CollaboratorRepository, repos.ProjectRepository, repos.UserRepository, emailService, baseURL)

	// Initialize object storage (Railway Bucket / MinIO S3)
	storageService, err := services.NewS3StorageService()
	if err != nil {
		log.Println("Warning: Object storage service not initialized:", err)
		log.Println("Image upload functionality will not be available")
	}

	configs.InitLogging()

	app := fiber.New(configs.Fiber())
	app.Use(recover.New())
	app.Use(requestid.New())
	app.Use(middleware.ServerTiming())
	app.Use(helmet.New())
	app.Use(cors.New(configs.CORS()))
	app.Use(newAPIRateLimiter())
	app.Use(logger.New(configs.Logger()))
	app.Use(compress.New(compress.Config{
		Level: compress.LevelBestSpeed, // Fast compression for better performance
	}))

	app.Get("/health", func(c fiber.Ctx) error { return c.SendString("OK") })

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Collaborative editing (/ws/:project) runs in this same process. If it
	// cannot start (e.g. Redis is down) the REST API still comes up.
	redisClient, shutdownRealtime, err := realtime.Mount(ctx, app)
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
	}
	bus := events.NewBus()

	var appDataService appdata.DataService
	var appRunner appdata.Runner
	if appDataSvc != nil {
		appDataService = appDataSvc
		appRunner = appDataSvc
	}
	appDataMod := appdata.New(appdata.Deps{
		Service:  appDataService,
		Projects: repos.ProjectRepository,
	})
	paymentsMod := payments.New(payments.Deps{
		AdminDB: adminDB,
		Sealer:  sealer,
		Bus:     bus,
	})
	var linkCreator payments.LinkCreator
	if paySvc := paymentsMod.Service(); paySvc != nil {
		if err := paySvc.EnsureTables(context.Background()); err != nil {
			log.Println("Warning: failed to initialize payment metadata tables:", err)
		}
		linkCreator = paySvc
	}
	commerceMod := commerce.New(commerce.Deps{
		AppData:  appRunner,
		Payments: linkCreator,
		Projects: repos.ProjectRepository,
		Bus:      bus,
	})
	defer commerceMod.Close()

	routes.Register(app, repos, storageService, invitationService, redisClient, appDataMod, paymentsMod, commerceMod)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	go func() {
		<-ctx.Done()
		_ = app.ShutdownWithContext(context.Background())
	}()
	if err := app.Listen(":"+port, fiber.ListenConfig{
		EnablePrefork:   false,
		ListenerNetwork: fiber.NetworkTCP,
	}); err != nil {
		log.Fatal("Server failed:", err)
	}
}
