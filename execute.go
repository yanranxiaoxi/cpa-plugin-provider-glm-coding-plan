package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	abi "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func (s *service) execute(c client, r api.ExecutorRequest, streamID string, stream bool) (any, error) {
	k, err := parse(r.StorageJSON)
	if err != nil {
		return nil, err
	}
	if k.Disabled {
		return nil, errors.New("GLM Coding Plan 凭据已禁用")
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(r.Payload, &body) != nil || body == nil || r.Model == "" {
		return nil, abi.NewError("invalid_request", "invalid anthropic request", 400)
	}
	catalog, err := s.catalog(c, k, false)
	if err != nil {
		return nil, err
	}
	allowed := false
	for _, m := range catalog.Models {
		if m.ID == r.Model {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, abi.NewError("request_scoped", "模型不在当前 GLM Coding Plan 目录内", 400)
	}
	if k.credentialString() == "" || k.Secret == "" {
		return nil, abi.NewError("no_credential", "GLM Coding Plan 凭据缺少完整 API Key Secret，请重新登录获取", 401)
	}
	// The coding-plan API keys the model by the value returned from the
	// account catalog. Preserve its exact spelling; do not hard-code a map.
	body["model"], _ = json.Marshal(r.Model)
	body["stream"], _ = json.Marshal(stream)
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	target := endpointHost(k.Type) + "/api/anthropic/v1/messages"
	headers := http.Header{}
	headers.Set("Accept", "application/json")
	headers.Set("Content-Type", "application/json")
	headers.Set("X-Api-Key", k.credentialString())
	headers.Set("Authorization", "Bearer "+k.credentialString())
	headers.Set("Anthropic-Version", "2023-06-01")
	headers.Set("User-Agent", "ZCode/"+appVersion)
	headers.Set("X-ZCode-App-Version", appVersion)
	headers.Set("X-Platform", "win32-x64")
	headers.Set("X-App-Id", "zcode")
	if beta := firstHeader(r.Headers, "anthropic-beta"); beta != "" {
		headers.Set("Anthropic-Beta", beta)
	}
	req := object{"host_callback_id": c.callback, "url": target, "method": http.MethodPost, "headers": headers, "body": payload}
	if !stream {
		var res api.HTTPResponse
		if err = c.call(abi.MethodHostHTTPDo, req, &res); err != nil {
			return nil, err
		}
		if err = c.upstreamError(k, res.StatusCode, res.Headers, res.Body); err != nil {
			return nil, err
		}
		if !json.Valid(res.Body) {
			return nil, abi.NewError("invalid_output", "GLM Coding Plan 返回了无效响应", 502)
		}
		return api.ExecutorResponse{Payload: res.Body, Headers: http.Header{"Content-Type": {"application/json"}}}, nil
	}
	if streamID == "" {
		return nil, errors.New("missing CPA stream ID")
	}
	headers.Set("Accept", "text/event-stream")
	var res struct {
		Status  int    `json:"status_code"`
		Stream  string `json:"stream_id"`
		Headers http.Header
	}
	if err = c.call(abi.MethodHostHTTPDoStream, req, &res); err != nil {
		return nil, err
	}
	if res.Status < 200 || res.Status >= 300 {
		var data []byte
		if res.Stream != "" {
			read := object{"stream_id": res.Stream}
			for range 8 {
				var chunk struct {
					Payload []byte
					Done    bool
					Error   string
				}
				if c.call(abi.MethodHostHTTPStreamRead, read, &chunk) != nil || chunk.Error != "" || len(data)+len(chunk.Payload) > 65536 {
					break
				}
				data = append(data, chunk.Payload...)
				if chunk.Done {
					break
				}
			}
			_ = c.call(abi.MethodHostHTTPStreamClose, read, nil)
		}
		return nil, c.upstreamError(k, res.Status, res.Headers, data)
	}
	if res.Stream == "" {
		return nil, errors.New("missing HTTP stream ID")
	}
	go c.pipe(res.Stream, streamID)
	return object{"headers": http.Header{"Content-Type": {"text/event-stream"}, "Cache-Control": {"no-cache"}}}, nil
}

// pipe forwards the Anthropic SSE protocol unchanged. CPA's Anthropic
// translator consumes full SSE lines, so preserve event:, data: and blank
// separator lines instead of rebuilding data-only frames.
func (c client) pipe(src, dst string) {
	read := object{"stream_id": src}
	closeMsg := object{"stream_id": dst, "error": "GLM Coding Plan stream interrupted"}
	defer c.call(abi.MethodHostHTTPStreamClose, read, nil)
	var buf []byte
	succeeded := false
	for {
		var chunk struct {
			Payload []byte
			Done    bool
			Error   string
		}
		if c.call(abi.MethodHostHTTPStreamRead, read, &chunk) != nil || chunk.Error != "" {
			break
		}
		buf = append(buf, chunk.Payload...)
		for len(buf) > 0 {
			i := bytes.IndexByte(buf, '\n') + 1
			if i == 0 {
				if !chunk.Done {
					break
				}
				i = len(buf)
			}
			line := buf[:i]
			buf = buf[i:]
			if c.call(abi.MethodHostStreamEmit, object{"stream_id": dst, "payload": bytes.Clone(line)}, nil) != nil {
				break
			}
			trimmed := bytes.TrimSpace(line)
			if bytes.HasPrefix(trimmed, []byte("data:")) && (bytes.Contains(trimmed, []byte(`"type":"message_stop"`)) || bytes.Contains(trimmed, []byte(`"type": "message_stop"`))) {
				succeeded = true
				break
			}
		}
		if succeeded || len(buf) > 32<<20 || chunk.Done {
			break
		}
	}
	if succeeded {
		delete(closeMsg, "error")
	}
	defer c.call(abi.MethodHostStreamClose, closeMsg, nil)
}

func firstHeader(headers map[string][]string, name string) string {
	for k, vs := range headers {
		if strings.EqualFold(k, name) {
			for _, v := range vs {
				if strings.TrimSpace(v) != "" {
					return strings.TrimSpace(v)
				}
			}
		}
	}
	return ""
}

func upstreamMessage(body []byte) (string, string) {
	var e struct {
		Code    json.RawMessage `json:"code"`
		Msg     string          `json:"msg"`
		Message string          `json:"message"`
		Error   any             `json:"error"`
	}
	_ = json.Unmarshal(body, &e)
	code := trimJSON(e.Code)
	msg := cmpString(e.Message, e.Msg)
	switch v := e.Error.(type) {
	case map[string]any:
		if m, ok := v["message"].(string); ok && m != "" {
			msg = cmpString(msg, m)
		}
		if c, ok := v["code"].(string); ok && c != "" {
			code = cmpString(code, c)
		}
	case string:
		msg = cmpString(msg, v)
	}
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	if len(msg) > 400 {
		msg = msg[:400] + "…"
	}
	return code, msg
}

func (c client) upstreamError(k credential, statusCode int, headers http.Header, body []byte) error {
	code, msg := upstreamMessage(body)
	lower := strings.ToLower(msg)
	// Some GLM gateways return a business error in an HTTP 200 body.
	if statusCode >= 200 && statusCode < 300 {
		if code == "" || code == "0" || code == "200" {
			return nil
		}
		statusCode = 502
	}
	// 402/403/429 are often plan-window or account-state errors. Only claim
	// credential_quota when the response actually identifies an exhausted
	// package/window; a generic 403 stays request-scoped.
	quotaCode := code == "1308" || code == "1310" || code == "1316" || code == "1317" || code == "1318" || code == "1319" || code == "1320" || code == "1321" || code == "1005"
	quotaText := strings.Contains(lower, "usage limit") || strings.Contains(lower, "quota") || strings.Contains(lower, "limit reached") || strings.Contains(lower, "额度") || strings.Contains(lower, "使用上限") || strings.Contains(lower, "积分") || strings.Contains(lower, "限额")
	if code == "1005" || ((statusCode == 429 || statusCode == 403 || statusCode == 402) && quotaText && (quotaCode || strings.Contains(lower, "coding plan") || strings.Contains(lower, "glm"))) {
		e := abi.NewError("credential_quota", "GLM Coding Plan 套餐额度已用尽", 429)
		e.Retryable = true
		if n, err := strconvAtoi(headers.Get("Retry-After")); err == nil && n > 0 {
			e.RetryAfterSeconds = n
		}
		return e
	}
	if code == "1302" || code == "1305" || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many requests") {
		e := abi.NewError("transient_rate_limit", "GLM 请求过于频繁或服务繁忙", statusCode)
		e.Retryable = true
		return e
	}
	if code == "1301" {
		return abi.NewError("request_scoped", "GLM 请求内容未通过安全审核", 400)
	}
	if code == "1309" {
		return abi.NewError("credential_expired", "GLM Coding Plan 套餐已过期，请续订后重试", 401)
	}
	if code == "1113" {
		return abi.NewError("no_credential", "GLM 账号余额或资源包不足，请检查套餐状态", 402)
	}
	if statusCode == 401 {
		return abi.NewError("invalid_credential", "GLM Coding Plan 凭据无效或已过期，请重新登录", 401)
	}
	if statusCode == 403 {
		return abi.NewError("request_scoped", "GLM Coding Plan 拒绝了此请求", 403)
	}
	if statusCode == 404 {
		return abi.NewError("model_not_found", "GLM Coding Plan 模型或接口不存在", 404)
	}
	if statusCode == 429 {
		e := abi.NewError("transient_rate_limit", "GLM 请求过于频繁", 429)
		e.Retryable = true
		return e
	}
	if statusCode >= 500 {
		e := abi.NewError("upstream_error", "GLM 上游服务暂不可用", 502)
		e.Retryable = true
		return e
	}
	message := "GLM Coding Plan 请求失败"
	if msg != "" {
		message += ": " + msg
	}
	return abi.NewError("upstream_error", message, statusCode)
}

func strconvAtoi(s string) (int, error) {
	var n int
	_, err := fmt.Sscan(strings.TrimSpace(s), &n)
	return n, err
}
