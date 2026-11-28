//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newCanaryTestClock(t time.Time) *aimdTestClock { return &aimdTestClock{t: t} }

func newAccount(id int64, createdAt time.Time) *Account {
	return &Account{ID: id, CreatedAt: createdAt}
}

func TestCanary_OldAccountAlwaysAllowed(t *testing.T) {
	c := NewAccountCanaryController()
	c.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	now := c.now()
	old := newAccount(1, now.Add(-10*24*time.Hour))
	for i := 0; i < 20; i++ {
		require.True(t, c.Allow(old))
	}
	require.Zero(t, c.trackedCanaryAccounts())
}

func TestCanary_NilIsNoop(t *testing.T) {
	var c *AccountCanaryController
	require.True(t, c.Allow(newAccount(1, time.Now())))
	require.Equal(t, CanaryStageFull, c.Stage(1))
}

func TestCanary_NewAccountStartsAtPilot(t *testing.T) {
	c := NewAccountCanaryController()
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	acct := newAccount(1, now.Add(-1*time.Hour))
	require.Equal(t, CanaryStagePilot, c.Stage(acct.ID))
}

func TestCanary_PilotAllowsRoughly1Percent(t *testing.T) {
	c := NewAccountCanaryController()
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	acct := newAccount(1, now.Add(-1*time.Hour))

	// 强制保持在 pilot 阶段（不记录成功）
	allowed := 0
	const trials = 10000
	for i := 0; i < trials; i++ {
		if c.Allow(acct) {
			allowed++
		}
	}
	// 期望约 1%，允许 0.3%–3% 的统计偏差
	rate := float64(allowed) / float64(trials)
	require.Greater(t, rate, 0.003)
	require.Less(t, rate, 0.03)
}

func TestCanary_PromotesAfterSuccessesAndTime(t *testing.T) {
	c := NewAccountCanaryController()
	base := time.Unix(1_800_000_000, 0)
	now := base
	c.now = func() time.Time { return now }
	acct := newAccount(1, base.Add(-1*time.Hour))

	// 达到 pilot 晋级所需请求数，但时间不够
	for i := int64(0); i < canaryStageMinRequests[CanaryStagePilot]; i++ {
		c.RecordSuccess(acct.ID, acct.CreatedAt)
	}
	require.Equal(t, CanaryStagePilot, c.Stage(acct.ID), "时间未到不应晋级")

	// 推进时间超过观察窗口，再记录一次成功触发晋级
	now = base.Add(canaryStageMinDurations[CanaryStagePilot] + time.Second)
	c.RecordSuccess(acct.ID, acct.CreatedAt)
	require.Equal(t, CanaryStageSmall, c.Stage(acct.ID), "满足条件后应晋级")
}

func TestCanary_RollbackDecreasesStage(t *testing.T) {
	c := NewAccountCanaryController()
	base := time.Unix(1_800_000_000, 0)
	now := base
	c.now = func() time.Time { return now }
	acct := newAccount(1, base.Add(-1*time.Hour))

	// 强制晋级到 CanaryStageMiddle
	c.mu.Lock()
	st := c.getOrInitState(acct.ID, now)
	st.stage = CanaryStageMiddle
	c.mu.Unlock()

	c.RecordFailure(acct.ID)
	require.Equal(t, CanaryStageSmall, c.Stage(acct.ID), "回滚后退一阶")
}

func TestCanary_RollbackStaysAtPilot(t *testing.T) {
	c := NewAccountCanaryController()
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	acct := newAccount(1, now.Add(-1*time.Hour))

	c.RecordFailure(acct.ID) // pilot 阶段回滚不能低于 0
	require.Equal(t, CanaryStagePilot, c.Stage(acct.ID))
}

func TestCanary_RolledBackBlocksPromotion(t *testing.T) {
	c := NewAccountCanaryController()
	base := time.Unix(1_800_000_000, 0)
	now := base
	c.now = func() time.Time { return now }
	acct := newAccount(1, base.Add(-1*time.Hour))

	c.RecordFailure(acct.ID) // 触发回滚标记

	// 即使记录足够多成功次数 + 时间也不晋级
	now = base.Add(canaryStageMinDurations[CanaryStagePilot] + time.Hour)
	for i := int64(0); i < canaryStageMinRequests[CanaryStagePilot]*10; i++ {
		c.RecordSuccess(acct.ID, acct.CreatedAt)
	}
	require.Equal(t, CanaryStagePilot, c.Stage(acct.ID), "回滚标记未清除不应晋级")

	c.ClearRolledBack(acct.ID)
	// 回滚重置了 stageEntryAt，需要先推进时间过观察窗口，再积累成功次数。
	now = base.Add(canaryStageMinDurations[CanaryStagePilot]*3 + time.Hour)
	for i := int64(0); i < canaryStageMinRequests[CanaryStagePilot]; i++ {
		c.RecordSuccess(acct.ID, acct.CreatedAt)
	}
	require.Equal(t, CanaryStageSmall, c.Stage(acct.ID), "清除回滚后应晋级")
}

func TestCanary_GraduatedAccountNotTracked(t *testing.T) {
	c := NewAccountCanaryController()
	base := time.Unix(1_800_000_000, 0)
	now := base
	c.now = func() time.Time { return now }
	acct := newAccount(1, base.Add(-1*time.Hour))

	// 强制毕业
	c.mu.Lock()
	st := c.getOrInitState(acct.ID, now)
	st.stage = CanaryStageFull
	c.mu.Unlock()

	require.True(t, c.Allow(acct))
}
