//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type aimdTestClock struct{ t time.Time }

func (c *aimdTestClock) now() time.Time { return c.t }

func newTestAIMD(successesPerIncrease int) (*AccountAIMDController, *aimdTestClock) {
	clock := &aimdTestClock{t: time.Unix(1_800_000_000, 0)}
	c := NewAccountAIMDController(AccountAIMDConfig{SuccessesPerIncrease: successesPerIncrease})
	c.now = clock.now
	return c, clock
}

// completeN 模拟 n 个在当前代次内开始并完成、期间未遇到 429 的请求。
func completeN(c *AccountAIMDController, accountID int64, configured, n int) {
	for i := 0; i < n; i++ {
		token := c.Begin(accountID)
		c.Complete(accountID, token, configured)
	}
}

func TestAIMD_NoStateReturnsConfigured(t *testing.T) {
	c, _ := newTestAIMD(20)
	require.Equal(t, 8, c.EffectiveLimit(1, 8))
}

func TestAIMD_UnlimitedAccountUntouched(t *testing.T) {
	c, _ := newTestAIMD(20)
	c.OnRateLimited(1, 0, time.Minute)
	require.Equal(t, 0, c.EffectiveLimit(1, 0))
	c.OnRateLimited(2, -1, time.Minute)
	require.Equal(t, -1, c.EffectiveLimit(2, -1))
}

func TestAIMD_MultiplicativeDecreaseFloorsAtOne(t *testing.T) {
	c, _ := newTestAIMD(20)
	for _, want := range []int{4, 2, 1, 1} {
		c.OnRateLimited(1, 8, 0)
		require.Equal(t, want, c.EffectiveLimit(1, 8))
	}
}

func TestAIMD_AdditiveIncreaseCapsAtConfiguredAndClearsState(t *testing.T) {
	c, _ := newTestAIMD(3)
	c.OnRateLimited(1, 4, 0) // 4 -> 2
	require.Equal(t, 2, c.EffectiveLimit(1, 4))

	completeN(c, 1, 4, 2)
	require.Equal(t, 2, c.EffectiveLimit(1, 4), "未满 N 次成功不应增加")
	completeN(c, 1, 4, 1)
	require.Equal(t, 3, c.EffectiveLimit(1, 4))
	completeN(c, 1, 4, 3)
	require.Equal(t, 4, c.EffectiveLimit(1, 4))
	require.Zero(t, c.trackedAccounts(), "回到配置上限后应清除状态")

	completeN(c, 1, 4, 10)
	require.Equal(t, 4, c.EffectiveLimit(1, 4), "不得超过配置上限")
}

func TestAIMD_NoIncreaseDuringCooldown(t *testing.T) {
	c, clock := newTestAIMD(2)
	c.OnRateLimited(1, 8, time.Minute) // 8 -> 4，冷却 1 分钟

	completeN(c, 1, 8, 10)
	require.Equal(t, 4, c.EffectiveLimit(1, 8), "冷却期内并发冻结")

	clock.t = clock.t.Add(time.Minute + time.Second)
	completeN(c, 1, 8, 2)
	require.Equal(t, 5, c.EffectiveLimit(1, 8), "冷却结束后从减半值开始爬坡")
}

func TestAIMD_InFlightRequestAcross429IsNotSuccess(t *testing.T) {
	c, _ := newTestAIMD(1)
	c.OnRateLimited(1, 8, 0) // 8 -> 4

	token := c.Begin(1)
	c.OnRateLimited(1, 8, 0) // 4 -> 2，在途请求跨越了这次 429
	c.Complete(1, token, 8)
	require.Equal(t, 2, c.EffectiveLimit(1, 8), "跨越 429 的在途请求不计为成功")

	completeN(c, 1, 8, 1)
	require.Equal(t, 3, c.EffectiveLimit(1, 8))
}

func TestAIMD_ClampedWhenConfiguredLowered(t *testing.T) {
	c, _ := newTestAIMD(20)
	c.OnRateLimited(1, 16, 0) // 16 -> 8
	require.Equal(t, 3, c.EffectiveLimit(1, 3), "管理端调低上限后以配置为准")
}

func TestAIMD_DecreaseUsesCurrentEffectiveLimit(t *testing.T) {
	c, _ := newTestAIMD(20)
	c.OnRateLimited(1, 16, 0) // 16 -> 8
	c.OnRateLimited(1, 3, 0)  // 当前有效值 min(8,3)=3 -> 1
	require.Equal(t, 1, c.EffectiveLimit(1, 3))
}

func TestAIMD_AccountsAreIndependent(t *testing.T) {
	c, _ := newTestAIMD(20)
	c.OnRateLimited(1, 8, time.Minute)
	require.Equal(t, 4, c.EffectiveLimit(1, 8))
	require.Equal(t, 8, c.EffectiveLimit(2, 8))
}

func TestAIMD_NilControllerIsNoop(t *testing.T) {
	var c *AccountAIMDController
	require.Equal(t, 8, c.EffectiveLimit(1, 8))
	token := c.Begin(1)
	c.Complete(1, token, 8)
	c.OnRateLimited(1, 8, time.Minute)
	require.Equal(t, 8, c.EffectiveLimit(1, 8))
}

func TestAIMD_DefaultSuccessesPerIncrease(t *testing.T) {
	c := NewAccountAIMDController(AccountAIMDConfig{})
	require.Equal(t, defaultAIMDSuccessesPerIncrease, c.cfg.SuccessesPerIncrease)
}
