//! In-memory workspace registry and lifecycle.
//!
//! Mirrors the execution-subset semantics of Go's `internal/backend`:
//! workspaces are first-wins on duplicate create (keyed by resolved
//! path), clients hold claims on the workspaces they created, and the
//! server only shuts down when idle (no live workspaces and no
//! creates in flight). Agent runs do not exist yet; the teardown path
//! already runs the per-workspace cancel hook later tasks will wire
//! runs into, and closes the workspace's DB handle.
//!
//! Each workspace's DB lives in its own resolved data directory
//! (see `resolve_data_dir`), and workspaces that resolve to the
//! same directory share one pooled, flock-locked connection via
//! [`crate::db::DbPool`] — mirroring Go's per-workspace
//! `db.Connect(..., WithDataDirLock(true))` over its refcounted
//! pool. The server-level data directory carried by the registry
//! is never a workspace DB fallback.

use std::collections::{HashMap, HashSet};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};

use serde_json::Value;

use crate::config_sync::ConfigSnapshot;
use crate::db::{self, Db, DbPool};
use crate::proto;

/// Why a registry operation failed. `Display` strings mirror the Go
/// backend error texts so HTTP handlers can forward them verbatim.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum RegistryError {
    /// Create refused because the server is shutting down.
    Closing,
    /// `path` was empty on create.
    PathRequired,
    /// Client id empty or not a UUID.
    InvalidClientId,
    /// Client previously retired via `DELETE /v1/clients/{id}`.
    ClientRetired,
    /// A duplicate create disagrees on channels.
    ChannelMismatch,
    /// A duplicate create disagrees on prompts.
    PromptMismatch,
    /// No workspace with that id.
    NotFound,
    /// No session with that id.
    SessionNotFound,
    /// The client holds no live stream claim on the workspace.
    ClientNotAttached,
    /// Opening the workspace DB failed.
    Db(String),
}

impl std::fmt::Display for RegistryError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            RegistryError::Closing => write!(f, "server is shutting down"),
            RegistryError::PathRequired => write!(f, "path is required"),
            RegistryError::InvalidClientId => write!(f, "invalid client_id"),
            RegistryError::ClientRetired => write!(f, "client has been retired"),
            RegistryError::ChannelMismatch => write!(
                f,
                "requested channels differ from the existing workspace; channels are an explicit opt-in and are not shared across duplicate creates"
            ),
            RegistryError::PromptMismatch => write!(
                f,
                "another Crush session already has this directory open with different prompts; --prompt only applies to the session that opens it, so close the others and try again"
            ),
            RegistryError::NotFound => write!(f, "workspace not found"),
            RegistryError::SessionNotFound => write!(f, "session not found"),
            RegistryError::ClientNotAttached => write!(f, "client not attached"),
            RegistryError::Db(msg) => write!(f, "{msg}"),
        }
    }
}

impl std::error::Error for RegistryError {}

impl From<db::DbError> for RegistryError {
    fn from(e: db::DbError) -> Self {
        RegistryError::Db(e.to_string())
    }
}

/// One client's claim on a workspace.
#[derive(Debug, Clone, Default)]
struct ClientState {
    /// Live SSE streams. SSE arrives in Task 6; until then creates
    /// register a hold with `streams == 0` and `attach_client` (called
    /// by the streams endpoint) bumps it.
    streams: i64,
    /// Session this client is viewing; empty means none selected.
    current_session_id: String,
    /// Whether the client ever reported a current session.
    session_reported: bool,
    /// The client gave up its claim explicitly (`DELETE` workspace)
    /// while streams were still open. Mirrors Go's `released`: the
    /// workspace survives until the final stream detaches, which then
    /// forgets the entry immediately (skipping the detach grace,
    /// itself deferred to Task 6).
    released: bool,
    /// Present while the claim is timer-held (creation hold before
    /// the first stream, or detach grace). Grace timers are deferred
    /// to Task 6; the flag itself gates the detach-forget path the way
    /// Go's `holdTimer != nil` check does.
    hold: bool,
}

/// A hosted workspace: its wire description plus runtime state.
pub struct Workspace {
    /// Wire representation handed to clients.
    proto: proto::Workspace,
    /// Resolved absolute path; the dedup key.
    resolved_path: String,
    /// Synced config snapshot (the `config` wire value, mutable).
    config: ConfigSnapshot,
    /// Per-client claims.
    clients: HashMap<String, ClientState>,
    /// Host context set by the hosting application.
    host_context: proto::HostContext,
    /// Host theme name set via the theme endpoints (Task 6 scope; the
    /// value is stored so later tasks can serve it). Empty when unset.
    pub host_theme: String,
    /// Pool key of this workspace's resolved data directory; the
    /// shared pooled connection is released (last ref closes it
    /// and drops the directory lock) when the workspace shuts down.
    db_dir: Option<PathBuf>,
    /// The registry's DB pool, held so `shutdown` can release this
    /// workspace's reference without registry access.
    db_pool: Option<Arc<DbPool>>,
    /// Cancel hooks for runs hosted by this workspace. Runs arrive in
    /// Task 8; delete fires every hook before closing the DB handle.
    pub run_cancels: Vec<Box<dyn FnOnce() + Send>>,
    /// Sessions whose permission requests are granted without
    /// prompting (`POST .../sessions/{sid}/auto-approve`). The
    /// permission service that consults this set lands with the P4
    /// tool port; the flag is recorded now so `crush run` attach
    /// matches the Go server contract.
    auto_approved_sessions: HashSet<String>,
}

impl std::fmt::Debug for Workspace {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Workspace")
            .field("id", &self.proto.id)
            .field("path", &self.proto.path)
            .finish_non_exhaustive()
    }
}

impl Workspace {
    /// Registers (or refreshes) a client's hold claim without a stream.
    /// A duplicate create from a timer-held claim re-arms it and
    /// supersedes any earlier explicit release: the client is coming
    /// back. Live stream counts are left alone.
    fn register_client(&mut self, client_id: &str) {
        let entry = self.clients.entry(client_id.to_string()).or_default();
        entry.released = false;
        if entry.streams == 0 {
            entry.hold = true;
        }
    }

    /// Forgets a client's claim entry entirely (mirrors Go's
    /// `forgetClient` minus the SSE publish, which is Task 6).
    fn forget_client(&mut self, client_id: &str) {
        self.clients.remove(client_id);
    }

    /// Number of clients with at least one live stream viewing
    /// `session_id` (creation holds do not count), as in Go's
    /// `AttachedClientsForSession`.
    pub fn attached_clients_for_session(&self, session_id: &str) -> i64 {
        self.clients
            .values()
            .filter(|c| c.streams > 0 && c.current_session_id == session_id)
            .count() as i64
    }

    /// Cancels hosted runs and releases this workspace's pooled DB
    /// reference. Called once when the workspace leaves the
    /// registry; the last release for a data directory closes the
    /// shared connection and releases its lock.
    pub fn shutdown(&mut self) {
        let cancels: Vec<Box<dyn FnOnce() + Send>> = std::mem::take(&mut self.run_cancels);
        for cancel in cancels {
            cancel();
        }
        if let Some(key) = self.db_dir.take()
            && let Some(pool) = self.db_pool.take()
        {
            pool.release(&key);
        }
    }

    /// Returns the workspace's proto view, with the synced config
    /// snapshot reflected into the `config` field. The creator's
    /// `env` is stripped (Go parity: proto responses must not leak
    /// workspace Env); the internal copy is kept for first-wins
    /// mismatch logging on duplicate creates.
    pub fn to_proto(&self) -> proto::Workspace {
        let mut out = self.proto.clone();
        out.env.clear();
        let snapshot_nonempty = match self.config.as_value() {
            Value::Object(map) => !map.is_empty(),
            Value::Null => false,
            _ => true,
        };
        if out.config.is_some() || snapshot_nonempty {
            out.config = Some(self.config.as_value().clone());
        }
        out
    }
}

struct RegistryInner {
    workspaces: HashMap<String, Workspace>,
    /// Resolved path -> workspace id, for first-wins dedup.
    path_index: HashMap<String, String>,
    /// Retired client ids; never pruned (see Go's Backend).
    retired: HashMap<String, ()>,
    /// Creates committed to the slow path but not yet registered.
    pending: usize,
    /// Latched once shutdown is committed.
    closing: bool,
    /// False on an explicitly started server (`crush server`): idle
    /// shutdown is refused outright, mirroring Go's `idleShutdown`.
    /// Spawned servers keep the default true.
    idle_shutdown: bool,
    /// False on an explicitly started server: claims ending do not
    /// tear workspaces down (headless work continues). Mirrors Go's
    /// `autoClose`.
    auto_close: bool,
}

/// Thread-safe workspace registry shared by the HTTP server.
#[derive(Clone)]
pub struct Registry {
    inner: Arc<Mutex<RegistryInner>>,
    /// Server-level data directory from `--data-dir`. Retained for
    /// constructor compatibility only: workspace DBs resolve their
    /// directory per workspace (see `resolve_data_dir`), never
    /// from this value.
    data_dir: PathBuf,
    /// Refcounted pool of locked, shared DB connections keyed by
    /// resolved per-workspace data directory.
    db_pool: Arc<DbPool>,
    /// Busy-session probe set: `(workspace_id, session_id)` pairs a
    /// run supervisor currently reports busy (active or accepted).
    /// A leaf lock: it is never held while acquiring another lock,
    /// so supervisors may mirror into it under their own lock.
    session_busy: Arc<Mutex<HashSet<(String, String)>>>,
}

impl std::fmt::Debug for Registry {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Registry").finish_non_exhaustive()
    }
}

impl Default for Registry {
    fn default() -> Self {
        Self::new(PathBuf::new())
    }
}

impl Registry {
    /// Creates an empty registry. `data_dir` is the server-level
    /// directory (kept for compatibility); workspace DBs resolve
    /// per workspace at create time.
    pub fn new(data_dir: PathBuf) -> Self {
        Self::for_data_dir(data_dir, true, true)
    }

    /// Creates a registry for an explicitly started server: idle
    /// shutdown refused and workspace auto-close disabled, mirroring
    /// Go's `DisableIdleShutdown`/`DisableWorkspaceAutoClose`.
    pub fn explicit(data_dir: PathBuf) -> Self {
        Self::for_data_dir(data_dir, false, false)
    }

    fn for_data_dir(data_dir: PathBuf, idle_shutdown: bool, auto_close: bool) -> Self {
        Registry {
            inner: Arc::new(Mutex::new(RegistryInner {
                workspaces: HashMap::new(),
                path_index: HashMap::new(),
                retired: HashMap::new(),
                pending: 0,
                closing: false,
                idle_shutdown,
                auto_close,
            })),
            data_dir,
            db_pool: Arc::new(DbPool::new()),
            session_busy: Arc::new(Mutex::new(HashSet::new())),
        }
    }

    fn lock(&self) -> std::sync::MutexGuard<'_, RegistryInner> {
        self.inner.lock().expect("registry mutex poisoned")
    }

    fn admit_locked(inner: &RegistryInner, client_id: &str) -> Result<(), RegistryError> {
        if inner.closing {
            return Err(RegistryError::Closing);
        }
        if inner.retired.contains_key(client_id) {
            return Err(RegistryError::ClientRetired);
        }
        Ok(())
    }

    /// Creates a workspace from `args`, or returns the existing one
    /// for the same resolved path (first-wins: the new request's
    /// flags are logged and ignored, except that channel or prompt
    /// disagreements are refused outright, as in Go).
    ///
    /// `args.id` is ignored: the server mints the id, again as in Go.
    pub fn create(&self, args: proto::Workspace) -> Result<proto::Workspace, RegistryError> {
        if args.path.is_empty() {
            return Err(RegistryError::PathRequired);
        }
        let client_id = validate_client_id(&args.client_id)?;
        let key = resolve_key(&args.path);

        {
            let mut inner = self.lock();
            Self::admit_locked(&inner, &client_id)?;
            if let Some(existing_id) = inner.path_index.get(&key).cloned() {
                let existing = inner
                    .workspaces
                    .get_mut(&existing_id)
                    .expect("path index points at a live workspace");
                join_mismatch(&existing.proto, &args)?;
                log_first_wins_mismatch(&existing.proto, &args);
                existing.register_client(&client_id);
                let out = existing.to_proto();
                return Ok(out);
            }
            inner.pending += 1;
        }

        // Slow path: open the DB outside the lock. A teardown racing
        // this create observes `pending > 0` and declines to reap the
        // server out from under the workspace being born.
        let outcome = self.create_slow(&args, &client_id, &key);

        let mut inner = self.lock();
        inner.pending = inner.pending.saturating_sub(1);
        outcome
    }

    fn create_slow(
        &self,
        args: &proto::Workspace,
        client_id: &str,
        key: &str,
    ) -> Result<proto::Workspace, RegistryError> {
        // Per-workspace data directory (Go parity: `config.Init`
        // resolves it from the workspace path, the client's
        // `--data-dir`, and the config snapshot). Opening goes
        // through the refcounted pool, which takes the directory
        // flock on first use — a `DataDirLocked` failure (with the
        // owner pid) surfaces verbatim as the create error.
        let resolved_dir = resolve_data_dir(args, key);
        let db_key = self
            .db_pool
            .acquire(&resolved_dir)
            .map_err(|e| RegistryError::Db(e.to_string()))?;
        let id = new_uuid();
        let config = ConfigSnapshot::new(args.config.clone());
        let mut proto_ws = args.clone();
        proto_ws.id = id.clone();
        proto_ws.data_dir = resolved_dir.display().to_string();
        if proto_ws.version.is_empty() {
            proto_ws.version = env!("CARGO_PKG_VERSION").to_string();
        }
        // The snapshot is the source of truth for later config reads;
        // keep an explicit config value on the wire view only when the
        // client sent one (or later mutations create one).
        let ws = Workspace {
            proto: proto_ws,
            resolved_path: key.to_string(),
            config,
            clients: HashMap::new(),
            host_context: proto::HostContext::default(),
            host_theme: String::new(),
            db_dir: Some(db_key),
            db_pool: Some(self.db_pool.clone()),
            run_cancels: Vec::new(),
            auto_approved_sessions: HashSet::new(),
        };

        let mut inner = self.lock();
        // Re-check admission and the index: the client may have
        // retired, or a concurrent create may have won, while the DB
        // was opening above.
        if let Err(e) = Self::admit_locked(&inner, client_id) {
            drop(inner);
            let mut ws = ws;
            ws.shutdown();
            return Err(e);
        }
        if let Some(existing_id) = inner.path_index.get(key).cloned() {
            let existing = inner
                .workspaces
                .get_mut(&existing_id)
                .expect("path index points at a live workspace");
            let mismatch = join_mismatch(&existing.proto, args);
            match mismatch {
                Ok(()) => {
                    log_first_wins_mismatch(&existing.proto, args);
                    existing.register_client(client_id);
                    let out = existing.to_proto();
                    drop(inner);
                    let mut ws = ws;
                    ws.shutdown();
                    return Ok(out);
                }
                Err(e) => {
                    drop(inner);
                    let mut ws = ws;
                    ws.shutdown();
                    return Err(e);
                }
            }
        }
        let mut ws = ws;
        ws.register_client(client_id);
        let out = ws.to_proto();
        inner.path_index.insert(key.to_string(), out.id.clone());
        inner.workspaces.insert(out.id.clone(), ws);
        Ok(out)
    }

    /// Returns the proto view of workspace `id`.
    pub fn get(&self, id: &str) -> Result<proto::Workspace, RegistryError> {
        let inner = self.lock();
        match inner.workspaces.get(id) {
            Some(ws) => Ok(ws.to_proto()),
            None => Err(RegistryError::NotFound),
        }
    }

    /// Returns every live workspace's proto view.
    pub fn list(&self) -> Vec<proto::Workspace> {
        let inner = self.lock();
        inner.workspaces.values().map(Workspace::to_proto).collect()
    }

    /// Deletes workspace `id` on behalf of `client_id`, mirroring
    /// Go's `DeleteWorkspace`/`releaseHoldLocked`: a hold-only claim
    /// is forgotten (tearing the workspace down if it was the last
    /// claim); a client with live streams is merely marked released
    /// and the workspace survives until its streams drain. With
    /// auto-close disabled, a delete against an unclaimed workspace
    /// tears it down.
    pub fn delete(&self, id: &str, client_id: &str) -> Result<(), RegistryError> {
        validate_client_id(client_id)?;
        let mut removed: Option<Workspace> = None;
        {
            let mut inner = self.lock();
            let auto_close = inner.auto_close;
            let Some(ws) = inner.workspaces.get_mut(id) else {
                return Ok(());
            };
            match ws.clients.get(client_id) {
                None => {
                    if auto_close || !ws.clients.is_empty() {
                        return Ok(());
                    }
                }
                Some(entry) if entry.streams > 0 => {
                    ws.clients.get_mut(client_id).expect("just read").released = true;
                    return Ok(());
                }
                Some(_) => {
                    ws.forget_client(client_id);
                    if !ws.clients.is_empty() {
                        return Ok(());
                    }
                }
            }
            let key = ws.resolved_path.clone();
            if let Some(ws) = inner.workspaces.remove(id) {
                if inner.path_index.get(&key).map(|v| v.as_str()) == Some(id) {
                    inner.path_index.remove(&key);
                }
                removed = Some(ws);
            }
        }
        if let Some(mut ws) = removed {
            ws.shutdown();
        }
        Ok(())
    }

    /// Registers one live stream for `client_id` on workspace `id`,
    /// converting a creation hold into a stream claim. Used by the
    /// events endpoint (Task 6).
    pub fn attach_client(&self, workspace_id: &str, client_id: &str) -> Result<(), RegistryError> {
        validate_client_id(client_id)?;
        let mut inner = self.lock();
        let ws = inner
            .workspaces
            .get_mut(workspace_id)
            .ok_or(RegistryError::NotFound)?;
        let entry = ws.clients.entry(client_id.to_string()).or_default();
        entry.hold = false;
        entry.streams += 1;
        Ok(())
    }

    /// Releases one live stream for `client_id`, mirroring Go's
    /// `detachStream` minus the detach grace timer (Task 6): when the
    /// last stream drops and no hold is pending, the claim is
    /// forgotten — immediately for a released client, and (pending
    /// Task 6's grace) immediately otherwise too. A workspace left
    /// with no claims is removed unless auto-close is disabled.
    pub fn detach_client(&self, workspace_id: &str, client_id: &str) {
        let mut removed: Option<Workspace> = None;
        {
            let mut inner = self.lock();
            let auto_close = inner.auto_close;
            let Some(ws) = inner.workspaces.get_mut(workspace_id) else {
                return;
            };
            let forget = match ws.clients.get_mut(client_id) {
                Some(entry) => {
                    if entry.streams > 0 {
                        entry.streams -= 1;
                    }
                    entry.streams == 0 && !entry.hold
                }
                None => false,
            };
            if forget {
                ws.forget_client(client_id);
            }
            if !ws.clients.is_empty() || !auto_close {
                return;
            }
            let key = ws.resolved_path.clone();
            if let Some(ws) = inner.workspaces.remove(workspace_id) {
                if inner.path_index.get(&key).map(|v| v.as_str()) == Some(workspace_id) {
                    inner.path_index.remove(&key);
                }
                removed = Some(ws);
            }
        }
        if let Some(mut ws) = removed {
            ws.shutdown();
        }
    }

    /// Records the session `client_id` is viewing in workspace
    /// `workspace_id`. The client must hold a live stream claim.
    pub fn set_current_session(
        &self,
        workspace_id: &str,
        client_id: &str,
        session_id: &str,
    ) -> Result<(), RegistryError> {
        validate_client_id(client_id)?;
        let mut inner = self.lock();
        let ws = inner
            .workspaces
            .get_mut(workspace_id)
            .ok_or(RegistryError::NotFound)?;
        let entry = ws
            .clients
            .get_mut(client_id)
            .filter(|c| c.streams > 0)
            .ok_or(RegistryError::ClientNotAttached)?;
        entry.current_session_id = session_id.to_string();
        entry.session_reported = true;
        Ok(())
    }

    /// Returns the session `client_id` is viewing, plus whether it
    /// ever reported one. Unknown clients report `(None, false)`.
    pub fn client_current_session(
        &self,
        workspace_id: &str,
        client_id: &str,
    ) -> (Option<String>, bool) {
        let inner = self.lock();
        let Some(ws) = inner.workspaces.get(workspace_id) else {
            return (None, false);
        };
        match ws.clients.get(client_id) {
            Some(entry) => (
                Some(entry.current_session_id.clone()),
                entry.session_reported,
            ),
            None => (None, false),
        }
    }

    /// Resolves the root (topmost) session id for `session_id` by
    /// walking `parent_session_id` links in the workspace DB. The
    /// walk is capped at 4 hops (Go `maxSessionAncestryDepth`), and a
    /// missing session anywhere in the chain is an error so callers
    /// fail open, mirroring Go's `RootSessionID` error arm.
    pub fn root_session_id(
        &self,
        workspace_id: &str,
        session_id: &str,
    ) -> Result<String, RegistryError> {
        const MAX_SESSION_ANCESTRY_DEPTH: usize = 4;
        if session_id.is_empty() {
            return Ok(session_id.to_string());
        }
        self.with_db(workspace_id, |db| {
            let mut cur = session_id.to_string();
            for _ in 0..MAX_SESSION_ANCESTRY_DEPTH {
                let sess = db
                    .get_session(&cur)
                    .map_err(|e| RegistryError::Db(e.to_string()))?
                    .ok_or(RegistryError::SessionNotFound)?;
                match sess.parent_session_id {
                    Some(parent) if !parent.is_empty() && parent != cur => {
                        cur = parent;
                    }
                    _ => return Ok(cur),
                }
            }
            Ok(cur)
        })
    }

    /// Runs `f` with workspace `workspace_id`'s pooled DB handle.
    /// The registry lock is held first, then the pool lock, so
    /// lock ordering is always registry -> pool.
    pub fn with_db<R>(
        &self,
        workspace_id: &str,
        f: impl FnOnce(&Db) -> Result<R, RegistryError>,
    ) -> Result<R, RegistryError> {
        let inner = self.lock();
        let ws = inner
            .workspaces
            .get(workspace_id)
            .ok_or(RegistryError::NotFound)?;
        let key = ws.db_dir.as_ref().ok_or(RegistryError::NotFound)?;
        self.db_pool
            .with_db(key, f)
            .ok_or(RegistryError::NotFound)?
    }

    /// Applies a `config/set` mutation to the workspace snapshot.
    pub fn config_apply_set(
        &self,
        workspace_id: &str,
        key: &str,
        value: Value,
    ) -> Result<(), RegistryError> {
        let mut inner = self.lock();
        let ws = inner
            .workspaces
            .get_mut(workspace_id)
            .ok_or(RegistryError::NotFound)?;
        ws.config.apply_set(key, value);
        Ok(())
    }

    /// Marks `session_id` auto-approved: every permission request it
    /// raises is granted without prompting, mirroring Go's
    /// `Backend.AutoApproveSession`.
    pub fn auto_approve_session(
        &self,
        workspace_id: &str,
        session_id: &str,
    ) -> Result<(), RegistryError> {
        let mut inner = self.lock();
        let ws = inner
            .workspaces
            .get_mut(workspace_id)
            .ok_or(RegistryError::NotFound)?;
        ws.auto_approved_sessions.insert(session_id.to_string());
        Ok(())
    }

    /// Reports whether `session_id` was auto-approved for
    /// `workspace_id`. Unknown workspaces report false.
    pub fn is_session_auto_approved(&self, workspace_id: &str, session_id: &str) -> bool {
        let inner = self.lock();
        inner
            .workspaces
            .get(workspace_id)
            .is_some_and(|ws| ws.auto_approved_sessions.contains(session_id))
    }

    /// Applies a `config/remove` mutation to the workspace snapshot.
    pub fn config_apply_remove(&self, workspace_id: &str, key: &str) -> Result<(), RegistryError> {
        let mut inner = self.lock();
        let ws = inner
            .workspaces
            .get_mut(workspace_id)
            .ok_or(RegistryError::NotFound)?;
        ws.config.apply_remove(key);
        Ok(())
    }

    /// Applies a `config/model` mutation to the workspace snapshot at
    /// `models.<model_type>`.
    pub fn config_apply_model(
        &self,
        workspace_id: &str,
        model_type: &str,
        model: &Value,
    ) -> Result<(), RegistryError> {
        let mut inner = self.lock();
        let ws = inner
            .workspaces
            .get_mut(workspace_id)
            .ok_or(RegistryError::NotFound)?;
        ws.config.apply_model(model_type, model);
        Ok(())
    }

    /// Returns the workspace's host context.
    pub fn host_context(&self, workspace_id: &str) -> Result<proto::HostContext, RegistryError> {
        let inner = self.lock();
        let ws = inner
            .workspaces
            .get(workspace_id)
            .ok_or(RegistryError::NotFound)?;
        Ok(ws.host_context.clone())
    }

    /// Replaces the workspace's host context.
    pub fn set_host_context(
        &self,
        workspace_id: &str,
        ctx: proto::HostContext,
    ) -> Result<(), RegistryError> {
        let mut inner = self.lock();
        let ws = inner
            .workspaces
            .get_mut(workspace_id)
            .ok_or(RegistryError::NotFound)?;
        ws.host_context = ctx;
        Ok(())
    }

    /// Mirrors one session's busy state into the probe set. Called
    /// by the workspace's run supervisor whenever its active or
    /// accepted counts change; a no-op for unknown workspaces.
    pub fn set_session_busy(&self, workspace_id: &str, session_id: &str, busy: bool) {
        let mut set = self.session_busy.lock().expect("busy probe mutex poisoned");
        if busy {
            set.insert((workspace_id.to_string(), session_id.to_string()));
        } else {
            set.remove(&(workspace_id.to_string(), session_id.to_string()));
        }
    }

    /// Reports whether the busy probe marks the session busy
    /// (active or accepted run), mirroring `IsSessionBusy`.
    pub fn is_session_busy(&self, workspace_id: &str, session_id: &str) -> bool {
        self.session_busy
            .lock()
            .expect("busy probe mutex poisoned")
            .contains(&(workspace_id.to_string(), session_id.to_string()))
    }

    /// Registers a cancel hook fired when the workspace is torn
    /// down (its `run_cancels` list). Used to cancel a workspace's
    /// runs on shutdown.
    pub fn register_run_cancel(
        &self,
        workspace_id: &str,
        hook: Box<dyn FnOnce() + Send>,
    ) -> Result<(), RegistryError> {
        let mut inner = self.lock();
        let ws = inner
            .workspaces
            .get_mut(workspace_id)
            .ok_or(RegistryError::NotFound)?;
        ws.run_cancels.push(hook);
        Ok(())
    }

    /// Computes `is_busy`/`attached_clients` for a session read, as
    /// in Go: busy comes from the supervisor's probe set (active or
    /// accepted run) and attached counts live-stream viewers.
    /// Returns (is_busy, attached_clients).
    pub fn session_flags(&self, workspace_id: &str, session_id: &str) -> (bool, i64) {
        let busy = self.is_session_busy(workspace_id, session_id);
        let inner = self.lock();
        match inner.workspaces.get(workspace_id) {
            Some(ws) => (busy, ws.attached_clients_for_session(session_id)),
            None => (false, 0),
        }
    }

    /// Retires `client_id`: releases every claim it holds across all
    /// workspaces and refuses later creates from it. Workspaces left
    /// with no clients are removed. Idempotent.
    pub fn retire_client(&self, client_id: &str) -> Result<(), RegistryError> {
        validate_client_id(client_id)?;
        let mut removed: Vec<Workspace> = Vec::new();
        {
            let mut inner = self.lock();
            inner.retired.insert(client_id.to_string(), ());
            let auto_close = inner.auto_close;
            let ids: Vec<String> = inner.workspaces.keys().cloned().collect();
            for id in ids {
                let mut drop_ws = false;
                if let Some(ws) = inner.workspaces.get_mut(&id) {
                    ws.forget_client(client_id);
                    drop_ws = auto_close && ws.clients.is_empty();
                }
                if drop_ws && let Some(ws) = inner.workspaces.remove(&id) {
                    let key = ws.resolved_path.clone();
                    if inner.path_index.get(&key).map(|v| v.as_str()) == Some(id.as_str()) {
                        inner.path_index.remove(&key);
                    }
                    removed.push(ws);
                }
            }
        }
        for mut ws in removed {
            ws.shutdown();
        }
        Ok(())
    }

    /// Tears down every hosted workspace and latches closing.
    /// Internal: only process-exit paths (explicit server stop) call
    /// this; the control endpoint routes both spellings through
    /// [`Registry::shutdown_if_idle`] as Go does.
    pub fn shutdown_all(&self) {
        let owned: Vec<Workspace> = {
            let mut inner = self.lock();
            inner.closing = true;
            inner.path_index.clear();
            inner.workspaces.drain().map(|(_, ws)| ws).collect()
        };
        for mut ws in owned {
            ws.shutdown();
        }
    }

    /// Whether the server may shut down: no live workspaces and no
    /// creates in flight. Granting it latches closing so later
    /// creates are refused, mirroring Go's `ShutdownIfIdle`.
    pub fn shutdown_if_idle(&self) -> bool {
        let mut inner = self.lock();
        if !inner.idle_shutdown {
            eprintln!("Refusing shutdown request: the server was started explicitly");
            return false;
        }
        if !inner.workspaces.is_empty() || inner.pending > 0 {
            eprintln!(
                "Refusing shutdown request: server is not idle workspaces={} pending_creates={}",
                inner.workspaces.len(),
                inner.pending
            );
            return false;
        }
        inner.closing = true;
        true
    }

    /// Whether idle shutdown is enabled (false on an explicitly
    /// started server).
    pub fn idle_shutdown_enabled(&self) -> bool {
        self.lock().idle_shutdown
    }

    /// Whether shutdown has been committed.
    pub fn closing(&self) -> bool {
        self.lock().closing
    }

    /// Latches closing without tearing anything down.
    pub fn latch_closing(&self) {
        self.lock().closing = true;
    }

    /// Number of live workspaces.
    pub fn len(&self) -> usize {
        self.lock().workspaces.len()
    }

    /// Whether no workspace is hosted.
    pub fn is_empty(&self) -> bool {
        self.len() == 0
    }

    /// Server-level data directory carried by the registry. Not
    /// used to open workspace DBs (those resolve per workspace).
    pub fn data_dir(&self) -> &Path {
        &self.data_dir
    }
}

/// Validates a client id the way Go's `validateClientID` does: it
/// must be a parseable UUID. Returns the trimmed id.
pub fn validate_client_id(id: &str) -> Result<String, RegistryError> {
    let trimmed = id.trim();
    if trimmed.is_empty() || !looks_like_uuid(trimmed) {
        return Err(RegistryError::InvalidClientId);
    }
    Ok(trimmed.to_string())
}

/// Reports whether `s` has UUID shape: 8-4-4-4-12 hex digits with
/// dashes, optionally braced or URN-prefixed as Go's `uuid.Parse`
/// accepts.
fn looks_like_uuid(s: &str) -> bool {
    let text = s
        .strip_prefix("urn:uuid:")
        .map(|r| r.to_lowercase())
        .unwrap_or_else(|| s.trim_matches(['{', '}']).to_string());
    let text = text.to_ascii_lowercase();
    let parts: Vec<&str> = text.split('-').collect();
    let expected = [8usize, 4, 4, 4, 12];
    if parts.len() != expected.len() {
        return false;
    }
    parts
        .iter()
        .zip(expected.iter())
        .all(|(part, len)| part.len() == *len && part.bytes().all(|b| b.is_ascii_hexdigit()))
}

/// Mints an RFC 4122 version-4 UUID from OS randomness.
pub fn new_uuid() -> String {
    let mut bytes = [0u8; 16];
    fill_random(&mut bytes);
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    format_uuid(&bytes)
}

fn format_uuid(bytes: &[u8; 16]) -> String {
    let hex: String = bytes.iter().map(|b| format!("{b:02x}")).collect();
    format!(
        "{}-{}-{}-{}-{}",
        &hex[0..8],
        &hex[8..12],
        &hex[12..16],
        &hex[16..20],
        &hex[20..32]
    )
}

fn fill_random(buf: &mut [u8]) {
    use std::io::Read;
    if let Ok(mut f) = std::fs::File::open("/dev/urandom")
        && f.read_exact(buf).is_ok()
    {
        return;
    }
    // Fallback: time + pid mixing. Only reached where /dev/urandom is
    // unavailable; uniqueness is best-effort there.
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos() as u64)
        .unwrap_or(0);
    let mut seed = now ^ (std::process::id() as u64) << 32;
    for b in buf.iter_mut() {
        seed = seed
            .wrapping_mul(6364136223846793005)
            .wrapping_add(1442695040888963407);
        *b = (seed >> 56) as u8;
    }
}

/// Resolves a workspace path to its dedup key: absolute, with
/// symlinks evaluated when the path exists (Go's `resolveWorkspaceKey`).
pub fn resolve_key(path: &str) -> String {
    let abs = if Path::new(path).is_absolute() {
        PathBuf::from(path)
    } else {
        std::env::current_dir()
            .unwrap_or_else(|_| PathBuf::from("."))
            .join(path)
    };
    match std::fs::canonicalize(&abs) {
        Ok(resolved) => resolved.display().to_string(),
        Err(_) => clean_lexically(&abs).display().to_string(),
    }
}

fn clean_lexically(path: &Path) -> PathBuf {
    use std::path::Component;
    let mut out = PathBuf::new();
    for comp in path.components() {
        match comp {
            Component::Prefix(p) => out.push(p.as_os_str()),
            Component::RootDir => out.push(Path::new("/")),
            Component::CurDir => {}
            Component::ParentDir => {
                if out.as_os_str() != "/" && !out.as_os_str().is_empty() {
                    out.pop();
                }
            }
            Component::Normal(c) => out.push(c),
        }
    }
    out
}

/// Mirrors Go's `filepathext.SmartJoin`: an absolute second path
/// wins as-is; a relative one is joined onto the first. The result
/// is lexically cleaned, as Go's `filepath.Clean(SmartJoin(...))`.
fn smart_join(one: &Path, two: &str) -> PathBuf {
    let two_path = Path::new(two);
    if two_path.is_absolute() {
        clean_lexically(two_path)
    } else {
        clean_lexically(&one.join(two_path))
    }
}

/// Resolves a workspace's DB directory the way Go does
/// (`config.Init(args.Path, args.DataDir)` then
/// `Clean(SmartJoin(workingDir, dataDir))`): the client snapshot's
/// `options.data_directory` when present (the Go client sends it
/// already resolved absolute), else `SmartJoin(path, args.data_dir)`
/// when the client passed one, else `<path>/.crush`. `key` is the
/// resolved absolute workspace path used as the join base.
fn resolve_data_dir(args: &proto::Workspace, key: &str) -> PathBuf {
    let base = Path::new(key);
    let snapshot_dir = args
        .config
        .as_ref()
        .and_then(|cfg| cfg.get("options"))
        .and_then(|opts| opts.get("data_directory"))
        .and_then(Value::as_str)
        .filter(|s| !s.trim().is_empty());
    if let Some(dir) = snapshot_dir {
        return smart_join(base, dir);
    }
    if !args.data_dir.trim().is_empty() {
        return smart_join(base, &args.data_dir);
    }
    base.join(".crush")
}

/// Reports why a duplicate create may not join `existing`: channels
/// must match exactly, and prompts must match when the caller asked
/// for some. Mirrors Go's `joinMismatch`.
fn join_mismatch(
    existing: &proto::Workspace,
    args: &proto::Workspace,
) -> Result<(), RegistryError> {
    if existing.channels != args.channels {
        return Err(RegistryError::ChannelMismatch);
    }
    if !args.prompts.is_empty() && existing.prompts != args.prompts {
        return Err(RegistryError::PromptMismatch);
    }
    Ok(())
}

/// Logs (stderr) when a duplicate create's flags differ from the
/// existing workspace's: first wins, the incoming flags are ignored.
fn log_first_wins_mismatch(existing: &proto::Workspace, args: &proto::Workspace) {
    let differs = existing.permission_mode != args.permission_mode
        || existing.debug != args.debug
        || existing.data_dir != args.data_dir
        || existing.env != args.env
        || existing.channels != args.channels
        || existing.prompts != args.prompts;
    if differs {
        eprintln!(
            "Workspace flag mismatch on duplicate create; first wins workspace_id={} path={}",
            existing.id, existing.path
        );
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn uuid_validation_matches_go_shape() {
        assert!(validate_client_id("550e8400-e29b-41d4-a716-446655440000").is_ok());
        assert!(validate_client_id("{550e8400-e29b-41d4-a716-446655440000}").is_ok());
        assert!(validate_client_id("nope").is_err());
        assert!(validate_client_id("").is_err());
        assert!(validate_client_id("550e8400e29b41d4a716446655440000").is_err());
    }

    #[test]
    fn resolve_key_absolutizes() {
        let key = resolve_key("relative/dir");
        assert!(Path::new(&key).is_absolute(), "key must be absolute: {key}");
        assert!(!key.contains(".."), "key must be clean: {key}");
    }

    #[test]
    fn resolve_data_dir_precedence_matches_go() {
        let base = "/proj";
        // Snapshot absolute wins over args.data_dir.
        let args = proto::Workspace {
            config: Some(serde_json::json!({"options": {"data_directory": "/abs/state"}})),
            data_dir: "custom".to_string(),
            ..Default::default()
        };
        assert_eq!(resolve_data_dir(&args, base), PathBuf::from("/abs/state"));
        // Snapshot relative joins onto the workspace path.
        let args = proto::Workspace {
            config: Some(serde_json::json!({"options": {"data_directory": "state"}})),
            data_dir: "custom".to_string(),
            ..Default::default()
        };
        assert_eq!(resolve_data_dir(&args, base), PathBuf::from("/proj/state"));
        // Empty snapshot value falls through to args.data_dir.
        let args = proto::Workspace {
            config: Some(serde_json::json!({"options": {"data_directory": ""}})),
            data_dir: "custom".to_string(),
            ..Default::default()
        };
        assert_eq!(
            resolve_data_dir(&args, base),
            PathBuf::from("/proj/custom")
        );
        // Absolute args.data_dir is used as-is (SmartJoin).
        let args = proto::Workspace {
            data_dir: "/elsewhere/data".to_string(),
            ..Default::default()
        };
        assert_eq!(
            resolve_data_dir(&args, base),
            PathBuf::from("/elsewhere/data")
        );
        // Neither: <path>/.crush.
        let args = proto::Workspace::default();
        assert_eq!(
            resolve_data_dir(&args, base),
            PathBuf::from("/proj/.crush")
        );
        // Non-string snapshot value is ignored.
        let args = proto::Workspace {
            config: Some(serde_json::json!({"options": {"data_directory": 42}})),
            ..Default::default()
        };
        assert_eq!(
            resolve_data_dir(&args, base),
            PathBuf::from("/proj/.crush")
        );
    }

    #[test]
    fn to_proto_strips_creator_env_but_keeps_internal_copy() {
        let dir = std::env::temp_dir().join(format!(
            "crush-sup-envstrip-{}-{}",
            std::process::id(),
            new_uuid()
        ));
        std::fs::create_dir_all(&dir).expect("create temp workspace");
        let registry = Registry::new(PathBuf::new());
        let client_id = "550e8400-e29b-41d4-a716-446655440000";
        let created = registry
            .create(proto::Workspace {
                path: dir.display().to_string(),
                client_id: client_id.to_string(),
                env: vec!["SECRET=hunter2".to_string()],
                ..Default::default()
            })
            .expect("create workspace");
        assert!(
            created.env.is_empty(),
            "create response must not leak creator Env: {:?}",
            created.env
        );
        let got = registry.get(&created.id).expect("get workspace");
        assert!(got.env.is_empty(), "get must not leak Env: {:?}", got.env);
        for listed in registry.list() {
            assert!(listed.env.is_empty(), "list must not leak Env");
        }
        // The internal copy survives for mismatch logging: a
        // duplicate create joins first-wins and still strips.
        let dup = registry
            .create(proto::Workspace {
                path: dir.display().to_string(),
                client_id: client_id.to_string(),
                env: vec!["OTHER=1".to_string()],
                ..Default::default()
            })
            .expect("duplicate create joins");
        assert_eq!(dup.id, created.id);
        assert!(dup.env.is_empty());
        let inner = registry.lock();
        let ws = inner.workspaces.get(&created.id).expect("live workspace");
        assert_eq!(ws.proto.env, vec!["SECRET=hunter2".to_string()]);
        drop(inner);
        registry.shutdown_all();
        let _ = std::fs::remove_dir_all(&dir);
    }
}
