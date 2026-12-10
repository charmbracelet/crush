//! Wire types mirroring Go's `internal/proto` package.
//!
//! Every JSON tag here is copied verbatim from the Go structs (and every
//! golden fixture under `tests/fixtures/` was marshaled by Go itself —
//! see `internal/proto/golden_export_test.go`). Serialization presence
//! mirrors Go's `omitempty`: empty strings, false booleans, zero numbers and
//! empty slices/maps are omitted exactly where Go omits them, and always
//! emitted where Go always emits them.
//!
//! Two deliberate extensions over today's Go wire:
//! - [`VersionInfo::supervisor`] carries the Rust supervisor identity so a
//!   compatible supervisor is never mistaken for a stale Go server (Task 7).
//! - [`Workspace::agents`] serializes `config.Agent` definitions; Go's
//!   `Config.Agents` is `json:"-"` today, and the supervisor needs them.

use std::collections::BTreeMap;

use serde::{Deserialize, Deserializer, Serialize, Serializer};
use serde_json::Value;

/// Control command that asks the server to shut down. The Rust
/// supervisor applies the same idleness rules to both spellings once
/// the workspace registry lands (Task 5); until then the plain
/// spelling is accepted and the idle spelling declines.
pub const COMMAND_SHUTDOWN: &str = "shutdown";

/// Control command that asks the server to shut down only when idle.
pub const COMMAND_SHUTDOWN_IF_IDLE: &str = "shutdown_if_idle";

/// Wire protocol version the supervisor speaks. Task 7's Go handshake
/// accepts protocol 1 supervisors as compatible and never stale-kills
/// them; anything else is treated as a stale server as today.
pub const SUPERVISOR_PROTOCOL: u32 = 1;

fn str_is_empty(v: &str) -> bool {
    v.is_empty()
}

fn bool_is_false(v: &bool) -> bool {
    !*v
}

fn i64_is_zero(v: &i64) -> bool {
    *v == 0
}

fn f64_is_zero(v: &f64) -> bool {
    *v == 0.0
}

// --- base64 (standard alphabet, padded) -----------------------------------
// Go marshals []byte fields as base64 strings; serde would emit a JSON
// array of numbers for Vec<u8>, so Attachment.content and
// BinaryContent.Data go through this codec.

const B64_ALPHABET: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

fn b64_encode(data: &[u8]) -> String {
    let mut out = String::with_capacity(data.len().div_ceil(3) * 4);
    for chunk in data.chunks(3) {
        let b0 = u32::from(chunk[0]);
        let b1 = chunk.get(1).copied().map_or(0, u32::from);
        let b2 = chunk.get(2).copied().map_or(0, u32::from);
        let n = (b0 << 16) | (b1 << 8) | b2;
        out.push(B64_ALPHABET[(n >> 18) as usize & 63] as char);
        out.push(B64_ALPHABET[(n >> 12) as usize & 63] as char);
        out.push(if chunk.len() > 1 {
            B64_ALPHABET[(n >> 6) as usize & 63] as char
        } else {
            '='
        });
        out.push(if chunk.len() > 2 {
            B64_ALPHABET[n as usize & 63] as char
        } else {
            '='
        });
    }
    out
}

fn b64_val(c: u8) -> Result<u32, String> {
    match c {
        b'A'..=b'Z' => Ok(u32::from(c - b'A')),
        b'a'..=b'z' => Ok(u32::from(c - b'a') + 26),
        b'0'..=b'9' => Ok(u32::from(c - b'0') + 52),
        b'+' => Ok(62),
        b'/' => Ok(63),
        _ => Err(format!("invalid base64 character {:?}", c as char)),
    }
}

fn b64_decode(s: &str) -> Result<Vec<u8>, String> {
    let bytes = s.as_bytes();
    let mut vals: Vec<u32> = Vec::with_capacity(bytes.len());
    let mut padding = 0usize;
    for &c in bytes {
        if c == b'=' {
            padding += 1;
        } else {
            if padding > 0 {
                return Err("base64 data after padding".to_string());
            }
            vals.push(b64_val(c)?);
        }
    }
    if padding > 2 {
        return Err("invalid base64 padding".to_string());
    }
    match vals.len() % 4 {
        0 => {}
        1 => return Err("invalid base64 length".to_string()),
        rem => {
            // Tolerate missing padding the way Go's RawStdEncoding would
            // not, but unpadded tail groups are unambiguous.
            vals.resize(vals.len() + (4 - rem), 0);
        }
    }
    let mut out = Vec::with_capacity(vals.len() / 4 * 3);
    for quad in vals.chunks(4) {
        let n = (quad[0] << 18) | (quad[1] << 12) | (quad[2] << 6) | quad[3];
        out.push((n >> 16) as u8);
        out.push((n >> 8) as u8);
        out.push(n as u8);
    }
    for _ in 0..padding {
        out.pop();
    }
    Ok(out)
}

fn ser_b64_vec<S: Serializer>(v: &[u8], s: S) -> Result<S::Ok, S::Error> {
    s.serialize_str(&b64_encode(v))
}

fn de_b64_vec<'de, D: Deserializer<'de>>(d: D) -> Result<Vec<u8>, D::Error> {
    // Go emits `null` for a nil []byte field; decode that (and a
    // missing value) as empty rather than failing the whole part —
    // a failed part decode otherwise silently drops the message.
    let text = Option::<String>::deserialize(d)?;
    match text {
        None => Ok(Vec::new()),
        Some(text) => b64_decode(&text).map_err(serde::de::Error::custom),
    }
}

// --- VersionInfo -----------------------------------------------------------

/// Additive supervisor identity on [`VersionInfo`]. Old clients ignore
/// the unknown key; Task 7's Go handshake accepts `protocol == 1`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct SupervisorIdentity {
    pub name: String,
    pub version: String,
    pub build_id: String,
    pub protocol: u32,
}

/// Version information reported by `GET /v1/version`. Field names and
/// presence mirror the Go `proto.VersionInfo` exactly (the supervisor
/// key is additive and omitted when absent, as old Go servers omit it).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct VersionInfo {
    pub version: String,
    pub commit: String,
    pub build_id: String,
    pub go_version: String,
    pub platform: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub supervisor: Option<SupervisorIdentity>,
}

impl VersionInfo {
    /// The version information this build reports. `go_version` carries
    /// the Rust compiler version for wire compatibility; `platform`
    /// uses Go's GOOS/GOARCH spellings.
    pub fn current() -> Self {
        VersionInfo {
            version: env!("CARGO_PKG_VERSION").to_string(),
            commit: option_env!("CRUSH_COMMIT").unwrap_or_default().to_string(),
            build_id: option_env!("CRUSH_BUILD_ID")
                .unwrap_or_default()
                .to_string(),
            go_version: env!("RUSTC_VERSION").to_string(),
            platform: platform(),
            supervisor: Some(supervisor_identity()),
        }
    }
}

/// The identity this supervisor build reports on `/v1/version`.
pub fn supervisor_identity() -> SupervisorIdentity {
    SupervisorIdentity {
        name: "crush-supervisor".to_string(),
        version: env!("CARGO_PKG_VERSION").to_string(),
        build_id: option_env!("CRUSH_BUILD_ID")
            .unwrap_or_default()
            .to_string(),
        protocol: SUPERVISOR_PROTOCOL,
    }
}

fn platform() -> String {
    let arch = match std::env::consts::ARCH {
        "aarch64" => "arm64",
        "x86_64" => "amd64",
        other => other,
    };
    format!("{}/{arch}", std::env::consts::OS)
}

// --- small wire types -------------------------------------------------------

/// Error response body shared by every JSON error. Mirrors the Go
/// `proto.Error` shape.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Error {
    pub message: String,
}

/// Server control request accepted by `POST /v1/control`. Mirrors the
/// Go `proto.ServerControl` shape.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ServerControl {
    #[serde(default)]
    pub command: String,
}

/// Published whenever the workspace's configuration is mutated by a
/// backend operation. Mirrors Go `proto.ConfigChanged`.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ConfigChanged {
    pub workspace_id: String,
}

/// Per-client current-session report. Mirrors Go `proto.CurrentSession`.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct CurrentSession {
    pub session_id: String,
}

/// What the application hosting Crush has in view. Mirrors Go
/// `proto.HostContext`; every field is omitempty there.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct HostContext {
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub open_files: Vec<String>,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub active_file: String,
    #[serde(default, skip_serializing_if = "i64_is_zero")]
    pub line: i64,
}

/// Direct shell command request (bang mode). Mirrors Go
/// `proto.ShellCommandRequest`.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ShellCommandRequest {
    pub session_id: String,
    pub command: String,
    #[serde(default, skip_serializing_if = "i64_is_zero")]
    pub term_width: i64,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub is_first_message: bool,
}

/// Result of a direct shell command. Mirrors Go
/// `proto.ShellCommandResponse`.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ShellCommandResponse {
    pub output: String,
    pub exit_code: i64,
}

/// Authoritative end-of-run signal, emitted exactly once per top-level
/// turn. Mirrors Go `proto.RunComplete`.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct RunComplete {
    pub session_id: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub run_id: String,
    pub message_id: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub text: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub error: String,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub cancelled: bool,
}

// --- Session ----------------------------------------------------------------

/// A session in the proto layer. Mirrors Go `proto.Session`; `is_busy`
/// and `attached_clients` are computed on read by the handlers, exactly
/// as in Go.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct Session {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub parent_session_id: String,
    pub title: String,
    #[serde(default)]
    pub message_count: i64,
    #[serde(default)]
    pub prompt_tokens: i64,
    #[serde(default)]
    pub completion_tokens: i64,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub estimated_usage: bool,
    #[serde(default)]
    pub summary_message_id: String,
    #[serde(default)]
    pub cost: f64,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub channel: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub directory: String,
    #[serde(default)]
    pub created_at: i64,
    #[serde(default)]
    pub updated_at: i64,
    #[serde(default)]
    pub is_busy: bool,
    #[serde(default)]
    pub attached_clients: i64,
}

/// Skill discovery state on the wire. Mirrors Go `proto.SkillState`
/// (`state` is the `SkillDiscoveryState` int: 0 normal, 1 error).
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct SkillState {
    pub name: String,
    pub path: String,
    #[serde(default)]
    pub state: i64,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub error: String,
}

// --- AgentDef (config.Agent public JSON fields) ------------------------------

/// One agent definition, mirroring the public JSON fields of Go
/// `config.Agent`. Fields Go tags `json:"-"` (mode, source path, system
/// prompt, model selection/effort) are not on the wire and not here.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct AgentDef {
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub id: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub name: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub description: String,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub disabled: bool,
    /// Selected model type ("large"/"small"); required in Go, emitted
    /// even when empty here for parity with Go's non-omitempty tag.
    #[serde(default)]
    pub model: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub allowed_tools: Vec<String>,
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub allowed_mcp: BTreeMap<String, Vec<String>>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub context_paths: Vec<String>,
}

// --- Workspace ----------------------------------------------------------------

/// A running workspace with its associated resources and state. Mirrors
/// Go `proto.Workspace`, plus the additive `agents` map described at the
/// top of this module. `config` stays an opaque JSON value: Task 5's
/// config sync treats the snapshot opaquely with typed accessors for the
/// keys it needs, and Go's `*config.Config` marshaling (omitempty maps,
/// omitzero tools, csync providers) is not re-modeled here.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct Workspace {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub path: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub permission_mode: String,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub debug: bool,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub data_dir: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub version: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub client_id: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub config: Option<Value>,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub should_onboard: bool,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub env: Vec<String>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub channels: Vec<String>,
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub prompts: BTreeMap<String, String>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub skills: Vec<SkillState>,
    /// Agent definitions keyed by agent id. New field vs Go (`agents`
    /// is not sent by Go today); omitted when absent.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub agents: Option<BTreeMap<String, AgentDef>>,
}

// --- Content parts -------------------------------------------------------------

#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct TextContent {
    pub text: String,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub hidden: bool,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ReasoningContent {
    pub thinking: String,
    pub signature: String,
    #[serde(default, skip_serializing_if = "i64_is_zero")]
    pub started_at: i64,
    #[serde(default, skip_serializing_if = "i64_is_zero")]
    pub finished_at: i64,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ImageURLContent {
    pub url: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub detail: String,
}

/// Binary data part. The Go struct carries no JSON tags, so the wire
/// keys are the Go field names verbatim (`Path`, `MIMEType`, `Data`),
/// and `Data` is base64 like every Go `[]byte`.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct BinaryContent {
    #[serde(rename = "Path", default)]
    pub path: String,
    #[serde(rename = "MIMEType", default)]
    pub mime_type: String,
    #[serde(
        rename = "Data",
        default,
        serialize_with = "ser_b64_vec",
        deserialize_with = "de_b64_vec"
    )]
    pub data: Vec<u8>,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ToolCall {
    pub id: String,
    pub name: String,
    pub input: String,
    #[serde(default, rename = "type", skip_serializing_if = "str_is_empty")]
    pub call_type: String,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub finished: bool,
    /// When the call first appeared, in Unix milliseconds.
    #[serde(default, skip_serializing_if = "i64_is_zero")]
    pub started_at_ms: i64,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ToolResult {
    pub tool_call_id: String,
    pub name: String,
    pub content: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub data: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub mime_type: String,
    pub metadata: String,
    pub is_error: bool,
    /// When this reply was recorded, in Unix milliseconds.
    #[serde(default, skip_serializing_if = "i64_is_zero")]
    pub finished_at_ms: i64,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Finish {
    /// Finish reason ("end_turn", "max_tokens", "tool_use", "canceled",
    /// "error", "content_filter", "unknown"). Kept a plain string: Go's
    /// `FinishReason` unmarshaler accepts any value verbatim.
    pub reason: String,
    pub time: i64,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub message: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub details: String,
}

/// Bang-mode shell command and its output stored in a message.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ShellCommand {
    pub command: String,
    pub output: String,
    pub exit_code: i64,
}

/// Result a detached subagent reported back.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct SubAgentReport {
    pub label: String,
    pub output: String,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub failed: bool,
    /// Provider/model, for display.
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub model: String,
}

/// One content part of a message. Serializes exactly like Go's
/// `MarshalParts` wrapper: `{"type": <tag>, "data": <payload>}` with
/// tags `text`, `reasoning`, `tool_call`, `tool_result`, `finish`,
/// `image_url`, `binary`, `shell_command`, `sub_agent_report`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(tag = "type", content = "data", rename_all = "snake_case")]
pub enum ContentPart {
    Text(TextContent),
    Reasoning(ReasoningContent),
    ToolCall(ToolCall),
    ToolResult(ToolResult),
    Finish(Finish),
    ImageUrl(ImageURLContent),
    Binary(BinaryContent),
    ShellCommand(ShellCommand),
    SubAgentReport(SubAgentReport),
}

impl Default for ContentPart {
    fn default() -> Self {
        ContentPart::Text(TextContent::default())
    }
}

const KNOWN_PART_TYPES: [&str; 9] = [
    "text",
    "reasoning",
    "tool_call",
    "tool_result",
    "finish",
    "image_url",
    "binary",
    "shell_command",
    "sub_agent_report",
];

/// Deserializes `Message.parts`, skipping part types this build does
/// not know — exactly Go's `UnmarshalParts` behavior (a part added by a
/// newer server must not fail the whole message decode).
fn de_message_parts<'de, D: Deserializer<'de>>(d: D) -> Result<Vec<ContentPart>, D::Error> {
    let raw = Vec::<Value>::deserialize(d)?;
    let mut parts = Vec::with_capacity(raw.len());
    for value in raw {
        let known = value
            .get("type")
            .and_then(Value::as_str)
            .is_some_and(|t| KNOWN_PART_TYPES.contains(&t));
        if known {
            parts.push(serde_json::from_value(value).map_err(serde::de::Error::custom)?);
        }
    }
    Ok(parts)
}

/// Serializes `CreateMessageParams.parts` the way Go does: parts are a
/// bare `[]ContentPart` interface slice there, so each part marshals as
/// its payload object with no `{type, data}` wrapper (the concrete
/// struct's own fields). Go cannot unmarshal that shape back into
/// parts at all; the Rust deserializer below infers variants from the
/// payload keys so values this supervisor constructs round-trip.
fn ser_bare_parts<S: Serializer>(parts: &[ContentPart], serializer: S) -> Result<S::Ok, S::Error> {
    let bare: Vec<Value> = parts
        .iter()
        .map(|part| {
            serde_json::to_value(part)
                .ok()
                .and_then(|v| v.get("data").cloned())
                .unwrap_or(Value::Null)
        })
        .collect();
    bare.serialize(serializer)
}

fn bare_to_part(value: Value) -> Option<ContentPart> {
    let obj = value.as_object()?;
    let has = |key: &str| obj.contains_key(key);
    if has("Path") || has("MIMEType") || has("Data") {
        serde_json::from_value::<BinaryContent>(value)
            .ok()
            .map(ContentPart::Binary)
    } else if has("tool_call_id") {
        serde_json::from_value::<ToolResult>(value)
            .ok()
            .map(ContentPart::ToolResult)
    } else if has("thinking") {
        serde_json::from_value::<ReasoningContent>(value)
            .ok()
            .map(ContentPart::Reasoning)
    } else if has("url") {
        serde_json::from_value::<ImageURLContent>(value)
            .ok()
            .map(ContentPart::ImageUrl)
    } else if has("command") {
        serde_json::from_value::<ShellCommand>(value)
            .ok()
            .map(ContentPart::ShellCommand)
    } else if has("label") {
        serde_json::from_value::<SubAgentReport>(value)
            .ok()
            .map(ContentPart::SubAgentReport)
    } else if has("reason") {
        serde_json::from_value::<Finish>(value)
            .ok()
            .map(ContentPart::Finish)
    } else if has("id") {
        serde_json::from_value::<ToolCall>(value)
            .ok()
            .map(ContentPart::ToolCall)
    } else if has("text") {
        serde_json::from_value::<TextContent>(value)
            .ok()
            .map(ContentPart::Text)
    } else {
        None
    }
}

fn de_bare_parts<'de, D: Deserializer<'de>>(d: D) -> Result<Vec<ContentPart>, D::Error> {
    let raw = Vec::<Value>::deserialize(d)?;
    // Uninferable payloads are skipped, in the same fail-soft spirit as
    // Go's UnmarshalParts: one foreign part must not sink the message.
    Ok(raw.into_iter().filter_map(bare_to_part).collect())
}

/// Message in the proto layer. Mirrors Go `proto.Message`; the custom
/// Go marshaler wraps parts as `{type, data}` and always emits `parts`
/// (possibly `[]`), which the field attributes below reproduce.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct Message {
    pub id: String,
    /// Role ("assistant", "user", "system", "tool"). Plain string: Go's
    /// `MessageRole` unmarshaler accepts any value verbatim.
    pub role: String,
    pub session_id: String,
    #[serde(default, deserialize_with = "de_message_parts")]
    pub parts: Vec<ContentPart>,
    pub model: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub model_name: String,
    pub provider: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub prism_model_id: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub prism_model_name: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub prism_hypercredit_savings: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub prism_dollar_savings: Option<f64>,
    #[serde(default)]
    pub created_at: i64,
    #[serde(default)]
    pub updated_at: i64,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub is_summary_message: bool,
}

/// Parameters for creating a message. Mirrors Go `proto.CreateMessageParams`;
/// see [`ser_bare_parts`] for the bare (wrapper-less) parts encoding.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct CreateMessageParams {
    pub role: String,
    #[serde(
        default,
        serialize_with = "ser_bare_parts",
        deserialize_with = "de_bare_parts"
    )]
    pub parts: Vec<ContentPart>,
    pub model: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub model_name: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub provider: String,
}

/// File attachment on an agent message. Mirrors Go `proto.Attachment`:
/// `content` is base64 (Go's custom marshaler) under every circumstance.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Attachment {
    pub file_path: String,
    pub file_name: String,
    pub mime_type: String,
    #[serde(
        default,
        serialize_with = "ser_b64_vec",
        deserialize_with = "de_b64_vec"
    )]
    pub content: Vec<u8>,
}

/// Message sent to the agent. Mirrors Go `proto.AgentMessage`. Channel
/// origin is deliberately absent, exactly as in Go: a client must never
/// mark its own turn channel-originated.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct AgentMessage {
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub hidden_user_message: bool,
    pub session_id: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub run_id: String,
    pub prompt: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub attachments: Vec<Attachment>,
}

// --- AgentInfo (catwalk.Model + config.SelectedModel mirrors) ----------------

#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct Pricing {
    pub input: f64,
    pub output: f64,
    #[serde(default, skip_serializing_if = "f64_is_zero")]
    pub cache_create: f64,
    #[serde(default, skip_serializing_if = "f64_is_zero")]
    pub cache_hit: f64,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct EffortLevel {
    pub value: String,
    pub display: String,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Reasoning {
    pub thinking: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub effort_levels: Vec<EffortLevel>,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub default_effort_level: String,
}

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Capabilities {
    pub vision: bool,
    pub audio: bool,
}

/// Catwalk model options. All fields optional in Go; the enclosing
/// `options` key is `omitzero`, so an all-default value is omitted.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct ModelOptions {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub temperature: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub top_p: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub top_k: Option<i64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub frequency_penalty: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub presence_penalty: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub provider_options: Option<BTreeMap<String, Value>>,
}

impl ModelOptions {
    fn is_zero(&self) -> bool {
        self == &ModelOptions::default()
    }
}

/// Mirrors Go catwalk `Model`, the model object inside `AgentInfo`.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct Model {
    pub id: String,
    #[serde(default, rename = "type", skip_serializing_if = "str_is_empty")]
    pub model_type: String,
    pub name: String,
    #[serde(default)]
    pub pricing: Pricing,
    #[serde(default)]
    pub context_window: i64,
    #[serde(default)]
    pub default_max_tokens: i64,
    #[serde(default)]
    pub reasoning: Reasoning,
    #[serde(default)]
    pub capabilities: Capabilities,
    #[serde(default, skip_serializing_if = "i64_is_zero")]
    pub max_attachments: i64,
    /// `omitzero` in Go: dropped entirely when zero.
    #[serde(default, skip_serializing_if = "ModelOptions::is_zero")]
    pub options: ModelOptions,
}

/// Mirrors Go `config.SelectedModel` (the `model` object inside
/// `ConfigModelRequest`, and the value stored at `models.<type>`).
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct SelectedModel {
    #[serde(default)]
    pub model: String,
    #[serde(default)]
    pub provider: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub reasoning_effort: String,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub think: bool,
    #[serde(default, skip_serializing_if = "i64_is_zero")]
    pub max_tokens: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub temperature: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub top_p: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub top_k: Option<i64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub frequency_penalty: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub presence_penalty: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub provider_options: Option<BTreeMap<String, Value>>,
}

/// A file tracked in session history. Mirrors Go `proto.File`
/// (`internal/proto/history.go`); every field is always emitted.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct File {
    pub id: String,
    pub session_id: String,
    pub path: String,
    pub content: String,
    pub version: i64,
    pub created_at: i64,
    pub updated_at: i64,
}

/// Information about the agent. Mirrors Go `proto.AgentInfo`.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct AgentInfo {
    pub is_busy: bool,
    pub is_ready: bool,
    #[serde(default)]
    pub model: Model,
    #[serde(default)]
    pub model_cfg: SelectedModel,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub main_agent: String,
}

// --- AgentEvent ------------------------------------------------------------------

/// Event emitted by the agent. Mirrors Go `proto.AgentEvent`, including
/// the retry fields (`retry_attempt`/`retry_next`) and the `error`
/// string carried by Go's custom marshaler (`None` omits the key).
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct AgentEvent {
    /// Event type ("error", "response", "summarize", "agent_retry").
    #[serde(rename = "type")]
    pub event_type: String,
    #[serde(default)]
    pub message: Message,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub run_id: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub provider_id: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub session_id: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub session_title: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub progress: String,
    #[serde(default, skip_serializing_if = "bool_is_false")]
    pub done: bool,
    /// Attempt that failed (retry events); zero clears the status.
    #[serde(default, skip_serializing_if = "i64_is_zero")]
    pub retry_attempt: i64,
    /// Next attempt's start, Unix milliseconds.
    #[serde(default, skip_serializing_if = "i64_is_zero")]
    pub retry_next: i64,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub aws_sso_command: String,
    #[serde(default, skip_serializing_if = "str_is_empty")]
    pub aws_sso_url: String,
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn null_binary_data_decodes_as_empty() {
        // Go marshals a nil []byte as `null`; the part must survive
        // (path/mime intact) with empty data instead of failing.
        let part: ContentPart = serde_json::from_value(serde_json::json!({
            "type": "binary",
            "data": {"Path": "/tmp/x.png", "MIMEType": "image/png", "Data": null}
        }))
        .expect("null Data part decodes");
        match part {
            ContentPart::Binary(binary) => {
                assert_eq!(binary.path, "/tmp/x.png");
                assert_eq!(binary.mime_type, "image/png");
                assert!(binary.data.is_empty());
            }
            other => panic!("expected binary part, got {other:?}"),
        }
        // Attachment content shares the codec.
        let attachment: Attachment = serde_json::from_value(serde_json::json!({
            "file_path": "/tmp/y", "file_name": "y", "mime_type": "text/plain", "content": null
        }))
        .expect("null content decodes");
        assert!(attachment.content.is_empty());
    }

    #[test]
    fn base64_matches_go_std_encoding() {
        // Go: base64.StdEncoding.EncodeToString([]byte{1,2,3}) == "AQID"
        assert_eq!(b64_encode(&[1, 2, 3]), "AQID");
        assert_eq!(b64_encode(&[]), "");
        assert_eq!(b64_encode(&[0xff]), "/w==");
        assert_eq!(b64_decode("AQID").unwrap(), vec![1, 2, 3]);
        assert_eq!(b64_decode("/w==").unwrap(), vec![0xff]);
        assert!(b64_decode("not!base64").is_err());
    }
}
