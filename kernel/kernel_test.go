package kernel

import (
	"encoding/json"
	"testing"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
)

func TestEncodeEventTranslatesMessagesAndFiltersUnrelatedEvents(t *testing.T) {
	msg := message.Message{
		ID:        "m1",
		Role:      message.Assistant,
		SessionID: "s1",
		Parts:     []message.ContentPart{message.TextContent{Text: "hello"}},
	}
	enc, ok := encodeEvent(pubsub.Event[message.Message]{Type: pubsub.CreatedEvent, Payload: msg})
	if !ok {
		t.Fatal("message event was filtered")
	}
	var ke KernelEvent
	if err := json.Unmarshal(enc.Data, &ke); err != nil {
		t.Fatal(err)
	}
	if ke.Type != EventMessage || ke.SessionID != "s1" {
		t.Fatalf("event = %+v", ke)
	}
	var got Message
	if err := json.Unmarshal(ke.Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.Role != "assistant" || got.Content != "hello" {
		t.Fatalf("message payload = %+v", got)
	}

	if _, ok := encodeEvent(pubsub.Event[permission.PermissionRequest]{
		Type:    pubsub.CreatedEvent,
		Payload: permission.PermissionRequest{ID: "p1"},
	}); ok {
		t.Fatal("permission events must go through PromptObserver, not the event sink")
	}
}
