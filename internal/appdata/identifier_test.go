package appdata

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateName(t *testing.T) {
	good := []string{"orders", "order_items", "a", "sku2", strings.Repeat("a", 41)}
	for _, n := range good {
		if err := ValidateName(n); err != nil {
			t.Errorf("ValidateName(%q) = %v, want nil", n, err)
		}
	}
	bad := []string{
		"", "Orders", "1abc", "_x", "has space", "dash-ed", `quo"te`, "semi;colon", "drop table x",
		"select", "user", "table", "xmin", "ctid", "pg_catalog", "pg_x", strings.Repeat("a", 42),
		"ünï", "a\x00b", "a.b",
	}
	for _, n := range bad {
		if err := ValidateName(n); !errors.Is(err, ErrInvalidName) {
			t.Errorf("ValidateName(%q) = %v, want ErrInvalidName", n, err)
		}
	}
}

func TestQuoteNameRefusesInvalid(t *testing.T) {
	if q, err := QuoteName("orders"); err != nil || q != `"orders"` {
		t.Fatalf("QuoteName(orders) = %q, %v", q, err)
	}
	if _, err := QuoteName(`x"; drop schema public; --`); err == nil {
		t.Fatal("expected an error for an injection attempt")
	}
}

func TestSchemaNameIsStableAndSafe(t *testing.T) {
	ids := []string{"p1", "p2", "", `evil"; drop`, "ünï", strings.Repeat("x", 500)}
	seen := map[string]string{}
	for _, id := range ids {
		n := SchemaName(id)
		if !generatedPattern.MatchString(n) {
			t.Errorf("SchemaName(%q) = %q is not a generated name", id, n)
		}
		if n != SchemaName(id) {
			t.Errorf("SchemaName(%q) is not stable", id)
		}
		if prev, dup := seen[n]; dup {
			t.Errorf("SchemaName collision between %q and %q", prev, id)
		}
		seen[n] = id
	}
}

func TestGeneratedNamesOnlyInStatements(t *testing.T) {
	if _, err := provisionStatements(`app_x"; drop`, "api_login"); err == nil {
		t.Error("provisionStatements accepted a name that was not generated")
	}
	if _, err := provisionStatements(SchemaName("p1"), `api"login`); err == nil {
		t.Error("provisionStatements accepted an unsafe login role")
	}
}
