//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUserFairQueueWeight(t *testing.T) {
	require.Equal(t, 1.0, UserFairQueueWeight(0))
	require.Equal(t, 1.0, UserFairQueueWeight(-1))
	require.Equal(t, 1.0, UserFairQueueWeight(30))
	require.Equal(t, 2.0, UserFairQueueWeight(60))
	require.Equal(t, 2.0, UserFairQueueWeight(100))
	require.Equal(t, 3.0, UserFairQueueWeight(120))
	require.Equal(t, 3.0, UserFairQueueWeight(200))
	require.Equal(t, 4.0, UserFairQueueWeight(300))
	require.Equal(t, 4.0, UserFairQueueWeight(1000))
}

func TestWeightedQueueLimit(t *testing.T) {
	require.Equal(t, 1, WeightedQueueLimit(0, 1, 10))
	require.Equal(t, 1, WeightedQueueLimit(1, 1, 10))
	require.Equal(t, 4, WeightedQueueLimit(2, 2, 10))
	require.Equal(t, 8, WeightedQueueLimit(2, 4, 10), "2×4=8，低于 maxWait，不触发上限")
	require.Equal(t, 10, WeightedQueueLimit(5, 4, 10), "5×4=20，超过 maxWait，截断为 10")
	require.Equal(t, 1, WeightedQueueLimit(1, 0.5, 10), "权重低于 1 时至少允许 1 个排队")
}

func TestIsLowPriorityRequest(t *testing.T) {
	require.True(t, IsLowPriorityRequest("low"))
	require.True(t, IsLowPriorityRequest("batch"))
	require.False(t, IsLowPriorityRequest(""))
	require.False(t, IsLowPriorityRequest("high"))
	require.False(t, IsLowPriorityRequest("normal"))
}

func TestLowPriorityCoordinator_WaitsDelay(t *testing.T) {
	l := &lowPriorityCoordinator{maxInFlight: 10, delay: 50 * time.Millisecond}
	start := time.Now()
	ok := l.acquire(context.Background())
	elapsed := time.Since(start)
	require.True(t, ok)
	require.GreaterOrEqual(t, elapsed, 40*time.Millisecond)
}

func TestLowPriorityCoordinator_CanceledContext(t *testing.T) {
	l := &lowPriorityCoordinator{maxInFlight: 10, delay: 5 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	start := time.Now()
	ok := l.acquire(ctx)
	require.False(t, ok)
	require.Less(t, time.Since(start), time.Second)
}

func TestLowPriorityCoordinator_CapInFlight(t *testing.T) {
	l := &lowPriorityCoordinator{maxInFlight: 1, delay: 30 * time.Millisecond}
	ok1 := l.acquire(context.Background())
	require.True(t, ok1)
	// in-flight 释放发生在延时结束后，第二个并发请求应被拒绝。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	ok2 := l.acquire(ctx)
	require.False(t, ok2, "超过并发上限的低优先级请求应被快速拒绝")
}

func TestLowPriorityCoordinator_ZeroDelayPassthrough(t *testing.T) {
	var l *lowPriorityCoordinator
	require.True(t, l.acquire(context.Background()))
	l2 := &lowPriorityCoordinator{}
	require.True(t, l2.acquire(context.Background()))
}
