package fsfs

import (
	"container/list"
	"sync"
	"sync/atomic"

	"github.com/otuschhoff/go-svn/svn"
)

// CacheConfig controls the process-wide FSFS read caches. Size is in MiB.
type CacheConfig struct {
	Size                                                int
	TxDeltas, Fulltexts, NodeProps, RevProps, BlockRead bool
}

// DefaultCacheConfig matches svnserve.c:292-341,746-750 and cache_config.c:43.
func DefaultCacheConfig() CacheConfig {
	return CacheConfig{Size: 16, TxDeltas: true, Fulltexts: true, NodeProps: true}
}

type readCaches struct {
	headers     readCache[string, *l2pHeader]
	pages       readCache[pageKey, []int64]
	directories readCache[repKey, map[string]directoryEntry]
	nodes       readCache[pageKey, NodeRevision]
	deltas      readCache[pageKey, []byte]
	texts       readCache[repKey, []byte]
	props       readCache[repKey, svn.Props]
	revprops    readCache[string, propPack]
	blocks      readCache[pageKey, []byte]
}

type repKey struct {
	repo string
	rep  Representation
}

func (k repKey) cost() int { return 512 + len(k.repo) + len(k.rep.Uniquifier) }

var processCaches atomic.Pointer[readCaches]

func init() { ConfigureCaches(DefaultCacheConfig()) }

// ConfigureCaches replaces the shared budget for subsequent Open calls.
// Call once before serving requests. Zero selects smaller on-demand caches.
func ConfigureCaches(cfg CacheConfig) {
	size := cfg.Size
	if size <= 0 {
		size = 4
	}
	// Separate LRUs keep sequential text reads from evicting indexes and nodes
	// (libsvn_fs_fs/caching.c:442,474,519,534,628,681).
	c := new(readCaches)
	unit := min(size, int(^uint(0)>>1)>>20) << 20 / 16
	c.headers.budget = 2 * unit
	c.pages.budget = unit
	c.directories.budget = 3 * unit

	if cfg.TxDeltas {
		c.deltas.budget = 3 * unit
	}
	if cfg.Fulltexts {
		c.texts.budget = 2 * unit
	}
	if cfg.NodeProps {
		c.props.budget = unit
	}
	if cfg.RevProps {
		c.revprops.budget = unit
	}
	if cfg.BlockRead {
		c.blocks.budget = unit
	}
	c.nodes.budget = 10*unit - c.deltas.budget - c.texts.budget - c.props.budget - c.revprops.budget - c.blocks.budget
	processCaches.Store(c)
}

// Charge immutable entries by estimated retained bytes, including fixed
// overhead so even tiny revisions have a bounded entry count.
type readCache[K comparable, V any] struct {
	mu           sync.Mutex
	order        list.List
	entries      map[K]*list.Element
	used, budget int
}

type cacheEntry[K comparable, V any] struct {
	key   K
	value V
	cost  int
}

func (c *readCache[K, V]) get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[key]; e != nil {
		c.order.MoveToFront(e)
		return e.Value.(cacheEntry[K, V]).value, true
	}
	var zero V
	return zero, false
}

func (c *readCache[K, V]) put(key K, value V, cost int) {
	if cost <= 0 || cost > c.budget {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[K]*list.Element)
	}
	if e := c.entries[key]; e != nil {
		c.used -= e.Value.(cacheEntry[K, V]).cost
		c.order.Remove(e)
	}
	c.entries[key] = c.order.PushFront(cacheEntry[K, V]{key, value, cost})
	c.used += cost
	for c.used > c.budget {
		e := c.order.Back()
		old := c.order.Remove(e).(cacheEntry[K, V])
		delete(c.entries, old.key)
		c.used -= old.cost
	}
}
