package sdk

import (
	"testing"
)

func TestDecodeEvent(t *testing.T) {
	t.Parallel()
	msg := `{"type":"message","payload":{"type":"updated","payload":{
		"id":"m1","session_id":"s1","role":"assistant","model":"m","provider":"p",
		"parts":[
			{"type":"reasoning","data":{"thinking":"hmm"}},
			{"type":"text","data":{"text":"hello"}},
			{"type":"text","data":{"text":" hidden","hidden":true}},
			{"type":"tool_call","data":{"id":"t1","name":"bash","input":"{}","finished":true}},
			{"type":"tool_result","data":{"tool_call_id":"t1","name":"bash","content":"ok"}},
			{"type":"hologram","data":{"x":1}},
			{"type":"finish","data":{"reason":"end_turn","time":1}}
		]}}}`
	ev, err := decodeEvent([]byte(msg))
	if err != nil {
		t.Fatal(err)
	}
	m, ok := ev.(MessageEvent)
	if !ok || m.Kind != Updated || m.Message.ID != "m1" || m.Message.Role != RoleAssistant {
		t.Fatalf("got %#v", ev)
	}
	if got := m.Message.Text(); got != "hello" {
		t.Errorf("Text() = %q, want %q", got, "hello")
	}
	if f, ok := m.Message.Finished(); !ok || f.Reason != FinishReasonEndTurn {
		t.Errorf("Finished() = %v, %v", f, ok)
	}
	if len(m.Message.Parts) != 7 {
		t.Fatalf("got %d parts, want 7", len(m.Message.Parts))
	}
	if u, ok := m.Message.Parts[5].(UnknownPart); !ok || u.Type != "hologram" {
		t.Errorf("unknown part decoded as %#v", m.Message.Parts[5])
	}
	if tc, ok := m.Message.Parts[3].(ToolCallPart); !ok || tc.Name != "bash" || !tc.Finished {
		t.Errorf("tool call decoded as %#v", m.Message.Parts[3])
	}

	cases := map[string]Event{
		`{"type":"run_complete","payload":{"type":"created","payload":{"session_id":"s","run_id":"r","text":"t"}}}`:      RunCompleteEvent{SessionID: "s", RunID: "r", Text: "t"},
		`{"type":"agent_event","payload":{"type":"created","payload":{"type":"error","error":"boom","session_id":"s"}}}`: AgentErrorEvent{SessionID: "s", Message: "boom"},
		`{"type":"tool_progress","payload":{"type":"created","payload":{"session_id":"s","output":"o"}}}`:                ToolProgressEvent{SessionID: "s", Output: "o"},
	}
	for in, want := range cases {
		got, err := decodeEvent([]byte(in))
		if err != nil || got != want {
			t.Errorf("decodeEvent(%s) = %#v, %v; want %#v", in, got, err, want)
		}
	}

	ev, err = decodeEvent([]byte(`{"type":"teleport","payload":{"type":"created","payload":{}}}`))
	if u, ok := ev.(UnknownEvent); err != nil || !ok || u.Type != "teleport" {
		t.Errorf("unknown event decoded as %#v, %v", ev, err)
	}
	// A non-error agent event is not modeled.
	ev, _ = decodeEvent([]byte(`{"type":"agent_event","payload":{"type":"created","payload":{"type":"summarize"}}}`))
	if _, ok := ev.(UnknownEvent); !ok {
		t.Errorf("summarize agent event decoded as %#v", ev)
	}

	// The notification Crush sends as it raises a request resolves nothing.
	ev, _ = decodeEvent([]byte(`{"type":"permission_notification","payload":{"type":"created","payload":{"session_id":"s","tool_call_id":"t"}}}`))
	if _, ok := ev.(UnknownEvent); !ok {
		t.Errorf("unresolved permission notification decoded as %#v", ev)
	}
	ev, _ = decodeEvent([]byte(`{"type":"permission_notification","payload":{"type":"created","payload":{"tool_call_id":"t","cancelled":true}}}`))
	if e, ok := ev.(PermissionResolvedEvent); !ok || !e.Cancelled {
		t.Errorf("cancelled permission notification decoded as %#v", ev)
	}

	// A part that does not decode is kept as unknown, with the rest.
	ev, err = decodeEvent([]byte(`{"type":"message","payload":{"type":"updated","payload":{"id":"m","parts":[{"type":"text","data":{"text":7}},{"type":"text","data":{"text":"ok"}}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if m := ev.(MessageEvent).Message; len(m.Parts) != 2 || m.Text() != "ok" {
		t.Errorf("message with a bad part decoded as %#v", m)
	} else if u, ok := m.Parts[0].(UnknownPart); !ok || u.Type != "text" {
		t.Errorf("bad part decoded as %#v", m.Parts[0])
	}
}
