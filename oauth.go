package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type pendingLogin struct {
	provider  string
	pollToken string
	flowID    string
	expires   time.Time
	next      time.Time
	busy      bool
}

type oauthTokens struct {
	JWT           string
	ZaiAccess     string
	BigmodelToken string
	CustomerID    string
	UserID        string
	Email         string
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func bearerHeader(token string) http.Header {
	return http.Header{
		"Accept":        {"application/json"},
		"Content-Type":  {"application/json"},
		"Authorization": {"Bearer " + token},
		"User-Agent":    {"ZCode/" + appVersion},
	}
}

func (c client) oauthPost(target string, token string, body []byte) (api.HTTPResponse, error) {
	h := bearerHeader(token)
	res, err := c.hostDo(http.MethodPost, target, h, body)
	if err != nil {
		return res, fmt.Errorf("GLM 授权服务连接失败")
	}
	return res, nil
}

func (s *service) start(c client, provider string) (api.AuthLoginStartResponse, error) {
	pollToken := randomHex(32)
	upstreamProvider := "zai"
	if isCN(provider) {
		upstreamProvider = "zai_cn"
	}
	body, _ := json.Marshal(map[string]string{"provider": upstreamProvider})
	res, err := c.oauthPost(zcodeBase+"/oauth/cli/init", pollToken, body)
	if err != nil {
		return api.AuthLoginStartResponse{}, err
	}
	if res.StatusCode != http.StatusOK {
		return api.AuthLoginStartResponse{}, fmt.Errorf("GLM 授权初始化失败（HTTP %d）", res.StatusCode)
	}
	var init struct {
		Code int `json:"code"`
		Data struct {
			FlowID          string `json:"flow_id"`
			AuthorizeURL    string `json:"authorize_url"`
			ExpiresAt       int64  `json:"expires_at"`
			PollIntervalSec int64  `json:"poll_interval_sec"`
		} `json:"data"`
	}
	if json.Unmarshal(res.Body, &init) != nil || init.Code != 0 || init.Data.FlowID == "" || init.Data.AuthorizeURL == "" {
		return api.AuthLoginStartResponse{}, errors.New("GLM 授权初始化返回无效")
	}
	authorize, err := zcodeAuthorizeURL(init.Data.AuthorizeURL, provider)
	if err != nil {
		return api.AuthLoginStartResponse{}, err
	}
	expires := time.Unix(init.Data.ExpiresAt, 0)
	if init.Data.ExpiresAt == 0 {
		expires = time.Now().Add(5 * time.Minute)
	}
	interval := time.Duration(init.Data.PollIntervalSec) * time.Second
	if interval < 2*time.Second {
		interval = 2 * time.Second
	}
	if interval > 15*time.Second {
		interval = 15 * time.Second
	}
	state := "glm-" + randomHex(16)
	now := time.Now()
	d := &pendingLogin{provider: provider, pollToken: pollToken, flowID: init.Data.FlowID, expires: expires, next: now.Add(interval)}
	s.mu.Lock()
	if len(s.pending) >= 64 {
		s.mu.Unlock()
		return api.AuthLoginStartResponse{}, errors.New("登录请求过多，请稍后再试")
	}
	s.pending[state] = d
	s.mu.Unlock()
	time.AfterFunc(time.Until(expires)+time.Minute, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.pending[state] == d {
			delete(s.pending, state)
		}
	})
	return api.AuthLoginStartResponse{Provider: provider, URL: authorize, State: state, ExpiresAt: expires, Metadata: map[string]any{"provider": provider}}, nil
}

// zcodeAuthorizeURL rewrites the CLI callback to the desktop interstitial,
// matching the official ZCode client. The server records the approval after
// the browser follows the interstitial; the CLI flow polls independently.
func zcodeAuthorizeURL(raw, provider string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("GLM 授权地址无效")
	}
	interstitial := "https://zcode.z.ai/app/oauth/login?redirect=" + url.QueryEscape("zcode://oauth/callback") + "&app_version=" + url.QueryEscape(appVersion)
	if isCN(provider) {
		interstitial += "&provider=zai_cn"
	}
	q := u.Query()
	q.Set("redirect_uri", interstitial)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (s *service) poll(c client, provider, state string) (api.AuthLoginPollResponse, error) {
	wait := api.AuthLoginPollResponse{Status: api.AuthLoginStatusPending}
	s.mu.Lock()
	d := s.pending[state]
	if d == nil || !time.Now().Before(d.expires) {
		delete(s.pending, state)
		s.mu.Unlock()
		return api.AuthLoginPollResponse{Status: api.AuthLoginStatusError, Message: "登录已失效，请重新发起"}, nil
	}
	if provider != "" && provider != d.provider {
		s.mu.Unlock()
		return api.AuthLoginPollResponse{}, errors.New("GLM 登录 Provider 不匹配")
	}
	if d.busy || time.Now().Before(d.next) {
		s.mu.Unlock()
		return wait, nil
	}
	d.busy = true
	s.mu.Unlock()
	unlock := func() {
		s.mu.Lock()
		d.busy = false
		s.mu.Unlock()
	}
	reqURL := zcodeBase + "/oauth/cli/poll/" + url.PathEscape(d.flowID)
	res, err := c.hostDo(http.MethodGet, reqURL, bearerHeader(d.pollToken), nil)
	unlock()
	if err != nil {
		return wait, nil
	}
	s.mu.Lock()
	if s.pending[state] == d {
		d.next = time.Now().Add(2 * time.Second)
	}
	expired := s.pending[state] != d || !time.Now().Before(d.expires)
	s.mu.Unlock()
	if expired {
		s.mu.Lock()
		delete(s.pending, state)
		s.mu.Unlock()
		return api.AuthLoginPollResponse{Status: api.AuthLoginStatusError, Message: "登录已失效，请重新发起"}, nil
	}
	if res.StatusCode == 408 || res.StatusCode == 429 || res.StatusCode >= 500 {
		return wait, nil
	}
	if res.StatusCode >= 400 {
		s.mu.Lock()
		delete(s.pending, state)
		s.mu.Unlock()
		return api.AuthLoginPollResponse{Status: api.AuthLoginStatusError, Message: fmt.Sprintf("GLM 授权失败（HTTP %d）", res.StatusCode)}, nil
	}
	var env struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(res.Body, &env) != nil {
		return wait, nil
	}
	if env.Code != 0 {
		s.mu.Lock()
		delete(s.pending, state)
		s.mu.Unlock()
		return api.AuthLoginPollResponse{Status: api.AuthLoginStatusError, Message: "GLM 授权失败，请重新发起"}, nil
	}
	var data struct {
		Status string `json:"status"`
		Token  string `json:"token"`
		User   struct {
			UserID json.RawMessage `json:"user_id"`
			Email  string          `json:"email"`
		} `json:"user"`
		Zai struct {
			AccessToken string `json:"access_token"`
		} `json:"zai"`
		Bigmodel struct {
			AccessToken string          `json:"access_token"`
			CustomerID  json.RawMessage `json:"customer_id"`
		} `json:"bigmodel"`
	}
	if json.Unmarshal(env.Data, &data) != nil {
		return wait, nil
	}
	switch data.Status {
	case "pending", "":
		return wait, nil
	case "failed":
		s.mu.Lock()
		delete(s.pending, state)
		s.mu.Unlock()
		return api.AuthLoginPollResponse{Status: api.AuthLoginStatusError, Message: "GLM 授权被拒绝或已取消"}, nil
	case "ready":
	default:
		s.mu.Lock()
		delete(s.pending, state)
		s.mu.Unlock()
		return api.AuthLoginPollResponse{Status: api.AuthLoginStatusError, Message: "GLM 授权状态异常"}, nil
	}
	s.mu.Lock()
	delete(s.pending, state)
	s.mu.Unlock()
	if data.Token == "" && data.Zai.AccessToken == "" && data.Bigmodel.AccessToken == "" {
		return api.AuthLoginPollResponse{Status: api.AuthLoginStatusError, Message: "GLM 授权响应缺少凭据，请重新发起"}, nil
	}
	tokens := oauthTokens{JWT: strings.TrimSpace(data.Token), ZaiAccess: strings.TrimSpace(data.Zai.AccessToken), BigmodelToken: strings.TrimSpace(data.Bigmodel.AccessToken), CustomerID: trimJSON(data.Bigmodel.CustomerID), UserID: trimJSON(data.User.UserID), Email: strings.TrimSpace(data.User.Email)}
	k, err := c.resolveCredential(d.provider, tokens)
	if err != nil {
		return api.AuthLoginPollResponse{Status: api.AuthLoginStatusError, Message: "GLM 授权完成，但获取套餐密钥失败：" + err.Error()}, nil
	}
	raw, _ := json.Marshal(k)
	return api.AuthLoginPollResponse{Status: api.AuthLoginStatusSuccess, Auth: k.auth(raw, "")}, nil
}

// ---- ZCode OAuth → Coding Plan key resolution ----

func (c client) getBizJSON(target, auth string) (json.RawMessage, error) {
	h := http.Header{"Accept": {"application/json"}, "Content-Type": {"application/json"}}
	if auth != "" {
		h.Set("Authorization", auth)
	}
	res, err := c.hostDo(http.MethodGet, target, h, nil)
	if err != nil {
		return nil, errors.New("GLM 平台连接失败")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("GLM 平台 HTTP %d", res.StatusCode)
	}
	data, _, _, err := parseBizEnvelope(res.Body)
	if err != nil {
		return nil, errors.New("GLM 平台返回业务错误")
	}
	return data, nil
}

func (c client) postBizJSON(target, auth string, payload []byte) (json.RawMessage, error) {
	h := http.Header{"Accept": {"application/json"}, "Content-Type": {"application/json"}}
	if auth != "" {
		h.Set("Authorization", auth)
	}
	res, err := c.hostDo(http.MethodPost, target, h, payload)
	if err != nil {
		return nil, errors.New("GLM 平台连接失败")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("GLM 平台 HTTP %d", res.StatusCode)
	}
	data, _, _, err := parseBizEnvelope(res.Body)
	if err != nil {
		return nil, errors.New("GLM 平台返回业务错误")
	}
	return data, nil
}

type orgRecord struct {
	OrganizationID   string `json:"organizationId"`
	OrganizationName string `json:"organizationName"`
	Name             string `json:"name"`
	ID               string `json:"id"`
	OrgIDField       string `json:"orgId"`
	Projects         []struct {
		ProjectID   string `json:"projectId"`
		ProjectName string `json:"projectName"`
		Name        string `json:"name"`
		ID          string `json:"id"`
		ProjectType any    `json:"projectType"`
	} `json:"projects"`
}

func projectTypeCode(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%v", t)
	case int:
		return fmt.Sprintf("%d", t)
	default:
		return ""
	}
}

func (c client) customerInfo(host, auth string) (orgID, projID, email string, err error) {
	data, err := c.getBizJSON(host+"/api/biz/customer/getCustomerInfo", auth)
	if err != nil {
		return "", "", "", err
	}
	var info struct {
		Email         string      `json:"email"`
		CustomerName  string      `json:"customerName"`
		NickName      string      `json:"nickName"`
		Organizations []orgRecord `json:"organizations"`
		Orgs          []orgRecord `json:"orgs"`
	}
	if json.Unmarshal(data, &info) != nil {
		return "", "", "", errors.New("GLM 客户信息格式异常")
	}
	orgs := info.Organizations
	if len(orgs) == 0 {
		orgs = info.Orgs
	}
	if len(orgs) == 0 {
		return "", "", "", errors.New("GLM 账号没有可用机构")
	}
	var org *orgRecord
	for i := range orgs {
		name := orgs[i].OrganizationName
		if name == "" {
			name = orgs[i].Name
		}
		if strings.Contains(name, "默认机构") {
			org = &orgs[i]
			break
		}
	}
	if org == nil {
		org = &orgs[0]
	}
	orgID = org.OrganizationID
	if orgID == "" {
		orgID = org.ID
	}
	if orgID == "" {
		orgID = org.OrgIDField
	}
	if orgID == "" || len(org.Projects) == 0 {
		return "", "", "", errors.New("GLM 默认机构没有可用项目")
	}
	var proj *struct {
		ProjectID   string `json:"projectId"`
		ProjectName string `json:"projectName"`
		Name        string `json:"name"`
		ID          string `json:"id"`
		ProjectType any    `json:"projectType"`
	}
	for i := range org.Projects {
		p := &org.Projects[i]
		if projectTypeCode(p.ProjectType) == "2" {
			continue
		}
		name := p.ProjectName
		if name == "" {
			name = p.Name
		}
		if strings.Contains(name, "默认项目") {
			proj = p
			break
		}
		if proj == nil {
			proj = p
		}
	}
	if proj == nil {
		return "", "", "", errors.New("GLM 默认机构没有可用项目")
	}
	projID = proj.ProjectID
	if projID == "" {
		projID = proj.ID
	}
	if projID == "" {
		return "", "", "", errors.New("GLM 默认项目缺少 ID")
	}
	email = strings.TrimSpace(info.Email)
	if email == "" {
		email = strings.TrimSpace(info.NickName)
	}
	if email == "" {
		email = strings.TrimSpace(info.CustomerName)
	}
	return orgID, projID, email, nil
}

func (c client) findOrCreateAPIKey(host, auth, orgID, projID string) (string, string, error) {
	base := host + "/api/biz/v1/organization/" + url.PathEscape(orgID) + "/projects/" + url.PathEscape(projID) + "/api_keys"
	existingName := ""
	if data, err := c.getBizJSON(base, auth); err == nil {
		var keys []struct {
			Name    string `json:"name"`
			Key     string `json:"apiKey"`
			Key2    string `json:"api_key"`
			ID      string `json:"id"`
			Secret  string `json:"secretKey"`
			Secret2 string `json:"secret_key"`
		}
		if json.Unmarshal(data, &keys) == nil {
			for _, k := range keys {
				if k.Name == zaiAPIKeyTagName {
					existingName = k.Name
					key := k.Key
					if key == "" {
						key = k.Key2
					}
					if key == "" {
						key = k.ID
					}
					sec := k.Secret
					if sec == "" {
						sec = k.Secret2
					}
					// Older keys only return a masked secret in the list. Prefer a
					// full secret when the server actually returns one.
					if key != "" && sec != "" && !strings.Contains(sec, "*") {
						return key, sec, nil
					}
				}
			}
		}
	}
	// Creating a key is the only reliable way to receive its full secret on
	// BigModel (the legacy copy endpoint is not available on every region).
	name := zaiAPIKeyTagName
	if existingName != "" {
		name = zaiAPIKeyTagName + "-" + randomHex(4)
	}
	body, _ := json.Marshal(map[string]string{"name": name})
	created, err := c.postBizJSON(base, auth, body)
	if err != nil {
		return "", "", err
	}
	var out struct {
		Key     string `json:"apiKey"`
		Key2    string `json:"api_key"`
		ID      string `json:"id"`
		Secret  string `json:"secretKey"`
		Secret2 string `json:"secret_key"`
		Secret3 string `json:"secret"`
	}
	_ = json.Unmarshal(created, &out)
	key := out.Key
	if key == "" {
		key = out.Key2
	}
	if key == "" {
		key = out.ID
	}
	sec := out.Secret
	if sec == "" {
		sec = out.Secret2
	}
	if sec == "" {
		sec = out.Secret3
	}
	if key == "" {
		return "", "", errors.New("GLM 平台未返回 API Key")
	}
	return key, sec, nil
}

const zaiAPIKeyTagName = "zcode-api-key"

func (c client) getSecretKey(host, auth, orgID, projID, keyID string) (string, error) {
	target := host + "/api/biz/v1/organization/" + url.PathEscape(orgID) + "/projects/" + url.PathEscape(projID) + "/api_keys/copy/" + url.PathEscape(keyID)
	data, err := c.getBizJSON(target, auth)
	if err != nil {
		return "", err
	}
	var out struct {
		Secret  string `json:"secretKey"`
		Secret2 string `json:"secret_key"`
		Secret3 string `json:"secret"`
	}
	_ = json.Unmarshal(data, &out)
	if out.Secret != "" {
		return out.Secret, nil
	}
	if out.Secret2 != "" {
		return out.Secret2, nil
	}
	if out.Secret3 != "" {
		return out.Secret3, nil
	}
	return "", errors.New("GLM 未返回密钥 Secret")
}

func (c client) resolveCredential(provider string, t oauthTokens) (credential, error) {
	if isCN(provider) {
		if t.BigmodelToken == "" {
			return credential{}, errors.New("该中国版账号的 OAuth 响应未返回 BigModel 凭据，请确认使用 GLM Coding Plan 中国版账号")
		}
		host := bigmodelHost
		auth := t.BigmodelToken // BigModel biz uses the raw token
		orgID, projID, email, err := c.customerInfo(host, auth)
		if err != nil {
			return credential{}, err
		}
		keyID, secret, err := c.findOrCreateAPIKey(host, auth, orgID, projID)
		if err != nil {
			return credential{}, err
		}
		if email == "" {
			email = t.Email
		}
		k := credential{Type: provider, Provider: provider, APIKey: keyID, Secret: secret, JWT: t.JWT, OAuthAccessToken: auth, CustomerID: t.CustomerID, UserID: t.UserID, Email: email, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
		k.Label = providerLabel(provider)
		return k, nil
	}
	if t.ZaiAccess == "" {
		return credential{}, errors.New("GLM 国际版 OAuth 响应缺少 Z.AI 凭据")
	}
	bizBody, _ := json.Marshal(map[string]string{"token": t.ZaiAccess})
	h := http.Header{"Accept": {"application/json"}, "Content-Type": {"application/json"}}
	res, err := c.hostDo(http.MethodPost, globalHost+"/api/auth/z/login", h, bizBody)
	if err != nil || res.StatusCode < 200 || res.StatusCode >= 300 {
		return credential{}, errors.New("GLM 国际版登录凭据交换失败")
	}
	var login struct {
		AccessToken  string `json:"access_token"`
		AccessToken2 string `json:"accessToken"`
		Data         struct {
			AccessToken string `json:"access_token"`
		} `json:"data"`
	}
	if json.Unmarshal(res.Body, &login) != nil {
		return credential{}, errors.New("GLM 国际版登录响应格式异常")
	}
	bizToken := login.AccessToken
	if bizToken == "" {
		bizToken = login.AccessToken2
	}
	if bizToken == "" {
		bizToken = login.Data.AccessToken
	}
	if bizToken == "" {
		return credential{}, errors.New("GLM 国际版未返回业务访问令牌")
	}
	host := globalHost
	auth := "Bearer " + bizToken
	orgID, projID, email, err := c.customerInfo(host, auth)
	if err != nil {
		return credential{}, err
	}
	keyID, secret, err := c.findOrCreateAPIKey(host, auth, orgID, projID)
	if err != nil {
		return credential{}, err
	}
	if email == "" {
		email = t.Email
	}
	k := credential{Type: provider, Provider: provider, APIKey: keyID, Secret: secret, JWT: t.JWT, OAuthAccessToken: t.ZaiAccess, BizToken: bizToken, CustomerID: t.CustomerID, UserID: t.UserID, Email: email, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	k.Label = providerLabel(provider)
	return k, nil
}
