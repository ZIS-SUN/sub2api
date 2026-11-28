package service

import (
	"context"
	"sync"
	"time"
)

// UserFairQueueWeight 返回用户的公平调度权重（文档 §6.2 WFQ）。
//
// 权重来源：用户级 RPM 配额（RPMLimit）。RPM 越高说明管理端给该用户的
// 配额越大，排队时应获得更深的等待队列上限，避免低配额用户的小突发
// 占满账号池等待队列。
//
// 返回值恒 >= 1；RPMLimit <= 0（不限）时返回 1，保持原有行为。
func UserFairQueueWeight(rpmLimit int) float64 {
	if rpmLimit <= 0 {
		return 1
	}
	switch {
	case rpmLimit >= 300:
		return 4
	case rpmLimit >= 120:
		return 3
	case rpmLimit >= 60:
		return 2
	default:
		return 1
	}
}

// WeightedQueueLimit 基于用户并发上限与公平权重计算排队长度上限。
// 单用户突发不能占满整个账号池：上限随权重增大，但不超过 maxWait。
func WeightedQueueLimit(userConcurrency int, weight float64, maxWait int) int {
	if userConcurrency <= 0 {
		userConcurrency = 1
	}
	if maxWait <= 0 {
		maxWait = 1
	}
	limit := int(float64(userConcurrency) * weight)
	if limit < 1 {
		limit = 1
	}
	if limit > maxWait {
		limit = maxWait
	}
	return limit
}

// lowPriorityCoordinator 低优先级请求的准入延时（文档 §5.4）。
// Q2 类（批量评测、数据处理）请求进入 failover 前先等待，
// 让 Q0/Q1 在线流量优先获得账号槽位。
type lowPriorityCoordinator struct {
	mu       sync.Mutex
	inFlight int
	maxInFlight int
	delay    time.Duration
}

// LowPriorityDelay 低优先级请求应等待的延时。
func (l *lowPriorityCoordinator) acquire(ctx context.Context) bool {
	if l == nil || l.delay <= 0 {
		return true
	}
	l.mu.Lock()
	if l.maxInFlight > 0 && l.inFlight >= l.maxInFlight {
		l.mu.Unlock()
		return false
	}
	l.inFlight++
	l.mu.Unlock()

	timer := time.NewTimer(l.delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		l.release()
		return false
	case <-timer.C:
		l.release()
		return true
	}
}

func (l *lowPriorityCoordinator) release() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.inFlight > 0 {
		l.inFlight--
	}
	l.mu.Unlock()
}

// RequestPriority 从请求头解析优先级标记。
// "low" → Q2（可排队、可延迟）；空 → 默认 Q1。
const RequestPriorityHeader = "X-Sub2API-Priority"

func IsLowPriorityRequest(priorityHeader string) bool {
	return priorityHeader == "low" || priorityHeader == "batch"
}
