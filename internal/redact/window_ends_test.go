package redact

import (
	"context"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// windowBefore is Window as it was before it was built on WindowEnds,
// kept to prove the two return the same bytes.
func windowBefore(ctx context.Context, s string, limit int) string {
	if !enabled(ctx) {
		return s
	}
	if len(s) <= 2*(limit+windowSlack) {
		return Hide(ctx, s)
	}
	headEnd := lineEnd(s, limit+windowSlack)
	tailStart := lineStart(s, len(s)-limit-windowSlack)
	head, _ := hide(s[:headEnd])
	tail, _ := hide(s[tailStart:])
	if len(head) < limit || len(tail) < limit {
		return Hide(ctx, s)
	}
	return head + s[headEnd:tailStart] + tail
}

// windowInput is n bytes of lines holding short secrets.
func windowInput(r *rand.Rand, n int) string {
	var b strings.Builder
	for b.Len() < n {
		if r.IntN(8) == 0 {
			b.WriteString("token=" + fake("ghp_", 36) + "\n")
			continue
		}
		b.WriteString(strings.Repeat("log line ", r.IntN(20)) + "\n")
	}
	return b.String()[:n]
}

func TestWindowIsWindowEndsOrHide(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(3, 4))
	runs := 8
	if testing.Short() {
		runs = 4
	}
	joined, hidden := 0, 0
	for i := range runs {
		limit := 2000
		if i%4 == 2 {
			limit = 30_000
		}
		n := WindowEndSize(limit)
		size := 2*n - 2000 + r.IntN(windowSlack)
		s := windowInput(r, size)
		if i%3 == 1 && size > 2*n+10_000 {
			// Lines longer than the half window lineEnd and lineStart
			// look for a line break in, across where each end stops.
			long := strings.Repeat("x", windowSlack/2+10_000)
			s = s[:n-windowSlack/2-5000] + long + s[n+5000:len(s)-n-5000] + long + s[len(s)-n+windowSlack/2+5000:]
		}
		if i == runs-1 {
			// A tail that is mostly one secret makes Window hide all.
			// Long secrets are slow to find, so there is one.
			body := strings.Repeat(strings.Repeat("MIIEow", 10)+"Ab1+\n", (n-limit/2)/65)
			secret := "-----BEGIN RSA PRIVATE" + " KEY-----\n" + body + "-----END RSA PRIVATE" + " KEY-----"
			s = s[:size-len(secret)] + secret
		}
		require.Len(t, s, size)
		got := Window(ctx, s, limit)
		require.Equal(t, windowBefore(ctx, s, limit), got, "size=%d limit=%d", size, limit)
		if size <= 2*n {
			// windowBefore hid it all.
			continue
		}
		h, tl, ok := WindowEnds(ctx, s[:n], s[len(s)-n:], limit)
		if !ok {
			hidden++
			require.Equal(t, Hide(ctx, s), got, "size=%d limit=%d", size, limit)
			continue
		}
		joined++
		require.GreaterOrEqual(t, len(h), limit)
		require.GreaterOrEqual(t, len(tl), limit)
		require.Equal(t, h+s[n:len(s)-n]+tl, got, "size=%d limit=%d", size, limit)
	}
	require.NotZero(t, joined)
	require.NotZero(t, hidden)
}

func TestWindowEndsRejectsEndsOfOtherLengths(t *testing.T) {
	t.Parallel()
	n := WindowEndSize(10)
	end := strings.Repeat("x", n)
	_, _, ok := WindowEnds(ctx, end[1:], end, 10)
	require.False(t, ok)
	_, _, ok = WindowEnds(ctx, end, end+"x", 10)
	require.False(t, ok)
	h, tl, ok := WindowEnds(ctx, end, end, 10)
	require.True(t, ok)
	require.Equal(t, end, h)
	require.Equal(t, end, tl)
	off := WithEnabled(ctx, false)
	_, _, ok = WindowEnds(off, end[1:], end, 10)
	require.False(t, ok)
	h, tl, ok = WindowEnds(off, end, end, 10)
	require.True(t, ok)
	require.Equal(t, end, h)
	require.Equal(t, end, tl)
}
