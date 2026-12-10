package appdata

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func newService(t *testing.T) (*Service, string) {
	t.Helper()
	admin, pooled := os.Getenv("APPDATA_TEST_DATABASE_URL"), os.Getenv("APPDATA_TEST_POOLED_URL")
	if admin == "" || pooled == "" {
		t.Skip("set APPDATA_TEST_DATABASE_URL and APPDATA_TEST_POOLED_URL (see compose.test.yml)")
	}
	svc, err := Open(context.Background(), ServiceConfig{AdminURL: admin, PooledURL: pooled, LoginRole: loginRole})
	if err != nil {
		t.Fatal(err)
	}
	project := fmt.Sprintf("svc-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		name := SchemaName(project)
		svc.Migrator.DB.Exec(fmt.Sprintf(`DROP SCHEMA IF EXISTS "%s" CASCADE`, name))
		svc.Migrator.DB.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS "%s"`, name))
		svc.Migrator.DB.Exec(`DELETE FROM appmeta.apps WHERE project_id = ?`, project)
		svc.Migrator.DB.Exec(`DELETE FROM appmeta.migrations WHERE project_id = ?`, project)
	})
	return svc, project
}

func TestServiceEndToEnd(t *testing.T) {
	ctx := context.Background()
	svc, project := newService(t)
	st, err := svc.Stored(ctx, project)
	if err != nil || st.Version != 0 || len(st.Schema.Tables) != 0 {
		t.Fatalf("a new app has an empty schema: %+v %v", st, err)
	}
	// The editor's flow: plan, then apply with the version it loaded.
	want := storeSchema()
	plan, err := svc.Plan(ctx, project, want)
	if err != nil || plan.Highest != ClassSafe || len(plan.Steps) == 0 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if _, err := svc.Apply(ctx, project, want, ApplyOptions{ExpectedVersion: 0}); err != nil {
		t.Fatal(err)
	}
	if st, _ = svc.Stored(ctx, project); st.Version != 1 || len(st.Schema.Tables) != 4 {
		t.Fatalf("after apply: %+v", st)
	}

	// The builder writes through the app role like anyone else, but passes every policy.
	b := Session{UserID: "bld", IsBuilder: true}
	row, err := svc.Insert(ctx, project, b, "products", map[string]any{"title": "Shoe", "price": 100})
	if err != nil || row["title"] != "Shoe" || row["owner_id"] != "bld" {
		t.Fatalf("builder insert: %v %v", row, err)
	}
	id := fmt.Sprint(row["id"])
	if res, err := svc.Query(ctx, project, Session{}, Query{Table: "products"}); err != nil || len(res.Rows) != 1 {
		t.Fatalf("a visitor reads the public catalogue: %v %v", res, err)
	}

	// Errors a client may see, and the ones it may not.
	if _, err := svc.Insert(ctx, project, Session{UserID: "alice"}, "products", map[string]any{"title": "x"}); !errors.Is(err, ErrNotPermitted) {
		t.Errorf("non-admin insert: %v", err)
	}
	if _, err := svc.Insert(ctx, project, b, "products", map[string]any{"price": 5}); !errors.Is(err, ErrConstraint) {
		t.Errorf("missing required title: %v", err)
	}
	if _, err := svc.Insert(ctx, project, b, "products", map[string]any{"title": strings.Repeat("x", 81)}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("too long: %v", err)
	}
	if _, err := svc.Insert(ctx, project, b, "products", map[string]any{"title": "x", "category": "00000000-0000-0000-0000-000000000000"}); !errors.Is(err, ErrConstraint) {
		t.Errorf("dangling relation: %v", err)
	} else if strings.Contains(err.Error(), "00000000") {
		t.Errorf("the error echoes the value: %v", err)
	}
	// Updating or deleting what you cannot see looks the same as a row that does not exist.
	if _, err := svc.Update(ctx, project, Session{UserID: "alice"}, "products", id, map[string]any{"title": "mine"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update without rights: %v", err)
	}
	if got, err := svc.Update(ctx, project, b, "products", id, map[string]any{"title": "Boot"}); err != nil || got["title"] != "Boot" {
		t.Errorf("builder update: %v %v", got, err)
	}
	// Deleting is mode none: an admin is refused (and sees "not found"), only a builder may.
	if err := svc.Delete(ctx, project, Session{UserID: "ada", Roles: []string{"admin"}}, "products", id); !errors.Is(err, ErrNotFound) {
		t.Errorf("an admin must not delete when delete is mode none: %v", err)
	}
	if err := svc.Delete(ctx, project, b, "products", id); err != nil {
		t.Errorf("builder delete: %v", err)
	}
	if res, _ := svc.Query(ctx, project, Session{}, Query{Table: "products"}); len(res.Rows) != 0 {
		t.Errorf("the row is still there: %v", res.Rows)
	}
	if _, err := svc.Query(ctx, project, b, Query{Table: "nope"}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("unknown table: %v", err)
	}
}
