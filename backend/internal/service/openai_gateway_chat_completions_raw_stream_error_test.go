//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// 这些测试覆盖 raw Chat Completions 直转路径对 "HTTP 200 + 流内 error" 的处理：
// 上游先返回 200 并发送保活注释，随后只发来 error 事件而没有模型输出时，应按
// 等价的上游 502 处理（返回 UpstreamFailoverError 交给 handler 换号重试），而不是
// 把中转站的报错原样写给客户端。

const rawStreamErrorOnly = ": keepalive\n\n" +
	"event: error\n" +
	`data: {"error":{"message":"Upstream error, please retry.","type":"upstream_error"}}` + "\n" +
	"data: [DONE]\n\n"

const rawStreamNormalChunks = ": keepalive\n\n" +
	`data: {"id":"c1","object":"chat.completion.chunk","model":"grok-4.7","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n" +
	`data: {"id":"c1","object":"chat.completion.chunk","model":"grok-4.7","choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]}` + "\n\n" +
	`data: {"id":"c1","object":"chat.completion.chunk","model":"grok-4.7","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
	`data: {"id":"c1","object":"chat.completion.chunk","model":"grok-4.7","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}` + "\n\n" +
	"data: [DONE]\n\n"

const rawStreamErrorEvent = "event: error\n" +
	`data: {"error":{"message":"Upstream error, please retry.","type":"upstream_error"}}` + "\n\n"

func rawStreamErrorTestContext(t *testing.T, padding int) (*gin.Context, *httptest.ResponseRecorder, []byte) {
	t.Helper()
	body := []byte(`{"model":"grok-4.7","stream":true,"messages":[{"role":"system","content":"` +
		strings.Repeat("p", padding) + `"},{"role":"user","content":"hi"}]}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c, rec, body
}

func rawStreamErrorTestService(stream string) *OpenAIGatewayService {
	return &OpenAIGatewayService{
		cfg: rawChatCompletionsTestConfig(),
		httpUpstream: &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_stream_error"}},
			Body:       io.NopCloser(strings.NewReader(stream)),
		}},
	}
}

const (
	// 高于静默拒答检测阈值（64 KiB）：网关原本就会先攒住输出。
	rawStreamLargePadding = 70000
	// 低于阈值：网关原本逐行立即透传。
	rawStreamSmallPadding = 50
)

func forwardRawStream(t *testing.T, padding int, stream string) (*httptest.ResponseRecorder, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, rec, body := rawStreamErrorTestContext(t, padding)
	_, err := rawStreamErrorTestService(stream).forwardAsRawChatCompletions(context.Background(), c, rawChatCompletionsTestAccount(), body, "")
	return rec, err
}

func requireStreamErrorFailover(t *testing.T, err error, keepaliveWritten bool) {
	t.Helper()
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.Equal(t, keepaliveWritten, failoverErr.SafeToFailoverAfterWrite)
	require.True(t, failoverErr.ShouldRetryNextAccount())
}

func TestForwardAsRawChatCompletions_StreamErrorWithoutOutput_LargeRequestHeldForFailover(t *testing.T) {
	rec, err := forwardRawStream(t, rawStreamLargePadding, rawStreamErrorOnly)

	requireStreamErrorFailover(t, err, false)
	// 响应头尚未提交，客户端没有收到任何字节。
	require.Equal(t, 0, rec.Body.Len())
	require.False(t, rec.Flushed)
}

func TestForwardAsRawChatCompletions_StreamErrorWithoutOutput_SmallRequestKeepsKeepaliveOnly(t *testing.T) {
	rec, err := forwardRawStream(t, rawStreamSmallPadding, rawStreamErrorOnly)

	requireStreamErrorFailover(t, err, true)
	// 保活注释已经发给客户端（保持连接），但 error 事件没有写出去。
	require.Contains(t, rec.Body.String(), ": keepalive")
	require.NotContains(t, rec.Body.String(), "Upstream error")
	require.NotContains(t, rec.Body.String(), "event: error")
}

func TestForwardAsRawChatCompletions_SmallRequestNormalStreamIsPassedThroughInOrder(t *testing.T) {
	rec, err := forwardRawStream(t, rawStreamSmallPadding, rawStreamNormalChunks)

	require.NoError(t, err)
	out := rec.Body.String()
	require.Contains(t, out, `"delta":{"role":"assistant"}`)
	require.Contains(t, out, `"content":"hello"`)
	require.Contains(t, out, `"prompt_tokens":3`)
	require.Contains(t, out, "data: [DONE]")
	require.Less(t, strings.Index(out, `"role":"assistant"`), strings.Index(out, `"content":"hello"`))
}

func TestForwardAsRawChatCompletions_LargeRequestNormalStreamIsUnchanged(t *testing.T) {
	rec, err := forwardRawStream(t, rawStreamLargePadding, rawStreamNormalChunks)

	require.NoError(t, err)
	out := rec.Body.String()
	require.Contains(t, out, `"content":"hello"`)
	require.Contains(t, out, "data: [DONE]")
	require.Equal(t, strings.Join(strings.Fields(rawStreamNormalChunks), "\n"), strings.Join(strings.Fields(out), "\n"))
}

func TestForwardAsRawChatCompletions_ErrorAfterContentIsPassedThrough(t *testing.T) {
	rec, err := forwardRawStream(t, rawStreamSmallPadding,
		strings.Replace(rawStreamNormalChunks, "data: [DONE]\n\n", rawStreamErrorEvent+"data: [DONE]\n\n", 1))

	// 客户端已经收到模型输出，不能再换号重试：error 事件按原样传递。
	require.NoError(t, err)
	out := rec.Body.String()
	require.Contains(t, out, `"content":"hello"`)
	require.Contains(t, out, "Upstream error, please retry.")
}

func TestForwardAsRawChatCompletions_ErrorAfterReasoningIsPassedThrough(t *testing.T) {
	stream := ": keepalive\n\n" +
		`data: {"id":"c1","object":"chat.completion.chunk","model":"grok-4.7","choices":[{"index":0,"delta":{"reasoning_content":"thinking"},"finish_reason":null}]}` + "\n\n" +
		rawStreamErrorEvent
	rec, err := forwardRawStream(t, rawStreamLargePadding, stream)

	// 客户端已经收到推理内容，不能再换号重试：按"输出后截断"报错，而不是换号。
	var failoverErr *UpstreamFailoverError
	require.Error(t, err)
	require.False(t, errors.As(err, &failoverErr), "error after reasoning output must not fail over: %v", err)
	out := rec.Body.String()
	require.Contains(t, out, `"reasoning_content":"thinking"`)
	require.Contains(t, out, "Upstream error, please retry.")
}

func TestForwardAsRawChatCompletions_TruncatedAfterKeepaliveOnlyFailsOver(t *testing.T) {
	rec, err := forwardRawStream(t, rawStreamSmallPadding, ": keepalive\n\n")

	requireStreamErrorFailover(t, err, true)
	require.Equal(t, ": keepalive\n\n", rec.Body.String())
}

func TestForwardAsRawChatCompletions_ResponsesFailedWithoutOutputFailsOver(t *testing.T) {
	stream := `data: {"type":"response.created","response":{"id":"resp_1"}}` + "\n\n" +
		`data: {"type":"response.failed","response":{"id":"resp_1","error":{"code":"upstream_error","message":"Upstream timed out, please retry."},"status":"failed"}}` + "\n\n"
	rec, err := forwardRawStream(t, rawStreamLargePadding, stream)

	requireStreamErrorFailover(t, err, false)
	require.Equal(t, 0, rec.Body.Len())
}

func TestIsOpenAIChatStreamSemanticOutput(t *testing.T) {
	yes := map[string]string{
		"content":            `{"choices":[{"delta":{"content":"hi"}}]}`,
		"reasoning":          `{"choices":[{"delta":{"reasoning_content":"think"}}]}`,
		"tool call":          `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"f","arguments":""}}]}}]}`,
		"legacy text":        `{"choices":[{"text":"hi"}]}`,
		"responses text":     `{"type":"response.output_text.delta","delta":"hi"}`,
		"responses item add": `{"type":"response.output_item.added","item":{"type":"message"}}`,
	}
	for name, payload := range yes {
		require.True(t, isOpenAIChatStreamSemanticOutput(payload, ""), name)
	}
	no := map[string]struct {
		payload   string
		eventType string
	}{
		"role only":       {`{"choices":[{"delta":{"role":"assistant"}}]}`, ""},
		"empty content":   {`{"choices":[{"delta":{"content":""}}]}`, ""},
		"usage only":      {`{"choices":[],"usage":{"prompt_tokens":1}}`, ""},
		"finish only":     {`{"choices":[{"delta":{},"finish_reason":"stop"}]}`, ""},
		"error object":    {`{"error":{"message":"Upstream error"}}`, ""},
		"responses delta": {`{"type":"response.created","response":{"id":"r"}}`, ""},
	}
	for name, tc := range no {
		require.False(t, isOpenAIChatStreamSemanticOutput(tc.payload, tc.eventType), name)
	}
}

func TestIsOpenAIChatStreamErrorPayload(t *testing.T) {
	require.True(t, isOpenAIChatStreamErrorPayload(`{"error":{"message":"Upstream error, please retry."}}`, ""))
	require.True(t, isOpenAIChatStreamErrorPayload(`{"message":"boom"}`, "error"))
	require.True(t, isOpenAIChatStreamErrorPayload(`{"type":"response.failed","response":{"error":{"message":"x"}}}`, "response.failed"))
	require.False(t, isOpenAIChatStreamErrorPayload(`{"choices":[{"delta":{"content":"hi"}}]}`, ""))
	require.False(t, isOpenAIChatStreamErrorPayload(`{"error":null,"choices":[{"delta":{"content":"hi"}}]}`, ""))
	require.False(t, isOpenAIChatStreamErrorPayload(`{"type":"response.output_text.delta","delta":"hi"}`, "response.output_text.delta"))
}
