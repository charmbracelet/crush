package shell

import (
	"testing"
)

func TestCoreutilsHandlerOff(t *testing.T) {
	t.Parallel()

	requireNil(t, coreutilsHandler(CoreutilsOff))
}

func requireNil(t *testing.T, mw execMiddleware) {
	t.Helper()
	if mw != nil {
		t.Fatalf("expected nil middleware, got %T", mw)
	}
}

func requireNotNil(t *testing.T, mw execMiddleware) {
	t.Helper()
	if mw == nil {
		t.Fatal("expected non-nil middleware")
	}
}
