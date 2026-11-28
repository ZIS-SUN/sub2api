//go:build unit

package service

import (
	"testing"
	"time"
)

func TestGroupRateGate_BelowThreshold(t *testing.T) {
	g := NewGroupRateGate(0.5, 10)
	// 1 out of 4 = 25% < 50% threshold
	g.Record(1, false)
	g.Record(1, false)
	g.Record(1, false)
	g.Record(1, true)
	if g.IsThrottled(1) {
		t.Error("below threshold: want false, got true")
	}
}

func TestGroupRateGate_AboveThreshold(t *testing.T) {
	g := NewGroupRateGate(0.5, 10)
	// 3 out of 4 = 75% > 50% threshold
	g.Record(2, true)
	g.Record(2, true)
	g.Record(2, true)
	g.Record(2, false)
	if !g.IsThrottled(2) {
		t.Error("above threshold: want true, got false")
	}
}

func TestGroupRateGate_ExactlyThreshold(t *testing.T) {
	g := NewGroupRateGate(0.5, 10)
	// exactly 50%: ratio >= threshold → throttled
	g.Record(3, true)
	g.Record(3, false)
	if !g.IsThrottled(3) {
		t.Error("at threshold: want true, got false")
	}
}

func TestGroupRateGate_UnknownGroup(t *testing.T) {
	g := NewGroupRateGate(0.5, 10)
	// no records for group 99 → not throttled
	if g.IsThrottled(99) {
		t.Error("unknown group: want false, got true")
	}
}

func TestGroupRateGate_NilSafe(t *testing.T) {
	var g *GroupRateGate
	// nil receiver must not panic
	g.Record(1, true)
	if g.IsThrottled(1) {
		t.Error("nil gate: want false, got true")
	}
}

func TestGroupRateGate_WindowExpiry(t *testing.T) {
	// 1-second window so we can expire quickly
	g := NewGroupRateGate(0.5, 1)
	g.Record(4, true)
	g.Record(4, true)
	if !g.IsThrottled(4) {
		t.Fatal("before expiry: want throttled")
	}
	// sleep past the window
	time.Sleep(1100 * time.Millisecond)
	if g.IsThrottled(4) {
		t.Error("after window expiry: want false (old records gone), got true")
	}
}
