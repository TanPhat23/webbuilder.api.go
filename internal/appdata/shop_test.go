package appdata

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

// The shop template of the editor (shopTemplate in webbuilderv2, currency VND), saved as JSON in
// testdata/shop-template.json. This runs it against the real server and walks through a shop:
// browsing, ordering, staff work, and what must stay impossible. Regenerate the fixture when the
// editor's template changes: the point is that the server accepts what the editor sends.
func TestShopTemplateFromTheEditorWorksAsAShop(t *testing.T) {
	raw, err := os.ReadFile("testdata/shop-template.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	svc, project := newService(t)
	plan, err := svc.Plan(ctx, project, schema)
	if err != nil || plan.Highest != ClassSafe {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if _, err := svc.Apply(ctx, project, schema, ApplyOptions{}); err != nil {
		t.Fatalf("the server rejected the editor's template: %v", err)
	}
	admin := Session{UserID: "ada", Roles: []string{"admin"}}
	alice, bob, visitor := Session{UserID: "alice"}, Session{UserID: "bob"}, Session{}

	cat, err := svc.Insert(ctx, project, admin, "categories", map[string]any{"name": "Shoes", "slug": "shoes"})
	if err != nil {
		t.Fatal(err)
	}
	prod, err := svc.Insert(ctx, project, admin, "products", map[string]any{"name": "Runner", "slug": "runner", "price": 1500000, "category": cat["id"], "stock": 3})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Insert(ctx, project, alice, "products", map[string]any{"name": "x", "slug": "x"}); !errors.Is(err, ErrNotPermitted) {
		t.Errorf("a customer must not add products: %v", err)
	}
	res, err := svc.Query(ctx, project, visitor, Query{Table: "products", Expand: []string{"category"}, CountTotal: true})
	if err != nil || len(res.Rows) != 1 || res.Total == nil || *res.Total != 1 {
		t.Fatalf("a visitor browses the catalogue: %+v %v", res, err)
	}
	// A signed-in customer places an order and a line.
	order, err := svc.Insert(ctx, project, alice, "orders", map[string]any{"customer_name": "Alice", "email": "a@example.com", "shipping_address": "1 Main St", "total": 1500000})
	if err != nil || order["status"] != "pending" {
		t.Fatalf("order: %v %v", order, err)
	}
	if _, err := svc.Insert(ctx, project, alice, "order_items", map[string]any{"order_id": order["id"], "product_id": prod["id"], "product_name": "Runner", "unit_price": 1500000, "quantity": 1}); err != nil {
		t.Fatalf("order line: %v", err)
	}
	if _, err := svc.Insert(ctx, project, visitor, "orders", map[string]any{"customer_name": "G", "email": "g@example.com", "shipping_address": "x"}); !errors.Is(err, ErrNotPermitted) {
		t.Errorf("an anonymous visitor must not order: %v", err)
	}
	bobs, _ := svc.Query(ctx, project, bob, Query{Table: "orders"})
	mine, _ := svc.Query(ctx, project, alice, Query{Table: "orders"})
	staff, _ := svc.Query(ctx, project, admin, Query{Table: "orders"})
	if len(bobs.Rows) != 0 || len(mine.Rows) != 1 || len(staff.Rows) != 1 {
		t.Errorf("order visibility: bob=%d alice=%d staff=%d", len(bobs.Rows), len(mine.Rows), len(staff.Rows))
	}
	if _, err := svc.Update(ctx, project, alice, "orders", order["id"].(string), map[string]any{"status": "paid"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a customer must not mark their own order paid: %v", err)
	}
	if got, err := svc.Update(ctx, project, admin, "orders", order["id"].(string), map[string]any{"status": "shipped"}); err != nil || got["status"] != "shipped" {
		t.Errorf("staff update status: %v %v", got, err)
	}
	if err := svc.Delete(ctx, project, admin, "orders", order["id"].(string)); !errors.Is(err, ErrNotFound) {
		t.Errorf("orders are never deleted: %v", err)
	}
	// Deleting a product keeps past order lines.
	if err := svc.Delete(ctx, project, Session{UserID: "bld", IsBuilder: true}, "products", prod["id"].(string)); err != nil {
		t.Fatal(err)
	}
	items, _ := svc.Query(ctx, project, alice, Query{Table: "order_items"})
	if len(items.Rows) != 1 || items.Rows[0]["product_id"] != nil || items.Rows[0]["product_name"] != "Runner" {
		t.Errorf("history must survive a deleted product: %v", items.Rows)
	}
}
