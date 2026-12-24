package main

import (
	"strings"
	"testing"
	"time"

	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestResetCards(t *testing.T) {
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	raw := []byte(`{"success":true,"code":200,"data":{"targetType":"PERSONAL","fiveHourResets":[
	{"recordId":1,"available":true,"expireTime":"2026-12-25 07:59:59"},
	{"recordId":2,"available":false},
	{"recordId":3,"available":true,"expireTime":"2026-12-30 12:30:00"},
	{"recordId":3,"available":true,"expireTime":"2026-12-30 12:30:00"}],"weekResets":[]}}`)
	m := resetMetrics(raw, now, cnProvider)
	if len(m) != 2 || m[0].Value != 1 || !strings.Contains(m[0].Label, "12-30 12:30") || m[1].Value != 0 {
		t.Fatal(m)
	}
	for _, s := range []string{`{}`, `{"code":401}`, `{"code":200,"success":false,"data":{"targetType":"PERSONAL","weekResets":[]}}`, `{"code":200,"data":{"targetType":"TEAM","weekResets":[]}}`, `{"code":200,"data":{"targetType":"PERSONAL","weekResets":[{}]}}`} {
		if got := resetMetrics([]byte(s), now, globalProvider); len(got) != 0 {
			t.Fatal(got)
		}
	}
}

func TestResetCardsReadOnly(t *testing.T) {
	for _, p := range []string{cnProvider, globalProvider} {
		k := credential{Type: p, APIKey: "fixture", Secret: "sample"}
		h, calls := fakeHost(t, func(r hostCall) api.HTTPResponse {
			if r.Method != "GET" || len(r.Body) != 0 || r.Headers.Get("Authorization") != k.credentialString() {
				t.Fatal("not read only")
			}
			switch r.URL {
			case endpointHost(p) + "/api/monitor/usage/quota/limit":
				return jsonResp(`{"code":200,"data":{"level":"pro","limits":[{"type":"CREDIT_LIMIT","number":5,"unit":3,"percentage":12}]}}`)
			case endpointHost(p) + resetListPath:
				return jsonResp(`{"code":200,"data":{"targetType":"PERSONAL","weekResets":[{"available":true,"expireTime":"2099-01-01T00:00:00Z"}]}}`)
			default:
				t.Fatal("unexpected URL")
				return api.HTTPResponse{}
			}
		})
		q, err := client{host: h}.quota(k)
		if err != nil || len(q.Summary) != 1 || q.Summary[0].Key != "reset_weekly" || q.Summary[0].Value != 1 || len(*calls) != 2 {
			t.Fatal(q, err)
		}
		k.Disabled = true
		if got := (client{host: h}).personalResetCards(k); len(got) != 0 || len(*calls) != 2 {
			t.Fatal("disabled credential used")
		}
	}
}
