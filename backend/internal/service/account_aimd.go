package service

import (
	"sync"
	"time"
)

// defaultAIMDSuccessesPerIncrease 每连续成功多少个请求，有效并发 +1。
const defaultAIMDSuccessesPerIncrease = 20

// AccountAIMDConfig AIMD 自适应并发配置。
type AccountAIMDConfig struct {
	// SuccessesPerIncrease 加性增步长所需的连续成功请求数；<=0 使用默认值。
	SuccessesPerIncrease int
}

type aimdAccountState struct {
	limit         int       // 当前有效并发上限（< 配置上限时才有意义）
	successes     int       // 自上次增减以来的连续成功数
	cooldownUntil time.Time // 冷却截止：此前并发冻结，不做加性增
	generation    uint64    // 最近一次 429 的代次；跨越 429 的在途请求不计为成功
}

// AccountAIMDController 按账号做 AIMD（加性增、乘性减）自适应并发控制：
//   - 收到 429：有效并发 ×0.5（最小 1），Retry-After 期间冻结；
//   - 冷却结束后每连续成功 N 个请求 +1，回到配置上限即清除状态。
//
// 只在管理端配置了正数并发上限的账号上生效；未限流的账号零开销。
// 状态为进程内存，多实例部署时各实例独立收敛（每个实例都会各自收到 429）。
// nil 控制器的所有方法都是空操作，用于功能开关关闭时保持原行为。
type AccountAIMDController struct {
	cfg AccountAIMDConfig
	now func() time.Time

	mu     sync.Mutex
	seq    uint64
	states map[int64]*aimdAccountState
}

// NewAccountAIMDController 创建 AIMD 控制器。
func NewAccountAIMDController(cfg AccountAIMDConfig) *AccountAIMDController {
	if cfg.SuccessesPerIncrease <= 0 {
		cfg.SuccessesPerIncrease = defaultAIMDSuccessesPerIncrease
	}
	return &AccountAIMDController{
		cfg:    cfg,
		now:    time.Now,
		states: make(map[int64]*aimdAccountState),
	}
}

// EffectiveLimit 返回账号当前的有效并发上限，永远不超过配置值。
func (c *AccountAIMDController) EffectiveLimit(accountID int64, configured int) int {
	if c == nil || configured <= 0 {
		return configured
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.states[accountID]
	if st == nil || st.limit >= configured {
		return configured
	}
	return st.limit
}

// Begin 在取得槽位时调用，返回本请求的代次令牌，供 Complete 判断是否跨越了 429。
func (c *AccountAIMDController) Begin(accountID int64) uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if st := c.states[accountID]; st != nil {
		return st.generation
	}
	return 0
}

// Complete 在释放槽位时调用：请求期间账号未再收到 429 即计一次成功。
func (c *AccountAIMDController) Complete(accountID int64, token uint64, configured int) {
	if c == nil || configured <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.states[accountID]
	if st == nil || token != st.generation {
		return
	}
	if c.now().Before(st.cooldownUntil) {
		return
	}
	st.successes++
	if st.successes >= c.cfg.SuccessesPerIncrease {
		st.successes = 0
		st.limit++
	}
	if st.limit >= configured {
		delete(c.states, accountID)
	}
}

// OnRateLimited 在账号收到上游 429 时调用：有效并发减半（最小 1），
// cooldown > 0 时在该时长内冻结并发、不做加性增。
func (c *AccountAIMDController) OnRateLimited(accountID int64, configured int, cooldown time.Duration) {
	if c == nil || configured <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.states[accountID]
	current := configured
	if st != nil && st.limit < configured {
		current = st.limit
	}
	next := current / 2
	if next < 1 {
		next = 1
	}
	if st == nil {
		st = &aimdAccountState{}
		c.states[accountID] = st
	}
	c.seq++
	st.limit = next
	st.successes = 0
	st.generation = c.seq
	if cooldown > 0 {
		if until := c.now().Add(cooldown); until.After(st.cooldownUntil) {
			st.cooldownUntil = until
		}
	}
}

// trackedAccounts 返回当前处于降速状态的账号数（测试/观测用）。
func (c *AccountAIMDController) trackedAccounts() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.states)
}
