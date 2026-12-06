package repositories

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"my-go-app/internal/models"
)

func TestCommentThreadRepositoryValidationErrors(t *testing.T) {
	ctx := context.Background()
	db, fake := newFakeDB(t)
	r := &CommentThreadRepository{db: db}

	cases := map[string]func() error{
		"nil thread":          func() error { _, err := r.CreateThread(ctx, nil, &models.CommentMessage{Content: "hi"}); return err },
		"nil root message":    func() error { _, err := r.CreateThread(ctx, &models.CommentThread{ProjectId: "p1", PageId: "pg1", AuthorId: "u1"}, nil); return err },
		"missing projectId":   func() error { _, err := r.CreateThread(ctx, &models.CommentThread{PageId: "pg1", AuthorId: "u1"}, &models.CommentMessage{Content: "hi"}); return err },
		"missing pageId":      func() error { _, err := r.CreateThread(ctx, &models.CommentThread{ProjectId: "p1", AuthorId: "u1"}, &models.CommentMessage{Content: "hi"}); return err },
		"missing authorId":    func() error { _, err := r.CreateThread(ctx, &models.CommentThread{ProjectId: "p1", PageId: "pg1"}, &models.CommentMessage{Content: "hi"}); return err },
		"empty root content":  func() error { _, err := r.CreateThread(ctx, &models.CommentThread{ProjectId: "p1", PageId: "pg1", AuthorId: "u1"}, &models.CommentMessage{Content: ""}); return err },
		"get missing id":      func() error { _, err := r.GetThreadByID(ctx, ""); return err },
		"list missing proj":   func() error { _, err := r.ListByProject(ctx, &models.CommentThreadFilter{}); return err },
		"update missing id":   func() error { _, err := r.UpdateThread(ctx, "", map[string]any{"Resolved": true}); return err },
		"update empty map":    func() error { _, err := r.UpdateThread(ctx, "t1", map[string]any{}); return err },
		"delete missing id":   func() error { return r.SoftDeleteThread(ctx, "") },
		"add msg nil":         func() error { _, err := r.AddMessage(ctx, nil); return err },
		"add msg missing tid": func() error { _, err := r.AddMessage(ctx, &models.CommentMessage{AuthorId: "u1", Content: "hi"}); return err },
		"get msg missing id":  func() error { _, err := r.GetMessageByID(ctx, ""); return err },
		"upd msg missing id":  func() error { _, err := r.UpdateMessage(ctx, "", "hi", time.Now()); return err },
		"del msg missing id":  func() error { _, err := r.SoftDeleteMessage(ctx, ""); return err },
	}

	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			if err := fn(); err == nil {
				t.Fatalf("expected validation error for %s, got nil", name)
			}
		})
	}
	if fake.queryCount() != 0 {
		t.Fatalf("expected 0 SQL queries on invalid args, got %d", fake.queryCount())
	}
}

func TestCommentThreadRepositoryCreateAndOrphanResolution(t *testing.T) {
	ctx := context.Background()
	db, fake := newFakeDB(t)
	r := &CommentThreadRepository{db: db}

	now := time.Now().UTC().Truncate(time.Second)
	elLive := "el-live"
	elUnsaved := "el-unsaved"
	ox, oy := 0.5, 0.5

	fake.onExec(`INSERT INTO "public"."CommentThread"`, 1)
	fake.onExec(`INSERT INTO "public"."CommentMessage"`, 1)
	fake.on(`FROM "public"."CommentThread"`,
		[]string{"Id", "ProjectId", "PageId", "AuthorId", "ElementId", "AnchorType", "X", "Y", "OffsetX", "OffsetY", "Resolved", "LastActivityAt", "CreatedAt", "UpdatedAt"},
		[]driver.Value{"t-1", "p1", "pg1", "u1", elUnsaved, "element", float64(10), float64(20), ox, oy, false, now, now, now},
	)
	fake.on(`FROM "public"."CommentMessage"`,
		[]string{"Id", "ThreadId", "AuthorId", "Content", "CreatedAt", "UpdatedAt"},
		[]driver.Value{"m-1", "t-1", "u1", "First pin", now, now},
	)
	fake.on(`FROM "public"."Element"`, []string{"Id"})

	created, err := r.CreateThread(ctx, &models.CommentThread{
		Id:         "t-1",
		ProjectId:  "p1",
		PageId:     "pg1",
		AuthorId:   "u1",
		ElementId:  &elUnsaved,
		AnchorType: models.AnchorTypeElement,
		X:          10,
		Y:          20,
		OffsetX:    &ox,
		OffsetY:    &oy,
	}, &models.CommentMessage{
		Id:       "m-1",
		AuthorId: "u1",
		Content:  "First pin",
	})
	if err != nil {
		t.Fatalf("CreateThread failed: %v", err)
	}
	if created == nil || !created.Orphaned || len(created.Messages) != 1 || created.ReplyCount != 0 {
		t.Fatalf("unexpected created thread: %+v", created)
	}

	fake2DB, fake2 := newFakeDB(t)
	r2 := &CommentThreadRepository{db: fake2DB}
	resolved := false
	fake2.on(`FROM "public"."CommentThread"`,
		[]string{"Id", "ProjectId", "PageId", "AuthorId", "ElementId", "AnchorType", "X", "Y", "OffsetX", "OffsetY", "Resolved", "LastActivityAt", "CreatedAt", "UpdatedAt"},
		[]driver.Value{"t-live", "p1", "pg1", "u1", elLive, "element", float64(0), float64(0), ox, oy, false, now, now, now},
		[]driver.Value{"t-gone", "p1", "pg1", "u1", elUnsaved, "element", float64(10), float64(20), ox, oy, false, now, now, now},
	)
	fake2.on(`FROM "public"."CommentMessage"`,
		[]string{"Id", "ThreadId", "AuthorId", "Content", "CreatedAt", "UpdatedAt"},
		[]driver.Value{"m-live-1", "t-live", "u1", "Root", now, now},
		[]driver.Value{"m-live-2", "t-live", "u2", "Reply", now.Add(time.Second), now.Add(time.Second)},
		[]driver.Value{"m-gone-1", "t-gone", "u1", "Deleted element", now, now},
	)
	fake2.on(`FROM "public"."Element"`, []string{"Id"}, []driver.Value{elLive})

	threads, err := r2.ListByProject(ctx, &models.CommentThreadFilter{
		ProjectId: "p1",
		PageId:    "pg1",
		Resolved:  &resolved,
		SortBy:    "activity",
		Limit:     50,
	})
	if err != nil {
		t.Fatalf("ListByProject failed: %v", err)
	}
	if len(threads) != 2 {
		t.Fatalf("expected 2 threads, got %d", len(threads))
	}
	if threads[0].Orphaned || threads[0].ReplyCount != 1 {
		t.Fatalf("expected live thread orphaned=false and replyCount=1, got %+v", threads[0])
	}
	if !threads[1].Orphaned || threads[1].ReplyCount != 0 {
		t.Fatalf("expected missing element thread orphaned=true and replyCount=0, got %+v", threads[1])
	}
	if !strings.Contains(fake2.queries[0], `"LastActivityAt" DESC`) {
		t.Fatalf("expected activity sort order, got query %q", fake2.queries[0])
	}
}

func TestCommentThreadRepositorySoftDeleteMessageRootVsReply(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("deleting reply keeps thread intact", func(t *testing.T) {
		db, fake := newFakeDB(t)
		r := &CommentThreadRepository{db: db}
		fake.on(`FROM "public"."CommentMessage"`,
			[]string{"Id", "ThreadId", "AuthorId", "Content", "CreatedAt", "UpdatedAt"},
			[]driver.Value{"m-reply", "t-1", "u2", "reply text", now.Add(time.Minute), now},
		).once()
		fake.on(`FROM "public"."CommentMessage"`,
			[]string{"Id"},
			[]driver.Value{"m-root"},
		).once()
		fake.onExec(`UPDATE "public"."CommentMessage"`, 1)

		threadDeleted, err := r.SoftDeleteMessage(ctx, "m-reply")
		if err != nil {
			t.Fatalf("SoftDeleteMessage reply failed: %v", err)
		}
		if threadDeleted {
			t.Fatalf("expected threadDeleted=false for reply deletion")
		}
		if fake.sawQuery(`UPDATE "public"."CommentThread"`, `"DeletedAt"`) {
			t.Fatalf("did not expect thread soft-delete query when deleting reply")
		}
	})

	t.Run("deleting root soft-deletes entire thread and remaining messages", func(t *testing.T) {
		db, fake := newFakeDB(t)
		r := &CommentThreadRepository{db: db}
		fake.on(`FROM "public"."CommentMessage"`,
			[]string{"Id", "ThreadId", "AuthorId", "Content", "CreatedAt", "UpdatedAt"},
			[]driver.Value{"m-root", "t-1", "u1", "root text", now, now},
		).once()
		fake.on(`FROM "public"."CommentMessage"`,
			[]string{"Id"},
			[]driver.Value{"m-root"},
		).once()
		fake.onExec(`UPDATE "public"."CommentMessage"`, 2)
		fake.onExec(`UPDATE "public"."CommentThread"`, 1)

		threadDeleted, err := r.SoftDeleteMessage(ctx, "m-root")
		if err != nil {
			t.Fatalf("SoftDeleteMessage root failed: %v", err)
		}
		if !threadDeleted {
			t.Fatalf("expected threadDeleted=true for root message deletion")
		}
		if !fake.sawQuery(`UPDATE "public"."CommentThread"`, `"DeletedAt"`) {
			t.Fatalf("expected CommentThread soft-delete query when deleting root message")
		}
	})

	t.Run("missing message returns ErrCommentMessageNotFound", func(t *testing.T) {
		db, fake := newFakeDB(t)
		r := &CommentThreadRepository{db: db}
		fake.on(`FROM "public"."CommentMessage"`, []string{"Id"})

		_, err := r.SoftDeleteMessage(ctx, "missing")
		if !errors.Is(err, ErrCommentMessageNotFound) {
			t.Fatalf("expected ErrCommentMessageNotFound, got %v", err)
		}
	})
}
