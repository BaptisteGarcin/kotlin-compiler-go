// Package cmap provides Map, a map that goroutines may share.
package cmap

import "sync"

// Map is a map from K to V that is safe for concurrent use, for caches
// that are read far more often than written. It stands in for sync.Map
// where the key and value types are known: a sync.Map boxes its keys and
// values in interfaces and hashes a key through its dynamic type, which
// costs more than the lock a lookup takes here, as checking on one
// goroutine never contends for it. The zero Map is empty and ready to
// use. A Map must not be copied after first use.
type Map[K comparable, V any] struct {
	mu sync.RWMutex
	m  map[K]V
}

// Load returns the value stored for k, and whether there is one.
func (m *Map[K, V]) Load(k K) (V, bool) {
	m.mu.RLock()
	v, ok := m.m[k]
	m.mu.RUnlock()
	return v, ok
}

// Store sets the value for k.
func (m *Map[K, V]) Store(k K, v V) {
	m.mu.Lock()
	if m.m == nil {
		m.m = map[K]V{}
	}
	m.m[k] = v
	m.mu.Unlock()
}

// LoadOrStore returns the value stored for k if there is one, and true.
// Otherwise it stores v and returns it, and false.
func (m *Map[K, V]) LoadOrStore(k K, v V) (V, bool) {
	if old, ok := m.Load(k); ok {
		return old, true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.m[k]; ok {
		return old, true
	}
	if m.m == nil {
		m.m = map[K]V{}
	}
	m.m[k] = v
	return v, false
}

// Len returns the number of entries.
// Range calls f for each key and value, in no order, holding the map's
// lock: f mustn't use the map.
func (m *Map[K, V]) Range(f func(K, V)) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for k, v := range m.m {
		f(k, v)
	}
}

func (m *Map[K, V]) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.m)
}
