//go:build (darwin && (amd64 || arm64)) || (freebsd && (amd64 || arm64)) || (linux && (386 || amd64 || arm || arm64 || loong64 || ppc64le || riscv64 || s390x)) || (windows && (386 || amd64 || arm64))

package db

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"

	"modernc.org/sqlite"
)

func openDBReadOnly(dbPath string) (*sql.DB, error) {
	params := url.Values{}
	// Only set safe pragmas for read-only mode - most pragmas require write access
	params.Set("_txlock", "immediate")
	params.Set("mode", "ro")
	params.Set("_busy_timeout", busyTimeout)

	dsn := fmt.Sprintf("file:%s?%s", dsnPathReplacer.Replace(dbPath), params.Encode())
	return openGuarded(dbPath, dsn)
}

func openDB(dbPath string) (*sql.DB, error) {
	// Set pragmas for better performance via _pragma query params.
	// Format: _pragma=name(value)
	params := url.Values{}
	for _, p := range pragmas {
		// auto_vacuum runs before every _pragma, so busy_timeout must come
		// earlier still or a second process fails instead of waiting.
		if p.name == "auto_vacuum" || p.name == "busy_timeout" {
			params.Set("_"+p.name, p.value)
			continue
		}
		params.Add("_pragma", fmt.Sprintf("%s(%s)", p.name, p.value))
	}
	// Use BEGIN IMMEDIATE so writers acquire the reserved lock up front,
	// preventing deferred-to-writer upgrade deadlocks.
	params.Set("_txlock", "immediate")

	dsn := fmt.Sprintf("file:%s?%s", dsnPathReplacer.Replace(dbPath), params.Encode())
	return openGuarded(dbPath, dsn)
}

func openGuarded(dbPath, dsn string) (*sql.DB, error) {
	c, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}
	return sql.OpenDB(spaceGuardConnector{Connector: c, dir: filepath.Dir(dbPath)}), nil
}
