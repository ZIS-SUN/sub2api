package handler

import (
	"math/rand/v2"
	"time"
)

// sameAccountRetryJitterDivisor 同账号重试抖动幅度：在基础间隔上额外增加
// [0, base/sameAccountRetryJitterDivisor] 的随机延时（即最多 +25%）。
const sameAccountRetryJitterDivisor = 4

// jitterSameAccountRetryDelay 为同账号重试间隔加入仅向上的随机抖动。
//
// 多个并发请求同时撞上同一上游错误时，确定性的重试间隔会让它们在同一瞬间
// 齐发重试，形成重试风暴。抖动把重试时刻打散。
//
// 只向上抖动：基础值可能是上游/服务层给出的最小重试间隔（SameAccountRetryDelay），
// 不能被缩短；同时保持现有「不短于基础间隔」的行为不变。
func jitterSameAccountRetryDelay(base time.Duration) time.Duration {
	if base <= 0 {
		return base
	}
	spread := base / sameAccountRetryJitterDivisor
	if spread <= 0 {
		return base
	}
	return base + time.Duration(rand.Int64N(int64(spread)+1))
}
