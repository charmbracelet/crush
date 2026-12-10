use std::io;
use std::os::unix::fs::FileTypeExt;
use std::path::Path;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};

use axum::body::Body;
use axum::extract::{Request, State};
use axum::http::StatusCode;
use axum::response::Response;
use axum::routing::{get, post};
use axum::{Json, Router};
use tokio::net::{TcpListener, UnixListener};
use tokio::sync::oneshot;

use crate::cli::Host;
use crate::proto::{self, VersionInfo};

/// Message carried by every 501 fallback response.
pub const NOT_IMPLEMENTED: &str = "not implemented in rust supervisor";

/// Message carried by a declined idle shutdown. Mirrors the Go
/// backend's not-idle error text.
pub const ERR_NOT_IDLE: &str = "server is hosting live workspaces";

/// Message carried by a health response once shutdown is committed.
/// Mirrors the Go backend's shutting-down error text.
pub const ERR_SHUTTING_DOWN: &str = "server is shutting down";

/// Shared server state.
#[derive(Clone)]
pub struct AppState {
    inner: Arc<AppStateInner>,
}

struct AppStateInner {
    closing: AtomicBool,
    shutdown_tx: std::sync::Mutex<Option<oneshot::Sender<()>>>,
}

impl AppState {
    /// Creates state with no shutdown requested yet.
    pub fn new() -> Self {
        AppState {
            inner: Arc::new(AppStateInner {
                closing: AtomicBool::new(false),
                shutdown_tx: std::sync::Mutex::new(None),
            }),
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

    /// Whether graceful shutdown may proceed. The workspace registry
    /// arrives in Task 5; until then the idle check always declines
    /// and the plain shutdown command is accepted unconditionally.
    fn shutdown_if_idle(&self, command: &str) -> bool {
        if command == proto::COMMAND_SHUTDOWN {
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
}

impl Default for AppState {
    fn default() -> Self {
        Self::new()
    }
}

/// Builds the router: the three skeleton routes plus the supervisor
/// 501 fallback for everything else.
pub fn router(state: AppState) -> Router {
    Router::new()
        .route("/v1/health", get(handle_health))
        .route("/v1/version", get(handle_version))
        .route("/v1/control", post(handle_control))
        .fallback(not_implemented)
        .with_state(state)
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

/// Serves the router on `host`'s listener until shutdown is signaled.
/// Returns once graceful shutdown has completed.
pub async fn serve(host: Host, state: AppState) -> io::Result<()> {
    let app = router(state.clone());
    let (shutdown_tx, shutdown_rx) = oneshot::channel::<()>();
    state.register_shutdown(shutdown_tx);

    match host {
        Host::Unix(path) => {
            ensure_parent_dir(&path)?;
            let (listener, removed_stale) = bind_unix(&path).await?;
            chmod_owner_only(&path);
            if removed_stale {
                eprintln!("Removed stale socket before binding: {}", path.display());
            }
            axum::serve(listener, app)
                .with_graceful_shutdown(async move {
                    let _ = shutdown_rx.await;
                })
                .await?;
            remove_socket_if_ours(&path).await;
            Ok(())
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

/// Binds a filesystem unix listener, self-healing from a stale socket
/// file: a path that exists but refuses connections with ECONNREFUSED
/// holds no live listener and is removed before binding. Returns
/// whether a stale file was removed.
async fn bind_unix(path: &Path) -> io::Result<(UnixListener, bool)> {
    match UnixListener::bind(path) {
        Ok(listener) => Ok((listener, false)),
        Err(err) if err.kind() == io::ErrorKind::AddrInUse => {
            if !probe_stale(path).await {
                return Err(err);
            }
            let mut removed = false;
            match std::fs::remove_file(path) {
                Ok(()) => removed = true,
                Err(e) if e.kind() == io::ErrorKind::NotFound => {}
                Err(e) => return Err(e),
            }
            UnixListener::bind(path).map(|listener| (listener, removed))
        }
        Err(err) => Err(err),
    }
}

async fn probe_stale(path: &Path) -> bool {
    // A path with no socket file is never stale: binding then fails
    // for another reason and surfaces as-is.
    match std::fs::metadata(path) {
        Ok(meta) if meta.file_type().is_socket() => {}
        _ => return false,
    }
    match tokio::time::timeout(
        std::time::Duration::from_millis(200),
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

fn chmod_owner_only(path: &Path) {
    use std::os::unix::fs::PermissionsExt;
    if let Ok(meta) = std::fs::metadata(path) {
        let mut perms = meta.permissions();
        perms.set_mode(0o600);
        let _ = std::fs::set_permissions(path, perms);
    }
}

async fn remove_socket_if_ours(path: &Path) {
    // Best effort: another server may have rebound the path by now, in
    // which case the file is a live socket and must stay. Only remove
    // when nothing is listening there anymore.
    if probe_stale(path).await {
        let _ = std::fs::remove_file(path);
    }
}

/// Binds a Linux abstract unix listener via `socket2` semantics through
/// tokio's `from_std` conversion.
async fn bind_abstract(name: &str) -> io::Result<UnixListener> {
    let addr = socket_addr_abstract(name);
    // SAFETY: plain socket/bind syscalls with no aliasing concerns.
    let fd = unsafe {
        let fd = libc::socket(libc::AF_UNIX, libc::SOCK_STREAM | libc::SOCK_CLOEXEC, 0);
        if fd < 0 {
            return Err(io::Error::last_os_error());
        }
        let rc = libc::bind(
            fd,
            &addr as *const libc::sockaddr_un as *const libc::sockaddr,
            std::mem::size_of::<libc::sockaddr_un>() as libc::socklen_t,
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
        fd
    };
    let std_listener = {
        use std::os::unix::io::FromRawFd;
        // SAFETY: fd is a listening socket created above and not used
        // elsewhere.
        unsafe { std::os::unix::net::UnixListener::from_raw_fd(fd) }
    };
    UnixListener::from_std(std_listener)
}

fn socket_addr_abstract(name: &str) -> libc::sockaddr_un {
    let mut addr: libc::sockaddr_un = unsafe { std::mem::zeroed() };
    addr.sun_family = libc::AF_UNIX as libc::sa_family_t;
    let bytes = name.as_bytes();
    let len = bytes.len().min(addr.sun_path.len() - 1);
    addr.sun_path[0] = 0;
    for (dst, src) in addr.sun_path.iter_mut().skip(1).zip(bytes.iter().take(len)) {
        *dst = *src as libc::c_char;
    }
    addr
}
