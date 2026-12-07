package mcp

import (
	"testing"

	"github.com/charmbracelet/crush/internal/config"
)

// mcpBenchSink keeps benchmark results alive so the compiler cannot optimize
// the measured calls away.
var mcpBenchSink any

// benchMCPConfig is a representative stdio MCP configuration with enough
// fields populated to exercise sessionKey's JSON encoding.
func benchMCPConfig() config.MCPConfig {
	return config.MCPConfig{
		Type:          config.MCPStdio,
		Command:       "npx",
		Args:          []string{"-y", "@modelcontextprotocol/server-filesystem", "/workspace"},
		Env:           map[string]string{"LOG_LEVEL": "info", "NODE_ENV": "production"},
		DisabledTools: []string{"write_file", "delete_file"},
		Timeout:       30,
		Headers:       map[string]string{"X-Workspace": "example"},
	}
}

// BenchmarkSessionKey measures computing the effective-config key used to
// decide whether two workspaces can share one MCP session.
func BenchmarkSessionKey(b *testing.B) {
	m := benchMCPConfig()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mcpBenchSink = sessionKey("filesystem", m, false)
	}
}

// BenchmarkClientKey measures the workspace-scoped registry key construction
// that every state/session/tool lookup goes through.
func BenchmarkClientKey(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mcpBenchSink = clientKey("/home/user/workspace", "filesystem")
	}
}

// BenchmarkAcquireSharedSessionReuse measures the cheap adoption path a second
// workspace takes when a matching session already exists. It covers only the
// per-key lock plus lookup; creating a real session requires a live server and
// is exercised by the lifecycle tests rather than benchmarked here.
func BenchmarkAcquireSharedSessionReuse(b *testing.B) {
	const sk = "bench-shared-session"
	sentinel := &ClientSession{
		name:       "filesystem",
		workspace:  "/home/user/workspace",
		sessionKey: sk,
	}
	sharedSessions.Set(sk, sentinel)
	// Pre-create the per-key lock so the timed loop does not pay for it.
	_ = sessionLock(sk)
	b.Cleanup(func() {
		sharedSessions.Del(sk)
		sessionMusMu.Lock()
		delete(sessionMus, sk)
		sessionMusMu.Unlock()
	})

	create := func() (*ClientSession, error) {
		b.Fatal("reuse benchmark must not create a session")
		return nil, nil
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, created, err := acquireSharedSession(sk, create)
		if err != nil {
			b.Fatal(err)
		}
		if created {
			b.Fatal("session should have been reused")
		}
		mcpBenchSink = s
	}
}
