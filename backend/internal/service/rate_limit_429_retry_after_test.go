//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// newRetryAfterTestService 构造一个兜底冷却配置为 fallbackSeconds 的限流服务。
func newRetryAfterTestService(t *testing.T, enabled bool, fallbackSeconds int) (*RateLimitService, *rateLimit429AccountRepoStub) {
	t.Helper()
	accountRepo := &rateLimit429AccountRepoStub{}
	settingRepo := newMockSettingRepo()
	data, err := json.Marshal(RateLimit429CooldownSettings{Enabled: enabled, CooldownSeconds: fallbackSeconds})
	require.NoError(t, err)
	settingRepo.data[SettingKeyRateLimit429CooldownSettings] = string(data)

	svc := NewRateLimitService(accountRepo, nil, &config.Config{}, nil, nil)
	svc.SetSettingService(NewSettingService(settingRepo, &config.Config{}))
	return svc, accountRepo
}

func requireResetAround(t *testing.T, got, before, after time.Time, d time.Duration) {
	t.Helper()
	require.False(t, got.Before(before.Add(d)), "reset %v earlier than expected %v", got, before.Add(d))
	require.False(t, got.After(after.Add(d)), "reset %v later than expected %v", got, after.Add(d))
}

func retryAfterHeader(value string) http.Header {
	h := http.Header{}
	h.Set("Retry-After", value)
	return h
}

const geminiNoResetBody = `{"error":{"message":"slow down"}}`

func TestHandle429_RetryAfterSecondsOverridesLongerFallback(t *testing.T) {
	svc, repo := newRetryAfterTestService(t, true, 12)
	account := &Account{ID: 101, Platform: PlatformGemini, Type: AccountTypeAPIKey}

	before := time.Now()
	svc.handle429(context.Background(), account, retryAfterHeader("90"), []byte(geminiNoResetBody))
	after := time.Now()

	require.Equal(t, 1, repo.rateLimitCalls)
	require.Equal(t, int64(101), repo.lastRateLimitID)
	requireResetAround(t, repo.lastRateLimitReset, before, after, 90*time.Second)
}

func TestHandle429_RetryAfterShorterThanFallbackIsHonored(t *testing.T) {
	svc, repo := newRetryAfterTestService(t, true, 12)
	account := &Account{ID: 102, Platform: PlatformGemini, Type: AccountTypeAPIKey}

	before := time.Now()
	svc.handle429(context.Background(), account, retryAfterHeader("3"), []byte(geminiNoResetBody))
	after := time.Now()

	require.Equal(t, 1, repo.rateLimitCalls)
	requireResetAround(t, repo.lastRateLimitReset, before, after, 3*time.Second)
}

func TestHandle429_RetryAfterHTTPDate(t *testing.T) {
	svc, repo := newRetryAfterTestService(t, true, 12)
	account := &Account{ID: 103, Platform: PlatformGemini, Type: AccountTypeAPIKey}

	// HTTP-date 只有秒级精度，给 ±2s 容差。
	target := time.Now().Add(120 * time.Second).UTC().Truncate(time.Second)
	svc.handle429(context.Background(), account, retryAfterHeader(target.Format(http.TimeFormat)), []byte(geminiNoResetBody))

	require.Equal(t, 1, repo.rateLimitCalls)
	require.WithinDuration(t, target, repo.lastRateLimitReset, 2*time.Second)
}

func TestHandle429_RetryAfterClampedToMaxCooldown(t *testing.T) {
	svc, repo := newRetryAfterTestService(t, true, 12)
	account := &Account{ID: 104, Platform: PlatformGemini, Type: AccountTypeAPIKey}

	before := time.Now()
	svc.handle429(context.Background(), account, retryAfterHeader("999999"), []byte(geminiNoResetBody))
	after := time.Now()

	require.Equal(t, 1, repo.rateLimitCalls)
	requireResetAround(t, repo.lastRateLimitReset, before, after, time.Duration(maxRateLimit429CooldownSeconds)*time.Second)
}

// 兜底开关只控制「没有任何重置信息时」的本地猜测；上游显式 Retry-After
// 与其他平台重置头一样属于明确指令，开关关闭时仍应遵从。
func TestHandle429_RetryAfterHonoredWhenFallbackDisabled(t *testing.T) {
	svc, repo := newRetryAfterTestService(t, false, 12)
	account := &Account{ID: 105, Platform: PlatformGemini, Type: AccountTypeAPIKey}

	before := time.Now()
	svc.handle429(context.Background(), account, retryAfterHeader("30"), []byte(geminiNoResetBody))
	after := time.Now()

	require.Equal(t, 1, repo.rateLimitCalls)
	requireResetAround(t, repo.lastRateLimitReset, before, after, 30*time.Second)
}

func TestHandle429_InvalidRetryAfterFallsBackToConfiguredSeconds(t *testing.T) {
	for _, value := range []string{"abc", "0", "-5"} {
		t.Run(value, func(t *testing.T) {
			svc, repo := newRetryAfterTestService(t, true, 12)
			account := &Account{ID: 106, Platform: PlatformGemini, Type: AccountTypeAPIKey}

			before := time.Now()
			svc.handle429(context.Background(), account, retryAfterHeader(value), []byte(geminiNoResetBody))
			after := time.Now()

			require.Equal(t, 1, repo.rateLimitCalls)
			requireResetAround(t, repo.lastRateLimitReset, before, after, 12*time.Second)
		})
	}
}

func TestHandle429_InvalidRetryAfterWithFallbackDisabledSkipsMark(t *testing.T) {
	svc, repo := newRetryAfterTestService(t, false, 12)
	account := &Account{ID: 107, Platform: PlatformGemini, Type: AccountTypeAPIKey}

	svc.handle429(context.Background(), account, retryAfterHeader("abc"), []byte(geminiNoResetBody))

	require.Zero(t, repo.rateLimitCalls)
}

func TestHandle429_AnthropicNoWindowHeadersUsesRetryAfter(t *testing.T) {
	svc, repo := newRetryAfterTestService(t, true, 12)
	account := &Account{ID: 108, Platform: PlatformAnthropic, Type: AccountTypeOAuth}

	before := time.Now()
	svc.handle429(context.Background(), account, retryAfterHeader("45"), []byte(`{"error":{"type":"rate_limit_error","message":"Extra usage required"}}`))
	after := time.Now()

	require.Equal(t, 1, repo.rateLimitCalls)
	requireResetAround(t, repo.lastRateLimitReset, before, after, 45*time.Second)
}
