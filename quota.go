package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type quotaLimit struct {
	Type          string          `json:"type"`
	Unit          json.RawMessage `json:"unit"`
	Number        json.RawMessage `json:"number"`
	Usage         json.RawMessage `json:"usage"`
	CurrentValue  json.RawMessage `json:"currentValue"`
	Remaining     json.RawMessage `json:"remaining"`
	Percentage    json.RawMessage `json:"percentage"`
	NextResetTime json.RawMessage `json:"nextResetTime"`
	UsageDetails  []struct {
		ModelCode string          `json:"modelCode"`
		Usage     json.RawMessage `json:"usage"`
	} `json:"usageDetails"`
}

type monitorData struct {
	Level    string       `json:"level"`
	PlanName string       `json:"planName"`
	Limits   []quotaLimit `json:"limits"`
}

func parseFloat(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var n json.Number
	if json.Unmarshal(raw, &n) != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(n.String(), 64)
	if err != nil || v != v || v > 1e15 || v < -1e15 {
		return 0, false
	}
	return v, true
}

func parseInt(raw json.RawMessage) (int, bool) {
	v, ok := parseFloat(raw)
	if !ok || v != float64(int64(v)) {
		return 0, false
	}
	return int(v), true
}

func formatPoints(n float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", n), "0"), ".")
}

func resetTime(raw json.RawMessage) string {
	v, ok := parseFloat(raw)
	if !ok || v <= 0 {
		return ""
	}
	sec := int64(v)
	var t time.Time
	if sec > 1_000_000_000_000 { // milliseconds
		t = time.UnixMilli(sec)
	} else {
		t = time.Unix(sec, 0)
	}
	if t.Year() > 2500 || t.Year() < 2000 {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Neither a quota denial nor a failed trial fallback should mark the inference
// credential invalid. Only report authentication failure on an explicit 401.
func quotaStatus(source string, code int) error {
	switch code {
	case http.StatusUnauthorized:
		return fmt.Errorf("%s 未通过认证（401），请重新登录", source)
	case http.StatusForbidden:
		return fmt.Errorf("%s 访问被拒绝（403），请检查套餐和账号权限", source)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%s 请求过于频繁（429），请稍后重试", source)
	default:
		return fmt.Errorf("%s 请求失败（状态码 %d）", source, code)
	}
}

func (c client) monitorQuota(k credential) (monitorData, error) {
	var out monitorData
	source := "GLM 套餐额度"
	if k.Secret == "" && k.OAuthAccessToken != "" {
		source = "GLM 套餐额度 OAuth 授权"
	}
	target := endpointHost(k.Type) + "/api/monitor/usage/quota/limit"
	h := http.Header{
		"Accept":        {"application/json"},
		"Authorization": {k.readToken()},
		"User-Agent":    {"ZCode/" + appVersion},
	}
	res, err := c.hostDo(http.MethodGet, target, h, nil)
	if err != nil {
		return out, errors.New("GLM 额度服务连接失败")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return out, quotaStatus(source, res.StatusCode)
	}
	data, code, _, err := parseBizEnvelope(res.Body)
	if err != nil {
		if code == 0 {
			return out, errors.New("GLM 额度响应格式异常")
		}
		return out, quotaStatus(source, code)
	}
	if json.Unmarshal(data, &out) != nil {
		return out, errors.New("GLM 额度响应格式异常")
	}
	return out, nil
}

func (c client) startPlanBalances(k credential) ([]struct {
	ShowName                        string
	Remaining, Total, Used          float64
	HasRemaining, HasTotal, HasUsed bool
	Expires                         string
}, error) {
	type bal struct {
		ShowName  string          `json:"show_name"`
		Remaining json.RawMessage `json:"remaining_units"`
		Total     json.RawMessage `json:"total_units"`
		Used      json.RawMessage `json:"used_units"`
		UnitType  string          `json:"unit_type"`
		Expires   json.RawMessage `json:"expires_at"`
	}
	var out []struct {
		ShowName                        string
		Remaining, Total, Used          float64
		HasRemaining, HasTotal, HasUsed bool
		Expires                         string
	}
	if k.JWT == "" {
		return out, errors.New("没有体验套餐令牌")
	}
	target := "https://zcode.z.ai/api/v1/zcode-plan/billing/balance?app_version=" + appVersion
	h := bearerHeader(k.JWT)
	res, err := c.hostDo(http.MethodGet, target, h, nil)
	if err != nil {
		return out, errors.New("体验套餐余额查询连接失败")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return out, quotaStatus("GLM 体验套餐余额授权", res.StatusCode)
	}
	data, code, _, err := parseBizEnvelope(res.Body)
	if err != nil {
		if code == 0 {
			return out, errors.New("体验套餐余额响应格式异常")
		}
		return out, quotaStatus("GLM 体验套餐余额授权", code)
	}
	var env struct {
		Balances []bal `json:"balances"`
	}
	if json.Unmarshal(data, &env) != nil {
		return out, errors.New("体验套餐余额响应格式异常")
	}
	for _, b := range env.Balances {
		r, okR := parseFloat(b.Remaining)
		t, okT := parseFloat(b.Total)
		u, okU := parseFloat(b.Used)
		out = append(out, struct {
			ShowName                        string
			Remaining, Total, Used          float64
			HasRemaining, HasTotal, HasUsed bool
			Expires                         string
		}{ShowName: b.ShowName, Remaining: r, Total: t, Used: u, HasRemaining: okR, HasTotal: okT, HasUsed: okU, Expires: resetTime(b.Expires)})
	}
	if len(out) == 0 {
		return out, errors.New("没有体验套餐余额")
	}
	return out, nil
}

func (c client) quota(k credential) (api.QuotaFetchResponse, error) {
	var out api.QuotaFetchResponse
	if k.Disabled {
		return out, errors.New("GLM Coding Plan 凭据已禁用")
	}
	var mon monitorData
	var monErr error
	if k.readToken() != "" {
		mon, monErr = c.monitorQuota(k)
	} else if k.JWT == "" {
		return out, errors.New("GLM Coding Plan 凭据缺少令牌，请重新登录")
	}
	if monErr == nil {
		if name := strings.TrimSpace(cmpString(mon.PlanName, mon.Level)); name != "" {
			out.Subscription = &api.QuotaSubscription{Plan: name, TierName: name, TierID: mon.Level}
		}
		var share, tools []api.QuotaBucket
		tokenIndex := 0
		for _, l := range mon.Limits {
			period, label, ok := quotaWindow(l, tokenIndex)
			if l.Type == "TOKENS_LIMIT" || l.Type == "CREDIT_LIMIT" {
				tokenIndex++
			}
			if !ok {
				continue
			}
			b, ok := buildQuotaBucket(l, period, label)
			if !ok {
				continue
			}
			switch l.Type {
			case "TIME_LIMIT":
				tools = append(tools, b)
			case "TOKENS_LIMIT", "CREDIT_LIMIT":
				share = append(share, b)
			}
		}
		if len(share) > 0 {
			out.Groups = append(out.Groups, api.QuotaGroup{DisplayName: "套餐共享积分", Buckets: share})
		}
		if len(tools) > 0 {
			out.Groups = append(out.Groups, api.QuotaGroup{DisplayName: "工具调用额度", Buckets: tools})
		}
		if len(out.Groups) > 0 {
			if len(share) > 0 && !strings.Contains(strings.ToLower(mon.Level+" "+mon.PlanName), "team") && !strings.Contains(mon.PlanName, "团队") {
				out.Summary = c.personalResetCards(k)
			}
			return out, nil
		}
	}
	// Some GLM Coding Plan trials / start plans only expose a billing balance.
	if k.JWT != "" {
		balances, err := c.startPlanBalances(k)
		if err != nil {
			if monErr != nil {
				return out, fmt.Errorf("%v；%w", monErr, err)
			}
			return out, err
		}
		if len(balances) > 0 {
			var g api.QuotaGroup
			remaining, total := 0.0, 0.0
			hasTotal, hasRemaining := true, true
			for _, b := range balances {
				name := strings.TrimSpace(b.ShowName)
				if name == "" {
					name = "体验套餐积分"
				}
				desc := name
				if b.HasRemaining {
					desc += " · 剩余 " + formatPoints(b.Remaining)
					remaining += b.Remaining
					if b.HasTotal && b.Total > 0 && b.Total >= b.Remaining {
						g.Buckets = append(g.Buckets, api.QuotaBucket{Window: "balance", RemainingFraction: b.Remaining / b.Total, Description: desc + " / " + formatPoints(b.Total) + " 积分", ResetTime: b.Expires})
					}
				}
				if !b.HasTotal || b.Total <= 0 {
					hasTotal = false
				} else {
					total += b.Total
				}
				hasRemaining = hasRemaining && b.HasRemaining
			}
			if len(g.Buckets) > 0 {
				g.DisplayName = "体验套餐余额"
				out.Groups = append(out.Groups, g)
			}
			if hasRemaining {
				out.Summary = append(out.Summary, api.QuotaMetric{Key: "remaining", Label: "体验套餐剩余积分", Value: remaining, Unit: "credits", Format: "number"})
			}
			if hasTotal && total > 0 {
				out.Summary = append(out.Summary, api.QuotaMetric{Key: "granted", Label: "体验套餐授予积分", Value: total, Unit: "credits", Format: "number"})
			}
			out.Subscription = &api.QuotaSubscription{Plan: "GLM Coding Plan 体验套餐"}
			if len(out.Groups) > 0 || len(out.Summary) > 0 {
				return out, nil
			}
		}
	}
	if monErr != nil {
		return out, monErr
	}
	return out, errors.New("GLM Coding Plan 未返回可识别的额度窗口")
}

func cmpString(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func quotaWindow(l quotaLimit, tokenIndex int) (period, label string, ok bool) {
	unit, hasUnit := parseInt(l.Unit)
	number, hasNum := parseInt(l.Number)
	if l.Type == "TIME_LIMIT" {
		if hasUnit && hasNum && unit == 5 && number == 1 {
			return "monthly", "MCP 每月", true
		}
		if hasUnit && hasNum {
			return fmt.Sprintf("unit-%d-%d", unit, number), "工具调用", true
		}
		return "monthly", "工具调用", true
	}
	if hasUnit && hasNum {
		switch {
		case unit == 3 && number == 5:
			return "5h", "5 小时", true
		case unit == 6 && number == 1:
			return "weekly", "7 天", true
		case unit == 5 && number == 1:
			return "monthly", "每月", true
		}
	}
	// Legacy TOKENS_LIMIT responses have no unit/number: two entries are 5h and weekly.
	if l.Type == "TOKENS_LIMIT" {
		switch tokenIndex {
		case 0:
			return "5h", "5 小时", true
		case 1:
			return "weekly", "7 天", true
		default:
			return "unknown", "套餐", true
		}
	}
	return "", "", false
}

func buildQuotaBucket(l quotaLimit, period, label string) (api.QuotaBucket, bool) {
	var total, current, remaining, pct float64
	hasTotal := parseIntRaw(l.Usage, &total)
	hasCurrent := parseIntRaw(l.CurrentValue, &current)
	hasRemaining := parseIntRaw(l.Remaining, &remaining)
	hasPct := parseIntRaw(l.Percentage, &pct)
	// For either new CREDIT_LIMIT or legacy TOKENS_LIMIT, remaining/usage is
	// preferred when both sides are present. Percentage is a used percentage.
	fraction := 0.0
	okFraction := false
	if hasRemaining && hasTotal && total > 0 {
		fraction = clamp01(remaining / total)
		okFraction = true
	} else if hasRemaining && hasCurrent && remaining+current > 0 {
		total = remaining + current
		fraction = clamp01(remaining / total)
		okFraction = true
	} else if hasPct {
		fraction = clamp01((100 - pct) / 100)
		okFraction = true
	} else if hasCurrent && hasTotal && total > 0 {
		fraction = clamp01((total - current) / total)
		okFraction = true
	}
	if !okFraction {
		return api.QuotaBucket{}, false
	}
	desc := label
	if hasRemaining {
		desc += " · 剩余 " + formatPoints(remaining)
		if hasTotal && total > 0 {
			desc += " / " + formatPoints(total) + " 积分"
		} else {
			desc += " 积分"
		}
	} else if hasPct {
		desc += " · 剩余 " + formatPoints(100-pct) + "%"
	} else if hasTotal && hasCurrent {
		desc += " · 剩余 " + formatPoints(total-current) + " / " + formatPoints(total) + " 积分"
	}
	b := api.QuotaBucket{Window: period, RemainingFraction: fraction, Description: desc, ResetTime: resetTime(l.NextResetTime)}
	return b, true
}

func parseIntRaw(raw json.RawMessage, out *float64) bool {
	v, ok := parseFloat(raw)
	if !ok {
		return false
	}
	*out = v
	return true
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
