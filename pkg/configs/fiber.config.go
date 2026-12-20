package configs

import (
	"errors"
	"my-go-app/pkg/utils"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/gofiber/fiber/v3"
)

type structValidator struct {
	validate *validator.Validate
}

func (v *structValidator) Validate(out any) error {
	return v.validate.Struct(out)
}

func Fiber() fiber.Config {
	return fiber.Config{
		CaseSensitive:   true,
		StrictRouting:   true,
		ServerHeader:    "Fiber",
		AppName:         "Webbuilder v1.0.1",
		ProxyHeader:     "X-Forwarded-For",
		TrustProxy:      true,
		TrustProxyConfig: fiber.TrustProxyConfig{
			Loopback:  true,
			LinkLocal: true,
			Private:   true,
			Proxies:   []string{"100.64.0.0/10"},
		},
		ReadTimeout:     15 * time.Second,
		WriteTimeout:    30 * time.Second,
		IdleTimeout:     60 * time.Second,
		ReadBufferSize:  64 * 1024,
		WriteBufferSize: 16 * 1024,
		BodyLimit:       12 * 1024 * 1024,
		ErrorHandler:    jsonErrorHandler,
		StructValidator: &structValidator{validate: validator.New()},
	}
}

// jsonErrorHandler is the single error-handling entry point for the entire API.
// It guarantees that every error — whether a built-in *fiber.Error, our own
// *utils.ValidationError, or any unexpected error — is returned as JSON so
// clients always receive a consistent error shape.
func jsonErrorHandler(c fiber.Ctx, err error) error {
	// 1. Structured validation errors (422 Unprocessable Entity)
	var valErr *utils.ValidationError
	if errors.As(err, &valErr) {
		utils.LogRequestError(c, fiber.StatusUnprocessableEntity, "Validation failed", err)
		return c.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{
			"error":     "Validation failed",
			"fields":    valErr.Fields,
			"requestId": utils.RequestID(c),
		})
	}

	// 2. Explicit fiber errors (e.g. fiber.NewError(404, "not found"))
	var fiberErr *fiber.Error
	if errors.As(err, &fiberErr) {
		utils.LogRequestError(c, fiberErr.Code, fiberErr.Message, err)
		return c.Status(fiberErr.Code).JSON(fiber.Map{
			"error":     fiberErr.Message,
			"message":   fiberErr.Message,
			"requestId": utils.RequestID(c),
		})
	}

	// 3. Fallback — unexpected / unhandled errors
	utils.LogRequestError(c, fiber.StatusInternalServerError, "Internal server error", err)
	return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
		"error":     "Internal server error",
		"requestId": utils.RequestID(c),
	})
}
