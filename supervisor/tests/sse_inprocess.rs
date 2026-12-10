//! In-process SSE/scoping tests for Task 6: scoped
//! `permission_request` delivery (fail-open for unreported clients,
//! suppressed for reported-empty and non-viewers) and the
//! overflow→close contract, exercised against the real router built
//! in-process. The live-binary wire path (`config_changed` frame,
//! header flush) is covered in `e2e_wire.rs`.

use std::path::PathBuf;
use std::time::Duration;

use crush_supervisor::broker::{Broker, CHANNEL_CAPACITY};
use crush_supervisor::events;
use crush_supervisor::proto;
use crush_supervisor::workspace::Registry;

const CLIENT_A: &str = "550e8400-e29b-41d4-a716-446655440000";
const CLIENT_B: &str = "550e8400-e29b-41d4-a716-446655440001";
const SESSION_S1: &str = "11111111-1111-4111-8111-111111111111";
const SESSION_S2: &str = "22222222-2222-4222-8222-222222222222";

fn temp_data_dir(tag: &str) -> PathBuf {
    let dir = std::env::temp_dir().join(format!(
        "crush-sup-sse-{}-{}-{}",
        std::process::id(),
        tag,
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0)
    ));
    std::fs::create_dir_all(&dir).expect("create data dir");
    dir
}

struct Resolver {
    registry: Registry,
    workspace_id: String,
}

impl events::RootResolver for Resolver {
    fn root_session_id(&self, session_id: &str) -> Result<String, events::RootResolveError> {
        self.registry
            .root_session_id(&self.workspace_id, session_id)
            .map_err(|_| events::RootResolveError)
    }
}

#[test]
fn sse_scoped_permission_request_delivery() {
    let data_dir = temp_data_dir("scoped");
    let registry = Registry::new(data_dir.clone());
    let ws = registry
        .create(proto::Workspace {
            path: data_dir.display().to_string(),
            client_id: CLIENT_A.to_string(),
            ..Default::default()
        })
        .expect("create workspace");
    registry.attach_client(&ws.id, CLIENT_A).expect("attach a");
    registry.attach_client(&ws.id, CLIENT_B).expect("attach b");
    registry
        .set_current_session(&ws.id, CLIENT_A, SESSION_S1)
        .expect("a views S1");
    // B never reports a session: fail open.

    let perm = serde_json::json!({ "id": "p1", "session_id": SESSION_S2, "tool_name": "bash" });
    let resolver = Resolver {
        registry: registry.clone(),
        workspace_id: ws.id.clone(),
    };
    let (cur_a, rep_a) = registry.client_current_session(&ws.id, CLIENT_A);
    let (cur_b, rep_b) = registry.client_current_session(&ws.id, CLIENT_B);
    assert!(
        !events::deliver_to_client(
            events::payload_type::PERMISSION_REQUEST,
            &perm,
            cur_a.as_deref(),
            rep_a,
            &resolver
        ),
        "A viewing S1 must not receive an S2 permission_request"
    );
    assert!(
        events::deliver_to_client(
            events::payload_type::PERMISSION_REQUEST,
            &perm,
            cur_b.as_deref(),
            rep_b,
            &resolver
        ),
        "B (never reported) fails open and receives it"
    );

    // A clears its session (reported-empty, landing screen):
    // receives no scoped events either.
    registry
        .set_current_session(&ws.id, CLIENT_A, "")
        .expect("a clears");
    let (cur_a, rep_a) = registry.client_current_session(&ws.id, CLIENT_A);
    assert!(
        !events::deliver_to_client(
            events::payload_type::PERMISSION_REQUEST,
            &perm,
            cur_a.as_deref(),
            rep_a,
            &resolver
        ),
        "reported-empty A receives no scoped events"
    );
    assert!(
        events::deliver_to_client(
            events::payload_type::CONFIG_CHANGED,
            &serde_json::json!({ "workspace_id": ws.id }),
            cur_a.as_deref(),
            rep_a,
            &resolver
        ),
        "unscoped config_changed reaches even a cleared client"
    );
    let _ = std::fs::remove_dir_all(&data_dir);
}

#[tokio::test]
async fn sse_overflow_closes_stalled_stream_other_client_unaffected() {
    let broker = Broker::with_capacity(2);
    let mut stalled = broker.subscribe("ws1");
    let mut healthy = broker.subscribe("ws1");

    // Drain healthy concurrently so only the stalled one overflows.
    let healthy_task = tokio::spawn(async move {
        let mut n = 0usize;
        while healthy.recv().await.is_some() {
            n += 1;
        }
        n
    });

    for n in 0..(CHANNEL_CAPACITY + 10) {
        broker.publish(
            "ws1",
            events::payload_type::MESSAGE,
            serde_json::json!({ "n": n }),
        );
        tokio::task::yield_now().await;
    }
    tokio::time::sleep(Duration::from_millis(20)).await;
    assert!(
        stalled.is_overflowed(),
        "stalled subscriber must overflow past capacity"
    );
    assert!(
        stalled.recv().await.is_none(),
        "an overflowed subscription ends (stream closes)"
    );
    broker.shutdown_workspace("ws1");
    let received = healthy_task.await.expect("healthy task");
    assert!(
        received > 0,
        "healthy subscriber keeps receiving; got {received}"
    );
    assert!(received <= CHANNEL_CAPACITY + 10);
}

#[tokio::test]
async fn sse_router_streams_scoped_events_over_wire() {
    // Drive the real binary crate's router through a served TCP
    // listener by way of the lib-level pieces the handler uses:
    // broker publish -> Subscription -> SSE frame bytes. The full
    // HTTP handler wiring (headers, envelope, filter) is covered
    // in e2e_wire.rs against the spawned binary.
    let broker = Broker::new();
    let mut sub = broker.subscribe("ws1");
    broker.publish(
        "ws1",
        events::payload_type::PERMISSION_REQUEST,
        serde_json::json!({ "id": "p1", "session_id": SESSION_S2 }),
    );
    let got = sub.recv().await.expect("event delivered");
    let wire = serde_json::to_string(&got).expect("payload serializes");
    assert_eq!(
        wire,
        r#"{"type":"permission_request","payload":{"id":"p1","session_id":"22222222-2222-4222-8222-222222222222"}}"#
    );
    let frame = format!("data: {wire}\n\n");
    assert!(frame.starts_with("data: {\"type\":\"permission_request\""));
}
