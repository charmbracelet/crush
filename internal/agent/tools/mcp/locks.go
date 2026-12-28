package mcp

import "sync"

// keyedMutex hands out one mutex per key, creating it on first use.
type keyedMutex struct {
	mu sync.Mutex
	m  map[string]*sync.Mutex
}

// Get returns the mutex for name.
func (k *keyedMutex) Get(name string) *sync.Mutex {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]*sync.Mutex{}
	}
	mu, ok := k.m[name]
	if !ok {
		mu = &sync.Mutex{}
		k.m[name] = mu
	}
	return mu
}

// coalescer single-flights a function: a call made while one is running
// makes the running one loop once more instead of running concurrently.
type coalescer struct {
	mu      sync.Mutex
	running bool
	dirty   bool
}

// Run runs fn, or marks the in-flight run dirty and returns at once.
func (c *coalescer) Run(fn func()) {
	c.mu.Lock()
	if c.running {
		c.dirty = true
		c.mu.Unlock()
		return
	}
	c.running = true
	c.mu.Unlock()

	for {
		fn()
		c.mu.Lock()
		if !c.dirty {
			c.running = false
			c.mu.Unlock()
			return
		}
		c.dirty = false
		c.mu.Unlock()
	}
}
