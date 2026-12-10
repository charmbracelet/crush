use std::path::{Path, PathBuf};

use crush_supervisor::db::{self, CreateMessageParams, CreateSessionParams, DbError};

fn temp_dir(label: &str) -> PathBuf {
    let base = std::env::temp_dir().join(format!(
        "crush-supervisor-dbtest-{}-{}",
        std::process::id(),
        label
    ));
    let _ = std::fs::remove_dir_all(&base);
    std::fs::create_dir_all(&base).unwrap();
    base
}

#[test]
fn fresh_open_creates_tables_and_reopen_idempotent() {
    let dir = temp_dir("fresh");
    let db = db::open(&dir).unwrap();
    assert!(db.table_exists("sessions").unwrap());
    assert!(db.table_exists("messages").unwrap());
    assert!(db.table_exists("goose_db_version").unwrap());
    let count1 = db.goose_version_count().unwrap();
    let max1 = db.goose_max_version().unwrap();
    assert_eq!(count1, 17, "baseline 0 + 16 migrations");
    assert_eq!(max1, 20261207000001);
    drop(db);

    let db2 = db::open(&dir).unwrap();
    assert_eq!(db2.goose_version_count().unwrap(), count1);
    assert_eq!(db2.goose_max_version().unwrap(), max1);
}

#[test]
fn second_open_same_dir_locked_with_owner_pid() {
    let dir = temp_dir("locked");
    let db1 = db::open(&dir).unwrap();
    let err = db::open(&dir).unwrap_err();
    match err {
        DbError::DataDirLocked { owner_pid } => {
            assert_eq!(owner_pid, Some(std::process::id() as i64));
        }
        other => panic!("expected DataDirLocked, got {other:?}"),
    }
    drop(db1);
    // After drop, lock released; reopen works.
    let _db = db::open(&dir).unwrap();
}

#[test]
fn pool_refcount_holds_lock_until_last_release() {
    let dir = temp_dir("poolref");
    let pool = db::DbPool::new();
    let key1 = pool.acquire(&dir).unwrap();
    let key2 = pool.acquire(&dir).unwrap();
    assert_eq!(key1, key2, "same directory shares one pool entry");
    // Migrations ran once for the shared entry.
    let count = pool
        .with_db(&key1, |db| db.goose_version_count().unwrap())
        .expect("pooled db present");
    assert_eq!(count, 17, "baseline 0 + 16 migrations");
    // One release: still locked against a fresh direct open.
    pool.release(&key1);
    assert!(matches!(
        db::open(&dir),
        Err(DbError::DataDirLocked { .. })
    ));
    // Last release: lock dropped, direct open succeeds again.
    pool.release(&key2);
    let reopened = db::open(&dir).unwrap();
    assert!(reopened.table_exists("sessions").unwrap());
}

#[test]
fn skip_lock_env_allows_second_open() {
    let dir = temp_dir("skip");
    let _db1 = db::open(&dir).unwrap();
    // SAFETY: test-local; no other thread reads this var concurrently in this test.
    unsafe { std::env::set_var("CRUSH_SKIP_DATADIR_LOCK", "1") };
    let res = db::open(&dir);
    // SAFETY: test-local; see above.
    unsafe { std::env::remove_var("CRUSH_SKIP_DATADIR_LOCK") };
    let _db2 = res.unwrap();
}

#[test]
fn pragmas_exact() {
    let dir = temp_dir("pragmas");
    let db = db::open(&dir).unwrap();
    assert_eq!(
        db.pragma("journal_mode").unwrap(),
        rusqlite::types::Value::Text("wal".to_string())
    );
    assert_eq!(
        db.pragma("busy_timeout").unwrap(),
        rusqlite::types::Value::Integer(30000)
    );
    assert_eq!(
        db.pragma("page_size").unwrap(),
        rusqlite::types::Value::Integer(4096)
    );
    assert_eq!(
        db.pragma("foreign_keys").unwrap(),
        rusqlite::types::Value::Integer(1)
    );
    assert_eq!(
        db.pragma("synchronous").unwrap(),
        rusqlite::types::Value::Integer(1)
    );
    assert_eq!(
        db.pragma("temp_store").unwrap(),
        rusqlite::types::Value::Integer(2)
    );
    assert_eq!(
        db.pragma("secure_delete").unwrap(),
        rusqlite::types::Value::Integer(1)
    );
    assert_eq!(
        db.pragma("cache_size").unwrap(),
        rusqlite::types::Value::Integer(-8000)
    );
}

#[test]
fn session_and_message_crud_order() {
    let dir = temp_dir("crud");
    let db = db::open(&dir).unwrap();

    let s = db
        .create_session(&CreateSessionParams::new("sess-1", "Title"))
        .unwrap();
    assert_eq!(s.id, "sess-1");
    assert_eq!(s.title, "Title");

    let got = db.get_session("sess-1").unwrap().unwrap();
    assert_eq!(got.id, "sess-1");

    let listed = db.list_sessions().unwrap();
    assert_eq!(listed.len(), 1);
    assert_eq!(listed[0].id, "sess-1");

    let m1 = db
        .create_message(&CreateMessageParams::new("msg-1", "sess-1", "user", "[]"))
        .unwrap();
    assert_eq!(m1.id, "msg-1");
    let m2 = db
        .create_message(&CreateMessageParams::new(
            "msg-2",
            "sess-1",
            "assistant",
            "[]",
        ))
        .unwrap();
    assert_eq!(m2.id, "msg-2");

    let msgs = db.list_messages("sess-1").unwrap();
    assert_eq!(msgs.len(), 2);
    assert_eq!(msgs[0].id, "msg-1");
    assert_eq!(msgs[1].id, "msg-2");

    db.delete_session("sess-1").unwrap();
    assert!(db.get_session("sess-1").unwrap().is_none());
    assert_eq!(db.list_sessions().unwrap().len(), 0);
}

#[test]
fn creates_fixture_dir_for_go_reopen() {
    let fixture = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("tests")
        .join("fixtures")
        .join("rust-created-db");
    let _ = std::fs::remove_dir_all(&fixture);
    std::fs::create_dir_all(&fixture).unwrap();
    let db = db::open(&fixture).unwrap();
    db.create_session(&CreateSessionParams::new("fixture-sess", "Fixture"))
        .unwrap();
    drop(db);
    assert!(fixture.join("crush.db").exists());
}
