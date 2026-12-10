//! Per-workspace event broker with per-client bounded channels.
//!
//! Mirrors Go's pubsub broker semantics for remote SSE clients
//! (`SubscribeWithOverflow`): each subscriber gets its own bounded
//! channel; a publish that finds a full channel drops the event for
//! that subscriber and trips its overflow signal, and the SSE handler
//! then closes that stream rather than leaving a silent gap.
//!
//! A `tokio::sync::broadcast` channel is deliberately not used: it
//! drops silently for lagging receivers with no way to distinguish
//! "no events" from "events were lost", which violates the overflow
//! contract of `internal/server/proto.go`.

use std::collections::HashMap;
use std::sync::{Arc, Mutex};

use serde_json::Value;
use tokio::sync::mpsc;

use crate::events;

/// Per-subscriber queue capacity, parity with Go's pubsub
/// `bufferSize = 4096` (`internal/pubsub/broker.go`).
pub const CHANNEL_CAPACITY: usize = 4096;

/// Bounded-blocking timeout for `publish_must_deliver` before the
/// event is dropped for that subscriber and overflow is tripped.
/// Mirrors Go's `defaultMustDeliverTimeout` (50ms).
pub const MUST_DELIVER_TIMEOUT: std::time::Duration = std::time::Duration::from_millis(50);

type Inner = Arc<Mutex<HashMap<String, Vec<SubscriberInner>>>>;

/// Internal subscriber record. Carries the overflow oneshot handle
/// alongside the channel sender; the handle lives here so a drop
/// under back-pressure can signal the owning stream.
#[derive(Clone)]
struct SubscriberInner {
    /// Bounded channel to this subscriber's stream.
    sender: mpsc::Sender<events::Payload>,
    client_key: usize,
    /// Fires (by sending) the first time an event is dropped for
    /// this subscriber. `None` on the subscription's own retained
    /// handle; the broker list owns the live handle.
    overflow_tx: Option<Arc<Mutex<Option<tokio::sync::oneshot::Sender<()>>>>>,
}

/// One client's event subscription: a receiver plus an overflow
/// receiver that resolves the first time an event is dropped for
/// this subscriber because its channel was full.
pub struct Subscription {
    receiver: mpsc::Receiver<events::Payload>,
    overflow_rx: Option<tokio::sync::oneshot::Receiver<()>>,
    overflowed_latched: bool,
    inner: Inner,
    workspace_id: String,
    /// Kept in the inner subscriber list under this id.
    client_key: usize,
}

impl Subscription {
    /// Polls for the next event without blocking. Split out of
    /// `recv` so the SSE stream can apply its per-client delivery
    /// filter between polls. Overflow is checked via the latched
    /// flag (see `is_overflowed`) so the oneshot future is never
    /// polled after completion.
    pub fn poll_recv(
        &mut self,
        cx: &mut std::task::Context<'_>,
    ) -> std::task::Poll<Option<events::Payload>> {
        if self.is_overflowed() {
            return std::task::Poll::Ready(None);
        }
        self.receiver.poll_recv(cx)
    }

    /// Waits for the next event, or returns `None` when the broker
    /// has closed this subscription (overflow or shutdown).
    pub async fn recv(&mut self) -> Option<events::Payload> {
        if self.is_overflowed() {
            return None;
        }
        self.receiver.recv().await
    }

    /// Whether an event has been dropped for this subscriber.
    /// Peek-only (does not consume the signal): repeated calls and
    /// a subsequent `recv`/`poll_recv` still observe the overflow.
    pub fn is_overflowed(&mut self) -> bool {
        // `tokio::sync::oneshot::Receiver` has no peek; poll it with
        // a noop waker via a boxed future is not possible without
        // consuming. Instead track via `try_recv` once and latch.
        if self.overflowed_latched {
            return true;
        }
        match &mut self.overflow_rx {
            Some(rx) => match rx.try_recv() {
                Ok(()) => {
                    self.overflowed_latched = true;
                    true
                }
                Err(tokio::sync::oneshot::error::TryRecvError::Closed) => {
                    self.overflowed_latched = true;
                    true
                }
                Err(tokio::sync::oneshot::error::TryRecvError::Empty) => {
                    // Re-arm lazily: oneshot receivers remain pollable
                    // after a failed try_recv.
                    false
                }
            },
            None => self.overflowed_latched,
        }
    }
}

impl Drop for Subscription {
    fn drop(&mut self) {
        if let Ok(mut subs) = self.inner.lock()
            && let Some(list) = subs.get_mut(&self.workspace_id)
        {
            list.retain(|s| s.client_key != self.client_key);
            if list.is_empty() {
                subs.remove(&self.workspace_id);
            }
        }
    }
}

/// Thread-safe broker shared by the HTTP server: maps workspace id to
/// its live SSE subscriptions.
#[derive(Clone)]
pub struct Broker {
    inner: Inner,
    capacity: usize,
}

impl Default for Broker {
    fn default() -> Self {
        Self::new()
    }
}

impl std::fmt::Debug for Broker {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Broker").finish_non_exhaustive()
    }
}

impl Broker {
    pub fn new() -> Self {
        Broker {
            inner: Arc::new(Mutex::new(HashMap::new())),
            capacity: CHANNEL_CAPACITY,
        }
    }

    /// Broker with a smaller per-subscriber capacity (tests).
    pub fn with_capacity(capacity: usize) -> Self {
        Broker {
            inner: Arc::new(Mutex::new(HashMap::new())),
            capacity,
        }
    }

    /// Subscribes a new client to workspace `workspace_id`'s events.
    /// Returns the subscription receiver and an overflow receiver
    /// that resolves the first time an event is dropped for this
    /// subscriber (or when the subscription is dropped).
    pub fn subscribe(&self, workspace_id: &str) -> Subscription {
        let (sender, receiver) = mpsc::channel(self.capacity);
        let (overflow_tx, overflow_rx) = tokio::sync::oneshot::channel::<()>();
        let overflow_tx = Arc::new(Mutex::new(Some(overflow_tx)));
        let client_key = {
            let mut subs = self.inner.lock().expect("broker mutex poisoned");
            let list = subs.entry(workspace_id.to_string()).or_default();
            let key = list.iter().map(|s| s.client_key).max().unwrap_or(0) + 1;
            list.push(SubscriberInner {
                sender,
                client_key: key,
                overflow_tx: Some(overflow_tx.clone()),
            });
            key
        };
        Subscription {
            receiver,
            overflow_rx: Some(overflow_rx),
            overflowed_latched: false,
            inner: self.inner.clone(),
            workspace_id: workspace_id.to_string(),
            client_key,
        }
    }

    /// Number of live subscriptions for a workspace.
    pub fn subscriber_count(&self, workspace_id: &str) -> usize {
        let subs = self.inner.lock().expect("broker mutex poisoned");
        subs.get(workspace_id).map_or(0, Vec::len)
    }

    /// Best-effort publish: delivers to every subscriber of the
    /// workspace, dropping (and tripping overflow for) any whose
    /// channel is full. Mirrors Go `Broker.Publish`.
    pub fn publish(
        &self,
        workspace_id: &str,
        payload_type: &str,
        inner_type: &str,
        value: Value,
    ) {
        let payload = events::wrap(payload_type, inner_type, value);
        let mut subs = self.inner.lock().expect("broker mutex poisoned");
        let Some(list) = subs.get_mut(workspace_id) else {
            return;
        };
        prune_dead(list);
        for sub in list.iter_mut() {
            match sub.sender.try_send(payload.clone()) {
                Ok(()) => {}
                Err(mpsc::error::TrySendError::Full(_)) => {
                    sub.trip_overflow();
                }
                Err(mpsc::error::TrySendError::Closed(_)) => {
                    sub.trip_overflow();
                }
            }
        }
    }

    /// Bounded-blocking publish for terminal events: tries a
    /// non-blocking send first, then waits up to
    /// [`MUST_DELIVER_TIMEOUT`] for room before dropping for that
    /// subscriber and tripping overflow. Mirrors Go
    /// `Broker.PublishMustDeliver`.
    pub async fn publish_must_deliver(
        &self,
        workspace_id: &str,
        payload_type: &str,
        inner_type: &str,
        value: Value,
    ) {
        let payload = events::wrap(payload_type, inner_type, value);
        let targets: Vec<SubscriberInner> = {
            let subs = self.inner.lock().expect("broker mutex poisoned");
            subs.get(workspace_id).cloned().unwrap_or_default()
        };
        for target in targets {
            match target.sender.try_send(payload.clone()) {
                Ok(()) => {}
                Err(mpsc::error::TrySendError::Full(_)) => {
                    match tokio::time::timeout(
                        MUST_DELIVER_TIMEOUT,
                        target.sender.send(payload.clone()),
                    )
                    .await
                    {
                        Ok(Ok(())) => {}
                        Ok(Err(_)) => {
                            trip_overflow_slot(&target.overflow_tx);
                        }
                        Err(_) => {
                            // Timeout: the event was dropped for this
                            // subscriber. Trip overflow (never drop
                            // silently), mirroring Go's
                            // PublishMustDeliver timeout arm.
                            trip_overflow_slot(&target.overflow_tx);
                        }
                    }
                }
                Err(mpsc::error::TrySendError::Closed(_)) => {
                    trip_overflow_slot(&target.overflow_tx);
                }
            }
        }
    }

    /// Closes every subscription of a workspace (shutdown).
    pub fn shutdown_workspace(&self, workspace_id: &str) {
        if let Ok(mut subs) = self.inner.lock() {
            subs.remove(workspace_id);
        }
    }
}

fn prune_dead(list: &mut Vec<SubscriberInner>) {
    list.retain(|s| !s.sender.is_closed());
}

fn trip_overflow_slot(slot: &Option<Arc<Mutex<Option<tokio::sync::oneshot::Sender<()>>>>>) {
    if let Some(slot) = slot
        && let Ok(mut guard) = slot.lock()
        && let Some(tx) = guard.take()
    {
        let _ = tx.send(());
    }
}

impl SubscriberInner {
    fn trip_overflow(&mut self) {
        trip_overflow_slot(&self.overflow_tx);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn publish_reaches_subscribers() {
        let broker = Broker::new();
        let mut sub = broker.subscribe("ws1");
        broker.publish(
            "ws1",
            events::payload_type::CONFIG_CHANGED,
            events::event_type::UPDATED,
            serde_json::json!({ "workspace_id": "ws1" }),
        );
        let got = sub.recv().await.expect("event delivered");
        assert_eq!(got.payload_type, "config_changed");
        assert_eq!(got.payload["payload"]["workspace_id"], "ws1");
    }

    #[tokio::test]
    async fn full_channel_trips_overflow_instead_of_dropping_silently() {
        let broker = Broker::with_capacity(1);
        let mut sub = broker.subscribe("ws1");
        broker.publish("ws1", "message", events::event_type::CREATED, serde_json::json!({ "n": 1 }));
        broker.publish("ws1", "message", events::event_type::CREATED, serde_json::json!({ "n": 2 }));
        assert!(
            sub.is_overflowed(),
            "second publish overflows a full channel"
        );
        // Overflow ends the subscription (Go closes the stream);
        // the queued first event is not replayed after the gap.
        assert!(sub.recv().await.is_none(), "overflowed subscription ends");
    }

    #[tokio::test]
    async fn publish_must_deliver_timeout_trips_overflow() {
        let broker = Broker::with_capacity(1);
        let mut sub = broker.subscribe("ws1");
        broker.publish("ws1", "message", events::event_type::CREATED, serde_json::json!({ "n": 1 }));
        // Channel stays full (never drained): the bounded wait
        // elapses, the event is dropped for this subscriber, and
        // overflow must trip instead of a silent drop.
        broker
            .publish_must_deliver("ws1", "message", events::event_type::UPDATED, serde_json::json!({ "n": 2 }))
            .await;
        assert!(
            sub.is_overflowed(),
            "must-deliver timeout must trip overflow"
        );
        assert!(
            sub.recv().await.is_none(),
            "overflowed subscription ends after must-deliver timeout"
        );
    }

    #[tokio::test]
    async fn publish_must_deliver_waits_for_room() {
        let broker = Broker::with_capacity(1);
        let mut sub = broker.subscribe("ws1");
        broker.publish("ws1", "message", events::event_type::CREATED, serde_json::json!({ "n": 1 }));
        let broker2 = broker.clone();
        let handle = tokio::spawn(async move {
            broker2
                .publish_must_deliver("ws1", "message", events::event_type::UPDATED, serde_json::json!({ "n": 2 }))
                .await;
        });
        tokio::time::sleep(std::time::Duration::from_millis(10)).await;
        let first = sub.recv().await.expect("first");
        assert_eq!(first.payload["payload"]["n"], 1);
        handle.await.expect("must-deliver publish completes");
        let second = sub.recv().await.expect("second after room frees");
        assert_eq!(second.payload["payload"]["n"], 2);
    }

    #[tokio::test]
    async fn other_workspaces_are_unaffected() {
        let broker = Broker::new();
        let mut a = broker.subscribe("ws1");
        let mut b = broker.subscribe("ws2");
        broker.publish("ws1", "message", events::event_type::CREATED, serde_json::json!({ "n": 1 }));
        assert!(
            tokio::time::timeout(std::time::Duration::from_millis(20), b.recv())
                .await
                .is_err(),
            "ws2 must not receive ws1 events"
        );
        assert_eq!(a.recv().await.expect("ws1 event").payload["payload"]["n"], 1);
    }
}
