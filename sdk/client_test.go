package sdk

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestParseHost(t *testing.T) {
	t.Parallel()
	// Absolute on every platform: relative paths are made absolute.
	sock := filepath.Join(os.TempDir(), "crush.sock")
	tests := []struct {
		host, network, addr string
	}{
		{"http://127.0.0.1:8080", "tcp", "127.0.0.1:8080"},
		{"http://127.0.0.1:8080/", "tcp", "127.0.0.1:8080"},
		{"tcp://localhost:1", "tcp", "localhost:1"},
		{"unix://" + sock, "unix", sock},
		{"npipe:////./pipe/crush.sock", "npipe", "//./pipe/crush.sock"},
	}
	for _, tt := range tests {
		network, addr, err := parseHost(tt.host)
		if err != nil {
			t.Fatalf("parseHost(%q): %v", tt.host, err)
		}
		if network != tt.network || addr != tt.addr {
			t.Errorf("parseHost(%q) = %q, %q; want %q, %q", tt.host, network, addr, tt.network, tt.addr)
		}
	}
	for _, bad := range []string{"", "127.0.0.1:8080", "ftp://x", "unix://"} {
		if _, _, err := parseHost(bad); err == nil {
			t.Errorf("parseHost(%q) succeeded, want error", bad)
		}
	}
}

func TestDefaultHost(t *testing.T) {
	t.Parallel()
	h := DefaultHost()
	if !strings.HasPrefix(h, "unix://") && !strings.HasPrefix(h, "npipe://") {
		t.Fatalf("DefaultHost() = %q, want a unix or npipe host", h)
	}
	if !strings.Contains(h, "crush-"+currentUserID()+".sock") {
		t.Fatalf("DefaultHost() = %q, want it named after the current user", h)
	}
}

func TestNewID(t *testing.T) {
	t.Parallel()
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	a, b := newID(), newID()
	if !re.MatchString(a) {
		t.Fatalf("newID() = %q, want a version 4 UUID", a)
	}
	if a == b {
		t.Fatal("newID() repeated itself")
	}
}

func TestConnectUnreachable(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	host := "http://" + srv.Listener.Addr().String()
	srv.Close()
	if _, err := Connect(context.Background(), host); err == nil {
		t.Fatal("Connect to a closed server succeeded")
	}
}

func TestAPIError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
		case "/v1/version":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"workspace not found"}`))
		default:
			http.Error(w, "plain failure", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)

	c, err := Connect(context.Background(), "http://"+srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	_, err = c.Version(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 404 || apiErr.Message != "workspace not found" {
		t.Fatalf("Version error = %v, want a 404 APIError", err)
	}
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("a 404 does not match ErrNotFound: %v", err)
	}

	err = c.do(context.Background(), http.MethodGet, "/other", nil, nil, nil)
	if !errors.As(err, &apiErr) || apiErr.Message != "plain failure" || errors.Is(err, ErrNotFound) {
		t.Fatalf("plain error = %v, want a 500 APIError with the body as message", err)
	}
}
