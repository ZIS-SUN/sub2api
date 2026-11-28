//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSemanticCacheKey_NormalizesKeyOrder(t *testing.T) {
	a := SemanticCacheKey(1, 10, "claude-opus-5-5", []byte(`{"b":2,"a":1,"model":"m"}`))
	b := SemanticCacheKey(1, 10, "claude-opus-5-5", []byte(`{"a":1,"b":2,"model":"m"}`))
	require.Equal(t, a, b)
}

func TestSemanticCacheKey_StreamFieldIgnored(t *testing.T) {
	a := SemanticCacheKey(1, 10, "m", []byte(`{"messages":[],"stream":false}`))
	b := SemanticCacheKey(1, 10, "m", []byte(`{"messages":[]}`))
	require.Equal(t, a, b)
}

func TestSemanticCacheKey_UserIsolation(t *testing.T) {
	body := []byte(`{"messages":[]}`)
	k1 := SemanticCacheKey(1, 10, "m", body)
	k2 := SemanticCacheKey(1, 20, "m", body)
	k3 := SemanticCacheKey(2, 10, "m", body)
	require.NotEqual(t, k1, k2)
	require.NotEqual(t, k1, k3)
}

func TestSemanticCache_HitAndMiss(t *testing.T) {
	c := NewSemanticCache(time.Minute, 100)
	c.Set("k", []byte("response"), "model-x")
	body, model, ok := c.Get("k")
	require.True(t, ok)
	require.Equal(t, []byte("response"), body)
	require.Equal(t, "model-x", model)

	_, _, ok2 := c.Get("missing")
	require.False(t, ok2)
}

func TestSemanticCache_TTLExpiry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	c := NewSemanticCache(time.Second, 100)
	c.now = func() time.Time { return now }
	c.Set("k", []byte("v"), "m")

	c.now = func() time.Time { return now.Add(2 * time.Second) }
	_, _, ok := c.Get("k")
	require.False(t, ok, "expired entry should not be returned")
}

func TestSemanticCache_NilIsSafe(t *testing.T) {
	var c *SemanticCache
	_, _, ok := c.Get("k")
	require.False(t, ok)
	c.Set("k", []byte("v"), "m") // must not panic
	h, miss := c.Stats()
	require.Zero(t, h)
	require.Zero(t, miss)
}

func TestSemanticCache_EvictsAtCapacity(t *testing.T) {
	c := NewSemanticCache(time.Minute, 3)
	c.Set("k1", []byte("v"), "m")
	c.Set("k2", []byte("v"), "m")
	c.Set("k3", []byte("v"), "m")
	c.Set("k4", []byte("v"), "m") // triggers eviction
	require.LessOrEqual(t, len(c.entries), 3)
}

func TestIsCacheableRequest(t *testing.T) {
	makeReq := func(body string, stream bool) *ParsedRequest {
		ref := NewRequestBodyRef([]byte(body))
		return &ParsedRequest{Body: ref, Stream: stream}
	}

	t.Run("non-stream no tools", func(t *testing.T) {
		req := makeReq(`{"messages":[{"role":"user","content":"hi"}]}`, false)
		require.True(t, IsCacheableRequest(req))
	})
	t.Run("streaming not cacheable", func(t *testing.T) {
		req := makeReq(`{"messages":[]}`, true)
		require.False(t, IsCacheableRequest(req))
	})
	t.Run("with tools not cacheable", func(t *testing.T) {
		req := makeReq(`{"messages":[],"tools":[{"name":"search"}]}`, false)
		require.False(t, IsCacheableRequest(req))
	})
	t.Run("with tool_choice not cacheable", func(t *testing.T) {
		req := makeReq(`{"messages":[],"tool_choice":{"type":"auto"}}`, false)
		require.False(t, IsCacheableRequest(req))
	})
	t.Run("with session context not cacheable", func(t *testing.T) {
		req := makeReq(`{"messages":[]}`, false)
		req.SessionContext = &SessionContext{}
		require.False(t, IsCacheableRequest(req))
	})
	t.Run("nil not cacheable", func(t *testing.T) {
		require.False(t, IsCacheableRequest(nil))
	})
}
