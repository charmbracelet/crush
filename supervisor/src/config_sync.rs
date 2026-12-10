//! In-memory synced-config snapshot.
//!
//! The workspace `config` field is an opaque JSON value on the wire.
//! This module owns the snapshot the supervisor mutates when clients
//! push config changes: `set`/`remove` address dotted paths inside the
//! object, `model` replaces the selected-model entry, and typed
//! accessors expose the few keys later tasks need (the retry options,
//! with the Go defaults of 0 attempts, a 2s initial delay and an 8s
//! maximum delay).

use std::time::Duration;

use serde_json::{Map, Value};

/// Default retry attempt count when the snapshot carries none.
pub const DEFAULT_RETRY_MAX_ATTEMPTS: i64 = 0;
/// Default retry initial delay when the snapshot carries none.
pub const DEFAULT_RETRY_INITIAL_DELAY: Duration = Duration::from_secs(2);
/// Default retry maximum delay when the snapshot carries none.
pub const DEFAULT_RETRY_MAX_DELAY: Duration = Duration::from_secs(8);

/// The synced config snapshot for one workspace.
#[derive(Debug, Clone, PartialEq)]
pub struct ConfigSnapshot {
    value: Value,
}

impl ConfigSnapshot {
    /// Builds a snapshot from an optional wire value. A missing or
    /// null config becomes an empty object; any other value is kept
    /// verbatim until a mutation needs object shape.
    pub fn new(value: Option<Value>) -> Self {
        match value {
            Some(v @ Value::Object(_)) => ConfigSnapshot { value: v },
            Some(other) if !other.is_null() => ConfigSnapshot { value: other },
            _ => ConfigSnapshot {
                value: Value::Object(Map::new()),
            },
        }
    }

    /// Builds a snapshot from a wire value; see [`ConfigSnapshot::new`].
    pub fn from_value(value: Value) -> Self {
        Self::new(Some(value))
    }

    /// Returns the snapshot as a JSON value.
    pub fn as_value(&self) -> &Value {
        &self.value
    }

    /// Consumes the snapshot into its JSON value.
    pub fn into_value(self) -> Value {
        self.value
    }

    /// Looks up a dotted path (`"options.retry_max_attempts"`).
    pub fn get_path(&self, key: &str) -> Option<&Value> {
        let mut cur = &self.value;
        for part in key.split('.').filter(|p| !p.is_empty()) {
            cur = cur.as_object()?.get(part)?;
        }
        Some(cur)
    }

    /// Sets `key` (a dotted path) to `value`, creating intermediate
    /// objects as needed. Returns false for an empty key.
    pub fn apply_set(&mut self, key: &str, value: Value) -> bool {
        apply_set(&mut self.value, key, value)
    }

    /// Alias for [`ConfigSnapshot::apply_set`].
    pub fn set(&mut self, key: &str, value: Value) -> bool {
        self.apply_set(key, value)
    }

    /// Removes `key` (a dotted path). Returns whether anything was
    /// removed.
    pub fn apply_remove(&mut self, key: &str) -> bool {
        apply_remove(&mut self.value, key)
    }

    /// Alias for [`ConfigSnapshot::apply_remove`].
    pub fn remove(&mut self, key: &str) -> bool {
        self.apply_remove(key)
    }

    /// Applies a selected-model value. An object replaces `model_cfg`
    /// wholesale and, when it carries a string `model`, also sets the
    /// top-level `model` string; a bare string sets only `model`.
    pub fn apply_model(&mut self, model: &Value) {
        apply_model(&mut self.value, model);
    }

    /// Finds a typed key at the top level first, then under `options`.
    fn lookup(&self, key: &str) -> Option<Value> {
        if let Some(v) = self.get_path(key) {
            return Some(v.clone());
        }
        self.get_path(&format!("options.{key}")).cloned()
    }

    /// Maximum retry attempts, defaulting to 0 as in Go.
    pub fn retry_max_attempts(&self) -> i64 {
        match self.lookup("retry_max_attempts") {
            Some(v) => v
                .as_i64()
                .or_else(|| v.as_u64().map(|n| n as i64))
                .or_else(|| v.as_f64().map(|n| n as i64))
                .unwrap_or(DEFAULT_RETRY_MAX_ATTEMPTS),
            None => DEFAULT_RETRY_MAX_ATTEMPTS,
        }
    }

    /// Go `GetRetryMaxAttempts` equivalent; see
    /// [`ConfigSnapshot::retry_max_attempts`].
    pub fn get_retry_max_attempts(&self) -> i64 {
        self.retry_max_attempts()
    }

    /// Retry initial delay, defaulting to 2s as in Go. Accepts a Go
    /// duration string (`"250ms"`) or a number of seconds.
    pub fn retry_initial_delay(&self) -> Duration {
        match self.lookup("retry_initial_delay") {
            Some(v) => parse_duration_value(&v).unwrap_or(DEFAULT_RETRY_INITIAL_DELAY),
            None => DEFAULT_RETRY_INITIAL_DELAY,
        }
    }

    /// Go `GetRetryInitialDelay` equivalent; see
    /// [`ConfigSnapshot::retry_initial_delay`].
    pub fn get_retry_initial_delay(&self) -> Duration {
        self.retry_initial_delay()
    }

    /// Retry maximum delay, defaulting to 8s as in Go. Accepts a Go
    /// duration string or a number of seconds.
    pub fn retry_max_delay(&self) -> Duration {
        match self.lookup("retry_max_delay") {
            Some(v) => parse_duration_value(&v).unwrap_or(DEFAULT_RETRY_MAX_DELAY),
            None => DEFAULT_RETRY_MAX_DELAY,
        }
    }

    /// Go `GetRetryMaxDelay` equivalent; see
    /// [`ConfigSnapshot::retry_max_delay`].
    pub fn get_retry_max_delay(&self) -> Duration {
        self.retry_max_delay()
    }

    /// Maximum background jobs, or 0 when unset. Consumed from
    /// Task 9 onward.
    pub fn max_background_jobs(&self) -> i64 {
        match self.lookup("max_background_jobs") {
            Some(v) => v
                .as_i64()
                .or_else(|| v.as_u64().map(|n| n as i64))
                .or_else(|| v.as_f64().map(|n| n as i64))
                .unwrap_or(0),
            None => 0,
        }
    }

    /// Go `GetMaxBackgroundJobs` equivalent; see
    /// [`ConfigSnapshot::max_background_jobs`].
    pub fn get_max_background_jobs(&self) -> i64 {
        self.max_background_jobs()
    }
}

impl Default for ConfigSnapshot {
    fn default() -> Self {
        ConfigSnapshot::new(None)
    }
}

fn ensure_object(value: &mut Value) {
    if !value.is_object() {
        *value = Value::Object(Map::new());
    }
}

/// Sets a dotted `key` path on a JSON snapshot, creating intermediate
/// objects. Returns false for an empty key.
pub fn apply_set(root: &mut Value, key: &str, new_value: Value) -> bool {
    let parts: Vec<&str> = key.split('.').filter(|p| !p.is_empty()).collect();
    if parts.is_empty() {
        return false;
    }
    ensure_object(root);
    let mut cur = root;
    for part in &parts[..parts.len() - 1] {
        // `cur` is an object at every step: the root was ensured and
        // each descent either reuses an object or installs one.
        let obj = cur.as_object_mut().expect("object ensured above");
        let next = obj
            .entry((*part).to_string())
            .or_insert_with(|| Value::Object(Map::new()));
        if !next.is_object() {
            *next = Value::Object(Map::new());
        }
        cur = next;
    }
    let last = parts[parts.len() - 1];
    cur.as_object_mut()
        .expect("object ensured above")
        .insert(last.to_string(), new_value);
    true
}

/// Removes a dotted `key` path from a JSON snapshot. Returns whether
/// anything was removed.
pub fn apply_remove(root: &mut Value, key: &str) -> bool {
    let parts: Vec<&str> = key.split('.').filter(|p| !p.is_empty()).collect();
    if parts.is_empty() {
        return false;
    }
    fn remove_at(cur: &mut Value, parts: &[&str]) -> bool {
        let Some(obj) = cur.as_object_mut() else {
            return false;
        };
        if parts.len() == 1 {
            return obj.remove(parts[0]).is_some();
        }
        match obj.get_mut(parts[0]) {
            Some(next) => remove_at(next, &parts[1..]),
            None => false,
        }
    }
    remove_at(root, &parts)
}

/// Applies a selected-model value to a JSON snapshot; see
/// [`ConfigSnapshot::apply_model`].
pub fn apply_model(root: &mut Value, model: &Value) {
    ensure_object(root);
    let Value::Object(obj) = root else {
        return;
    };
    match model {
        Value::Object(_) => {
            obj.insert("model_cfg".to_string(), model.clone());
            if let Some(name) = model.get("model").filter(|v| v.is_string()) {
                obj.insert("model".to_string(), name.clone());
            }
        }
        Value::String(_) => {
            obj.remove("model_cfg");
            obj.insert("model".to_string(), model.clone());
        }
        _ => {}
    }
}

/// Parses a duration from a JSON value: a Go duration string
/// (`"1.5s"`, `"250ms"`) or a number of seconds.
pub fn parse_duration_value(value: &Value) -> Option<Duration> {
    match value {
        Value::String(s) => parse_go_duration(s),
        Value::Number(n) => n.as_f64().and_then(|secs| {
            if secs >= 0.0 {
                Some(Duration::from_secs_f64(secs))
            } else {
                None
            }
        }),
        _ => None,
    }
}

/// Parses a Go `time.ParseDuration` string into a Duration. Returns
/// None for malformed input or a negative result.
pub fn parse_go_duration(s: &str) -> Option<Duration> {
    let text = s.trim();
    if text.is_empty() {
        return None;
    }
    if text == "0" {
        return Some(Duration::ZERO);
    }
    let (neg, mut rest) = match text.strip_prefix('-') {
        Some(r) => (true, r),
        None => (false, text.strip_prefix('+').unwrap_or(text)),
    };
    if rest.is_empty() {
        return None;
    }
    const UNITS: [(&str, Duration); 8] = [
        ("ns", Duration::from_nanos(1)),
        ("us", Duration::from_micros(1)),
        ("µs", Duration::from_micros(1)),
        ("μs", Duration::from_micros(1)),
        ("ms", Duration::from_millis(1)),
        ("s", Duration::from_secs(1)),
        ("m", Duration::from_secs(60)),
        ("h", Duration::from_secs(3600)),
    ];
    let mut total = Duration::ZERO;
    while !rest.is_empty() {
        let num_len = rest
            .find(|c: char| !(c.is_ascii_digit() || c == '.'))
            .unwrap_or(rest.len());
        if num_len == 0 {
            return None;
        }
        let amount: f64 = rest[..num_len].parse().ok()?;
        rest = &rest[num_len..];
        if rest.is_empty() {
            return None;
        }
        let mut matched: Option<(usize, Duration)> = None;
        for (unit, scale) in UNITS {
            if rest.starts_with(unit) {
                matched = Some((unit.len(), scale));
                break;
            }
        }
        let (ulen, scale) = matched?;
        rest = &rest[ulen..];
        total += scale.mul_f64(amount);
    }
    if neg {
        return None;
    }
    Some(total)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn retry_defaults_match_go() {
        let snap = ConfigSnapshot::default();
        assert_eq!(snap.retry_max_attempts(), 0);
        assert_eq!(snap.retry_initial_delay(), Duration::from_secs(2));
        assert_eq!(snap.retry_max_delay(), Duration::from_secs(8));
        assert_eq!(snap.max_background_jobs(), 0);
    }

    #[test]
    fn retry_typed_accessors_read_top_level_and_options() {
        let snap = ConfigSnapshot::from_value(json!({
            "retry_max_attempts": 3,
            "options": {"retry_initial_delay": "250ms", "retry_max_delay": 9}
        }));
        assert_eq!(snap.get_retry_max_attempts(), 3);
        assert_eq!(snap.get_retry_initial_delay(), Duration::from_millis(250));
        assert_eq!(snap.get_retry_max_delay(), Duration::from_secs(9));
    }

    #[test]
    fn set_remove_and_model_mutate_the_snapshot() {
        let mut snap = ConfigSnapshot::from_value(json!({"a": {"b": 1}}));
        assert!(snap.apply_set("a.c", json!(2)));
        assert!(snap.apply_set("x.y.z", json!("deep")));
        assert_eq!(
            snap.as_value(),
            &json!({"a": {"b": 1, "c": 2}, "x": {"y": {"z": "deep"}}})
        );
        assert!(snap.apply_remove("a.b"));
        assert!(!snap.apply_remove("a.b"));
        snap.apply_model(&json!({"model": "gpt-x", "provider": "openai"}));
        assert_eq!(snap.get_path("model_cfg.model"), Some(&json!("gpt-x")));
        assert_eq!(snap.get_path("model"), Some(&json!("gpt-x")));
        assert_eq!(snap.get_path("model_cfg.provider"), Some(&json!("openai")));
    }

    #[test]
    fn free_functions_operate_on_raw_values() {
        let mut v = json!({});
        assert!(apply_set(&mut v, "k", json!(1)));
        assert_eq!(v, json!({"k": 1}));
        assert!(apply_remove(&mut v, "k"));
        apply_model(&mut v, &json!("provider/model"));
        assert_eq!(v, json!({"model": "provider/model"}));
    }

    #[test]
    fn go_duration_parsing() {
        assert_eq!(parse_go_duration("2s"), Some(Duration::from_secs(2)));
        assert_eq!(parse_go_duration("1.5s"), Some(Duration::from_millis(1500)));
        assert_eq!(parse_go_duration("1m30s"), Some(Duration::from_secs(90)));
        assert_eq!(parse_go_duration("0"), Some(Duration::ZERO));
        assert_eq!(parse_go_duration("bogus"), None);
        assert_eq!(parse_go_duration("-1s"), None);
        assert_eq!(
            parse_duration_value(&json!(4)),
            Some(Duration::from_secs(4))
        );
    }
}
