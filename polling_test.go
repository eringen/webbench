package main

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSnapshotCoalescingExpiryAndInvalidation(t *testing.T) {
	var cache snapshotCache[int32]
	var calls atomic.Int32
	now := time.Now()
	load := func() int32 { return calls.Add(1) }
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if cache.get(now, load) != 1 {
				t.Error("concurrent requests did not share sample")
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("duplicate samples")
	}
	if cache.get(now.Add(systemSampleTTL), load) != 2 {
		t.Fatal("sample never expired")
	}
	cache.invalidate()
	if cache.get(now.Add(systemSampleTTL), load) != 3 {
		t.Fatal("manual rescan did not invalidate sample")
	}
}

func BenchmarkSystemMemorySample(b *testing.B) {
	b.Run("uncached", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			sampleSystemMemoryBytes()
		}
	})
	b.Run("shared", func(b *testing.B) {
		readSystemMemoryBytes()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			readSystemMemoryBytes()
		}
	})
}

func BenchmarkDriveSample(b *testing.B) {
	b.Run("uncached", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			sampleSystemDrives()
		}
	})
	b.Run("shared", func(b *testing.B) {
		detectSystemDrives()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			detectSystemDrives()
		}
	})
}
