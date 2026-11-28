package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// semanticCacheEntry stores a cached non-streaming response body.
type semanticCacheEntry struct {
	body      []byte
	model     string
	expiresAt time.Time
}

// SemanticCache is an in-process LRU-like TTL cache for non-streaming,
// idempotent gateway responses (§5.1).
//
// Isolation: every key embeds groupID and apiKeyID so users cannot read
// each other's results.
//
// nil SemanticCache is safe to use — all methods are no-ops.
type SemanticCache struct {
	mu       sync.RWMutex
	entries  map[string]*semanticCacheEntry
	ttl      time.Duration
	maxItems int
	hits     int64
	misses   int64
	now      func() time.Time
}

// NewSemanticCache creates a semantic cache with the given TTL and max item count.
func NewSemanticCache(ttl time.Duration, maxItems int) *SemanticCache {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	if maxItems <= 0 {
		maxItems = 2000
	}
	return &SemanticCache{
		entries:  make(map[string]*semanticCacheEntry, maxItems),
		ttl:      ttl,
		maxItems: maxItems,
		now:      time.Now,
	}
}

// Get returns the cached body and model for the key, or ("", false) on miss.
func (c *SemanticCache) Get(key string) (body []byte, model string, ok bool) {
	if c == nil {
		return nil, "", false
	}
	now := c.now()
	c.mu.RLock()
	e, found := c.entries[key]
	c.mu.RUnlock()
	if !found || now.After(e.expiresAt) {
		c.mu.Lock()
		if found && now.After(e.expiresAt) {
			delete(c.entries, key)
		}
		c.mu.Unlock()
		c.misses++
		return nil, "", false
	}
	c.hits++
	return e.body, e.model, true
}

// Set stores a response body under key; evicts a random entry if at capacity.
func (c *SemanticCache) Set(key string, body []byte, model string) {
	if c == nil || len(body) == 0 {
		return
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= c.maxItems {
		// Evict one entry at random (map iteration order is non-deterministic).
		for k := range c.entries {
			delete(c.entries, k)
			break
		}
	}
	c.entries[key] = &semanticCacheEntry{
		body:      body,
		model:     model,
		expiresAt: now.Add(c.ttl),
	}
}

// Stats returns hit and miss counters.
func (c *SemanticCache) Stats() (hits, misses int64) {
	if c == nil {
		return 0, 0
	}
	return c.hits, c.misses
}

// SemanticCacheKey computes the lookup key for a non-streaming request.
// Key = "sem:{groupID}:{apiKeyID}:{model}:{bodyHash}"
// bodyHash is sha256 of the JSON-normalized body (top-level key-sorted).
func SemanticCacheKey(groupID, apiKeyID int64, model string, body []byte) string {
	normalized := semanticNormalizeBody(body)
	h := sha256.Sum256(normalized)
	return fmt.Sprintf("sem:%d:%d:%s:%s", groupID, apiKeyID, model, hex.EncodeToString(h[:16]))
}

// semanticNormalizeBody sorts JSON object top-level keys to make key order
// irrelevant. Non-JSON bodies are returned unchanged.
func semanticNormalizeBody(body []byte) []byte {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	// Drop stream field for normalization (always false for cacheable requests).
	delete(m, "stream")
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	sb.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		sb.Write(kb)
		sb.WriteByte(':')
		sb.Write(m[k])
	}
	sb.WriteByte('}')
	return []byte(sb.String())
}

// IsCacheableRequest returns true when a request is safe to cache:
// non-streaming, no tool_use, no tool_choice, no session context.
func IsCacheableRequest(parsed *ParsedRequest) bool {
	if parsed == nil || parsed.Stream {
		return false
	}
	if parsed.SessionContext != nil {
		return false
	}
	body := parsed.Body.Bytes()
	// Reject requests with tool_use or tool_choice — results are non-deterministic.
	if hasToolsInBody(body) {
		return false
	}
	return true
}

// hasToolsInBody returns true when the request body contains a "tools" array
// with at least one entry, or a "tool_choice" field.
func hasToolsInBody(body []byte) bool {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return false
	}
	if tc, ok := m["tool_choice"]; ok && string(tc) != "null" {
		return true
	}
	if tools, ok := m["tools"]; ok {
		var arr []json.RawMessage
		if err := json.Unmarshal(tools, &arr); err == nil && len(arr) > 0 {
			return true
		}
	}
	return false
}
