package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/dirid"
	filelock "github.com/charmbracelet/crush/internal/lock"
	"github.com/pressly/goose/v3"
)

// busyTimeout is how long, in milliseconds, SQLite waits for a lock another
// process holds.
const busyTimeout = "30000"

var (
	// pragmas are applied to every connection. auto_vacuum comes first
	// because SQLite only honors it on a database that has no tables yet.
	// Drivers that apply pragmas in the order given keep that; modernc sorts
	// its _pragma values, so it takes auto_vacuum as a DSN parameter, which
	// it applies before them.
	//
	// cache_size is in KiB, but modernc's allocator spends about twice that
	// per connection, and the server keeps a connection per workspace.
	pragmas = []struct{ name, value string }{
		{"auto_vacuum", "INCREMENTAL"},
		{"foreign_keys", "ON"},
		{"journal_mode", "WAL"},
		{"page_size", "4096"},
		{"temp_store", "MEMORY"},
		{"cache_size", "-2000"},
		{"synchronous", "NORMAL"},
		{"secure_delete", "ON"},
		{"busy_timeout", busyTimeout},
	}
	gooseInitOnce sync.Once
	gooseInitErr  error
)

// dsnPathReplacer escapes the characters that SQLite's URI parser treats
// specially in the path of a "file:" DSN: "%" starts an escape, "?" the
// query string and "#" the fragment. Unescaped, a data directory such as
// "C#app" would open a database file named "C" next to the project.
var dsnPathReplacer = strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23")

//go:embed migrations/*.sql
var FS embed.FS

func init() {
	goose.SetBaseFS(FS)

	if testing.Testing() {
		goose.SetLogger(goose.NopLogger())
	}
}

// connEntry holds a shared database connection, its reference count,
// and the data-directory lock that gates access to this entry. The
// lock is acquired exactly once when the entry is created and released
// when the last reference is dropped, which lets the same process open
// the same data directory concurrently while still blocking a second
// crush process from racing the storage.
type connEntry struct {
	db       *sql.DB
	refCount int
	lock     *dataDirLock
}

var (
	pool   = make(map[string]*connEntry)
	poolMu sync.Mutex
)

// ConnectOption configures a Connect call. Options are applied in
// order; later options override earlier ones for the same field.
type ConnectOption func(*connectOptions)

// connectOptions holds the resolved configuration for a Connect call.
type connectOptions struct {
	lockDataDir bool
	server      string
}

// WithDataDirLock toggles acquisition of the per-data-directory lock
// for this Connect call. The lock is off by default so local-mode
// invocations do not regress today's behavior; the server's
// workspace-bootstrap path opts in. CRUSH_SKIP_DATADIR_LOCK still
// bypasses acquisition even when this option is set.
func WithDataDirLock(enable bool) ConnectOption {
	return func(o *connectOptions) { o.lockDataDir = enable }
}

// WithLockOwnerServer records addr, the address of the Crush server
// making the Connect call, in the data-dir lock file, so a process that
// finds the directory locked can tell which server holds it.
func WithLockOwnerServer(addr string) ConnectOption {
	return func(o *connectOptions) { o.server = addr }
}

// Connect opens a SQLite database connection for the given data
// directory and runs migrations. If a connection to the same database
// file already exists, the existing connection is returned with its
// reference count incremented. Callers must pair each Connect with a
// [Release] when they no longer need the connection.
func Connect(ctx context.Context, dataDir string, opts ...ConnectOption) (*sql.DB, error) {
	if dataDir == "" {
		return nil, fmt.Errorf("data.dir is not set")
	}

	var cfg connectOptions
	for _, opt := range opts {
		opt(&cfg)
	}

	dbPath := filepath.Join(dataDir, "crush.db")

	// Resolve to an absolute path so that different relative paths to
	// the same file share a single connection.
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		absPath = dbPath
	}

	poolMu.Lock()
	defer poolMu.Unlock()

	if _, entry, ok := lookupLocked(absPath); ok {
		entry.refCount++
		return entry.db, nil
	}

	// Take the per-data-directory lock before opening the database so
	// we fail fast and with a clear error rather than racing another
	// crush process on the same SQLite file. The lock is released when
	// the matching Release call drops the refcount to zero. Ensuring
	// the data directory exists is required because the lock file
	// lives inside it. Locking is opt-in via WithDataDirLock so that
	// local-mode invocations do not refuse a second crush against the
	// same data dir until client/server becomes the default.
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("failed to create data directory %q: %w", dataDir, err)
	}
	unlockMigrations, err := lockMigrations(ctx, dataDir)
	if err != nil {
		return nil, err
	}
	defer unlockMigrations()

	var lock *dataDirLock
	if cfg.lockDataDir && !skipDataDirLock() {
		lock, err = acquireDataDirLock(dataDir, cfg.server)
		if err != nil {
			return nil, err
		}
	}

	conn, err := openDB(dbPath)
	if err != nil {
		if lock != nil {
			lock.release()
		}
		return nil, err
	}

	// Serialize all access through a single connection. SQLite
	// serializes writes at the file level anyway, and allowing multiple
	// pool connections to interleave writes/checkpoints (especially
	// under concurrent subagents) has caused WAL/header desync
	// resulting in SQLITE_NOTADB (26) on the next open.
	conn.SetMaxOpenConns(1)

	releaseLock := func() {
		if lock != nil {
			lock.release()
		}
	}

	if err = conn.PingContext(ctx); err != nil {
		conn.Close()
		releaseLock()
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	if err := initGoose(); err != nil {
		conn.Close()
		releaseLock()
		slog.Error("Failed to initialize goose", "error", err)
		return nil, fmt.Errorf("failed to initialize goose: %w", err)
	}

	if err := reconcileRedatedMigrations(ctx, conn); err != nil {
		conn.Close()
		releaseLock()
		slog.Error("Failed to reconcile migrations", "error", err)
		return nil, fmt.Errorf("failed to reconcile migrations: %w", err)
	}

	if err := goose.Up(conn, "migrations", goose.WithAllowMissing()); err != nil {
		conn.Close()
		releaseLock()
		slog.Error("Failed to apply migrations", "error", err)
		return nil, fmt.Errorf("failed to apply migrations: %w", err)
	}

	pool[absPath] = &connEntry{db: conn, refCount: 1, lock: lock}
	return conn, nil
}

// lockMigrations serializes opening and migrating a database across
// processes: goose reads the applied versions outside any lock, so two
// processes starting together would both apply the same migration. A file
// system without locking only loses that protection.
func lockMigrations(ctx context.Context, dataDir string) (release func(), err error) {
	if skipDataDirLock() {
		return func() {}, nil
	}
	lockCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	release, err = filelock.File(lockCtx, filepath.Join(dataDir, "migrate.lock"))
	if err == nil {
		return release, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	slog.Warn("Failed to lock database migrations", "error", err)
	return func() {}, nil
}

// Release decrements the reference count for the database at the given
// data directory. When the count reaches zero the underlying connection
// is closed and removed from the pool.
func Release(dataDir string) error {
	dbPath := filepath.Join(dataDir, "crush.db")
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		absPath = dbPath
	}

	poolMu.Lock()
	defer poolMu.Unlock()

	key, entry, ok := lookupLocked(absPath)
	if !ok {
		return nil
	}

	entry.refCount--
	if entry.refCount > 0 {
		return nil
	}

	delete(pool, key)
	closeErr := entry.db.Close()
	if entry.lock != nil {
		entry.lock.release()
	}
	return closeErr
}

// lookupLocked returns the pool entry for the database at absPath and the
// key it is stored under. On a miss it falls back to an entry in the same
// directory: filepath.Abs leaves some spellings of one directory apart (a
// symlinked parent, another case on a case-insensitive filesystem, a
// Windows junction or UNC path), and a second entry would take the
// data-dir lock again and fail against this very process. Both identities
// are read afresh, so an entry matches only the directory that is at its
// path now: one whose directory was removed cannot match an unrelated
// directory that reuses its inode, though it does match a directory later
// recreated at its path, as an exact key hit would. poolMu must be held.
func lookupLocked(absPath string) (string, *connEntry, bool) {
	if entry, ok := pool[absPath]; ok {
		return absPath, entry, true
	}
	dir, ok := dirid.Of(filepath.Dir(absPath))
	if !ok {
		return "", nil, false
	}
	for key, entry := range pool {
		other, ok := dirid.Of(filepath.Dir(key))
		if ok && dir.Same(other) {
			return key, entry, true
		}
	}
	return "", nil, false
}

// ResetPool closes all pooled connections and clears the pool. This is
// intended for use in tests to ensure a clean state between test cases.
func ResetPool() {
	poolMu.Lock()
	defer poolMu.Unlock()
	for path, entry := range pool {
		entry.db.Close()
		if entry.lock != nil {
			entry.lock.release()
		}
		delete(pool, path)
	}
}

// ConnectReadOnly opens a read-only SQLite database connection without running
// migrations. Used for aggregating stats across multiple project databases.
func ConnectReadOnly(ctx context.Context, dbPath string) (*sql.DB, error) {
	if dbPath == "" {
		return nil, fmt.Errorf("database path is empty")
	}

	db, err := openDBReadOnly(dbPath)
	if err != nil {
		return nil, err
	}

	db.SetMaxOpenConns(1)

	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	return db, nil
}

func initGoose() error {
	gooseInitOnce.Do(func() {
		goose.SetBaseFS(FS)
		gooseInitErr = goose.SetDialect("sqlite3")
	})

	return gooseInitErr
}
