//! Per-workspace run supervisor: dispatch, queue, cancellation tree,
//! and exactly-once `RunComplete`.
//!
//! Mirrors Go's `sessionAgent` accept/dispatch semantics
//! (`internal/agent/agent.go`): `begin_accepted` takes a reservation
//! stamped with a monotonic sequence; `cancel` before the run
//! registers raises a per-session cancel mark (high-water sequence)
//! that the dispatch decision consults, so a cancel arriving while
//! the run is still in the scheduler is never lost — and a prompt
//! accepted after the cancel (higher sequence) is never poisoned.
//! Busy sessions queue follow-ups: prompts without a `run_id` fold
//! into the active turn at its step boundary, prompts with one run
//! as their own turn afterwards, and `cancel`/`clear_queue` settle
//! dropped queued calls with a cancelled terminal event when they
//! carried a `run_id` (their waiter must not hang).
//!
//! Every top-level run publishes exactly one terminal
//! `proto::RunComplete` via `publish_must_deliver`, on success,
//! error, cancel, and pre-start failure alike (the Go backend's
//! fallback at `internal/backend/agent.go:132-141` is folded into
//! the single publish point here). The user message is persisted
//! before the first provider call.

use std::collections::{HashMap, HashSet, VecDeque};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Instant, SystemTime, UNIX_EPOCH};

use futures_util::{FutureExt as _, StreamExt};
use serde_json::Value;

use crate::broker::Broker;
use crate::db::{self, Db};
use crate::events;
use crate::proto;
use crate::provider::{
    Provider, ProviderCtx, ProviderError, ProviderPart, ProviderRequest, ToolCall, ToolDispatcher,
    Usage,
};
use crate::workspace::{Registry, RegistryError, new_uuid};

// --- Cancellation token tree -------------------------------------------------

/// Shared wakeup for one token tree: every descendant holds the
/// root's `Notify`, so cancelling any node wakes waiters on its
/// subtree (waiters re-check their own ancestry, so sibling wakeups
/// are harmless spurious wakeups).
struct TokenInner {
    cancelled: AtomicBool,
    parent: Option<CancellationToken>,
    wake: Arc<tokio::sync::Notify>,
}

/// Cooperative cancellation token forming a tree: workspace ->
/// session -> run. `is_cancelled` reports this node's or any
/// ancestor's cancellation; `cancel` wakes every waiter in the tree.
#[derive(Clone)]
pub struct CancellationToken {
    inner: Arc<TokenInner>,
}

impl std::fmt::Debug for CancellationToken {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("CancellationToken")
            .field("cancelled", &self.is_cancelled())
            .finish()
    }
}

impl Default for CancellationToken {
    fn default() -> Self {
        Self::new()
    }
}

impl CancellationToken {
    /// Creates a root token.
    pub fn new() -> Self {
        CancellationToken {
            inner: Arc::new(TokenInner {
                cancelled: AtomicBool::new(false),
                parent: None,
                wake: Arc::new(tokio::sync::Notify::new()),
            }),
        }
    }

    /// Creates a child token cancelled when itself or any ancestor
    /// is cancelled.
    pub fn child(&self) -> Self {
        CancellationToken {
            inner: Arc::new(TokenInner {
                cancelled: AtomicBool::new(false),
                parent: Some(self.clone()),
                wake: self.inner.wake.clone(),
            }),
        }
    }

    /// Reports whether this token or any ancestor was cancelled.
    pub fn is_cancelled(&self) -> bool {
        if self.inner.cancelled.load(Ordering::SeqCst) {
            return true;
        }
        match &self.inner.parent {
            Some(parent) => parent.is_cancelled(),
            None => false,
        }
    }

    /// Cancels this token and wakes the tree's waiters.
    pub fn cancel(&self) {
        if !self.inner.cancelled.swap(true, Ordering::SeqCst) {
            self.inner.wake.notify_waiters();
        }
    }

    /// Resolves when this token or any ancestor is cancelled.
    pub async fn cancelled(&self) {
        loop {
            if self.is_cancelled() {
                return;
            }
            let notified = self.inner.wake.notified();
            tokio::pin!(notified);
            // Register interest before re-checking so a cancel
            // racing the check cannot be missed.
            let _ = notified.as_mut().enable();
            if self.is_cancelled() {
                return;
            }
            notified.await;
        }
    }
}

// --- Accept reservations -----------------------------------------------------

/// Structural validation failure for a run call (mirrors Go's
/// `ValidateCall` errors in `internal/agent/errors.go`).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ValidateError {
    EmptyPrompt,
    SessionMissing,
}

impl std::fmt::Display for ValidateError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            ValidateError::EmptyPrompt => write!(f, "prompt is empty"),
            ValidateError::SessionMissing => write!(f, "session id is missing"),
        }
    }
}

impl std::error::Error for ValidateError {}

/// Cheap structural validation applied before dispatch, mirroring
/// Go's `agent.ValidateCall`: a call must carry a prompt (or an
/// attachment) and must name a session.
pub fn validate_call(
    session_id: &str,
    prompt: &str,
    attachments: &[proto::Attachment],
) -> Result<(), ValidateError> {
    if prompt.trim().is_empty() && attachments.is_empty() {
        return Err(ValidateError::EmptyPrompt);
    }
    if session_id.is_empty() {
        return Err(ValidateError::SessionMissing);
    }
    Ok(())
}

/// Unknown main-agent name (mirrors Go's `errMainAgentNotFound`).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct UnknownMainAgent(pub String);

impl std::fmt::Display for UnknownMainAgent {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "main agent not found: {}", self.0)
    }
}

impl std::error::Error for UnknownMainAgent {}

/// Reserved agent names a workspace's main agent may be switched to.
const KNOWN_AGENTS: [&str; 2] = ["coder", "plan"];

/// One live run registered in `activeRequests`-equivalent state.
struct ActiveRun {
    session_token: CancellationToken,
    run_token: CancellationToken,
    started_at: Instant,
    run_id: String,
    /// Unique turn identity used for terminal-claim ownership.
    turn_uid: u64,
}

/// A follow-up call queued behind a busy session. `seq` is the
/// accept sequence preserved from its reservation (0 = untracked).
struct QueuedCall {
    session_id: String,
    prompt: String,
    run_id: String,
    hidden_user_message: bool,
    attachments: Vec<proto::Attachment>,
    seq: u64,
}

/// A queued call promoted to active by the handoff decision, with
/// its fresh reservation and run token already registered.
struct NextTurn {
    accepted: AcceptedRun,
    call: QueuedCall,
    run_token: CancellationToken,
    turn_uid: u64,
}

/// A handoff decision parked before its successor executes, so a
/// panic in the publish/settle gap can still hand off (see
/// `execute_turn`).
struct PendingHandoff {
    next: Option<NextTurn>,
    dropped: Vec<(QueuedCall, u64)>,
}

/// The locked handoff decision for a finished turn.
struct HandoffDecision {
    next: Option<NextTurn>,
    dropped: Vec<(QueuedCall, u64)>,
    outer_owes_terminal: bool,
}

#[derive(Default)]
struct SupervisorState {
    /// Root of the workspace cancellation tree.
    workspace_token: Option<CancellationToken>,
    accept_seq_gen: u64,
    accepted_runs: HashMap<String, usize>,
    cancel_marks: HashMap<String, u64>,
    active: HashMap<String, ActiveRun>,
    queues: HashMap<String, VecDeque<QueuedCall>>,
    notes: HashMap<String, Vec<String>>,
    main_agent: String,
    /// `(session_id, run_id)` -> owning turn uid for live turns
    /// (registered active, or finished-but-not-yet-claimed across
    /// the handoff publish window). Consulted under this lock at
    /// every terminal decision so exactly one terminal per run_id
    /// is claimed across handoff and settle paths alike.
    terminal_owners: HashMap<(String, String), u64>,
    /// `(session_id, run_id)` -> claim uid whose terminal was
    /// claimed. Cleared only when a *new* dispatch (or a handoff
    /// successor with a different run_id) registers the same
    /// run_id as a fresh epoch, never by same-run_id succession
    /// within one logical run. Entries are evicted at safe points
    /// (after publish + settle drain, no live/queued holder left).
    terminal_claimed: HashMap<(String, String), u64>,
}

impl SupervisorState {
    fn new(workspace_token: CancellationToken) -> Self {
        SupervisorState {
            workspace_token: Some(workspace_token),
            main_agent: "coder".to_string(),
            ..Default::default()
        }
    }

    fn workspace_token(&self) -> CancellationToken {
        self.workspace_token
            .clone()
            .expect("workspace token initialized at construction")
    }

    fn canceled_by_seq(&self, session_id: &str, seq: u64) -> bool {
        match self.cancel_marks.get(session_id) {
            Some(&mark) if mark > 0 => seq == 0 || seq <= mark,
            _ => false,
        }
    }

    fn is_busy_session(&self, session_id: &str) -> bool {
        self.active.contains_key(session_id)
            || self.accepted_runs.get(session_id).copied().unwrap_or(0) > 0
    }
}

struct SupervisorInner {
    state: Mutex<SupervisorState>,
    workspace_id: String,
    registry: Registry,
    broker: Broker,
    /// Monotonic turn-uid source for terminal-claim ownership.
    turn_uids: AtomicU64,
}

impl SupervisorInner {
    fn lock(&self) -> std::sync::MutexGuard<'_, SupervisorState> {
        self.state.lock().expect("supervisor mutex poisoned")
    }

    /// Mints a fresh turn uid.
    fn next_turn_uid(&self) -> u64 {
        self.turn_uids.fetch_add(1, Ordering::SeqCst) + 1
    }

    /// Mirrors the session's busy state into the registry's busy
    /// probe set. The probe write happens while holding the state
    /// lock (probe lock is a leaf, never held while acquiring the
    /// state lock), so concurrent syncs are serialized by the state
    /// lock and the last write always reflects the latest state —
    /// no stale read-then-write lost update.
    fn sync_busy_flag(&self, session_id: &str) {
        let state = self.lock();
        let busy = state.is_busy_session(session_id);
        self.registry
            .set_session_busy(&self.workspace_id, session_id, busy);
    }

    /// Like `sync_busy_flag` but for a caller already holding the
    /// state lock (the handoff decision), keeping the probe write
    /// atomic with the state mutation it mirrors.
    fn sync_busy_flag_locked(&self, state: &SupervisorState, session_id: &str) {
        let busy = state.is_busy_session(session_id);
        self.registry
            .set_session_busy(&self.workspace_id, session_id, busy);
    }

    /// Releases one accept reservation (see `AcceptedRun::close`).
    fn end_accepted(&self, session_id: &str) {
        {
            let mut state = self.lock();
            match state.accepted_runs.get(session_id).copied().unwrap_or(0) {
                0 => {}
                1 => {
                    state.accepted_runs.remove(session_id);
                    state.cancel_marks.remove(session_id);
                }
                n => {
                    state.accepted_runs.insert(session_id.to_string(), n - 1);
                }
            }
        }
        self.sync_busy_flag(session_id);
    }
}

/// Ownership handle for one accept reservation taken by
/// [`Supervisor::begin_accepted`]. Closing (explicitly or on drop)
/// releases the reservation exactly once. The reservation is what
/// makes a cancel-before-register observable: while it is open the
/// session shows accepted work, so `cancel` records a pending mark
/// the dispatch decision then honors.
pub struct AcceptedRun {
    inner: Arc<SupervisorInner>,
    session_id: String,
    seq: u64,
    done: AtomicBool,
}

impl AcceptedRun {
    /// The session this reservation is for.
    pub fn session_id(&self) -> &str {
        &self.session_id
    }

    /// The monotonic accept sequence stamped at reservation time.
    pub fn seq(&self) -> u64 {
        self.seq
    }

    /// Releases the reservation. Idempotent.
    pub fn close(&self) {
        if self.done.swap(true, Ordering::SeqCst) {
            return;
        }
        self.inner.end_accepted(&self.session_id);
    }
}

impl Drop for AcceptedRun {
    fn drop(&mut self) {
        self.close();
    }
}

/// Partitions queued calls for a step boundary: calls covered by a
/// cancel mark are dropped, uncanceled calls without a `run_id`
/// fold into the active turn, and uncanceled calls with one keep
/// their queue place to run as their own turn. Mirrors Go's
/// `drainQueueForStep` partition (without the lock, which the
/// caller holds).
fn partition_queue(
    queued: VecDeque<QueuedCall>,
    canceled_by: impl Fn(&QueuedCall) -> bool,
) -> (Vec<QueuedCall>, VecDeque<QueuedCall>, Vec<QueuedCall>) {
    let mut fold = Vec::new();
    let mut keep: VecDeque<QueuedCall> = VecDeque::new();
    let mut dropped = Vec::new();
    for call in queued {
        if canceled_by(&call) {
            dropped.push(call);
        } else if call.run_id.is_empty() {
            fold.push(call);
        } else {
            keep.push_back(call);
        }
    }
    (fold, keep, dropped)
}

/// Per-workspace run supervisor. Cloneable; all clones share one
/// state (the coordinator the workspace's clients share).
#[derive(Clone)]
pub struct Supervisor {
    inner: Arc<SupervisorInner>,
    provider: Arc<dyn Provider>,
    tool_dispatcher: Option<Arc<dyn ToolDispatcher>>,
}

impl std::fmt::Debug for Supervisor {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Supervisor")
            .field("workspace_id", &self.inner.workspace_id)
            .finish_non_exhaustive()
    }
}

impl Supervisor {
    /// Builds a supervisor for `workspace_id` over `registry` (DB,
    /// config, busy probes) and `broker` (SSE events), streaming
    /// steps through `provider`.
    pub fn new(
        workspace_id: impl Into<String>,
        registry: Registry,
        broker: Broker,
        provider: Arc<dyn Provider>,
    ) -> Self {
        let inner = Arc::new(SupervisorInner {
            state: Mutex::new(SupervisorState::new(CancellationToken::new())),
            workspace_id: workspace_id.into(),
            registry,
            broker,
            turn_uids: AtomicU64::new(0),
        });
        Supervisor {
            inner,
            provider,
            tool_dispatcher: None,
        }
    }

    /// Returns a copy of this supervisor dispatching tool calls
    /// through `dispatcher` (only behind a `tool_use` finish).
    pub fn with_tool_dispatcher(mut self, dispatcher: Arc<dyn ToolDispatcher>) -> Self {
        self.tool_dispatcher = Some(dispatcher);
        self
    }

    /// The workspace id this supervisor serves.
    pub fn workspace_id(&self) -> &str {
        &self.inner.workspace_id
    }

    /// The workspace cancellation-tree root token.
    pub fn workspace_token(&self) -> CancellationToken {
        self.inner.lock().workspace_token()
    }

    /// Takes an accept reservation for `session_id` (mirrors
    /// `Coordinator.BeginAccepted`).
    pub fn begin_accepted(&self, session_id: &str) -> AcceptedRun {
        let seq = {
            let mut state = self.inner.lock();
            state.accept_seq_gen += 1;
            let seq = state.accept_seq_gen;
            *state
                .accepted_runs
                .entry(session_id.to_string())
                .or_insert(0) += 1;
            seq
        };
        self.inner.sync_busy_flag(session_id);
        AcceptedRun {
            inner: self.inner.clone(),
            session_id: session_id.to_string(),
            seq,
            done: AtomicBool::new(false),
        }
    }

    /// Names the current main agent (mirrors `Coordinator.MainAgent`).
    pub fn main_agent(&self) -> String {
        self.inner.lock().main_agent.clone()
    }

    /// Switches the main agent (mirrors `Coordinator.SetMainAgent`):
    /// unknown names are refused. The busy guard lives in the HTTP
    /// layer, as in Go's backend.
    pub fn set_main_agent(&self, agent_name: &str) -> Result<(), UnknownMainAgent> {
        if !KNOWN_AGENTS.contains(&agent_name) {
            return Err(UnknownMainAgent(agent_name.to_string()));
        }
        self.inner.lock().main_agent = agent_name.to_string();
        Ok(())
    }

    /// Reports whether anything is pending for `session_id`
    /// (active or accepted), mirroring `IsSessionBusy`.
    pub fn is_busy(&self, session_id: &str) -> bool {
        self.inner.lock().is_busy_session(session_id)
    }

    /// When the session's active run started, if one is live.
    pub fn active_started_at(&self, session_id: &str) -> Option<Instant> {
        self.inner
            .lock()
            .active
            .get(session_id)
            .map(|active| active.started_at)
    }

    /// The terminal-claim uid of the session's active run.
    pub fn active_turn_uid(&self, session_id: &str) -> Option<u64> {
        self.inner
            .lock()
            .active
            .get(session_id)
            .map(|active| active.turn_uid)
    }

    /// The run id of the session's active run, if one is live.
    pub fn active_run_id(&self, session_id: &str) -> Option<String> {
        self.inner
            .lock()
            .active
            .get(session_id)
            .map(|active| active.run_id.clone())
    }

    /// Reports whether any session has active or accepted work,
    /// mirroring `Coordinator.IsBusy`.
    pub fn is_any_busy(&self) -> bool {
        let state = self.inner.lock();
        !state.active.is_empty() || !state.accepted_runs.is_empty()
    }

    /// Number of prompts queued for `session_id`.
    pub fn queued_prompts(&self, session_id: &str) -> usize {
        self.inner
            .lock()
            .queues
            .get(session_id)
            .map_or(0, VecDeque::len)
    }

    /// Queued prompt texts a user sees (hidden continuations are
    /// left out, as in Go).
    pub fn queued_prompts_list(&self, session_id: &str) -> Vec<String> {
        let state = self.inner.lock();
        match state.queues.get(session_id) {
            Some(queue) => queue
                .iter()
                .filter(|call| !call.hidden_user_message)
                .map(|call| call.prompt.clone())
                .collect(),
            None => Vec::new(),
        }
    }

    /// Keeps `text` for the session's next prompt (mirrors
    /// `Coordinator.AddNote`). Starts no run.
    pub fn add_note(&self, session_id: &str, text: &str) {
        if text.is_empty() {
            return;
        }
        self.inner
            .lock()
            .notes
            .entry(session_id.to_string())
            .or_default()
            .push(text.to_string());
    }

    /// Clears the session's queue, settling dropped calls that
    /// carried a `run_id` with a cancelled terminal event.
    pub fn clear_queue(&self, session_id: &str) {
        // Drain and claim settle terminals in the same locked
        // section: a dropped duplicate of the live owner's run_id
        // claims nothing here, atomically.
        let dropped: Vec<(QueuedCall, u64)> = {
            let mut state = self.inner.lock();
            let queue = state.queues.remove(session_id).unwrap_or_default();
            queue
                .into_iter()
                .filter_map(|call| {
                    let uid = self.inner.next_turn_uid();
                    claim_settle_locked(&mut state, &call, uid).then_some((call, uid))
                })
                .collect()
        };
        self.settle_dropped_spawn(dropped);
    }

    /// Cancels the session's active run, records a pending cancel
    /// for accepted-but-not-yet-active runs, and clears (settles)
    /// its queue. An idle session is a true no-op: no mark is
    /// recorded, so the next prompt is never poisoned.
    pub fn cancel(&self, session_id: &str) {
        // Token cancel, pending mark, queue drain, and settle
        // claims all decide in this one locked section: the
        // active owner of a duplicated run_id cannot finish and
        // unregister in between drain and claim.
        let dropped: Vec<(QueuedCall, u64)> = {
            let mut state = self.inner.lock();
            cancel_session_locked(&mut state, session_id);
            let queue = state.queues.remove(session_id).unwrap_or_default();
            queue
                .into_iter()
                .filter_map(|call| {
                    let uid = self.inner.next_turn_uid();
                    claim_settle_locked(&mut state, &call, uid).then_some((call, uid))
                })
                .collect()
        };
        self.inner.sync_busy_flag(session_id);
        self.settle_dropped_spawn(dropped);
    }

    /// Cancels every run in the workspace: the workspace token
    /// (poisoning future dispatches as pre-start failures), every
    /// active run token, and every queue (settled). Does not wait
    /// for runs to unwind — their tasks publish their own terminal
    /// events as they observe cancellation.
    pub fn cancel_all(&self) {
        let dropped: Vec<(QueuedCall, u64)>;
        let sessions: Vec<String> = {
            let mut state = self.inner.lock();
            state.workspace_token().cancel();
            let sessions: Vec<String> = state
                .active
                .keys()
                .chain(state.accepted_runs.keys())
                .chain(state.queues.keys())
                .cloned()
                .collect::<HashSet<_>>()
                .into_iter()
                .collect();
            for session_id in &sessions {
                cancel_session_locked(&mut state, session_id);
            }
            let mut all: Vec<QueuedCall> = Vec::new();
            for queue in state.queues.values_mut() {
                all.extend(queue.drain(..));
            }
            state.queues.clear();
            dropped = all
                .into_iter()
                .filter_map(|call| {
                    let uid = self.inner.next_turn_uid();
                    claim_settle_locked(&mut state, &call, uid).then_some((call, uid))
                })
                .collect();
            sessions
        };
        for session_id in &sessions {
            self.inner.sync_busy_flag(session_id);
        }
        self.settle_dropped_spawn(dropped);
    }

    /// Runs a call without a prior reservation (the in-process
    /// path), taking one internally so cancel-before-register
    /// semantics apply identically.
    pub async fn run(
        &self,
        ctx_token: &CancellationToken,
        session_id: &str,
        prompt: &str,
        run_id: &str,
    ) -> Option<proto::RunComplete> {
        let accepted = self.begin_accepted(session_id);
        self.run_accepted(
            ctx_token,
            accepted,
            session_id,
            prompt,
            run_id,
            false,
            Vec::new(),
        )
        .await
    }

    /// Runs an accepted call (mirrors `Coordinator.RunAccepted`).
    ///
    /// Returns the terminal `RunComplete` this call published, or
    /// `None` when the call was queued behind a busy session (its
    /// terminal event arrives when it folds, is settled, or runs
    /// as its own turn at handoff).
    ///
    /// The whole dispatch runs under a `TerminalGuard` catch-unwind
    /// wrapper: a panic anywhere before the call's terminal is
    /// published (or handed to a queued/handoff successor) still
    /// publishes exactly one errored `RunComplete`, so a waiter on
    /// the `run_id` can never hang. The panic then resumes.
    #[allow(clippy::too_many_arguments)]
    pub async fn run_accepted(
        &self,
        ctx_token: &CancellationToken,
        accepted: AcceptedRun,
        session_id: &str,
        prompt: &str,
        run_id: &str,
        hidden_user_message: bool,
        attachments: Vec<proto::Attachment>,
    ) -> Option<proto::RunComplete> {
        let guard =
            TerminalGuard::new(self.clone(), session_id, run_id, self.inner.next_turn_uid());
        let result = std::panic::AssertUnwindSafe(self.run_accepted_inner(
            &guard,
            ctx_token,
            accepted,
            session_id,
            prompt,
            run_id,
            hidden_user_message,
            attachments,
        ))
        .catch_unwind()
        .await;
        match result {
            Ok(outcome) => outcome,
            Err(payload) => {
                guard.publish_panic_error(&panic_message(&payload)).await;
                std::panic::resume_unwind(payload);
            }
        }
    }

    #[allow(clippy::too_many_arguments)]
    async fn run_accepted_inner(
        &self,
        guard: &TerminalGuard,
        ctx_token: &CancellationToken,
        accepted: AcceptedRun,
        session_id: &str,
        prompt: &str,
        run_id: &str,
        hidden_user_message: bool,
        attachments: Vec<proto::Attachment>,
    ) -> Option<proto::RunComplete> {
        let session_id = session_id.to_string();
        let prompt = prompt.to_string();
        let run_id = run_id.to_string();

        enum Decision {
            Closing,
            CancelOnEntry,
            Queued,
            Active(CancellationToken, CancellationToken, u64),
        }

        let decision = {
            let mut state = self.inner.lock();
            if ctx_token.is_cancelled() || state.workspace_token().is_cancelled() {
                // Pre-start epoch: this never-registered guard
                // becomes the owner so its claim cannot be eaten
                // by a stale entry from a finished reuse.
                register_terminal_owner_locked(
                    &mut state,
                    &session_id,
                    &run_id,
                    guard.turn_uid,
                    true,
                );
                Decision::Closing
            } else if state.canceled_by_seq(&session_id, accepted.seq()) {
                register_terminal_owner_locked(
                    &mut state,
                    &session_id,
                    &run_id,
                    guard.turn_uid,
                    true,
                );
                Decision::CancelOnEntry
            } else if state.active.contains_key(&session_id) {
                // Enqueue inside this same locked section (Go holds
                // its dispatch mutex across check+enqueue): a
                // cancel landing after the decision must find the
                // call in the queue to drain/settle it, never race
                // ahead of the push and lose the cancellation.
                state
                    .queues
                    .entry(session_id.clone())
                    .or_default()
                    .push_back(QueuedCall {
                        session_id: session_id.clone(),
                        prompt: prompt.clone(),
                        run_id: run_id.clone(),
                        hidden_user_message,
                        attachments: attachments.clone(),
                        seq: accepted.seq(),
                    });
                Decision::Queued
            } else {
                let workspace_token = state.workspace_token();
                let session_token = workspace_token.child();
                let run_token = session_token.child();
                let turn_uid = self.inner.next_turn_uid();
                state.active.insert(
                    session_id.clone(),
                    ActiveRun {
                        session_token: session_token.clone(),
                        run_token: run_token.clone(),
                        started_at: Instant::now(),
                        run_id: run_id.clone(),
                        turn_uid,
                    },
                );
                // Fresh dispatch starts a new claim epoch for this
                // run_id (a client reusing a finished id gets its
                // own terminal); queued duplicates of a *live* id
                // are suppressed by the owner entry, not this.
                register_terminal_owner_locked(&mut state, &session_id, &run_id, turn_uid, true);
                Decision::Active(session_token, run_token, turn_uid)
            }
        };

        match decision {
            Decision::Closing => {
                // Pre-start failure (workspace closing): errored
                // terminal event, mirroring the backend fallback.
                accepted.close();
                self.inner.sync_busy_flag(&session_id);
                let rc = proto::RunComplete {
                    session_id: session_id.clone(),
                    run_id: run_id.clone(),
                    message_id: String::new(),
                    text: String::new(),
                    error: "workspace closing".to_string(),
                    cancelled: false,
                };
                guard.publish(&rc).await;
                self.evict_terminal(&session_id, &run_id, guard.turn_uid);
                Some(rc)
            }
            Decision::CancelOnEntry => {
                accepted.close();
                self.inner.sync_busy_flag(&session_id);
                let outcome = self
                    .persist_canceled_turn(&session_id, &prompt, hidden_user_message, &attachments)
                    .await;
                let rc = match outcome {
                    Ok((message_id, text)) => proto::RunComplete {
                        session_id: session_id.clone(),
                        run_id: run_id.clone(),
                        message_id,
                        text,
                        error: String::new(),
                        cancelled: true,
                    },
                    Err(err) => proto::RunComplete {
                        session_id: session_id.clone(),
                        run_id: run_id.clone(),
                        message_id: String::new(),
                        text: String::new(),
                        error: err,
                        cancelled: true,
                    },
                };
                guard.publish(&rc).await;
                self.evict_terminal(&session_id, &run_id, guard.turn_uid);
                Some(rc)
            }
            Decision::Queued => {
                // Already enqueued under the dispatch lock above.
                accepted.close();
                self.inner.sync_busy_flag(&session_id);
                // The queued call's terminal belongs to its fold /
                // settle / handoff path, not this guard.
                guard.disarm();
                None
            }
            Decision::Active(_session_token, run_token, turn_uid) => {
                // `execute_turn` owns this turn's terminal guard
                // (and the handoff chain's); disarm ours so a panic
                // there cannot double-publish.
                guard.disarm();
                self.execute_turn(
                    ctx_token,
                    accepted,
                    &session_id,
                    &prompt,
                    &run_id,
                    hidden_user_message,
                    attachments,
                    run_token,
                    turn_uid,
                )
                .await
            }
        }
    }

    /// Executes one active turn whose dispatch decision is already
    /// made (active registered, reservation held), under its own
    /// terminal-guard catch-unwind wrapper (see `run_accepted`).
    ///
    /// Panic path: the guard publishes this turn's errored terminal,
    /// then cleanup runs *before* the unwind resumes — the handoff
    /// decision registered successor (stored in `slot` by the inner
    /// future the moment it was decided, or decided fresh here)
    /// settles and executes with its own guard, so a panicking
    /// provider neither wedges the session (leaked active entry)
    /// nor strands queued follow-ups without terminals.
    #[allow(clippy::too_many_arguments)]
    async fn execute_turn(
        &self,
        ctx_token: &CancellationToken,
        accepted: AcceptedRun,
        session_id: &str,
        prompt: &str,
        run_id: &str,
        hidden_user_message: bool,
        attachments: Vec<proto::Attachment>,
        run_token: CancellationToken,
        turn_uid: u64,
    ) -> Option<proto::RunComplete> {
        let guard = TerminalGuard::new(self.clone(), session_id, run_id, turn_uid);
        let slot: Arc<Mutex<Option<PendingHandoff>>> = Arc::new(Mutex::new(None));
        let result = std::panic::AssertUnwindSafe(self.execute_turn_inner(
            &guard,
            &slot,
            ctx_token,
            accepted,
            session_id,
            prompt,
            run_id,
            hidden_user_message,
            attachments,
            &run_token,
        ))
        .catch_unwind()
        .await;
        match result {
            Ok(outcome) => outcome,
            Err(payload) => {
                let message = panic_message(&payload);
                guard.publish_panic_error(&message).await;
                self.cleanup_after_panic(
                    ctx_token, &slot, session_id, &run_token, run_id, turn_uid,
                )
                .await;
                std::panic::resume_unwind(payload);
            }
        }
    }

    /// Panic cleanup for `execute_turn`: settle any dropped calls
    /// from the pending handoff (or a fresh decision) and execute
    /// the registered successor, if any. Best-effort against a
    /// poisoned state lock (the original panic already published
    /// its terminal; a second panic here must not abort).
    async fn cleanup_after_panic(
        &self,
        ctx_token: &CancellationToken,
        slot: &Arc<Mutex<Option<PendingHandoff>>>,
        session_id: &str,
        run_token: &CancellationToken,
        run_id: &str,
        turn_uid: u64,
    ) {
        let pending = {
            let taken = slot.lock().expect("pending handoff mutex poisoned").take();
            match taken {
                Some(pending) => pending,
                None => {
                    // Fresh-decision fallback only while the active
                    // entry is still ours. After a successor chain
                    // already cleaned up, a stale outer cleanup must
                    // bail: deciding again would pop the queue and
                    // overwrite a live successor's registration.
                    let still_ours = {
                        let state = self.inner.lock();
                        state.active.get(session_id).is_some_and(|active| {
                            Arc::ptr_eq(&active.run_token.inner, &run_token.inner)
                        })
                    };
                    if !still_ours {
                        PendingHandoff {
                            next: None,
                            dropped: Vec::new(),
                        }
                    } else {
                        let panic_rc = proto::RunComplete {
                            session_id: session_id.to_string(),
                            run_id: run_id.to_string(),
                            message_id: String::new(),
                            text: String::new(),
                            error: "agent run panicked".to_string(),
                            cancelled: false,
                        };
                        match std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
                            self.handoff_decide(session_id, run_token, &panic_rc)
                        })) {
                            Ok(decision) => PendingHandoff {
                                next: decision.next,
                                dropped: decision.dropped,
                            },
                            Err(_) => PendingHandoff {
                                next: None,
                                dropped: Vec::new(),
                            },
                        }
                    }
                }
            }
        };
        self.settle_dropped_async(pending.dropped).await;
        self.inner.sync_busy_flag(session_id);
        self.evict_terminal(session_id, run_id, turn_uid);
        if let Some(next) = pending.next {
            Box::pin(self.execute_turn(
                ctx_token,
                next.accepted,
                session_id,
                &next.call.prompt,
                &next.call.run_id,
                next.call.hidden_user_message,
                next.call.attachments,
                next.run_token,
                next.turn_uid,
            ))
            .await;
        }
    }

    #[allow(clippy::too_many_arguments)]
    async fn execute_turn_inner(
        &self,
        guard: &TerminalGuard,
        slot: &Arc<Mutex<Option<PendingHandoff>>>,
        ctx_token: &CancellationToken,
        accepted: AcceptedRun,
        session_id: &str,
        prompt: &str,
        run_id: &str,
        hidden_user_message: bool,
        attachments: Vec<proto::Attachment>,
        run_token: &CancellationToken,
    ) -> Option<proto::RunComplete> {
        accepted.close();
        self.inner.sync_busy_flag(session_id);
        let rc = self
            .run_active(
                run_token,
                session_id,
                prompt,
                run_id,
                hidden_user_message,
                &attachments,
            )
            .await;
        // Atomic handoff: unregister ours, register the next turn,
        // and decide this turn's terminal ownership in one locked
        // section — there is no limbo window where the queued call
        // is invisible to cancel or a new prompt can jump the queue.
        // The decision is parked in `slot` before any further await
        // so the panic cleanup can still execute the successor.
        let handoff = self.handoff_decide(session_id, run_token, &rc);
        let outer_owes = handoff.outer_owes_terminal;
        *slot.lock().expect("pending handoff mutex poisoned") = Some(PendingHandoff {
            next: handoff.next,
            dropped: handoff.dropped,
        });
        if outer_owes {
            guard.publish(&rc).await;
        } else {
            // A queued turn carries the same run_id and will publish
            // the single terminal for it (Go's suppression rule).
            guard.suppress();
        }
        let dropped = {
            let mut slot = slot.lock().expect("pending handoff mutex poisoned");
            match slot.as_mut() {
                Some(pending) => std::mem::take(&mut pending.dropped),
                None => Vec::new(),
            }
        };
        self.settle_dropped_async(dropped).await;
        self.inner.sync_busy_flag(session_id);
        // Safe-point eviction: after publish + settle drain, drop
        // this run_id's owner/claim entries unless a successor or
        // queued duplicate still references the id.
        self.evict_terminal(session_id, run_id, guard.turn_uid);
        let next = {
            let mut slot = slot.lock().expect("pending handoff mutex poisoned");
            slot.take().and_then(|pending| pending.next)
        };
        if let Some(next) = next {
            Box::pin(self.execute_turn(
                ctx_token,
                next.accepted,
                session_id,
                &next.call.prompt,
                &next.call.run_id,
                next.call.hidden_user_message,
                next.call.attachments,
                next.run_token,
                next.turn_uid,
            ))
            .await;
        }
        Some(rc)
    }

    /// The atomic handoff decision, made under the state lock with
    /// the busy probe written in the same critical section: remove
    /// the finished turn's active entry, drop cancel-covered queued
    /// calls (collected for settling), pop the first remaining call
    /// and register it active under a fresh reservation, and decide
    /// whether the finished turn still owes its terminal (it does
    /// not when a remaining queued call carries the same non-empty
    /// `run_id` — that turn publishes the single terminal).
    fn handoff_decide(
        &self,
        session_id: &str,
        outer_token: &CancellationToken,
        outer_rc: &proto::RunComplete,
    ) -> HandoffDecision {
        let mut state = self.inner.lock();
        let is_ours = state
            .active
            .get(session_id)
            .is_some_and(|active| Arc::ptr_eq(&active.run_token.inner, &outer_token.inner));
        if !is_ours {
            // Stale decision (e.g. an outer panic cleanup after the
            // chain already cleaned up): the active entry is a
            // successor's or already gone. Bail without touching
            // the queue or overwriting the active registration —
            // the live owner handles the queue at its own decide.
            return HandoffDecision {
                next: None,
                dropped: Vec::new(),
                outer_owes_terminal: false,
            };
        }
        state.active.remove(session_id);
        let queue = state.queues.remove(session_id).unwrap_or_default();
        let mark = state.cancel_marks.get(session_id).copied().unwrap_or(0);
        let mut dropped: Vec<QueuedCall> = Vec::new();
        let mut keep: VecDeque<QueuedCall> = VecDeque::new();
        for call in queue {
            if mark > 0 && (call.seq == 0 || call.seq <= mark) {
                dropped.push(call);
            } else {
                keep.push_back(call);
            }
        }
        let outer_owes_terminal =
            outer_rc.run_id.is_empty() || !keep.iter().any(|call| call.run_id == outer_rc.run_id);
        let first = keep.pop_front();
        if !keep.is_empty() {
            state.queues.insert(session_id.to_string(), keep);
        }
        let next = first.map(|call| {
            state.accept_seq_gen += 1;
            let seq = state.accept_seq_gen;
            *state
                .accepted_runs
                .entry(session_id.to_string())
                .or_insert(0) += 1;
            let accepted = AcceptedRun {
                inner: self.inner.clone(),
                session_id: session_id.to_string(),
                seq,
                done: AtomicBool::new(false),
            };
            let workspace_token = state.workspace_token();
            let session_token = workspace_token.child();
            let run_token = session_token.child();
            let turn_uid = self.inner.next_turn_uid();
            state.active.insert(
                session_id.to_string(),
                ActiveRun {
                    session_token,
                    run_token: run_token.clone(),
                    started_at: Instant::now(),
                    run_id: call.run_id.clone(),
                    turn_uid,
                },
            );
            // Same-run_id succession continues the logical run's
            // epoch (a predecessor's claim still suppresses this
            // successor's duplicate); a different run_id starts a
            // fresh epoch for that id (its terminal must publish
            // even if the id was used and claimed earlier).
            let new_epoch = call.run_id != outer_rc.run_id;
            register_terminal_owner_locked(
                &mut state,
                session_id,
                &call.run_id,
                turn_uid,
                new_epoch,
            );
            NextTurn {
                accepted,
                call,
                run_token,
                turn_uid,
            }
        });
        if next.is_none() && state.accepted_runs.get(session_id).copied().unwrap_or(0) == 0 {
            state.cancel_marks.remove(session_id);
        }
        // Settle claims are taken here, under the same lock:
        // dropped calls whose run_id a live owner (the successor,
        // or the finishing turn across the publish window) or a
        // prior claim covers claim nothing and publish nothing.
        let dropped: Vec<(QueuedCall, u64)> = dropped
            .into_iter()
            .filter_map(|call| {
                let uid = self.inner.next_turn_uid();
                claim_settle_locked(&mut state, &call, uid).then_some((call, uid))
            })
            .collect();
        let decision = HandoffDecision {
            next,
            dropped,
            outer_owes_terminal,
        };
        self.inner.sync_busy_flag_locked(&state, session_id);
        decision
    }

    /// Executes one active turn and returns its terminal payload
    /// (published by the caller through its exactly-once guard).
    #[allow(clippy::too_many_arguments)]
    async fn run_active(
        &self,
        run_token: &CancellationToken,
        session_id: &str,
        prompt: &str,
        run_id: &str,
        hidden_user_message: bool,
        attachments: &[proto::Attachment],
    ) -> proto::RunComplete {
        let provider_ctx = ProviderCtx {
            token: run_token.clone(),
            workspace_id: self.inner.workspace_id.clone(),
            session_id: session_id.to_string(),
            run_id: run_id.to_string(),
        };

        // Session must exist; mirror Go's early session-load error
        // (no messages are persisted on this path).
        match self.with_db(|db| db.get_session(session_id)) {
            Ok(Some(_)) => {}
            Ok(None) => {
                return error_complete(session_id, run_id, "session not found");
            }
            Err(err) => {
                return error_complete(session_id, run_id, &err);
            }
        }

        // History is read before this turn's user message lands.
        let history = match self.with_db(|db| db.list_messages(session_id)) {
            Ok(rows) => rows
                .into_iter()
                .map(db_message_to_proto)
                .collect::<Vec<_>>(),
            Err(err) => return error_complete(session_id, run_id, &err),
        };

        let notes = self.take_notes(session_id);
        let host_context = self
            .inner
            .registry
            .host_context(&self.inner.workspace_id)
            .unwrap_or_default();
        let model_context = format!(
            "{}{}",
            host_context_prompt(&host_context),
            notes_prompt(&notes)
        );

        // The user message is persisted before the first provider
        // call (and before any folded follow-up, as in Go).
        let user_parts = user_message_parts(prompt, hidden_user_message, attachments);
        let user_msg = match self.persist_message(session_id, "user", user_parts, "", "") {
            Ok(msg) => msg,
            Err(err) => return error_complete(session_id, run_id, &err),
        };
        self.publish_message(&user_msg, true);

        // Fold queued follow-ups into this step: cancel-covered
        // calls settle, run_id-less calls fold in as user messages,
        // run_id calls keep their place for handoff.
        let mut folded_prompts: Vec<String> = Vec::new();
        {
            let (fold, dropped) = {
                let mut state = self.inner.lock();
                let queued = state.queues.remove(session_id).unwrap_or_default();
                let mark = state.cancel_marks.get(session_id).copied().unwrap_or(0);
                let (fold, keep, dropped) = partition_queue(queued, |call| {
                    mark > 0 && (call.seq == 0 || call.seq <= mark)
                });
                if !keep.is_empty() {
                    state.queues.insert(session_id.to_string(), keep);
                }
                // Settle claims taken in this same locked section.
                let dropped: Vec<(QueuedCall, u64)> = dropped
                    .into_iter()
                    .filter_map(|call| {
                        let uid = self.inner.next_turn_uid();
                        claim_settle_locked(&mut state, &call, uid).then_some((call, uid))
                    })
                    .collect();
                (fold, dropped)
            };
            self.settle_dropped_async(dropped).await;
            for call in &fold {
                let parts =
                    user_message_parts(&call.prompt, call.hidden_user_message, &call.attachments);
                match self.persist_message(session_id, "user", parts, "", "") {
                    Ok(msg) => {
                        self.publish_message(&msg, true);
                        folded_prompts.push(call.prompt.clone());
                    }
                    Err(err) => return error_complete(session_id, run_id, &err),
                }
            }
        }

        let mut effective_prompt = format!("{model_context}{prompt}");
        for folded in &folded_prompts {
            effective_prompt.push_str("\n\n");
            effective_prompt.push_str(folded);
        }

        // The assistant record exists before the provider call so
        // streamed parts update one row (and its SSE message).
        let (model_id, provider_id) = self.selected_model();
        let assistant = match self.persist_message(
            session_id,
            "assistant",
            Vec::new(),
            &model_id,
            &provider_id,
        ) {
            Ok(msg) => msg,
            Err(err) => return error_complete(session_id, run_id, &err),
        };
        self.publish_message(&assistant, true);
        let mut assistant_msg = assistant.clone();

        let request = ProviderRequest {
            workspace_id: self.inner.workspace_id.clone(),
            session_id: session_id.to_string(),
            run_id: run_id.to_string(),
            prompt: effective_prompt,
            messages: history,
            attachments: attachments.to_vec(),
        };

        let stream_result = self.provider.stream(&provider_ctx, request).await;
        let mut stream = match stream_result {
            Ok(stream) => stream,
            Err(err) => {
                return self
                    .finish_with_error(session_id, run_id, &assistant_msg, &err)
                    .await;
            }
        };

        let mut pending_tool_calls: Vec<ToolCall> = Vec::new();
        let mut finish: Option<(String, Usage)> = None;
        let mut provider_error: Option<ProviderError> = None;
        let mut cancelled = false;

        loop {
            if run_token.is_cancelled() {
                cancelled = true;
                break;
            }
            let next = tokio::select! {
                biased;
                _ = run_token.cancelled() => {
                    cancelled = true;
                    None
                }
                item = stream.next() => item,
            };
            let Some(part) = next else {
                break;
            };
            match part {
                ProviderPart::Text(text) => {
                    append_text_part(&mut assistant_msg.parts, &text);
                    self.update_and_publish(&assistant_msg);
                }
                ProviderPart::ToolCall { id, name, input } => {
                    pending_tool_calls.push(ToolCall {
                        id: id.clone(),
                        name: name.clone(),
                        input: input.clone(),
                    });
                    assistant_msg
                        .parts
                        .push(proto::ContentPart::ToolCall(proto::ToolCall {
                            id,
                            name,
                            input,
                            call_type: String::new(),
                            finished: true,
                            started_at_ms: 0,
                        }));
                    self.update_and_publish(&assistant_msg);
                }
                ProviderPart::Finish { reason, usage } => {
                    finish = Some((reason, usage));
                    break;
                }
                ProviderPart::Error(err) => {
                    provider_error = Some(err);
                    break;
                }
            }
        }
        drop(stream);

        if cancelled || run_token.is_cancelled() {
            append_finish_part(
                &mut assistant_msg.parts,
                "canceled",
                "User canceled request",
                "",
            );
            self.update_and_publish(&assistant_msg);
            return proto::RunComplete {
                session_id: session_id.to_string(),
                run_id: run_id.to_string(),
                message_id: assistant_msg.id.clone(),
                text: message_text_content(&assistant_msg),
                error: String::new(),
                cancelled: true,
            };
        }

        if let Some(err) = provider_error {
            return self
                .finish_with_error(session_id, run_id, &assistant_msg, &err)
                .await;
        }

        let (reason, usage) = finish.unwrap_or_else(|| ("end_turn".to_string(), Usage::default()));
        let mapped = map_finish_reason(&reason);

        // Tool dispatch is gated on a tool_use finish: tool calls
        // streamed in a step that ends any other way never run.
        if is_tool_use_reason(&reason)
            && let Some(dispatcher) = &self.tool_dispatcher
        {
            let results = dispatcher.dispatch(&pending_tool_calls);
            for result in results {
                assistant_msg
                    .parts
                    .push(proto::ContentPart::ToolResult(result));
            }
            self.update_and_publish(&assistant_msg);
        }

        append_finish_part(
            &mut assistant_msg.parts,
            &mapped.reason,
            &mapped.banner_message,
            &mapped.banner_details,
        );
        self.update_and_publish(&assistant_msg);
        if usage.input_tokens != 0 || usage.output_tokens != 0 || usage.total_tokens != 0 {
            self.add_session_usage(session_id, &usage);
        }

        proto::RunComplete {
            session_id: session_id.to_string(),
            run_id: run_id.to_string(),
            message_id: assistant_msg.id.clone(),
            text: message_text_content(&assistant_msg),
            error: mapped.error_text(&reason),
            cancelled: false,
        }
    }

    /// Records a provider error on the assistant message
    /// (`finish{error}`) and returns the errored terminal payload.
    async fn finish_with_error(
        &self,
        session_id: &str,
        run_id: &str,
        assistant_msg: &proto::Message,
        err: &ProviderError,
    ) -> proto::RunComplete {
        let mut msg = assistant_msg.clone();
        let title = if err.title.is_empty() {
            "Provider Error".to_string()
        } else {
            err.title.clone()
        };
        append_finish_part(&mut msg.parts, "error", &title, &err.message);
        self.update_and_publish(&msg);
        proto::RunComplete {
            session_id: session_id.to_string(),
            run_id: run_id.to_string(),
            message_id: msg.id.clone(),
            text: message_text_content(&msg),
            error: err.message.clone(),
            cancelled: false,
        }
    }

    /// Persists a canceled turn that never streamed (cancel-on-
    /// entry): the user message plus an assistant `finish{canceled}`.
    /// Returns the assistant id and its (empty) text.
    async fn persist_canceled_turn(
        &self,
        session_id: &str,
        prompt: &str,
        hidden_user_message: bool,
        attachments: &[proto::Attachment],
    ) -> Result<(String, String), String> {
        let (model_id, provider_id) = self.selected_model();
        match self.persist_message(
            session_id,
            "user",
            user_message_parts(prompt, hidden_user_message, attachments),
            "",
            "",
        ) {
            Ok(msg) => self.publish_message(&msg, true),
            Err(err) => return Err(err),
        }
        let assistant =
            self.persist_message(session_id, "assistant", Vec::new(), &model_id, &provider_id)?;
        let mut assistant = assistant;
        append_finish_part(
            &mut assistant.parts,
            "canceled",
            "User canceled request",
            "",
        );
        self.update_and_publish(&assistant);
        Ok((assistant.id.clone(), message_text_content(&assistant)))
    }

    fn take_notes(&self, session_id: &str) -> Vec<String> {
        self.inner
            .lock()
            .notes
            .remove(session_id)
            .unwrap_or_default()
    }

    fn selected_model(&self) -> (String, String) {
        let value = self
            .inner
            .registry
            .get(&self.inner.workspace_id)
            .ok()
            .and_then(|ws| ws.config)
            .and_then(|cfg| {
                cfg.get("models")
                    .and_then(Value::as_object)
                    .and_then(|models| models.get("large").cloned())
            });
        match value {
            Some(model) => (
                model
                    .get("model")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_string(),
                model
                    .get("provider")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_string(),
            ),
            None => (String::new(), String::new()),
        }
    }

    fn add_session_usage(&self, session_id: &str, usage: &Usage) {
        let _ = self.with_db(|db| -> Result<(), db::DbError> {
            if let Some(session) = db.get_session(session_id)? {
                let total = usage.total_tokens;
                let prompt_delta = if usage.input_tokens != 0 {
                    usage.input_tokens
                } else {
                    total - usage.output_tokens
                };
                db.update_session(&db::UpdateSessionParams {
                    id: session.id.clone(),
                    parent_session_id: session.parent_session_id.clone(),
                    title: session.title.clone(),
                    message_count: session.message_count,
                    prompt_tokens: session.prompt_tokens + prompt_delta.max(0),
                    completion_tokens: session.completion_tokens + usage.output_tokens.max(0),
                    cost: session.cost,
                    summary_message_id: session.summary_message_id.clone(),
                    channel: session.channel.clone(),
                    directory: session.directory.clone(),
                })?;
            }
            Ok(())
        });
    }

    /// Atomically claims the terminal for `(session_id, run_id)`
    /// for turn `uid`: true iff this turn owns the run_id (or no
    /// live owner exists) and it was not claimed before in this
    /// epoch. Empty run_ids are never deduplicated (Go publishes
    /// per turn).
    fn claim_terminal(&self, session_id: &str, run_id: &str, uid: u64) -> bool {
        if run_id.is_empty() {
            return true;
        }
        let mut state = self.inner.lock();
        let key = (session_id.to_string(), run_id.to_string());
        if state.terminal_claimed.contains_key(&key) {
            return false;
        }
        match state.terminal_owners.get(&key).copied() {
            None => {
                state.terminal_claimed.insert(key, uid);
                true
            }
            Some(owner) if owner == uid => {
                state.terminal_claimed.insert(key, uid);
                true
            }
            Some(_) => false,
        }
    }

    /// Whether `claim_uid` still holds the settle claim for this
    /// run_id (re-checked at publish time by delayed settles).
    fn still_claimed(&self, session_id: &str, run_id: &str, claim_uid: u64) -> bool {
        let state = self.inner.lock();
        still_claimed_locked(&state, session_id, run_id, claim_uid)
    }

    /// Evicts terminal owner/claim entries for a finished turn
    /// when nothing live or queued references the run_id any more.
    fn evict_terminal(&self, session_id: &str, run_id: &str, uid: u64) {
        let mut state = self.inner.lock();
        evict_terminal_locked(&mut state, session_id, run_id, uid);
    }

    async fn publish_run_complete(&self, rc: &proto::RunComplete) {
        let value = serde_json::to_value(rc).expect("run_complete serializes");
        self.inner
            .broker
            .publish_must_deliver(
                &self.inner.workspace_id,
                events::payload_type::RUN_COMPLETE,
                events::event_type::UPDATED,
                value,
            )
            .await;
    }

    /// Settles dropped queued calls claimed under the state lock
    /// at drain time (`claim_settle_locked`): each item carries
    /// the claim uid minted at drain. The claim is re-checked at
    /// publish time, so a settle delayed past a fresh-epoch reuse
    /// of the same run_id (which cleared and re-claimed it) is
    /// dropped instead of publishing a second terminal.
    async fn settle_dropped_async(&self, drops: Vec<(QueuedCall, u64)>) {
        for (call, claim_uid) in drops {
            if !self.still_claimed(&call.session_id, &call.run_id, claim_uid) {
                continue;
            }
            let rc = settled_run_complete(&call);
            self.publish_run_complete(&rc).await;
        }
    }

    /// Sync settle used by `cancel`/`clear_queue`/`cancel_all`:
    /// spawns the must-deliver publishes when a runtime is present
    /// (the HTTP and task contexts), else falls back to lossy
    /// publish so a dropped call still terminates observably.
    /// `drops` arrives claimed under the drain lock.
    fn settle_dropped_spawn(&self, drops: Vec<(QueuedCall, u64)>) {
        if drops.is_empty() {
            return;
        }
        let hits = drops;
        match tokio::runtime::Handle::try_current() {
            Ok(handle) => {
                let supervisor = self.clone();
                handle.spawn(async move {
                    supervisor.settle_dropped_async(hits).await;
                });
            }
            Err(_) => {
                for (call, claim_uid) in &hits {
                    if !self.still_claimed(&call.session_id, &call.run_id, *claim_uid) {
                        continue;
                    }
                    let rc = settled_run_complete(call);
                    let value = serde_json::to_value(&rc).expect("run_complete serializes");
                    self.inner.broker.publish(
                        &self.inner.workspace_id,
                        events::payload_type::RUN_COMPLETE,
                        events::event_type::UPDATED,
                        value,
                    );
                }
            }
        }
    }

    fn with_db<R, E>(&self, f: impl FnOnce(&Db) -> Result<R, E>) -> Result<R, String>
    where
        E: std::fmt::Display,
    {
        self.inner
            .registry
            .with_db(&self.inner.workspace_id, |db| {
                f(db).map_err(|e| RegistryError::Db(e.to_string()))
            })
            .map_err(|e| e.to_string())
    }

    fn persist_message(
        &self,
        session_id: &str,
        role: &str,
        parts: Vec<proto::ContentPart>,
        model: &str,
        provider: &str,
    ) -> Result<proto::Message, String> {
        let parts_json = serde_json::to_string(&parts).map_err(|e| e.to_string())?;
        let params = db::CreateMessageParams {
            id: new_uuid(),
            session_id: session_id.to_string(),
            role: role.to_string(),
            parts: parts_json,
            model: if model.is_empty() {
                None
            } else {
                Some(model.to_string())
            },
            model_name: None,
            provider: if provider.is_empty() {
                None
            } else {
                Some(provider.to_string())
            },
            is_summary_message: 0,
        };
        let row = self.with_db(|db| db.create_message(&params).map_err(|e| e.to_string()))?;
        Ok(db_message_to_proto(row))
    }

    fn update_and_publish(&self, msg: &proto::Message) {
        let parts_json = serde_json::to_string(&msg.parts).unwrap_or_else(|_| "[]".to_string());
        let params = db::UpdateMessageParams {
            id: msg.id.clone(),
            role: msg.role.clone(),
            parts: parts_json,
            model: if msg.model.is_empty() {
                None
            } else {
                Some(msg.model.clone())
            },
            model_name: if msg.model_name.is_empty() {
                None
            } else {
                Some(msg.model_name.clone())
            },
            provider: if msg.provider.is_empty() {
                None
            } else {
                Some(msg.provider.clone())
            },
            is_summary_message: if msg.is_summary_message { 1 } else { 0 },
        };
        if let Err(err) = self.with_db(|db| db.update_message(&params).map_err(|e| e.to_string())) {
            eprintln!("Failed to update streamed message {}: {}", msg.id, err);
        }
        self.publish_message(msg, false);
    }

    fn publish_message(&self, msg: &proto::Message, created: bool) {
        let value = serde_json::to_value(msg).expect("message serializes");
        // Go's message service publishes CreatedEvent on create and
        // UpdatedEvent on streamed-part updates.
        let inner_type = if created {
            events::event_type::CREATED
        } else {
            events::event_type::UPDATED
        };
        self.inner.broker.publish(
            &self.inner.workspace_id,
            events::payload_type::MESSAGE,
            inner_type,
            value,
        );
    }
}

/// Cancels one session under the state lock: active tokens, the
/// pending-cancel mark for accepted runs. Queue draining is the
/// caller's job (it needs the session id for settling).
fn cancel_session_locked(state: &mut SupervisorState, session_id: &str) {
    if let Some(active) = state.active.get(session_id) {
        active.session_token.cancel();
        active.run_token.cancel();
    }
    let accepted = state.accepted_runs.get(session_id).copied().unwrap_or(0);
    if accepted > 0 {
        let mark = state.accept_seq_gen;
        let entry = state
            .cancel_marks
            .entry(session_id.to_string())
            .or_insert(0);
        *entry = (*entry).max(mark);
    }
}

/// Atomically claims the settled terminal for a dropped queued
/// call, decided under the state lock at drain time (same locked
/// section that drains the queue): iff the run_id is neither
/// claimed already nor owned by a live turn (registered active, or
/// finished across the handoff publish window), inserts
/// `(session, run_id) -> claim_uid` into the claimed set in the
/// same critical section and returns true. A second dropped call
/// with the same run_id then sees the claim and is filtered out,
/// and a delayed settle re-checks the claim uid at publish time
/// (`still_claimed_locked`) so a fresh-epoch reuse in between
/// cannot resurrect a duplicate.
fn claim_settle_locked(state: &mut SupervisorState, call: &QueuedCall, claim_uid: u64) -> bool {
    if call.run_id.is_empty() {
        return false;
    }
    let key = (call.session_id.clone(), call.run_id.clone());
    if state.terminal_claimed.contains_key(&key) || state.terminal_owners.contains_key(&key) {
        return false;
    }
    state.terminal_claimed.insert(key, claim_uid);
    true
}

/// Whether `claim_uid` still holds the claim for this run_id.
fn still_claimed_locked(
    state: &SupervisorState,
    session_id: &str,
    run_id: &str,
    claim_uid: u64,
) -> bool {
    state
        .terminal_claimed
        .get(&(session_id.to_string(), run_id.to_string()))
        .copied()
        == Some(claim_uid)
}

/// Evicts terminal owner/claim entries for one finished turn once
/// nothing live or queued still references the run_id. Called
/// after publish + settle drain at safe points; same-run_id
/// succession keeps the entries (successor registered as owner,
/// or a queued duplicate still pending), preserving suppression.
fn evict_terminal_locked(state: &mut SupervisorState, session_id: &str, run_id: &str, uid: u64) {
    if run_id.is_empty() {
        return;
    }
    let key = (session_id.to_string(), run_id.to_string());
    if state.terminal_owners.get(&key).copied() != Some(uid)
        || state.terminal_claimed.get(&key).copied() != Some(uid)
    {
        return;
    }
    if state
        .active
        .get(session_id)
        .is_some_and(|active| active.run_id == run_id)
    {
        return;
    }
    if state
        .queues
        .get(session_id)
        .is_some_and(|queue| queue.iter().any(|call| call.run_id == run_id))
    {
        return;
    }
    state.terminal_owners.remove(&key);
    state.terminal_claimed.remove(&key);
}

/// Registers `uid` as the terminal owner for `(session_id, run_id)`.
/// `new_epoch` clears any prior claim (a fresh dispatch reusing a
/// run_id); handoff succession within one logical run passes false
/// so a predecessor's claim (e.g. a panic terminal) still suppresses
/// the successor's duplicate.
fn register_terminal_owner_locked(
    state: &mut SupervisorState,
    session_id: &str,
    run_id: &str,
    uid: u64,
    new_epoch: bool,
) {
    if run_id.is_empty() {
        return;
    }
    let key = (session_id.to_string(), run_id.to_string());
    state.terminal_owners.insert(key.clone(), uid);
    if new_epoch {
        state.terminal_claimed.remove(&key);
    }
}

fn settled_run_complete(call: &QueuedCall) -> proto::RunComplete {
    proto::RunComplete {
        session_id: call.session_id.clone(),
        run_id: call.run_id.clone(),
        message_id: String::new(),
        text: String::new(),
        error: String::new(),
        cancelled: true,
    }
}

/// Exactly-once terminal-publish guard for one top-level run.
///
/// Every exit path publishes through the guard: normal completion,
/// pre-start failure, cancel-on-entry, and — via the catch-unwind
/// wrappers in `run_accepted`/`execute_turn` — a panic anywhere in
/// the run, which publishes an errored terminal before the panic
/// resumes unwinding. `Published` is marked *before* the
/// must-deliver await, so a panic mid-publish cannot double-publish.
/// `Suppressed` means another turn carrying the same `run_id` owns
/// the terminal (handoff); `Disarmed` means this call's terminal
/// belongs to a later path (queued) or another guard (delegated
/// execution). Both suppress the panic fallback.
#[derive(Clone, Copy, PartialEq, Eq)]
enum TerminalState {
    Armed,
    Published,
    Suppressed,
    Disarmed,
}

struct TerminalGuard {
    supervisor: Supervisor,
    session_id: String,
    run_id: String,
    /// Turn uid for the supervisor-wide terminal claim: only the
    /// owning turn (or a claimant when no owner is registered) may
    /// publish for this run_id.
    turn_uid: u64,
    state: Mutex<TerminalState>,
}

impl TerminalGuard {
    fn new(supervisor: Supervisor, session_id: &str, run_id: &str, turn_uid: u64) -> Self {
        TerminalGuard {
            supervisor,
            session_id: session_id.to_string(),
            run_id: run_id.to_string(),
            turn_uid,
            state: Mutex::new(TerminalState::Armed),
        }
    }

    fn transition(&self, to: TerminalState) -> bool {
        let mut state = self.state.lock().expect("terminal guard mutex poisoned");
        if *state == TerminalState::Armed {
            *state = to;
            true
        } else {
            false
        }
    }

    /// Publishes `rc` if this guard still owns the terminal and
    /// wins the supervisor-wide claim for its run_id.
    async fn publish(&self, rc: &proto::RunComplete) {
        if self.transition(TerminalState::Published)
            && self
                .supervisor
                .claim_terminal(&self.session_id, &self.run_id, self.turn_uid)
        {
            self.supervisor.publish_run_complete(rc).await;
        }
    }

    /// Hands ownership to another turn with the same `run_id`.
    fn suppress(&self) {
        self.transition(TerminalState::Suppressed);
    }

    /// Hands ownership to a later path (queued) or another guard.
    fn disarm(&self) {
        self.transition(TerminalState::Disarmed);
    }

    /// Panic fallback: publishes an errored terminal iff this guard
    /// still owns it and wins the claim for its run_id.
    async fn publish_panic_error(&self, message: &str) {
        if self.transition(TerminalState::Published)
            && self
                .supervisor
                .claim_terminal(&self.session_id, &self.run_id, self.turn_uid)
        {
            let rc = proto::RunComplete {
                session_id: self.session_id.clone(),
                run_id: self.run_id.clone(),
                message_id: String::new(),
                text: String::new(),
                error: format!("agent run panicked: {message}"),
                cancelled: false,
            };
            self.supervisor.publish_run_complete(&rc).await;
        }
    }
}

/// Renders a panic payload for the terminal error string.
fn panic_message(payload: &Box<dyn std::any::Any + Send>) -> String {
    if let Some(text) = payload.downcast_ref::<&str>() {
        (*text).to_string()
    } else if let Some(text) = payload.downcast_ref::<String>() {
        text.clone()
    } else {
        "unknown panic".to_string()
    }
}

fn error_complete(session_id: &str, run_id: &str, error: &str) -> proto::RunComplete {
    proto::RunComplete {
        session_id: session_id.to_string(),
        run_id: run_id.to_string(),
        message_id: String::new(),
        text: String::new(),
        error: error.to_string(),
        cancelled: false,
    }
}

/// Converts a DB message row to the wire proto shape.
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

fn user_message_parts(
    prompt: &str,
    hidden: bool,
    attachments: &[proto::Attachment],
) -> Vec<proto::ContentPart> {
    let mut parts = vec![proto::ContentPart::Text(proto::TextContent {
        text: prompt.to_string(),
        hidden,
    })];
    for attachment in attachments {
        parts.push(proto::ContentPart::Binary(proto::BinaryContent {
            path: attachment.file_path.clone(),
            mime_type: attachment.mime_type.clone(),
            data: attachment.content.clone(),
        }));
    }
    parts
}

fn append_text_part(parts: &mut Vec<proto::ContentPart>, text: &str) {
    if let Some(proto::ContentPart::Text(existing)) = parts.last_mut() {
        existing.text.push_str(text);
        return;
    }
    parts.push(proto::ContentPart::Text(proto::TextContent {
        text: text.to_string(),
        hidden: false,
    }));
}

fn append_finish_part(
    parts: &mut Vec<proto::ContentPart>,
    reason: &str,
    message: &str,
    details: &str,
) {
    parts.push(proto::ContentPart::Finish(proto::Finish {
        reason: reason.to_string(),
        time: now_millis(),
        message: message.to_string(),
        details: details.to_string(),
    }));
}

fn message_text_content(msg: &proto::Message) -> String {
    let mut out = String::new();
    for part in &msg.parts {
        if let proto::ContentPart::Text(text) = part {
            out.push_str(&text.text);
        }
    }
    out
}

fn now_millis() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

/// Whether a provider finish reason gates tool dispatch. The
/// liteprovider contract uses fantasy's `tool_calls`; the message
/// layer spells it `tool_use`. Both dispatch.
fn is_tool_use_reason(reason: &str) -> bool {
    matches!(reason, "tool_use" | "tool_calls")
}

/// The persisted finish mapping for a provider finish reason,
/// mirroring Go's `turnFinish`.
struct MappedFinish {
    reason: String,
    banner_message: String,
    banner_details: String,
}

impl MappedFinish {
    /// Wire error text for the terminal event: only abnormal
    /// provider stops surface as a run error (Go records the banner
    /// on the message; the turn itself completed).
    fn error_text(&self, _raw_reason: &str) -> String {
        String::new()
    }
}

fn map_finish_reason(reason: &str) -> MappedFinish {
    match reason {
        "stop" | "end_turn" => MappedFinish {
            reason: "end_turn".to_string(),
            banner_message: String::new(),
            banner_details: String::new(),
        },
        "tool_calls" | "tool_use" => MappedFinish {
            reason: "tool_use".to_string(),
            banner_message: String::new(),
            banner_details: String::new(),
        },
        "length" | "max_tokens" => MappedFinish {
            reason: "max_tokens".to_string(),
            banner_message: String::new(),
            banner_details: String::new(),
        },
        "content_filter" => MappedFinish {
            reason: "content_filter".to_string(),
            banner_message: String::new(),
            banner_details: String::new(),
        },
        "error" | "other" => MappedFinish {
            reason: "error".to_string(),
            banner_message: "Provider stopped the response".to_string(),
            banner_details: format!(
                "The provider ended this response before it was complete (finish_reason={reason}). Try again, or use a different model."
            ),
        },
        other => MappedFinish {
            reason: other.to_string(),
            banner_message: String::new(),
            banner_details: String::new(),
        },
    }
}

/// Mirrors Go's `notesPrompt`: notes ride ahead of the prompt.
fn notes_prompt(notes: &[String]) -> String {
    if notes.is_empty() {
        return String::new();
    }
    format!(
        "<user_notes>\nThings the user did since your last message. Take them into account.\n{}\n</user_notes>\n\n",
        notes.join("\n\n")
    )
}

/// Mirrors Go's `hostContextPrompt`.
fn host_context_prompt(ctx: &proto::HostContext) -> String {
    if ctx.active_file.is_empty() && ctx.open_files.is_empty() {
        return String::new();
    }
    let mut out = String::from(
        "<host_context>\nThe user is working in an editor next to you. Use this to resolve what they mean by \"here\", \"this file\" or \"this line\".\n",
    );
    if !ctx.active_file.is_empty() {
        out.push_str(&format!("Current file: {}", ctx.active_file));
        if ctx.line > 0 {
            out.push_str(&format!(", cursor on line {}", ctx.line));
        }
        out.push('\n');
    }
    if !ctx.open_files.is_empty() {
        out.push_str("Open files:\n");
        for file in &ctx.open_files {
            out.push_str(file);
            out.push('\n');
        }
    }
    out.push_str("</host_context>\n\n");
    out
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::broker::Broker;
    use crate::db::{CreateSessionParams, Db};
    use crate::events::Payload;
    use crate::provider::{ProviderError, ProviderStream, StubProvider, StubScript};
    use std::path::PathBuf;
    use std::sync::atomic::{AtomicU64, Ordering as AtomicOrdering};
    use std::time::Duration;

    static COUNTER: AtomicU64 = AtomicU64::new(0);

    const CLIENT_ID: &str = "550e8400-e29b-41d4-a716-446655440000";

    fn temp_data_dir(tag: &str) -> PathBuf {
        let n = COUNTER.fetch_add(1, AtomicOrdering::SeqCst);
        let dir = std::env::temp_dir().join(format!(
            "crush-sup-runsup-{}-{}-{}",
            std::process::id(),
            tag,
            n
        ));
        std::fs::create_dir_all(&dir).expect("create data dir");
        dir
    }

    struct Harness {
        supervisor: Supervisor,
        registry: Registry,
        broker: Broker,
        ws_id: String,
    }

    fn harness(tag: &str, provider: Arc<dyn Provider>) -> Harness {
        let data_dir = temp_data_dir(tag);
        let registry = Registry::new(data_dir.clone());
        let ws = registry
            .create(proto::Workspace {
                path: data_dir.display().to_string(),
                client_id: CLIENT_ID.to_string(),
                ..Default::default()
            })
            .expect("create workspace");
        let broker = Broker::new();
        let supervisor = Supervisor::new(ws.id.clone(), registry.clone(), broker.clone(), provider);
        Harness {
            supervisor,
            registry,
            broker,
            ws_id: ws.id,
        }
    }

    fn seed_session(h: &Harness, id: &str) {
        h.registry
            .with_db(&h.ws_id, |db: &Db| {
                db.create_session(&CreateSessionParams::new(id, "S"))
                    .map_err(|e| RegistryError::Db(e.to_string()))?;
                Ok(())
            })
            .expect("seed session");
    }

    fn stub(parts: Vec<ProviderPart>) -> Arc<StubProvider> {
        Arc::new(StubProvider::new(StubScript {
            parts,
            delay: Duration::ZERO,
        }))
    }

    fn text(t: &str) -> ProviderPart {
        ProviderPart::Text(t.to_string())
    }

    /// Collects broker events until `pred` accepts the Vec, bounded.
    async fn collect_until(
        sub: &mut crate::broker::Subscription,
        timeout: Duration,
        pred: impl Fn(&[Payload]) -> bool,
    ) -> Vec<Payload> {
        let mut out: Vec<Payload> = Vec::new();
        let deadline = Instant::now() + timeout;
        while !pred(&out) {
            let remaining = deadline.saturating_duration_since(Instant::now());
            assert!(
                !remaining.is_zero(),
                "timed out collecting events; got {out:?}"
            );
            match tokio::time::timeout(remaining, sub.recv()).await {
                Ok(Some(payload)) => out.push(payload),
                Ok(None) => break,
                Err(_) => break,
            }
        }
        out
    }

    fn run_completes<'a>(events: &'a [Payload], run_id: &str) -> Vec<&'a Value> {
        events
            .iter()
            .filter(|e| {
                e.payload_type == events::payload_type::RUN_COMPLETE
                    && e.payload["payload"]["run_id"] == Value::String(run_id.to_string())
            })
            .map(|e| &e.payload["payload"])
            .collect()
    }

    fn messages(h: &Harness, session_id: &str) -> Vec<proto::Message> {
        h.registry
            .with_db(&h.ws_id, |db: &Db| {
                db.list_messages(session_id)
                    .map(|rows| rows.into_iter().map(super::db_message_to_proto).collect())
                    .map_err(|e| RegistryError::Db(e.to_string()))
            })
            .expect("list messages")
    }

    fn finish_reason(msg: &proto::Message) -> Option<String> {
        msg.parts.iter().find_map(|part| match part {
            proto::ContentPart::Finish(f) => Some(f.reason.clone()),
            _ => None,
        })
    }

    #[test]
    fn token_tree_child_sees_ancestor_cancels_only() {
        let root = CancellationToken::new();
        let session_a = root.child();
        let run_a = session_a.child();
        let session_b = root.child();
        session_a.cancel();
        assert!(run_a.is_cancelled(), "run sees session cancel");
        assert!(!session_b.is_cancelled(), "sibling unaffected");
        assert!(!root.is_cancelled(), "root unaffected by child");
        root.cancel();
        assert!(session_b.is_cancelled(), "child sees root cancel");
    }

    #[tokio::test]
    async fn token_cancel_wakes_waiter() {
        let token = CancellationToken::new();
        let waiting = token.clone();
        let handle = tokio::spawn(async move {
            waiting.cancelled().await;
            true
        });
        tokio::time::sleep(Duration::from_millis(10)).await;
        token.cancel();
        assert!(
            tokio::time::timeout(Duration::from_millis(500), handle)
                .await
                .expect("waiter wakes")
                .expect("task joins"),
            "waiter observed cancel"
        );
    }

    #[test]
    fn validate_call_mirrors_go_rejections() {
        let none: Vec<proto::Attachment> = Vec::new();
        assert_eq!(
            validate_call("s", "  ", &none),
            Err(ValidateError::EmptyPrompt)
        );
        assert_eq!(
            validate_call("", "hi", &none),
            Err(ValidateError::SessionMissing)
        );
        assert_eq!(validate_call("s", "hi", &none), Ok(()));
    }

    #[test]
    fn partition_folds_runidless_and_keeps_runid_calls() {
        fn call(run_id: &str, seq: u64) -> QueuedCall {
            QueuedCall {
                session_id: "s1".to_string(),
                prompt: format!("p{seq}"),
                run_id: run_id.to_string(),
                hidden_user_message: false,
                attachments: Vec::new(),
                seq,
            }
        }
        // Mark at 5 covers seq <= 5; 0 is untracked (covered).
        let queue: VecDeque<QueuedCall> = [
            call("", 3),
            call("r1", 4),
            call("", 9),
            call("r2", 10),
            call("", 0),
        ]
        .into_iter()
        .collect();
        let (fold, keep, dropped) = partition_queue(queue, |c| c.seq == 0 || c.seq <= 5);
        assert_eq!(fold.len(), 1, "only the uncanceled runid-less call folds");
        assert_eq!(fold[0].prompt, "p9");
        assert_eq!(keep.len(), 1, "uncanceled runid call keeps its place");
        assert_eq!(keep[0].run_id, "r2");
        assert_eq!(dropped.len(), 3, "covered calls drop: seq 3, 4, 0");
    }

    #[tokio::test]
    async fn successful_run_streams_persists_and_completes_once() {
        let provider: Arc<dyn Provider> = stub(vec![
            text("Hel"),
            text("lo"),
            ProviderPart::finish("end_turn"),
        ]);
        let h = harness("success", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let accepted = h.supervisor.begin_accepted("s1");
        let rc = h
            .supervisor
            .run_accepted(
                &h.supervisor.workspace_token(),
                accepted,
                "s1",
                "hello agent",
                "run-1",
                false,
                Vec::new(),
            )
            .await
            .expect("active run returns its terminal payload");
        assert_eq!(rc.text, "Hello");
        assert_eq!(rc.run_id, "run-1");
        assert!(!rc.cancelled && rc.error.is_empty());
        assert!(!rc.message_id.is_empty());

        let events = collect_until(&mut sub, Duration::from_secs(2), |e| {
            !run_completes(e, "run-1").is_empty()
        })
        .await;
        let completes = run_completes(&events, "run-1");
        assert_eq!(completes.len(), 1, "exactly one run_complete: {events:?}");
        assert_eq!(completes[0]["text"], "Hello");

        let msgs = messages(&h, "s1");
        let user = msgs
            .iter()
            .find(|m| m.role == "user")
            .expect("user persisted");
        assert_eq!(super::message_text_content(user), "hello agent");
        let assistant = msgs
            .iter()
            .find(|m| m.role == "assistant")
            .expect("assistant persisted");
        assert_eq!(assistant.id, rc.message_id);
        assert_eq!(super::message_text_content(assistant), "Hello");
        assert_eq!(
            finish_reason(assistant).as_deref(),
            Some("end_turn"),
            "assistant parts: {:?}",
            assistant.parts
        );
        assert!(!h.supervisor.is_busy("s1"), "idle after completion");
    }

    #[tokio::test]
    async fn cancel_mid_stream_publishes_cancelled_promptly() {
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("slow"), ProviderPart::finish("end_turn")],
            delay: Duration::from_secs(5),
        }));
        let h = harness("cancelmid", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let accepted = h.supervisor.begin_accepted("s1");
        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let handle = tokio::spawn(async move {
            sup.run_accepted(
                &token,
                accepted,
                "s1",
                "long task",
                "run-cancel",
                false,
                Vec::new(),
            )
            .await
        });
        // Wait until the run is active, then cancel at ~50ms scale.
        let deadline = Instant::now() + Duration::from_secs(2);
        while h.supervisor.active_started_at("s1").is_none() {
            assert!(Instant::now() < deadline, "run never became active");
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
        tokio::time::sleep(Duration::from_millis(50)).await;
        let cancelled_at = Instant::now();
        h.supervisor.cancel("s1");
        let rc = tokio::time::timeout(Duration::from_millis(500), handle)
            .await
            .expect("cancelled run finishes within 500ms")
            .expect("task joins")
            .expect("terminal payload returned");
        assert!(cancelled_at.elapsed() < Duration::from_millis(500));
        assert!(rc.cancelled, "cancelled terminal: {rc:?}");
        assert_eq!(rc.run_id, "run-cancel");

        let events = collect_until(&mut sub, Duration::from_secs(2), |e| {
            !run_completes(e, "run-cancel").is_empty()
        })
        .await;
        assert_eq!(run_completes(&events, "run-cancel").len(), 1);
        assert_eq!(
            events.last().expect("events").payload["payload"]["cancelled"],
            Value::Bool(true)
        );
        assert_eq!(h.supervisor.queued_prompts("s1"), 0);

        let msgs = messages(&h, "s1");
        let assistant = msgs
            .iter()
            .find(|m| m.role == "assistant")
            .expect("assistant recorded");
        assert_eq!(
            finish_reason(assistant).as_deref(),
            Some("canceled"),
            "assistant finish{{canceled}}: {:?}",
            assistant.parts
        );
    }

    #[tokio::test]
    async fn cancel_before_register_is_never_lost_100x() {
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("x"), ProviderPart::finish("end_turn")],
            delay: Duration::from_millis(10),
        }));
        let h = harness("race100", provider);
        for i in 0..100 {
            let session_id = format!("race-{i}");
            seed_session(&h, &session_id);
            let accepted = h.supervisor.begin_accepted(&session_id);
            h.supervisor.cancel(&session_id);
            let rc = tokio::time::timeout(
                Duration::from_secs(2),
                h.supervisor.run_accepted(
                    &h.supervisor.workspace_token(),
                    accepted,
                    &session_id,
                    "prompt",
                    &format!("run-{i}"),
                    false,
                    Vec::new(),
                ),
            )
            .await
            .unwrap_or_else(|_| panic!("run {i} hung after pre-register cancel"))
            .expect("terminal payload");
            assert!(rc.cancelled, "run {i} must cancel before streaming: {rc:?}");
            assert_eq!(rc.text, "", "run {i} emits no provider text");
            let msgs = messages(&h, &session_id);
            let assistant = msgs
                .iter()
                .find(|m| m.role == "assistant")
                .expect("canceled assistant recorded");
            assert_eq!(finish_reason(assistant).as_deref(), Some("canceled"));
            assert_eq!(
                super::message_text_content(assistant),
                "",
                "no part streamed"
            );
        }
    }

    #[tokio::test]
    async fn queued_second_prompt_is_settled_by_cancel_and_never_runs() {
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("first"), ProviderPart::finish("end_turn")],
            delay: Duration::from_secs(5),
        }));
        let h = harness("queuecancel", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(
                &token,
                first,
                "s1",
                "first prompt",
                "run-first",
                false,
                Vec::new(),
            )
            .await
        });
        let deadline = Instant::now() + Duration::from_secs(2);
        while h.supervisor.active_started_at("s1").is_none() {
            assert!(Instant::now() < deadline, "first run never became busy");
            tokio::time::sleep(Duration::from_millis(5)).await;
        }

        // Second prompt dispatches behind the busy session and queues.
        let second = h.supervisor.begin_accepted("s1");
        let queued_rc = h
            .supervisor
            .run_accepted(
                &h.supervisor.workspace_token(),
                second,
                "s1",
                "second prompt",
                "run-second",
                false,
                Vec::new(),
            )
            .await;
        assert!(queued_rc.is_none(), "queued call returns no terminal yet");
        assert_eq!(h.supervisor.queued_prompts("s1"), 1);
        assert_eq!(
            h.supervisor.queued_prompts_list("s1"),
            vec!["second prompt".to_string()]
        );

        h.supervisor.cancel("s1");
        let rc = tokio::time::timeout(Duration::from_secs(2), handle)
            .await
            .expect("first run unwinds")
            .expect("task joins")
            .expect("terminal payload");
        assert!(rc.cancelled && rc.run_id == "run-first", "{rc:?}");

        // The queued call's waiter is settled with a cancelled terminal.
        let events = collect_until(&mut sub, Duration::from_secs(2), |e| {
            !run_completes(e, "run-second").is_empty()
        })
        .await;
        let seconds = run_completes(&events, "run-second");
        assert_eq!(
            seconds.len(),
            1,
            "queued run settles exactly once: {events:?}"
        );
        assert_eq!(seconds[0]["cancelled"], Value::Bool(true));
        assert_eq!(h.supervisor.queued_prompts("s1"), 0);

        let msgs = messages(&h, "s1");
        assert!(
            !msgs
                .iter()
                .any(|m| { m.role == "user" && super::message_text_content(m) == "second prompt" }),
            "second prompt never persisted (never ran): {msgs:?}"
        );
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 4)]
    async fn cancel_storm_cancelled_queued_calls_never_stream() {
        // Cancel-before-enqueue regression (multi-threaded so the
        // dispatches genuinely race the cancel): every queued
        // call's reservation is taken before the cancel, so each
        // must settle cancelled exactly once and never stream —
        // whether its dispatch lands before the cancel (queued,
        // then drained) or after it (cancelled on entry).
        const STORM: usize = 24;
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("first"), ProviderPart::finish("end_turn")],
            delay: Duration::from_secs(5),
        }));
        let h = harness("cancelstorm", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let first_handle = tokio::spawn(async move {
            sup.run_accepted(&token, first, "s1", "first prompt", "run-first", false, Vec::new())
                .await
        });
        let deadline = Instant::now() + Duration::from_secs(2);
        while h.supervisor.active_started_at("s1").is_none() {
            assert!(Instant::now() < deadline, "first run never became active");
            tokio::time::sleep(Duration::from_millis(2)).await;
        }

        // Pre-take every storm reservation, then spawn the
        // dispatches and cancel with no yield in between: worker
        // threads race the cancel against each dispatch decision.
        let mut storm_handles = Vec::new();
        for i in 0..STORM {
            let accepted = h.supervisor.begin_accepted("s1");
            let sup = h.supervisor.clone();
            let token = h.supervisor.workspace_token();
            let prompt = format!("storm-{i}");
            let run_id = format!("run-storm-{i}");
            storm_handles.push(tokio::spawn(async move {
                sup.run_accepted(&token, accepted, "s1", &prompt, &run_id, false, Vec::new())
                    .await
            }));
        }
        h.supervisor.cancel("s1");

        let first_rc = tokio::time::timeout(Duration::from_secs(5), first_handle)
            .await
            .expect("first run unwinds")
            .expect("first task joins")
            .expect("first terminal payload");
        assert!(first_rc.cancelled && first_rc.run_id == "run-first", "{first_rc:?}");
        for handle in storm_handles {
            let rc = tokio::time::timeout(Duration::from_secs(5), handle)
                .await
                .expect("storm dispatch settles")
                .expect("storm task joins");
            // Queued calls return None here (their terminal arrives
            // via the settle on the broker); any returned terminal
            // must be the cancelled one.
            if let Some(rc) = rc {
                assert!(rc.cancelled, "storm call must not complete uncancelled: {rc:?}");
            }
        }

        let expected = STORM + 1;
        let events = collect_until(&mut sub, Duration::from_secs(10), |e| {
            let done: HashSet<&str> = e
                .iter()
                .filter(|p| p.payload_type == events::payload_type::RUN_COMPLETE)
                .filter_map(|p| p.payload["payload"]["run_id"].as_str())
                .collect();
            done.len() >= expected
        })
        .await;
        for i in 0..STORM {
            let run_id = format!("run-storm-{i}");
            let completes = run_completes(&events, &run_id);
            assert_eq!(
                completes.len(),
                1,
                "{run_id} settles exactly once: {events:?}"
            );
            assert_eq!(
                completes[0]["cancelled"],
                Value::Bool(true),
                "{run_id} terminal is cancelled"
            );
        }

        let deadline = Instant::now() + Duration::from_secs(2);
        while h.supervisor.is_busy("s1") {
            assert!(Instant::now() < deadline, "session never goes idle");
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
        assert_eq!(h.supervisor.queued_prompts("s1"), 0);
        let msgs = messages(&h, "s1");
        for msg in msgs.iter().filter(|m| m.role == "assistant") {
            assert_eq!(
                super::message_text_content(msg),
                "",
                "cancelled storm assistants never stream provider text: {msg:?}"
            );
            assert_eq!(
                finish_reason(msg).as_deref(),
                Some("canceled"),
                "storm assistants finish canceled: {msg:?}"
            );
        }
    }

    #[tokio::test]
    async fn queued_prompt_with_run_id_runs_as_own_turn_after_first() {
        // A per-part delay keeps the first turn active long enough
        // for the test to observe it and queue the second prompt
        // deterministically (a zero-delay turn can finish before
        // the poll sees it active).
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("hi"), ProviderPart::finish("end_turn")],
            delay: Duration::from_millis(200),
        }));
        let h = harness("queuehandoff", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(&token, first, "s1", "one", "run-one", false, Vec::new())
                .await
        });
        let deadline = Instant::now() + Duration::from_secs(2);
        while h.supervisor.active_started_at("s1").is_none() {
            assert!(Instant::now() < deadline, "first run never became busy");
            tokio::time::sleep(Duration::from_millis(2)).await;
        }
        let second = h.supervisor.begin_accepted("s1");
        // This may queue behind run-one or (if run-one already
        // finished) run directly; either way it must complete.
        let second_handle = {
            let sup = h.supervisor.clone();
            let token = h.supervisor.workspace_token();
            tokio::spawn(async move {
                sup.run_accepted(&token, second, "s1", "two", "run-two", false, Vec::new())
                    .await
            })
        };
        let first_rc = tokio::time::timeout(Duration::from_secs(2), handle)
            .await
            .expect("first completes")
            .expect("task joins");
        let second_rc = tokio::time::timeout(Duration::from_secs(2), second_handle)
            .await
            .expect("second completes")
            .expect("task joins");
        // The first task owns handoff recursion, so its future may
        // return run-one's payload while run-two finished inside it
        // (or as its own task). The broker is the contract: exactly
        // one run_complete per run_id, in dispatch order.
        if let Some(rc) = &first_rc {
            assert_eq!(rc.run_id, "run-one");
        }
        if let Some(rc) = &second_rc {
            assert_eq!(rc.run_id, "run-two");
        }
        let events = collect_until(&mut sub, Duration::from_secs(2), |e| {
            !run_completes(e, "run-one").is_empty() && !run_completes(e, "run-two").is_empty()
        })
        .await;
        assert_eq!(run_completes(&events, "run-one").len(), 1, "{events:?}");
        assert_eq!(run_completes(&events, "run-two").len(), 1, "{events:?}");
        let order: Vec<String> = events
            .iter()
            .filter(|e| e.payload_type == events::payload_type::RUN_COMPLETE)
            .map(|e| e.payload["payload"]["run_id"].as_str().unwrap_or_default().to_string())
            .collect();
        assert_eq!(order, vec!["run-one".to_string(), "run-two".to_string()]);

        let msgs = messages(&h, "s1");
        assert_eq!(
            msgs.iter().filter(|m| m.role == "user").count(),
            2,
            "{msgs:?}"
        );
        assert_eq!(
            msgs.iter().filter(|m| m.role == "assistant").count(),
            2,
            "{msgs:?}"
        );
    }

    #[tokio::test]
    async fn closing_workspace_pre_start_failure_publishes_error() {
        let provider: Arc<dyn Provider> = stub(vec![text("hi"), ProviderPart::finish("end_turn")]);
        let h = harness("prestart", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        h.supervisor.cancel_all();
        let accepted = h.supervisor.begin_accepted("s1");
        let rc = tokio::time::timeout(
            Duration::from_secs(2),
            h.supervisor.run_accepted(
                &h.supervisor.workspace_token(),
                accepted,
                "s1",
                "prompt",
                "run-closing",
                false,
                Vec::new(),
            ),
        )
        .await
        .expect("pre-start failure must not hang")
        .expect("terminal payload published");
        assert!(!rc.error.is_empty(), "errored run_complete: {rc:?}");
        assert!(rc.error.contains("closing"), "{rc:?}");
        assert!(!rc.cancelled, "closing is an error, not a cancel: {rc:?}");

        let events = collect_until(&mut sub, Duration::from_secs(2), |e| {
            !run_completes(e, "run-closing").is_empty()
        })
        .await;
        assert_eq!(run_completes(&events, "run-closing").len(), 1);
        assert!(messages(&h, "s1").is_empty(), "nothing persisted pre-start");
    }

    #[tokio::test]
    async fn provider_not_configured_errors_with_run_complete() {
        let provider: Arc<dyn Provider> = Arc::new(crate::provider::NotConfiguredProvider);
        let h = harness("noconf", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let accepted = h.supervisor.begin_accepted("s1");
        let rc = tokio::time::timeout(
            Duration::from_secs(2),
            h.supervisor.run_accepted(
                &h.supervisor.workspace_token(),
                accepted,
                "s1",
                "hello",
                "run-noconf",
                false,
                Vec::new(),
            ),
        )
        .await
        .expect("not-configured provider must not hang")
        .expect("terminal payload");
        assert!(
            rc.error.contains("provider not configured"),
            "agent error surfaces: {rc:?}"
        );
        assert!(!rc.cancelled);

        let events = collect_until(&mut sub, Duration::from_secs(2), |e| {
            !run_completes(e, "run-noconf").is_empty()
        })
        .await;
        assert_eq!(run_completes(&events, "run-noconf").len(), 1);

        let msgs = messages(&h, "s1");
        assert!(
            msgs.iter().any(|m| m.role == "user"),
            "user persisted before first provider call: {msgs:?}"
        );
        let assistant = msgs
            .iter()
            .find(|m| m.role == "assistant")
            .expect("assistant recorded");
        assert_eq!(finish_reason(assistant).as_deref(), Some("error"));
    }

    struct CountingDispatcher {
        count: std::sync::Mutex<usize>,
    }

    impl ToolDispatcher for CountingDispatcher {
        fn dispatch(&self, calls: &[ToolCall]) -> Vec<proto::ToolResult> {
            *self.count.lock().expect("count mutex") += calls.len();
            calls
                .iter()
                .map(|call| proto::ToolResult {
                    tool_call_id: call.id.clone(),
                    name: call.name.clone(),
                    content: "ok".to_string(),
                    data: String::new(),
                    mime_type: String::new(),
                    metadata: String::new(),
                    is_error: false,
                    finished_at_ms: 0,
                })
                .collect()
        }
    }

    #[tokio::test]
    async fn tool_dispatch_only_on_tool_use_finish() {
        let stub_provider = stub(vec![
            ProviderPart::ToolCall {
                id: "c1".to_string(),
                name: "shell".to_string(),
                input: "{}".to_string(),
            },
            ProviderPart::finish("end_turn"),
        ]);
        let dispatcher = Arc::new(CountingDispatcher {
            count: std::sync::Mutex::new(0),
        });
        let provider_dyn: Arc<dyn Provider> = stub_provider.clone();
        let h = harness("toolgate", provider_dyn);
        let supervisor = h
            .supervisor
            .clone()
            .with_tool_dispatcher(dispatcher.clone());
        seed_session(&h, "s-gate");
        seed_session(&h, "s-use");

        // Finish(end_turn) with a streamed tool call: no dispatch.
        let accepted = supervisor.begin_accepted("s-gate");
        let rc = supervisor
            .run_accepted(
                &supervisor.workspace_token(),
                accepted,
                "s-gate",
                "p",
                "run-gate",
                false,
                Vec::new(),
            )
            .await
            .expect("terminal");
        assert!(!rc.cancelled && rc.error.is_empty(), "{rc:?}");
        assert_eq!(
            *dispatcher.count.lock().expect("count mutex"),
            0,
            "tools never dispatch without a tool_use finish"
        );

        // Finish(tool_use): dispatch exactly the streamed calls.
        stub_provider.set_script(StubScript {
            parts: vec![
                ProviderPart::ToolCall {
                    id: "c2".to_string(),
                    name: "shell".to_string(),
                    input: "{}".to_string(),
                },
                ProviderPart::finish("tool_use"),
            ],
            delay: Duration::ZERO,
        });
        let accepted = supervisor.begin_accepted("s-use");
        let rc = supervisor
            .run_accepted(
                &supervisor.workspace_token(),
                accepted,
                "s-use",
                "p",
                "run-use",
                false,
                Vec::new(),
            )
            .await
            .expect("terminal");
        assert!(!rc.cancelled && rc.error.is_empty(), "{rc:?}");
        assert_eq!(
            *dispatcher.count.lock().expect("count mutex"),
            1,
            "tool_use finish dispatches the streamed call"
        );

        let msgs = messages(&h, "s-use");
        let assistant = msgs
            .iter()
            .find(|m| m.role == "assistant")
            .expect("assistant recorded");
        assert!(
            assistant.parts.iter().any(|p| matches!(
                p,
                proto::ContentPart::ToolResult(r) if r.tool_call_id == "c2" && r.content == "ok"
            )),
            "tool result recorded: {:?}",
            assistant.parts
        );
        assert_eq!(finish_reason(assistant).as_deref(), Some("tool_use"));
    }

    #[tokio::test]
    async fn clear_queue_settles_queued_run_id() {
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("first"), ProviderPart::finish("end_turn")],
            delay: Duration::from_secs(5),
        }));
        let h = harness("clearq", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(&token, first, "s1", "first", "run-first", false, Vec::new())
                .await
        });
        let deadline = Instant::now() + Duration::from_secs(2);
        while h.supervisor.active_started_at("s1").is_none() {
            assert!(Instant::now() < deadline);
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
        let second = h.supervisor.begin_accepted("s1");
        let token2 = h.supervisor.workspace_token();
        let queued = h.supervisor.run_accepted(
            &token2,
            second,
            "s1",
            "second",
            "run-second",
            false,
            Vec::new(),
        );
        // run_accepted for a queued call completes promptly.
        let _ = tokio::time::timeout(Duration::from_secs(2), queued)
            .await
            .expect("queued dispatch returns promptly");
        assert_eq!(h.supervisor.queued_prompts("s1"), 1);

        h.supervisor.clear_queue("s1");
        assert_eq!(h.supervisor.queued_prompts("s1"), 0);
        let events = collect_until(&mut sub, Duration::from_secs(2), |e| {
            !run_completes(e, "run-second").is_empty()
        })
        .await;
        let seconds = run_completes(&events, "run-second");
        assert_eq!(seconds.len(), 1, "cleared queued run settles: {events:?}");
        assert_eq!(seconds[0]["cancelled"], Value::Bool(true));

        // Clean up the still-running first turn.
        h.supervisor.cancel("s1");
        let _ = tokio::time::timeout(Duration::from_secs(2), handle).await;
    }

    /// Drains any further events for a short window into `events`.
    async fn drain_more(
        sub: &mut crate::broker::Subscription,
        events: &mut Vec<Payload>,
        window: Duration,
    ) {
        let deadline = Instant::now() + window;
        while let Ok(Some(payload)) = tokio::time::timeout(
            deadline.saturating_duration_since(Instant::now()),
            sub.recv(),
        )
        .await
        {
            events.push(payload);
        }
    }

    async fn wait_active_run_id(h: &Harness, session_id: &str, run_id: &str) {
        let deadline = Instant::now() + Duration::from_secs(5);
        while h.supervisor.active_run_id(session_id).as_deref() != Some(run_id) {
            assert!(
                Instant::now() < deadline,
                "active run never became {run_id}"
            );
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
    }

    #[tokio::test]
    async fn duplicate_run_id_handoff_publishes_single_terminal() {
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("hi"), ProviderPart::finish("end_turn")],
            delay: Duration::from_millis(200),
        }));
        let h = harness("duphandoff", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(&token, first, "s1", "first", "run-x", false, Vec::new())
                .await
        });
        wait_active_run_id(&h, "s1", "run-x").await;

        // Same run_id queued behind the active turn.
        let second = h.supervisor.begin_accepted("s1");
        let queued_rc = h
            .supervisor
            .run_accepted(
                &h.supervisor.workspace_token(),
                second,
                "s1",
                "second",
                "run-x",
                false,
                Vec::new(),
            )
            .await;
        assert!(queued_rc.is_none(), "duplicate queues behind active");
        assert_eq!(h.supervisor.queued_prompts("s1"), 1);

        let first_rc = tokio::time::timeout(Duration::from_secs(5), handle)
            .await
            .expect("first turn completes (incl. handoff)")
            .expect("task joins")
            .expect("first payload returned");

        let mut events = collect_until(&mut sub, Duration::from_secs(5), |e| {
            !run_completes(e, "run-x").is_empty()
        })
        .await;
        drain_more(&mut sub, &mut events, Duration::from_millis(400)).await;
        let completes = run_completes(&events, "run-x");
        assert_eq!(
            completes.len(),
            1,
            "exactly one terminal for the duplicated run_id: {events:?}"
        );
        // The single terminal is the successor turn's, not the
        // suppressed outer turn's.
        assert_ne!(
            completes[0]["message_id"].as_str(),
            Some(first_rc.message_id.as_str()),
            "outer terminal suppressed; successor owns run-x: {completes:?}"
        );

        let msgs = messages(&h, "s1");
        assert_eq!(
            msgs.iter().filter(|m| m.role == "assistant").count(),
            2,
            "both turns ran: {msgs:?}"
        );
    }

    #[tokio::test]
    async fn duplicate_run_id_cancel_settle_publishes_single_terminal() {
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("slow"), ProviderPart::finish("end_turn")],
            delay: Duration::from_secs(5),
        }));
        let h = harness("dupsettle", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(&token, first, "s1", "first", "run-x", false, Vec::new())
                .await
        });
        wait_active_run_id(&h, "s1", "run-x").await;

        let second = h.supervisor.begin_accepted("s1");
        let queued_rc = h
            .supervisor
            .run_accepted(
                &h.supervisor.workspace_token(),
                second,
                "s1",
                "second",
                "run-x",
                false,
                Vec::new(),
            )
            .await;
        assert!(queued_rc.is_none());

        h.supervisor.cancel("s1");
        let rc = tokio::time::timeout(Duration::from_secs(2), handle)
            .await
            .expect("first unwinds after cancel")
            .expect("task joins")
            .expect("terminal payload");
        assert!(rc.cancelled && rc.run_id == "run-x", "{rc:?}");

        let mut events = collect_until(&mut sub, Duration::from_secs(2), |e| {
            !run_completes(e, "run-x").is_empty()
        })
        .await;
        drain_more(&mut sub, &mut events, Duration::from_millis(400)).await;
        let completes = run_completes(&events, "run-x");
        assert_eq!(
            completes.len(),
            1,
            "settled duplicate must not double-publish run-x: {events:?}"
        );
        assert_eq!(completes[0]["cancelled"], Value::Bool(true));

        let msgs = messages(&h, "s1");
        assert_eq!(
            msgs.iter().filter(|m| m.role == "assistant").count(),
            1,
            "queued duplicate never ran: {msgs:?}"
        );
    }

    #[tokio::test]
    async fn cancel_at_handoff_registered_turn_never_streams() {
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("hi"), ProviderPart::finish("end_turn")],
            delay: Duration::from_millis(200),
        }));
        let h = harness("handoffcancel", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(&token, first, "s1", "first", "run-a", false, Vec::new())
                .await
        });
        wait_active_run_id(&h, "s1", "run-a").await;

        let second = h.supervisor.begin_accepted("s1");
        let queued_rc = h
            .supervisor
            .run_accepted(
                &h.supervisor.workspace_token(),
                second,
                "s1",
                "second",
                "run-b",
                false,
                Vec::new(),
            )
            .await;
        assert!(queued_rc.is_none());
        assert_eq!(h.supervisor.queued_prompts("s1"), 1);

        // The handoff registration is atomic: once run-b is the
        // active run there is no limbo where it is invisible. A
        // cancel now must stop it before its first streamed part
        // (its stream is still in the first per-part delay).
        wait_active_run_id(&h, "s1", "run-b").await;
        assert!(
            h.registry.is_session_busy(&h.ws_id, "s1"),
            "busy probe sees the handed-off turn"
        );

        // A fresh prompt queues behind the handed-off turn (FIFO).
        let third = h.supervisor.begin_accepted("s1");
        let queued_rc = h
            .supervisor
            .run_accepted(
                &h.supervisor.workspace_token(),
                third,
                "s1",
                "third",
                "run-c",
                false,
                Vec::new(),
            )
            .await;
        assert!(queued_rc.is_none(), "new prompt queues behind handoff");
        assert_eq!(h.supervisor.queued_prompts("s1"), 1);

        h.supervisor.cancel("s1");
        let first_rc = tokio::time::timeout(Duration::from_secs(5), handle)
            .await
            .expect("first turn completes")
            .expect("task joins")
            .expect("payload");
        assert!(
            !first_rc.cancelled && first_rc.run_id == "run-a",
            "{first_rc:?}"
        );

        let mut events = collect_until(&mut sub, Duration::from_secs(5), |e| {
            !run_completes(e, "run-b").is_empty() && !run_completes(e, "run-c").is_empty()
        })
        .await;
        drain_more(&mut sub, &mut events, Duration::from_millis(300)).await;
        for run_id in ["run-a", "run-b", "run-c"] {
            assert_eq!(
                run_completes(&events, run_id).len(),
                1,
                "{run_id} exactly once: {events:?}"
            );
        }
        assert_eq!(
            run_completes(&events, "run-b")[0]["cancelled"],
            Value::Bool(true),
            "handed-off turn cancelled at the handoff window"
        );
        assert_eq!(
            run_completes(&events, "run-c")[0]["cancelled"],
            Value::Bool(true),
            "queued-behind-handoff turn settled cancelled"
        );

        let msgs = messages(&h, "s1");
        let assistants: Vec<&proto::Message> =
            msgs.iter().filter(|m| m.role == "assistant").collect();
        assert_eq!(assistants.len(), 2, "A and B assistants only: {msgs:?}");
        let b_assistant = assistants
            .iter()
            .find(|m| finish_reason(m).as_deref() == Some("canceled"))
            .expect("B assistant recorded canceled");
        assert_eq!(
            super::message_text_content(b_assistant),
            "",
            "B never streamed a part"
        );
        assert!(
            !msgs
                .iter()
                .any(|m| { m.role == "user" && super::message_text_content(m) == "third" }),
            "C never ran: {msgs:?}"
        );
    }

    struct PanicProvider;

    impl Provider for PanicProvider {
        fn stream<'a>(
            &'a self,
            _ctx: &'a ProviderCtx,
            _req: ProviderRequest,
        ) -> std::pin::Pin<
            Box<
                dyn std::future::Future<Output = Result<ProviderStream, ProviderError>> + Send + 'a,
            >,
        > {
            panic!("provider exploded");
        }
    }

    #[tokio::test]
    async fn panic_in_provider_still_publishes_exactly_one_terminal() {
        let provider: Arc<dyn Provider> = Arc::new(PanicProvider);
        let h = harness("panicterm", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let accepted = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(
                &token,
                accepted,
                "s1",
                "hello",
                "run-panic",
                false,
                Vec::new(),
            )
            .await
        });
        let joined = tokio::time::timeout(Duration::from_secs(2), handle).await;
        let join = joined.expect("panicked run must not hang the waiter");
        assert!(join.is_err(), "panic resumes after publishing: {join:?}");

        let mut events = collect_until(&mut sub, Duration::from_secs(2), |e| {
            !run_completes(e, "run-panic").is_empty()
        })
        .await;
        drain_more(&mut sub, &mut events, Duration::from_millis(300)).await;
        let completes = run_completes(&events, "run-panic");
        assert_eq!(
            completes.len(),
            1,
            "panic publishes exactly once: {events:?}"
        );
        let err = completes[0]["error"].as_str().expect("error set");
        assert!(err.contains("panicked"), "panic error terminal: {err}");
        assert!(
            err.contains("provider exploded"),
            "panic message kept: {err}"
        );

        let msgs = messages(&h, "s1");
        assert!(
            msgs.iter().any(|m| m.role == "user"),
            "user persisted before the panicking provider call: {msgs:?}"
        );
    }

    #[tokio::test]
    async fn busy_probe_mirrors_accept_active_and_completion() {
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("slow"), ProviderPart::finish("end_turn")],
            delay: Duration::from_secs(5),
        }));
        let h = harness("busyprobe", provider);
        seed_session(&h, "s1");
        assert!(!h.registry.is_session_busy(&h.ws_id, "s1"), "idle probe");

        let accepted = h.supervisor.begin_accepted("s1");
        assert!(
            h.registry.is_session_busy(&h.ws_id, "s1"),
            "accepted counts as busy in the probe"
        );

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let handle = tokio::spawn(async move {
            sup.run_accepted(
                &token,
                accepted,
                "s1",
                "long",
                "run-probe",
                false,
                Vec::new(),
            )
            .await
        });
        wait_active_run_id(&h, "s1", "run-probe").await;
        assert!(h.registry.is_session_busy(&h.ws_id, "s1"), "active probe");

        h.supervisor.cancel("s1");
        let _ = tokio::time::timeout(Duration::from_secs(2), handle)
            .await
            .expect("run unwinds");
        let deadline = Instant::now() + Duration::from_secs(2);
        while h.registry.is_session_busy(&h.ws_id, "s1") {
            assert!(
                Instant::now() < deadline,
                "probe stuck busy after completion"
            );
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
        assert!(!h.supervisor.is_busy("s1"), "supervisor idle too");
    }

    #[tokio::test]
    async fn cancel_settle_racing_owner_finish_publishes_one_terminal() {
        // Regression (fix round 2): settle eligibility is decided
        // under the drain lock, so even when the owning turn
        // finishes + unregisters + publishes while the settle is
        // in flight, a duplicated queued run_id cannot produce a
        // second terminal. Looped to widen the race window.
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("hi"), ProviderPart::finish("end_turn")],
            delay: Duration::from_millis(200),
        }));
        let h = harness("duprace", provider);
        let mut sub = h.broker.subscribe(&h.ws_id);

        for i in 0..20 {
            let session_id = format!("s{i}");
            let run_id = format!("run-{i}");
            seed_session(&h, &session_id);
            let sup = h.supervisor.clone();
            let token = h.supervisor.workspace_token();
            let first = h.supervisor.begin_accepted(&session_id);
            let sid2 = session_id.clone();
            let rid2 = run_id.clone();
            let handle = tokio::spawn(async move {
                sup.run_accepted(&token, first, &sid2, "first", &rid2, false, Vec::new())
                    .await
            });
            let deadline = Instant::now() + Duration::from_secs(5);
            while h.supervisor.active_run_id(&session_id).as_deref() != Some(run_id.as_str()) {
                assert!(Instant::now() < deadline, "run {run_id} never active");
                tokio::time::sleep(Duration::from_millis(2)).await;
            }
            let second = h.supervisor.begin_accepted(&session_id);
            let queued_rc = h
                .supervisor
                .run_accepted(
                    &h.supervisor.workspace_token(),
                    second,
                    &session_id,
                    "second",
                    &run_id,
                    false,
                    Vec::new(),
                )
                .await;
            assert!(queued_rc.is_none(), "duplicate queues behind owner");
            h.supervisor.cancel(&session_id);
            let rc = tokio::time::timeout(Duration::from_secs(5), handle)
                .await
                .expect("owner unwinds")
                .expect("task joins")
                .expect("owner terminal payload");
            assert!(rc.cancelled && rc.run_id == run_id, "{rc:?}");
        }

        let mut events = collect_until(&mut sub, Duration::from_secs(10), |e| {
            (0..20).all(|i| !run_completes(e, &format!("run-{i}")).is_empty())
        })
        .await;
        drain_more(&mut sub, &mut events, Duration::from_millis(500)).await;
        for i in 0..20 {
            let run_id = format!("run-{i}");
            assert_eq!(
                run_completes(&events, &run_id).len(),
                1,
                "{run_id} exactly one terminal across owner+settle: {events:?}"
            );
        }
    }

    struct GatePanicProvider {
        gate: Arc<tokio::sync::Notify>,
        panicked: std::sync::atomic::AtomicBool,
        stub: StubProvider,
    }

    impl Provider for GatePanicProvider {
        fn stream<'a>(
            &'a self,
            ctx: &'a ProviderCtx,
            req: ProviderRequest,
        ) -> std::pin::Pin<
            Box<
                dyn std::future::Future<Output = Result<ProviderStream, ProviderError>> + Send + 'a,
            >,
        > {
            if !self
                .panicked
                .swap(true, std::sync::atomic::Ordering::SeqCst)
            {
                let gate = self.gate.clone();
                Box::pin(async move {
                    gate.notified().await;
                    panic!("provider exploded");
                })
            } else {
                self.stub.stream(ctx, req)
            }
        }
    }

    #[tokio::test]
    async fn panic_with_queued_followup_runs_followup_and_unwedges() {
        let gate = Arc::new(tokio::sync::Notify::new());
        let provider: Arc<dyn Provider> = Arc::new(GatePanicProvider {
            gate: gate.clone(),
            panicked: std::sync::atomic::AtomicBool::new(false),
            stub: StubProvider::new(StubScript {
                parts: vec![text("follow"), ProviderPart::finish("end_turn")],
                delay: Duration::ZERO,
            }),
        });
        let h = harness("panicfollow", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(
                &token,
                first,
                "s1",
                "boom prompt",
                "run-panic",
                false,
                Vec::new(),
            )
            .await
        });
        wait_active_run_id(&h, "s1", "run-panic").await;

        let second = h.supervisor.begin_accepted("s1");
        let queued_rc = h
            .supervisor
            .run_accepted(
                &h.supervisor.workspace_token(),
                second,
                "s1",
                "follow prompt",
                "run-b",
                false,
                Vec::new(),
            )
            .await;
        assert!(
            queued_rc.is_none(),
            "follow-up queues behind panicking turn"
        );
        assert_eq!(h.supervisor.queued_prompts("s1"), 1);

        // Release the gate: the first provider call panics.
        gate.notify_one();
        let joined = tokio::time::timeout(Duration::from_secs(5), handle)
            .await
            .expect("panicking run unwinds (after successor cleanup)");
        assert!(joined.is_err(), "panic still propagates: {joined:?}");

        // The panicking run got its terminal and the queued
        // follow-up ran to its own terminal during cleanup.
        let mut events = collect_until(&mut sub, Duration::from_secs(5), |e| {
            !run_completes(e, "run-panic").is_empty() && !run_completes(e, "run-b").is_empty()
        })
        .await;
        drain_more(&mut sub, &mut events, Duration::from_millis(300)).await;
        let panics = run_completes(&events, "run-panic");
        assert_eq!(panics.len(), 1, "panic terminal exactly once: {events:?}");
        assert!(
            panics[0]["error"]
                .as_str()
                .expect("error set")
                .contains("panicked"),
            "panic terminal: {panics:?}"
        );
        let follows = run_completes(&events, "run-b");
        assert_eq!(
            follows.len(),
            1,
            "follow-up terminal exactly once: {events:?}"
        );
        assert_eq!(follows[0]["text"], "follow", "follow-up ran: {follows:?}");
        assert!(
            follows[0].get("cancelled").is_none() || follows[0]["cancelled"] == false,
            "follow-up not cancelled: {follows:?}"
        );

        // Session is not wedged: no leaked active entry, probe
        // clear, and the next prompt is accepted and completes.
        assert!(!h.supervisor.is_busy("s1"), "no leaked active entry");
        assert!(!h.registry.is_session_busy(&h.ws_id, "s1"), "probe clear");
        assert_eq!(h.supervisor.queued_prompts("s1"), 0);

        let third = h.supervisor.begin_accepted("s1");
        let rc = tokio::time::timeout(
            Duration::from_secs(5),
            h.supervisor.run_accepted(
                &h.supervisor.workspace_token(),
                third,
                "s1",
                "after",
                "run-c",
                false,
                Vec::new(),
            ),
        )
        .await
        .expect("next prompt accepted after panic")
        .expect("next prompt terminal payload");
        assert_eq!(rc.run_id, "run-c");
        assert_eq!(rc.text, "follow");
        assert!(!rc.cancelled && rc.error.is_empty(), "{rc:?}");
    }

    #[tokio::test]
    async fn two_queued_duplicate_run_ids_cancel_to_one_terminal() {
        // Regression (fix round 3A): both queued duplicates drain
        // under cancel's lock; the first claims the run_id, the
        // second claims nothing and publishes nothing.
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("slow"), ProviderPart::finish("end_turn")],
            delay: Duration::from_secs(5),
        }));
        let h = harness("twodups", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(&token, first, "s1", "first", "run-a", false, Vec::new())
                .await
        });
        wait_active_run_id(&h, "s1", "run-a").await;

        for prompt in ["second", "third"] {
            let accepted = h.supervisor.begin_accepted("s1");
            let queued_rc = h
                .supervisor
                .run_accepted(
                    &h.supervisor.workspace_token(),
                    accepted,
                    "s1",
                    prompt,
                    "run-x",
                    false,
                    Vec::new(),
                )
                .await;
            assert!(queued_rc.is_none(), "{prompt} queues behind owner");
        }
        assert_eq!(h.supervisor.queued_prompts("s1"), 2);

        h.supervisor.cancel("s1");
        let rc = tokio::time::timeout(Duration::from_secs(2), handle)
            .await
            .expect("owner unwinds")
            .expect("task joins")
            .expect("owner payload");
        assert!(rc.cancelled && rc.run_id == "run-a", "{rc:?}");

        let mut events = collect_until(&mut sub, Duration::from_secs(3), |e| {
            !run_completes(e, "run-a").is_empty() && !run_completes(e, "run-x").is_empty()
        })
        .await;
        drain_more(&mut sub, &mut events, Duration::from_millis(400)).await;
        assert_eq!(run_completes(&events, "run-a").len(), 1, "{events:?}");
        let xs = run_completes(&events, "run-x");
        assert_eq!(
            xs.len(),
            1,
            "two queued duplicates settle to exactly one terminal: {events:?}"
        );
        assert_eq!(xs[0]["cancelled"], Value::Bool(true));

        let msgs = messages(&h, "s1");
        assert_eq!(
            msgs.iter().filter(|m| m.role == "assistant").count(),
            1,
            "neither duplicate ran: {msgs:?}"
        );
    }

    #[test]
    fn delayed_settle_recheck_skips_after_reuse_reclaims() {
        // Regression (fix round 3A): a settle claim minted at drain
        // time no longer holds once a fresh-epoch reuse of the
        // run_id registers (clearing the claim) and re-claims it;
        // the delayed settle re-check then drops its publish.
        let provider: Arc<dyn Provider> = stub(vec![text("hi"), ProviderPart::finish("end_turn")]);
        let h = harness("settleclaim", provider);
        seed_session(&h, "s1");

        let call = QueuedCall {
            session_id: "s1".to_string(),
            prompt: "dup".to_string(),
            run_id: "run-x".to_string(),
            hidden_user_message: false,
            attachments: Vec::new(),
            seq: 0,
        };
        let settle_uid = h.supervisor.inner.next_turn_uid();
        {
            let mut state = h.supervisor.inner.lock();
            assert!(
                claim_settle_locked(&mut state, &call, settle_uid),
                "first drain claims the run_id"
            );
            // Second queued duplicate at a later drain: claimed.
            let settle_uid2 = h.supervisor.inner.next_turn_uid();
            assert!(
                !claim_settle_locked(&mut state, &call, settle_uid2),
                "second duplicate claims nothing"
            );
            assert!(still_claimed_locked(&state, "s1", "run-x", settle_uid));
        }
        // Fresh-epoch reuse registers (clears claim) and re-claims.
        let reuse_uid = h.supervisor.inner.next_turn_uid();
        {
            let mut state = h.supervisor.inner.lock();
            register_terminal_owner_locked(&mut state, "s1", "run-x", reuse_uid, true);
        }
        assert!(h.supervisor.claim_terminal("s1", "run-x", reuse_uid));
        // The delayed settle's re-check now fails: no duplicate.
        assert!(
            !h.supervisor.still_claimed("s1", "run-x", settle_uid),
            "delayed settle must not publish after reuse reclaimed"
        );
    }

    #[tokio::test]
    async fn finished_run_id_reused_via_queued_handoff_publishes() {
        // Regression (fix round 3C): A(x) finishes (suppressed by
        // queued C(x)); B(y) runs; C(x) is handed off after B with
        // a different predecessor run_id, so its epoch is fresh
        // and its terminal publishes exactly once (not zero — a
        // stale claim must not suppress the reused id).
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("hi"), ProviderPart::finish("end_turn")],
            delay: Duration::from_millis(200),
        }));
        let h = harness("reusehandoff", provider);
        seed_session(&h, "s1");
        let mut sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(&token, first, "s1", "first", "run-x", false, Vec::new())
                .await
        });
        wait_active_run_id(&h, "s1", "run-x").await;

        for (prompt, run_id) in [("second", "run-y"), ("third", "run-x")] {
            let accepted = h.supervisor.begin_accepted("s1");
            let queued_rc = h
                .supervisor
                .run_accepted(
                    &h.supervisor.workspace_token(),
                    accepted,
                    "s1",
                    prompt,
                    run_id,
                    false,
                    Vec::new(),
                )
                .await;
            assert!(queued_rc.is_none(), "{prompt} queues");
        }
        assert_eq!(h.supervisor.queued_prompts("s1"), 2);

        let first_rc = tokio::time::timeout(Duration::from_secs(5), handle)
            .await
            .expect("chain completes")
            .expect("task joins")
            .expect("payload");
        assert_eq!(first_rc.run_id, "run-x");

        // Go suppression: A(x) owes no terminal while C(x) sits in
        // the queue behind B(y); C is the single publisher for
        // run-x (its epoch is fresh vs predecessor B(y)).
        let mut events = collect_until(&mut sub, Duration::from_secs(5), |e| {
            !run_completes(e, "run-x").is_empty() && !run_completes(e, "run-y").is_empty()
        })
        .await;
        drain_more(&mut sub, &mut events, Duration::from_millis(400)).await;

        let xs = run_completes(&events, "run-x");
        assert_eq!(
            xs.len(),
            1,
            "reused C(x) publishes exactly once (A suppressed): {events:?}"
        );
        assert_eq!(run_completes(&events, "run-y").len(), 1, "{events:?}");

        let msgs = messages(&h, "s1");
        let assistants: Vec<&proto::Message> =
            msgs.iter().filter(|m| m.role == "assistant").collect();
        assert_eq!(assistants.len(), 3, "all three turns ran: {msgs:?}");
        assert_eq!(
            xs[0]["message_id"].as_str(),
            Some(assistants[2].id.as_str()),
            "the single x terminal is C's assistant: {xs:?} vs {assistants:?}"
        );
        assert!(!h.supervisor.is_busy("s1"), "idle after chain");

        // Fresh dispatch reusing the finished run_id again also
        // publishes exactly once (epoch/eviction reuse path).
        let fourth = h.supervisor.begin_accepted("s1");
        let rc = tokio::time::timeout(
            Duration::from_secs(5),
            h.supervisor.run_accepted(
                &h.supervisor.workspace_token(),
                fourth,
                "s1",
                "fourth",
                "run-x",
                false,
                Vec::new(),
            ),
        )
        .await
        .expect("reuse dispatch completes")
        .expect("reuse terminal payload");
        assert_eq!(rc.run_id, "run-x");
        assert!(!rc.cancelled && rc.error.is_empty(), "{rc:?}");
        let mut events2 = collect_until(&mut sub, Duration::from_secs(5), |e| {
            e.iter().any(|p| {
                p.payload_type == events::payload_type::RUN_COMPLETE
                    && p.payload["payload"]["message_id"] == Value::String(rc.message_id.clone())
            })
        })
        .await;
        drain_more(&mut sub, &mut events2, Duration::from_millis(300)).await;
        let d_completes: Vec<&Value> = events2
            .iter()
            .filter(|p| {
                p.payload_type == events::payload_type::RUN_COMPLETE
                    && p.payload["payload"]["message_id"] == Value::String(rc.message_id.clone())
            })
            .map(|p| &p.payload["payload"])
            .collect();
        assert_eq!(
            d_completes.len(),
            1,
            "reuse D(x) terminal exactly once: {events2:?}"
        );
    }

    #[tokio::test]
    async fn stale_handoff_decide_bails_without_touching_queue_or_active() {
        // Regression (fix round 3B): a decision from a token that
        // is not the active turn's must not pop the queue or
        // overwrite the active registration.
        let provider: Arc<dyn Provider> = Arc::new(StubProvider::new(StubScript {
            parts: vec![text("slow"), ProviderPart::finish("end_turn")],
            delay: Duration::from_secs(5),
        }));
        let h = harness("staledecide", provider);
        seed_session(&h, "s1");
        let _sub = h.broker.subscribe(&h.ws_id);

        let sup = h.supervisor.clone();
        let token = h.supervisor.workspace_token();
        let first = h.supervisor.begin_accepted("s1");
        let handle = tokio::spawn(async move {
            sup.run_accepted(&token, first, "s1", "first", "run-a", false, Vec::new())
                .await
        });
        wait_active_run_id(&h, "s1", "run-a").await;

        let second = h.supervisor.begin_accepted("s1");
        let queued_rc = h
            .supervisor
            .run_accepted(
                &h.supervisor.workspace_token(),
                second,
                "s1",
                "second",
                "run-b",
                false,
                Vec::new(),
            )
            .await;
        assert!(queued_rc.is_none());
        assert_eq!(h.supervisor.queued_prompts("s1"), 1);
        let owner_before = h.supervisor.active_turn_uid("s1");

        // Stale decision: foreign token, dummy outer payload.
        let dummy = proto::RunComplete {
            session_id: "s1".to_string(),
            run_id: "run-a".to_string(),
            ..Default::default()
        };
        let decision = h
            .supervisor
            .handoff_decide("s1", &CancellationToken::new(), &dummy);
        assert!(decision.next.is_none(), "stale decide registers nothing");
        assert!(decision.dropped.is_empty(), "stale decide drops nothing");
        assert_eq!(
            h.supervisor.queued_prompts("s1"),
            1,
            "queue untouched by stale decide"
        );
        assert_eq!(
            h.supervisor.active_run_id("s1").as_deref(),
            Some("run-a"),
            "active registration untouched"
        );
        assert_eq!(
            h.supervisor.active_turn_uid("s1"),
            owner_before,
            "active owner unchanged"
        );

        h.supervisor.cancel("s1");
        let _ = tokio::time::timeout(Duration::from_secs(2), handle).await;
    }
}
