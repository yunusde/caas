package cache

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"
)

type mockL2Store struct {
	mu       sync.Mutex
	data     map[string]CachedResponse
	getErr   bool
	setErr   error
	flushErr error
	setCalls int
	getCalls int
	lastTTL  time.Duration
}

func newMockL2() *mockL2Store {
	return &mockL2Store{data: make(map[string]CachedResponse)}
}

func (m *mockL2Store) Get(_ context.Context, key string) (*CachedResponse, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.getCalls++
	if m.getErr {
		return nil, false
	}
	e, ok := m.data[key]
	if !ok {
		return nil, false
	}
	copyE := e
	return &copyE, true
}

func (m *mockL2Store) Set(_ context.Context, key string, entry CachedResponse, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setCalls++
	m.lastTTL = ttl
	if m.setErr != nil {
		return m.setErr
	}
	m.data[key] = entry
	return nil
}

func (m *mockL2Store) Flush(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.flushErr != nil {
		return m.flushErr
	}
	m.data = make(map[string]CachedResponse)
	return nil
}

func (m *mockL2Store) Close() error { return nil }

func TestCacheTTLExpiryAndStale(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	c := NewCacheWithMaxBytes(1024*1024, nil)
	c.SetNowFn(func() time.Time { return now })

	c.Set(context.Background(), "k1", CachedResponse{
		Status:     200,
		Body:       []byte("hello"),
		BodyHash:   "h1",
		CreatedAt:  now,
		ExpiresAt:  now.Add(10 * time.Second),
		StaleUntil: now.Add(30 * time.Second),
		TTLSeconds: 10,
	})

	// Fresh hit at t+5s
	now = now.Add(5 * time.Second)
	got, layer, state := c.Get(context.Background(), "k1")
	if state != StateHit || layer != "l1" || string(got.Body) != "hello" {
		t.Fatalf("expected fresh L1 hit, got state=%v layer=%q", state, layer)
	}

	// Expired past TTL, within StaleUntil at t+15s
	now = now.Add(10 * time.Second)
	got, _, state = c.Get(context.Background(), "k1")
	if state != StateStale || got == nil {
		t.Fatalf("expected StateStale, got state=%v", state)
	}

	// Fully expired at t+35s
	now = now.Add(20 * time.Second)
	_, _, state = c.Get(context.Background(), "k1")
	if state != StateMiss {
		t.Fatalf("expected StateMiss after StaleUntil, got state=%v", state)
	}
	if c.Len() != 0 || c.CurrentBytes() != 0 {
		t.Fatalf("expected lazy eviction to clear expired entry, len=%d bytes=%d", c.Len(), c.CurrentBytes())
	}
}

func TestCacheByteBoundedEvictionAndOversizeReplacement(t *testing.T) {
	now := time.Now()
	c := NewCacheWithMaxBytes(550, nil)
	c.SetNowFn(func() time.Time { return now })

	makeEntry := func(body string, size int64) CachedResponse {
		return CachedResponse{
			Status:    200,
			Body:      []byte(body),
			CreatedAt: now,
			ExpiresAt: now.Add(time.Minute),
			SizeBytes: size,
		}
	}

	c.Set(context.Background(), "k1", makeEntry("one", 250))
	c.Set(context.Background(), "k2", makeEntry("two", 250))
	// Access k1 so k2 becomes LRU.
	_, _, _ = c.Get(context.Background(), "k1")
	c.Set(context.Background(), "k3", makeEntry("three", 250))

	if c.CurrentBytes() > 550 {
		t.Fatalf("expected cache bytes <= 550, got %d", c.CurrentBytes())
	}
	if _, _, st := c.Get(context.Background(), "k2"); st != StateMiss {
		t.Fatalf("expected LRU key k2 to be evicted")
	}
	if _, _, st := c.Get(context.Background(), "k1"); st != StateHit {
		t.Fatalf("expected MRU key k1 to remain cached")
	}

	// Replacing k1 with an entry larger than maxBytes must remove stale k1.
	c.Set(context.Background(), "k1", makeEntry("huge", 900))
	if _, _, st := c.Get(context.Background(), "k1"); st != StateMiss {
		t.Fatalf("expected oversized update to evict old k1 entry")
	}
	if c.CurrentBytes() != 250 {
		t.Fatalf("expected remaining bytes to equal k3 (250), got %d", c.CurrentBytes())
	}
}

func TestCacheL2PromotionFreshOverrideAndErrorResilience(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	l2 := newMockL2()
	c := NewCacheWithMaxBytes(1024*1024, l2)
	c.SetNowFn(func() time.Time { return now })

	// Populate L2 directly (simulating another replica).
	l2.data["shared-key"] = CachedResponse{
		Status:     200,
		Body:       []byte("from-l2"),
		BodyHash:   "h-l2",
		CreatedAt:  now,
		ExpiresAt:  now.Add(20 * time.Second),
		StaleUntil: now.Add(60 * time.Second),
	}

	// First Get misses L1, hits L2, and promotes to L1.
	got, layer, st := c.Get(context.Background(), "shared-key")
	if st != StateHit || layer != "l2" || string(got.Body) != "from-l2" {
		t.Fatalf("expected L2 hit, got st=%v layer=%q", st, layer)
	}
	if c.CurrentBytes() <= 0 {
		t.Fatalf("expected L2 hit promoted into L1 with estimated size > 0")
	}

	// Second Get hits L1 directly.
	got, layer, st = c.Get(context.Background(), "shared-key")
	if st != StateHit || layer != "l1" || string(got.Body) != "from-l2" {
		t.Fatalf("expected promoted L1 hit, got st=%v layer=%q", st, layer)
	}

	// Advance past L1 ExpiresAt (now stale in L1), while L2 has been refreshed by another replica.
	now = now.Add(25 * time.Second)
	l2.data["shared-key"] = CachedResponse{
		Status:     200,
		Body:       []byte("refreshed-in-l2"),
		BodyHash:   "h-l2-v2",
		CreatedAt:  now,
		ExpiresAt:  now.Add(20 * time.Second),
		StaleUntil: now.Add(60 * time.Second),
	}
	got, layer, st = c.Get(context.Background(), "shared-key")
	if st != StateHit || layer != "l2" || string(got.Body) != "refreshed-in-l2" {
		t.Fatalf("expected fresh L2 entry to supersede stale L1 entry, got st=%v layer=%q body=%q", st, layer, string(got.Body))
	}

	// L2 Set error must not prevent L1 caching.
	l2.setErr = errors.New("redis down")
	c.Set(context.Background(), "k-err", CachedResponse{
		Status:     200,
		Body:       []byte("l1-still-works"),
		CreatedAt:  now,
		ExpiresAt:  now.Add(15 * time.Second),
		StaleUntil: now.Add(45 * time.Second),
	})
	if l2.lastTTL != 45*time.Second {
		t.Fatalf("expected L2 TTL to cover StaleUntil (45s), got %v", l2.lastTTL)
	}
	got, layer, st = c.Get(context.Background(), "k-err")
	if st != StateHit || layer != "l1" || string(got.Body) != "l1-still-works" {
		t.Fatalf("expected L1 hit despite L2 set error")
	}

	// Flush clears L1 even when L2 returns an error.
	l2.flushErr = errors.New("redis flush down")
	if err := c.Flush(context.Background()); err == nil {
		t.Fatalf("expected L2 flush error to propagate")
	}
	if c.Len() != 0 || c.CurrentBytes() != 0 {
		t.Fatalf("expected L1 cleared even when L2 flush fails")
	}
}

func TestRedisL2StoreUnreachableResilience(t *testing.T) {
	// Bind and immediately close a local TCP listener to get an unused port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	store := NewRedisL2Store(addr, "", 0)
	defer store.Close()

	c := NewCacheWithMaxBytes(1024*1024, store)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Get on unreachable Redis gracefully returns miss.
	if _, _, st := c.Get(ctx, "missing"); st != StateMiss {
		t.Fatalf("expected StateMiss on unreachable Redis, got %v", st)
	}

	// Set still populates L1 despite unreachable Redis.
	now := time.Now()
	c.Set(ctx, "resilient", CachedResponse{
		Status:    200,
		Body:      []byte("ok"),
		CreatedAt: now,
		ExpiresAt: now.Add(time.Minute),
	})
	got, layer, st := c.Get(ctx, "resilient")
	if st != StateHit || layer != "l1" || string(got.Body) != "ok" {
		t.Fatalf("expected L1 hit despite unreachable Redis, got st=%v layer=%q", st, layer)
	}
}

func TestCacheConcurrentAccess(t *testing.T) {
	c := NewCacheWithMaxBytes(4096, newMockL2())
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				key := fmt.Sprintf("k-%d-%d", id, i%10)
				now := time.Now()
				c.Set(context.Background(), key, CachedResponse{
					Status:    200,
					Body:      []byte("payload"),
					CreatedAt: now,
					ExpiresAt: now.Add(time.Minute),
				})
				_, _, _ = c.Get(context.Background(), key)
			}
		}(g)
	}
	wg.Wait()
}
