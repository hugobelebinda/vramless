package app

import (
	"context"
	"sync"
	"time"
)

const (
	// gpuCacheTTL is how old the copy of the GPU status may be before a GET
	// calls Status again; gpuCallTimeout is how long one Status call may take,
	// gpuActionTimeout one Start or Stop: a stop waits for "vramless down".
	gpuCacheTTL      = 10 * time.Second
	gpuCallTimeout   = 20 * time.Second
	gpuActionTimeout = 5 * time.Minute
)

// gpuCache keeps the last GPUStatus for gpuCacheTTL: the interface polls,
// and one Status call serves every GET that asks while the copy is fresh.
type gpuCache struct {
	gpu GPU

	mu       sync.Mutex
	status   GPUStatus
	at       time.Time
	fresh    bool
	changes  int // Starts and Stops so far: a Status that began before one is old news
	fetching bool
	done     chan struct{} // closed when the shared Status call is over
}

func newGPUCache(gpu GPU) *gpuCache {
	return &gpuCache{gpu: gpu}
}

// get returns the status, calling GPU.Status at most once per gpuCacheTTL:
// concurrent GETs share one call. The call gets its own context with a
// 20 s timeout, not the request's: a client that goes away must not cancel
// a status the interface still needs.
func (c *gpuCache) get(ctx context.Context) GPUStatus {
	for {
		c.mu.Lock()
		if c.fresh && time.Since(c.at) < gpuCacheTTL {
			st := c.status
			c.mu.Unlock()
			return st
		}
		if c.fetching {
			done := c.done
			c.mu.Unlock()
			select {
			case <-done:
				continue // the result is in the copy now
			case <-ctx.Done():
				return GPUStatus{State: "unknown", Problem: "the request ended before the GPU answered"}
			}
		}
		c.fetching = true
		changes := c.changes
		c.done = make(chan struct{})
		c.mu.Unlock()

		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gpuCallTimeout)
		st := c.gpu.Status(sctx)
		cancel()

		c.mu.Lock()
		c.status = st
		c.at = time.Now()
		c.fresh = changes == c.changes
		c.fetching = false
		close(c.done)
		c.mu.Unlock()
		return st
	}
}

// start and stop run the GPU's Start or Stop with a context that outlives
// the request, and drop the copy: the state has changed. An error is the
// caller's to answer with 409.
func (c *gpuCache) start(ctx context.Context) error {
	c.invalidate()
	err := c.gpu.Start(ctx)
	c.invalidate()
	return err
}

func (c *gpuCache) stop(ctx context.Context) error {
	c.invalidate() // the GPU says "stopping" while this waits
	err := c.gpu.Stop(ctx)
	c.invalidate()
	return err
}

func (c *gpuCache) keep(ctx context.Context) error {
	err := c.gpu.Keep(ctx)
	c.invalidate() // it has more time left
	return err
}

func (c *gpuCache) invalidate() {
	c.mu.Lock()
	c.fresh = false
	c.changes++
	c.mu.Unlock()
}
