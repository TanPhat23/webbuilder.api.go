package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"my-go-app/internal/models"
	"my-go-app/internal/repositories"
	"my-go-app/internal/siteauth"
)

func TestPublicCollection_OffsetCap(t *testing.T) {
	projID := "p1"
	ctRepo := &fkContentTypeRepo{
		OnGetByProjectAndSlugOrID: func(context.Context, string, string) (*models.ContentType, error) {
			return &models.ContentType{Id: "ct1", ProjectId: &projID, PublicRead: true}, nil
		},
	}
	var gotLimit, gotOffset int
	itemRepo := &fkContentItemRepo{
		OnListScopedPublic: func(_ context.Context, _ string, limit, offset int, _, _, _ string) ([]models.ContentItem, int, error) {
			gotLimit, gotOffset = limit, offset
			return []models.ContentItem{{Id: "it-101"}}, 200, nil
		},
	}
	svc := NewPublicCollectionService(ctRepo, itemRepo)
	page, err := svc.ListPublicItems(context.Background(), projID, "posts", 20, 9999999, "CreatedAt", "desc")
	wantNoErr(t, err)
	if page.Offset != maxPublicCollectionOffset {
		t.Fatalf("offset = %d, want %d", page.Offset, maxPublicCollectionOffset)
	}
	if gotLimit != 20 || gotOffset != maxPublicCollectionOffset || page.Total != 200 {
		t.Fatalf("limit=%d offset=%d total=%d, want 20 / %d / 200", gotLimit, gotOffset, page.Total, maxPublicCollectionOffset)
	}
}

func TestPublicCollection_SlidingWindowLimiterEvictsAndCaps(t *testing.T) {
	limiter := newSlidingWindowLimiter()
	t0 := time.Unix(1000, 0)

	// Populate 50,000 expired entries
	for i := 0; i < maxRateLimitBuckets; i++ {
		if !limiter.Allow(fmt.Sprintf("expired-%d", i), 10, time.Minute, t0) {
			t.Fatalf("expected allow at %d", i)
		}
	}
	if len(limiter.buckets) != maxRateLimitBuckets {
		t.Fatalf("buckets = %d, want %d", len(limiter.buckets), maxRateLimitBuckets)
	}

	// Next insert after window expiry should evict expired buckets rather than growing unbounded
	t1 := t0.Add(2 * time.Minute)
	if !limiter.Allow("fresh-1", 10, time.Minute, t1) {
		t.Fatal("expected allow for fresh-1")
	}
	if len(limiter.buckets) != 1 {
		t.Fatalf("expected expired buckets evicted, got %d buckets", len(limiter.buckets))
	}

	// Fill with active entries up to cap and verify it never exceeds maxRateLimitBuckets
	for i := 0; i < maxRateLimitBuckets+50; i++ {
		limiter.Allow(fmt.Sprintf("active-%d", i), 10, time.Minute, t1)
	}
	if len(limiter.buckets) > maxRateLimitBuckets {
		t.Fatalf("buckets exceeded cap: %d > %d", len(limiter.buckets), maxRateLimitBuckets)
	}
}

func TestPublicCollection_FieldMaxLength(t *testing.T) {
	fields := []models.ContentField{
		{Id: "f1", Name: "summary", Type: "text", Required: true},
		{Id: "f2", Name: "body", Type: "richtext", Required: false},
	}

	// 16 KB + 1 byte rejected for regular text field
	_, errs := ValidateSubmissionFields(fields, map[string]any{
		"summary": strings.Repeat("a", maxPublicFieldLen+1),
	})
	if errs["summary"] == "" {
		t.Fatal("expected length validation error for text field > 16KB")
	}

	// 100 KB allowed for richtext, 100 KB + 1 byte rejected
	_, errsOK := ValidateSubmissionFields(fields, map[string]any{
		"summary": "hello",
		"body":    strings.Repeat("b", maxPublicRichTextFieldLen),
	})
	if len(errsOK) != 0 {
		t.Fatalf("expected 100KB richtext allowed, got %v", errsOK)
	}

	_, errsTooBig := ValidateSubmissionFields(fields, map[string]any{
		"summary": "hello",
		"body":    strings.Repeat("b", maxPublicRichTextFieldLen+1),
	})
	if errsTooBig["body"] == "" {
		t.Fatal("expected length validation error for richtext field > 100KB")
	}
}

func TestPublicCollection_AccessMatrixAndRevokedRoles(t *testing.T) {
	ctx := context.Background()
	projID := "p1"
	uidA := "user-a"

	t.Run("owner-scoped collection with read disabled returns ErrCollectionPublicReadDisabled even unauthenticated", func(t *testing.T) {
		ct := &models.ContentType{
			Id: "ct1", ProjectId: &projID,
			PublicRead: false, AuthRead: false, AuthCreate: true, OwnerScoped: true,
		}
		ctRepo := &fkContentTypeRepo{
			OnGetByProjectAndSlugOrID: func(context.Context, string, string) (*models.ContentType, error) { return ct, nil },
		}
		svc := NewPublicCollectionService(ctRepo, &fkContentItemRepo{})
		if _, err := svc.ListItemsForVisitor(ctx, projID, "dropbox", 10, 0, "CreatedAt", "desc", nil); err != ErrCollectionPublicReadDisabled {
			t.Fatalf("got %v, want ErrCollectionPublicReadDisabled", err)
		}
		if _, err := svc.ListItemsForVisitor(ctx, projID, "dropbox", 10, 0, "CreatedAt", "desc", &siteauth.SiteVisitor{UserID: uidA, ProjectID: projID}); err != ErrCollectionPublicReadDisabled {
			t.Fatalf("authed got %v, want ErrCollectionPublicReadDisabled", err)
		}
	})

	t.Run("shared authRead collection and ownerScoped publicRead both enforce AllowedReadRoles", func(t *testing.T) {
		ct := &models.ContentType{
			Id: "ct1", ProjectId: &projID,
			PublicRead: false, AuthRead: true, OwnerScoped: false,
			AllowedReadRoles: models.StringSlice{"vip"},
		}
		ctRepo := &fkContentTypeRepo{
			OnGetByProjectAndSlugOrID: func(context.Context, string, string) (*models.ContentType, error) { return ct, nil },
		}
		var sawSiteUser string
		itemRepo := &fkContentItemRepo{
			OnListScopedPublic: func(_ context.Context, _ string, _, _ int, _, _, siteUserID string) ([]models.ContentItem, int, error) {
				sawSiteUser = siteUserID
				return []models.ContentItem{
					{Id: "it1", ContentTypeId: "ct1", Slug: "s1", Title: "Shared", Published: true},
				}, 1, nil
			},
		}
		svc := NewPublicCollectionService(ctRepo, itemRepo)
		if _, err := svc.ListItemsForVisitor(ctx, projID, "perks", 10, 0, "CreatedAt", "desc", nil); err != ErrCollectionAuthRequired {
			t.Fatalf("unauth got %v, want ErrCollectionAuthRequired", err)
		}
		if _, err := svc.ListItemsForVisitor(ctx, projID, "perks", 10, 0, "CreatedAt", "desc", &siteauth.SiteVisitor{UserID: "u1", ProjectID: projID, Roles: []string{"member"}}); err != ErrCollectionForbidden {
			t.Fatalf("wrong role got %v, want ErrCollectionForbidden", err)
		}
		page, err := svc.ListItemsForVisitor(ctx, projID, "perks", 10, 0, "CreatedAt", "desc", &siteauth.SiteVisitor{UserID: "u2", ProjectID: projID, Roles: []string{"VIP"}})
		wantNoErr(t, err)
		if len(page.Items) != 1 || page.Items[0]["id"] != "it1" || sawSiteUser != "" {
			t.Fatalf("unexpected shared items: %+v siteUser=%q", page.Items, sawSiteUser)
		}

		ct.PublicRead = true
		ct.OwnerScoped = true
		if _, err := svc.ListItemsForVisitor(ctx, projID, "notes", 10, 0, "CreatedAt", "desc", &siteauth.SiteVisitor{UserID: uidA, ProjectID: projID, Roles: []string{"member"}}); err != ErrCollectionForbidden {
			t.Fatalf("ownerScoped + PublicRead must still enforce AllowedReadRoles, got %v", err)
		}
		scopedPage, err := svc.ListItemsForVisitor(ctx, projID, "notes", 10, 0, "CreatedAt", "desc", &siteauth.SiteVisitor{UserID: uidA, ProjectID: projID, Roles: []string{"vip"}})
		wantNoErr(t, err)
		if len(scopedPage.Items) != 1 || sawSiteUser != uidA {
			t.Fatalf("scoped read expected siteUser=%q, got %q", uidA, sawSiteUser)
		}
	})

	t.Run("DeleteItemForVisitor enforces ownerScoping, auth, and current role permissions", func(t *testing.T) {
		ct := &models.ContentType{
			Id: "ct1", ProjectId: &projID,
			AuthRead: true, OwnerScoped: true, AllowedReadRoles: models.StringSlice{"vip"},
		}
		ctRepo := &fkContentTypeRepo{
			OnGetByProjectAndSlugOrID: func(context.Context, string, string) (*models.ContentType, error) { return ct, nil },
		}
		deletedID := ""
		itemRepo := &fkContentItemRepo{
			OnDeleteOwnedBySiteUser: func(_ context.Context, _, itemID, siteUserID string) error {
				if siteUserID != uidA {
					return repositories.ErrContentItemNotFound
				}
				deletedID = itemID
				return nil
			},
		}
		svc := NewPublicCollectionService(ctRepo, itemRepo)

		if err := svc.DeleteItemForVisitor(ctx, projID, "notes", "it-1", nil); err != ErrCollectionAuthRequired {
			t.Fatalf("anon delete got %v, want ErrCollectionAuthRequired", err)
		}
		if err := svc.DeleteItemForVisitor(ctx, projID, "notes", "it-1", &siteauth.SiteVisitor{UserID: uidA, ProjectID: projID, Roles: []string{"member"}}); err != ErrCollectionForbidden {
			t.Fatalf("revoked-role delete got %v, want ErrCollectionForbidden", err)
		}
		if err := svc.DeleteItemForVisitor(ctx, projID, "notes", "it-1", &siteauth.SiteVisitor{UserID: "user-b", ProjectID: projID, Roles: []string{"vip"}}); !errors.Is(err, repositories.ErrContentItemNotFound) {
			t.Fatalf("other user delete got %v, want ErrContentItemNotFound", err)
		}
		wantNoErr(t, svc.DeleteItemForVisitor(ctx, projID, "notes", "it-1", &siteauth.SiteVisitor{UserID: uidA, ProjectID: projID, Roles: []string{"vip"}}))
		if deletedID != "it-1" {
			t.Fatalf("deletedID = %q, want it-1", deletedID)
		}

		ct.OwnerScoped = false
		if err := svc.DeleteItemForVisitor(ctx, projID, "notes", "it-1", &siteauth.SiteVisitor{UserID: uidA, ProjectID: projID, Roles: []string{"vip"}}); err != ErrCollectionForbidden {
			t.Fatalf("non-ownerScoped delete got %v, want ErrCollectionForbidden", err)
		}
	})
}
