package users

import (
	"context"
	"errors"
	"strings"
	"testing"

	"my-go-app/internal/models"
)

type fakeUserRepo struct {
	Calls           []string
	OnGetByID       func(ctx context.Context, userID string) (*models.User, error)
	OnGetByEmail    func(ctx context.Context, email string) (*models.User, error)
	OnGetByUsername func(ctx context.Context, username string) (*models.User, error)
	OnSearch        func(ctx context.Context, query string) ([]models.User, error)
}

func (f *fakeUserRepo) GetByID(ctx context.Context, userID string) (*models.User, error) {
	f.Calls = append(f.Calls, "GetByID")
	return f.OnGetByID(ctx, userID)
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
