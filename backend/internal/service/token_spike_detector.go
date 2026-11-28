package service

import (
	"sync"
	"time"
)

// TokenSpikeConfig 令牌突增检测配置（§10.1）。
type TokenSpikeConfig struct {
	// WindowMinutes: EMA 更新窗口（分钟），默认 5。
	WindowMinutes int
	// SpikeThreshold: 实际值 / EMA 超过此倍数时认为是突增，默认 5.0。
	SpikeThreshold float64
	// BlockDurationSeconds: 触发后临时限速时长（秒），默认 300。
	BlockDurationSeconds int
}

type tokenSpikeState struct {
	ema          float64
	initialized  bool
	blockedUntil time.Time
}

// TokenSpikeDetector 检测单令牌的用量突增（§10.1）。
// 状态为进程内存，使用指数移动平均（EMA）作为基线。
// nil 实例所有方法为空操作。
type TokenSpikeDetector struct {
	cfg   TokenSpikeConfig
	mu    sync.Mutex
	state map[int64]*tokenSpikeState
	now   func() time.Time
}

// NewTokenSpikeDetector 创建突增检测器，对零值配置应用默认值。
func NewTokenSpikeDetector(cfg TokenSpikeConfig) *TokenSpikeDetector {
	if cfg.WindowMinutes <= 0 {
		cfg.WindowMinutes = 5
	}
	if cfg.SpikeThreshold <= 0 {
		cfg.SpikeThreshold = 5.0
	}
	if cfg.BlockDurationSeconds <= 0 {
		cfg.BlockDurationSeconds = 300
	}
	return &TokenSpikeDetector{
		cfg:   cfg,
		state: make(map[int64]*tokenSpikeState),
		now:   time.Now,
	}
}

// Record 记录 apiKeyID 本次请求的 token 用量。
// 返回 true 表示本次触发了突增检测，调用方可发告警/限速。
func (d *TokenSpikeDetector) Record(apiKeyID int64, tokens int) bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	st, ok := d.state[apiKeyID]
	if !ok {
		st = &tokenSpikeState{}
		d.state[apiKeyID] = st
	}

	// 首次调用：EMA 初始值设为本次 tokens，不触发突增。
	if !st.initialized {
		st.ema = float64(tokens)
		st.initialized = true
		return false
	}

	// alpha = 2 / (windowMinutes + 1)
	alpha := 2.0 / float64(d.cfg.WindowMinutes+1)
	actual := float64(tokens)

	spiked := st.ema > 0 && actual/st.ema > d.cfg.SpikeThreshold

	// EMA 更新（先判断后更新，避免本次极端值立即拉高基线）。
	st.ema = alpha*actual + (1-alpha)*st.ema

	if spiked {
		st.blockedUntil = d.now().Add(time.Duration(d.cfg.BlockDurationSeconds) * time.Second)
	}
	return spiked
}

// IsBlocked 返回 true 表示该令牌当前处于临时限速窗口内。
func (d *TokenSpikeDetector) IsBlocked(apiKeyID int64) bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	st, ok := d.state[apiKeyID]
	if !ok {
		return false
	}
	return d.now().Before(st.blockedUntil)
}
