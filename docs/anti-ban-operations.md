# Sub2API 防封机制运营手册

> 版本：v0.2.25-antiblock  
> 配套文档：《Sub2 中转台子进阶运营手册（系统工程篇）》

本文档描述 v0.2.25 新增的 12 项防封/稳定性优化的**配置方法、工作原理和上线建议**。所有功能开关默认关闭，存量行为不变，可逐项灰度开启。

---

## 目录

1. [AIMD 自适应并发](#1-aimd-自适应并发)
2. [组级 429 降速门](#2-组级-429-降速门)
3. [上游 Retry-After 遵从](#3-上游-retry-after-遵从)
4. [账号健康评分新因子](#4-账号健康评分新因子)
5. [配额预测调度权重](#5-配额预测调度权重)
6. [新账号灰度放量](#6-新账号灰度放量)
7. [语义缓存](#7-语义缓存)
8. [请求并发去重](#8-请求并发去重)
9. [低优先级请求队列](#9-低优先级请求队列)
10. [WFQ 加权公平排队](#10-wfq-加权公平排队)
11. [同账号重试抖动](#11-同账号重试抖动)
12. [令牌突增检测](#12-令牌突增检测)

---

## 1. AIMD 自适应并发

**原理**：把每个账号的并发上限看作一条网络链路，429 是拥塞通知。
- 收到 429：有效并发 ×0.5，最小 1；Retry-After 存在时在该时长内冻结，不做加性增
- 冷却结束后：每连续成功 N 个请求（默认 20）+1，回到管理端配置上限即清除状态
- 只作用于管理端配置了正数并发上限的账号；并发配置 ≤0（不限）的账号不受影响

**配置**：

```yaml
gateway:
  account_aimd:
    enabled: true               # 默认 false
    successes_per_increase: 20  # 每连续成功多少次 +1 并发，默认 20
```

**效果**：新号自动慢启动，热门账号自动在当前时刻的真实天花板附近运行，不再需要手动调并发。

---

## 2. 组级 429 降速门

**原理**：当一个分组内的账号整体 429 比例超过阈值时，对该分组的所有候选账号评分统一施加惩罚系数，让调度器把流量优先导向其他分组。

- 使用 10 秒滑动窗口统计每个 groupID 的 429 比例
- 超过阈值（默认 50%）时，该组所有候选评分乘以 0.5 惩罚
- 无需配置，随 AIMD 一起启用；阈值和窗口长度在 `ProvideRateLimitService` 里写死

**效果**：单分组批量 429 时不会等账号逐个触发 AIMD，整组立即降速，防止 failover 预算被批量消耗。

---

## 3. 上游 Retry-After 遵从

**原理**：通用 429 兜底分支现在会先解析上游响应头里的 `Retry-After`（整数秒或 HTTP-date 格式），有效时用它作为冷却时长。

- 优先于管理端配置的兜底秒数
- 不受"兜底开关"控制（上游的明确指令，与平台专用重置头同级）
- 上限 7200 秒，无效值回落到原兜底逻辑

**无需配置**，升级即生效。管理端"429 兜底冷却"设置页面仍然有效，只是优先级低于上游 `Retry-After`。

---

## 4. 账号健康评分新因子

**原理**：在 OpenAI 高级调度器的评分公式里新增两个因子：

| 因子 | 含义 | 计算方式 |
|------|------|----------|
| `account_age` | 账号年龄/信任度 | 创建 < 7 天 → 0.3，≥ 90 天 → 1.0，中间线性插值 |
| `cooldown_recovery` | 距上次熔断恢复程度 | 刚恢复 → 0，恢复后 ≥ 30 分钟 → 1.0，中间线性 |

**配置**（管理端「OpenAI 高级调度」设置页在线调整，无需重启）：

```yaml
gateway:
  openai_ws:
    scheduler_score_weights:
      account_age: 0.0        # 默认 0（关闭）；建议先设 0.2 观察
      cooldown_recovery: 0.0  # 默认 0（关闭）；建议先设 0.15 观察
```

---

## 5. 配额预测调度权重

**原理**：根据当前活跃配额窗口的剩余时间 × 剩余配额比例，预测账号可用分钟数。预计 ≤15 分钟内打满配额的账号提前降权，不等 429 才切换。

| 预计可用时间 | 因子值 |
|--------------|--------|
| ≤ 15 分钟 | 0.0（满惩罚） |
| ≥ 30 分钟 | 1.0（满分） |
| 中间段 | 线性插值 |

**配置**（管理端在线调整）：

```yaml
gateway:
  openai_ws:
    scheduler_score_weights:
      quota_prediction: 0.0   # 默认 0（关闭）；建议先设 0.3 观察
```

---

## 6. 新账号灰度放量

**原理**：创建 3 天内的账号按阶梯比例纳入选号候选池，通过条件驱动晋级，异常触发自动回滚。

| 阶段 | 流量比例 | 晋级条件 |
|------|----------|----------|
| 金丝雀 | 1% | ≥10 次成功 + 观察 ≥30 分钟 |
| 小流量 | 5% | ≥50 次成功 + 1 小时 |
| 中流量 | 20% | ≥200 次成功 + 2 小时 |
| 半量 | 50% | ≥500 次成功 + 4 小时 |
| 全量 | 100% | 毕业，清除状态 |

回滚：收到 429/403 时退回上一阶段，清除回滚标记后重新爬坡。

**配置**：

```yaml
gateway:
  account_canary:
    enabled: true   # 默认 false
```

---

## 7. 语义缓存

**原理**：对非流式、无 tool_use、无 session 的请求规范化哈希（JSON 字段排序去重），命中进程内 TTL 缓存直接返回，零上游调用。按 `groupID:apiKeyID` 隔离，不会跨用户命中。

**适用场景**：翻译、解释、知识问答等幂等性高的请求，命中率可达 30–60%。

**配置**：

```yaml
gateway:
  semantic_cache:
    enabled: true      # 默认 false
    ttl_seconds: 60    # 缓存存活时间，默认 60 秒
    max_items: 2000    # 最大条目数，超出随机淘汰
```

**注意**：只缓存不含工具调用、不含会话上下文的请求。时效敏感、个性化请求不会被缓存。

---

## 8. 请求并发去重

**原理**：同一账号 + 相同请求体同时发起的 Grok native search 只打一次上游，结果共享给所有等待者（singleflight 模式）。防止客户端并发 bug 或重试风暴把相同请求重复打到上游。

**配置**：

```yaml
gateway:
  request_dedup:
    enabled: true   # 默认 false
```

---

## 9. 低优先级请求队列

**原理**：携带 `X-Sub2API-Priority: low` 或 `X-Sub2API-Priority: batch` 请求头的请求在进入 failover 循环前先等待指定延时，让 Q0/Q1 在线流量优先占据账号槽位。超过 `max_in_flight` 时直接返回 503，不无限堆积。

**配置**：

```yaml
gateway:
  low_priority:
    delay_ms: 500      # 低优先级请求等待时间（毫秒），0 表示关闭
    max_in_flight: 50  # 允许同时在等待的低优先级请求数
```

**客户端用法**：

```
X-Sub2API-Priority: low   # 或 batch
```

---

## 10. WFQ 加权公平排队

**原理**：用户 RPM 配额决定排队深度。高配额用户的等待队列上限更大，单用户突发不能因低 RPM 限制而占满整个账号池队列。

| 用户 RPMLimit | 调度权重 |
|---------------|----------|
| 未设置 / 0 | 1（原有行为） |
| < 60 | 1 |
| 60–119 | 2 |
| 120–299 | 3 |
| ≥ 300 | 4 |

**无需配置**，升级即生效。权重只影响排队深度，不影响并发上限本身。

---

## 11. 同账号重试抖动

**原理**：同账号重试间隔在基础值上加 [0, base/4] 的随机上抖（最多 +25%）。防止多个并发请求同时撞上同一错误后在同一瞬间齐发重试，形成重试风暴。

**无需配置**，升级即生效。基础退避逻辑不变，原有计时断言（≥400ms、<2s）仍在范围内。

---

## 12. 令牌突增检测

**原理**：用 EMA（指数移动平均）维护每个 API Key 的用量基线。当实际用量超过基线 N 倍时触发告警日志，`IsTokenSpikeBlocked` 可用于入口限速（当前只记录，不阻断）。

**配置**：

```yaml
gateway:
  token_spike:
    enabled: true               # 默认 false
    window_minutes: 5           # EMA 更新窗口（分钟）
    spike_threshold: 5.0        # 实际值/EMA 超过此倍数触发
    block_duration_seconds: 300 # 触发后临时限速时长（秒）
```

触发时日志：`WARN token_spike_detected api_key_id=xxx tokens=xxx`

---

## 推荐上线顺序

建议分三批开启，每批观察 24 小时确认无异常：

**第一批（低风险，收益直接）**：

```yaml
gateway:
  semantic_cache:
    enabled: true
    ttl_seconds: 60
    max_items: 2000
  low_priority:
    delay_ms: 500
    max_in_flight: 50
  token_spike:
    enabled: true
    spike_threshold: 5.0
    block_duration_seconds: 300
```

**第二批（调度优化）**：

```yaml
gateway:
  account_aimd:
    enabled: true
    successes_per_increase: 20
  request_dedup:
    enabled: true
```

管理端调度权重：先设 `account_age: 0.2`，`cooldown_recovery: 0.15`，`quota_prediction: 0.2`，观察 24 小时后按实际效果调整。

**第三批（灰度放量）**：

```yaml
gateway:
  account_canary:
    enabled: true
```

---

## 回滚方式

所有开关均可在线关闭（修改配置后重启容器）：

```bash
# 服务器上
docker restart sub2api
```

如需回滚到上一版本二进制（备份已保存在 `/opt/sub2api-deploy/sub2api.backup.*`）：

```bash
docker cp /opt/sub2api-deploy/sub2api.backup.YYYYMMDDHHMMSS sub2api:/app/sub2api
docker restart sub2api
```
