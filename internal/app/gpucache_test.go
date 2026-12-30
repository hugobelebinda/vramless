package app

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestGPUCacheSharedCall(t *testing.T) {
	gpu := &fakeGPU{status: GPUStatus{State: "ready"}, release: make(chan struct{})}
	c := newGPUCache(gpu)

	// Two GETs at the same time make one Status call: the second waits
	// for the first's copy.
	var wg sync.WaitGroup
	results := make(chan GPUStatus, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- c.get(context.Background())
		}()
	}
	// Let the first call start, then release it.
	time.Sleep(50 * time.Millisecond)
	close(gpu.release)
	wg.Wait()

	gpu.mu.Lock()
	calls := gpu.statusCalls
	gpu.mu.Unlock()
	if calls != 1 {
		t.Errorf("two GETs made %d Status calls, want 1", calls)
	}
	for i := 0; i < 2; i++ {
		if st := <-results; st.State != "ready" {
			t.Errorf("GET returned %+v", st)
		}
	}
}

func TestGPUCacheFreshForTenSeconds(t *testing.T) {
	gpu := &fakeGPU{status: GPUStatus{State: "off"}}
	c := newGPUCache(gpu)
	for i := 0; i < 5; i++ {
		c.get(context.Background())
	}
	gpu.mu.Lock()
	calls := gpu.statusCalls
	gpu.mu.Unlock()
	if calls != 1 {
		t.Errorf("five GETs within 10 s made %d Status calls, want 1", calls)
	}
}

func TestGPUStartAndStopDropTheCopy(t *testing.T) {
	gpu := &fakeGPU{status: GPUStatus{State: "off"}}
	c := newGPUCache(gpu)

	c.get(context.Background())
	if err := c.start(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.get(context.Background()) // the copy was dropped: Status again
	if err := c.stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.get(context.Background())

	gpu.mu.Lock()
	calls := gpu.statusCalls
	gpu.mu.Unlock()
	if calls != 3 {
		t.Errorf("%d Status calls in total, want 3 (one per drop)", calls)
	}
}

func TestGPUCacheStatusContextHasTimeout(t *testing.T) {
	gpu := &fakeGPU{status: GPUStatus{State: "ready"}}
	// The fake records whether the call's context had a deadline; the
	// contract gives Status a context with a 20 s timeout.
	c := newGPUCache(gpu)
	c.get(context.Background())
	// The deadline is checked inside the call: fakeGPU does not keep it,
	// so check the contract here through a recording GPU.
	rg := &recordingGPU{}
	c2 := newGPUCache(rg)
	c2.get(context.Background())
	if !rg.hadDeadline {
		t.Error("Status got a context without a deadline")
	}
	if rg.deadline > 20*time.Second {
		t.Errorf("the deadline is %v, want at most 20 s", rg.deadline)
	}
}

// recordingGPU records the context its Status call got.
type recordingGPU struct {
	mu          sync.Mutex
	hadDeadline bool
	deadline    time.Duration
}

func (g *recordingGPU) Status(ctx context.Context) GPUStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	if d, ok := ctx.Deadline(); ok {
		g.hadDeadline = true
		g.deadline = time.Until(d)
	}
	return GPUStatus{State: "ready"}
}
func (g *recordingGPU) Start(context.Context) error { return nil }
func (g *recordingGPU) Stop(context.Context) error  { return nil }
func (g *recordingGPU) Keep(context.Context) error  { return nil }
