//! Golden-fixture tests: every type in `crush_supervisor::proto` must
//! deserialize the Go-marshaled fixture and re-serialize to the same
//! JSON value (key order-insensitive comparison via `serde_json::Value`
//! equality, per the Task 3 brief).
//!
//! Fixtures are produced by Go itself — run
//! `go test ./internal/proto/ -run TestGoldenExport` to regenerate them.
//! The fixtures cover both full and minimal (omitempty-heavy) shapes so
//! key presence/absence parity is pinned in both directions.

use std::path::PathBuf;

use crush_supervisor::proto::{
    AgentEvent, AgentInfo, AgentMessage, ContentPart, CreateMessageParams, CurrentSession, Error,
    HostContext, Message, RunComplete, ServerControl, Session, ShellCommandRequest,
    ShellCommandResponse, VersionInfo, Workspace,
};
use serde::de::DeserializeOwned;
use serde_json::Value;

fn fixture(name: &str) -> String {
    let path = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("tests/fixtures")
        .join(name);
    std::fs::read_to_string(&path)
        .unwrap_or_else(|e| panic!("read fixture {}: {e}", path.display()))
}

fn golden_value(name: &str) -> Value {
    serde_json::from_str(&fixture(name)).unwrap_or_else(|e| panic!("parse fixture {name}: {e}"))
}

fn roundtrip<T>(name: &str)
where
    T: DeserializeOwned + serde::Serialize,
{
    let want = golden_value(name);
    let decoded: T =
        serde_json::from_value(want.clone()).unwrap_or_else(|e| panic!("decode {name}: {e}"));
    let got = serde_json::to_value(&decoded).unwrap_or_else(|e| panic!("encode {name}: {e}"));
    assert_eq!(
        canonical(&got),
        canonical(&want),
        "roundtrip mismatch for {name}"
    );
}

/// Normalizes numbers for comparison: Go prints whole floats without a
/// fractional part (`3`) while serde prints `3.0`; both are the same
/// JSON number to a Go reader, so map integral floats to i64 before
/// comparing. Everything else (key sets, strings, structure) must
/// match exactly.
fn canonical(value: &Value) -> Value {
    match value {
        Value::Number(n) => match n.as_f64() {
            Some(f) if f.fract() == 0.0 && f.abs() < 9_007_199_254_740_992.0 => {
                Value::Number((f as i64).into())
            }
            _ => Value::Number(n.clone()),
        },
        Value::Array(items) => Value::Array(items.iter().map(canonical).collect()),
        Value::Object(map) => {
            Value::Object(map.iter().map(|(k, v)| (k.clone(), canonical(v))).collect())
        }
        other => other.clone(),
    }
}

#[test]
fn version_info_roundtrips() {
    roundtrip::<VersionInfo>("version_info.golden.json");
}

#[test]
fn version_info_supervisor_identity_is_additive_and_optional() {
    // A Go-shaped payload without the key decodes, serializes back
    // without it, and the additive identity validates per Task 7's
    // accepted rule shape.
    let text = r#"{"version":"1.2.3","commit":"c","build_id":"b","go_version":"go1.27.4","platform":"linux/arm64"}"#;
    let info: VersionInfo = serde_json::from_str(text).expect("decode go-shaped version info");
    assert!(info.supervisor.is_none());
    let out = serde_json::to_value(&info).expect("encode");
    assert!(
        out.get("supervisor").is_none(),
        "absent supervisor stays absent"
    );

    let text = r#"{"version":"1.2.3","commit":"c","build_id":"b","go_version":"go1.27.4","platform":"linux/arm64","supervisor":{"name":"crush-supervisor","version":"0.1.0","build_id":"b","protocol":1}}"#;
    let info: VersionInfo = serde_json::from_str(text).expect("decode supervisor version info");
    let identity = info.supervisor.as_ref().expect("identity present");
    assert_eq!(identity.name, "crush-supervisor");
    assert_eq!(identity.protocol, 1);
    assert_eq!(
        serde_json::to_value(&info).expect("encode"),
        serde_json::from_str::<Value>(text).expect("parse")
    );
}

#[test]
fn server_control_roundtrips() {
    roundtrip::<ServerControl>("server_control.golden.json");
}

#[test]
fn error_roundtrips() {
    roundtrip::<Error>("error.golden.json");
}

#[test]
fn current_session_roundtrips() {
    roundtrip::<CurrentSession>("current_session.golden.json");
}

#[test]
fn host_context_roundtrips_and_omits_empty() {
    roundtrip::<HostContext>("host_context.golden.json");

    let empty = HostContext::default();
    assert_eq!(
        serde_json::to_value(&empty).expect("encode"),
        Value::Object(Default::default())
    );
}

#[test]
fn session_roundtrips() {
    roundtrip::<Session>("session.golden.json");
}

#[test]
fn shell_command_request_response_roundtrip() {
    roundtrip::<ShellCommandRequest>("shell_command_request.golden.json");
    roundtrip::<ShellCommandResponse>("shell_command_response.golden.json");
}

#[test]
fn run_complete_roundtrips_full_and_error_shapes() {
    roundtrip::<RunComplete>("run_complete.golden.json");
    roundtrip::<RunComplete>("run_complete_error.golden.json");
}

#[test]
fn message_roundtrips_with_all_part_variants() {
    roundtrip::<Message>("message.golden.json");

    // Discriminator shapes asserted per variant: every part entry is
    // exactly {"type": <tag>, "data": <payload>} with Go's tag spellings.
    let msg: Message =
        serde_json::from_str(&fixture("message.golden.json")).expect("decode message");
    let encoded = serde_json::to_value(&msg).expect("encode message");
    let parts = encoded
        .get("parts")
        .and_then(Value::as_array)
        .expect("parts array");
    let tags: Vec<&str> = parts
        .iter()
        .map(|p| p.get("type").and_then(Value::as_str).unwrap_or_default())
        .collect();
    assert_eq!(
        tags,
        [
            "text",
            "reasoning",
            "tool_call",
            "tool_result",
            "finish",
            "image_url",
            "binary",
            "shell_command",
            "sub_agent_report"
        ]
    );
    for part in parts {
        let keys: Vec<&str> = part
            .as_object()
            .expect("part object")
            .keys()
            .map(String::as_str)
            .collect();
        assert_eq!(
            keys.len(),
            2,
            "wrapper must have exactly type+data: {keys:?}"
        );
        assert!(keys.contains(&"type") && keys.contains(&"data"));
    }
    // Untouched field carries Go's untagged field names verbatim.
    let binary = parts[6].get("data").expect("binary data");
    assert!(binary.get("Path").is_some());
    assert!(binary.get("MIMEType").is_some());
    assert_eq!(binary.get("Data").and_then(Value::as_str), Some("AQID"));
}

#[test]
fn message_parts_default_to_empty_array() {
    roundtrip::<Message>("message_no_parts.golden.json");

    let msg: Message =
        serde_json::from_str(&fixture("message_no_parts.golden.json")).expect("decode");
    assert!(msg.parts.is_empty());
    let encoded = serde_json::to_value(&msg).expect("encode");
    assert_eq!(
        encoded.get("parts").and_then(Value::as_array).map(Vec::len),
        Some(0)
    );
}

#[test]
fn message_unknown_part_type_is_skipped_like_go() {
    // Mirrors Go's TestMessageUnmarshalSkipsUnknownPartType.
    let text = r#"{"id":"m-1","role":"assistant","session_id":"s-1","parts":[{"type":"text","data":{"text":"hello"}},{"type":"future_widget","data":{"blob":"x"}}],"model":"","provider":"","created_at":0,"updated_at":0}"#;
    let msg: Message = serde_json::from_str(text).expect("decode skips unknown part");
    assert_eq!(msg.parts.len(), 1);
    match &msg.parts[0] {
        ContentPart::Text(text) => assert_eq!(text.text, "hello"),
        other => panic!("expected text part, got {other:?}"),
    }
}

#[test]
fn create_message_params_roundtrips_bare_parts() {
    roundtrip::<CreateMessageParams>("create_message_params.golden.json");
}

#[test]
fn agent_message_roundtrips_with_base64_attachment() {
    roundtrip::<AgentMessage>("agent_message.golden.json");

    let msg: AgentMessage =
        serde_json::from_str(&fixture("agent_message.golden.json")).expect("decode");
    assert_eq!(msg.attachments[0].content, vec![1, 2, 3]);
}

#[test]
fn agent_event_roundtrips_with_retry_fields() {
    roundtrip::<AgentEvent>("agent_event.golden.json");

    let event: AgentEvent =
        serde_json::from_str(&fixture("agent_event.golden.json")).expect("decode");
    assert_eq!(event.event_type, "agent_retry");
    assert_eq!(event.retry_attempt, 2);
    assert_eq!(event.retry_next, 1_700_000_000_000);
    assert_eq!(event.error.as_deref(), Some("boom"));
}

#[test]
fn agent_info_roundtrips_full_and_minimal() {
    roundtrip::<AgentInfo>("agent_info.golden.json");
    roundtrip::<AgentInfo>("agent_info_minimal.golden.json");

    // Minimal shape pins omitzero: no options/type keys at all.
    let info: AgentInfo =
        serde_json::from_str(&fixture("agent_info_minimal.golden.json")).expect("decode");
    let encoded = serde_json::to_value(&info).expect("encode");
    let model = encoded.get("model").expect("model");
    assert!(model.get("options").is_none(), "zero options omitted");
    assert!(model.get("type").is_none(), "empty model type omitted");
}

#[test]
fn workspace_roundtrips_with_agents_and_config() {
    roundtrip::<Workspace>("workspace.golden.json");

    let ws: Workspace = serde_json::from_str(&fixture("workspace.golden.json")).expect("decode");
    let coder = ws
        .agents
        .as_ref()
        .expect("agents present")
        .get("coder")
        .expect("coder agent");
    assert_eq!(coder.id, "coder");
    assert_eq!(coder.model, "large");
    assert_eq!(coder.allowed_tools, ["shell", "edit"]);
    assert!(ws.config.is_some(), "config snapshot carried opaquely");
}
