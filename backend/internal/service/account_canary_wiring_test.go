//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestCanaryWiring_SuccessPromotesStage verifies that ReportResult with success=true
// writes the cached createdAt and calls RecordSuccess on the canary, allowing
// stage promotion when both the success count and time thresholds are met.
func TestCanaryWiring_SuccessPromotesStage(t *testing.T) {
	fakeNow := time.Unix(1_800_000_000, 0)
	c := NewAccountCanaryController()
	c.now = func() time.Time { return fakeNow }

	svc := &OpenAIGatewayService{canary: c}
	stats := newOpenAIAccountRuntimeStats()
	sched := &defaultOpenAIAccountScheduler{service: svc, stats: stats}

	// Account created 1 hour ago — within canaryNewAccountThresholdDays.
	createdAt := fakeNow.Add(-time.Hour)
	sched.accountCreatedAtCache.Store(int64(42), createdAt)

	// Initialize canary state at Pilot stage.
	c.Allow(&Account{ID: 42, CreatedAt: createdAt})
	require.Equal(t, CanaryStagePilot, c.Stage(42))

	// Advance time past the Pilot minimum duration (30 minutes).
	advanced := fakeNow.Add(31 * time.Minute)
	c.now = func() time.Time { return advanced }

	// canaryStageMinRequests[Pilot] = 10. Report exactly 10 successes.
	for i := 0; i < 10; i++ {
		sched.ReportResult(42, true, nil)
	}

	require.Equal(t, CanaryStageSmall, c.Stage(42),
		"10 successes after 31 min should promote Pilot → Small")
}

// TestCanaryWiring_FailureRollsBackStage verifies that SetCanaryController correctly
// wires the canary into RateLimitService, and that RecordFailure decrements the stage.
func TestCanaryWiring_FailureRollsBackStage(t *testing.T) {
	fakeNow := time.Unix(1_800_000_000, 0)
	c := NewAccountCanaryController()
	c.now = func() time.Time { return fakeNow }

	// Promote account 42 to CanaryStageSmall using the public canary API.
	createdAt := fakeNow.Add(-time.Hour)
	c.Allow(&Account{ID: 42, CreatedAt: createdAt})

	advanced := fakeNow.Add(31 * time.Minute)
	c.now = func() time.Time { return advanced }
	for i := 0; i < 10; i++ {
		c.RecordSuccess(42, createdAt)
	}
	require.Equal(t, CanaryStageSmall, c.Stage(42), "precondition: account should be at Small")

	// Wire the canary into a RateLimitService via the setter.
	svc := NewRateLimitService(nil, nil, nil, nil, nil)
	svc.SetCanaryController(c)

	// Simulate the 429 failure path calling RecordFailure.
	svc.canary.RecordFailure(42)

	require.Equal(t, CanaryStagePilot, c.Stage(42),
		"RecordFailure from Small should roll back to Pilot")
}
