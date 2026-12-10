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
        Server::spawn_with_envs(&[])
    }

    /// Spawns a supervisor with the stub provider selected
    /// (`CRUSH_SUPERVISOR_STUB=1`) and the given script/delay env vars.
    fn spawn_stub(script_json: &str, delay_ms: u64) -> Server {
        let delay_s = delay_ms.to_string();
        Server::spawn_with_envs(&[
            ("CRUSH_SUPERVISOR_STUB", "1"),
            ("CRUSH_SUPERVISOR_STUB_SCRIPT", script_json),
            ("CRUSH_SUPERVISOR_STUB_DELAY_MS", delay_s.as_str()),
        ])
    }

    fn spawn_with_envs(envs: &[(&str, &str)]) -> Server {
        let n = COUNTER.fetch_add(1, Ordering::SeqCst);
        let base = std::env::temp_dir().join(format!("crush-sup-e2e-{}-{}", std::process::id(), n));
        let data_dir = base.with_extension("data");
        std::fs::create_dir_all(&data_dir).expect("create data dir");
        let sock = base.with_extension("sock");
        let _ = std::fs::remove_file(&sock);

        let mut cmd = Command::new(env!("CARGO_BIN_EXE_crush-supervisor"));
        cmd.env("CRUSH_SPAWNED_SERVER", "1")
            .env_remove("CRUSH_SUPERVISOR_STUB")
            .env_remove("CRUSH_SUPERVISOR_STUB_SCRIPT")
            .env_remove("CRUSH_SUPERVISOR_STUB_DELAY_MS")
            .env_remove("CRUSH_SKIP_DATADIR_LOCK");
        for (key, value) in envs {
            cmd.env(key, value);
        }
        let child = cmd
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
        // Drain any hosted workspaces first: plain `shutdown` routes
        // through the idle check (Go parity) and declines while
        // hosting. Deleting each workspace with its creating client's
        // id releases the hold and tears it down.
        if let Ok((200, body)) = http(self, "GET", "/v1/workspaces", None)
            && let Ok(list) = serde_json::from_str::<serde_json::Value>(&body)
            && let Some(arr) = list.as_array()
        {
            for ws in arr {
                if let Some(id) = ws["id"].as_str() {
                    for cid in [CLIENT_ID, CLIENT_ID_2] {
                        let _ = http(
                            self,
                            "DELETE",
                            &format!("/v1/workspaces/{id}?client_id={cid}"),
                            None,
                        );
                    }
                    // SSE detach is async: poll until the workspace
                    // disappears (released claim + drained stream).
                    let deadline = Instant::now() + Duration::from_secs(5);
                    loop {
                        match http(self, "GET", &format!("/v1/workspaces/{id}"), None) {
                            Ok((404, _)) => break,
                            _ if Instant::now() >= deadline => break,
                            _ => std::thread::sleep(Duration::from_millis(25)),
                        }
                    }
                }
            }
        }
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
        .env("CRUSH_SPAWNED_SERVER", "1")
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
    // Plain `shutdown` goes through the same idle check as Go (this
    // spawned server is idle, so it is accepted).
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

    for path in ["/v1/nope", "/"] {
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

const CLIENT_ID: &str = "550e8400-e29b-41d4-a716-446655440000";
const CLIENT_ID_2: &str = "550e8400-e29b-41d4-a716-446655440001";

fn create_workspace(server: &Server, path: &str, client_id: &str) -> (u16, serde_json::Value) {
    let body = format!(
        r#"{{"path":{path:?},"client_id":{client_id:?},"config":{{"options":{{"retry_max_attempts":1}}}},"agents":{{"coder":{{"id":"coder","model":"large"}}}}}}"#
    );
    let (status, resp) = http(server, "POST", "/v1/workspaces", Some(&body)).expect("create ws");
    (status, json(&resp))
}

#[test]
fn shutdown_if_idle_with_zero_workspaces_is_200() {
    let mut server = Server::spawn();
    let (status, _) = http(
        &server,
        "POST",
        "/v1/control",
        Some(r#"{"command":"shutdown_if_idle"}"#),
    )
    .expect("control shutdown_if_idle idle");
    assert_eq!(
        status, 200,
        "shutdown_if_idle with zero workspaces must be 200"
    );
    server.shutdown_and_wait();
}

#[test]
fn shutdown_if_idle_is_409_until_registry_drains() {
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();

    let (status, body) = http(
        &server,
        "POST",
        "/v1/control",
        Some(r#"{"command":"shutdown_if_idle"}"#),
    )
    .expect("control shutdown_if_idle hosting");
    assert_eq!(
        status, 409,
        "shutdown_if_idle must decline with 409 while hosting"
    );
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

    // Draining the only workspace makes it idle again.
    let del_path = format!("/v1/workspaces/{ws_id}?client_id={CLIENT_ID}");
    let (status, _) = http(&server, "DELETE", &del_path, None).expect("delete ws");
    assert_eq!(status, 200, "delete workspace must succeed");

    let (status, _) = http(
        &server,
        "POST",
        "/v1/control",
        Some(r#"{"command":"shutdown_if_idle"}"#),
    )
    .expect("control shutdown_if_idle drained");
    assert_eq!(status, 200, "shutdown_if_idle after drain must be 200");

    server.shutdown_and_wait();
}

#[test]
fn workspace_create_get_and_first_wins_duplicate() {
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();

    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();
    assert!(!ws_id.is_empty());
    assert_eq!(ws["agents"]["coder"]["id"], "coder", "agents echoed: {ws}");

    let get_path = format!("/v1/workspaces/{ws_id}");
    let (status, body) = http(&server, "GET", &get_path, None).expect("get ws");
    assert_eq!(status, 200);
    assert_eq!(json(&body)["id"], ws_id);

    let (status, body) = http(&server, "GET", "/v1/workspaces", None).expect("list ws");
    assert_eq!(status, 200);
    let list = json(&body);
    assert!(
        list.as_array().unwrap().iter().any(|w| w["id"] == ws_id),
        "list must contain ws: {body}"
    );

    // Duplicate create at the same path returns the same workspace.
    let (status, dup) = create_workspace(&server, &path, CLIENT_ID_2);
    assert_eq!(status, 200, "duplicate create: {dup}");
    assert_eq!(
        dup["id"], ws_id,
        "first-wins duplicate must return existing"
    );

    // Missing workspace is 404.
    let (status, _) = http(&server, "GET", "/v1/workspaces/nope", None).expect("get missing");
    assert_eq!(status, 404);

    // Empty path is refused.
    let (status, _) = http(
        &server,
        "POST",
        "/v1/workspaces",
        Some(&format!(r#"{{"client_id":"{CLIENT_ID}"}}"#)),
    )
    .expect("empty path create");
    assert_eq!(status, 400);

    server.shutdown_and_wait();
}

#[test]
fn two_workspaces_at_different_paths_do_not_share_sessions() {
    // CRITICAL 1 regression: each workspace DB lives under its own
    // <path>/.crush, not the supervisor server's data directory.
    let mut server = Server::spawn();
    let n = COUNTER.fetch_add(1, Ordering::SeqCst);
    let proj_a = std::env::temp_dir().join(format!("crush-sup-e2e-iso-{}-{n}-a", std::process::id()));
    let proj_b = std::env::temp_dir().join(format!("crush-sup-e2e-iso-{}-{n}-b", std::process::id()));
    std::fs::create_dir_all(&proj_a).expect("create proj a");
    std::fs::create_dir_all(&proj_b).expect("create proj b");

    let (status, ws_a) = create_workspace(&server, &proj_a.display().to_string(), CLIENT_ID);
    assert_eq!(status, 200, "create ws a: {ws_a}");
    let (status, ws_b) = create_workspace(&server, &proj_b.display().to_string(), CLIENT_ID);
    assert_eq!(status, 200, "create ws b: {ws_b}");
    let id_a = ws_a["id"].as_str().expect("ws a id").to_string();
    let id_b = ws_b["id"].as_str().expect("ws b id").to_string();
    assert_ne!(id_a, id_b, "different paths are different workspaces");
    let data_a = ws_a["data_dir"].as_str().unwrap_or_default().to_string();
    let data_b = ws_b["data_dir"].as_str().unwrap_or_default().to_string();
    assert!(
        data_a.ends_with(".crush") && data_a.contains("iso-"),
        "ws a data_dir resolves under its own path: {data_a}"
    );
    assert_ne!(data_a, data_b, "per-workspace data dirs differ");
    assert!(
        proj_a.join(".crush").join("crush.db").exists(),
        "ws a db file under proj a"
    );
    assert!(
        proj_b.join(".crush").join("crush.db").exists(),
        "ws b db file under proj b"
    );

    let sessions_a = format!("/v1/workspaces/{id_a}/sessions");
    let sessions_b = format!("/v1/workspaces/{id_b}/sessions");
    let (status, body) = http(&server, "POST", &sessions_a, Some(r#"{"title":"Alpha"}"#))
        .expect("create session in a");
    assert_eq!(status, 200, "create session in a: {body}");
    let sid_a = json(&body)["id"].as_str().expect("session a id").to_string();

    let (status, body) = http(&server, "GET", &sessions_b, None).expect("list sessions b");
    assert_eq!(status, 200);
    let list_b = json(&body);
    assert!(
        list_b.as_array().unwrap().is_empty(),
        "ws b must not see ws a sessions: {body}"
    );

    let (status, body) = http(&server, "GET", &sessions_a, None).expect("list sessions a");
    assert_eq!(status, 200);
    let list_a = json(&body);
    assert_eq!(list_a.as_array().unwrap().len(), 1, "one session in a: {body}");
    assert_eq!(list_a[0]["id"], sid_a);

    let (status, body) = http(&server, "POST", &sessions_b, Some(r#"{"title":"Beta"}"#))
        .expect("create session in b");
    assert_eq!(status, 200, "create session in b: {body}");
    let (status, body) = http(&server, "GET", &sessions_a, None).expect("list a again");
    assert_eq!(status, 200);
    assert_eq!(
        json(&body).as_array().unwrap().len(),
        1,
        "ws a still has only its own session: {body}"
    );

    server.shutdown_and_wait();
    let _ = std::fs::remove_dir_all(&proj_a);
    let _ = std::fs::remove_dir_all(&proj_b);
}

#[test]
fn workspace_create_fails_when_another_process_holds_the_data_dir_lock() {
    // CRITICAL 2 regression: a second process holding crush.lock
    // (here the test process, via db::open) makes workspace
    // creation fail clearly, naming the owner pid.
    let mut server = Server::spawn();
    let n = COUNTER.fetch_add(1, Ordering::SeqCst);
    let proj = std::env::temp_dir().join(format!("crush-sup-e2e-lock-{}-{n}", std::process::id()));
    std::fs::create_dir_all(&proj).expect("create proj");
    let locked_dir = proj.join(".crush");
    let holder = crush_supervisor::db::open(&locked_dir).expect("hold crush.lock");

    let (status, body) = create_workspace(&server, &proj.display().to_string(), CLIENT_ID);
    assert_ne!(status, 200, "locked create must fail: {body}");
    let message = body["message"].as_str().unwrap_or_default().to_string();
    assert!(
        message.contains("data directory already in use by another crush process"),
        "lock error must explain itself: {message}"
    );
    assert!(
        message.contains(&format!("owner pid={}", std::process::id())),
        "lock error must name the owner pid: {message}"
    );
    let (status, body) = http(&server, "GET", "/v1/workspaces", None).expect("list workspaces");
    assert_eq!(status, 200);
    assert!(
        json(&body).as_array().unwrap().is_empty(),
        "no workspace may be hosted after a locked create: {body}"
    );

    drop(holder);
    let (status, ws) = create_workspace(&server, &proj.display().to_string(), CLIENT_ID);
    assert_eq!(status, 200, "create succeeds once the lock is released: {ws}");

    server.shutdown_and_wait();
    let _ = std::fs::remove_dir_all(&proj);
}

#[test]
fn workspace_session_and_messages_round_trip() {
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();

    let sessions_path = format!("/v1/workspaces/{ws_id}/sessions");
    let (status, body) = http(
        &server,
        "POST",
        &sessions_path,
        Some(r#"{"title":"First"}"#),
    )
    .expect("create session");
    assert_eq!(status, 200, "create session: {status} {body}");
    let sess = json(&body);
    let sid = sess["id"].as_str().expect("session id").to_string();
    assert!(!sid.is_empty());

    let (status, body) = http(&server, "GET", &sessions_path, None).expect("list sessions");
    assert_eq!(status, 200);
    let list = json(&body);
    let found = list
        .as_array()
        .unwrap()
        .iter()
        .find(|s| s["id"] == sid)
        .expect("session in list");
    assert_eq!(found["is_busy"], false, "new session not busy: {body}");
    assert_eq!(found["attached_clients"], 0, "no attached clients: {body}");

    let msgs_path = format!("/v1/workspaces/{ws_id}/sessions/{sid}/messages");
    let (status, body) = http(
        &server,
        "POST",
        &msgs_path,
        Some(r#"{"role":"user","parts":[{"text":"hello"}],"model":"","provider":""}"#),
    )
    .expect("create message");
    assert_eq!(status, 200, "create message: {status} {body}");

    let (status, body) = http(&server, "GET", &msgs_path, None).expect("list messages");
    assert_eq!(status, 200);
    let msgs = json(&body);
    assert_eq!(msgs.as_array().unwrap().len(), 1, "one message: {body}");
    assert_eq!(msgs[0]["role"], "user");
    assert_eq!(
        msgs[0]["parts"][0]["data"]["text"], "hello",
        "message part: {body}"
    );

    // History lists tracked history files (Go proto.File), not
    // messages. Seed one files row directly in the shared DB.
    {
        // The workspace path is `server.data_dir`, so its DB
        // resolves to `<path>/.crush/crush.db` (Go parity).
        let conn = rusqlite::Connection::open(
            std::path::Path::new(&path)
                .join(".crush")
                .join("crush.db"),
        )
        .expect("open db to seed history file");
        conn.execute(
            "INSERT INTO files (id, session_id, path, content, version, created_at, updated_at)              VALUES ('file-1', ?1, 'src/main.go', 'package main', 0, 100, 100)",
            rusqlite::params![sid],
        )
        .expect("seed history file");
    }
    let hist_path = format!("/v1/workspaces/{ws_id}/sessions/{sid}/history");
    let (status, body) = http(&server, "GET", &hist_path, None).expect("history");
    assert_eq!(status, 200);
    let files = json(&body);
    let arr = files.as_array().expect("history is a file list");
    assert_eq!(arr.len(), 1, "one history file: {body}");
    assert_eq!(arr[0]["id"], "file-1");
    assert_eq!(arr[0]["session_id"], sid);
    assert_eq!(arr[0]["path"], "src/main.go");
    assert_eq!(arr[0]["content"], "package main");
    assert_eq!(arr[0]["version"], 0);
    assert!(
        arr[0].get("role").is_none(),
        "history entries are files, not messages: {body}"
    );

    // PUT updates the title; DELETE removes the session.
    let sess_path = format!("/v1/workspaces/{ws_id}/sessions/{sid}");
    let (status, body) =
        http(&server, "PUT", &sess_path, Some(r#"{"title":"Renamed"}"#)).expect("put session");
    assert_eq!(status, 200, "put session: {status} {body}");
    assert_eq!(json(&body)["title"], "Renamed");

    let (status, _) = http(&server, "DELETE", &sess_path, None).expect("delete session");
    assert_eq!(status, 200);
    let (status, _) = http(&server, "GET", &sess_path, None).expect("get deleted session");
    assert_eq!(status, 404);

    server.shutdown_and_wait();
}

#[test]
fn workspace_config_set_get_remove_and_model() {
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();

    let cfg_path = format!("/v1/workspaces/{ws_id}/config");
    let (status, body) = http(&server, "GET", &cfg_path, None).expect("get config");
    assert_eq!(status, 200);
    assert_eq!(
        json(&body)["options"]["retry_max_attempts"],
        1,
        "config echoed: {body}"
    );

    // Go wire shape: {"scope":0,"key":...,"value":...}; Go answers an
    // empty 200 (no body), not the config.
    let set_path = format!("/v1/workspaces/{ws_id}/config/set");
    let (status, body) = http(
        &server,
        "POST",
        &set_path,
        Some(r#"{"scope":0,"key":"options.retry_initial_delay","value":5}"#),
    )
    .expect("config set");
    assert_eq!(status, 200, "config set: {status} {body}");
    assert!(body.is_empty(), "config set answers an empty 200: {body:?}");

    let (status, body) = http(&server, "GET", &cfg_path, None).expect("get config after set");
    assert_eq!(status, 200);
    assert_eq!(
        json(&body)["options"]["retry_initial_delay"],
        5,
        "set reflected: {body}"
    );

    // {"scope":0,"model_type":"large","model":{"model","provider"}}
    // lands at models.large (+ recent_models.large).
    let model_path = format!("/v1/workspaces/{ws_id}/config/model");
    let (status, body) = http(
        &server,
        "POST",
        &model_path,
        Some(r#"{"scope":0,"model_type":"large","model":{"model":"m1","provider":"p1"}}"#),
    )
    .expect("config model");
    assert_eq!(status, 200, "config model: {status} {body}");
    assert!(
        body.is_empty(),
        "config model answers an empty 200: {body:?}"
    );

    let (status, body) = http(&server, "GET", &cfg_path, None).expect("get config after model");
    assert_eq!(status, 200);
    assert_eq!(
        json(&body)["models"]["large"]["model"],
        "m1",
        "model applied: {body}"
    );
    assert_eq!(json(&body)["models"]["large"]["provider"], "p1");
    assert_eq!(
        json(&body)["recent_models"]["large"][0]["model"],
        "m1",
        "recent models updated: {body}"
    );

    let remove_path = format!("/v1/workspaces/{ws_id}/config/remove");
    let (status, body) = http(
        &server,
        "POST",
        &remove_path,
        Some(r#"{"scope":1,"key":"options.retry_initial_delay"}"#),
    )
    .expect("config remove");
    assert_eq!(status, 200, "config remove: {status} {body}");
    assert!(
        body.is_empty(),
        "config remove answers an empty 200: {body:?}"
    );

    let (status, body) = http(&server, "GET", &cfg_path, None).expect("get config after remove");
    assert_eq!(status, 200);
    assert!(
        json(&body)["options"].get("retry_initial_delay").is_none(),
        "removed key gone: {body}"
    );

    // Host context round-trips.
    let hc_path = format!("/v1/workspaces/{ws_id}/host-context");
    let (status, _) = http(
        &server,
        "POST",
        &hc_path,
        Some(r#"{"active_file":"main.go","line":3}"#),
    )
    .expect("post host-context");
    assert_eq!(status, 200);
    let (status, body) = http(&server, "GET", &hc_path, None).expect("get host-context");
    assert_eq!(status, 200);
    assert_eq!(json(&body)["active_file"], "main.go");

    // Retiring the client refuses later creates and releases claims.
    let client_path = format!("/v1/clients/{CLIENT_ID}");
    let (status, _) = http(&server, "DELETE", &client_path, None).expect("delete client");
    assert_eq!(status, 200);
    let (status, _) =
        http(&server, "GET", &format!("/v1/workspaces/{ws_id}"), None).expect("ws after retire");
    assert_eq!(status, 404, "retiring sole client removes workspace");

    server.shutdown_and_wait();
}

#[test]
fn explicit_server_refuses_idle_shutdown_and_keeps_workspaces() {
    // Go: `crush server` (no CRUSH_SPAWNED_SERVER) disables idle
    // shutdown; both control spellings decline even when idle.
    let n = COUNTER.fetch_add(1, Ordering::SeqCst);
    let base = std::env::temp_dir().join(format!(
        "crush-sup-e2e-explicit-{}-{}",
        std::process::id(),
        n
    ));
    let data_dir = base.with_extension("data");
    std::fs::create_dir_all(&data_dir).expect("create data dir");
    let sock = base.with_extension("sock");
    let _ = std::fs::remove_file(&sock);
    let child = Command::new(env!("CARGO_BIN_EXE_crush-supervisor"))
        .arg("--host")
        .arg(format!("unix://{}", sock.display()))
        .arg("--data-dir")
        .arg(&data_dir)
        .arg("--explicit")
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .expect("spawn explicit supervisor");
    let mut server = Server {
        child,
        sock: sock.clone(),
        data_dir: data_dir.clone(),
    };
    server.wait_ready();

    for cmd in ["shutdown", "shutdown_if_idle"] {
        let body = format!(r#"{{"command":"{cmd}"}}"#);
        let (status, resp) = http(&server, "POST", "/v1/control", Some(&body)).expect("control");
        assert_eq!(status, 409, "explicit server must decline {cmd}: {resp}");
        assert_eq!(
            json(&resp).get("message").and_then(|m| m.as_str()),
            Some("server is hosting live workspaces")
        );
    }
    // Still serving, and a spawned-mode shutdown would have exited.
    let (status, _) = http(&server, "GET", "/v1/health", None).expect("health");
    assert_eq!(status, 200);

    // Auto-close disabled: deleting the sole client's claim keeps the
    // workspace hosted for headless work.
    let path = data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();
    // Auto-close disabled: retiring the client releases its claim
    // but the workspace stays hosted for headless work.
    let (status, _) =
        http(&server, "DELETE", &format!("/v1/clients/{CLIENT_ID}"), None).expect("retire client");
    assert_eq!(status, 200);
    let (status, _) =
        http(&server, "GET", &format!("/v1/workspaces/{ws_id}"), None).expect("get ws");
    assert_eq!(
        status, 200,
        "explicit server keeps workspace after client retire"
    );

    let _ = server.child.kill();
    let _ = server.child.wait();
    let _ = std::fs::remove_file(&sock);
    let _ = std::fs::remove_file(lock_path_for(&sock));
    let _ = std::fs::remove_dir_all(&data_dir);
}

#[test]
fn plain_shutdown_declines_while_hosting() {
    // Go routes `shutdown` through ShutdownIfIdle too: a plain
    // shutdown against a hosting (spawned) server answers 409.
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();

    let (status, body) = http(
        &server,
        "POST",
        "/v1/control",
        Some(r#"{"command":"shutdown"}"#),
    )
    .expect("plain shutdown while hosting");
    assert_eq!(
        status, 409,
        "plain shutdown must decline while hosting: {body}"
    );

    // Drain via claim release, then it accepts.
    let del_path = format!("/v1/workspaces/{ws_id}?client_id={CLIENT_ID}");
    let (status, _) = http(&server, "DELETE", &del_path, None).expect("delete ws");
    assert_eq!(status, 200);
    let (status, _) = http(
        &server,
        "POST",
        "/v1/control",
        Some(r#"{"command":"shutdown"}"#),
    )
    .expect("plain shutdown drained");
    assert_eq!(status, 200);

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
        .env("CRUSH_SPAWNED_SERVER", "1")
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
        .env("CRUSH_SPAWNED_SERVER", "1")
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
            .env("CRUSH_SPAWNED_SERVER", "1")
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

fn sse_connect(server: &Server, path: &str) -> (UnixStream, String) {
    let mut stream = UnixStream::connect(&server.sock).expect("sse connect");
    stream
        .set_read_timeout(Some(Duration::from_secs(5)))
        .expect("set read timeout");
    let req = format!(
        "GET {path} HTTP/1.1\r\nHost: localhost\r\nAccept: text/event-stream\r\nConnection: keep-alive\r\n\r\n"
    );
    stream.write_all(req.as_bytes()).expect("write sse request");
    let mut buf = vec![0u8; 4096];
    let n = stream.read(&mut buf).expect("read sse headers");
    let headers = String::from_utf8_lossy(&buf[..n]).to_string();
    assert!(
        headers.contains("200"),
        "sse connect must return 200 immediately: {headers:?}"
    );
    (stream, headers)
}

fn read_until(stream: &mut UnixStream, needle: &str, timeout: Duration) -> String {
    let deadline = Instant::now() + timeout;
    let mut acc = String::new();
    let mut chunk = [0u8; 4096];
    loop {
        if acc.contains(needle) {
            return acc;
        }
        assert!(
            Instant::now() < deadline,
            "timed out waiting for {needle:?}; got: {acc:?}"
        );
        match stream.read(&mut chunk) {
            Ok(0) => return acc,
            Ok(n) => acc.push_str(&String::from_utf8_lossy(&chunk[..n])),
            Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => {
                std::thread::sleep(Duration::from_millis(10));
            }
            Err(e) => panic!("read sse: {e}"),
        }
    }
}

#[allow(dead_code)]
fn drain_for(stream: &mut UnixStream, window: Duration) -> String {
    let deadline = Instant::now() + window;
    let mut acc = String::new();
    let mut chunk = [0u8; 4096];
    stream
        .set_read_timeout(Some(Duration::from_millis(100)))
        .expect("set drain timeout");
    while Instant::now() < deadline {
        match stream.read(&mut chunk) {
            Ok(0) => break,
            Ok(n) => acc.push_str(&String::from_utf8_lossy(&chunk[..n])),
            Err(_) => {}
        }
    }
    acc
}

#[test]
fn sse_config_changed_frame_arrives() {
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();

    let (mut sse, headers) = sse_connect(
        &server,
        &format!("/v1/workspaces/{ws_id}/events?client_id={CLIENT_ID}"),
    );
    assert!(
        headers.contains("text/event-stream"),
        "headers must carry text/event-stream: {headers:?}"
    );

    let set_path = format!("/v1/workspaces/{ws_id}/config/set");
    let (status, body) = http(
        &server,
        "POST",
        &set_path,
        Some(r#"{"scope":0,"key":"options.retry_initial_delay","value":5}"#),
    )
    .expect("config set");
    assert_eq!(status, 200, "config set: {status} {body}");

    let frame = read_until(&mut sse, "config_changed", Duration::from_secs(5));
    assert!(
        frame.contains("data: {\"type\":\"config_changed\""),
        "frame must be data: envelope: {frame:?}"
    );
    assert!(
        frame.contains(&format!("\"workspace_id\":\"{ws_id}\"")),
        "config_changed payload carries workspace_id: {frame:?}"
    );
    assert!(
        frame.contains("\n\n"),
        "frame ends with blank line: {frame:?}"
    );

    drop(sse);
    std::thread::sleep(Duration::from_millis(50));
    server.shutdown_and_wait();
}

#[test]
fn sse_headers_flush_on_connect_before_any_event() {
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();

    // No event is published: connect must still return 200 + headers.
    let (sse, headers) = sse_connect(
        &server,
        &format!("/v1/workspaces/{ws_id}/events?client_id={CLIENT_ID}"),
    );
    assert!(
        headers
            .to_lowercase()
            .contains("content-type: text/event-stream"),
        "content-type header: {headers:?}"
    );
    drop(sse);
    std::thread::sleep(Duration::from_millis(50));
    server.shutdown_and_wait();
}

#[test]
fn sse_events_without_client_id_is_400() {
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();

    let (status, body) = http(
        &server,
        "GET",
        &format!("/v1/workspaces/{ws_id}/events"),
        None,
    )
    .expect("events without client_id");
    assert_eq!(status, 400, "missing client_id must be 400: {body}");
    let (status, body) = http(
        &server,
        "GET",
        &format!("/v1/workspaces/{ws_id}/events?client_id=nope"),
        None,
    )
    .expect("events invalid client_id");
    assert_eq!(status, 400, "invalid client_id must be 400: {body}");

    server.shutdown_and_wait();
}

#[test]
fn sse_scoped_permission_request_via_router_filter() {
    // The binary has no publisher for permission_request yet (Task 8
    // wires agent events), so the scoped-delivery wire behaviour is
    // asserted in-process (sse_inprocess.rs) against the same
    // deliver_to_client predicate this handler applies. Here we
    // assert the handler-side precondition setup works over the
    // wire: attaching via SSE makes current-session reportable.
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();

    let (mut sse, _headers) = sse_connect(
        &server,
        &format!("/v1/workspaces/{ws_id}/events?client_id={CLIENT_ID}"),
    );
    // Now attached: reporting a current session succeeds (409 when
    // not attached would fire otherwise).
    let (status, body) = http(
        &server,
        "POST",
        &format!("/v1/workspaces/{ws_id}/current-session?client_id={CLIENT_ID}"),
        Some(r#"{"session_id":"S1"}"#),
    )
    .expect("report current session");
    assert_eq!(status, 200, "attached client reports session: {body}");

    // Clearing succeeds too (reported-empty).
    let (status, _) = http(
        &server,
        "POST",
        &format!("/v1/workspaces/{ws_id}/current-session?client_id={CLIENT_ID}"),
        Some(r#"{"session_id":""}"#),
    )
    .expect("clear current session");
    assert_eq!(status, 200, "attached client clears session");

    // And unscoped config_changed still arrives.
    let (status, _) = http(
        &server,
        "POST",
        &format!("/v1/workspaces/{ws_id}/config/set"),
        Some(r#"{"scope":0,"key":"options.x","value":1}"#),
    )
    .expect("config set");
    assert_eq!(status, 200);
    let frame = read_until(&mut sse, "config_changed", Duration::from_secs(5));
    assert!(
        frame.contains("data: {\"type\":\"config_changed\""),
        "{frame:?}"
    );

    drop(sse);
    std::thread::sleep(Duration::from_millis(50));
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

// --- Task 8: agent run dispatch/cancel/queue over the wire ----------------

/// Creates a session in `ws_id` and returns its id.
fn create_session(server: &Server, ws_id: &str) -> String {
    let path = format!("/v1/workspaces/{ws_id}/sessions");
    let (status, body) =
        http(server, "POST", &path, Some(r#"{"title":"AgentRun"}"#)).expect("create session");
    assert_eq!(status, 200, "create session: {status} {body}");
    json(&body)["id"].as_str().expect("session id").to_string()
}

/// Reads SSE frames until `pred` holds or the deadline passes, returning
/// every parsed envelope seen (`{"type":..,"payload":..}`).
fn read_frames_until(
    stream: &mut UnixStream,
    timeout: Duration,
    pred: impl Fn(&[serde_json::Value]) -> bool,
) -> Vec<serde_json::Value> {
    let deadline = Instant::now() + timeout;
    let mut frames: Vec<serde_json::Value> = Vec::new();
    let mut buf = String::new();
    let mut chunk = [0u8; 8192];
    stream
        .set_read_timeout(Some(Duration::from_millis(100)))
        .expect("set frame read timeout");
    while !pred(&frames) {
        assert!(
            Instant::now() < deadline,
            "timed out waiting for SSE frames; got: {frames:?} (raw tail: {buf:?})"
        );
        match stream.read(&mut chunk) {
            Ok(0) => break,
            Ok(n) => {
                buf.push_str(&String::from_utf8_lossy(&chunk[..n]));
                while let Some(idx) = buf.find("\n\n") {
                    let frame: String = buf.drain(..idx + 2).collect();
                    for line in frame.lines() {
                        if let Some(data) = line.strip_prefix("data: ")
                            && let Ok(v) = serde_json::from_str::<serde_json::Value>(data)
                        {
                            frames.push(v);
                        }
                    }
                }
            }
            Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => {}
            Err(e) => panic!("read sse frames: {e}"),
        }
    }
    frames
}

/// Reads SSE frames for a fixed window without requiring any
/// particular frame (deadline expiry is success, unlike
/// `read_frames_until`).
fn read_frames_for(stream: &mut UnixStream, window: Duration) -> Vec<serde_json::Value> {
    let deadline = Instant::now() + window;
    let mut frames: Vec<serde_json::Value> = Vec::new();
    let mut buf = String::new();
    let mut chunk = [0u8; 8192];
    stream
        .set_read_timeout(Some(Duration::from_millis(100)))
        .expect("set frame read timeout");
    while Instant::now() < deadline {
        match stream.read(&mut chunk) {
            Ok(0) => break,
            Ok(n) => {
                buf.push_str(&String::from_utf8_lossy(&chunk[..n]));
                while let Some(idx) = buf.find("\n\n") {
                    let frame: String = buf.drain(..idx + 2).collect();
                    for line in frame.lines() {
                        if let Some(data) = line.strip_prefix("data: ")
                            && let Ok(v) = serde_json::from_str::<serde_json::Value>(data)
                        {
                            frames.push(v);
                        }
                    }
                }
            }
            Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => {}
            Err(e) => panic!("read sse frames: {e}"),
        }
    }
    frames
}

/// Counts `run_complete` envelopes for `run_id` among `frames`.
fn run_complete_count(frames: &[serde_json::Value], run_id: &str) -> usize {
    frames
        .iter()
        .filter(|f| {
            f["type"] == "run_complete" && f["payload"]["payload"]["run_id"] == serde_json::json!(run_id)
        })
        .count()
}

/// Returns the payload of the first `run_complete` for `run_id`.
fn run_complete_payload<'a>(
    frames: &'a [serde_json::Value],
    run_id: &str,
) -> Option<&'a serde_json::Value> {
    frames
        .iter()
        .find(|f| {
            f["type"] == "run_complete" && f["payload"]["payload"]["run_id"] == serde_json::json!(run_id)
        })
        .map(|f| &f["payload"]["payload"])
}

/// Polls `GET path` until `pred` accepts the parsed JSON body.
fn poll_json_until(
    server: &Server,
    path: &str,
    timeout: Duration,
    pred: impl Fn(&serde_json::Value) -> bool,
) -> serde_json::Value {
    let deadline = Instant::now() + timeout;
    loop {
        let (status, body) =
            http(server, "GET", path, None).unwrap_or_else(|e| panic!("GET {path}: {e}"));
        if status == 200 {
            let v = json(&body);
            if pred(&v) {
                return v;
            }
        }
        assert!(
            Instant::now() < deadline,
            "timed out polling {path}; last status={status} body={body}"
        );
        std::thread::sleep(Duration::from_millis(25));
    }
}

/// Concatenated text parts of a proto message payload.
fn message_text(msg: &serde_json::Value) -> String {
    let mut out = String::new();
    if let Some(parts) = msg["parts"].as_array() {
        for part in parts {
            if let Some(t) = part["data"]["text"].as_str() {
                out.push_str(t);
            }
        }
    }
    out
}

/// Finish reason recorded on a proto message payload, if any.
fn message_finish_reason(msg: &serde_json::Value) -> Option<String> {
    msg["parts"]
        .as_array()?
        .iter()
        .find(|p| p["type"] == "finish")
        .and_then(|p| p["data"]["reason"].as_str())
        .map(str::to_string)
}

#[test]
fn agent_run_stub_script_streams_and_completes_exactly_once() {
    let mut server = Server::spawn_stub(r#"["Hel","lo",{"finish":"end_turn"}]"#, 0);
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();
    let sid = create_session(&server, &ws_id);

    let (mut sse, _headers) = sse_connect(
        &server,
        &format!("/v1/workspaces/{ws_id}/events?client_id={CLIENT_ID}"),
    );

    let agent_path = format!("/v1/workspaces/{ws_id}/agent");
    let body = format!(r#"{{"session_id":"{sid}","run_id":"run-1","prompt":"hello agent"}}"#);
    let (status, resp) = http(&server, "POST", &agent_path, Some(&body)).expect("post agent");
    assert_eq!(
        status, 202,
        "POST agent must dispatch fire-and-forget: {resp}"
    );

    let frames = read_frames_until(&mut sse, Duration::from_secs(5), |f| {
        run_complete_count(f, "run-1") == 1
    });
    // Exactly one terminal event, streamed message events before it.
    let message_frames: Vec<&serde_json::Value> =
        frames.iter().filter(|f| f["type"] == "message").collect();
    assert!(
        message_frames.len() >= 2,
        "user + assistant message events must stream: {frames:?}"
    );
    assert!(
        message_frames
            .iter()
            .any(|f| f["payload"]["payload"]["role"] == "assistant" && message_text(&f["payload"]["payload"]) == "Hello"),
        "final assistant message event carries Hello: {frames:?}"
    );
    let rc = run_complete_payload(&frames, "run-1").expect("run_complete payload");
    assert_eq!(rc["text"], "Hello", "run_complete text: {rc}");
    assert_eq!(rc["session_id"], sid);
    assert!(
        rc["message_id"].as_str().is_some_and(|s| !s.is_empty()),
        "run_complete message_id set: {rc}"
    );
    assert!(
        rc.get("cancelled").is_none() || rc["cancelled"] == false,
        "successful run is not cancelled: {rc}"
    );
    assert!(
        rc.get("error").is_none() || rc["error"] == "",
        "successful run has no error: {rc}"
    );

    // No second terminal event for the same run arrives.
    let extra = read_frames_for(&mut sse, Duration::from_millis(300));
    assert_eq!(
        run_complete_count(&extra, "run-1"),
        0,
        "exactly one run_complete per run: {extra:?}"
    );

    // GET messages shows the persisted user + assistant turn.
    let msgs_path = format!("/v1/workspaces/{ws_id}/sessions/{sid}/messages");
    let (status, body) = http(&server, "GET", &msgs_path, None).expect("list messages");
    assert_eq!(status, 200);
    let msgs = json(&body);
    let arr = msgs.as_array().expect("messages array");
    assert_eq!(arr.len(), 2, "user + assistant persisted: {body}");
    let user = arr.iter().find(|m| m["role"] == "user").expect("user msg");
    let assistant = arr
        .iter()
        .find(|m| m["role"] == "assistant")
        .expect("assistant msg");
    assert_eq!(message_text(user), "hello agent", "user text: {body}");
    assert_eq!(message_text(assistant), "Hello", "assistant text: {body}");
    assert_eq!(
        message_finish_reason(assistant).as_deref(),
        Some("end_turn"),
        "assistant finish recorded: {body}"
    );
    assert_eq!(
        assistant["id"], rc["message_id"],
        "message_id matches assistant row"
    );

    drop(sse);
    std::thread::sleep(Duration::from_millis(50));
    server.shutdown_and_wait();
}

#[test]
fn agent_cancel_mid_stream_publishes_cancelled_run_complete() {
    let mut server = Server::spawn_stub(r#"["slow",{"finish":"end_turn"}]"#, 5000);
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();
    let sid = create_session(&server, &ws_id);

    let (mut sse, _headers) = sse_connect(
        &server,
        &format!("/v1/workspaces/{ws_id}/events?client_id={CLIENT_ID}"),
    );

    let agent_path = format!("/v1/workspaces/{ws_id}/agent");
    let body = format!(r#"{{"session_id":"{sid}","run_id":"run-cancel","prompt":"long task"}}"#);
    let (status, resp) = http(&server, "POST", &agent_path, Some(&body)).expect("post agent");
    assert_eq!(status, 202, "dispatch accepted: {resp}");

    // Busy probes see the live run (agent info and session list).
    let info_path = format!("/v1/workspaces/{ws_id}/agent");
    poll_json_until(&server, &info_path, Duration::from_secs(2), |v| {
        v["is_busy"] == true
    });

    let cancelled_at = Instant::now();
    let cancel_path = format!("/v1/workspaces/{ws_id}/agent/sessions/{sid}/cancel");
    let (status, resp) = http(&server, "POST", &cancel_path, None).expect("post cancel");
    assert_eq!(status, 200, "cancel accepted: {resp}");

    let frames = read_frames_until(&mut sse, Duration::from_secs(2), |f| {
        run_complete_count(f, "run-cancel") == 1
    });
    let elapsed = cancelled_at.elapsed();
    assert!(
        elapsed < Duration::from_secs(2),
        "cancelled run_complete must land promptly, took {elapsed:?}"
    );
    let rc = run_complete_payload(&frames, "run-cancel").expect("cancelled run_complete");
    assert_eq!(rc["cancelled"], true, "cancelled terminal: {rc}");

    // Queue is empty and the assistant record carries finish{canceled}.
    let queued_path = format!("/v1/workspaces/{ws_id}/agent/sessions/{sid}/prompts/queued");
    let (status, body) = http(&server, "GET", &queued_path, None).expect("queued");
    assert_eq!(status, 200);
    assert_eq!(
        json(&body),
        serde_json::json!(0),
        "queue empty after cancel"
    );

    let msgs_path = format!("/v1/workspaces/{ws_id}/sessions/{sid}/messages");
    let (status, body) = http(&server, "GET", &msgs_path, None).expect("list messages");
    assert_eq!(status, 200);
    let msgs = json(&body);
    let assistant = msgs
        .as_array()
        .expect("messages array")
        .iter()
        .find(|m| m["role"] == "assistant")
        .expect("assistant msg recorded");
    assert_eq!(
        message_finish_reason(assistant).as_deref(),
        Some("canceled"),
        "assistant finish{{canceled}} on cancel: {body}"
    );

    poll_json_until(&server, &info_path, Duration::from_secs(2), |v| {
        v["is_busy"] == false
    });

    drop(sse);
    std::thread::sleep(Duration::from_millis(50));
    server.shutdown_and_wait();
}

#[test]
fn agent_queue_second_prompt_then_cancel_never_runs() {
    let mut server = Server::spawn_stub(r#"["first",{"finish":"end_turn"}]"#, 5000);
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();
    let sid = create_session(&server, &ws_id);

    let (mut sse, _headers) = sse_connect(
        &server,
        &format!("/v1/workspaces/{ws_id}/events?client_id={CLIENT_ID}"),
    );

    let agent_path = format!("/v1/workspaces/{ws_id}/agent");
    let body = format!(r#"{{"session_id":"{sid}","run_id":"run-first","prompt":"first prompt"}}"#);
    let (status, resp) = http(&server, "POST", &agent_path, Some(&body)).expect("post first");
    assert_eq!(status, 202, "first dispatch: {resp}");
    poll_json_until(&server, &agent_path, Duration::from_secs(2), |v| {
        v["is_busy"] == true
    });
    // Synchronize on the active turn itself (its assistant record
    // exists only after registration) so the second prompt queues
    // behind it deterministically rather than racing the accept.
    let msgs_path = format!("/v1/workspaces/{ws_id}/sessions/{sid}/messages");
    poll_json_until(&server, &msgs_path, Duration::from_secs(2), |v| {
        v.as_array()
            .is_some_and(|a| a.iter().any(|m| m["role"] == "assistant"))
    });

    // Session list busy probe reflects the live run.
    let sessions_path = format!("/v1/workspaces/{ws_id}/sessions");
    let (status, body) = http(&server, "GET", &sessions_path, None).expect("list sessions");
    assert_eq!(status, 200);
    let list = json(&body);
    let sess = list
        .as_array()
        .expect("sessions array")
        .iter()
        .find(|s| s["id"] == sid)
        .expect("session in list");
    assert_eq!(sess["is_busy"], true, "busy probe during run: {body}");

    let body =
        format!(r#"{{"session_id":"{sid}","run_id":"run-second","prompt":"second prompt"}}"#);
    let (status, resp) = http(&server, "POST", &agent_path, Some(&body)).expect("post second");
    assert_eq!(status, 202, "second dispatch accepted (queued): {resp}");

    let queued_path = format!("/v1/workspaces/{ws_id}/agent/sessions/{sid}/prompts/queued");
    let (status, body) = http(&server, "GET", &queued_path, None).expect("queued");
    assert_eq!(status, 200);
    assert_eq!(
        json(&body),
        serde_json::json!(1),
        "one queued prompt: {body}"
    );

    let list_path = format!("/v1/workspaces/{ws_id}/agent/sessions/{sid}/prompts/list");
    let (status, body) = http(&server, "GET", &list_path, None).expect("queued list");
    assert_eq!(status, 200);
    assert_eq!(
        json(&body),
        serde_json::json!(["second prompt"]),
        "queued list shows second prompt: {body}"
    );

    let cancel_path = format!("/v1/workspaces/{ws_id}/agent/sessions/{sid}/cancel");
    let (status, resp) = http(&server, "POST", &cancel_path, None).expect("post cancel");
    assert_eq!(status, 200, "cancel accepted: {resp}");

    // Both runs terminate cancelled: the active one and the settled
    // queued one (its RunID waiter must not hang).
    let frames = read_frames_until(&mut sse, Duration::from_secs(3), |f| {
        run_complete_count(f, "run-first") == 1 && run_complete_count(f, "run-second") == 1
    });
    for run_id in ["run-first", "run-second"] {
        let rc = run_complete_payload(&frames, run_id)
            .unwrap_or_else(|| panic!("{run_id} run_complete in {frames:?}"));
        assert_eq!(rc["cancelled"], true, "{run_id} cancelled: {rc}");
    }

    let (status, body) = http(&server, "GET", &queued_path, None).expect("queued after cancel");
    assert_eq!(status, 200);
    assert_eq!(json(&body), serde_json::json!(0), "queue cleared by cancel");
    let (status, body) = http(&server, "GET", &list_path, None).expect("list after cancel");
    assert_eq!(status, 200);
    assert_eq!(
        json(&body),
        serde_json::json!([]),
        "list empty after cancel: {body}"
    );

    // The second prompt never ran: no user message was persisted for it.
    let msgs_path = format!("/v1/workspaces/{ws_id}/sessions/{sid}/messages");
    let (status, body) = http(&server, "GET", &msgs_path, None).expect("list messages");
    assert_eq!(status, 200);
    let msgs = json(&body);
    assert!(
        !msgs
            .as_array()
            .expect("messages array")
            .iter()
            .any(|m| m["role"] == "user" && message_text(m) == "second prompt"),
        "second prompt must never run: {body}"
    );

    drop(sse);
    std::thread::sleep(Duration::from_millis(50));
    server.shutdown_and_wait();
}

#[test]
fn agent_provider_not_configured_publishes_errored_run_complete() {
    // No CRUSH_SUPERVISOR_STUB: the provider is not configured and the
    // run must terminate with an agent error, never hang.
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();
    let sid = create_session(&server, &ws_id);

    let (mut sse, _headers) = sse_connect(
        &server,
        &format!("/v1/workspaces/{ws_id}/events?client_id={CLIENT_ID}"),
    );

    let agent_path = format!("/v1/workspaces/{ws_id}/agent");
    let body = format!(r#"{{"session_id":"{sid}","run_id":"run-noconf","prompt":"hello"}}"#);
    let (status, resp) = http(&server, "POST", &agent_path, Some(&body)).expect("post agent");
    assert_eq!(status, 202, "dispatch accepted: {resp}");

    let frames = read_frames_until(&mut sse, Duration::from_secs(2), |f| {
        run_complete_count(f, "run-noconf") == 1
    });
    let rc = run_complete_payload(&frames, "run-noconf").expect("errored run_complete");
    let err = rc["error"].as_str().expect("error string set");
    assert!(
        err.contains("provider not configured"),
        "provider-not-configured agent error: {rc}"
    );
    assert!(
        rc.get("cancelled").is_none() || rc["cancelled"] == false,
        "pre-start failure is an error, not a cancel: {rc}"
    );

    // The user message was persisted before the first provider call and
    // the assistant record carries finish{error}.
    let msgs_path = format!("/v1/workspaces/{ws_id}/sessions/{sid}/messages");
    let (status, body) = http(&server, "GET", &msgs_path, None).expect("list messages");
    assert_eq!(status, 200);
    let msgs = json(&body);
    let arr = msgs.as_array().expect("messages array");
    assert!(
        arr.iter().any(|m| m["role"] == "user"),
        "user persisted before provider call: {body}"
    );
    let assistant = arr
        .iter()
        .find(|m| m["role"] == "assistant")
        .expect("assistant msg recorded");
    assert_eq!(
        message_finish_reason(assistant).as_deref(),
        Some("error"),
        "assistant finish{{error}}: {body}"
    );

    drop(sse);
    std::thread::sleep(Duration::from_millis(50));
    server.shutdown_and_wait();
}

#[test]
fn session_auto_approve_200_and_unknown_workspace_404() {
    // Mirrors Go's TestE2E_AutoApproveSession contract (the endpoint
    // `crush run` uses to grant its own session's permissions):
    // 200 empty on a live workspace, 404 on an unknown one.
    let mut server = Server::spawn();
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();
    let sid = create_session(&server, &ws_id);

    let approve_path = format!("/v1/workspaces/{ws_id}/sessions/{sid}/auto-approve");
    let (status, body) = http(&server, "POST", &approve_path, None).expect("auto-approve");
    assert_eq!(status, 200, "auto-approve must answer 200: {body}");
    assert!(body.is_empty(), "auto-approve answers an empty 200: {body:?}");

    let missing_path = format!("/v1/workspaces/nope/sessions/{sid}/auto-approve");
    let (status, _) = http(&server, "POST", &missing_path, None).expect("auto-approve missing ws");
    assert_eq!(status, 404, "unknown workspace must answer 404");

    server.shutdown_and_wait();
}

#[test]
fn agent_endpoints_validation_info_init_main_background() {
    let mut server = Server::spawn_stub(r#"["ok",{"finish":"end_turn"}]"#, 0);
    let path = server.data_dir.display().to_string();
    let (status, ws) = create_workspace(&server, &path, CLIENT_ID);
    assert_eq!(status, 200, "create workspace: {ws}");
    let ws_id = ws["id"].as_str().expect("ws id").to_string();
    let sid = create_session(&server, &ws_id);
    let agent_path = format!("/v1/workspaces/{ws_id}/agent");

    // ValidateCall parity: empty prompt / empty session are 400.
    let body = format!(r#"{{"session_id":"{sid}","prompt":"  "}}"#);
    let (status, resp) = http(&server, "POST", &agent_path, Some(&body)).expect("empty prompt");
    assert_eq!(status, 400, "empty prompt must be 400: {resp}");
    let (status, resp) = http(
        &server,
        "POST",
        &agent_path,
        Some(r#"{"session_id":"","prompt":"hi"}"#),
    )
    .expect("empty session");
    assert_eq!(status, 400, "empty session must be 400: {resp}");

    // Unknown workspace is 404.
    let (status, _) = http(
        &server,
        "POST",
        "/v1/workspaces/nope/agent",
        Some(&format!(r#"{{"session_id":"{sid}","prompt":"hi"}}"#)),
    )
    .expect("unknown workspace");
    assert_eq!(status, 404, "unknown workspace must be 404");

    // Init (body optional) makes the agent ready.
    let init_path = format!("/v1/workspaces/{ws_id}/agent/init");
    let (status, resp) =
        http(&server, "POST", &init_path, Some(r#"{"interactive":true}"#)).expect("agent init");
    assert_eq!(status, 200, "init accepted: {resp}");
    let (status, _) = http(&server, "POST", &init_path, None).expect("agent init empty body");
    assert_eq!(status, 200, "init with empty body accepted");

    let (status, body) = http(&server, "GET", &agent_path, None).expect("agent info");
    assert_eq!(status, 200);
    let info = json(&body);
    assert_eq!(info["is_ready"], true, "ready after init: {body}");
    assert_eq!(info["is_busy"], false, "idle after init: {body}");
    assert_eq!(info["main_agent"], "coder", "default main agent: {body}");

    // Main-agent switch is reflected in agent info.
    let main_path = format!("/v1/workspaces/{ws_id}/agent/main");
    let (status, resp) =
        http(&server, "POST", &main_path, Some(r#"{"agent_id":"plan"}"#)).expect("set main");
    assert_eq!(status, 200, "set main plan: {resp}");
    let (status, body) = http(&server, "GET", &agent_path, None).expect("agent info after main");
    assert_eq!(status, 200);
    assert_eq!(json(&body)["main_agent"], "plan", "main agent switched");

    // Background: honest 200-false until shell jobs exist (P3).
    let bg_path = format!("/v1/workspaces/{ws_id}/agent/sessions/{sid}/background");
    let (status, body) = http(
        &server,
        "POST",
        &bg_path,
        Some(r#"{"tool_call_id":"call-1"}"#),
    )
    .expect("background");
    assert_eq!(status, 200, "background answers 200-false: {body}");
    assert_eq!(
        json(&body),
        serde_json::json!({"moved": false}),
        "background body is the honest bool: {body}"
    );
    let (status, _) =
        http(&server, "POST", &bg_path, Some(r#"{"tool_call_id":""}"#)).expect("background empty");
    assert_eq!(status, 400, "empty tool_call_id must be 400");

    // Notes are accepted and start no run.
    let notes_path = format!("/v1/workspaces/{ws_id}/agent/sessions/{sid}/notes");
    let (status, resp) = http(
        &server,
        "POST",
        &notes_path,
        Some(r#"{"text":"remember milk"}"#),
    )
    .expect("notes");
    assert_eq!(status, 200, "note accepted: {resp}");
    let queued_path = format!("/v1/workspaces/{ws_id}/agent/sessions/{sid}/prompts/queued");
    let (status, body) = http(&server, "GET", &queued_path, None).expect("queued");
    assert_eq!(status, 200);
    assert_eq!(json(&body), serde_json::json!(0), "notes start no run");

    server.shutdown_and_wait();
}
