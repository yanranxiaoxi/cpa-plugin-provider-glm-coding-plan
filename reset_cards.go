package main

import (
	"encoding/json"
	"net/http"
	"time"

	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const resetListPath = "/api/biz/customer-package-reset/list?targetType=PERSONAL"

// Optional read-only enrichment. Only use the plan API key on its own regional
// API host. Never exchange credentials, follow up with a write or reset routing.
func (c client) personalResetCards(k credential) []api.QuotaMetric {
	if !isProvider(k.Type) || k.Disabled || k.APIKey == "" || k.Secret == "" {
		return nil
	}
	h := http.Header{"Accept": {"application/json"}, "Authorization": {k.credentialString()}}
	res, err := c.hostDo(http.MethodGet, endpointHost(k.Type)+resetListPath, h, nil)
	if err != nil || res.StatusCode != http.StatusOK || len(res.Body) > 1<<20 {
		return nil
	}
	return resetMetrics(res.Body, time.Now(), k.Type)
}

type resetCard struct {
	Available *bool       `json:"available"`
	Expiry    string      `json:"expireTime"`
	ID        json.Number `json:"recordId"`
}

func resetMetrics(raw []byte, now time.Time, region string) []api.QuotaMetric {
	var env struct {
		Code    json.Number `json:"code"`
		Success *bool       `json:"success"`
		Data    struct {
			Target string      `json:"targetType"`
			Short  []resetCard `json:"fiveHourResets"`
			Week   []resetCard `json:"weekResets"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &env) != nil || (env.Code != "200" && env.Code != "0") || (env.Success != nil && !*env.Success) || env.Data.Target != "PERSONAL" {
		return nil
	}
	var metrics []api.QuotaMetric
	for _, w := range []struct {
		key, label string
		cards      []resetCard
	}{
		{"reset_5h", "5 小时重置卡", env.Data.Short}, {"reset_weekly", "周重置卡", env.Data.Week},
	} {
		if w.cards == nil {
			continue
		}
		seen := map[json.Number]bool{}
		count := 0
		var first time.Time
		valid := true
		for _, card := range w.cards {
			if card.Available == nil {
				valid = false
				break
			}
			if !*card.Available || (card.ID != "" && seen[card.ID]) {
				continue
			}
			exp, err := time.Parse(time.RFC3339, card.Expiry)
			if err != nil && region == cnProvider {
				exp, err = time.ParseInLocation("2006-01-02 15:04:05", card.Expiry, time.FixedZone("CST", 8*3600))
			}
			// Without a documented time zone, trust the server's available flag.
			if err == nil {
				if !exp.After(now) {
					continue
				}
				if first.IsZero() || exp.Before(first) {
					first = exp
				}
			}
			seen[card.ID] = true
			count++
		}
		if !valid {
			continue
		}
		label := w.label
		if !first.IsZero() {
			label += " · 最近到期 " + first.In(time.FixedZone("CST", 8*3600)).Format("01-02 15:04") + " (UTC+8)"
		}
		metrics = append(metrics, api.QuotaMetric{Key: w.key, Label: label, Value: float64(count), Format: "number", Unit: "张"})
	}
	return metrics
}
