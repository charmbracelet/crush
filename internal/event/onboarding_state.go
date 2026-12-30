package event

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lock"
)

const onboardingLifetime = 7 * 24 * time.Hour

// An empty record is just the first-launch marker. Keep no provider,
// credential metadata or UI history on disk.
type onboardingRecord struct {
	ID         string    `json:"id,omitempty"`
	Launch     int       `json:"launch,omitempty"`
	Started    time.Time `json:"started,omitzero"`
	Completed  time.Time `json:"completed,omitzero"`
	PromptSent bool      `json:"prompt_sent,omitempty"`
}

func newOnboardingRecord() onboardingRecord {
	return onboardingRecord{ID: uuid.NewString(), Started: time.Now(), Launch: 1}
}

// OpenOnboarding runs once at interactive startup, before the UI loop.
// Metrics opt-out skips even looking up the local marker.
func OpenOnboarding(dir string, show bool, provider, method string) *Onboarding {
	if !started.Load() {
		return nil
	}
	return openOnboarding(dir, show, provider, method, sendIf)
}

func openOnboarding(dir string, show bool, provider, method string, capture onboardingCapture) *Onboarding {
	path := filepath.Join(dir, "onboarding.json")
	// Most launches have already had a successful response.
	if !show {
		if data, err := os.ReadFile(path); err == nil && string(data) == "{}" {
			return nil
		}
	}
	if os.MkdirAll(dir, 0o700) != nil {
		return nil
	}
	var first bool
	var record onboardingRecord
	saved := updateOnboarding(path, func(r *onboardingRecord, missing bool) bool {
		first = missing
		age := time.Since(r.Started)
		id, err := uuid.Parse(r.ID)
		valid := err == nil && id.String() == r.ID && age >= 0 && age < onboardingLifetime && r.Launch > 0
		switch {
		case valid && (!show || r.Completed.IsZero()):
			r.Launch++
		case show:
			*r = newOnboardingRecord()
		default:
			*r = onboardingRecord{}
		}
		record = *r
		return true
	})
	if !saved {
		return nil
	}
	if first {
		capture(nil, "crush first launch", "flow version", "provider first", "onboarding shown", show, "set up with", cmp.Or(method, "none"))
	}
	if record.ID == "" {
		return nil
	}
	o := &Onboarding{record: record, capture: capture, store: onboardingStore{path: path, id: record.ID}}
	if !show {
		o.provider, o.method = onboardingProvider(provider), method
	}
	return o
}

// Serialize the read and replacement across processes. Lock a separate
// file because the record itself is atomically renamed. Losing a metric
// is preferable to blocking startup or emitting an unclaimed milestone.
func updateOnboarding(path string, change func(*onboardingRecord, bool) bool) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	unlock, err := lock.File(ctx, path+".lock")
	if err != nil {
		return false
	}
	defer unlock()

	var r onboardingRecord
	data, err := os.ReadFile(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return false
	}
	if !missing && json.Unmarshal(data, &r) != nil {
		r = onboardingRecord{}
	}
	if !change(&r, missing) {
		return false
	}
	data, err = json.Marshal(r)
	return err == nil && fsext.AtomicWriteFile(path, data, 0o600) == nil
}

// Only the uploader runs these claims. Never write back a stale UI
// snapshot over another window's progress or a newer onboarding.
type onboardingStore struct {
	path, id  string
	sentFirst bool
}

func (s *onboardingStore) complete(at time.Time) func() bool {
	return func() bool {
		return updateOnboarding(s.path, func(r *onboardingRecord, _ bool) bool {
			if r.ID != s.id || !r.Completed.IsZero() {
				return false
			}
			r.Completed = at
			return true
		})
	}
}

func (s *onboardingStore) prompt() bool {
	s.sentFirst = updateOnboarding(s.path, func(r *onboardingRecord, _ bool) bool {
		if r.ID != s.id || r.PromptSent {
			return false
		}
		r.PromptSent = true
		return true
	})
	return s.sentFirst
}

// The first turn may finish after a different window already succeeded.
func (s *onboardingStore) firstTurn() bool { return s.sentFirst }

func (s *onboardingStore) success() bool {
	return updateOnboarding(s.path, func(r *onboardingRecord, _ bool) bool {
		if r.ID != s.id {
			return false
		}
		*r = onboardingRecord{}
		return true
	})
}
