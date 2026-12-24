package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type hostCall struct {
	Method  string
	URL     string
	Headers http.Header
	Body    []byte
}

func fakeHost(t *testing.T, handler func(hostCall) api.HTTPResponse) (hostFunc, *[]hostCall) {
	t.Helper()
	var calls []hostCall
	return func(method string, raw []byte) ([]byte, error) {
		if method != "host.http.do" {
			t.Fatalf("unexpected host method %q", method)
		}
		var req api.HTTPRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, hostCall{req.Method, req.URL, req.Headers, req.Body})
		res := handler(hostCall{req.Method, req.URL, req.Headers, req.Body})
		return json.Marshal(object{"ok": true, "result": res})
	}, &calls
}

func jsonResp(body string) api.HTTPResponse {
	return api.HTTPResponse{StatusCode: 200, Headers: http.Header{"Content-Type": {"application/json"}}, Body: []byte(body)}
}

func TestOAuthCLIFlowAndResolutionCN(t *testing.T) {
	host, calls := fakeHost(t, func(c hostCall) api.HTTPResponse {
		switch {
		case strings.HasSuffix(c.URL, "/api/v1/oauth/cli/init"):
			if c.Method != "POST" || !strings.HasPrefix(c.Headers.Get("Authorization"), "Bearer ") || !strings.Contains(string(c.Body), `"zai_cn"`) {
				t.Fatalf("bad init request: %s %v %s", c.Method, c.Headers, c.Body)
			}
			return jsonResp(`{"code":0,"data":{"flow_id":"flow-1","authorize_url":"https://zchat.z.ai/api/oauth/authorize?client_id=x&redirect_uri=https%3A%2F%2Fzcode.z.ai%2Fapi%2Fv1%2Foauth%2Fcli%2Fcallback%2Fzai_cn&state=s1&response_type=code","expires_at":` + jsonInt(time.Now().Add(300*time.Second).Unix()) + `,"poll_interval_sec":2}}`)
		case strings.HasSuffix(c.URL, "/api/v1/oauth/cli/poll/flow-1"):
			if !strings.HasPrefix(c.Headers.Get("Authorization"), "Bearer ") {
				t.Fatal("missing poll token")
			}
			return jsonResp(`{"code":0,"data":{"status":"ready","token":"jwt-token","user":{"user_id":"user-1","email":"user@example.com"},"bigmodel":{"access_token":"bigmodel-oauth-token","customer_id":"customer-1"}}}`)
		case c.URL == "https://bigmodel.cn/api/biz/customer/getCustomerInfo":
			if c.Headers.Get("Authorization") != "bigmodel-oauth-token" {
				t.Fatalf("BigModel customer info must use raw token, got %q", c.Headers.Get("Authorization"))
			}
			return jsonResp(`{"code":200,"data":{"email":"user@example.com","organizations":[{"organizationId":"org-1","organizationName":"默认机构","projects":[{"projectId":"proj-1","projectName":"默认项目","projectType":1}]}]}}`)
		case strings.HasSuffix(c.URL, "/api/biz/v1/organization/org-1/projects/proj-1/api_keys"):
			if c.Headers.Get("Authorization") != "bigmodel-oauth-token" {
				t.Fatal("bad key management auth")
			}
			if c.Method == "POST" {
				if !strings.Contains(string(c.Body), "zcode-api-key") {
					t.Fatalf("bad create body %s", c.Body)
				}
				return jsonResp(`{"code":200,"data":{"apiKey":"key-1","secretKey":"secret-1"}}`)
			}
			return jsonResp(`{"code":200,"data":[{"name":"zcode-api-key","apiKey":"old-key","secretKey":"*****abcd"}]}`)
		default:
			t.Fatalf("unexpected URL %s", c.URL)
			return api.HTTPResponse{}
		}
	})
	s := newService(host)
	defer s.Close()
	c := client{host: s.host}
	start, err := s.start(c, cnProvider)
	if err != nil {
		t.Fatal(err)
	}
	u, uerr := url.Parse(start.URL)
	ri := u.Query().Get("redirect_uri")
	if uerr != nil || start.Provider != cnProvider || start.State == "" || u.Host != "zchat.z.ai" || !strings.Contains(ri, "provider=zai_cn") || !strings.Contains(ri, "redirect=zcode") {
		t.Fatalf("bad login start: %+v", start)
	}
	// First poll would be throttled by the flow interval; force it now.
	s.pending[start.State].next = time.Time{}
	poll, err := s.poll(c, cnProvider, start.State)
	if err != nil || poll.Status != api.AuthLoginStatusSuccess || poll.Auth.ID == "" {
		t.Fatalf("poll failed: %+v %v", poll, err)
	}
	k, err := parse(poll.Auth.StorageJSON)
	if err != nil || k.Type != cnProvider || k.APIKey != "key-1" || k.Secret != "secret-1" || k.JWT != "jwt-token" || k.OAuthAccessToken != "bigmodel-oauth-token" {
		t.Fatalf("bad resolved credential: %+v %v", k, err)
	}
	if len(*calls) != 5 {
		t.Fatalf("expected init + poll + customerInfo + api_keys list + create, got %d", len(*calls))
	}
	// A second poll must not resolve or call upstream again.
	again, _ := s.poll(c, cnProvider, start.State)
	if again.Status != api.AuthLoginStatusError {
		t.Fatal("login state not consumed")
	}
}

func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestDynamicCatalogCN(t *testing.T) {
	host, calls := fakeHost(t, func(c hostCall) api.HTTPResponse {
		switch {
		case strings.Contains(c.URL, "models.dev"):
			if c.Headers.Get("Authorization") != "" {
				t.Fatal("public metadata request leaked authorization")
			}
			return jsonResp(`{"zhipuai-coding-plan":{"models":{"glm-dynamic":{"id":"glm-dynamic","name":"Dynamic GLM","reasoning":true,"modalities":{"input":["text","image"],"output":["text"]},"limit":{"context":131072,"output":16384}}}}}`)
		case c.URL == "https://open.bigmodel.cn/api/coding/paas/v4/models":
			if c.Headers.Get("Authorization") != "Bearer key-1.secret-1" {
				t.Fatalf("bad catalog auth %q", c.Headers.Get("Authorization"))
			}
			return jsonResp(`{"object":"list","data":[{"id":"glm-dynamic","object":"model","owned_by":"zhipu"},{"id":"glm-other","object":"model"}]}`)
		default:
			t.Fatalf("unexpected URL %s", c.URL)
			return api.HTTPResponse{}
		}
	})
	s := newService(host)
	defer s.Close()
	k := credential{Type: cnProvider, Provider: cnProvider, APIKey: "key-1", Secret: "secret-1"}
	out, err := s.catalog(client{host: s.host}, k, true)
	if err != nil || len(out.Models) != 2 || out.Provider != cnProvider {
		t.Fatalf("bad catalog: %+v %v", out, err)
	}
	m := out.Models[0]
	if m.ID != "glm-dynamic" || m.Type != "glm" || m.ContextLength != 131072 || m.MaxCompletionTokens != 16384 || m.Thinking == nil || !m.Thinking.DynamicAllowed || len(m.SupportedInputModalities) != 2 {
		t.Fatalf("metadata not merged: %+v", m)
	}
	if len(*calls) != 2 {
		t.Fatalf("expected catalog + public metadata calls, got %d", len(*calls))
	}
}

func TestQuotaWindowsAndFormatting(t *testing.T) {
	host, _ := fakeHost(t, func(c hostCall) api.HTTPResponse {
		if c.URL == cnHost+resetListPath && c.Method == http.MethodGet {
			return api.HTTPResponse{StatusCode: http.StatusForbidden}
		}
		if c.URL != "https://open.bigmodel.cn/api/monitor/usage/quota/limit" || c.Headers.Get("Authorization") != "key-1.secret-1" {
			t.Fatalf("bad quota request: %s %q", c.URL, c.Headers.Get("Authorization"))
		}
		return jsonResp(`{"code":200,"data":{"level":"pro","planName":"GLM Coding Plan Pro","limits":[{"type":"CREDIT_LIMIT","unit":3,"number":5,"usage":12000,"remaining":8635.42,"nextResetTime":1893456000000},{"type":"CREDIT_LIMIT","unit":6,"number":1,"usage":60000,"remaining":48539.8,"nextResetTime":1894060800000},{"type":"TIME_LIMIT","unit":5,"number":1,"usage":100,"currentValue":25,"percentage":25}]}}`)
	})
	k := credential{Type: cnProvider, Provider: cnProvider, APIKey: "key-1", Secret: "secret-1"}
	q, err := client{host: host}.quota(k)
	if err != nil || len(q.Groups) != 2 || q.Subscription == nil || q.Subscription.TierID != "pro" {
		t.Fatalf("bad quota: %+v %v", q, err)
	}
	bs := q.Groups[0].Buckets
	if len(bs) != 2 || bs[0].Window != "5h" || bs[1].Window != "weekly" || math.Abs(bs[0].RemainingFraction-8635.42/12000) > 1e-9 || math.Abs(bs[1].RemainingFraction-48539.8/60000) > 1e-9 {
		t.Fatalf("bad windows: %+v", bs)
	}
	if bs[0].Description != "5 小时 · 剩余 8635.42 / 12000 积分" || bs[1].Description != "7 天 · 剩余 48539.8 / 60000 积分" {
		t.Fatalf("bad formatting: %q %q", bs[0].Description, bs[1].Description)
	}
	if strings.Contains(strings.Join([]string{bs[0].Description, bs[1].Description}, " "), "e+") {
		t.Fatal("scientific notation leaked")
	}
}

func TestExecuteAnthropicAndAdmission(t *testing.T) {
	var sent []hostCall
	host, calls := fakeHost(t, func(c hostCall) api.HTTPResponse {
		if c.URL == "https://open.bigmodel.cn/api/coding/paas/v4/models" {
			return jsonResp(`{"object":"list","data":[{"id":"glm-dynamic"}]}`)
		}
		if strings.Contains(c.URL, "models.dev") {
			return jsonResp(`{}`)
		}
		if c.URL == "https://open.bigmodel.cn/api/anthropic/v1/messages" {
			sent = append(sent, c)
			return jsonResp(`{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]}`)
		}
		t.Fatalf("unexpected URL %s", c.URL)
		return api.HTTPResponse{}
	})
	s := newService(host)
	defer s.Close()
	k := credential{Type: cnProvider, Provider: cnProvider, APIKey: "key-1", Secret: "secret-1"}
	_, err := s.catalog(client{host: s.host}, k, true)
	if err != nil {
		t.Fatal(err)
	}
	req := api.ExecutorRequest{Model: "glm-dynamic", Payload: []byte(`{"model":"glm-dynamic","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`), StorageJSON: []byte(`{"type":"glm-coding-plan-cn","provider":"glm-coding-plan-cn","api_key":"key-1","secret":"secret-1"}`), Headers: http.Header{"Anthropic-Beta": {"foo"}}}
	res, err := s.execute(client{host: s.host}, req, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 {
		t.Fatalf("upstream not called once: %d", len(sent))
	}
	c := sent[0]
	want := "key-1." + "secret-1"
	t.Logf("method=%s xlen=%d wantlen=%d auth=%t ua=%t beta=%t", c.Method, len(c.Headers.Get("x-api-key")), len(want), c.Headers.Get("Authorization") == "Bearer "+want, strings.HasPrefix(c.Headers.Get("User-Agent"), "ZCode/"), c.Headers.Get("anthropic-beta") == "foo")
	if c.Method != "POST" || c.Headers.Get("x-api-key") != want || c.Headers.Get("Authorization") != "Bearer "+want || !strings.HasPrefix(c.Headers.Get("User-Agent"), "ZCode/") || c.Headers.Get("anthropic-beta") != "foo" {
		t.Fatalf("bad upstream headers: %v", c.Headers)
	}
	var payload map[string]any
	if json.Unmarshal(c.Body, &payload) != nil || payload["model"] != "glm-dynamic" {
		t.Fatalf("bad forwarded body: %s", c.Body)
	}
	if res == nil {
		t.Fatal("nil response")
	}
	// A model outside the live catalog must be rejected before an upstream call.
	bad := req
	bad.Model = "not-in-catalog"
	before := len(sent)
	if _, err := s.execute(client{host: s.host}, bad, "", false); err == nil {
		t.Fatal("accepted unauthorized model")
	}
	if len(sent) != before {
		t.Fatal("unauthorized model reached upstream")
	}
	_ = calls
}

func TestQuotaErrorMapping(t *testing.T) {
	k := credential{Type: cnProvider, Provider: cnProvider, APIKey: "key-1", Secret: "secret-1"}
	err := client{}.upstreamError(k, 429, http.Header{"Retry-After": {"120"}}, []byte(`{"error":{"type":"rate_limit_error","message":"Your GLM Coding Plan usage limit reached"}}`))
	if err == nil || !strings.Contains(err.Error(), "额度") {
		t.Fatalf("expected quota mapping, got %v", err)
	}
}

func TestOAuthCLIFlowAndResolutionGlobal(t *testing.T) {
	host, _ := fakeHost(t, func(c hostCall) api.HTTPResponse {
		switch {
		case strings.HasSuffix(c.URL, "/api/v1/oauth/cli/init"):
			if !strings.Contains(string(c.Body), `"zai"`) || strings.Contains(string(c.Body), `"zai_cn"`) {
				t.Fatalf("wrong global provider body: %s", c.Body)
			}
			return jsonResp(`{"code":0,"data":{"flow_id":"flow-g","authorize_url":"https://chat.z.ai/api/oauth/authorize?client_id=x&redirect_uri=https%3A%2F%2Fzcode.z.ai%2Fapi%2Fv1%2Foauth%2Fcli%2Fcallback%2Fzai&state=sg&response_type=code","expires_at":` + jsonInt(time.Now().Add(300*time.Second).Unix()) + `,"poll_interval_sec":2}}`)
		case strings.HasSuffix(c.URL, "/api/v1/oauth/cli/poll/flow-g"):
			return jsonResp(`{"code":0,"data":{"status":"ready","token":"jwt-g","user":{"user_id":"user-g","email":"global@example.com"},"zai":{"access_token":"zai-access"}}}`)
		case c.URL == "https://api.z.ai/api/auth/z/login":
			if !strings.Contains(string(c.Body), `"zai-access"`) {
				t.Fatalf("bad z/login body: %s", c.Body)
			}
			return jsonResp(`{"access_token":"biz-token"}`)
		case c.URL == "https://api.z.ai/api/biz/customer/getCustomerInfo":
			if c.Headers.Get("Authorization") != "Bearer biz-token" {
				t.Fatalf("bad global customer auth %q", c.Headers.Get("Authorization"))
			}
			return jsonResp(`{"code":200,"data":{"email":"global@example.com","organizations":[{"organizationId":"org-g","organizationName":"Default","projects":[{"projectId":"proj-g","projectName":"Default","projectType":1}]}]}}`)
		case strings.HasSuffix(c.URL, "/api/biz/v1/organization/org-g/projects/proj-g/api_keys"):
			if c.Headers.Get("Authorization") != "Bearer biz-token" {
				t.Fatal("bad global key auth")
			}
			if c.Method == "POST" {
				return jsonResp(`{"code":200,"data":{"apiKey":"key-g","secretKey":"secret-g"}}`)
			}
			return jsonResp(`{"code":200,"data":[]}`)
		default:
			t.Fatalf("unexpected global URL %s", c.URL)
			return api.HTTPResponse{}
		}
	})
	s := newService(host)
	defer s.Close()
	c := client{host: s.host}
	start, err := s.start(c, globalProvider)
	if err != nil {
		t.Fatal(err)
	}
	s.pending[start.State].next = time.Time{}
	poll, err := s.poll(c, globalProvider, start.State)
	if err != nil || poll.Status != api.AuthLoginStatusSuccess {
		t.Fatalf("global poll failed: %+v %v", poll, err)
	}
	k, err := parse(poll.Auth.StorageJSON)
	if err != nil || k.Type != globalProvider || k.APIKey != "key-g" || k.Secret != "secret-g" || k.JWT != "jwt-g" || k.OAuthAccessToken != "zai-access" || k.BizToken != "biz-token" {
		t.Fatalf("bad global credential: %+v %v", k, err)
	}
}
