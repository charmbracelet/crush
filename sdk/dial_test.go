package sdk

import (
	"context"
	"net/http"
	"testing"
)

// Not parallel: pretendOtherUser swaps a package-level hook.
func TestConnectVerifiesServerOwner(t *testing.T) {
	host := serveLocal(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	c, err := Connect(context.Background(), host)
	if err != nil {
		t.Fatalf("Connect to our own server: %v", err)
	}
	_ = c.Close()

	pretendOtherUser(t)
	if _, err := Connect(context.Background(), host); err == nil {
		t.Fatal("Connect accepted a server run by another user")
	}
}
