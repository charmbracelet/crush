package csync

import (
	"encoding/json"
	"iter"
	"maps"
	"sync"
)

// Map is a concurrent map implementation that provides thread-safe access.
type Map[K comparable, V any] struct {
	inner map[K]V
	mu    sync.RWMutex
	// loads holds, by key, a WaitGroup that is done once the key's
	// GetOrSet loader has finished. It is made on first use.
	loads map[K]*sync.WaitGroup
}

// NewMap creates a new thread-safe map with the specified key and value types.
func NewMap[K comparable, V any]() *Map[K, V] {
	return &Map[K, V]{
		inner: make(map[K]V),
	}
}

// NewMapFrom creates a new thread-safe map from an existing map.
func NewMapFrom[K comparable, V any](m map[K]V) *Map[K, V] {
	return &Map[K, V]{
		inner: m,
	}
}

// NewLazyMap creates a new lazy-loaded map. The provided load function is
// executed in a separate goroutine to populate the map.
func NewLazyMap[K comparable, V any](load func() map[K]V) *Map[K, V] {
	m := &Map[K, V]{}
	m.mu.Lock()
	go func() {
		defer m.mu.Unlock()
		m.inner = load()
	}()
	return m
}

// Reset replaces the inner map with the new one.
func (m *Map[K, V]) Reset(input map[K]V) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inner = input
}

// Set sets the value for the specified key in the map.
func (m *Map[K, V]) Set(key K, value V) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inner[key] = value
}

// Swap sets the value for the specified key and returns the value it
// replaced, if any, in one atomic step.
func (m *Map[K, V]) Swap(key K, value V) (previous V, loaded bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	previous, loaded = m.inner[key]
	m.inner[key] = value
	return previous, loaded
}

// LoadOrStore returns the value for key if there is one, and otherwise
// stores value and returns it, in one atomic step. loaded reports which.
func (m *Map[K, V]) LoadOrStore(key K, value V) (actual V, loaded bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.inner[key]; ok {
		return v, true
	}
	m.inner[key] = value
	return value, false
}

// Del deletes the specified key from the map.
func (m *Map[K, V]) Del(key K) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.inner, key)
}

// CompareAndDelete deletes the key only if the current value matches the
// expected pointer. Returns true if the deletion occurred. This is the
// ABA-safe cleanup primitive: it prevents a deferred cleanup from removing
// a value that was replaced by a newer writer in the window between the
// explicit Del and the deferred Del.
func (m *Map[K, V]) CompareAndDelete(key K, expected any) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.inner[key]
	if !ok {
		return false
	}
	if any(current) != expected {
		return false
	}
	delete(m.inner, key)
	return true
}

// Get gets the value for the specified key from the map.
func (m *Map[K, V]) Get(key K) (V, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.inner[key]
	return v, ok
}

// Len returns the number of items in the map.
func (m *Map[K, V]) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.inner)
}

// GetOrSet returns the value stored for key. When the key is missing it
// runs fn, stores what fn returns, and returns that. A key loads once:
// callers that arrive while its loader is running wait for that result
// instead of running fn again.
//
// fn runs unlocked, so it may use the map, but loading the same key from
// its own loader waits forever. If fn panics, the panic reaches the
// caller that ran it and the key stays unloaded.
func (m *Map[K, V]) GetOrSet(key K, fn func() V) V {
	if got, ok := m.Get(key); ok {
		return got
	}
	for {
		m.mu.Lock()
		if got, ok := m.inner[key]; ok {
			m.mu.Unlock()
			return got
		}
		if pending, ok := m.loads[key]; ok {
			m.mu.Unlock()
			pending.Wait()
			continue
		}
		if m.loads == nil {
			m.loads = make(map[K]*sync.WaitGroup)
		}
		pending := &sync.WaitGroup{}
		pending.Add(1)
		m.loads[key] = pending
		m.mu.Unlock()

		return m.load(key, pending, fn)
	}
}

// load runs fn for a key GetOrSet found missing, then stores the result
// and releases the callers waiting on pending.
func (m *Map[K, V]) load(key K, pending *sync.WaitGroup, fn func() V) V {
	defer func() {
		m.mu.Lock()
		delete(m.loads, key)
		m.mu.Unlock()
		pending.Done()
	}()

	value := fn()
	m.mu.Lock()
	m.inner[key] = value
	m.mu.Unlock()
	return value
}

// Take gets an item and then deletes it.
func (m *Map[K, V]) Take(key K) (V, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.inner[key]
	delete(m.inner, key)
	return v, ok
}

// Copy returns a copy of the inner map.
func (m *Map[K, V]) Copy() map[K]V {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return maps.Clone(m.inner)
}

// Seq2 returns an iter.Seq2 that yields key-value pairs from the map.
func (m *Map[K, V]) Seq2() iter.Seq2[K, V] {
	dst := m.Copy()
	return func(yield func(K, V) bool) {
		for k, v := range dst {
			if !yield(k, v) {
				return
			}
		}
	}
}

// Seq returns an iter.Seq that yields values from the map.
func (m *Map[K, V]) Seq() iter.Seq[V] {
	return func(yield func(V) bool) {
		for _, v := range m.Seq2() {
			if !yield(v) {
				return
			}
		}
	}
}

var (
	_ json.Unmarshaler = &Map[string, any]{}
	_ json.Marshaler   = &Map[string, any]{}
)

// JSONSchemaAlias returns the underlying map type for JSON schema generation.
// Value receiver is required because github.com/invopop/jsonschema checks
// interface satisfaction on the non-pointer type after stripping pointers.
func (Map[K, V]) JSONSchemaAlias() any { //nolint
	m := map[K]V{}
	return m
}

// UnmarshalJSON implements json.Unmarshaler.
func (m *Map[K, V]) UnmarshalJSON(data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inner = make(map[K]V)
	return json.Unmarshal(data, &m.inner)
}

// MarshalJSON implements json.Marshaler.
func (m *Map[K, V]) MarshalJSON() ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return json.Marshal(m.inner)
}
