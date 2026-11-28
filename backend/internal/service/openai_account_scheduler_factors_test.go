//go:build unit

package service

import (
	"testing"
	"time"
)

// helper: account with active session window
func makeQuotaAccount(endOffset time.Duration) *Account {
	now := time.Now()
	end := now.Add(endOffset)
	return &Account{
		SessionWindowStatus: "active",
		SessionWindowEnd:    &end,
	}
}

func TestOpenAIQuotaTimeToCritical_NoActiveWindow(t *testing.T) {
	now := time.Now()

	// nil account
	if got := openAIQuotaTimeToCriticalFactor(nil, now, 15); got != 1.0 {
		t.Errorf("nil account: want 1.0, got %v", got)
	}

	// status not active
	end := now.Add(60 * time.Minute)
	a := &Account{SessionWindowStatus: "inactive", SessionWindowEnd: &end}
	if got := openAIQuotaTimeToCriticalFactor(a, now, 15); got != 1.0 {
		t.Errorf("inactive status: want 1.0, got %v", got)
	}

	// nil SessionWindowEnd with active status
	b := &Account{SessionWindowStatus: "active", SessionWindowEnd: nil}
	if got := openAIQuotaTimeToCriticalFactor(b, now, 15); got != 1.0 {
		t.Errorf("nil end: want 1.0, got %v", got)
	}
}

func TestOpenAIQuotaTimeToCritical_AmpleWindow(t *testing.T) {
	now := time.Now()
	// 60 min remaining, neutral headroom 0.5 → predicted = 30 min >= criticalMinutes*2 (30) → 1.0
	a := makeQuotaAccount(60 * time.Minute)
	if got := openAIQuotaTimeToCriticalFactor(a, now, 15); got != 1.0 {
		t.Errorf("ample window: want 1.0, got %v", got)
	}
}

func TestOpenAIQuotaTimeToCritical_Critical(t *testing.T) {
	now := time.Now()
	// 10 min remaining, neutral headroom 0.5 → predicted = 5 min < criticalMinutes (15) → 0.0
	a := makeQuotaAccount(10 * time.Minute)
	if got := openAIQuotaTimeToCriticalFactor(a, now, 15); got != 0.0 {
		t.Errorf("critical: want 0.0, got %v", got)
	}
}

func TestOpenAIQuotaTimeToCritical_ExpiredWindow(t *testing.T) {
	now := time.Now()
	// window already ended → remainingSecs <= 0 → 0.0
	a := makeQuotaAccount(-5 * time.Minute)
	if got := openAIQuotaTimeToCriticalFactor(a, now, 15); got != 0.0 {
		t.Errorf("expired window: want 0.0, got %v", got)
	}
}

func TestOpenAIQuotaTimeToCritical_MidRange(t *testing.T) {
	now := time.Now()
	// 50 min remaining, neutral headroom 0.5 → predicted = 25 min
	// criticalMinutes=15, range=[15,30]: (25-15)/15 = 0.667
	a := makeQuotaAccount(50 * time.Minute)
	got := openAIQuotaTimeToCriticalFactor(a, now, 15)
	if got <= 0.0 || got >= 1.0 {
		t.Errorf("mid range: want (0,1), got %v", got)
	}
	const want = (25.0 - 15.0) / 15.0
	if diff := got - want; diff < -0.01 || diff > 0.01 {
		t.Errorf("mid range: want ~%.4f, got %.4f", want, got)
	}
}
