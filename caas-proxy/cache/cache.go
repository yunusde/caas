package cache

import (
	"container/list"
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

type LookupState int

const (
	StateMiss LookupState = iota
	StateHit
	StateStale
)

type CachedResponse struct {
	Status     int               `json:"status"`
	Headers    map[string]string `json:"headers"`
	Body       []byte            `json:"body"`
	BodyHash   string            `json:"body_hash"`
	CreatedAt  time.Time         `json:"created_at"`
	ExpiresAt  time.Time         `json:"expires_at"`
	StaleUntil time.Time         `json:"stale_until"`
	TTLSeconds int               `json:"ttl_seconds"`
	SizeBytes  int64             `json:"size_bytes"`
}

// L2Store is an optional shared cache backend (e.g. Redis).
type L2Store interface {
	Get(ctx context.Context, key string) (*CachedResponse, bool)
	Set(ctx context.Context, key string, entry CachedResponse, ttl time.Duration) error
	Flush(ctx context.Context) error
	Close() error
}

// RedisL2Store implements L2Store backed by Redis.
type RedisL2Store struct {
	client *redis.Client
}

func NewRedisL2Store(addr, password string, db int) *RedisL2Store {
	return &RedisL2Store{
		client: redis.NewClient(&redis.Options{
			Addr:         addr,
			Password:     password,
			DB:           db,
			DialTimeout:  1 * time.Second,
			ReadTimeout:  500 * time.Millisecond,
			WriteTimeout: 500 * time.Millisecond,
		}),
	}
}

func (r *RedisL2Store) Get(ctx context.Context, key string) (*CachedResponse, bool) {
	val, err := r.client.Get(ctx, key).Bytes()
	if err != nil {
		if err != redis.Nil {
			log.Printf("[CACHE] L2 get failed for key %s: %v", key, err)
		}
		return nil, false
	}
	var entry CachedResponse
	if err := json.Unmarshal(val, &entry); err != nil {
		log.Printf("[CACHE] L2 unmarshal failed for key %s: %v", key, err)
		return nil, false
	}
	return &entry, true
}

func (r *RedisL2Store) Set(ctx context.Context, key string, entry CachedResponse, ttl time.Duration) error {
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return r.client.Set(ctx, key, data, ttl).Err()
}

func (r *RedisL2Store) Flush(ctx context.Context) error {
	return r.client.FlushDB(ctx).Err()
}

func (r *RedisL2Store) Close() error {
	return r.client.Close()
}

type lruItem struct {
	key   string
	entry CachedResponse
}

// Cache implements a byte-bounded L1 LRU cache with strict TTL enforcement,
// stale-if-error window support, and an optional L2 store.
type Cache struct {
	mu           sync.Mutex
	maxBytes     int64
	currentBytes int64
	items        map[string]*list.Element
	order        *list.List // front = most recently used
	l2           L2Store
	nowFn        func() time.Time
}

func NewCache(maxSizeMB int, l2 L2Store) *Cache {
	if maxSizeMB <= 0 {
		maxSizeMB = 256
	}
	return NewCacheWithMaxBytes(int64(maxSizeMB)*1024*1024, l2)
}

func NewCacheWithMaxBytes(maxBytes int64, l2 L2Store) *Cache {
	if maxBytes <= 0 {
		maxBytes = 256 * 1024 * 1024
	}
	return &Cache{
		maxBytes: maxBytes,
		items:    make(map[string]*list.Element),
		order:    list.New(),
		l2:       l2,
		nowFn:    time.Now,
	}
}

// SetNowFn overrides the clock function (intended for deterministic tests).
func (c *Cache) SetNowFn(fn func() time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if fn == nil {
		c.nowFn = time.Now
		return
	}
	c.nowFn = fn
}

func (c *Cache) now() time.Time {
	c.mu.Lock()
	fn := c.nowFn
	c.mu.Unlock()
	return fn()
}

// Get checks L1 (with strict TTL expiry) and falls back to optional L2.
// If an entry is expired past ExpiresAt but still within StaleUntil, it returns StateStale.
func (c *Cache) Get(ctx context.Context, key string) (*CachedResponse, string, LookupState) {
	now := c.now()
	var l1Stale *CachedResponse

	c.mu.Lock()
	if elem, ok := c.items[key]; ok {
		item := elem.Value.(*lruItem)
		if now.Before(item.entry.ExpiresAt) {
			c.order.MoveToFront(elem)
			entryCopy := item.entry
			c.mu.Unlock()
			return &entryCopy, "l1", StateHit
		}
		if !item.entry.StaleUntil.IsZero() && now.Before(item.entry.StaleUntil) {
			entryCopy := item.entry
			l1Stale = &entryCopy
		} else {
			// Fully expired: evict lazily.
			c.removeElementLocked(elem)
		}
	}
	c.mu.Unlock()

	if c.l2 != nil {
		if entry, ok := c.l2.Get(ctx, key); ok && entry != nil {
			if now.Before(entry.ExpiresAt) {
				if entry.SizeBytes <= 0 {
					entry.SizeBytes = estimateSize(key, *entry)
				}
				c.putL1(key, *entry)
				return entry, "l2", StateHit
			}
			if !entry.StaleUntil.IsZero() && now.Before(entry.StaleUntil) {
				if l1Stale == nil || entry.CreatedAt.After(l1Stale.CreatedAt) {
					return entry, "l2", StateStale
				}
			}
		}
	}

	if l1Stale != nil {
		return l1Stale, "l1", StateStale
	}

	return nil, "", StateMiss
}

// Set stores an entry in L1 (evicting LRU entries by byte footprint) and optional L2.
func (c *Cache) Set(ctx context.Context, key string, entry CachedResponse) {
	if entry.SizeBytes <= 0 {
		entry.SizeBytes = estimateSize(key, entry)
	}
	c.putL1(key, entry)

	if c.l2 != nil {
		now := c.now()
		l2TTL := entry.ExpiresAt.Sub(now)
		if !entry.StaleUntil.IsZero() && entry.StaleUntil.After(entry.ExpiresAt) {
			l2TTL = entry.StaleUntil.Sub(now)
		}
		if l2TTL > 0 {
			if err := c.l2.Set(ctx, key, entry, l2TTL); err != nil {
				log.Printf("[CACHE] L2 set failed for key %s: %v", key, err)
			}
		}
	}
}

func (c *Cache) putL1(key string, entry CachedResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if entry.SizeBytes > c.maxBytes {
		// Entry exceeds total L1 capacity; evict any older entry for the same key.
		if elem, ok := c.items[key]; ok {
			c.removeElementLocked(elem)
		}
		return
	}

	if elem, ok := c.items[key]; ok {
		old := elem.Value.(*lruItem)
		c.currentBytes -= old.entry.SizeBytes
		old.entry = entry
		c.currentBytes += entry.SizeBytes
		c.order.MoveToFront(elem)
	} else {
		elem := c.order.PushFront(&lruItem{key: key, entry: entry})
		c.items[key] = elem
		c.currentBytes += entry.SizeBytes
	}

	for c.currentBytes > c.maxBytes {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.removeElementLocked(back)
	}
}

func (c *Cache) removeElementLocked(elem *list.Element) {
	item := elem.Value.(*lruItem)
	c.order.Remove(elem)
	delete(c.items, item.key)
	c.currentBytes -= item.entry.SizeBytes
	if c.currentBytes < 0 {
		c.currentBytes = 0
	}
}

func (c *Cache) CurrentBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.currentBytes
}

func (c *Cache) MaxBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.maxBytes
}

func (c *Cache) HasL2() bool {
	return c.l2 != nil
}

func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

func (c *Cache) Flush(ctx context.Context) error {
	c.mu.Lock()
	c.items = make(map[string]*list.Element)
	c.order.Init()
	c.currentBytes = 0
	c.mu.Unlock()

	if c.l2 != nil {
		return c.l2.Flush(ctx)
	}
	return nil
}

func estimateSize(key string, e CachedResponse) int64 {
	size := int64(len(key) + len(e.Body) + len(e.BodyHash) + 128)
	for k, v := range e.Headers {
		size += int64(len(k) + len(v))
	}
	return size
}
