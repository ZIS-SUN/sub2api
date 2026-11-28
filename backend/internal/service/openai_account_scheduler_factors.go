package service

import (
	"time"
)

// openAIAccountAgeMinTrust 新账号最低信任度（CreatedAt < minAgeDays 时使用）
// openAIAccountAgeMaxDays 达到最高信任度所需天数
const (
	openAIAccountAgeMinTrust = 0.3
	openAIAccountAgeMinDays  = 7.0
	openAIAccountAgeMaxDays  = 90.0
)

// openAICooldownRecoveryWindowMinutes 熔断恢复因子从 0 爬到 1 所需时间（分钟）
const openAICooldownRecoveryWindowMinutes = 30.0

// openAIQuotaTimeToCriticalFactor 返回配额紧张度因子（0.0–1.0）。
// 账号无活跃窗口或配额宽裕 → 1.0（满分）
// 预计 <= criticalMinutes 分钟内打满 → 0.0
// 中间段线性插值
//
// 只有 SessionWindowStatus == "active" 且 SessionWindowEnd != nil 时才计算，其余返回 1.0。
func openAIQuotaTimeToCriticalFactor(account *Account, now time.Time, criticalMinutes float64) float64 {
	if account == nil || account.SessionWindowStatus != "active" || account.SessionWindowEnd == nil {
		return 1.0
	}
	remainingSecs := account.SessionWindowEnd.Sub(now).Seconds()
	if remainingSecs <= 0 {
		return 0.0
	}
	headroom := openAIQuotaHeadroomFactor(account, now)
	predictedMinutes := (remainingSecs / 60.0) * headroom
	if predictedMinutes <= 0 {
		return 0.0
	}
	if predictedMinutes >= criticalMinutes*2 {
		return 1.0
	}
	if predictedMinutes <= criticalMinutes {
		return 0.0
	}
	return (predictedMinutes - criticalMinutes) / criticalMinutes
}

// openAIAccountAgeFactor 账号年龄/信任度因子（文档 §3 A_age）。
//
//	账号年龄 < 7 天 → 0.3
//	账号年龄 ≥ 90 天 → 1.0
//	中间段线性插值
//
// 权重 0（默认）时因子仍被计算但乘数为 0，不影响现有调度行为。
func openAIAccountAgeFactor(account *Account, now time.Time) float64 {
	if account == nil {
		return openAIAccountAgeMinTrust
	}
	ageDays := now.Sub(account.CreatedAt).Hours() / 24.0
	if ageDays <= openAIAccountAgeMinDays {
		return openAIAccountAgeMinTrust
	}
	if ageDays >= openAIAccountAgeMaxDays {
		return 1.0
	}
	span := openAIAccountAgeMaxDays - openAIAccountAgeMinDays
	t := (ageDays - openAIAccountAgeMinDays) / span
	return openAIAccountAgeMinTrust + t*(1.0-openAIAccountAgeMinTrust)
}

// openAICooldownRecoveryFactor 距上次熔断的时间衰减因子（文档 §3 C_cooldown）。
//
//	账号从未熔断（RateLimitResetAt == nil）→ 1.0
//	刚刚恢复（now ≈ RateLimitResetAt）       → 0.0
//	恢复后 ≥ openAICooldownRecoveryWindowMinutes 分钟 → 1.0
//	中间段线性插值
//
// 权重 0（默认）时不影响现有调度行为。
func openAICooldownRecoveryFactor(account *Account, now time.Time) float64 {
	if account == nil || account.RateLimitResetAt == nil {
		return 1.0
	}
	resetAt := *account.RateLimitResetAt
	if now.Before(resetAt) {
		// 账号仍在冷却期中（尚未恢复），因子为 0。
		return 0.0
	}
	elapsed := now.Sub(resetAt).Minutes()
	if elapsed >= openAICooldownRecoveryWindowMinutes {
		return 1.0
	}
	return elapsed / openAICooldownRecoveryWindowMinutes
}
