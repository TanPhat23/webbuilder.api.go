package appdata

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// AccessMode says who may perform an operation. The names match the CMS access modes.
type AccessMode string

const (
	AccessNone          AccessMode = "none"          // nobody (except builders)
	AccessPublic        AccessMode = "public"        // anyone, signed in or not
	AccessAuthenticated AccessMode = "authenticated" // any signed-in user
	AccessOwner         AccessMode = "owner"         // the user whose id is in owner_id
	AccessRoles         AccessMode = "roles"         // signed-in users holding one of Roles
	// AccessOwnerOrRoles admits the row's owner and also signed-in users holding one of Roles,
	// such as a customer who sees their own orders and staff who see all of them.
	AccessOwnerOrRoles AccessMode = "owner_or_roles"
)

// AccessRule is the rule for one operation.
type AccessRule struct {
	Mode  AccessMode `json:"mode,omitempty"`
	Roles []string   `json:"roles,omitempty"`
}

// Access holds one rule per operation. The zero value denies everything, so a table is private
// until someone opens it.
type Access struct {
	Read   AccessRule `json:"read"`
	Create AccessRule `json:"create"`
	Update AccessRule `json:"update"`
	Delete AccessRule `json:"delete"`
}

var rolePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,40}$`)

const maxRolesPerRule = 20

func (r AccessRule) mode() AccessMode {
	if r.Mode == "" {
		return AccessNone
	}
	return r.Mode
}

func (r AccessRule) validate(op string) error {
	switch r.mode() {
	case AccessNone, AccessPublic, AccessAuthenticated, AccessOwner:
		if len(r.Roles) != 0 {
			return fmt.Errorf("%s: roles only apply to modes %q and %q", op, AccessRoles, AccessOwnerOrRoles)
		}
	case AccessRoles, AccessOwnerOrRoles:
		if len(r.Roles) == 0 || len(r.Roles) > maxRolesPerRule {
			return fmt.Errorf("%s: mode %q needs between 1 and %d roles", op, r.mode(), maxRolesPerRule)
		}
		seen := map[string]bool{}
		for _, role := range r.Roles {
			if !rolePattern.MatchString(role) {
				return fmt.Errorf("%s: role %q must match %s", op, role, rolePattern)
			}
			if seen[role] {
				return fmt.Errorf("%s: role %q listed twice", op, role)
			}
			seen[role] = true
		}
	default:
		return fmt.Errorf("%s: unknown access mode %q", op, r.Mode)
	}
	return nil
}

func (a Access) validate() error {
	for _, x := range []struct {
		op string
		r  AccessRule
	}{{"read", a.Read}, {"create", a.Create}, {"update", a.Update}, {"delete", a.Delete}} {
		if err := x.r.validate(x.op); err != nil {
			return err
		}
	}
	return nil
}

// normalized makes equal rules compare equal: empty mode becomes none, roles are sorted.
func (a Access) normalized() Access {
	norm := func(r AccessRule) AccessRule {
		r.Mode = r.mode()
		if r.Mode != AccessRoles && r.Mode != AccessOwnerOrRoles {
			r.Roles = nil
		} else {
			r.Roles = append([]string(nil), r.Roles...)
			sort.Strings(r.Roles)
		}
		return r
	}
	return Access{Read: norm(a.Read), Create: norm(a.Create), Update: norm(a.Update), Delete: norm(a.Delete)}
}

func (a Access) equal(b Access) bool {
	x, y := a.normalized(), b.normalized()
	return fmt.Sprintf("%+v", x) == fmt.Sprintf("%+v", y)
}

const (
	// signedIn is true when the session carries a user id.
	signedIn = `coalesce(current_setting('app.user_id', true), '') <> ''`
	// isBuilder is true for the people who build the app. Every policy lets them through.
	isBuilder = `coalesce(current_setting('app.is_builder', true), '') = 'true'`
)

// expr is the predicate that makes a row visible or writable under the rule. It never contains
// user text: roles are validated and quoted.
func (r AccessRule) expr() string {
	switch r.mode() {
	case AccessPublic:
		return "true"
	case AccessAuthenticated:
		return signedIn
	case AccessOwner:
		return `(` + signedIn + ` AND "owner_id" = current_setting('app.user_id', true))`
	case AccessRoles, AccessOwnerOrRoles:
		lits := make([]string, len(r.Roles))
		for i, role := range r.Roles {
			lits[i], _ = quoteLiteral(role) // validated
		}
		hasRole := `string_to_array(coalesce(current_setting('app.roles', true), ''), ',') && ARRAY[` + strings.Join(lits, ", ") + `]::text[]`
		if r.mode() == AccessOwnerOrRoles {
			return `(` + signedIn + ` AND ("owner_id" = current_setting('app.user_id', true) OR ` + hasRole + `))`
		}
		return `(` + signedIn + ` AND ` + hasRole + `)`
	}
	return "false"
}

func policyName(op string, t *Table) string { return "pol_" + op + "_" + shortID(t.ID) }

// policyStatements replaces the table's row-level security policies with ones that implement a.
// All four policies are dropped and recreated, so loosening and tightening both work. An
// operation with mode none still gets a policy, one that admits only builders: without any
// policy, row-level security would also lock out the people who build the app.
func (t *Table) policyStatements(schema string, a Access, appRole string) []string {
	q := qualified(schema, t.Name)
	role := ident(appRole)
	var out []string
	for _, op := range []string{"select", "insert", "update", "delete"} {
		out = append(out, fmt.Sprintf("DROP POLICY IF EXISTS %s ON %s", ident(policyName(op, t)), q))
	}
	n := a.normalized()
	allow := func(r AccessRule) string { return "(" + r.expr() + ") OR " + isBuilder }
	out = append(out,
		fmt.Sprintf("CREATE POLICY %s ON %s FOR SELECT TO %s USING (%s)", ident(policyName("select", t)), q, role, allow(n.Read)),
		fmt.Sprintf("CREATE POLICY %s ON %s FOR INSERT TO %s WITH CHECK (%s)", ident(policyName("insert", t)), q, role, allow(n.Create)),
		fmt.Sprintf("CREATE POLICY %s ON %s FOR UPDATE TO %s USING (%s) WITH CHECK (%s)", ident(policyName("update", t)), q, role, allow(n.Update), allow(n.Update)),
		fmt.Sprintf("CREATE POLICY %s ON %s FOR DELETE TO %s USING (%s)", ident(policyName("delete", t)), q, role, allow(n.Delete)),
	)
	return out
}
