package handlers

import (
	"context"
	"testing"

	wsentity "my-go-app/internal/realtime/delivery/ws/entity"
	domainEntity "my-go-app/internal/realtime/domain/entity"
)

func TestDispatchRejectsClientCommentMessages(t *testing.T) {
	h := &Handler{handlers: make(map[domainEntity.MessageType]MessageHandler)}
	h.registerMessageRoutes()

	client := wsentity.NewClient(nil, "proj-1", &domainEntity.User{ID: "u-editor"})
	client.SetReadOnly(false)

	for _, typ := range []domainEntity.MessageType{
		domainEntity.TypeCommentThreadCreated,
		domainEntity.TypeCommentThreadUpdated,
		domainEntity.TypeCommentThreadDeleted,
		domainEntity.TypeCommentMessageCreated,
		domainEntity.TypeCommentMessageUpdated,
		domainEntity.TypeCommentMessageDeleted,
	} {
		err := h.dispatchMessage(context.Background(), client, domainEntity.Message{Type: typ})
		if err == nil {
			t.Fatalf("expected error for client-sent %s", typ)
		}
	}
}
