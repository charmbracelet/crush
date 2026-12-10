use std::io;
use std::net::IpAddr;
use std::os::fd::AsRawFd;
use std::os::unix::fs::FileTypeExt;
use std::os::unix::fs::MetadataExt;
use std::path::Path;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};

use axum::body::Body;
use axum::extract::{Request, State};
use axum::http::StatusCode;
use axum::http::header::{HOST, HeaderName, ORIGIN};
use axum::middleware;
use axum::middleware::Next;
use axum::response::Response;
use axum::routing::{get, post};
use axum::{Json, Router};
use tokio::net::{TcpListener, UnixListener};
use tokio::sync::oneshot;

use crate::cli::Host;
use crush_supervisor::proto::{self, VersionInfo};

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

/// Bounds the wait for another process binding the same socket path,
/// mirroring the Go server's socket lock timeout.
const SOCKET_LOCK_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(5);

/// Bounds the dial probe that detects a live listener behind a socket
/// file, mirroring the Go server's stale socket dial timeout.
const STALE_SOCKET_DIAL_TIMEOUT: std::time::Duration = std::time::Duration::from_millis(200);

/// Shared server state.
#[derive(Clone)]
pub struct AppState {
    inner: Arc<AppStateInner>,
}

struct AppStateInner {
    closing: AtomicBool,
    shutdown_tx: std::sync::Mutex<Option<oneshot::Sender<()>>>,
    network: String,
    addr: String,
}

impl AppState {
    /// Creates state with no shutdown requested yet. Defaults to the
    /// unix network so `router` without a host bypasses the
    /// cross-origin guard, mirroring `crossOriginHandler`'s
    /// unix/npipe identity return.
    pub fn new() -> Self {
        Self::for_network("unix", "")
    }

    fn for_network(network: &str, addr: &str) -> Self {
        AppState {
            inner: Arc::new(AppStateInner {
                closing: AtomicBool::new(false),
                shutdown_tx: std::sync::Mutex::new(None),
                network: network.to_string(),
                addr: addr.to_string(),
            }),
        }
    }

    /// Creates state bound to `host` for the cross-origin guard:
    /// TCP hosts carry the listen address; unix/abstract hosts bypass.
    pub fn for_host(host: &Host) -> Self {
        match host {
            Host::Unix(_) => Self::for_network("unix", ""),
            Host::Abstract(_) => Self::for_network("unix", ""),
            Host::Tcp(addr) => Self::for_network("tcp", &addr.to_string()),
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

    /// Reports whether `host` (a request Host header value) names the
    /// server in a way DNS rebinding cannot forge: localhost, an IP
    /// literal, or the host the server listens on. Mirrors
    /// `isAllowedHost` in `internal/server/cross_origin.go`.
    fn is_allowed_host(&self, host: &str) -> bool {
        let name = hostname_of(host);
        if name.eq_ignore_ascii_case("localhost") {
            return true;
        }
        if name.parse::<IpAddr>().is_ok() {
            return true;
        }
        name.eq_ignore_ascii_case(&hostname_of(&self.inner.addr))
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
    if state.inner.network == "unix" || state.inner.network == "npipe" {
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
    origin_host(&origin) != Some(host.as_str())
}

/// Extracts the hostname from a Host-header-style `host[:port]` value,
/// mirroring Go's `(&url.URL{Host: host}).Hostname()`: brackets are
/// stripped for IPv6 literals, the port is dropped, and a value with
/// no valid split is used whole.
fn hostname_of(host: &str) -> String {
    if let Some(rest) = host.strip_prefix('[') {
        if let Some(end) = rest.find(']') {
            return rest[..end].to_string();
        }
        return host.to_string();
    }
    match host.rsplit_once(':') {
        Some((name, port)) if !port.is_empty() && port.bytes().all(|b| b.is_ascii_digit()) => {
            name.to_string()
        }
        _ => host.to_string(),
    }
}

/// Extracts the host (with port) from an Origin header value,
/// mirroring Go's `url.Parse(origin).Host`. Returns None when the
/// value has no `://` authority, which Go surfaces as an empty Host
/// (mismatching any non-empty Host) or a parse error above.
fn origin_host(origin: &str) -> Option<&str> {
    let authority = origin.split_once("://")?.1;
    let end = authority.find(['/', '?', '#']).unwrap_or(authority.len());
    let host = &authority[..end];
    if host.is_empty() { None } else { Some(host) }
}

fn header_str(headers: &axum::http::HeaderMap, name: &HeaderName) -> Option<String> {
    headers.get(name)?.to_str().ok().map(str::to_string)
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
