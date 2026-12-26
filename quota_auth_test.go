package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestTrialQuotaFailureIsolated(t *testing.T) {
	k := credential{Type: cnProvider, APIKey: "demo", Secret: "test", JWT: "trial"}
	raw, _ := json.Marshal(k)
	for _, tc := range []struct {
		name     string
		response api.HTTPResponse
		want     string
	}{
		{"unauthorized", api.HTTPResponse{StatusCode: 401}, "重新登录"},
		{"denied", api.HTTPResponse{StatusCode: 403}, "权限"},
		{"business", jsonResp(`{"code":"401","message":"private-data"}`), "重新登录"},
		{"server", api.HTTPResponse{StatusCode: 503}, "503"},
		{"rate", api.HTTPResponse{StatusCode: 429}, "稍后重试"},
		{"malformed", jsonResp(`not-json`), "格式异常"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, _ := fakeHost(t, func(r hostCall) api.HTTPResponse {
				switch {
				case strings.HasSuffix(r.URL, "/quota/limit"):
					return jsonResp(`{"data":{"limits":[]}}`)
				case strings.Contains(r.URL, "/billing/balance"):
					if r.Headers.Get("Authorization") != "Bearer trial" {
						t.Fatal("wrong balance authorization")
					}
					return tc.response
				case strings.HasSuffix(r.URL, "/models"):
					return jsonResp(`{"data":[{"id":"glm-test"}]}`)
				case strings.Contains(r.URL, "models.dev"):
					return jsonResp(`{}`)
				case strings.HasSuffix(r.URL, "/messages"):
					if r.Headers.Get("X-Api-Key") != k.credentialString() {
						t.Fatal("wrong inference key")
					}
					return jsonResp(`{"type":"message"}`)
				default:
					t.Fatal("unexpected request")
					return api.HTTPResponse{}
				}
			})
			c := client{host: host}
			s := newService(host)
			defer s.Close()
			_, err := c.quota(k)
			if err == nil || !strings.Contains(err.Error(), "体验套餐") || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-data") || tc.want != "重新登录" && strings.Contains(err.Error(), "重新登录") {
				t.Fatalf("quota: %v", err)
			}
			if _, err := s.execute(c, api.ExecutorRequest{Model: "glm-test", StorageJSON: raw, Payload: []byte(`{"model":"glm-test"}`)}, "", false); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTrialBalanceWithoutMonitorToken(t *testing.T) {
	host, calls := fakeHost(t, func(r hostCall) api.HTTPResponse {
		if !strings.Contains(r.URL, "/billing/balance") {
			t.Fatal("monitor called without credential")
		}
		return jsonResp(`{"code":0,"data":{"balances":[{"remaining_units":0}]}}`)
	})
	q, err := (client{host: host}).quota(credential{Type: globalProvider, JWT: "trial"})
	if err != nil || len(*calls) != 1 || len(q.Summary) != 1 || q.Summary[0].Key != "remaining" || q.Summary[0].Value != 0 {
		t.Fatal(q, err)
	}
}

func TestQuotaFailureSources(t *testing.T) {
	k := credential{Type: globalProvider, APIKey: "demo", OAuthAccessToken: "read-only", JWT: "trial"}
	host, _ := fakeHost(t, func(r hostCall) api.HTTPResponse {
		if strings.Contains(r.URL, "/billing/balance") {
			return api.HTTPResponse{StatusCode: 503}
		}
		return jsonResp(`{"code":401,"msg":"private-data"}`)
	})
	_, err := (client{host: host}).quota(k)
	if err == nil || !strings.Contains(err.Error(), "OAuth") || !strings.Contains(err.Error(), "503") || strings.Contains(err.Error(), "private-data") {
		t.Fatal(err)
	}
	_, err = (client{host: func(string, []byte) ([]byte, error) { return nil, errors.New("private-data") }}).quota(k)
	if err == nil || !strings.Contains(err.Error(), "连接失败") || strings.Contains(err.Error(), "重新登录") || strings.Contains(err.Error(), "private-data") {
		t.Fatal(err)
	}
}
