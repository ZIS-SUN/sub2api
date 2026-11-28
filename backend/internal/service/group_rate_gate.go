package service

import (
	"sync"
	"time"
)

// GroupRateGate 追踪分组的上游 429 比例。
// 当分组 429 比例超过阈值时，对该分组的 AIMD 控制器发出乘性减信号。
// 状态为进程内存，使用滑动窗口（windowSeconds 短窗口）。
// nil 实例所有方法为空操作。
type GroupRateGate struct {
	mu            sync.Mutex
	threshold     float64
	windowSeconds int
	groups        map[int64]*groupRateWindow
}

type groupRateEvent struct {
	ts   time.Time
	is429 bool
}

type groupRateWindow struct {
	events []groupRateEvent
}

// NewGroupRateGate 创建 GroupRateGate。threshold 为触发降速的 429 占比（0–1），windowSeconds 为滑动窗口秒数。
func NewGroupRateGate(threshold float64, windowSeconds int) *GroupRateGate {
	return &GroupRateGate{
		threshold:     threshold,
		windowSeconds: windowSeconds,
		groups:        make(map[int64]*groupRateWindow),
	}
}

// Record 记录一次请求结果。is429=true 表示上游返回了 429。
func (g *GroupRateGate) Record(groupID int64, is429 bool) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	w := g.groups[groupID]
	if w == nil {
		w = &groupRateWindow{}
		g.groups[groupID] = w
	}
	w.events = append(w.events, groupRateEvent{ts: time.Now(), is429: is429})
}

// IsThrottled 返回 true 表示该分组最近 429 比例超阈值，调度器应降低权重或拒绝新请求。
func (g *GroupRateGate) IsThrottled(groupID int64) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	w := g.groups[groupID]
	if w == nil {
		return false
	}
	cutoff := time.Now().Add(-time.Duration(g.windowSeconds) * time.Second)
	var total, count429 int
	fresh := w.events[:0]
	for _, e := range w.events {
		if e.ts.Before(cutoff) {
			continue
		}
		fresh = append(fresh, e)
		total++
		if e.is429 {
			count429++
		}
	}
	w.events = fresh
	if total == 0 {
		return false
	}
	return float64(count429)/float64(total) >= g.threshold
}
