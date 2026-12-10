use std::collections::HashMap;
use std::io;
use std::net::{IpAddr, Ipv6Addr};
use std::os::fd::AsRawFd;
use std::os::unix::fs::FileTypeExt;
use std::os::unix::fs::MetadataExt;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};

use axum::body::Body;
use axum::extract::{Path as AxumPath, Query, Request, State};
use axum::http::StatusCode;
use axum::http::header::{HOST, HeaderName, ORIGIN};
use axum::middleware;
use axum::middleware::Next;
use axum::response::Response;
use axum::routing::{delete, get, post};
use axum::{Json, Router};
use serde::Deserialize;
use serde_json::Value;
use tokio::net::{TcpListener, UnixListener};
use tokio::sync::oneshot;

use crate::cli::Host;
use crush_supervisor::broker::{Broker, Subscription};
use crush_supervisor::db::{self, CreateSessionParams, UpdateSessionParams};
use crush_supervisor::events::{self, Payload};
use crush_supervisor::proto::{self, VersionInfo};
use crush_supervisor::provider::{self, Provider};
use crush_supervisor::supervisor::{Supervisor, validate_call};
use crush_supervisor::workspace::{Registry, RegistryError};

/// Message carried by every 501 fallback response.
pub const NOT_IMPLEMENTED: &str = "not implemented in rust supervisor";

/// Message carried by a declined idle shutdown. Mirrors the Go
/// backend's not-idle error text.
pub const ERR_NOT_IDLE: &str = "server is hosting live workspaces";

/// Message carried by a health response once shutdown is committed.
/// Mirrors the Go backend's shutting-down error text.
pub const ERR_SHUTTING_DOWN: &str = "server is shutting down";

/// Message carried by a rejected unrecognized-Host request. Mirrors
/// `internal/server/cross_origin.go`.
pub const ERR_HOST_NOT_ALLOWED: &str =
    "host not allowed: connect via localhost, an IP address, or the host the server listens on";

/// Message carried by a rejected cross-origin request. Mirrors
/// `internal/server/cross_origin.go`.
pub const ERR_CROSS_ORIGIN: &str = "cross-origin requests are not allowed";

/// Message carried when an agent endpoint needs an initialized
/// agent. Mirrors Go's `ErrAgentNotInitialized`.
pub const ERR_AGENT_NOT_INITIALIZED: &str = "agent coordinator not initialized";

/// Message carried when switching the main agent mid-run. Mirrors
/// Go's `ErrAgentBusy`.
pub const ERR_AGENT_BUSY: &str = "agent is busy with a run";

/// Message carried when dispatching to a closing workspace.
/// Mirrors Go's `ErrWorkspaceClosing`.
pub const ERR_WORKSPACE_CLOSING: &str = "workspace closing";

/// Bounds the wait for another process binding the same socket path,
/// mirroring the Go server's socket lock timeout.
const SOCKET_LOCK_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(5);

/// Bounds the dial probe that detects a live listener behind a socket
/// file, mirroring the Go server's stale socket dial timeout.
const STALE_SOCKET_DIAL_TIMEOUT: std::time::Duration = std::time::Duration::from_millis(200);

/// Shared server state: shared closing/shutdown slot in `inner`,
/// per-clone listener binding (`network`/`addr`) for the guard.
#[derive(Clone)]
pub struct AppState {
    inner: Arc<AppStateInner>,
    network: String,
    addr: String,
    registry: Registry,
    broker: Broker,
    provider: Arc<dyn Provider>,
    /// Per-workspace run supervisors, created lazily on agent init
    /// or first dispatch. A workspace's entry is dropped from the
    /// process only by replacement; teardown cancels its runs via
    /// the registry hook registered at creation.
    supervisors: Arc<Mutex<HashMap<String, Supervisor>>>,
}

struct AppStateInner {
    closing: AtomicBool,
    shutdown_tx: std::sync::Mutex<Option<oneshot::Sender<()>>>,
}

impl AppState {
    /// Creates unbound state with no shutdown requested yet.
    /// Fail-closed for the cross-origin guard: the network is "tcp"
    /// with an empty listen address, so `isAllowedHost` admits no
    /// listen-host match (an unbound `AppState::new()` can never
    /// silently bypass on a TCP listener). `serve` rebinds the
    /// network/addr from its `Host` regardless (see `for_host`), so a
    /// mismatched state cannot unguard a TCP listener; direct
    /// `router(AppState::new())` testing resolves to the guarded path.
    pub fn new() -> Self {
        Self::for_network("tcp", "")
    }

    fn for_network(network: &str, addr: &str) -> Self {
        Self::for_network_data_dir(network, addr, PathBuf::from(".crush"))
    }

    fn for_network_data_dir(network: &str, addr: &str, data_dir: PathBuf) -> Self {
        AppState {
            inner: Arc::new(AppStateInner {
                closing: AtomicBool::new(false),
                shutdown_tx: std::sync::Mutex::new(None),
            }),
            network: network.to_string(),
            addr: addr.to_string(),
            registry: Registry::new(data_dir),
            broker: Broker::new(),
            provider: provider::provider_from_env(),
            supervisors: Arc::new(Mutex::new(HashMap::new())),
        }
    }

    /// Creates state bound to `host` for the cross-origin guard:
    /// TCP hosts carry the listen address; unix/abstract hosts bypass.
    pub fn for_host(host: &Host) -> Self {
        Self::for_host_with_data_dir(host, PathBuf::from(".crush"))
    }

    /// Creates state bound to `host` whose workspace registry opens
    /// DBs under `data_dir`.
    pub fn for_host_with_data_dir(host: &Host, data_dir: PathBuf) -> Self {
        match host {
            Host::Unix(_) => Self::for_network_data_dir("unix", "", data_dir),
            Host::Abstract(_) => Self::for_network_data_dir("unix", "", data_dir),
            Host::Tcp(addr) => Self::for_network_data_dir("tcp", &addr.to_string(), data_dir),
        }
    }

    /// Explicit-server state: idle shutdown refused and workspace
    /// auto-close disabled (Go's `crush server` without
    /// `CRUSH_SPAWNED_SERVER`), keeping headless work hosted.
    pub fn explicit_for_host_with_data_dir(host: &Host, data_dir: PathBuf) -> Self {
        let mut state = Self::for_host_with_data_dir(host, data_dir);
        state.registry = Registry::explicit(state.registry.data_dir().to_path_buf());
        state
    }

    /// Creates state with an explicit registry (tests, embeddings).
    #[allow(dead_code)]
    pub fn with_registry(mut self, registry: Registry) -> Self {
        self.registry = registry;
        self
    }

    /// Creates state with an explicit broker (tests, embeddings).
    #[allow(dead_code)]
    pub fn with_broker(mut self, broker: Broker) -> Self {
        self.broker = broker;
        self
    }

    /// Creates state with an explicit provider (tests, embeddings).
    #[allow(dead_code)]
    pub fn with_provider(mut self, provider: Arc<dyn Provider>) -> Self {
        self.provider = provider;
        self
    }

    /// Returns the supervisor for `workspace_id`, creating it (and
    /// registering its teardown cancel hook) on first use. Every
    /// client of the workspace shares this one supervisor.
    fn supervisor_for(&self, workspace_id: &str) -> Supervisor {
        {
            let map = self.supervisors.lock().expect("supervisors mutex");
            if let Some(supervisor) = map.get(workspace_id) {
                return supervisor.clone();
            }
        }
        let supervisor = Supervisor::new(
            workspace_id.to_string(),
            self.registry.clone(),
            self.broker.clone(),
            self.provider.clone(),
        );
        let inserted = {
            let mut map = self.supervisors.lock().expect("supervisors mutex");
            match map.get(workspace_id) {
                Some(existing) => existing.clone(),
                None => {
                    map.insert(workspace_id.to_string(), supervisor.clone());
                    supervisor.clone()
                }
            }
        };
        // Register the teardown hook for the winning entry. A
        // racing loser registers a hook on its own orphaned
        // supervisor, whose cancel is a harmless no-op.
        let hook_supervisor = inserted.clone();
        let _ = self
            .registry
            .register_run_cancel(workspace_id, Box::new(move || hook_supervisor.cancel_all()));
        inserted
    }

    /// Returns the supervisor for `workspace_id` only when one was
    /// already created (agent init must precede main-agent reads).
    fn peek_supervisor(&self, workspace_id: &str) -> Option<Supervisor> {
        self.supervisors
            .lock()
            .expect("supervisors mutex")
            .get(workspace_id)
            .cloned()
    }

    /// Returns the event broker.
    #[allow(dead_code)]
    pub fn broker(&self) -> &Broker {
        &self.broker
    }

    /// Returns the workspace registry.
    #[allow(dead_code)]
    pub fn registry(&self) -> &Registry {
        &self.registry
    }

    /// Snapshots the listener binding (network, addr) this state
    /// claims, for `serve` to confront with its `Host`.
    pub fn binding(&self) -> (String, String) {
        (self.network.clone(), self.addr.clone())
    }

    /// Returns a clone re-bound to `host`'s listener, sharing the
    /// closing flag and shutdown slot with the original, so a state
    /// built for the wrong transport can never unguard `serve`
    /// (see `serve`).
    pub fn rebound_to(&self, host: &Host) -> Self {
        let (network, addr) = Self::for_host(host).binding();
        AppState {
            inner: self.inner.clone(),
            network,
            addr,
            registry: self.registry.clone(),
            broker: self.broker.clone(),
            provider: self.provider.clone(),
            supervisors: self.supervisors.clone(),
        }
    }

    /// Registers the signal that starts graceful shutdown. Called once
    /// by the serving loop before it begins accepting connections.
    pub fn register_shutdown(&self, tx: oneshot::Sender<()>) {
        let mut slot = self.inner.shutdown_tx.lock().expect("shutdown mutex");
        *slot = Some(tx);
    }

    /// Reports whether shutdown has been committed. The decision is
    /// final: once true, it always will be.
    pub fn closing(&self) -> bool {
        self.inner.closing.load(Ordering::SeqCst)
    }

    /// Whether graceful shutdown may proceed. Both spellings route
    /// through the registry's idle check, exactly as Go's
    /// `handlePostControl` sends both `shutdown` and
    /// `shutdown_if_idle` to `Backend.ShutdownIfIdle`: granted only
    /// when idle (no live workspaces, no creates in flight) and never
    /// on an explicitly started server; granting latches closing so
    /// later creates are refused.
    fn shutdown_if_idle(&self, _command: &str) -> bool {
        if self.registry.shutdown_if_idle() {
            self.inner.closing.store(true, Ordering::SeqCst);
            true
        } else {
            false
        }
    }

    /// Fires the graceful-shutdown signal exactly once.
    fn fire_shutdown(&self) {
        let tx = self
            .inner
            .shutdown_tx
            .lock()
            .expect("shutdown mutex")
            .take();
        if let Some(tx) = tx {
            let _ = tx.send(());
        }
    }

    /// Reports whether `host` (a request Host header value) names the
    /// server in a way DNS rebinding cannot forge: localhost, an IP
    /// literal, or the host the server listens on. Mirrors
    /// `isAllowedHost` in `internal/server/cross_origin.go`.
    fn is_allowed_host(&self, host: &str) -> bool {
        let name = hostname_of(host);
        if name.eq_ignore_ascii_case("localhost") {
            return true;
        }
        if name.parse::<IpAddr>().is_ok() || parse_addr_go(&name) {
            return true;
        }
        name.eq_ignore_ascii_case(&hostname_of(&self.addr))
    }
}

impl Default for AppState {
    fn default() -> Self {
        Self::new()
    }
}

/// Builds the router: the three skeleton routes plus the supervisor
/// 501 fallback for everything else, including wrong-method requests
/// to a known path. The cross-origin guard wraps the whole router so
/// it runs before routing and the 501 fallback on TCP listeners;
/// unix listeners bypass it (identity), as in Go.
pub fn router(state: AppState) -> Router {
    let cross_origin_state = state.clone();
    Router::new()
        .route("/v1/health", get(handle_health))
        .route("/v1/version", get(handle_version))
        .route("/v1/control", post(handle_control))
        .route(
            "/v1/workspaces",
            get(list_workspaces).post(create_workspace),
        )
        .route(
            "/v1/workspaces/{id}",
            get(get_workspace).delete(delete_workspace),
        )
        .route(
            "/v1/workspaces/{id}/current-session",
            post(set_current_session_handler),
        )
        .route(
            "/v1/workspaces/{id}/host-context",
            get(get_host_context).post(set_host_context),
        )
        .route("/v1/workspaces/{id}/config", get(get_config))
        .route("/v1/workspaces/{id}/config/set", post(post_config_set))
        .route(
            "/v1/workspaces/{id}/config/remove",
            post(post_config_remove),
        )
        .route("/v1/workspaces/{id}/config/model", post(post_config_model))
        .route(
            "/v1/workspaces/{id}/sessions",
            get(list_sessions).post(create_session_handler),
        )
        .route(
            "/v1/workspaces/{id}/sessions/{session_id}",
            get(get_session_handler)
                .put(put_session_handler)
                .delete(delete_session_handler),
        )
        .route(
            "/v1/workspaces/{id}/sessions/{session_id}/messages",
            get(list_messages).post(create_message_handler),
        )
        .route(
            "/v1/workspaces/{id}/sessions/{session_id}/auto-approve",
            post(post_session_auto_approve),
        )
        .route(
            "/v1/workspaces/{id}/sessions/{session_id}/history",
            get(list_session_history),
        )
        .route("/v1/workspaces/{id}/events", get(handle_workspace_events))
        .route(
            "/v1/workspaces/{id}/agent",
            get(get_agent_info).post(post_agent_message),
        )
        .route("/v1/workspaces/{id}/agent/init", post(post_agent_init))
        .route("/v1/workspaces/{id}/agent/main", post(post_agent_main))
        .route(
            "/v1/workspaces/{id}/agent/sessions/{session_id}",
            get(get_agent_session),
        )
        .route(
            "/v1/workspaces/{id}/agent/sessions/{session_id}/cancel",
            post(post_agent_cancel),
        )
        .route(
            "/v1/workspaces/{id}/agent/sessions/{session_id}/background",
            post(post_agent_background),
        )
        .route(
            "/v1/workspaces/{id}/agent/sessions/{session_id}/prompts/queued",
            get(get_queued_prompts),
        )
        .route(
            "/v1/workspaces/{id}/agent/sessions/{session_id}/prompts/list",
            get(get_queued_prompts_list),
        )
        .route(
            "/v1/workspaces/{id}/agent/sessions/{session_id}/prompts/clear",
            post(post_prompts_clear),
        )
        .route(
            "/v1/workspaces/{id}/agent/sessions/{session_id}/notes",
            post(post_agent_note),
        )
        .route("/v1/clients/{client_id}", delete(delete_client))
        .method_not_allowed_fallback(not_implemented)
        .fallback(not_implemented)
        .layer(middleware::from_fn_with_state(
            cross_origin_state,
            cross_origin,
        ))
        .with_state(state)
}

/// Cross-origin guard ported line-for-line from
/// `internal/server/cross_origin.go`'s `crossOriginHandler`:
/// unix/npipe listeners pass through untouched; otherwise the Host
/// must be allowed, then Sec-Fetch-Site/Origin must not mark the
/// request cross-origin. Browsers cannot reach a unix socket, so on
/// those transports nothing below runs.
async fn cross_origin(State(state): State<AppState>, req: Request, next: Next) -> Response {
    if state.network == "unix" || state.network == "npipe" {
        return next.run(req).await;
    }
    let host = header_str(req.headers(), &HOST);
    let host_ref = host.as_deref().unwrap_or("");
    if !state.is_allowed_host(host_ref) {
        eprintln!("Rejected request with an unrecognized Host header host={host_ref}");
        return error_response(StatusCode::FORBIDDEN, ERR_HOST_NOT_ALLOWED);
    }
    if is_cross_origin(&req) {
        let origin = header_str(req.headers(), &ORIGIN).unwrap_or_default();
        let sec_fetch_site = header_str(req.headers(), &HeaderName::from_static("sec-fetch-site"))
            .unwrap_or_default();
        eprintln!("Rejected cross-origin request origin={origin} sec_fetch_site={sec_fetch_site}");
        return error_response(StatusCode::FORBIDDEN, ERR_CROSS_ORIGIN);
    }
    next.run(req).await
}

/// Reports whether a browser marked `req` as sent by a page from
/// another origin. Mirrors `isCrossOrigin` in cross_origin.go: fetch
/// metadata where the browser sends it, Origin for older browsers.
fn is_cross_origin(req: &Request) -> bool {
    let sec_fetch_site = header_str(req.headers(), &HeaderName::from_static("sec-fetch-site"));
    match sec_fetch_site.as_deref() {
        None | Some("") | Some("same-origin") | Some("none") => {}
        Some(_) => return true,
    }
    let Some(origin) = header_str(req.headers(), &ORIGIN) else {
        return false;
    };
    if origin.is_empty() {
        return false;
    }
    let host = header_str(req.headers(), &HOST).unwrap_or_default();
    origin_host(&origin).as_deref() != Some(host.as_str())
}

/// Mirrors Go's `url.validOptionalPort`: the port is either empty or
/// /^:\d*$/ (a bare ":" with no digits is valid).
fn valid_optional_port(port: &str) -> bool {
    if port.is_empty() {
        return true;
    }
    let Some(digits) = port.strip_prefix(':') else {
        return false;
    };
    digits.bytes().all(|b| b.is_ascii_digit())
}

/// Mirrors Go's `url.splitHostPort` + `URL.Hostname()`: split at the
/// last ':' only when what follows is a valid optional port, then
/// strip surrounding brackets iff the result still starts with '['
/// and ends with ']'. If the port is invalid, the entire input is the
/// host and no bracket stripping happens beyond that check — so
/// `[::1]evil` yields `[::1]evil` whole (not `::1`), and `localhost:`
/// (empty port) yields `localhost`.
fn split_host_port(host_port: &str) -> (String, String) {
    let mut host = host_port.to_string();
    let mut port = String::new();
    if let Some(colon) = host.rfind(':')
        && valid_optional_port(&host[colon..])
    {
        port = host[colon + 1..].to_string();
        host.truncate(colon);
    }
    if host.starts_with('[') && host.ends_with(']') && host.len() >= 2 {
        host = host[1..host.len() - 1].to_string();
    }
    (host, port)
}

/// Extracts the hostname from a Host-header-style value, mirroring
/// Go's `(&url.URL{Host: host}).Hostname()` (see `split_host_port`).
fn hostname_of(host: &str) -> String {
    split_host_port(host).0
}

/// Reports whether `s` parses as an IP literal the way Go's
/// `netip.ParseAddr` does for hostnames: plain IPv4/IPv6, or an IPv6
/// scoped zone (`fe80::1%lo`, Go accepts any non-empty zone after the
/// last '%' — Rust's `IpAddr` rejects zones, so strip and validate).
/// IPv4 with a zone is not a Go IP.
fn parse_addr_go(s: &str) -> bool {
    if s.parse::<IpAddr>().is_ok() {
        return true;
    }
    let Some((addr, zone)) = s.rsplit_once('%') else {
        return false;
    };
    !zone.is_empty() && addr.parse::<Ipv6Addr>().is_ok()
}

/// Mirrors Go's `url.parseHost` (scheme == "") for an Origin authority
/// host: bracketed hosts must have a ']' with a valid optional port
/// after it and parse as IPv6 (zone `%25` form accepted); bare hosts
/// with a single ':' must have a valid optional port after it; hosts
/// with multiple colons fall through Go's lenient path (strict colons
/// only for http/https); '%' escapes must be well-formed. Returns
/// false on any Go parse error, which the caller treats as the Go
/// `isCrossOrigin` error arm.
fn parse_host_ok(host: &str) -> bool {
    if host.starts_with('[') {
        return parse_host_bracket_ok(host);
    }
    if host.contains('[') {
        return false;
    }
    match (host.find(':'), host.rfind(':')) {
        (Some(first), Some(last)) if first == last => {
            if !valid_optional_port(&host[first..]) {
                return false;
            }
        }
        (Some(_), Some(_)) => {
            // Multiple colons: Go's non-strict path checks the port
            // after the LAST colon only.
            let last = host.rfind(':').unwrap();
            if !valid_optional_port(&host[last..]) {
                return false;
            }
        }
        _ => {}
    }
    percent_decode(host).is_ok()
}

/// Mirrors Go's `url.parseHost` bracket validation for the authority
/// host in an Origin: a host starting with '[' must have a ']' with a
/// valid optional port after it, the bracketed part must unescape to
/// a valid IPv6 address (zone `%25` form accepted), and unescaping
/// must succeed. Returns false on any Go parse error, which the
/// caller treats as the Go `isCrossOrigin` error arm.
fn parse_host_bracket_ok(host: &str) -> bool {
    let Some(rest) = host.strip_prefix('[') else {
        // Go also rejects a '[' later in the host ("invalid
        // IP-literal" when LastIndex("[") > 0); bracketed forms are
        // the only ones reaching here from bracketed authorities, so
        // a bare host with a mid-string '[' is rejected too.
        return !host.contains('[');
    };
    let Some(close) = rest.rfind(']') else {
        return false;
    };
    let colon_port = &rest[close + 1..];
    if !valid_optional_port(colon_port) {
        return false;
    }
    let inner = &rest[..close];
    // Go unescapes the bracketed host (encodeHost) with the `%25`
    // zone split handled specially: "%25" decodes to '%' so the zone
    // separator survives, then netip-parse (Go rejects bracketed
    // IPv4-literals, zone form accepted).
    let Ok(decoded) = percent_decode(inner) else {
        return false;
    };
    let decoded = decoded.replace("%25", "%");
    decoded.parse::<Ipv6Addr>().is_ok() || parse_addr_go(&decoded)
}

/// Percent-decodes a host component, mirroring Go's `unescape(...,
/// encodeHost)`: '%' must be followed by two hex digits. Returns Err
/// on a malformed escape.
fn percent_decode(s: &str) -> Result<String, ()> {
    let bytes = s.as_bytes();
    let mut out: Vec<u8> = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' {
            if i + 2 >= bytes.len() {
                return Err(());
            }
            let hi = hex_val(bytes[i + 1]).ok_or(())?;
            let lo = hex_val(bytes[i + 2]).ok_or(())?;
            out.push(hi * 16 + lo);
            i += 3;
        } else {
            out.push(bytes[i]);
            i += 1;
        }
    }
    String::from_utf8(out).map_err(|_| ())
}

fn hex_val(b: u8) -> Option<u8> {
    match b {
        b'0'..=b'9' => Some(b - b'0'),
        b'a'..=b'f' => Some(b - b'a' + 10),
        b'A'..=b'F' => Some(b - b'A' + 10),
        _ => None,
    }
}

/// Extracts the `Host` (with userinfo stripped) from an Origin header
/// value, mirroring Go's `url.Parse(origin)` + `parseAuthority`:
/// the authority is introduced by `//` after an optional scheme, or
/// at the start (scheme-relative `//localhost`); userinfo before the
/// last '@' is dropped; the authority ends at '/', '?' or '#'.
/// Returns None when Go would report a parse error or an empty Host,
/// which the caller treats as cross-origin (the Go error arm).
fn origin_host(origin: &str) -> Option<String> {
    let rest = match origin.split_once("://") {
        Some((_, after)) => after,
        None => origin.strip_prefix("//")?,
    };
    let end = rest.find(['/', '?', '#']).unwrap_or(rest.len());
    let authority = &rest[..end];
    let host_part = match authority.rfind('@') {
        Some(at) => &authority[at + 1..],
        None => authority,
    };
    if host_part.is_empty() {
        return None;
    }
    if !parse_host_ok(host_part) {
        return None;
    }
    Some(host_part.to_string())
}

fn header_str(headers: &axum::http::HeaderMap, name: &HeaderName) -> Option<String> {
    headers.get(name)?.to_str().ok().map(str::to_string)
}

#[derive(Debug, Deserialize, Default)]
struct ClientIdQuery {
    #[serde(default, rename = "client_id")]
    client_id: String,
}

/// `config.Scope` on the wire: Go marshals the int enum.
fn valid_scope(scope: i64) -> bool {
    matches!(scope, 0 | 1)
}

#[derive(Debug, Deserialize)]
struct ConfigSetRequest {
    #[serde(default)]
    scope: i64,
    #[serde(default)]
    key: String,
    #[serde(default)]
    value: Value,
}

#[derive(Debug, Deserialize)]
struct ConfigRemoveRequest {
    #[serde(default)]
    scope: i64,
    #[serde(default)]
    key: String,
}

/// `proto.AgentInitRequest`: whether the attaching client is
/// interactive. The supervisor has no MCP wait to skip in P1, so
/// the flag is accepted and ignored.
#[derive(Debug, Deserialize, Default)]
struct AgentInitRequest {
    #[serde(default)]
    interactive: bool,
}

/// `proto.AgentSetMainRequest` body.
#[derive(Debug, Deserialize)]
struct AgentSetMainRequest {
    #[serde(default, rename = "agent_id")]
    agent_id: String,
}

/// `proto.AgentBackgroundShellRequest` body.
#[derive(Debug, Deserialize)]
struct AgentBackgroundShellRequest {
    #[serde(default, rename = "tool_call_id")]
    tool_call_id: String,
}

/// `proto.SessionNote` body.
#[derive(Debug, Deserialize)]
struct SessionNoteRequest {
    #[serde(default)]
    text: String,
}

#[derive(Debug, Deserialize)]
struct ConfigModelRequest {
    #[serde(default)]
    scope: i64,
    #[serde(default, rename = "model_type")]
    model_type: String,
    #[serde(default)]
    model: proto::SelectedModel,
}

fn registry_err_response(err: RegistryError) -> Response {
    let (status, message) = match &err {
        RegistryError::Closing => (StatusCode::SERVICE_UNAVAILABLE, err.to_string()),
        RegistryError::PathRequired => (StatusCode::BAD_REQUEST, err.to_string()),
        RegistryError::InvalidClientId => (StatusCode::BAD_REQUEST, err.to_string()),
        RegistryError::ClientRetired => (StatusCode::FORBIDDEN, err.to_string()),
        RegistryError::ChannelMismatch | RegistryError::PromptMismatch => {
            (StatusCode::CONFLICT, err.to_string())
        }
        RegistryError::NotFound | RegistryError::SessionNotFound => {
            (StatusCode::NOT_FOUND, err.to_string())
        }
        RegistryError::ClientNotAttached => (StatusCode::CONFLICT, err.to_string()),
        RegistryError::Db(msg) => (StatusCode::INTERNAL_SERVER_ERROR, msg.clone()),
    };
    error_response(status, &message)
}

fn json_response<T: serde::Serialize>(status: StatusCode, value: &T) -> Response {
    let body = serde_json::to_string(value).expect("response serializes");
    let mut res = Response::new(Body::from(body));
    *res.status_mut() = status;
    res.headers_mut().insert(
        axum::http::header::CONTENT_TYPE,
        axum::http::HeaderValue::from_static("application/json"),
    );
    res
}

async fn read_json<T: serde::de::DeserializeOwned>(req: Request) -> Result<T, Response> {
    let bytes = axum::body::to_bytes(req.into_body(), usize::MAX)
        .await
        .map_err(|_| error_response(StatusCode::BAD_REQUEST, "failed to decode request"))?;
    serde_json::from_slice(&bytes)
        .map_err(|_| error_response(StatusCode::BAD_REQUEST, "failed to decode request"))
}

async fn list_workspaces(State(state): State<AppState>) -> Response {
    json_response(StatusCode::OK, &state.registry.list())
}

async fn create_workspace(State(state): State<AppState>, req: Request) -> Response {
    let args: proto::Workspace = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    match state.registry.create(args) {
        Ok(ws) => json_response(StatusCode::OK, &ws),
        Err(e) => registry_err_response(e),
    }
}

async fn get_workspace(State(state): State<AppState>, AxumPath(id): AxumPath<String>) -> Response {
    match state.registry.get(&id) {
        Ok(ws) => json_response(StatusCode::OK, &ws),
        Err(e) => registry_err_response(e),
    }
}

async fn delete_workspace(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    Query(q): Query<ClientIdQuery>,
) -> Response {
    match state.registry.delete(&id, &q.client_id) {
        Ok(()) => Response::new(Body::empty()),
        Err(e) => registry_err_response(e),
    }
}

async fn set_current_session_handler(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    Query(q): Query<ClientIdQuery>,
    req: Request,
) -> Response {
    let body: proto::CurrentSession = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    // Go reads client_id from the query; the body only carries the
    // session id.
    match state
        .registry
        .set_current_session(&id, &q.client_id, &body.session_id)
    {
        Ok(()) => Response::new(Body::empty()),
        Err(e) => registry_err_response(e),
    }
}

async fn get_host_context(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
) -> Response {
    match state.registry.host_context(&id) {
        Ok(ctx) => json_response(StatusCode::OK, &ctx),
        Err(e) => registry_err_response(e),
    }
}

async fn set_host_context(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    req: Request,
) -> Response {
    let ctx: proto::HostContext = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    match state.registry.set_host_context(&id, ctx) {
        Ok(()) => Response::new(Body::empty()),
        Err(e) => registry_err_response(e),
    }
}

async fn get_config(State(state): State<AppState>, AxumPath(id): AxumPath<String>) -> Response {
    match state.registry.get(&id) {
        Ok(ws) => {
            let cfg = ws
                .config
                .unwrap_or_else(|| Value::Object(Default::default()));
            json_response(StatusCode::OK, &cfg)
        }
        Err(e) => registry_err_response(e),
    }
}

async fn post_config_set(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    req: Request,
) -> Response {
    let body: ConfigSetRequest = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    if !valid_scope(body.scope) {
        return error_response(StatusCode::BAD_REQUEST, "invalid scope");
    }
    match state.registry.config_apply_set(&id, &body.key, body.value) {
        Ok(()) => {
            publish_config_changed(&state, &id);
            Response::new(Body::empty())
        }
        Err(e) => registry_err_response(e),
    }
}

async fn post_config_remove(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    req: Request,
) -> Response {
    let body: ConfigRemoveRequest = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    if !valid_scope(body.scope) {
        return error_response(StatusCode::BAD_REQUEST, "invalid scope");
    }
    match state.registry.config_apply_remove(&id, &body.key) {
        Ok(()) => {
            publish_config_changed(&state, &id);
            Response::new(Body::empty())
        }
        Err(e) => registry_err_response(e),
    }
}

async fn post_config_model(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    req: Request,
) -> Response {
    let body: ConfigModelRequest = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    if !valid_scope(body.scope) {
        return error_response(StatusCode::BAD_REQUEST, "invalid scope");
    }
    if body.model_type.is_empty() {
        return error_response(StatusCode::BAD_REQUEST, "model_type is required");
    }
    let value = match serde_json::to_value(&body.model) {
        Ok(v) => v,
        Err(_) => return error_response(StatusCode::BAD_REQUEST, "failed to decode request"),
    };
    match state
        .registry
        .config_apply_model(&id, &body.model_type, &value)
    {
        Ok(()) => {
            publish_config_changed(&state, &id);
            Response::new(Body::empty())
        }
        Err(e) => registry_err_response(e),
    }
}

async fn delete_client(
    State(state): State<AppState>,
    AxumPath(client_id): AxumPath<String>,
) -> Response {
    match state.registry.retire_client(&client_id) {
        Ok(()) => Response::new(Body::empty()),
        Err(e) => registry_err_response(e),
    }
}

fn db_session_to_proto(s: &db::Session, is_busy: bool, attached_clients: i64) -> proto::Session {
    proto::Session {
        id: s.id.clone(),
        parent_session_id: s.parent_session_id.clone().unwrap_or_default(),
        title: s.title.clone(),
        message_count: s.message_count,
        prompt_tokens: s.prompt_tokens,
        completion_tokens: s.completion_tokens,
        estimated_usage: false,
        summary_message_id: s.summary_message_id.clone().unwrap_or_default(),
        cost: s.cost,
        channel: s.channel.clone().unwrap_or_default(),
        directory: s.directory.clone().unwrap_or_default(),
        created_at: s.created_at,
        updated_at: s.updated_at,
        is_busy,
        attached_clients,
    }
}

fn db_message_to_proto(m: db::Message) -> proto::Message {
    let parts: Vec<proto::ContentPart> = serde_json::from_str(&m.parts).unwrap_or_default();
    proto::Message {
        id: m.id,
        role: m.role,
        session_id: m.session_id,
        parts,
        model: m.model.unwrap_or_default(),
        model_name: m.model_name.unwrap_or_default(),
        provider: m.provider.unwrap_or_default(),
        prism_model_id: m.prism_model_id.unwrap_or_default(),
        prism_model_name: m.prism_model_name.unwrap_or_default(),
        prism_hypercredit_savings: m.prism_hypercredit_savings,
        prism_dollar_savings: m.prism_dollar_savings,
        created_at: m.created_at,
        updated_at: m.updated_at,
        is_summary_message: m.is_summary_message != 0,
    }
}

async fn list_sessions(State(state): State<AppState>, AxumPath(id): AxumPath<String>) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let result = state.registry.with_db(&id, |db| {
        db.list_sessions()
            .map_err(|e| RegistryError::Db(e.to_string()))
    });
    match result {
        Ok(rows) => {
            let out: Vec<proto::Session> = rows
                .iter()
                .map(|s| {
                    let (busy, attached) = state.registry.session_flags(&id, &s.id);
                    db_session_to_proto(s, busy, attached)
                })
                .collect();
            json_response(StatusCode::OK, &out)
        }
        Err(e) => registry_err_response(e),
    }
}

async fn create_session_handler(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    req: Request,
) -> Response {
    let body: proto::Session = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let sid = if body.id.is_empty() {
        crush_supervisor::workspace::new_uuid()
    } else {
        body.id.clone()
    };
    let params = CreateSessionParams {
        id: sid.clone(),
        parent_session_id: if body.parent_session_id.is_empty() {
            None
        } else {
            Some(body.parent_session_id.clone())
        },
        title: body.title.clone(),
        message_count: body.message_count,
        prompt_tokens: body.prompt_tokens,
        completion_tokens: body.completion_tokens,
        cost: body.cost,
        directory: if body.directory.is_empty() {
            None
        } else {
            Some(body.directory.clone())
        },
    };
    let result = state.registry.with_db(&id, |db| {
        db.create_session(&params)
            .map_err(|e| RegistryError::Db(e.to_string()))
    });
    match result {
        Ok(s) => {
            let (busy, attached) = state.registry.session_flags(&id, &s.id);
            json_response(StatusCode::OK, &db_session_to_proto(&s, busy, attached))
        }
        Err(e) => registry_err_response(e),
    }
}

async fn get_session_handler(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let result = state.registry.with_db(&id, |db| {
        db.get_session(&session_id)
            .map_err(|e| RegistryError::Db(e.to_string()))
    });
    match result {
        Ok(Some(s)) => {
            let (busy, attached) = state.registry.session_flags(&id, &s.id);
            json_response(StatusCode::OK, &db_session_to_proto(&s, busy, attached))
        }
        Ok(None) => registry_err_response(RegistryError::NotFound),
        Err(e) => registry_err_response(e),
    }
}

async fn put_session_handler(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
    req: Request,
) -> Response {
    let body: proto::Session = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let existing = match state.registry.with_db(&id, |db| {
        db.get_session(&session_id)
            .map_err(|e| RegistryError::Db(e.to_string()))
    }) {
        Ok(Some(s)) => s,
        Ok(None) => return registry_err_response(RegistryError::NotFound),
        Err(e) => return registry_err_response(e),
    };
    let params = UpdateSessionParams {
        id: session_id.clone(),
        parent_session_id: if body.parent_session_id.is_empty() {
            existing.parent_session_id.clone()
        } else {
            Some(body.parent_session_id.clone())
        },
        title: if body.title.is_empty() {
            existing.title.clone()
        } else {
            body.title.clone()
        },
        message_count: body.message_count,
        prompt_tokens: body.prompt_tokens,
        completion_tokens: body.completion_tokens,
        cost: body.cost,
        summary_message_id: if body.summary_message_id.is_empty() {
            existing.summary_message_id.clone()
        } else {
            Some(body.summary_message_id.clone())
        },
        channel: if body.channel.is_empty() {
            existing.channel.clone()
        } else {
            Some(body.channel.clone())
        },
        directory: if body.directory.is_empty() {
            existing.directory.clone()
        } else {
            Some(body.directory.clone())
        },
    };
    let result = state.registry.with_db(&id, |db| {
        db.update_session(&params)
            .map_err(|e| RegistryError::Db(e.to_string()))
    });
    match result {
        Ok(s) => {
            let (busy, attached) = state.registry.session_flags(&id, &s.id);
            json_response(StatusCode::OK, &db_session_to_proto(&s, busy, attached))
        }
        Err(e) => registry_err_response(e),
    }
}

async fn delete_session_handler(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let result = state.registry.with_db(&id, |db| {
        db.delete_session(&session_id)
            .map_err(|e| RegistryError::Db(e.to_string()))
    });
    match result {
        Ok(()) => Response::new(Body::empty()),
        Err(e) => registry_err_response(e),
    }
}

async fn list_messages(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let result = state.registry.with_db(&id, |db| {
        db.list_messages(&session_id)
            .map_err(|e| RegistryError::Db(e.to_string()))
    });
    match result {
        Ok(rows) => {
            let out: Vec<proto::Message> = rows.into_iter().map(db_message_to_proto).collect();
            json_response(StatusCode::OK, &out)
        }
        Err(e) => registry_err_response(e),
    }
}

fn db_file_to_proto(f: db::SessionFile) -> proto::File {
    proto::File {
        id: f.id,
        session_id: f.session_id,
        path: f.path,
        content: f.content,
        version: f.version,
        created_at: f.created_at,
        updated_at: f.updated_at,
    }
}

/// `GET .../sessions/{sid}/history` returns the session's tracked
/// history files (`[]proto.File`), mirroring Go's
/// `handleGetWorkspaceSessionHistory` — not messages.
async fn list_session_history(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let result = state.registry.with_db(&id, |db| {
        db.list_session_files(&session_id)
            .map_err(|e| RegistryError::Db(e.to_string()))
    });
    match result {
        Ok(rows) => {
            let out: Vec<proto::File> = rows.into_iter().map(db_file_to_proto).collect();
            json_response(StatusCode::OK, &out)
        }
        Err(e) => registry_err_response(e),
    }
}

async fn create_message_handler(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
    req: Request,
) -> Response {
    let body: proto::CreateMessageParams = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let parts_json = serde_json::to_string(&body.parts).unwrap_or_else(|_| "[]".to_string());
    let params = db::CreateMessageParams {
        id: crush_supervisor::workspace::new_uuid(),
        session_id: session_id.clone(),
        role: body.role.clone(),
        parts: parts_json,
        model: if body.model.is_empty() {
            None
        } else {
            Some(body.model.clone())
        },
        model_name: if body.model_name.is_empty() {
            None
        } else {
            Some(body.model_name.clone())
        },
        provider: if body.provider.is_empty() {
            None
        } else {
            Some(body.provider.clone())
        },
        is_summary_message: 0,
    };
    let result = state.registry.with_db(&id, |db| {
        db.create_message(&params)
            .map_err(|e| RegistryError::Db(e.to_string()))
    });
    match result {
        Ok(m) => json_response(StatusCode::OK, &db_message_to_proto(m)),
        Err(e) => registry_err_response(e),
    }
}

/// `POST /v1/workspaces/{id}/agent`: validates, accepts, and
/// dispatches the run detached from this connection, answering
/// 202 immediately (mirrors Go's `handlePostWorkspaceAgent` /
/// `dispatchRun`). The run's terminal event reaches subscribers on
/// the SSE stream; only the explicit cancel endpoint ends it.
async fn post_agent_message(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    req: Request,
) -> Response {
    let msg: proto::AgentMessage = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    if let Err(err) = validate_call(&msg.session_id, &msg.prompt, &msg.attachments) {
        return error_response(StatusCode::BAD_REQUEST, &err.to_string());
    }
    let supervisor = state.supervisor_for(&id);
    if supervisor.workspace_token().is_cancelled() {
        return error_response(StatusCode::CONFLICT, ERR_WORKSPACE_CLOSING);
    }
    let accepted = supervisor.begin_accepted(&msg.session_id);
    let token = supervisor.workspace_token();
    let session_id = msg.session_id.clone();
    let run_id = msg.run_id.clone();
    tokio::spawn(async move {
        supervisor
            .run_accepted(
                &token,
                accepted,
                &session_id,
                &msg.prompt,
                &run_id,
                msg.hidden_user_message,
                msg.attachments,
            )
            .await;
    });
    let mut res = Response::new(Body::empty());
    *res.status_mut() = StatusCode::ACCEPTED;
    res
}

/// `POST /v1/workspaces/{id}/agent/init`: creates the workspace's
/// supervisor on first use; the body is optional.
async fn post_agent_init(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    req: Request,
) -> Response {
    let bytes = match axum::body::to_bytes(req.into_body(), usize::MAX).await {
        Ok(bytes) => bytes,
        Err(_) => return error_response(StatusCode::BAD_REQUEST, "failed to decode request"),
    };
    if !bytes.is_empty() {
        match serde_json::from_slice::<AgentInitRequest>(&bytes) {
            // Accepted and ignored in P1: there is no MCP
            // initialization for a non-interactive client to await.
            Ok(init) => {
                let _ = init.interactive;
            }
            Err(_) => {
                return error_response(StatusCode::BAD_REQUEST, "failed to decode request");
            }
        }
    }
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let _ = state.supervisor_for(&id);
    Response::new(Body::empty())
}

/// `POST /v1/workspaces/{id}/agent/main`: switches the shared main
/// agent. Refused while a run is live (409), as in Go.
async fn post_agent_main(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    req: Request,
) -> Response {
    let body: AgentSetMainRequest = match read_json(req).await {
        Ok(v) => v,
        Err(r) => return r,
    };
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let Some(supervisor) = state.peek_supervisor(&id) else {
        return error_response(StatusCode::BAD_REQUEST, ERR_AGENT_NOT_INITIALIZED);
    };
    if supervisor.is_any_busy() {
        return error_response(StatusCode::CONFLICT, ERR_AGENT_BUSY);
    }
    match supervisor.set_main_agent(&body.agent_id) {
        Ok(()) => Response::new(Body::empty()),
        Err(err) => error_response(StatusCode::INTERNAL_SERVER_ERROR, &err.to_string()),
    }
}

/// `GET /v1/workspaces/{id}/agent`: model/busy/main-agent info. A
/// workspace with no supervisor yet reports the zero info, exactly
/// as Go does before its coordinator exists.
async fn get_agent_info(State(state): State<AppState>, AxumPath(id): AxumPath<String>) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let Some(supervisor) = state.peek_supervisor(&id) else {
        return json_response(StatusCode::OK, &proto::AgentInfo::default());
    };
    let model_cfg = state
        .registry
        .get(&id)
        .ok()
        .and_then(|ws| ws.config)
        .and_then(|cfg| {
            cfg.get("models")
                .and_then(Value::as_object)
                .and_then(|models| models.get("large").cloned())
        })
        .and_then(|v| serde_json::from_value::<proto::SelectedModel>(v).ok())
        .unwrap_or_default();
    let info = proto::AgentInfo {
        is_busy: supervisor.is_any_busy(),
        is_ready: true,
        model: proto::Model::default(),
        model_cfg,
        main_agent: supervisor.main_agent(),
    };
    json_response(StatusCode::OK, &info)
}

/// `GET .../agent/sessions/{sid}`: the session with its computed
/// busy flag.
async fn get_agent_session(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let result = state.registry.with_db(&id, |db| {
        db.get_session(&session_id)
            .map_err(|e| RegistryError::Db(e.to_string()))
    });
    match result {
        Ok(Some(s)) => {
            let (busy, attached) = state.registry.session_flags(&id, &s.id);
            json_response(StatusCode::OK, &db_session_to_proto(&s, busy, attached))
        }
        Ok(None) => registry_err_response(RegistryError::SessionNotFound),
        Err(e) => registry_err_response(e),
    }
}

/// `POST .../sessions/{sid}/auto-approve`: grants every permission
/// request the session raises from now on, mirroring Go's
/// `handlePostWorkspaceSessionAutoApprove`.
async fn post_session_auto_approve(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
) -> Response {
    match state.registry.auto_approve_session(&id, &session_id) {
        Ok(()) => Response::new(Body::empty()),
        Err(e) => registry_err_response(e),
    }
}

/// `POST .../agent/sessions/{sid}/cancel`: cancels the session's
/// run, pending accepts, and queue.
async fn post_agent_cancel(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    if let Some(supervisor) = state.peek_supervisor(&id) {
        supervisor.cancel(&session_id);
    }
    Response::new(Body::empty())
}

/// `POST .../agent/sessions/{sid}/background`: honest `200 {"moved":
/// false}` until shell background jobs land (P3) — never a 501,
/// matching Go's `bool` contract.
async fn post_agent_background(
    State(state): State<AppState>,
    AxumPath((id, _session_id)): AxumPath<(String, String)>,
    req: Request,
) -> Response {
    let body: Result<AgentBackgroundShellRequest, Response> = read_json(req).await;
    let body = match body {
        Ok(v) if !v.tool_call_id.is_empty() => v,
        _ => return error_response(StatusCode::BAD_REQUEST, "failed to decode request"),
    };
    let _ = body;
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    json_response(StatusCode::OK, &serde_json::json!({ "moved": false }))
}

/// `GET .../prompts/queued`: the queued-prompt count as a bare
/// JSON number, as in Go.
async fn get_queued_prompts(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let queued = state
        .peek_supervisor(&id)
        .map_or(0, |s| s.queued_prompts(&session_id));
    json_response(StatusCode::OK, &queued)
}

/// `GET .../prompts/list`: queued prompt texts.
async fn get_queued_prompts_list(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let list = state
        .peek_supervisor(&id)
        .map_or_else(Vec::new, |s| s.queued_prompts_list(&session_id));
    json_response(StatusCode::OK, &list)
}

/// `POST .../prompts/clear`: drops the queue (settling run-id
/// waiters with cancelled terminals).
async fn post_prompts_clear(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
) -> Response {
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    if let Some(supervisor) = state.peek_supervisor(&id) {
        supervisor.clear_queue(&session_id);
    }
    Response::new(Body::empty())
}

/// `POST .../prompts/notes`: keeps text for the session's next
/// prompt. Starts no run.
async fn post_agent_note(
    State(state): State<AppState>,
    AxumPath((id, session_id)): AxumPath<(String, String)>,
    req: Request,
) -> Response {
    let body: SessionNoteRequest = match read_json::<SessionNoteRequest>(req).await {
        Ok(v) if !v.text.is_empty() => v,
        _ => return error_response(StatusCode::BAD_REQUEST, "failed to decode request"),
    };
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    state.supervisor_for(&id).add_note(&session_id, &body.text);
    Response::new(Body::empty())
}

async fn handle_health(State(state): State<AppState>) -> Response {
    if state.closing() {
        return error_response(StatusCode::SERVICE_UNAVAILABLE, ERR_SHUTTING_DOWN);
    }
    Response::new(Body::empty())
}

async fn handle_version() -> Json<VersionInfo> {
    Json(VersionInfo::current())
}

async fn handle_control(State(state): State<AppState>, req: Request) -> Response {
    // Parse the body manually so a malformed payload answers with the
    // Go handler's 400 shape instead of axum's rejection text.
    let bytes = match axum::body::to_bytes(req.into_body(), usize::MAX).await {
        Ok(bytes) => bytes,
        Err(_) => return error_response(StatusCode::BAD_REQUEST, "failed to decode request"),
    };
    let req: proto::ServerControl = match serde_json::from_slice(&bytes) {
        Ok(req) => req,
        Err(_) => return error_response(StatusCode::BAD_REQUEST, "failed to decode request"),
    };
    match req.command.as_str() {
        proto::COMMAND_SHUTDOWN | proto::COMMAND_SHUTDOWN_IF_IDLE => {
            if !state.shutdown_if_idle(&req.command) {
                return error_response(StatusCode::CONFLICT, ERR_NOT_IDLE);
            }
            // Answer before draining so the requester sees acceptance.
            tokio::spawn(async move {
                tokio::time::sleep(std::time::Duration::from_millis(50)).await;
                state.fire_shutdown();
            });
            Response::new(Body::empty())
        }
        _ => error_response(StatusCode::BAD_REQUEST, "unknown command"),
    }
}

async fn not_implemented(_req: Request) -> Response {
    error_response(StatusCode::NOT_IMPLEMENTED, NOT_IMPLEMENTED)
}

fn error_response(status: StatusCode, message: &str) -> Response {
    let body = serde_json::to_string(&proto::Error {
        message: message.to_string(),
    })
    .expect("static error body serializes");
    let mut res = Response::new(Body::from(body));
    *res.status_mut() = status;
    res.headers_mut().insert(
        axum::http::header::CONTENT_TYPE,
        axum::http::HeaderValue::from_static("application/json"),
    );
    res
}

/// Publishes `config_changed` for a workspace after a successful
/// config mutation, mirroring Go's `announceConfigChanged`.
fn publish_config_changed(state: &AppState, workspace_id: &str) {
    let payload = events::ConfigChanged {
        workspace_id: workspace_id.to_string(),
    }
    .as_value();
    state.broker.publish(
        workspace_id,
        events::payload_type::CONFIG_CHANGED,
        events::event_type::UPDATED,
        payload,
    );
}

/// Registry-backed root-session resolver for [`events::deliver_to_client`].
struct RegistryRootResolver<'a> {
    registry: &'a Registry,
    workspace_id: &'a str,
}

impl events::RootResolver for RegistryRootResolver<'_> {
    fn root_session_id(&self, session_id: &str) -> Result<String, events::RootResolveError> {
        self.registry
            .root_session_id(self.workspace_id, session_id)
            .map_err(|_| events::RootResolveError)
    }
}

/// One SSE frame: `data: {json}\n\n`. Frames are flushed per event by
/// the transport once the stream yields them (axum/hyper writes each
/// yielded chunk immediately for HTTP/1.1 streamed bodies).
fn sse_frame(payload: &Payload) -> Vec<u8> {
    let data = serde_json::to_string(payload).unwrap_or_else(|_| "{}".to_string());
    format!("data: {data}\n\n").into_bytes()
}

/// Hand-rolled `Stream` over a broker [`Subscription`] that applies
/// Go's per-client delivery filter before yielding frames. Overflow
/// or broker close ends the stream (returns `None`), matching Go's
/// overflow arm in `handleGetWorkspaceEvents`.
struct EventStream {
    sub: Subscription,
    registry: Registry,
    workspace_id: String,
    client_id: String,
}

impl futures_core::Stream for EventStream {
    type Item = Result<bytes::Bytes, std::io::Error>;

    fn poll_next(
        mut self: std::pin::Pin<&mut Self>,
        cx: &mut std::task::Context<'_>,
    ) -> std::task::Poll<Option<Self::Item>> {
        let this = &mut *self;
        loop {
            match this.sub.poll_recv(cx) {
                std::task::Poll::Ready(Some(payload)) => {
                    let (current, reported) = this
                        .registry
                        .client_current_session(&this.workspace_id, &this.client_id);
                    let resolver = RegistryRootResolver {
                        registry: &this.registry,
                        workspace_id: &this.workspace_id,
                    };
                    if events::deliver_to_client(
                        &payload.payload_type,
                        &payload.payload,
                        current.as_deref(),
                        reported,
                        &resolver,
                    ) {
                        return std::task::Poll::Ready(Some(Ok(bytes::Bytes::from(sse_frame(
                            &payload,
                        )))));
                    }
                    // Scoped out for this client: keep polling for
                    // the next event.
                    continue;
                }
                std::task::Poll::Ready(None) => return std::task::Poll::Ready(None),
                std::task::Poll::Pending => return std::task::Poll::Pending,
            }
        }
    }
}

/// `GET /v1/workspaces/{id}/events`: streams workspace events as
/// Server-Sent Events, mirroring Go's `handleGetWorkspaceEvents`:
/// subscribe before attach, headers flushed on connect (the body
/// stream's first poll yields the headers chunk immediately via the
/// empty priming yield below — axum writes response headers as soon
/// as the handler returns, before any body chunk), replay hooks are
/// no-ops in Rust mode, and the stream ends on overflow.
async fn handle_workspace_events(
    State(state): State<AppState>,
    AxumPath(id): AxumPath<String>,
    Query(q): Query<ClientIdQuery>,
) -> Response {
    // requireClientID parity: empty or non-UUID `client_id` is a 400.
    if q.client_id.is_empty() {
        return error_response(StatusCode::BAD_REQUEST, "client_id is required");
    }
    if crush_supervisor::workspace::validate_client_id(&q.client_id).is_err() {
        return error_response(StatusCode::BAD_REQUEST, "client_id is not a valid UUID");
    }
    let client_id = q.client_id.clone();

    // Subscribe to the event broker BEFORE attaching the client so
    // that once the client appears attached, any published event is
    // delivered rather than dropped on a not-yet-registered stream.
    // A missing workspace errors before attaching, as in Go.
    if state.registry.get(&id).is_err() {
        return registry_err_response(RegistryError::NotFound);
    }
    let sub = state.broker.subscribe(&id);
    if let Err(e) = state.registry.attach_client(&id, &client_id) {
        return registry_err_response(e);
    }

    // Replay hooks for host-theme / client-sessions are no-ops in
    // Rust mode: no replay frames are written (the Go replay
    // endpoints remain 501 here).

    let stream = EventStream {
        sub,
        registry: state.registry.clone(),
        workspace_id: id.clone(),
        client_id: client_id.clone(),
    };
    let registry = state.registry.clone();
    let ws_id = id.clone();
    let cid = client_id.clone();
    struct DetachGuard {
        registry: Registry,
        ws: String,
        cid: String,
    }
    impl Drop for DetachGuard {
        fn drop(&mut self) {
            self.registry.detach_client(&self.ws, &self.cid);
        }
    }
    // Construct the detach guard BEFORE the priming yield (and
    // before the stream future is ever polled): a client disconnect
    // while suspended at the priming yield must still detach.
    let _guard = DetachGuard {
        registry: registry.clone(),
        ws: ws_id.clone(),
        cid: cid.clone(),
    };
    let _guard = Arc::new(_guard);
    let body = Body::from_stream(async_stream::stream! {
        // Captured by the stream future: keeping `_guard` itself
        // alive here (i.e. constructed BEFORE the priming yield
        // above) means dropping this future — on disconnect at any
        // suspension point, including before the first poll — runs
        // the detach.
        let _hold = _guard.clone();
        // Priming chunk: forces axum/hyper to send the response
        // headers immediately on connect, before any event. It is
        // empty, so clients see only the 200 + headers flush.
        yield Ok::<bytes::Bytes, std::io::Error>(bytes::Bytes::new());
        let mut stream = stream;
        use futures_util::StreamExt as _;
        while let Some(r) = stream.next().await {
            yield r;
        }
        drop(stream);
    });

    let mut res = Response::new(body);
    *res.status_mut() = StatusCode::OK;
    res.headers_mut().insert(
        HeaderName::from_static("content-type"),
        axum::http::HeaderValue::from_static("text/event-stream"),
    );
    res.headers_mut().insert(
        HeaderName::from_static("cache-control"),
        axum::http::HeaderValue::from_static("no-cache"),
    );
    res.headers_mut().insert(
        HeaderName::from_static("connection"),
        axum::http::HeaderValue::from_static("keep-alive"),
    );
    res
}

/// Serves the router on `host`'s listener until shutdown is signaled.
/// Returns once graceful shutdown has completed.
///
/// Fail-closed binding: the router is built from `state` re-bound to
/// `host` ([`AppState::rebound_to`]), so `serve(Host::Tcp(..),
/// AppState::new())` (or any unix-bound state) cannot silently run
/// unguarded — the network/addr always match the actual listener via
/// `for_host`. The caller's state handles (health/clossing checks,
/// shutdown registration) remain valid because re-binding shares the
/// inner closing/shutdown-slot.
pub async fn serve(host: Host, state: AppState) -> io::Result<()> {
    let state = state.rebound_to(&host);
    let app = router(state.clone());
    let (shutdown_tx, shutdown_rx) = oneshot::channel::<()>();
    state.register_shutdown(shutdown_tx);

    match host {
        Host::Unix(path) => {
            ensure_parent_dir(&path)?;
            let bound = bind_unix_locked(&path).await?;
            if bound.removed_stale {
                eprintln!("Removed stale socket before binding: {}", path.display());
            }
            let bound_meta = bound.bound;
            let serve_result = axum::serve(bound.listener, app)
                .with_graceful_shutdown(async move {
                    let _ = shutdown_rx.await;
                })
                .await;
            // Remove the socket file only while the path still refers
            // to the socket this listener bound, so a replacement
            // server's socket is never deleted.
            remove_bound_socket(&path, &bound_meta);
            serve_result
        }
        Host::Abstract(name) => {
            let listener = bind_abstract(&name).await?;
            axum::serve(listener, app)
                .with_graceful_shutdown(async move {
                    let _ = shutdown_rx.await;
                })
                .await
        }
        Host::Tcp(addr) => {
            let listener = TcpListener::bind(addr).await?;
            axum::serve(listener, app)
                .with_graceful_shutdown(async move {
                    let _ = shutdown_rx.await;
                })
                .await
        }
    }
}

fn ensure_parent_dir(path: &Path) -> io::Result<()> {
    if let Some(parent) = path.parent()
        && !parent.as_os_str().is_empty()
    {
        std::fs::create_dir_all(parent)?;
    }
    Ok(())
}

/// A bound filesystem unix listener plus the metadata of the socket
/// file it created, for same-file checks on cleanup.
struct BoundUnix {
    listener: UnixListener,
    removed_stale: bool,
    bound: std::fs::Metadata,
}

/// Binds a filesystem unix listener under an exclusive lock on
/// `{path}.lock`, self-healing from a stale socket file: a path that
/// exists but refuses connections with ECONNREFUSED holds no live
/// listener and is removed before binding. The probe, removal, bind,
/// and permission restriction all run under the lock, so servers
/// starting at once on the same path take turns and one can never
/// unlink a socket another has just bound. The lock file is never
/// removed, because the lock is keyed by inode rather than path.
async fn bind_unix_locked(path: &Path) -> io::Result<BoundUnix> {
    let lock_path = lock_path_for(path);
    let _lock = acquire_file_lock(&lock_path)?;

    let mut removed_stale = false;
    if std::fs::metadata(path).is_ok() && probe_stale(path).await {
        match std::fs::remove_file(path) {
            Ok(()) => removed_stale = true,
            Err(e) if e.kind() == io::ErrorKind::NotFound => {}
            Err(e) => return Err(e),
        }
    }

    let listener = UnixListener::bind(path)?;
    // The socket is created with the process umask, which may let
    // other users connect when it lives in a shared directory such as
    // /tmp. Restrict it to its owner; a failure fails the bind, as in
    // the Go server.
    if let Err(e) = chmod_owner_only(path) {
        drop(listener);
        return Err(e);
    }
    let bound = std::fs::metadata(path)?;
    Ok(BoundUnix {
        listener,
        removed_stale,
        bound,
    })
}

fn lock_path_for(path: &Path) -> std::path::PathBuf {
    let mut os = path.as_os_str().to_os_string();
    os.push(".lock");
    std::path::PathBuf::from(os)
}

/// Acquires an exclusive advisory lock on the file at `lock_path`,
/// blocking with a bounded wait. The lock file is created if absent
/// and never unlinked. The returned guard releases the lock on drop.
fn acquire_file_lock(lock_path: &Path) -> io::Result<FileLockGuard> {
    use std::os::unix::fs::OpenOptionsExt;
    let file = std::fs::OpenOptions::new()
        .read(true)
        .write(true)
        .create(true)
        .truncate(false)
        .mode(0o600)
        .open(lock_path)
        .map_err(|e| io::Error::new(e.kind(), format!("lock socket path: {e}")))?;
    // SAFETY: flock on our own fd; no aliasing concerns.
    let deadline = std::time::Instant::now() + SOCKET_LOCK_TIMEOUT;
    loop {
        let rc = unsafe { libc::flock(file.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) };
        if rc == 0 {
            return Ok(FileLockGuard { file });
        }
        let err = io::Error::last_os_error();
        if err.raw_os_error() != Some(libc::EWOULDBLOCK) {
            return Err(io::Error::new(
                err.kind(),
                format!("lock socket path: flock failed: {err}"),
            ));
        }
        if std::time::Instant::now() >= deadline {
            return Err(io::Error::new(
                io::ErrorKind::TimedOut,
                format!(
                    "lock socket path: timed out after {:?} waiting for {}",
                    SOCKET_LOCK_TIMEOUT,
                    lock_path.display()
                ),
            ));
        }
        std::thread::sleep(std::time::Duration::from_millis(10));
    }
}

struct FileLockGuard {
    file: std::fs::File,
}

impl Drop for FileLockGuard {
    fn drop(&mut self) {
        // SAFETY: unlocking our own fd; errors are not actionable.
        unsafe {
            libc::flock(self.file.as_raw_fd(), libc::LOCK_UN);
        }
    }
}

/// Probes whether the socket file at `path` is stale: it exists, is a
/// socket, and a short dial either fails with a stale-classified error
/// (ECONNREFUSED or ENOENT) or times out as not stale. A successful
/// dial means a live listener owns the socket.
async fn probe_stale(path: &Path) -> bool {
    match std::fs::metadata(path) {
        Ok(meta) if meta.file_type().is_socket() => {}
        _ => return false,
    }
    match tokio::time::timeout(
        STALE_SOCKET_DIAL_TIMEOUT,
        tokio::net::UnixStream::connect(path),
    )
    .await
    {
        Ok(Ok(_stream)) => false,
        Ok(Err(e)) => is_stale_socket_err(&e),
        Err(_) => false,
    }
}

fn is_stale_socket_err(err: &io::Error) -> bool {
    err.raw_os_error() == Some(libc::ECONNREFUSED) || err.kind() == io::ErrorKind::NotFound
}

fn chmod_owner_only(path: &Path) -> io::Result<()> {
    use std::os::unix::fs::PermissionsExt;
    let mut perms = std::fs::metadata(path)?.permissions();
    perms.set_mode(0o600);
    std::fs::set_permissions(path, perms)
}

/// Removes the socket file at `path` only while it still refers to the
/// same file (inode and device) the listener bound. Checked while the
/// listener is still bound by the caller sequence in `serve`, so the
/// inode cannot have been reused by another file.
fn remove_bound_socket(path: &Path, bound: &std::fs::Metadata) {
    if let Ok(meta) = std::fs::metadata(path)
        && meta.dev() == bound.dev()
        && meta.ino() == bound.ino()
    {
        let _ = std::fs::remove_file(path);
    }
}

/// Binds a Linux abstract unix listener on a raw fd, then converts it
/// to a tokio listener. The fd is made nonblocking before conversion:
/// tokio's `from_std` requires it and panics otherwise.
async fn bind_abstract(name: &str) -> io::Result<UnixListener> {
    let (addr, addrlen) = socket_addr_abstract(name);
    // SAFETY: plain socket/bind syscalls with no aliasing concerns.
    let fd = unsafe {
        let fd = libc::socket(libc::AF_UNIX, libc::SOCK_STREAM | libc::SOCK_CLOEXEC, 0);
        if fd < 0 {
            return Err(io::Error::last_os_error());
        }
        let rc = libc::bind(
            fd,
            &addr as *const libc::sockaddr_un as *const libc::sockaddr,
            addrlen,
        );
        if rc != 0 {
            let err = io::Error::last_os_error();
            libc::close(fd);
            return Err(err);
        }
        if libc::listen(fd, 128) != 0 {
            let err = io::Error::last_os_error();
            libc::close(fd);
            return Err(err);
        }
        let flags = libc::fcntl(fd, libc::F_GETFL, 0);
        if flags < 0 {
            let err = io::Error::last_os_error();
            libc::close(fd);
            return Err(err);
        }
        if libc::fcntl(fd, libc::F_SETFL, flags | libc::O_NONBLOCK) != 0 {
            let err = io::Error::last_os_error();
            libc::close(fd);
            return Err(err);
        }
        fd
    };
    let std_listener = {
        use std::os::unix::io::FromRawFd;
        // SAFETY: fd is a listening, nonblocking socket created above
        // and not used elsewhere.
        unsafe { std::os::unix::net::UnixListener::from_raw_fd(fd) }
    };
    UnixListener::from_std(std_listener)
}

/// Builds an abstract `sockaddr_un` (leading NUL byte, then the name)
/// and its exact length: offsetof(sun_path) + 1 + name length.
fn socket_addr_abstract(name: &str) -> (libc::sockaddr_un, libc::socklen_t) {
    let mut addr: libc::sockaddr_un = unsafe { std::mem::zeroed() };
    addr.sun_family = libc::AF_UNIX as libc::sa_family_t;
    let bytes = name.as_bytes();
    let len = bytes.len().min(addr.sun_path.len() - 1);
    addr.sun_path[0] = 0;
    for (dst, src) in addr.sun_path.iter_mut().skip(1).zip(bytes.iter().take(len)) {
        *dst = *src as libc::c_char;
    }
    let offset = addr.sun_path.as_ptr() as usize - &addr as *const libc::sockaddr_un as usize;
    let addrlen = (offset + 1 + len) as libc::socklen_t;
    (addr, addrlen)
}

#[cfg(test)]
mod tests {
    use super::*;

    /// `serve` re-binding: an unbound (fail-closed `new()`) state must
    /// guard a TCP listener; raw `router(new())` must already reject
    /// an evil Host (never the old unix-bypass default).
    #[tokio::test]
    async fn rebound_state_guards_tcp_and_new_is_fail_closed() {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move {
            axum::serve(
                listener,
                router(AppState::new().rebound_to(&Host::Tcp(addr))),
            )
            .await
            .unwrap();
        });
        tokio::time::sleep(std::time::Duration::from_millis(50)).await;
        let mut stream = tokio::net::TcpStream::connect(addr).await.unwrap();
        use tokio::io::AsyncWriteExt;
        stream
            .write_all(
                b"GET /v1/health HTTP/1.1\r\nHost: evil.example\r\nConnection: close\r\n\r\n",
            )
            .await
            .unwrap();
        let mut out = String::new();
        tokio::io::AsyncReadExt::read_to_string(&mut stream, &mut out)
            .await
            .unwrap();
        assert!(out.contains("403"), "rebound state must guard TCP: {out}");
        server.abort();

        // Fail-closed default: binding is tcp, never unix-bypass.
        assert_eq!(AppState::new().binding().0, "tcp");
        assert_eq!(AppState::new().binding().1, "");
        assert!(!AppState::new().is_allowed_host("evil.example"));
        assert!(AppState::new().is_allowed_host("localhost"));
        // serve(Host::Tcp, AppState::new()) path: rebound binding matches host.
        let host = Host::Tcp("127.0.0.1:8080".parse().unwrap());
        assert_eq!(
            AppState::new().rebound_to(&host).binding(),
            ("tcp".to_string(), "127.0.0.1:8080".to_string())
        );
        // And a unix-bound state rebound to TCP is tcp (mismatch impossible).
        let unix = Host::Unix(std::path::PathBuf::from("/tmp/x.sock"));
        assert_eq!(
            AppState::for_host(&unix).rebound_to(&host).binding().0,
            "tcp"
        );
    }

    /// Zone-strip accept must stay exact: IPv4+zone and empty zone are
    /// not Go IPs; IPv6+zone is.
    #[test]
    fn parse_addr_go_zone_rules() {
        assert!(parse_addr_go("fe80::1%lo"));
        assert!(parse_addr_go("::1%eth0"));
        assert!(!parse_addr_go("127.0.0.1%lo"));
        assert!(!parse_addr_go("fe80::1%"));
        // "%25" in a raw Host is literal '%'+zone text for netip (zone
        // "25lo" after the '%'), which Go accepts as a scoped addr.
        assert!(parse_addr_go("fe80::1%25lo"));
    }

    /// `split_host_port`/`hostname_of` mirror Go's `URL.Hostname()`.
    #[test]
    fn split_host_port_matches_go() {
        // Post-']' remainder must be empty or :port; junk stays whole.
        assert_eq!(hostname_of("[::1]evil"), "[::1]evil");
        assert_eq!(hostname_of("[::1]:8080"), "::1");
        assert_eq!(hostname_of("[::1]:"), "::1");
        assert_eq!(hostname_of("[::1]:abc"), "[::1]:abc");
        assert_eq!(hostname_of("[fe80::1%lo]:8080"), "fe80::1%lo");
        // Empty port strips; non-numeric port does not.
        assert_eq!(hostname_of("localhost:"), "localhost");
        assert_eq!(hostname_of("localhost:abc"), "localhost:abc");
        assert_eq!(hostname_of("127.0.0.1:8080"), "127.0.0.1");
        assert_eq!(hostname_of("127.0.0.1"), "127.0.0.1");
    }

    /// `is_allowed_host` end-to-end for the review's divergence cases.
    #[test]
    fn is_allowed_host_divergence_cases() {
        let state = AppState::for_host(&Host::Tcp("127.0.0.1:8080".parse().unwrap()));
        // Over-allow fixed: junk after ']' is not the bracketed IP.
        assert!(!state.is_allowed_host("[::1]evil"));
        // Zone accepted (Go netip.ParseAddr), bare and bracketed.
        assert!(state.is_allowed_host("fe80::1%lo"));
        assert!(state.is_allowed_host("[fe80::1%lo]:8080"));
        assert!(state.is_allowed_host("[fe80::1%lo]"));
        // Empty port accepted as Go's validOptionalPort.
        assert!(state.is_allowed_host("localhost:"));
        assert!(state.is_allowed_host("127.0.0.1:"));
        // Non-numeric port: whole string is host -> rejected.
        assert!(!state.is_allowed_host("localhost:abc"));
        assert!(!state.is_allowed_host("evil.example"));
        assert!(state.is_allowed_host("LOCALHOST"));
        assert!(state.is_allowed_host("127.0.0.1:9999"));
    }

    /// `origin_host` mirrors Go `url.Parse(...).Host`.
    #[test]
    fn origin_host_matches_go() {
        // Userinfo stripped (last '@').
        assert_eq!(
            origin_host("http://user@localhost").as_deref(),
            Some("localhost")
        );
        assert_eq!(
            origin_host("http://user:pass@localhost:8080/x").as_deref(),
            Some("localhost:8080")
        );
        // Scheme-relative authority.
        assert_eq!(
            origin_host("//localhost:8080/p").as_deref(),
            Some("localhost:8080")
        );
        assert_eq!(
            origin_host("//user@localhost").as_deref(),
            Some("localhost")
        );
        // Bracket junk / invalid port / non-IP brackets are Go errors.
        assert_eq!(origin_host("http://[::1]evil"), None);
        assert_eq!(origin_host("http://[::1]:abc"), None);
        assert_eq!(origin_host("http://[localhost]/"), None);
        assert_eq!(
            origin_host("http://[::1]:8080/x").as_deref(),
            Some("[::1]:8080")
        );
        assert_eq!(origin_host("foo"), None);
        // Empty port is Go-valid; non-numeric port is a Go error.
        assert_eq!(
            origin_host("http://localhost:").as_deref(),
            Some("localhost:")
        );
        assert_eq!(origin_host("http://localhost:abc"), None);
    }
}
