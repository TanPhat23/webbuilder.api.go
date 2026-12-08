package models

import "testing"

func TestAccessPolicySyncRoundTrip(t *testing.T) {
	ct := &ContentType{
		PublicRead:         false,
		AuthRead:           true,
		OwnerScoped:        true,
		PublicCreate:       false,
		AuthCreate:         true,
		AllowedCreateRoles: StringSlice{"editor"},
	}
	policy := ct.EffectiveAccessPolicy()
	if policy.Read.Mode != AccessModeOwner {
		t.Fatalf("Read.Mode = %q, want owner", policy.Read.Mode)
	}
	if policy.Create.Mode != AccessModeRoles || len(policy.Create.Roles) != 1 || policy.Create.Roles[0] != "editor" {
		t.Fatalf("Create = %+v, want roles:[editor]", policy.Create)
	}
	if policy.Update.Mode != AccessModeOwner || policy.Delete.Mode != AccessModeOwner {
		t.Fatalf("Update/Delete = %+v/%+v, want owner", policy.Update, policy.Delete)
	}

	ct2 := &ContentType{
		AccessPolicy: &ContentAccessPolicy{
			Read:   AccessRule{Mode: AccessModePublic},
			Create: AccessRule{Mode: AccessModeAuthenticated},
			Update: AccessRule{Mode: AccessModeOwner},
			Delete: AccessRule{Mode: AccessModeNone},
		},
	}
	ct2.SyncLegacyFlagsFromPolicy()
	if !ct2.PublicRead || !ct2.AuthCreate || !ct2.OwnerScoped || ct2.PublicCreate {
		t.Fatalf("SyncLegacyFlagsFromPolicy mismatch: %+v", ct2)
	}
}
