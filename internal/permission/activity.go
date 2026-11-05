package permission

import "sync"

type permissionActivity struct {
	mu       sync.Mutex
	sessions map[string]int
}

// PendingSessionIDs reports every session awaiting a permission decision,
// including requests other than the most recently displayed prompt. It does
// not change which prompt ActiveRequest exposes to an attached viewer.
func (s *permissionService) PendingSessionIDs() []string {
	s.activity.mu.Lock()
	defer s.activity.mu.Unlock()
	ids := make([]string, 0, len(s.activity.sessions))
	for id := range s.activity.sessions {
		ids = append(ids, id)
	}
	return ids
}

// beginWaiting includes requests queued behind their scope's lock, before
// they become the visible prompt. Counting by session handles concurrent
// tools safely.
func (s *permissionService) beginWaiting(id string) func() {
	s.activity.mu.Lock()
	if s.activity.sessions == nil {
		s.activity.sessions = make(map[string]int)
	}
	s.activity.sessions[id]++
	s.activity.mu.Unlock()
	return func() {
		s.activity.mu.Lock()
		defer s.activity.mu.Unlock()
		s.activity.sessions[id]--
		if s.activity.sessions[id] == 0 {
			delete(s.activity.sessions, id)
		}
	}
}
