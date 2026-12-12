package main

import (
	"context"
	"os/exec"
	"slices"
	"sync"
	"time"
)

const systemSampleTTL = 2 * time.Second

// Concurrent dashboard requests share one sample, including while its refresh
// is running. No background goroutine or timer is needed for an unused desktop.
type snapshotCache[T any] struct {
	mu    sync.Mutex
	value T
	until time.Time
}

func (c *snapshotCache[T]) get(now time.Time, load func() T) T {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !now.Before(c.until) {
		c.value = load()
		c.until = now.Add(systemSampleTTL)
	}
	return c.value
}

func (c *snapshotCache[T]) invalidate() {
	c.mu.Lock()
	c.until = time.Time{}
	c.mu.Unlock()
}

var memorySamples snapshotCache[[3]int64]
var driveSamples snapshotCache[[]Drive]

func readSystemMemoryBytes() (freeBytes, usedBytes, totalBytes int64) {
	sample := memorySamples.get(time.Now(), func() [3]int64 {
		free, used, total := sampleSystemMemoryBytes()
		return [3]int64{free, used, total}
	})
	return sample[0], sample[1], sample[2]
}

func detectSystemDrives() []Drive {
	return slices.Clone(driveSamples.get(time.Now(), sampleSystemDrives))
}

func invalidateSystemSamples() {
	memorySamples.invalidate()
	driveSamples.invalidate()
}

func hostCommandOutput(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 250 * time.Millisecond
	return cmd.Output()
}
