package geotiff

import (
	"container/list"
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
)

// Cache is a size-bounded LRU cache of decoded blocks. One cache can be
// shared by many datasets; a server typically creates a single cache sized
// for its memory budget and passes it to every Open call with WithCache.
// A Cache is safe for concurrent use.
//
// The cache is one LRU list guarded by a mutex that is held only for map
// and list operations, never while decoding.
type Cache struct {
	cacheShard

	hits, misses atomic.Uint64
}

type cacheKey struct {
	file  uint64
	image int
	block int
}

type cacheEntry struct {
	key cacheKey
	b   *block
}

type cacheShard struct {
	mu       sync.Mutex
	max      int
	used     int
	ll       *list.List
	items    map[cacheKey]*list.Element
	inflight map[cacheKey]*call
}

type call struct {
	done chan struct{}
	b    *block
	err  error
}

// NewCache returns a cache that holds at most maxBytes of decoded block data.
// A maxBytes <= 0 disables caching (concurrent requests for the same block
// are still coalesced).
func NewCache(maxBytes int64) *Cache {
	c := &Cache{}
	c.max = int(min(maxBytes, math.MaxInt))
	c.ll = list.New()
	c.items = map[cacheKey]*list.Element{}
	c.inflight = map[cacheKey]*call{}
	return c
}

// defaultCache is used by datasets opened without WithCache.
var defaultCache = NewCache(256 << 20)

// CacheStats reports cache usage.
type CacheStats struct {
	Hits, Misses uint64
	Bytes        int64
	Entries      int
}

// Stats returns a snapshot of cache counters.
func (c *Cache) Stats() CacheStats {
	st := CacheStats{Hits: c.hits.Load(), Misses: c.misses.Load()}
	c.mu.Lock()
	st.Bytes = int64(c.used)
	st.Entries = c.ll.Len()
	c.mu.Unlock()
	return st
}

// get returns the cached block for k, calling load once on a miss even when
// many goroutines ask for the same block at the same time.
func (c *Cache) get(ctx context.Context, k cacheKey, load func() (*block, error)) (*block, error) {
	s := &c.cacheShard
	for {
		s.mu.Lock()
		if e, ok := s.items[k]; ok {
			s.ll.MoveToFront(e)
			b := e.Value.(*cacheEntry).b
			s.mu.Unlock()
			c.hits.Add(1)
			return b, nil
		}
		cl, ok := s.inflight[k]
		if !ok {
			break // still locked
		}
		s.mu.Unlock()
		select {
		case <-cl.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		// A load aborted by another caller's context must not fail this
		// caller: try again.
		if cl.err != nil && (errors.Is(cl.err, context.Canceled) || errors.Is(cl.err, context.DeadlineExceeded)) && ctx.Err() == nil {
			continue
		}
		return cl.b, cl.err
	}
	cl := &call{done: make(chan struct{})}
	s.inflight[k] = cl
	s.mu.Unlock()
	c.misses.Add(1)

	cl.b, cl.err = load()

	s.mu.Lock()
	delete(s.inflight, k)
	if cl.err == nil {
		s.add(k, cl.b)
	}
	s.mu.Unlock()
	close(cl.done)
	return cl.b, cl.err
}

func (s *cacheShard) add(k cacheKey, b *block) {
	size := b.bytes()
	if size > s.max {
		return
	}
	s.items[k] = s.ll.PushFront(&cacheEntry{key: k, b: b})
	s.used += size
	for s.used > s.max {
		e := s.ll.Back()
		if e == nil {
			break
		}
		ent := e.Value.(*cacheEntry)
		s.ll.Remove(e)
		delete(s.items, ent.key)
		s.used -= ent.b.bytes()
	}
}

// purge drops all blocks of one file.
func (c *Cache) purge(file uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for e := c.ll.Front(); e != nil; {
		next := e.Next()
		ent := e.Value.(*cacheEntry)
		if ent.key.file == file {
			c.ll.Remove(e)
			delete(c.items, ent.key)
			c.used -= ent.b.bytes()
		}
		e = next
	}
}
