package commerce

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"my-go-app/internal/modules/appdata"
	"my-go-app/internal/platform/events"
)

// RegisterSettlement subscribes commerce order settlement to events.PaymentSucceeded.
func RegisterSettlement(bus *events.Bus, runner appdata.Runner) func() {
	if bus == nil || runner == nil {
		return func() {}
	}
	return events.Subscribe(bus, func(ctx context.Context, ev events.PaymentSucceeded) error {
		return SettlePaidOrder(ctx, runner, ev.ProjectID, ev.OrderID)
	})
}

// SettlePaidOrder marks a pending order as paid inside the app's isolated Postgres schema.
func SettlePaidOrder(ctx context.Context, runner appdata.Runner, projectID, orderID string) error {
	if runner == nil {
		return errors.New("commerce: appdata runner is not configured")
	}
	schemaName := appdata.SchemaName(projectID)
	return runner.WithAppTx(ctx, projectID, appdata.Session{IsBuilder: true}, func(tx *gorm.DB) error {
		updateSQL := fmt.Sprintf(
			`UPDATE %s SET "status" = 'paid', "updated_at" = now() WHERE "id" = ? AND "status" = 'pending'`,
			appdata.Qualified(schemaName, "orders"),
		)
		return tx.Exec(updateSQL, orderID).Error
	})
}
