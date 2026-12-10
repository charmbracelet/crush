//! End-to-end wire tests for the supervisor skeleton: spawn the real
//! binary on a temporary unix socket and drive it with raw HTTP/1.1.
//!
//! Covers the Task 1 contract: `GET /v1/health` answers 200 while
//! serving and 503 once shutdown is committed, `GET /v1/version`
//! carries the Go `VersionInfo` keys, control commands follow the
//! Go handler's status codes, and every unimplemented route answers
//! the supervisor 501 JSON.

use std::io::{Read, Write};
use std::net::{SocketAddr, TcpListener as StdTcpListener, TcpStream};
// `SocketAddrExt::from_abstract_name` lives under `os::android` on
// Android targets and `os::linux` elsewhere; gate so non-Android
// builds resolve the Linux module.
#[cfg(target_os = "android")]
use std::os::android::net::SocketAddrExt;
#[cfg(not(target_os = "android"))]
use std::os::linux::net::SocketAddrExt;
use std::os::unix::net::UnixStream;
use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{Duration, Instant};

static COUNTER: AtomicU64 = AtomicU64::new(0);

struct Server {
    child: Child,
    sock: PathBuf,
    data_dir: PathBuf,
}

impl Server {
    fn spawn() -> Server {
        let n = COUNTER.fetch_add(1, Ordering::SeqCst);
        let base = std::env::temp_dir().join(format!("crush-sup-e2e-{}-{}", std::process::id(), n));
        let data_dir = base.with_extension("data");
        std::fs::create_dir_all(&data_dir).expect("create data dir");
        let sock = base.with_extension("sock");
        let _ = std::fs::remove_file(&sock);

        let child = Command::new(env!("CARGO_BIN_EXE_crush-supervisor"))
            .arg("--host")
            .arg(format!("unix://{}", sock.display()))
            .arg("--data-dir")
            .arg(&data_dir)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::piped())
            .spawn()
            .expect("spawn supervisor");

        let server = Server {
            child,
            sock,
            data_dir,
        };
        server.wait_ready();
        server
    }

    fn wait_ready(&self) {
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            match http(self, "GET", "/v1/health", None) {
                Ok((200, _)) => return,
                Ok((status, _)) => panic!("health answered {status} before ready"),
                Err(_) => {
                    assert!(
                        Instant::now() < deadline,
                        "supervisor never became ready on {}",
                        self.sock.display()
                    );
                    std::thread::sleep(Duration::from_millis(25));
                }
            }
        }
    }

    fn shutdown_and_wait(&mut self) {
        if self.child.try_wait().expect("poll supervisor").is_none()
            && let Ok((status, _)) = http(
                self,
                "POST",
                "/v1/control",
                Some(r#"{"command":"shutdown"}"#),
            )
        {
            // The listener may already have closed if an earlier
            // shutdown is still draining; a failed request is covered
            // by the exit wait below, which proves termination.
            assert_eq!(status, 200, "shutdown control must be accepted");
        }
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            match self.child.try_wait() {
                Ok(Some(_)) => return,
                Ok(None) => {
                    assert!(
                        Instant::now() < deadline,
                        "supervisor did not exit after shutdown"
                    );
                    std::thread::sleep(Duration::from_millis(25));
                }
                Err(e) => panic!("waiting on supervisor: {e}"),
            }
        }
    }
}

impl Drop for Server {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
        let _ = std::fs::remove_file(&self.sock);
        let _ = std::fs::remove_file(lock_path_for(&self.sock));
        let _ = std::fs::remove_dir_all(&self.data_dir);
    }
}

fn lock_path_for(sock: &std::path::Path) -> PathBuf {
    let mut os = sock.as_os_str().to_os_string();
    os.push(".lock");
    PathBuf::from(os)
}

/// Spawns a supervisor on an abstract socket and returns the child
/// and abstract name. The caller kills the child.
fn spawn_abstract(name: &str) -> Child {
    let data_dir = std::env::temp_dir().join(format!(
        "crush-sup-e2e-abstract-{}-{}",
        std::process::id(),
        name
    ));
    std::fs::create_dir_all(&data_dir).expect("create data dir");
    Command::new(env!("CARGO_BIN_EXE_crush-supervisor"))
        .arg("--host")
        .arg(format!("unix://@{name}"))
        .arg("--data-dir")
        .arg(&data_dir)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .expect("spawn supervisor on abstract socket")
}

/// One raw HTTP/1.1 request over the server's filesystem socket.
/// Returns the status code and the response body.
fn http(
    server: &Server,
    method: &str,
    path: &str,
    body: Option<&str>,
) -> Result<(u16, String), String> {
    http_on(&server.sock, method, path, body)
}

/// Sends raw HTTP/1.1 to the abstract socket `name` (without leading
/// `@`). Returns the status code and the response body.
fn http_abstract(
    name: &str,
    method: &str,
    path: &str,
    body: Option<&str>,
) -> Result<(u16, String), String> {
    // `from_abstract_name` takes the name without the leading NUL;
    // the std implementation supplies it.
    let addr = std::os::unix::net::SocketAddr::from_abstract_name(name.as_bytes())
        .map_err(|e| format!("abstract addr: {e}"))?;
    let mut stream =
        UnixStream::connect_addr(&addr).map_err(|e| format!("connect abstract @{name}: {e}"))?;
    request_on(&mut stream, method, path, body)
}

fn http_on(
    sock: &std::path::Path,
    method: &str,
    path: &str,
    body: Option<&str>,
) -> Result<(u16, String), String> {
    let mut stream =
        UnixStream::connect(sock).map_err(|e| format!("connect {}: {e}", sock.display()))?;
    request_on(&mut stream, method, path, body)
}

fn request_on(
    stream: &mut UnixStream,
    method: &str,
    path: &str,
    body: Option<&str>,
) -> Result<(u16, String), String> {
    request_on_headers(stream, method, path, body, "Host: localhost\r\n")
}

fn request_on_headers<S: Read + Write>(
    stream: &mut S,
    method: &str,
    path: &str,
    body: Option<&str>,
    headers: &str,
) -> Result<(u16, String), String> {
    let body = body.unwrap_or("");
    let req = format!(
        "{method} {path} HTTP/1.1\r\n{headers}Content-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
        body.len()
    );
    stream
        .write_all(req.as_bytes())
        .map_err(|e| format!("write request: {e}"))?;
    let mut raw = String::new();
    stream
        .read_to_string(&mut raw)
        .map_err(|e| format!("read response: {e}"))?;
    let status: u16 = raw
        .split_whitespace()
        .nth(1)
        .ok_or_else(|| format!("malformed response: {raw:?}"))?
        .parse()
        .map_err(|_| format!("malformed status line: {raw:?}"))?;
    let body = raw
        .split_once("\r\n\r\n")
        .map(|(_, b)| b.to_string())
        .unwrap_or_default();
    Ok((status, body))
}

fn http_on_headers(
    sock: &std::path::Path,
    method: &str,
    path: &str,
    body: Option<&str>,
    headers: &str,
) -> Result<(u16, String), String> {
    let mut stream =
        UnixStream::connect(sock).map_err(|e| format!("connect {}: {e}", sock.display()))?;
    request_on_headers(&mut stream, method, path, body, headers)
}

fn http_tcp_headers(
    addr: SocketAddr,
    method: &str,
    path: &str,
    body: Option<&str>,
    headers: &str,
) -> Result<(u16, String), String> {
    let mut stream = TcpStream::connect(addr).map_err(|e| format!("connect {addr}: {e}"))?;
    request_on_headers(&mut stream, method, path, body, headers)
}

fn json(body: &str) -> serde_json::Value {
    serde_json::from_str(body).unwrap_or_else(|e| panic!("invalid JSON body {body:?}: {e}"))
}

#[test]
fn health_200_then_503_after_shutdown() {
    let mut server = Server::spawn();

    let (status, _) = http(&server, "GET", "/v1/health", None).expect("health");
    assert_eq!(status, 200, "health must answer 200 while serving");

    // The shutdown probe uses its own connection, outside the poll
    // loop below, so the 503 transition is observable before drain.
    let (status, _) = http(
        &server,
        "POST",
        "/v1/control",
        Some(r#"{"command":"shutdown"}"#),
    )
    .expect("control shutdown");
    assert_eq!(status, 200, "shutdown control must be accepted");

    // Once shutdown is committed the server reports 503 until it exits.
    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        match http(&server, "GET", "/v1/health", None) {
            Ok((503, _)) => break,
            Ok((status, _)) => {
                assert!(
                    Instant::now() < deadline,
                    "health answered {status} after shutdown, never 503"
                );
                std::thread::sleep(Duration::from_millis(25));
            }
            Err(_) => {
                // The listener may close between polls while draining;
                // a 503 already committed is what this loop waits for,
                // so keep polling until the deadline rather than
                // treating a refused connection as success.
                assert!(
                    Instant::now() < deadline,
                    "health never answered 503 after shutdown"
                );
                std::thread::sleep(Duration::from_millis(25));
            }
        }
    }

    server.shutdown_and_wait();
}

#[test]
fn version_has_go_version_info_keys() {
    let mut server = Server::spawn();

    let (status, body) = http(&server, "GET", "/v1/version", None).expect("version");
    assert_eq!(status, 200, "version must answer 200");
    let v = json(&body);
    for key in ["version", "commit", "build_id", "go_version", "platform"] {
        assert!(
            v.get(key).is_some(),
            "version JSON missing key {key:?}: {body}"
        );
    }

    server.shutdown_and_wait();
}

#[test]
fn unknown_route_answers_501_json() {
    let mut server = Server::spawn();

    for path in ["/v1/workspaces", "/v1/nope", "/"] {
        let (status, body) = http(&server, "GET", path, None).expect("unknown route");
        assert_eq!(status, 501, "{path} must answer 501 before implementation");
        let v = json(&body);
        assert_eq!(
            v.get("message").and_then(|m| m.as_str()),
            Some("not implemented in rust supervisor"),
            "{path} 501 body must carry the supervisor message: {body}"
        );
    }

    server.shutdown_and_wait();
}

#[test]
fn shutdown_if_idle_is_409_until_registry_arrives() {
    let mut server = Server::spawn();

    // Known gap closed by the workspace registry task: with no
    // registry yet, the idle check always declines.
    let (status, body) = http(
        &server,
        "POST",
        "/v1/control",
        Some(r#"{"command":"shutdown_if_idle"}"#),
    )
    .expect("control shutdown_if_idle");
    assert_eq!(status, 409, "shutdown_if_idle must decline with 409");
    let v = json(&body);
    assert_eq!(
        v.get("message").and_then(|m| m.as_str()),
        Some("server is hosting live workspaces"),
        "409 body must carry the not-idle message: {body}"
    );

    // A declined shutdown leaves the server serving.
    let (status, _) = http(&server, "GET", "/v1/health", None).expect("health");
    assert_eq!(
        status, 200,
        "health must stay 200 after a declined shutdown"
    );

    server.shutdown_and_wait();
}

#[test]
fn unknown_and_malformed_control_commands_are_400() {
    let mut server = Server::spawn();

    let (status, body) = http(
        &server,
        "POST",
        "/v1/control",
        Some(r#"{"command":"explode"}"#),
    )
    .expect("control unknown command");
    assert_eq!(status, 400, "unknown command must answer 400");
    assert_eq!(
        json(&body).get("message").and_then(|m| m.as_str()),
        Some("unknown command"),
        "400 body must name the problem: {body}"
    );

    let (status, body) =
        http(&server, "POST", "/v1/control", Some("not json")).expect("control malformed");
    assert_eq!(status, 400, "malformed body must answer 400");
    assert_eq!(
        json(&body).get("message").and_then(|m| m.as_str()),
        Some("failed to decode request"),
        "400 body must name the problem: {body}"
    );

    server.shutdown_and_wait();
}

#[test]
fn wrong_method_answers_501_json() {
    let mut server = Server::spawn();

    for (method, path) in [
        ("POST", "/v1/health"),
        ("PUT", "/v1/health"),
        ("DELETE", "/v1/version"),
        ("GET", "/v1/control"),
        ("PATCH", "/v1/version"),
    ] {
        let (status, body) =
            http(&server, method, path, None).unwrap_or_else(|e| panic!("{method} {path}: {e}"));
        assert_eq!(status, 501, "{method} {path} must answer 501, not 405");
        assert_eq!(
            json(&body).get("message").and_then(|m| m.as_str()),
            Some("not implemented in rust supervisor"),
            "{method} {path} 501 body must carry the supervisor message: {body}"
        );
    }

    server.shutdown_and_wait();
}

#[test]
fn abstract_socket_host_serves() {
    let name = format!("crush-sup-e2e-{}-abstract", std::process::id());
    let mut child = spawn_abstract(&name);

    // Poll health until the abstract listener accepts.
    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        match http_abstract(&name, "GET", "/v1/health", None) {
            Ok((200, _)) => break,
            Ok((status, _)) => panic!("abstract health answered {status} before ready"),
            Err(_) => {
                assert!(
                    Instant::now() < deadline,
                    "abstract supervisor never became ready"
                );
                if let Ok(Some(code)) = child.try_wait() {
                    panic!("abstract supervisor exited early with {code}");
                }
                std::thread::sleep(Duration::from_millis(25));
            }
        }
    }

    let (status, _body) = http_abstract(
        &name,
        "POST",
        "/v1/control",
        Some(r#"{"command":"shutdown"}"#),
    )
    .expect("abstract control shutdown");
    assert_eq!(status, 200, "abstract shutdown control must be accepted");

    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        match child.try_wait().expect("poll abstract supervisor") {
            Some(_) => break,
            None => {
                assert!(
                    Instant::now() < deadline,
                    "abstract supervisor did not exit"
                );
                std::thread::sleep(Duration::from_millis(25));
            }
        }
    }
}

#[test]
fn stale_socket_file_is_cleaned_before_bind() {
    let n = COUNTER.fetch_add(1, Ordering::SeqCst);
    let base =
        std::env::temp_dir().join(format!("crush-sup-e2e-stale-{}-{}", std::process::id(), n));
    let sock = base.with_extension("sock");
    let data_dir = base.with_extension("data");
    std::fs::create_dir_all(&data_dir).expect("create data dir");
    let _ = std::fs::remove_file(&sock);

    // Leave a dead socket file behind: bind then drop a listener.
    {
        let listener = std::os::unix::net::UnixListener::bind(&sock).expect("bind stale sock");
        drop(listener);
    }
    assert!(sock.exists(), "stale socket file must exist before spawn");

    let mut child = Command::new(env!("CARGO_BIN_EXE_crush-supervisor"))
        .arg("--host")
        .arg(format!("unix://{}", sock.display()))
        .arg("--data-dir")
        .arg(&data_dir)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .expect("spawn supervisor on stale socket");

    // Poll until serving over the cleaned path.
    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        match http_on(&sock, "GET", "/v1/health", None) {
            Ok((200, _)) => break,
            Ok((status, _)) => panic!("stale-socket health answered {status}"),
            Err(_) => {
                assert!(
                    Instant::now() < deadline,
                    "supervisor never served after stale cleanup"
                );
                if let Ok(Some(code)) = child.try_wait() {
                    panic!("supervisor exited early with {code}");
                }
                std::thread::sleep(Duration::from_millis(25));
            }
        }
    }

    let (status, _) = http_on(
        &sock,
        "POST",
        "/v1/control",
        Some(r#"{"command":"shutdown"}"#),
    )
    .expect("stale-socket shutdown");
    assert_eq!(status, 200, "shutdown must be accepted after stale cleanup");

    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        match child.try_wait().expect("poll stale supervisor") {
            Some(_) => break,
            None => {
                assert!(Instant::now() < deadline, "stale supervisor did not exit");
                std::thread::sleep(Duration::from_millis(25));
            }
        }
    }
    let _ = std::fs::remove_file(&sock);
    let _ = std::fs::remove_file(lock_path_for(&sock));
    let _ = std::fs::remove_dir_all(&data_dir);
}

#[test]
fn live_socket_is_not_unlinked() {
    let n = COUNTER.fetch_add(1, Ordering::SeqCst);
    let base =
        std::env::temp_dir().join(format!("crush-sup-e2e-live-{}-{}", std::process::id(), n));
    let sock = base.with_extension("sock");
    let data_dir = base.with_extension("data");
    std::fs::create_dir_all(&data_dir).expect("create data dir");
    let _ = std::fs::remove_file(&sock);

    // Hold a live listener on the path; a second supervisor start must
    // be refused rather than unlinking the live socket.
    let live = std::os::unix::net::UnixListener::bind(&sock).expect("bind live sock");

    let mut child = Command::new(env!("CARGO_BIN_EXE_crush-supervisor"))
        .arg("--host")
        .arg(format!("unix://{}", sock.display()))
        .arg("--data-dir")
        .arg(&data_dir)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .expect("spawn second supervisor");

    let deadline = Instant::now() + Duration::from_secs(10);
    let exited = loop {
        match child.try_wait().expect("poll second supervisor") {
            Some(_) => break true,
            None => {
                assert!(
                    Instant::now() < deadline,
                    "second supervisor neither exited nor errored on live socket"
                );
                std::thread::sleep(Duration::from_millis(25));
            }
        }
    };
    assert!(exited, "second supervisor must exit on a live socket");
    assert!(
        sock.exists(),
        "live socket file must survive the refused start"
    );
    // The live listener still accepts connections.
    assert!(
        UnixStream::connect(&sock).is_ok(),
        "live listener must still accept"
    );

    drop(live);
    let _ = std::fs::remove_file(&sock);
    let _ = std::fs::remove_file(lock_path_for(&sock));
    let _ = std::fs::remove_dir_all(&data_dir);
}

struct TcpServer {
    child: Child,
    addr: SocketAddr,
    data_dir: PathBuf,
}

impl TcpServer {
    fn spawn() -> TcpServer {
        let n = COUNTER.fetch_add(1, Ordering::SeqCst);
        let data_dir = std::env::temp_dir().join(format!(
            "crush-sup-e2e-tcp-{}-{}-data",
            std::process::id(),
            n
        ));
        std::fs::create_dir_all(&data_dir).expect("create data dir");
        let addr: SocketAddr = StdTcpListener::bind("127.0.0.1:0")
            .expect("bind ephemeral tcp")
            .local_addr()
            .expect("local addr");
        let child = Command::new(env!("CARGO_BIN_EXE_crush-supervisor"))
            .arg("--host")
            .arg(format!("tcp://{addr}"))
            .arg("--data-dir")
            .arg(&data_dir)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::piped())
            .spawn()
            .expect("spawn supervisor on tcp");
        let server = TcpServer {
            child,
            addr,
            data_dir,
        };
        server.wait_ready();
        server
    }

    fn wait_ready(&self) {
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            match http_tcp_headers(self.addr, "GET", "/v1/health", None, "Host: localhost\r\n") {
                Ok((200, _)) => return,
                Ok((status, _)) => panic!("tcp health answered {status} before ready"),
                Err(_) => {
                    assert!(
                        Instant::now() < deadline,
                        "tcp supervisor never became ready on {}",
                        self.addr
                    );
                    std::thread::sleep(Duration::from_millis(25));
                }
            }
        }
    }

    fn shutdown_and_wait(&mut self) {
        if self
            .child
            .try_wait()
            .expect("poll tcp supervisor")
            .is_none()
            && let Ok((status, _)) = http_tcp_headers(
                self.addr,
                "POST",
                "/v1/control",
                Some(r#"{"command":"shutdown"}"#),
                "Host: localhost\r\n",
            )
        {
            assert_eq!(status, 200, "tcp shutdown control must be accepted");
        }
        let deadline = Instant::now() + Duration::from_secs(10);
        loop {
            match self.child.try_wait() {
                Ok(Some(_)) => return,
                Ok(None) => {
                    assert!(
                        Instant::now() < deadline,
                        "tcp supervisor did not exit after shutdown"
                    );
                    std::thread::sleep(Duration::from_millis(25));
                }
                Err(e) => panic!("waiting on tcp supervisor: {e}"),
            }
        }
    }
}

impl Drop for TcpServer {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
        let _ = std::fs::remove_dir_all(&self.data_dir);
    }
}

#[test]
fn cross_origin_evil_host_is_403() {
    let mut server = TcpServer::spawn();

    // Non-strict path that also exercises 501 fallback behind guard
    // ordering will be covered elsewhere; use health for guard check.
    let (status, body) = http_tcp_headers(
        server.addr,
        "GET",
        "/v1/health",
        None,
        "Host: evil.example\r\n",
    )
    .expect("evil host request");
    assert_eq!(status, 403, "evil Host must be rejected");
    assert_eq!(
        json(&body).get("message").and_then(|m| m.as_str()),
        Some(
            "host not allowed: connect via localhost, an IP address, or the host the server listens on"
        ),
        "403 body must name host rejection: {body}"
    );

    server.shutdown_and_wait();
}

#[test]
fn cross_origin_sec_fetch_site_is_403() {
    let mut server = TcpServer::spawn();

    let (status, body) = http_tcp_headers(
        server.addr,
        "GET",
        "/v1/health",
        None,
        "Host: localhost\r\nSec-Fetch-Site: cross-site\r\n",
    )
    .expect("sec-fetch-site request");
    assert_eq!(status, 403, "Sec-Fetch-Site: cross-site must be rejected");
    assert_eq!(
        json(&body).get("message").and_then(|m| m.as_str()),
        Some("cross-origin requests are not allowed"),
        "403 body must name cross-origin rejection: {body}"
    );

    server.shutdown_and_wait();
}

#[test]
fn cross_origin_no_fetch_headers_passes() {
    let mut server = TcpServer::spawn();

    let (status, _) = http_tcp_headers(
        server.addr,
        "GET",
        "/v1/health",
        None,
        "Host: localhost\r\n",
    )
    .expect("plain api request");
    assert_eq!(status, 200, "plain API request must pass");

    // Also allowed Sec-Fetch-Site values.
    for value in ["", "same-origin", "none"] {
        let headers = if value.is_empty() {
            "Host: 127.0.0.1\r\n".to_string()
        } else {
            format!("Host: 127.0.0.1\r\nSec-Fetch-Site: {value}\r\n")
        };
        let (status, body) = http_tcp_headers(server.addr, "GET", "/v1/health", None, &headers)
            .unwrap_or_else(|e| panic!("Sec-Fetch-Site {value:?}: {e}"));
        assert_eq!(status, 200, "Sec-Fetch-Site {value:?} must pass: {body}");
    }

    // Origin matching Host passes (Go compares u.Host != r.Host).
    let (status, _) = http_tcp_headers(
        server.addr,
        "GET",
        "/v1/health",
        None,
        "Host: localhost\r\nOrigin: http://localhost\r\n",
    )
    .expect("matching origin request");
    assert_eq!(status, 200, "Origin equal to Host must pass");

    server.shutdown_and_wait();
}

#[test]
fn cross_origin_tcp_mismatched_origin_and_501_behind_guard() {
    let mut server = TcpServer::spawn();

    let (status, body) = http_tcp_headers(
        server.addr,
        "GET",
        "/v1/health",
        None,
        "Host: localhost\r\nOrigin: http://evil.example\r\n",
    )
    .expect("mismatched origin request");
    assert_eq!(status, 403, "mismatched Origin must be rejected");
    assert_eq!(
        json(&body).get("message").and_then(|m| m.as_str()),
        Some("cross-origin requests are not allowed"),
        "403 body must name cross-origin rejection: {body}"
    );

    // Passing the guard, unknown routes still 501 with supervisor JSON.
    let (status, body) =
        http_tcp_headers(server.addr, "GET", "/v1/nope", None, "Host: localhost\r\n")
            .expect("unknown route over tcp");
    assert_eq!(status, 501, "unknown tcp route must answer 501");
    assert_eq!(
        json(&body).get("message").and_then(|m| m.as_str()),
        Some("not implemented in rust supervisor"),
        "501 body must carry supervisor message: {body}"
    );

    // Wrong method to known path also 501 (method_not_allowed fallback),
    // and guard still runs first on evil host.
    let (status, _) = http_tcp_headers(
        server.addr,
        "POST",
        "/v1/health",
        None,
        "Host: evil.example\r\n",
    )
    .expect("wrong method evil host");
    assert_eq!(status, 403, "guard must run before 501 fallback");

    server.shutdown_and_wait();
}

#[test]
fn cross_origin_unix_ignores_host() {
    let mut server = Server::spawn();

    let (status, _) = http_on_headers(
        &server.sock,
        "GET",
        "/v1/health",
        None,
        "Host: evil.example\r\nSec-Fetch-Site: cross-site\r\nOrigin: http://evil.example\r\n",
    )
    .expect("unix evil host request");
    assert_eq!(status, 200, "unix listener must ignore Host/fetch headers");

    // Unknown routes over unix still 501.
    let (status, body) = http_on_headers(
        &server.sock,
        "GET",
        "/v1/nope",
        None,
        "Host: evil.example\r\n",
    )
    .expect("unix unknown route");
    assert_eq!(status, 501, "unix unknown route must answer 501");
    assert_eq!(
        json(&body).get("message").and_then(|m| m.as_str()),
        Some("not implemented in rust supervisor"),
        "401 body must carry supervisor message: {body}"
    );

    server.shutdown_and_wait();
}
