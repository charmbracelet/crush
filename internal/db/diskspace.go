package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
)

// minFreeBytes is the free space below which the database refuses to run
// statements. SQLite keeps its WAL index in a memory-mapped file, and on
// copy-on-write filesystems such as Btrfs a write to that mapping on a full
// disk raises SIGBUS, which kills the process before SQLite can return an
// error. Refusing early leaves room for the WAL to grow and the mapping to
// be written.
const minFreeBytes = 32 << 20

// ErrDiskFull is returned by database operations when the disk holding the
// data directory is (nearly) full.
var ErrDiskFull = errors.New("not enough free disk space for the Crush database, free up some space to continue")

// diskFree reports the bytes available to unprivileged users on the
// filesystem holding dir. ok is false when it cannot tell.
var diskFree = freeBytes

func checkDiskSpace(dir string) error {
	free, ok := diskFree(dir)
	if !ok || free >= minFreeBytes {
		return nil
	}
	return fmt.Errorf("%w (%.1f MiB left in %s)", ErrDiskFull, float64(free)/(1<<20), dir)
}

// spaceGuardConnector checks the free space in dir before opening a
// connection.
type spaceGuardConnector struct {
	driver.Connector
	dir string
}

func (c spaceGuardConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := checkDiskSpace(c.dir); err != nil {
		return nil, err
	}
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &spaceGuardConn{Conn: conn, dir: c.dir}, nil
}

// spaceGuardConn checks the free space in dir before every statement and
// transaction it hands to SQLite. Reads are checked too, because starting a
// read transaction writes to the memory-mapped WAL index.
type spaceGuardConn struct {
	driver.Conn
	dir string
}

func (c *spaceGuardConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *spaceGuardConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := checkDiskSpace(c.dir); err != nil {
		return nil, err
	}
	if p, ok := c.Conn.(driver.ConnPrepareContext); ok {
		return p.PrepareContext(ctx, query)
	}
	return c.Conn.Prepare(query)
}

func (c *spaceGuardConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *spaceGuardConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if err := checkDiskSpace(c.dir); err != nil {
		return nil, err
	}
	if b, ok := c.Conn.(driver.ConnBeginTx); ok {
		return b.BeginTx(ctx, opts)
	}
	return c.Conn.Begin() //nolint:staticcheck
}

func (c *spaceGuardConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	e, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	if err := checkDiskSpace(c.dir); err != nil {
		return nil, err
	}
	return e.ExecContext(ctx, query, args)
}

func (c *spaceGuardConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	if err := checkDiskSpace(c.dir); err != nil {
		return nil, err
	}
	return q.QueryContext(ctx, query, args)
}

func (c *spaceGuardConn) Ping(ctx context.Context) error {
	if err := checkDiskSpace(c.dir); err != nil {
		return err
	}
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *spaceGuardConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *spaceGuardConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}
