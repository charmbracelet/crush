//! Session-scoped delivery filtering and the pubsub payload envelope.
//!
//! Mirrors `internal/server/events.go` (`deliverToClient` and the
//! `envelope` wrapper) and `internal/pubsub/events.go`
//! (`Payload{type, payload}`).

use serde::{Deserialize, Serialize};
use serde_json::Value;

/// Payload type discriminators, mirroring `pubsub.PayloadType*` constants.
pub mod payload_type {
    pub const CONFIG_CHANGED: &str = "config_changed";
    pub const PERMISSION_REQUEST: &str = "permission_request";
    pub const PERMISSION_NOTIFICATION: &str = "permission_notification";
    pub const QUESTION_REQUEST: &str = "question_batch_request";
    pub const QUESTION_NOTIFICATION: &str = "question_batch_notification";
    pub const TOOL_PROGRESS: &str = "tool_progress";
    pub const MESSAGE: &str = "message";
    pub const SESSION: &str = "session";
    pub const FILE: &str = "file";
    pub const AGENT_EVENT: &str = "agent_event";
    pub const RUN_COMPLETE: &str = "run_complete";
    pub const HOST_THEME: &str = "host_theme";
    pub const CLIENT_SESSION: &str = "client_session";
}

/// Inner `pubsub.Event[T]` type tags, mirroring Go's `EventType`
/// constants (`pubsub/events.go`).
pub mod event_type {
    pub const CREATED: &str = "created";
    pub const UPDATED: &str = "updated";
    pub const DELETED: &str = "deleted";
}

/// Discriminated wire envelope mirroring Go `pubsub.Payload`: the outer
/// `type` selects the payload type and `payload` carries the raw inner
/// event JSON on the SSE stream. The inner JSON is itself a
/// `pubsub.Event[T]` (`{"type":..,"payload":..}`), exactly as Go's
/// `envelope(payloadType, pubsub.Event[T]{...})` produces — clients
/// decode two levels.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct Payload {
    #[serde(rename = "type")]
    pub payload_type: String,
    pub payload: Value,
}

/// Wraps an inner event JSON value in a [`Payload`] envelope, nesting
/// it under the inner event type the way Go's `envelope` does.
pub fn wrap(payload_type: &str, inner_type: &str, event_json: Value) -> Payload {
    Payload {
        payload_type: payload_type.to_string(),
        payload: serde_json::json!({ "type": inner_type, "payload": event_json }),
    }
}

/// Error returned when root-session resolution fails.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RootResolveError;

impl std::fmt::Display for RootResolveError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "failed to resolve root session")
    }
}

impl std::error::Error for RootResolveError {}

/// Resolves the top-level (root) session id for `session_id`. Returns
/// `Err` when resolution fails (for example the workspace or session
/// is gone); callers fail open as Go's `RootSessionID` error arm does.
pub trait RootResolver {
    fn root_session_id(&self, session_id: &str) -> Result<String, RootResolveError>;
}

/// Reports whether `ev` is session-scoped and, when it is, which
/// session id it belongs to. Mirrors Go's `sessionScopedEventID`:
/// only prompt/tool-progress events are scoped, and an empty session
/// id makes the event unscoped (it cannot match any client's current
/// session, so scoping it would drop it for everyone).
pub fn session_scoped_event_id(payload_type: &str, payload: &Value) -> Option<String> {
    match payload_type {
        payload_type::PERMISSION_REQUEST
        | payload_type::PERMISSION_NOTIFICATION
        | payload_type::QUESTION_REQUEST
        | payload_type::QUESTION_NOTIFICATION
        | payload_type::TOOL_PROGRESS => {
            // `payload` is the inner Event JSON; the typed event (and
            // its session_id) sits under its own `payload` key.
            let id = payload
                .get("payload")
                .and_then(|p| p.get("session_id"))
                .and_then(Value::as_str)
                .unwrap_or("");
            if id.is_empty() {
                None
            } else {
                Some(id.to_string())
            }
        }
        _ => None,
    }
}

/// Whether an event of the given type and payload should be delivered
/// to a client whose reported current session is `current_session`
/// (`reported` is false when the client never reported one).
///
/// Mirrors Go's `deliverToClient`: unscoped events pass; unreported
/// clients fail open; a reported-but-empty (landing screen) client
/// receives no scoped events; otherwise the event's session must
/// match the client's session or resolve (via `root_resolver`) to
/// it, and a resolver error fails open.
pub fn deliver_to_client<R: RootResolver>(
    payload_type: &str,
    payload: &Value,
    current_session: Option<&str>,
    reported: bool,
    root_resolver: &R,
) -> bool {
    let Some(event_session) = session_scoped_event_id(payload_type, payload) else {
        return true;
    };
    if !reported {
        return true;
    }
    let Some(current) = current_session else {
        return true;
    };
    if current.is_empty() {
        return false;
    }
    if event_session == current {
        return true;
    }
    match root_resolver.root_session_id(&event_session) {
        Ok(root) => root == current,
        Err(_) => true,
    }
}

/// Typed `workspace_id` payload of a `config_changed` event, mirroring
/// Go `proto.ConfigChanged {WorkspaceID}`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ConfigChanged {
    pub workspace_id: String,
}

impl ConfigChanged {
    pub fn as_value(&self) -> Value {
        serde_json::json!({ "workspace_id": self.workspace_id })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    struct MapResolver(std::collections::HashMap<String, String>, bool);

    impl RootResolver for MapResolver {
        fn root_session_id(&self, session_id: &str) -> Result<String, RootResolveError> {
            if self.1 {
                return Err(RootResolveError);
            }
            Ok(self
                .0
                .get(session_id)
                .cloned()
                .unwrap_or_else(|| session_id.to_string()))
        }
    }

    fn perm(session: &str) -> Value {
        serde_json::json!({ "type": "created", "payload": { "session_id": session, "id": "p1" } })
    }

    #[test]
    fn unscoped_events_reach_everyone() {
        let resolver = MapResolver(Default::default(), false);
        let ev = serde_json::json!({ "type": "updated", "payload": { "workspace_id": "ws1" } });
        assert!(deliver_to_client(
            payload_type::CONFIG_CHANGED,
            &ev,
            Some(""),
            true,
            &resolver
        ));
        assert!(deliver_to_client(
            payload_type::CONFIG_CHANGED,
            &ev,
            None,
            false,
            &resolver
        ));
    }

    #[test]
    fn scoped_events_fail_open_for_unreported_and_empty_session_never() {
        let resolver = MapResolver(Default::default(), false);
        let ev = perm("S2");
        assert!(deliver_to_client(
            payload_type::PERMISSION_REQUEST,
            &ev,
            Some("S2"),
            false,
            &resolver
        ));
        assert!(!deliver_to_client(
            payload_type::PERMISSION_REQUEST,
            &ev,
            Some(""),
            true,
            &resolver
        ));
    }

    #[test]
    fn scoped_events_match_directly_or_via_root() {
        let mut map = std::collections::HashMap::new();
        map.insert("child".to_string(), "S1".to_string());
        let resolver = MapResolver(map, false);
        assert!(deliver_to_client(
            payload_type::PERMISSION_REQUEST,
            &perm("S1"),
            Some("S1"),
            true,
            &resolver
        ));
        assert!(deliver_to_client(
            payload_type::PERMISSION_REQUEST,
            &perm("child"),
            Some("S1"),
            true,
            &resolver
        ));
        assert!(!deliver_to_client(
            payload_type::PERMISSION_REQUEST,
            &perm("S2"),
            Some("S1"),
            true,
            &resolver
        ));
    }

    #[test]
    fn scoped_events_fail_open_on_resolver_error() {
        let resolver = MapResolver(Default::default(), true);
        assert!(deliver_to_client(
            payload_type::QUESTION_REQUEST,
            &perm("S2"),
            Some("S1"),
            true,
            &resolver
        ));
    }

    #[test]
    fn scoped_type_with_empty_session_id_is_unscoped() {
        let resolver = MapResolver(Default::default(), false);
        assert!(deliver_to_client(
            payload_type::PERMISSION_REQUEST,
            &serde_json::json!({ "type": "created", "payload": { "session_id": "", "id": "p1" } }),
            Some(""),
            true,
            &resolver
        ));
    }

    #[test]
    fn wrap_produces_type_payload_envelope() {
        // Go's envelope nests a full pubsub.Event[T] under `payload`:
        // clients decode the outer type, then the inner event type
        // and payload. Mirror that double nesting exactly.
        let payload = wrap(
            payload_type::CONFIG_CHANGED,
            event_type::UPDATED,
            ConfigChanged {
                workspace_id: "ws1".to_string(),
            }
            .as_value(),
        );
        let wire = serde_json::to_string(&payload).expect("payload serializes");
        assert_eq!(
            wire,
            r#"{"type":"config_changed","payload":{"payload":{"workspace_id":"ws1"},"type":"updated"}}"#
        );
    }
}
