package testdata

import "sync"

// Demo input for `goconc scan`. Each function below contains one of the
// mistakes the scanner knows about. (testdata/ is ignored by the Go tool.)

type Cache struct {
	mu   sync.Mutex
	data map[string]int
}

// GC002: locks but never unlocks, so the next caller blocks forever.
func (c *Cache) Put(k string, v int) {
	c.mu.Lock()
	c.data[k] = v
}

// GC001: Add races with Wait, which may return before any goroutine counts itself.
func Fetch(urls []string) {
	var wg sync.WaitGroup
	for range urls {
		go func() {
			wg.Add(1)
			defer wg.Done()
		}()
	}
	wg.Wait()
}

// GC003: the callee locks a private copy of the mutex.
func Snapshot(mu sync.Mutex, data map[string]int) int {
	mu.Lock()
	defer mu.Unlock()
	return len(data)
}
