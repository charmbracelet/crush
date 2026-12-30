package event

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/charmbracelet/crush/internal/fsext"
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

func (o *Onboarding) checkpoint() {
	if o.save != nil {
		o.save(o.record)
	}
}

// OpenOnboarding runs once at interactive startup, before the UI loop.
// Metrics opt-out skips even looking up the local marker.
func OpenOnboarding(dir string, show bool, provider, method string) *Onboarding {
	if !started.Load() {
		return nil
	}
	return openOnboarding(dir, show, provider, method, send, func(write func()) {
		enqueueItem(item{checkpoint: write})
	})
}

func openOnboarding(dir string, show bool, provider, method string, capture func(string, ...any), schedule func(func())) *Onboarding {
	path := filepath.Join(dir, "onboarding.json")
	data, err := os.ReadFile(path)
	first := errors.Is(err, os.ErrNotExist)
	var record onboardingRecord
	if err == nil && json.Unmarshal(data, &record) != nil {
		record = onboardingRecord{}
	}
	if first {
		capture("crush first launch", "flow version", "provider first", "onboarding shown", show, "set up with", cmp.Or(method, "none"))
	}
	if !show && record.ID == "" && !first {
		return nil
	}
	o := NewOnboarding(capture)
	o.save = func(snapshot onboardingRecord) {
		schedule(func() {
			data, err := json.Marshal(snapshot)
			if err == nil && os.MkdirAll(dir, 0o700) == nil {
				// Persistence is best effort. A read-only directory must
				// never prevent normal setup.
				_ = fsext.AtomicWriteFile(path, data, 0o600)
			}
		})
	}

	age := time.Since(record.Started)
	id, parseErr := uuid.Parse(record.ID)
	valid := parseErr == nil && id.String() == record.ID && age >= 0 && age < onboardingLifetime && record.Launch > 0
	switch {
	case valid && (!show || record.Completed.IsZero()):
		o.record = record
		o.record.Launch++
		if !show {
			o.provider, o.method = onboardingProvider(provider), method
		}
	case !show:
		o.save(onboardingRecord{})
		return nil
	}
	o.checkpoint()
	return o
}
