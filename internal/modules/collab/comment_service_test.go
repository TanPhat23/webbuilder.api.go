package collab

import (
	"context"
	"errors"
	"testing"
	"time"

	"my-go-app/internal/authz"
	"my-go-app/internal/models"
)

type stubCommentThreadRepo struct {
	createFn           func(context.Context, *models.CommentThread, *models.CommentMessage) (*models.CommentThread, error)
	getThreadFn        func(context.Context, string) (*models.CommentThread, error)
	listByProjectFn    func(context.Context, *models.CommentThreadFilter) ([]models.CommentThread, error)
	updateThreadFn     func(context.Context, string, map[string]any) (*models.CommentThread, error)
	softDeleteThreadFn func(context.Context, string) error
	addMessageFn       func(context.Context, *models.CommentMessage) (*models.CommentMessage, error)
	getMessageFn       func(context.Context, string) (*models.CommentMessage, error)
	updateMessageFn    func(context.Context, string, string, time.Time) (*models.CommentMessage, error)
	softDeleteMsgFn    func(context.Context, string) (bool, error)
}

func (s *stubCommentThreadRepo) CreateThread(ctx context.Context, t *models.CommentThread, m *models.CommentMessage) (*models.CommentThread, error) {
	return s.createFn(ctx, t, m)
}
func (s *stubCommentThreadRepo) GetThreadByID(ctx context.Context, id string) (*models.CommentThread, error) {
	return s.getThreadFn(ctx, id)
}
func (s *stubCommentThreadRepo) ListByProject(ctx context.Context, f *models.CommentThreadFilter) ([]models.CommentThread, error) {
	return s.listByProjectFn(ctx, f)
}
func (s *stubCommentThreadRepo) UpdateThread(ctx context.Context, id string, u map[string]any) (*models.CommentThread, error) {
	return s.updateThreadFn(ctx, id, u)
}
func (s *stubCommentThreadRepo) SoftDeleteThread(ctx context.Context, id string) error {
	return s.softDeleteThreadFn(ctx, id)
}
func (s *stubCommentThreadRepo) AddMessage(ctx context.Context, m *models.CommentMessage) (*models.CommentMessage, error) {
	return s.addMessageFn(ctx, m)
}
func (s *stubCommentThreadRepo) GetMessageByID(ctx context.Context, id string) (*models.CommentMessage, error) {
	return s.getMessageFn(ctx, id)
}
func (s *stubCommentThreadRepo) UpdateMessage(ctx context.Context, id, content string, editedAt time.Time) (*models.CommentMessage, error) {
	return s.updateMessageFn(ctx, id, content, editedAt)
}
func (s *stubCommentThreadRepo) SoftDeleteMessage(ctx context.Context, id string) (bool, error) {
	return s.softDeleteMsgFn(ctx, id)
}

type stubPageGetter struct {
	getByIDFn func(ctx context.Context, pageID, projectID string) (*models.Page, error)
}

func (p *stubPageGetter) GetByID(ctx context.Context, pageID, projectID string) (*models.Page, error) {
	return p.getByIDFn(ctx, pageID, projectID)
}

type stubAccessLookup struct {
	role models.CollaboratorRole
}

func (l *stubAccessLookup) LookupProjectAccess(_ context.Context, projectID, userID string) (*authz.SubjectAccess, error) {
	if projectID != "p1" {
		return nil, authz.ErrNotFound
	}
	role := authz.Role(l.role)
	return &authz.SubjectAccess{
		UserID:         userID,
		ProjectID:      projectID,
		Role:           role,
		IsCollaborator: true,
		Permissions:    authz.PermissionsForRole(role),
	}, nil
}

type recordedBroadcast struct {
	projectID string
	event     CommentBroadcastEvent
}

type stubCommentBroadcaster struct {
	events []recordedBroadcast
}

func (b *stubCommentBroadcaster) PublishProjectComment(_ context.Context, projectID string, event CommentBroadcastEvent) {
	b.events = append(b.events, recordedBroadcast{projectID: projectID, event: event})
}

func newCommentServiceTestEnv(role models.CollaboratorRole) (*CommentThreadService, *stubCommentThreadRepo, *stubCommentBroadcaster) {
	repo := &stubCommentThreadRepo{}
	pages := &stubPageGetter{
		getByIDFn: func(_ context.Context, pageID, projectID string) (*models.Page, error) {
			if pageID == "pg-1" && projectID == "p1" {
				return &models.Page{Id: "pg-1", ProjectId: "p1"}, nil
			}
			return nil, errors.New("page not found")
		},
	}
	authorizer := authz.NewAuthorizer(&stubAccessLookup{role: role})
	broadcaster := &stubCommentBroadcaster{}
	svc := NewCommentThreadService(repo, pages, authorizer, broadcaster)
	return svc, repo, broadcaster
}

func TestCommentThreadServiceCreateAndPageValidation(t *testing.T) {
	ctx := context.Background()
	svc, repo, bc := newCommentServiceTestEnv(models.RoleViewer)

	var savedThread *models.CommentThread
	repo.createFn = func(_ context.Context, thread *models.CommentThread, msg *models.CommentMessage) (*models.CommentThread, error) {
		savedThread = thread
		thread.Messages = []models.CommentMessage{*msg}
		return thread, nil
	}

	created, err := svc.CreateThread(ctx, "p1", "u-viewer", &models.CreateCommentThreadRequest{
		PageId:     "pg-1",
		AnchorType: models.AnchorTypePage,
		X:          120,
		Y:          240,
		Content:    "  Check header spacing  ",
	})
	if err != nil {
		t.Fatalf("Viewer should create thread cleanly, got: %v", err)
	}
	if savedThread == nil || savedThread.Messages[0].Content != "Check header spacing" {
		t.Fatalf("expected trimmed message content, got: %+v", created)
	}
	if len(bc.events) != 1 || bc.events[0].event.Type != CommentEventThreadCreated {
		t.Fatalf("expected comment:thread:created broadcast, got: %+v", bc.events)
	}

	// Cross-project pageId rejected
	if _, err := svc.CreateThread(ctx, "p1", "u-viewer", &models.CreateCommentThreadRequest{
		PageId:     "pg-other",
		AnchorType: models.AnchorTypePage,
		X:          10,
		Y:          10,
		Content:    "hi",
	}); !errors.Is(err, authz.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-project pageId, got %v", err)
	}
}

func TestCommentThreadServiceRBACAndBroadcasts(t *testing.T) {
	ctx := context.Background()

	t.Run("viewer cannot resolve but editor can resolve", func(t *testing.T) {
		svcV, repoV, _ := newCommentServiceTestEnv(models.RoleViewer)
		repoV.getThreadFn = func(_ context.Context, id string) (*models.CommentThread, error) {
			return &models.CommentThread{Id: id, ProjectId: "p1", PageId: "pg-1", AuthorId: "u-viewer"}, nil
		}
		res := true
		if _, err := svcV.UpdateThread(ctx, "t1", "u-viewer", &models.UpdateCommentThreadRequest{Resolved: &res}); !errors.Is(err, authz.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for Viewer resolve, got %v", err)
		}

		svcE, repoE, bcE := newCommentServiceTestEnv(models.RoleEditor)
		repoE.getThreadFn = repoV.getThreadFn
		var capturedUpdates map[string]any
		repoE.updateThreadFn = func(_ context.Context, id string, updates map[string]any) (*models.CommentThread, error) {
			capturedUpdates = updates
			return &models.CommentThread{Id: id, ProjectId: "p1", PageId: "pg-1", AuthorId: "u-viewer", Resolved: true}, nil
		}
		if _, err := svcE.UpdateThread(ctx, "t1", "u-editor", &models.UpdateCommentThreadRequest{Resolved: &res}); err != nil {
			t.Fatalf("Editor resolve failed: %v", err)
		}
		if capturedUpdates["Resolved"] != true || capturedUpdates["ResolvedBy"] != "u-editor" {
			t.Fatalf("unexpected resolve update map: %+v", capturedUpdates)
		}
		if len(bcE.events) != 1 || bcE.events[0].event.Type != CommentEventThreadUpdated {
			t.Fatalf("expected thread updated broadcast, got %+v", bcE.events)
		}
	})

	t.Run("viewer cannot move another user pin or edit another message", func(t *testing.T) {
		svcV, repoV, _ := newCommentServiceTestEnv(models.RoleViewer)
		repoV.getThreadFn = func(_ context.Context, id string) (*models.CommentThread, error) {
			return &models.CommentThread{Id: id, ProjectId: "p1", PageId: "pg-1", AuthorId: "u-other"}, nil
		}
		repoV.getMessageFn = func(_ context.Context, id string) (*models.CommentMessage, error) {
			return &models.CommentMessage{Id: id, ThreadId: "t1", AuthorId: "u-other"}, nil
		}
		nx := 50.0
		if _, err := svcV.UpdateThread(ctx, "t1", "u-viewer", &models.UpdateCommentThreadRequest{X: &nx}); !errors.Is(err, authz.ErrForbidden) {
			t.Fatalf("expected ErrForbidden moving others pin, got %v", err)
		}
		if _, err := svcV.UpdateMessage(ctx, "m1", "u-viewer", "hijack"); !errors.Is(err, authz.ErrForbidden) {
			t.Fatalf("expected ErrForbidden editing others message, got %v", err)
		}
	})

	t.Run("root message deletion broadcasts threadDeleted=true", func(t *testing.T) {
		svc, repo, bc := newCommentServiceTestEnv(models.RoleViewer)
		repo.getMessageFn = func(_ context.Context, id string) (*models.CommentMessage, error) {
			return &models.CommentMessage{Id: id, ThreadId: "t1", AuthorId: "u-viewer"}, nil
		}
		repo.getThreadFn = func(_ context.Context, id string) (*models.CommentThread, error) {
			return &models.CommentThread{Id: id, ProjectId: "p1", PageId: "pg-1", AuthorId: "u-viewer"}, nil
		}
		repo.softDeleteMsgFn = func(_ context.Context, _ string) (bool, error) {
			return true, nil
		}

		deleted, err := svc.DeleteMessage(ctx, "m-root", "u-viewer")
		if err != nil {
			t.Fatalf("DeleteMessage failed: %v", err)
		}
		if !deleted {
			t.Fatalf("expected threadDeleted=true")
		}
		if len(bc.events) != 1 || bc.events[0].event.Type != CommentEventMessageDeleted || !bc.events[0].event.ThreadDeleted {
			t.Fatalf("expected comment:message:deleted with ThreadDeleted=true, got %+v", bc.events)
		}
	})
}
