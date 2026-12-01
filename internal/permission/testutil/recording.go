package testutil

import (
	"context"
	"sync"

	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// RecordingPermissionService records every request and answers each with
// the fixed grant it was built with.
type RecordingPermissionService struct {
	MockPermissionService
	granted bool

	mu       sync.Mutex
	requests []permission.CreatePermissionRequest
}

// NewRecordingPermissionService returns a service that answers every request
// with granted.
func NewRecordingPermissionService(granted bool) *RecordingPermissionService {
	return &RecordingPermissionService{
		MockPermissionService: MockPermissionService{Broker: pubsub.NewBroker[permission.PermissionRequest]()},
		granted:               granted,
	}
}

func (m *RecordingPermissionService) Request(_ context.Context, req permission.CreatePermissionRequest) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = append(m.requests, req)
	return m.granted, nil
}

// Requests returns a copy of the requests recorded so far.
func (m *RecordingPermissionService) Requests() []permission.CreatePermissionRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]permission.CreatePermissionRequest(nil), m.requests...)
}
