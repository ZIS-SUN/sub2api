//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNonStreamingRequestKey_SameBodyDifferentOrder(t *testing.T) {
	a := NonStreamingRequestKey(1, "tok_abc", []byte(`{"b":2,"a":1}`))
	b := NonStreamingRequestKey(1, "tok_abc", []byte(`{"a":1,"b":2}`))
	require.Equal(t, a, b, "JSON key order must not affect dedup key")
}

func TestNonStreamingRequestKey_UserIsolation(t *testing.T) {
	body := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hi"}]}`)
	k1 := NonStreamingRequestKey(1, "tok_alice", body)
	k2 := NonStreamingRequestKey(1, "tok_bob", body)
	k3 := NonStreamingRequestKey(2, "tok_alice", body)
	require.NotEqual(t, k1, k2, "different users must have different keys")
	require.NotEqual(t, k1, k3, "different groups must have different keys")
}

func TestNonStreamingRequestKey_NonJSONIsStable(t *testing.T) {
	body := []byte("not json")
	k1 := NonStreamingRequestKey(1, "u", body)
	k2 := NonStreamingRequestKey(1, "u", body)
	require.Equal(t, k1, k2)
}

func TestRequestDeduplicator_NilIsNoop(t *testing.T) {
	var d *RequestDeduplicator
	calls := 0
	body, shared, err := d.Do(context.Background(), "k", func() ([]byte, error) {
		calls++
		return []byte("ok"), nil
	})
	require.NoError(t, err)
	require.Equal(t, []byte("ok"), body)
	require.False(t, shared)
	require.Equal(t, 1, calls)
}

func TestRequestDeduplicator_ConcurrentSameKeyCallsOnce(t *testing.T) {
	d := NewRequestDeduplicator()
	var calls atomic.Int64

	const n = 20
	results := make([][]byte, n)
	shared := make([]bool, n)
	var wg sync.WaitGroup
	wg.Add(n)

	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			body, sh, err := d.Do(context.Background(), "same-key", func() ([]byte, error) {
				calls.Add(1)
				time.Sleep(20 * time.Millisecond)
				return []byte("result"), nil
			})
			require.NoError(t, err)
			results[idx] = body
			shared[idx] = sh
		}(i)
	}
	close(start)
	wg.Wait()

	require.LessOrEqual(t, calls.Load(), int64(3), "concurrent calls should collapse to 1–3 upstream calls")
	for _, r := range results {
		require.Equal(t, []byte("result"), r)
	}
}

func TestRequestDeduplicator_DifferentKeysBothExecute(t *testing.T) {
	d := NewRequestDeduplicator()
	var calls atomic.Int64
	fn := func() ([]byte, error) { calls.Add(1); return []byte("ok"), nil }

	d.Do(context.Background(), "k1", fn)
	d.Do(context.Background(), "k2", fn)
	require.Equal(t, int64(2), calls.Load())
}

func TestRequestDeduplicator_ErrorIsShared(t *testing.T) {
	d := NewRequestDeduplicator()
	want := errors.New("upstream error")
	var calls atomic.Int64

	const n = 5
	var wg sync.WaitGroup
	wg.Add(n)
	start := make(chan struct{})
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			<-start
			_, _, errs[idx] = d.Do(context.Background(), "err-key", func() ([]byte, error) {
				calls.Add(1)
				time.Sleep(10 * time.Millisecond)
				return nil, want
			})
		}(i)
	}
	close(start)
	wg.Wait()

	require.LessOrEqual(t, calls.Load(), int64(2))
	for _, err := range errs {
		require.ErrorIs(t, err, want)
	}
}
