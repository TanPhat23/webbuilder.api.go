package users

import (
	"context"
	"errors"
	"strings"
	"testing"

	"my-go-app/internal/auth"
	"my-go-app/internal/models"
)

type fakeUserRepo struct {
	Calls                      []string
	OnGetByID                  func(ctx context.Context, userID string) (*models.User, error)
	OnGetByAuthSub             func(ctx context.Context, authSub string) (*models.User, error)
	OnGetByEmail               func(ctx context.Context, email string) (*models.User, error)
	OnGetByUsername            func(ctx context.Context, username string) (*models.User, error)
	OnSearch                   func(ctx context.Context, query string) ([]models.User, error)
	OnProvisionOrLinkByAuthSub func(ctx context.Context, in ProvisionInput) (*models.User, error)
	OnUpdateProfile            func(ctx context.Context, userID string, in ProfileUpdate) (*models.User, error)
}

func (f *fakeUserRepo) GetByID(ctx context.Context, userID string) (*models.User, error) {
	f.Calls = append(f.Calls, "GetByID")
	return f.OnGetByID(ctx, userID)
}

func (f *fakeUserRepo) GetByAuthSub(ctx context.Context, authSub string) (*models.User, error) {
	f.Calls = append(f.Calls, "GetByAuthSub")
	return f.OnGetByAuthSub(ctx, authSub)
}

func (f *fakeUserRepo) GetByEmail(ctx context.Context, email string) (*models.User, error) {
	f.Calls = append(f.Calls, "GetByEmail")
	return f.OnGetByEmail(ctx, email)
}

func (f *fakeUserRepo) GetByUsername(ctx context.Context, username string) (*models.User, error) {
	f.Calls = append(f.Calls, "GetByUsername")
	return f.OnGetByUsername(ctx, username)
}

func (f *fakeUserRepo) Search(ctx context.Context, query string) ([]models.User, error) {
	f.Calls = append(f.Calls, "Search")
	return f.OnSearch(ctx, query)
}

func (f *fakeUserRepo) ProvisionOrLinkByAuthSub(ctx context.Context, in ProvisionInput) (*models.User, error) {
	f.Calls = append(f.Calls, "ProvisionOrLinkByAuthSub")
	return f.OnProvisionOrLinkByAuthSub(ctx, in)
}

func (f *fakeUserRepo) UpdateProfile(ctx context.Context, userID string, in ProfileUpdate) (*models.User, error) {
	f.Calls = append(f.Calls, "UpdateProfile")
	return f.OnUpdateProfile(ctx, userID, in)
}

func wantErr(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("expected error containing %q, got %q", substr, err.Error())
	}
}

func wantCalls(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestUserService_Lookups(t *testing.T) {
	ctx := context.Background()
	u := &models.User{}
	errBoom := errors.New("boom")

	type lookup struct {
		name   string
		hook   func(r *fakeUserRepo, f func(string) (*models.User, error))
		call   func(s *Service, in string) (*models.User, error)
		method string
		reqMsg string
	}
	lookups := []lookup{
		{"ByID", func(r *fakeUserRepo, f func(string) (*models.User, error)) {
			r.OnGetByID = func(_ context.Context, v string) (*models.User, error) { return f(v) }
		}, func(s *Service, in string) (*models.User, error) { return s.GetByID(ctx, in) }, "GetByID", "userId is required"},
		{"ByEmail", func(r *fakeUserRepo, f func(string) (*models.User, error)) {
			r.OnGetByEmail = func(_ context.Context, v string) (*models.User, error) { return f(v) }
		}, func(s *Service, in string) (*models.User, error) { return s.GetByEmail(ctx, in) }, "GetByEmail", "email is required"},
		{"ByUsername", func(r *fakeUserRepo, f func(string) (*models.User, error)) {
			r.OnGetByUsername = func(_ context.Context, v string) (*models.User, error) { return f(v) }
		}, func(s *Service, in string) (*models.User, error) { return s.GetByUsername(ctx, in) }, "GetByUsername", "username is required"},
	}

	for _, l := range lookups {
		t.Run(l.name, func(t *testing.T) {
			t.Run("blank input rejected without repo call", func(t *testing.T) {
				repo := &fakeUserRepo{}
				_, err := l.call(NewService(repo), "   ")
				wantErr(t, err, l.reqMsg)
				wantCalls(t, repo.Calls)
			})
			t.Run("found", func(t *testing.T) {
				repo := &fakeUserRepo{}
				var got string
				l.hook(repo, func(v string) (*models.User, error) { got = v; return u, nil })
				res, err := l.call(NewService(repo), "x")
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if res != u || got != "x" {
					t.Fatalf("res=%v got=%q", res, got)
				}
				wantCalls(t, repo.Calls, l.method)
			})
			t.Run("repo error propagated", func(t *testing.T) {
				repo := &fakeUserRepo{}
				l.hook(repo, func(string) (*models.User, error) { return nil, errBoom })
				_, err := l.call(NewService(repo), "x")
				if !errors.Is(err, errBoom) {
					t.Fatalf("err = %v", err)
				}
			})
			t.Run("nil user", func(t *testing.T) {
				repo := &fakeUserRepo{}
				l.hook(repo, func(string) (*models.User, error) { return nil, nil })
				res, err := l.call(NewService(repo), "x")
				wantErr(t, err, "user does not exist")
				if res != nil {
					t.Fatalf("res = %v", res)
				}
			})
		})
	}
}

func TestUserService_SearchUsers(t *testing.T) {
	ctx := context.Background()
	errBoom := errors.New("boom")

	t.Run("blank query", func(t *testing.T) {
		repo := &fakeUserRepo{}
		_, err := NewService(repo).Search(ctx, " ")
		wantErr(t, err, "query is required")
		wantCalls(t, repo.Calls)
	})
	t.Run("results forwarded", func(t *testing.T) {
		repo := &fakeUserRepo{OnSearch: func(_ context.Context, q string) ([]models.User, error) {
			if q != "al" {
				t.Errorf("query = %q", q)
			}
			return []models.User{{}, {}}, nil
		}}
		res, err := NewService(repo).Search(ctx, "al")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res) != 2 {
			t.Fatalf("len = %d", len(res))
		}
	})
	t.Run("repo error", func(t *testing.T) {
		repo := &fakeUserRepo{OnSearch: func(context.Context, string) ([]models.User, error) { return nil, errBoom }}
		_, err := NewService(repo).Search(ctx, "al")
		if !errors.Is(err, errBoom) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestUserService_ResolveIdentity(t *testing.T) {
	ctx := context.Background()

	t.Run("fast path by AuthSub skips userinfo", func(t *testing.T) {
		calledUI := false
		repo := &fakeUserRepo{
			OnGetByAuthSub: func(_ context.Context, sub string) (*models.User, error) {
				if sub != "sub-1" {
					t.Fatalf("unexpected sub %q", sub)
				}
				return &models.User{Id: "uuid-1", Email: "a@b.c"}, nil
			},
		}
		id, err := NewService(repo).ResolveIdentity(ctx, &auth.Claims{Subject: "sub-1"}, func(context.Context) (*auth.UserInfo, error) {
			calledUI = true
			return nil, nil
		})
		if err != nil || id.UserID != "uuid-1" || id.AuthMethod != "zitadel" || calledUI {
			t.Fatalf("id=%+v err=%v calledUI=%v", id, err, calledUI)
		}
	})

	t.Run("missing claims triggers userinfo fallback once", func(t *testing.T) {
		uiCalls := 0
		var gotIn ProvisionInput
		repo := &fakeUserRepo{
			OnGetByAuthSub: func(context.Context, string) (*models.User, error) { return nil, ErrUserNotFound },
			OnProvisionOrLinkByAuthSub: func(_ context.Context, in ProvisionInput) (*models.User, error) {
				gotIn = in
				return &models.User{Id: "uuid-linked", Email: in.Email}, nil
			},
		}
		id, err := NewService(repo).ResolveIdentity(ctx, &auth.Claims{Subject: "sub-new"}, func(context.Context) (*auth.UserInfo, error) {
			uiCalls++
			return &auth.UserInfo{
				Subject:       "sub-new",
				Email:         "alice@example.com",
				EmailVerified: true,
				GivenName:     "Alice",
				FamilyName:    "Smith",
			}, nil
		})
		if err != nil || id.UserID != "uuid-linked" || uiCalls != 1 {
			t.Fatalf("id=%+v err=%v uiCalls=%d", id, err, uiCalls)
		}
		if !gotIn.EmailVerified || gotIn.Email != "alice@example.com" || gotIn.FirstName != "Alice" {
			t.Fatalf("unexpected provision input: %+v", gotIn)
		}
	})

	t.Run("userinfo failure returns ErrUserInfoUnavailable", func(t *testing.T) {
		repo := &fakeUserRepo{
			OnGetByAuthSub: func(context.Context, string) (*models.User, error) { return nil, ErrUserNotFound },
		}
		_, err := NewService(repo).ResolveIdentity(ctx, &auth.Claims{Subject: "sub-new"}, func(context.Context) (*auth.UserInfo, error) {
			return nil, errors.New("timeout")
		})
		if !errors.Is(err, auth.ErrUserInfoUnavailable) {
			t.Fatalf("expected ErrUserInfoUnavailable, got %v", err)
		}
	})
}

func TestUserService_UpdateProfileValidation(t *testing.T) {
	ctx := context.Background()
	strPtr := func(s string) *string { return &s }

	badCases := []struct {
		name string
		in   ProfileUpdate
	}{
		{"short username", ProfileUpdate{Username: OptionalString{Set: true, Value: strPtr("ab")}}},
		{"bad chars username", ProfileUpdate{Username: OptionalString{Set: true, Value: strPtr("bad-name!")}}},
		{"js imageUrl", ProfileUpdate{ImageUrl: OptionalString{Set: true, Value: strPtr("javascript:alert(1)")}}},
		{"data imageUrl", ProfileUpdate{ImageUrl: OptionalString{Set: true, Value: strPtr("data:image/png;base64,abc")}}},
		{"relative imageUrl", ProfileUpdate{ImageUrl: OptionalString{Set: true, Value: strPtr("/avatar.png")}}},
		{"bio too long", ProfileUpdate{Bio: OptionalString{Set: true, Value: strPtr(strings.Repeat("a", 1001))}}},
		{"address too long", ProfileUpdate{Address: OptionalString{Set: true, Value: strPtr(strings.Repeat("a", 501))}}},
		{"firstName too long", ProfileUpdate{FirstName: OptionalString{Set: true, Value: strPtr(strings.Repeat("a", 101))}}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeUserRepo{}
			if _, err := NewService(repo).UpdateProfile(ctx, "u1", tc.in); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
			wantCalls(t, repo.Calls)
		})
	}

	t.Run("empty username clears to nil", func(t *testing.T) {
		var got ProfileUpdate
		repo := &fakeUserRepo{
			OnUpdateProfile: func(_ context.Context, _ string, in ProfileUpdate) (*models.User, error) {
				got = in
				return &models.User{Id: "u1", Email: "a@b.c"}, nil
			},
		}
		if _, err := NewService(repo).UpdateProfile(ctx, "u1", ProfileUpdate{Username: OptionalString{Set: true, Value: strPtr("   ")}}); err != nil {
			t.Fatal(err)
		}
		if !got.Username.Set || got.Username.Value != nil {
			t.Fatalf("expected username cleared to nil, got %+v", got.Username)
		}
	})
}
