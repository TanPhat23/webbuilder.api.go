package entity

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	domainEntity "my-go-app/internal/realtime/domain/entity"
)

func TestHubProjectChannelFanoutAcrossPageRooms(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	hub := NewHub(ctx, &wg, 16, rdb, quietLogger())
	defer func() {
		cancel()
		wg.Wait()
	}()

	u1 := &domainEntity.User{ID: "u1"}
	u2 := &domainEntity.User{ID: "u2"}
	u3 := &domainEntity.User{ID: "u3"}

	cPage1 := NewClient(nil, "p1", u1)
	cPage2 := NewClient(nil, "p1", u2)
	cPage2.SetPageID("pg2")
	cOther := NewClient(nil, "p2", u3)
	cOther.SetPageID("pg1")

	for _, c := range []*Client{cPage1, cPage2, cOther} {
		_, _ = c.openSend(16)
		if err := hub.Register(ctx, c); err != nil {
			t.Fatalf("register %s failed: %v", c.RoomID(), err)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if n, _ := rdb.PubSubNumPat(ctx).Result(); n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := PublishProjectEvent(ctx, rdb, "p1", "pg2", domainEntity.TypeCommentThreadCreated, map[string]any{"threadId": "t-1"}); err != nil {
		t.Fatal(err)
	}

	for _, c := range []*Client{cPage1, cPage2} {
		select {
		case got := <-c.send:
			var msg domainEntity.Message
			if err := json.Unmarshal(got, &msg); err != nil {
				t.Fatal(err)
			}
			if msg.Type != domainEntity.TypeCommentThreadCreated || msg.ProjectID != "p1" {
				t.Fatalf("unexpected message: %+v", msg)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for project comment broadcast on room %s", c.RoomID())
		}
	}

	select {
	case extra := <-cOther.send:
		t.Fatalf("unrelated project p2 should not receive broadcast, got %s", string(extra))
	case <-time.After(80 * time.Millisecond):
	}
}
