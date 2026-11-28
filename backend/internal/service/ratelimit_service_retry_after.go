package service

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// upstreamRetryAfterCooldown 解析上游 Retry-After（秒数或 HTTP-date），
// 返回钳制到 (0, maxRateLimit429CooldownSeconds] 的冷却时长；0 表示没有有效值。
func upstreamRetryAfterCooldown(headers http.Header, now time.Time) time.Duration {
	if headers == nil {
		return 0
	}
	d := retryAfter(headers, now)
	if d <= 0 {
		return 0
	}
	if limit := time.Duration(maxRateLimit429CooldownSeconds) * time.Second; d > limit {
		return limit
	}
	return d
}

// applyRetryAfterRateLimit 在没有平台专用重置信息时遵从上游显式 Retry-After。
// Retry-After 是上游的明确指令，与平台重置头同级：优先于本地兜底秒数，
// 也不受兜底开关控制（开关只管「完全没有重置信息时」的本地猜测）。
// 返回 true 表示已处理（含持久化失败），调用方不应再走兜底。
func (s *RateLimitService) applyRetryAfterRateLimit(ctx context.Context, account *Account, headers http.Header, reason string) bool {
	if s == nil || account == nil {
		return false
	}
	now := time.Now()
	cooldown := upstreamRetryAfterCooldown(headers, now)
	if cooldown <= 0 {
		return false
	}
	resetAt := now.Add(cooldown)
	s.notifyAccountSchedulingBlocked(account, resetAt, "429_retry_after")
	if err := s.accountRepo.SetRateLimited(ctx, account.ID, resetAt); err != nil {
		slog.Warn("rate_limit_set_failed", "account_id", account.ID, "error", err)
		return true
	}
	slog.Info("rate_limit_429_retry_after_used",
		"account_id", account.ID,
		"platform", account.Platform,
		"reason", reason,
		"cooldown", cooldown.String(),
		"reset_at", resetAt,
	)
	return true
}
