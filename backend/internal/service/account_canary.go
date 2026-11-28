package service

import (
	"math/rand/v2"
	"sync"
	"time"
)

// canaryStageTrafficRates 每阶段流量比例（0.0–1.0）
var canaryStageTrafficRates = []float64{0.01, 0.05, 0.20, 0.50, 1.0}

// canaryStageMinRequests 每阶段晋级所需的最少成功请求数
var canaryStageMinRequests = []int64{10, 50, 200, 500, 0}

// canaryStageMinDuration 每阶段最短观察时间
var canaryStageMinDurations = []time.Duration{
	30 * time.Minute,
	1 * time.Hour,
	2 * time.Hour,
	4 * time.Hour,
	0,
}

// canaryNewAccountThresholdDays 账号创建后多少天内视为"新账号"，需要灰度放量。
const canaryNewAccountThresholdDays = 3

// AccountCanaryStage 放量阶段。
type AccountCanaryStage int

const (
	CanaryStagePilot    AccountCanaryStage = 0 // 金丝雀 1%
	CanaryStageSmall    AccountCanaryStage = 1 // 小流量 5%
	CanaryStageMiddle   AccountCanaryStage = 2 // 中流量 20%
	CanaryStageHalf     AccountCanaryStage = 3 // 半量 50%
	CanaryStageFull     AccountCanaryStage = 4 // 全量（已毕业，清除状态）
)

type canaryAccountState struct {
	stage        AccountCanaryStage
	stageEntryAt time.Time
	successes    int64 // 本阶段成功请求数
	rolledBack   bool
}

// AccountCanaryController 账号灰度放量控制器（文档 §4）。
//
//   - 账号 CreatedAt 在 canaryNewAccountThresholdDays 天内会进入灰度流程；
//   - 老账号和已毕业账号零开销直接通过；
//   - nil 控制器所有方法是空操作，所有账号直接通过（开关关闭时保持原行为）。
type AccountCanaryController struct {
	mu     sync.Mutex
	states map[int64]*canaryAccountState
	now    func() time.Time
}

// NewAccountCanaryController 创建灰度放量控制器。
func NewAccountCanaryController() *AccountCanaryController {
	return &AccountCanaryController{
		states: make(map[int64]*canaryAccountState),
		now:    time.Now,
	}
}

// Allow 决定账号是否纳入本次选号池。
// 老账号或已毕业账号始终返回 true；金丝雀账号按当前阶段概率随机决定。
func (c *AccountCanaryController) Allow(account *Account) bool {
	if c == nil || account == nil {
		return true
	}
	now := c.now()

	// 超过阈值天数的账号无需灰度
	if now.Sub(account.CreatedAt).Hours()/24 > canaryNewAccountThresholdDays {
		return true
	}

	c.mu.Lock()
	st := c.getOrInitState(account.ID, now)
	if st.stage >= CanaryStageFull {
		c.mu.Unlock()
		return true
	}
	rate := canaryStageTrafficRates[st.stage]
	c.mu.Unlock()

	return rand.Float64() < rate
}

// RecordSuccess 记录一次成功请求，条件满足时自动晋级。
func (c *AccountCanaryController) RecordSuccess(accountID int64, createdAt time.Time) {
	if c == nil {
		return
	}
	now := c.now()
	if now.Sub(createdAt).Hours()/24 > canaryNewAccountThresholdDays {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.getOrInitState(accountID, now)
	if st.stage >= CanaryStageFull || st.rolledBack {
		return
	}
	st.successes++
	c.tryPromote(st, now)
}

// RecordFailure 触发回滚：429率超基线、出现 403、或延迟恶化时调用。
// 回滚将阶段退回到 CanaryStagePilot 并重置计数。
func (c *AccountCanaryController) RecordFailure(accountID int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	st, ok := c.states[accountID]
	if !ok || st.stage >= CanaryStageFull {
		return
	}
	if st.stage > CanaryStagePilot {
		st.stage--
	}
	st.stageEntryAt = c.now()
	st.successes = 0
	st.rolledBack = true
}

// ClearRolledBack 清除回滚标记（下次重新尝试晋级）。
func (c *AccountCanaryController) ClearRolledBack(accountID int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if st, ok := c.states[accountID]; ok {
		st.rolledBack = false
	}
}

// Stage 返回账号当前阶段（供观测/日志使用）。
func (c *AccountCanaryController) Stage(accountID int64) AccountCanaryStage {
	if c == nil {
		return CanaryStageFull
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if st, ok := c.states[accountID]; ok {
		return st.stage
	}
	return CanaryStagePilot
}

// getOrInitState 获取或初始化账号状态（调用方持锁）。
func (c *AccountCanaryController) getOrInitState(accountID int64, now time.Time) *canaryAccountState {
	if st, ok := c.states[accountID]; ok {
		return st
	}
	st := &canaryAccountState{
		stage:        CanaryStagePilot,
		stageEntryAt: now,
	}
	c.states[accountID] = st
	return st
}

// tryPromote 在条件满足时晋级（调用方持锁）。
func (c *AccountCanaryController) tryPromote(st *canaryAccountState, now time.Time) {
	if st.stage >= CanaryStageFull {
		return
	}
	minReqs := canaryStageMinRequests[st.stage]
	minDur := canaryStageMinDurations[st.stage]
	if st.successes < minReqs {
		return
	}
	if now.Sub(st.stageEntryAt) < minDur {
		return
	}
	st.stage++
	st.stageEntryAt = now
	st.successes = 0
}

// trackedCanaryAccounts 返回当前处于灰度状态的账号数（测试/观测用）。
func (c *AccountCanaryController) trackedCanaryAccounts() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.states)
}
