package collab

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"my-go-app/internal/auth"
	"my-go-app/internal/authz"
	"my-go-app/internal/models"
	"my-go-app/internal/platform/httpx"
	"my-go-app/pkg/configs"

	"github.com/gofiber/fiber/v3"
)

type stubCommentThreadSvc struct {
	createFn    func(context.Context, string, string, *models.CreateCommentThreadRequest) (*models.CommentThread, error)
	listFn      func(context.Context, string, *models.CommentThreadFilter) ([]models.CommentThread, error)
	getFn       func(context.Context, string, string) (*models.CommentThread, error)
	updateFn    func(context.Context, string, string, *models.UpdateCommentThreadRequest) (*models.CommentThread, error)
	deleteFn    func(context.Context, string, string) error
	addMsgFn    func(context.Context, string, string, string) (*models.CommentMessage, error)
	updateMsgFn func(context.Context, string, string, string) (*models.CommentMessage, error)
	deleteMsgFn func(context.Context, string, string) (bool, error)
}

func (s *stubCommentThreadSvc) CreateThread(ctx context.Context, pid, uid string, req *models.CreateCommentThreadRequest) (*models.CommentThread, error) {
	return s.createFn(ctx, pid, uid, req)
}
func (s *stubCommentThreadSvc) ListByProject(ctx context.Context, uid string, f *models.CommentThreadFilter) ([]models.CommentThread, error) {
	return s.listFn(ctx, uid, f)
}
func (s *stubCommentThreadSvc) GetThreadByID(ctx context.Context, tid, uid string) (*models.CommentThread, error) {
	return s.getFn(ctx, tid, uid)
}
func (s *stubCommentThreadSvc) UpdateThread(ctx context.Context, tid, uid string, req *models.UpdateCommentThreadRequest) (*models.CommentThread, error) {
	return s.updateFn(ctx, tid, uid, req)
}
func (s *stubCommentThreadSvc) DeleteThread(ctx context.Context, tid, uid string) error {
	return s.deleteFn(ctx, tid, uid)
}
func (s *stubCommentThreadSvc) AddMessage(ctx context.Context, tid, uid, content string) (*models.CommentMessage, error) {
	return s.addMsgFn(ctx, tid, uid, content)
}
func (s *stubCommentThreadSvc) UpdateMessage(ctx context.Context, mid, uid, content string) (*models.CommentMessage, error) {
	return s.updateMsgFn(ctx, mid, uid, content)
}
func (s *stubCommentThreadSvc) DeleteMessage(ctx context.Context, mid, uid string) (bool, error) {
	return s.deleteMsgFn(ctx, mid, uid)
}

func newCommentHandlerApp(svc CommentService) *fiber.App {
	app := fiber.New(configs.Fiber())
	app.Use(func(c fiber.Ctx) error {
		if uid := c.Get("X-Test-User"); uid != "" {
			auth.SetFiber(c, auth.Identity{UserID: uid, AuthMethod: "test"})
		}
		return c.Next()
	})
	h := NewCommentHandler(svc)
	app.Get("/projects/:projectId/comments", h.ListByProject)
	app.Post("/projects/:projectId/comments", h.CreateThread)
	app.Get("/comment-threads/:threadId", h.GetThread)
	app.Patch("/comment-threads/:threadId", h.UpdateThread)
	app.Delete("/comment-threads/:threadId", h.DeleteThread)
	app.Post("/comment-threads/:threadId/messages", h.AddMessage)
	app.Patch("/comment-messages/:messageId", h.UpdateMessage)
	app.Delete("/comment-messages/:messageId", h.DeleteMessage)
	return app
}

func TestCommentHandlerEndpoints(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	svc := &stubCommentThreadSvc{
		createFn: func(_ context.Context, pid, uid string, req *models.CreateCommentThreadRequest) (*models.CommentThread, error) {
			if req.X < 0 {
				return nil, fmt.Errorf("%w: x must be finite", ErrCommentValidation)
			}
			return &models.CommentThread{
				Id: "t-1", ProjectId: pid, PageId: req.PageId, AuthorId: uid,
				AnchorType: req.AnchorType, X: req.X, Y: req.Y, LastActivityAt: now,
				Messages: []models.CommentMessage{{Id: "m-1", ThreadId: "t-1", AuthorId: uid, Content: req.Content}},
			}, nil
		},
		listFn: func(_ context.Context, _ string, f *models.CommentThreadFilter) ([]models.CommentThread, error) {
			return []models.CommentThread{{Id: "t-1", ProjectId: f.ProjectId, PageId: f.PageId}}, nil
		},
		getFn: func(_ context.Context, tid, _ string) (*models.CommentThread, error) {
			if tid == "missing" {
				return nil, authz.ErrNotFound
			}
			return &models.CommentThread{Id: tid, ProjectId: "p1"}, nil
		},
		updateFn: func(_ context.Context, tid, uid string, req *models.UpdateCommentThreadRequest) (*models.CommentThread, error) {
			if req.Resolved != nil && uid == "u-viewer" {
				return nil, authz.ErrForbidden
			}
			return &models.CommentThread{Id: tid, Resolved: req.Resolved != nil && *req.Resolved}, nil
		},
		deleteFn: func(_ context.Context, _ string, _ string) error { return nil },
		addMsgFn: func(_ context.Context, tid, uid, content string) (*models.CommentMessage, error) {
			return &models.CommentMessage{Id: "m-2", ThreadId: tid, AuthorId: uid, Content: content}, nil
		},
		updateMsgFn: func(_ context.Context, mid, uid, content string) (*models.CommentMessage, error) {
			return &models.CommentMessage{Id: mid, ThreadId: "t-1", AuthorId: uid, Content: content}, nil
		},
		deleteMsgFn: func(_ context.Context, _ string, _ string) (bool, error) {
			return true, nil
		},
	}

	app := newCommentHandlerApp(svc)

	cases := []struct {
		name     string
		user     string
		method   string
		path     string
		body     string
		wantCode int
		wantSub  string
	}{
		{"unauthenticated list", "", "GET", "/projects/p1/comments", "", 401, "Unauthorized"},
		{"create ok", "u1", "POST", "/projects/p1/comments", `{"pageId":"pg1","anchorType":"page","x":12,"y":34,"content":"Review hero"}`, 201, `"Review hero"`},
		{"create validation error returns 400", "u1", "POST", "/projects/p1/comments", `{"pageId":"pg1","anchorType":"page","x":-1,"y":10,"content":"Bad"}`, 400, ""},
		{"list filtered", "u1", "GET", "/projects/p1/comments?pageId=pg1&sort=activity", "", 200, `"pg1"`},
		{"get not found", "u1", "GET", "/comment-threads/missing", "", 404, "not found"},
		{"viewer resolve forbidden", "u-viewer", "PATCH", "/comment-threads/t-1", `{"resolved":true}`, 403, ""},
		{"editor resolve ok", "u-editor", "PATCH", "/comment-threads/t-1", `{"resolved":true}`, 200, `"resolved":true`},
		{"add message ok", "u1", "POST", "/comment-threads/t-1/messages", `{"content":"Reply"}`, 201, `"Reply"`},
		{"edit message ok", "u1", "PATCH", "/comment-messages/m-2", `{"content":"Edited"}`, 200, `"Edited"`},
		{"delete message root", "u1", "DELETE", "/comment-messages/m-1", "", 200, `"threadDeleted":true`},
		{"delete thread", "u1", "DELETE", "/comment-threads/t-1", "", 200, `"deleted":true`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var bodyReader io.Reader
			if tc.body != "" {
				bodyReader = bytes.NewBufferString(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.path, bodyReader)
			req.Header.Set("Content-Type", "application/json")
			if tc.user != "" {
				req.Header.Set("X-Test-User", tc.user)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tc.wantCode {
				t.Fatalf("%s %s status=%d want=%d body=%s", tc.method, tc.path, resp.StatusCode, tc.wantCode, string(raw))
			}
			if tc.wantSub != "" && !strings.Contains(string(raw), tc.wantSub) {
				t.Fatalf("body %q missing %q", string(raw), tc.wantSub)
			}
		})
	}
}

func TestModuleRegisterRoutesAndPermissions(t *testing.T) {
	app := fiber.New(configs.Fiber())
	authMW := func(c fiber.Ctx) error {
		uid := c.Get("X-Test-User")
		if uid == "" {
			return fiber.NewError(fiber.StatusUnauthorized, "Unauthorized")
		}
		c.Locals("userId", uid)
		return c.Next()
	}
	authorizer := authz.NewAuthorizer(&stubAccessLookup{role: models.RoleViewer})
	router := httpx.NewRouter(app.Group("/api/v1"), authMW, authorizer)

	mod := New(Deps{Authorizer: authorizer})
	if mod.Comments() != nil || mod.Notifications() != nil {
		t.Fatal("expected nil services when DB is nil")
	}
	mod.RegisterRoutes(router)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{"GET", "/api/v1/projects/p1/comments"},
		{"POST", "/api/v1/projects/p1/comments"},
		{"GET", "/api/v1/comment-threads/t-1"},
		{"PATCH", "/api/v1/comment-threads/t-1"},
		{"DELETE", "/api/v1/comment-threads/t-1"},
		{"POST", "/api/v1/comment-threads/t-1/messages"},
		{"PATCH", "/api/v1/comment-messages/m-1"},
		{"DELETE", "/api/v1/comment-messages/m-1"},
		{"GET", "/api/v1/notifications"},
		{"POST", "/api/v1/notifications/read-all"},
		{"POST", "/api/v1/notifications/profile-update"},
		{"PATCH", "/api/v1/notifications/n-1"},
	} {
		// Unauthenticated -> 401
		kitExpect(t, kitSend(t, app, tc.method, tc.path, ""), 401)

		// Authenticated with nil DB -> 503 (or 403/404 for non-member project routes)
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("X-Test-User", "u1")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != fiber.StatusServiceUnavailable {
			t.Fatalf("%s %s authenticated status=%d, want 503", tc.method, tc.path, res.StatusCode)
		}
	}

	// Project route enforces RBAC before handler (other project -> 404/403).
	req := httptest.NewRequest("GET", "/api/v1/projects/p-other/comments", nil)
	req.Header.Set("X-Test-User", "u1")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != fiber.StatusNotFound && res.StatusCode != fiber.StatusForbidden {
		t.Fatalf("GET /api/v1/projects/p-other/comments status=%d, want 403/404", res.StatusCode)
	}
}
