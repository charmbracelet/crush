//! Provider seam for the run supervisor.
//!
//! A [`Provider`] streams one model step as [`ProviderPart`]s. The
//! supervisor appends text/tool-call parts to the assistant message as
//! they arrive, but tool dispatch happens only when the step ends with
//! `Finish{reason == "tool_use"}` (fantasy's tool-calls gate, mirrored
//! by the liteprovider contract). P2's HTTP+SSE clients implement this
//! trait; P1 ships [`StubProvider`] for tests and a fail-fast
//! not-configured provider so a run without provider config errors
//! immediately instead of hanging.

use std::future::Future;
use std::pin::Pin;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use futures_core::Stream;
use serde_json::Value;

use crate::proto;
use crate::supervisor::CancellationToken;

/// Token usage carried by a [`ProviderPart::Finish`].
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Usage {
    pub input_tokens: i64,
    pub output_tokens: i64,
    pub total_tokens: i64,
}

/// One tool call streamed by a provider step.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct ToolCall {
    pub id: String,
    pub name: String,
    pub input: String,
}

/// One streamed piece of a provider step.
#[derive(Debug, Clone, PartialEq)]
pub enum ProviderPart {
    Text(String),
    ToolCall {
        id: String,
        name: String,
        input: String,
    },
    Finish {
        reason: String,
        usage: Usage,
    },
    Error(ProviderError),
}

impl ProviderPart {
    /// Builds a finish part with zero usage.
    pub fn finish(reason: impl Into<String>) -> Self {
        ProviderPart::Finish {
            reason: reason.into(),
            usage: Usage::default(),
        }
    }
}

/// Provider failure. `message` is the wire-facing error string (the
/// one stamped onto `RunComplete.error`); `title` is the short banner
/// title recorded on the assistant finish part, mirroring Go's
/// fantasy `ProviderError` title/message split.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProviderError {
    pub title: String,
    pub message: String,
}

impl ProviderError {
    /// Builds an error with no banner title.
    pub fn new(message: impl Into<String>) -> Self {
        ProviderError {
            title: String::new(),
            message: message.into(),
        }
    }

    /// The error a run produces when no provider is configured
    /// (mirrors Go's `errModelProviderNotConfigured`).
    pub fn provider_not_configured() -> Self {
        ProviderError {
            title: "Provider not configured".to_string(),
            message: "model provider not configured".to_string(),
        }
    }
}

impl std::fmt::Display for ProviderError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}", self.message)
    }
}

impl std::error::Error for ProviderError {}

/// Per-run provider context: the run's cancellation token (leaf of
/// the workspace -> session -> run tree) plus addressing fields.
#[derive(Debug, Clone)]
pub struct ProviderCtx {
    pub token: CancellationToken,
    pub workspace_id: String,
    pub session_id: String,
    pub run_id: String,
}

/// One provider step request. `prompt` is the effective model prompt
/// (host-context/notes prefix plus the user prompt, with any folded
/// follow-ups appended); `messages` is the persisted transcript from
/// before this turn's user message.
#[derive(Debug, Clone, Default)]
pub struct ProviderRequest {
    pub workspace_id: String,
    pub session_id: String,
    pub run_id: String,
    pub prompt: String,
    pub messages: Vec<proto::Message>,
    pub attachments: Vec<proto::Attachment>,
}

/// A provider step's part stream.
pub type ProviderStream = Pin<Box<dyn Stream<Item = ProviderPart> + Send>>;

/// Streams provider steps. The boxed-future return keeps the trait
/// object-safe (`Arc<dyn Provider>` in the supervisor); P2 clients
/// implement the same signature.
pub trait Provider: Send + Sync {
    fn stream<'a>(
        &'a self,
        ctx: &'a ProviderCtx,
        req: ProviderRequest,
    ) -> Pin<Box<dyn Future<Output = Result<ProviderStream, ProviderError>> + Send + 'a>>;
}

/// Executes tool calls for a step that finished with
/// `reason == "tool_use"`. The supervisor calls this only behind that
/// gate; no executor is wired in P1 (tools land in P4), so the
/// supervisor's default is no dispatcher and a `tool_use` finish
/// simply ends the turn.
pub trait ToolDispatcher: Send + Sync {
    fn dispatch(&self, calls: &[ToolCall]) -> Vec<proto::ToolResult>;
}

/// A scripted provider step: parts emitted in order, sleeping
/// `delay` before each part. Emitting stops immediately when the
/// run token is cancelled (the sleep is raced against the token).
#[derive(Debug, Clone, PartialEq)]
pub struct StubScript {
    pub parts: Vec<ProviderPart>,
    pub delay: Duration,
}

impl Default for StubScript {
    fn default() -> Self {
        StubScript {
            parts: vec![
                ProviderPart::Text("Hello from the stub provider".to_string()),
                ProviderPart::finish("end_turn"),
            ],
            delay: Duration::ZERO,
        }
    }
}

/// Test provider replaying a [`StubScript`]. The script is mutable so
/// one supervisor can be re-scripted between runs in a test.
pub struct StubProvider {
    script: Mutex<StubScript>,
    /// When true and no explicit script parts were set from JSON,
    /// echo the request prompt (the `CRUSH_SUPERVISOR_STUB=1` with no
    /// script-env default).
    echo_prompt: bool,
}

impl StubProvider {
    /// Builds a stub replaying `script`.
    pub fn new(script: StubScript) -> Self {
        StubProvider {
            script: Mutex::new(script),
            echo_prompt: false,
        }
    }

    /// Builds the stub selected by `CRUSH_SUPERVISOR_STUB=1`: the
    /// script/delay come from `CRUSH_SUPERVISOR_STUB_SCRIPT` (JSON
    /// array) and `CRUSH_SUPERVISOR_STUB_DELAY_MS` when set, falling
    /// back to echoing the prompt.
    pub fn from_env() -> Self {
        let delay = stub_delay_from_env();
        match std::env::var("CRUSH_SUPERVISOR_STUB_SCRIPT") {
            Ok(raw) if !raw.trim().is_empty() => match parse_script_json(&raw) {
                Some(parts) => StubProvider {
                    script: Mutex::new(StubScript { parts, delay }),
                    echo_prompt: false,
                },
                None => {
                    eprintln!("Ignoring malformed CRUSH_SUPERVISOR_STUB_SCRIPT value");
                    StubProvider::echoing(delay)
                }
            },
            _ => StubProvider::echoing(delay),
        }
    }

    fn echoing(delay: Duration) -> Self {
        StubProvider {
            script: Mutex::new(StubScript {
                parts: Vec::new(),
                delay,
            }),
            echo_prompt: true,
        }
    }

    /// Replaces the script replayed by subsequent runs.
    pub fn set_script(&self, script: StubScript) {
        *self.script.lock().expect("stub script mutex") = script;
    }
}

impl Provider for StubProvider {
    fn stream<'a>(
        &'a self,
        ctx: &'a ProviderCtx,
        req: ProviderRequest,
    ) -> Pin<Box<dyn Future<Output = Result<ProviderStream, ProviderError>> + Send + 'a>> {
        let script = self.script.lock().expect("stub script mutex").clone();
        let echo = self.echo_prompt;
        let token = ctx.token.clone();
        Box::pin(async move {
            let parts = if echo {
                vec![
                    ProviderPart::Text(req.prompt.clone()),
                    ProviderPart::finish("end_turn"),
                ]
            } else {
                script.parts.clone()
            };
            let delay = script.delay;
            let stream: ProviderStream = Box::pin(async_stream::stream! {
                for part in parts {
                    if token.is_cancelled() {
                        break;
                    }
                    if delay > Duration::ZERO {
                        tokio::select! {
                            biased;
                            _ = token.cancelled() => break,
                            _ = tokio::time::sleep(delay) => {}
                        }
                    }
                    if token.is_cancelled() {
                        break;
                    }
                    yield part;
                }
            });
            Ok(stream)
        })
    }
}

/// Provider used when none is configured: every step fails fast with
/// [`ProviderError::provider_not_configured`] so the supervisor
/// publishes an errored `RunComplete` instead of hanging a waiter.
pub struct NotConfiguredProvider;

impl Provider for NotConfiguredProvider {
    fn stream<'a>(
        &'a self,
        _ctx: &'a ProviderCtx,
        _req: ProviderRequest,
    ) -> Pin<Box<dyn Future<Output = Result<ProviderStream, ProviderError>> + Send + 'a>> {
        Box::pin(async move { Err(ProviderError::provider_not_configured()) })
    }
}

/// Reports whether `CRUSH_SUPERVISOR_STUB` selects the stub provider
/// (Go `strconv.ParseBool` spellings of true).
pub fn stub_enabled_from_env() -> bool {
    match std::env::var("CRUSH_SUPERVISOR_STUB") {
        Ok(v) => matches!(v.as_str(), "1" | "t" | "T" | "true" | "TRUE" | "True"),
        Err(_) => false,
    }
}

/// Selects the process provider: the stub when
/// `CRUSH_SUPERVISOR_STUB` is truthy, otherwise the fail-fast
/// not-configured provider.
pub fn provider_from_env() -> Arc<dyn Provider> {
    if stub_enabled_from_env() {
        Arc::new(StubProvider::from_env())
    } else {
        Arc::new(NotConfiguredProvider)
    }
}

fn stub_delay_from_env() -> Duration {
    match std::env::var("CRUSH_SUPERVISOR_STUB_DELAY_MS") {
        Ok(v) => v
            .trim()
            .parse::<u64>()
            .map(Duration::from_millis)
            .unwrap_or(Duration::ZERO),
        Err(_) => Duration::ZERO,
    }
}

/// Parses a stub script JSON array. Elements are either a plain
/// string (a text part) or an object: `{"text": ...}`,
/// `{"finish": "end_turn"}` / `{"reason": ...}` (optionally with
/// `{"usage": {"input_tokens": N, "output_tokens": N,
/// "total_tokens": N}}`), `{"tool_call": {"id": ..., "name": ...,
/// "input": ...}}`, or `{"error": ...}`. Returns `None` when the
/// value is not a well-formed script.
pub fn parse_script_json(raw: &str) -> Option<Vec<ProviderPart>> {
    let Value::Array(items) = serde_json::from_str::<Value>(raw).ok()? else {
        return None;
    };
    let mut parts = Vec::with_capacity(items.len());
    for item in &items {
        parts.push(parse_script_part(item)?);
    }
    Some(parts)
}

fn parse_script_part(item: &Value) -> Option<ProviderPart> {
    if let Some(text) = item.as_str() {
        return Some(ProviderPart::Text(text.to_string()));
    }
    let obj = item.as_object()?;
    if let Some(text) = obj.get("text").and_then(Value::as_str) {
        return Some(ProviderPart::Text(text.to_string()));
    }
    if let Some(error) = obj.get("error").and_then(Value::as_str) {
        return Some(ProviderPart::Error(ProviderError::new(error.to_string())));
    }
    if let Some(call) = obj.get("tool_call") {
        return Some(ProviderPart::ToolCall {
            id: call.get("id").and_then(Value::as_str)?.to_string(),
            name: call.get("name").and_then(Value::as_str)?.to_string(),
            input: call
                .get("input")
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_string(),
        });
    }
    let reason = obj
        .get("finish")
        .and_then(Value::as_str)
        .or_else(|| obj.get("reason").and_then(Value::as_str))
        .or_else(|| {
            obj.get("finish")
                .and_then(Value::as_object)
                .and_then(|f| f.get("reason").and_then(Value::as_str))
        });
    if let Some(reason) = reason {
        let usage = obj.get("usage").and_then(script_usage).unwrap_or_default();
        return Some(ProviderPart::Finish {
            reason: reason.to_string(),
            usage,
        });
    }
    None
}

fn script_usage(value: &Value) -> Option<Usage> {
    Some(Usage {
        input_tokens: value
            .get("input_tokens")
            .and_then(Value::as_i64)
            .unwrap_or(0),
        output_tokens: value
            .get("output_tokens")
            .and_then(Value::as_i64)
            .unwrap_or(0),
        total_tokens: value
            .get("total_tokens")
            .and_then(Value::as_i64)
            .unwrap_or(0),
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn script_json_parses_text_finish_tool_and_error_parts() {
        let parts = parse_script_json(
            r#"["Hel","lo",{"finish":"end_turn","usage":{"input_tokens":3,"output_tokens":2}},{"tool_call":{"id":"c1","name":"shell","input":"{}"}},{"error":"boom"}]"#,
        )
        .expect("script parses");
        assert_eq!(parts[0], ProviderPart::Text("Hel".to_string()));
        assert_eq!(parts[1], ProviderPart::Text("lo".to_string()));
        assert_eq!(
            parts[2],
            ProviderPart::Finish {
                reason: "end_turn".to_string(),
                usage: Usage {
                    input_tokens: 3,
                    output_tokens: 2,
                    total_tokens: 0,
                },
            }
        );
        assert_eq!(
            parts[3],
            ProviderPart::ToolCall {
                id: "c1".to_string(),
                name: "shell".to_string(),
                input: "{}".to_string(),
            }
        );
        assert_eq!(parts[4], ProviderPart::Error(ProviderError::new("boom")));
    }

    #[test]
    fn script_json_rejects_malformed_values() {
        assert!(parse_script_json("not json").is_none());
        assert!(parse_script_json(r#"{"text":"x"}"#).is_none());
        assert!(parse_script_json(r#"[{"weird":1}]"#).is_none());
    }

    #[test]
    fn not_configured_error_names_the_missing_provider() {
        let err = ProviderError::provider_not_configured();
        assert_eq!(err.message, "model provider not configured");
        assert!(err.message.contains("provider not configured"));
    }
}
