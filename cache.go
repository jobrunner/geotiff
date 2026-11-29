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
// shared by many datasets; an application that opens many files typically
// creates a single cache sized for its memory budget and passes it to every
// Open call with WithCache.
// A Cache is safe for concurrent use.
//
// The cache is split into independently locked shards so that concurrent
// queries do not contend for one lock. Three quarters of the budget are
// spread over the shards; the remaining quarter holds blocks too large for a
// shard (for example big single-strip images). Locks are held only for map
// and list operations, never while decoding.
type Cache struct {
	shards [cacheShards]cacheShard
	large  cacheShard
}

const cacheShards = 16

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
	mu           sync.Mutex
	max          int
	used         int
	hits, misses uint64
	ll           *list.List
	items        map[cacheKey]*list.Element
	inflight     map[cacheKey]*call
	_            [64]byte // keep shards on separate cache lines
}

type call struct {
	done chan struct{}
	b    *block
	err  error
}

func (s *cacheShard) init(max int) {
	s.max = max
	s.ll = list.New()
	s.items = map[cacheKey]*list.Element{}
	s.inflight = map[cacheKey]*call{}
}

// NewCache returns a cache that holds at most maxBytes of decoded block data.
// The cache also holds offset chunks (parts of the StripOffsets and
// TileOffsets arrays), which count towards maxBytes. A maxBytes <= 0
// disables caching (concurrent requests for the same block are still
// coalesced); the offset chunks are then re-read on every lookup.
func NewCache(maxBytes int64) *Cache {
	c := &Cache{}
	total := int(min(max(maxBytes, 0), math.MaxInt))
	c.large.init(total / 4)
	for i := range c.shards {
		c.shards[i].init((total - total/4) / cacheShards)
	}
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
	var st CacheStats
	for _, s := range c.all() {
		s.mu.Lock()
		st.Hits += s.hits
		st.Misses += s.misses
		st.Bytes += int64(s.used)
		st.Entries += s.ll.Len()
		s.mu.Unlock()
	}
	return st
}

func (c *Cache) all() []*cacheShard {
	out := make([]*cacheShard, 0, cacheShards+1)
	for i := range c.shards {
		out = append(out, &c.shards[i])
	}
	return append(out, &c.large)
}

func (c *Cache) shard(k cacheKey) *cacheShard {
	h := k.file*0x9E3779B97F4A7C15 ^ uint64(k.image)*0xC2B2AE3D27D4EB4F ^ uint64(k.block)*0x165667B19E3779F9
	return &c.shards[(h>>32)%cacheShards]
}

// get returns the cached block for k, calling load once on a miss even when
// many goroutines ask for the same block at the same time. A canceled ctx
// fails the call even when the block is cached. The loaded block is not
// cached when closed (the closed flag of the owning Dataset, or nil) is set
// by then: Dataset.Close sets the flag before it purges the file, and the
// check runs under the shard lock that purge also takes, so a load that
// finishes after Close never leaves an entry behind.
func (c *Cache) get(ctx context.Context, k cacheKey, closed *atomic.Bool, load func() (*block, error)) (*block, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := c.shard(k)
	for {
		s.mu.Lock()
		if e, ok := s.items[k]; ok {
			s.ll.MoveToFront(e)
			s.hits++
			b := e.Value.(*cacheEntry).b
			s.mu.Unlock()
			return b, nil
		}
		cl, ok := s.inflight[k]
		if !ok {
			// Large blocks live in their own shard. Lock order is always
			// key shard, then large shard.
			if c.large.max > 0 {
				c.large.mu.Lock()
				if e, ok := c.large.items[k]; ok {
					c.large.ll.MoveToFront(e)
					b := e.Value.(*cacheEntry).b
					c.large.mu.Unlock()
					s.hits++
					s.mu.Unlock()
					return b, nil
				}
				c.large.mu.Unlock()
			}
			break // s.mu still locked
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
	s.misses++
	s.mu.Unlock()

	cl.b, cl.err = load()

	s.mu.Lock()
	delete(s.inflight, k)
	if cl.err == nil && (closed == nil || !closed.Load()) {
		if cl.b.bytes() <= s.max {
			s.add(k, cl.b)
		} else {
			c.large.mu.Lock()
			c.large.add(k, cl.b)
			c.large.mu.Unlock()
		}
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
	for _, s := range c.all() {
		s.mu.Lock()
		for e := s.ll.Front(); e != nil; {
			next := e.Next()
			ent := e.Value.(*cacheEntry)
			if ent.key.file == file {
				s.ll.Remove(e)
				delete(s.items, ent.key)
				s.used -= ent.b.bytes()
			}
			e = next
		}
		s.mu.Unlock()
	}
}
