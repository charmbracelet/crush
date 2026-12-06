//go:build !nojs

package codemode

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFetchText(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "hello world")
	}))
	defer srv.Close()

	code := fmt.Sprintf(
		`const res = await fetch(%q); return await res.text();`,
		srv.URL,
	)
	exec, err := New(Catalog{}, testOptions()).Execute(context.Background(), code)
	require.NoError(t, err)
	require.Equal(t, "hello world", exec.Output)
}

func TestFetchJSON(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"a":1,"b":"x"}`)
	}))
	defer srv.Close()

	code := fmt.Sprintf(
		`const res = await fetch(%q); const body = await res.json(); return body.b;`,
		srv.URL,
	)
	exec, err := New(Catalog{}, testOptions()).Execute(context.Background(), code)
	require.NoError(t, err)
	require.Equal(t, "x", exec.Output)
}

func TestFetchNon2xx(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, "nope")
	}))
	defer srv.Close()

	code := fmt.Sprintf(
		`const res = await fetch(%q); return String(res.ok) + ":" + String(res.status);`,
		srv.URL,
	)
	exec, err := New(Catalog{}, testOptions()).Execute(context.Background(), code)
	require.NoError(t, err)
	require.Equal(t, "false:404", exec.Output)
}

func TestFetchForwardsRequest(t *testing.T) {
	t.Parallel()

	type captured struct {
		method string
		body   string
		header string
	}
	capturedCh := make(chan captured, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capturedCh <- captured{
			method: r.Method,
			body:   string(body),
			header: r.Header.Get("X-Test"),
		}
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer srv.Close()

	code := fmt.Sprintf(
		`const res = await fetch(%q, { method: "POST", headers: { "X-Test": "yes" }, body: "payload" }); return await res.text();`,
		srv.URL,
	)
	exec, err := New(Catalog{}, testOptions()).Execute(context.Background(), code)
	require.NoError(t, err)
	require.Equal(t, "ok", exec.Output)

	got := <-capturedCh
	require.Equal(t, "POST", got.method)
	require.Equal(t, "payload", got.body)
	require.Equal(t, "yes", got.header)
}

func TestFetchBodyBounded(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, strings.Repeat("a", 100))
	}))
	defer srv.Close()

	opts := testOptions()
	opts.MaxResponseBytes = 10
	code := fmt.Sprintf(`const res = await fetch(%q); return await res.text();`, srv.URL)
	exec, err := New(Catalog{}, opts).Execute(context.Background(), code)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(exec.Output, "aaaaaaaaaa"))
	require.Contains(t, exec.Output, "[response truncated]")
	require.Less(t, len(exec.Output), 100)
}

func TestFetchUserAgent(t *testing.T) {
	t.Parallel()

	agentCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agentCh <- r.Header.Get("User-Agent")
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer srv.Close()

	opts := testOptions()
	opts.UserAgent = "crush-test"
	code := fmt.Sprintf(`const res = await fetch(%q); return await res.text();`, srv.URL)
	_, err := New(Catalog{}, opts).Execute(context.Background(), code)
	require.NoError(t, err)
	require.Equal(t, "crush-test", <-agentCh)
}
