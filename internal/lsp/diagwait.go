package lsp

import (
	"context"
	"time"

	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

const (
	// diagnosticsGiveUp is how long a wait gives a server that has
	// published diagnostics since it started to publish the file's. Some
	// servers never republish a file an edit left unchanged, publish only
	// on save, or never publish some files at all.
	diagnosticsGiveUp = time.Second
	// diagnosticsSettle is how long publications must pause before a wait
	// ends. Servers publish the files an edit breaks, such as callers of a
	// changed function, after the edited file.
	diagnosticsSettle = 300 * time.Millisecond
)

// publication counts the publishDiagnostics notifications for a file and
// holds the document version the latest was for, zero if the server gave
// none.
type publication struct {
	count   uint64
	version int32
}

// notePublication records a publication for uri and wakes the waiters. The
// caller holds diagMu.
func (c *Client) notePublication(uri protocol.DocumentURI, version int32) {
	if c.published == nil {
		c.published = map[protocol.DocumentURI]publication{}
	}
	c.published[uri] = publication{count: c.published[uri].count + 1, version: version}
	c.publishedTotal++
	if c.diagPublished != nil {
		close(c.diagPublished)
		c.diagPublished = nil
	}
}

// Mark records what the server had published when a change began, for
// the waits to wait past.
type Mark struct {
	// file counts the publications for the file, or for every file when
	// the mark is for none.
	file uint64
	// total counts the publications for every file.
	total uint64
}

// DiagnosticsMark returns a mark of what the server has published for path,
// or for any file when path is empty. Take it before notifying the change.
func (c *Client) DiagnosticsMark(path string) Mark {
	if c == nil {
		return Mark{}
	}
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	mark := Mark{file: c.publishedTotal, total: c.publishedTotal}
	if path != "" {
		mark.file = c.published[protocol.URIFromPath(path)].count
	}
	return mark
}

// diagChanged returns a channel closed by the next publication for any file.
func (c *Client) diagChanged() <-chan struct{} {
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	return c.diagChangedLocked()
}

// diagChangedLocked is [Client.diagChanged] for a caller holding diagMu.
func (c *Client) diagChangedLocked() <-chan struct{} {
	if c.diagPublished == nil {
		c.diagPublished = make(chan struct{})
	}
	return c.diagPublished
}

// publicationOf returns uri's latest publication and a channel closed by
// the next publication for any file.
func (c *Client) publicationOf(uri protocol.DocumentURI) (publication, <-chan struct{}) {
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	return c.published[uri], c.diagChangedLocked()
}

// cold reports whether the server had published nothing since it started
// when mark was taken, and may only be loading the workspace. Publications
// after the mark, such as for an open racing the change, do not count. A
// server that can be asked for diagnostics instead may never publish any,
// so it is not cold.
func (c *Client) cold(mark Mark) bool {
	c.diagMu.Lock()
	defer c.diagMu.Unlock()
	return mark.total <= c.startTotal && !c.pullDiagnostics.Load()
}

// WaitForFileDiagnostics waits for the server to publish path's diagnostics
// for version or later, past mark, and then for [diagnosticsSettle] without
// publications. A server that had published anything since it started by
// the mark gets [diagnosticsGiveUp] to publish path's; a cold one, such as
// one still loading the workspace, gets all of timeout. It reports whether timeout ran
// out on a cold server before path's diagnostics arrived.
func (c *Client) WaitForFileDiagnostics(ctx context.Context, path string, mark Mark, version int32, timeout time.Duration) (pending bool) {
	if c == nil {
		return false
	}
	uri := protocol.URIFromPath(path)
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	var giveUp <-chan time.Time
	if !c.cold(mark) {
		t := time.NewTimer(min(timeout, diagnosticsGiveUp))
		defer t.Stop()
		giveUp = t.C
	}
	for {
		pub, changed := c.publicationOf(uri)
		if pub.count > mark.file && (pub.version == 0 || pub.version >= version) {
			break
		}
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return giveUp == nil
		case <-giveUp:
			return false
		case <-changed:
		}
	}
	c.settle(ctx, deadline.C)
	return false
}

// WaitForDiagnostics waits for the server to publish any file's diagnostics
// past mark, taken with an empty path, and then for [diagnosticsSettle]
// without publications. It gives up after [diagnosticsGiveUp] without one,
// and after timeout overall.
func (c *Client) WaitForDiagnostics(ctx context.Context, mark Mark, timeout time.Duration) {
	if c == nil {
		return
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	giveUp := time.NewTimer(min(timeout, diagnosticsGiveUp))
	defer giveUp.Stop()
	for {
		// Take the channel first, so a publication in between is counted.
		changed := c.diagChanged()
		if c.DiagnosticsMark("").total > mark.total {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-giveUp.C:
			return
		case <-changed:
		}
	}
	c.settle(ctx, deadline.C)
}

// settle returns once no file has been published for [diagnosticsSettle].
func (c *Client) settle(ctx context.Context, deadline <-chan time.Time) {
	quiet := time.NewTimer(diagnosticsSettle)
	defer quiet.Stop()
	for {
		changed := c.diagChanged()
		select {
		case <-ctx.Done():
			return
		case <-deadline:
			return
		case <-quiet.C:
			return
		case <-changed:
			quiet.Reset(diagnosticsSettle)
		}
	}
}
