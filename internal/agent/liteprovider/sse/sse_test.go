//go:build liteprovider

package sse

import (
	"io"
	"reflect"
	"strings"
	"testing"
)

type oneByteReader struct {
	r io.Reader
}

func (o *oneByteReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}

func decodeAll(t *testing.T, r io.Reader) []Event {
	t.Helper()
	dec := NewDecoder(r)
	var events []Event
	for {
		ev, err := dec.Next()
		if err == io.EOF {
			return events
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		events = append(events, ev)
	}
}

func TestByteAtATimeMatchesSingleShot(t *testing.T) {
	t.Parallel()

	input := "event: message\nid: 1\ndata: hello\ndata: world\nretry: 1000\n\n" +
		": comment\ndata: second\n\n" +
		"data: final\r\n\r\n"

	want := decodeAll(t, strings.NewReader(input))
	got := decodeAll(t, &oneByteReader{r: strings.NewReader(input)})

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("byte-at-a-time events differ\n got: %#v\nwant: %#v", got, want)
	}
	if len(want) != 3 {
		t.Fatalf("expected 3 events, got %d: %#v", len(want), want)
	}
}

func TestCRLF(t *testing.T) {
	t.Parallel()

	events := decodeAll(t, strings.NewReader("event: ping\r\ndata: one\r\ndata: two\r\n\r\n"))
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	ev := events[0]
	if ev.Type != "ping" {
		t.Errorf("Type = %q, want %q", ev.Type, "ping")
	}
	if string(ev.Data) != "one\ntwo" {
		t.Errorf("Data = %q, want %q", ev.Data, "one\ntwo")
	}
}

func TestMultilineDataJoinedWithNewline(t *testing.T) {
	t.Parallel()

	events := decodeAll(t, strings.NewReader("data: a\ndata: b\ndata: c\n\n"))
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if string(events[0].Data) != "a\nb\nc" {
		t.Fatalf("Data = %q, want %q", events[0].Data, "a\nb\nc")
	}
}

func TestCommentsIgnored(t *testing.T) {
	t.Parallel()

	input := ": keep-alive\n:another\nevent: tick\ndata: payload\n\n: trailing comment\n"
	events := decodeAll(t, strings.NewReader(input))
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d: %#v", len(events), events)
	}
	if events[0].Type != "tick" || string(events[0].Data) != "payload" {
		t.Fatalf("unexpected event: %#v", events[0])
	}
}

func TestParseFields(t *testing.T) {
	t.Parallel()

	events := decodeAll(t, strings.NewReader("id: 42\nretry: 250\nevent: custom\ndata: value\n\n"))
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	ev := events[0]
	if ev.ID != "42" {
		t.Errorf("ID = %q, want %q", ev.ID, "42")
	}
	if ev.Retry != "250" {
		t.Errorf("Retry = %q, want %q", ev.Retry, "250")
	}
	if ev.Type != "custom" {
		t.Errorf("Type = %q, want %q", ev.Type, "custom")
	}
}

func TestEOFMidEventFlushes(t *testing.T) {
	t.Parallel()

	events := decodeAll(t, strings.NewReader("event: partial\ndata: value"))
	if len(events) != 1 {
		t.Fatalf("expected 1 flushed event, got %d: %#v", len(events), events)
	}
	if events[0].Type != "partial" || string(events[0].Data) != "value" {
		t.Fatalf("unexpected flushed event: %#v", events[0])
	}
}

func TestNextEOFAfterLastEvent(t *testing.T) {
	t.Parallel()

	dec := NewDecoder(strings.NewReader("data: only\n"))
	if _, err := dec.Next(); err != nil {
		t.Fatalf("first Next: %v", err)
	}
	if _, err := dec.Next(); err != io.EOF {
		t.Fatalf("second Next = %v, want io.EOF", err)
	}
}
