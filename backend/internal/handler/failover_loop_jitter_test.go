package handler

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 抖动只向上加：重试间隔不得短于基础值（基础值可能是上游给出的最小间隔），
// 上限为 base + base/sameAccountRetryJitterDivisor。
func TestJitterSameAccountRetryDelay_NeverShorterThanBase(t *testing.T) {
	for _, base := range []time.Duration{500 * time.Millisecond, time.Second, 3 * time.Second, maxRequestScopedRetryDelay} {
		for i := 0; i < 200; i++ {
			got := jitterSameAccountRetryDelay(base)
			require.GreaterOrEqual(t, got, base, "base=%v", base)
			require.LessOrEqual(t, got, base+base/sameAccountRetryJitterDivisor, "base=%v", base)
		}
	}
}

func TestJitterSameAccountRetryDelay_NonPositivePassthrough(t *testing.T) {
	require.Equal(t, time.Duration(0), jitterSameAccountRetryDelay(0))
	require.Equal(t, -time.Second, jitterSameAccountRetryDelay(-time.Second))
}

// 多个并发请求同时撞上同一错误时，重试时刻应被打散，而不是同一瞬间齐发。
func TestJitterSameAccountRetryDelay_SpreadsRetries(t *testing.T) {
	seen := make(map[time.Duration]struct{})
	for i := 0; i < 100; i++ {
		seen[jitterSameAccountRetryDelay(500*time.Millisecond)] = struct{}{}
	}
	require.Greater(t, len(seen), 1, "jitter should produce varying delays")
}
