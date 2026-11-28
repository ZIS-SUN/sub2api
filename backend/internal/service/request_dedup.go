package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"golang.org/x/sync/singleflight"
)

// RequestDeduplicator 把同一时刻完全相同的非流式上游请求合并成一次调用，
// 把响应体共享给所有等待者（文档 §5.2 并发去重）。
//
// 用户隔离：key 必须包含 token / 用户 ID，调用方负责构造完整的隔离 key。
// 只用于非流式、幂等的请求；流式、有副作用的请求不得使用。
// nil 实例的所有方法直接执行 fn，行为与不去重完全一致。
type RequestDeduplicator struct {
	sf singleflight.Group
}

// NewRequestDeduplicator 创建去重器。
func NewRequestDeduplicator() *RequestDeduplicator {
	return &RequestDeduplicator{}
}

// Do 执行去重：同一 key 的并发调用只有第一个真正执行 fn，其余等待并复用结果。
// 返回 (结果, 是否来自共享, error)。
func (d *RequestDeduplicator) Do(ctx context.Context, key string, fn func() ([]byte, error)) ([]byte, bool, error) {
	if d == nil {
		result, err := fn()
		return result, false, err
	}
	type result struct {
		body []byte
		err  error
	}
	v, err, shared := d.sf.Do(key, func() (any, error) {
		body, e := fn()
		return &result{body: body, err: e}, nil
	})
	if err != nil {
		// singleflight 本身不返回错误（内部 fn 包了 nil error 外壳）
		return nil, false, err
	}
	r := v.(*result)
	return r.body, shared, r.err
}

// NonStreamingRequestKey 计算非流式请求的去重 key。
//
// 包含：groupID、用户身份（tokenID 或 userID）和规范化的请求体哈希。
// 规范化：JSON 字段排序后重新编码（消除 key 顺序差异），非 JSON 体直接哈希。
func NonStreamingRequestKey(groupID int64, identityKey string, body []byte) string {
	normalized := normalizeJSONForDedup(body)
	h := sha256.Sum256(normalized)
	return fmt.Sprintf("dedup:g%d:%s:%s", groupID, identityKey, hex.EncodeToString(h[:16]))
}

// normalizeJSONForDedup 对 JSON 对象的顶层 key 做字典序排序后重新编码。
// 非 JSON 体原样返回。
func normalizeJSONForDedup(body []byte) []byte {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	sb.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		sb.Write(kb)
		sb.WriteByte(':')
		sb.Write(m[k])
	}
	sb.WriteByte('}')
	return []byte(sb.String())
}
