//! End-to-end wire tests for the supervisor skeleton: spawn the real
//! binary on a temporary unix socket and drive it with raw HTTP/1.1.
//!
//! Covers the Task 1 contract: `GET /v1/health` answers 200 while
//! serving and 503 once shutdown is committed, `GET /v1/version`
//! carries the Go `VersionInfo` keys, control commands follow the
//! Go handler's status codes, and every unimplemented route answers
//! the supervisor 501 JSON.

use std::io::{Read, Write};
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
        let _ = std::fs::remove_dir_all(&self.data_dir);
    }
}

/// One raw HTTP/1.1 request over a fresh unix connection. Returns the
/// status code and the response body.
fn http(
    server: &Server,
    method: &str,
    path: &str,
    body: Option<&str>,
) -> Result<(u16, String), String> {
    let mut stream = UnixStream::connect(&server.sock)
        .map_err(|e| format!("connect {}: {e}", server.sock.display()))?;
    let body = body.unwrap_or("");
    let req = format!(
        "{method} {path} HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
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
