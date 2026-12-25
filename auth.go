package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// credential is the JSON written to CPA's auth directory. The OAuth JWT is kept
// for start-plan/billing compatibility; coding-plan requests use the API key
// and secret resolved through the ZCode OAuth login.
type credential struct {
	Note             string `json:"note,omitempty"`
	Type             string `json:"type"`
	Provider         string `json:"provider,omitempty"`
	APIKey           string `json:"api_key,omitempty"`
	Secret           string `json:"secret,omitempty"`
	JWT              string `json:"jwt,omitempty"`
	OAuthAccessToken string `json:"oauth_access_token,omitempty"`
	BizToken         string `json:"biz_token,omitempty"`
	CustomerID       string `json:"customer_id,omitempty"`
	UserID           string `json:"user_id,omitempty"`
	Email            string `json:"email,omitempty"`
	Label            string `json:"label,omitempty"`
	Disabled         bool   `json:"disabled,omitempty"`
	Prefix           string `json:"prefix,omitempty"`
	Proxy            string `json:"proxy_url,omitempty"`
	CreatedAt        string `json:"created_at,omitempty"`
}

func parse(raw []byte) (credential, error) {
	var k credential
	if json.Unmarshal(raw, &k) != nil {
		return credential{}, errors.New("无效的 GLM Coding Plan 认证文件")
	}
	if k.Type == "" {
		k.Type = k.Provider
	}
	if !isProvider(k.Type) {
		return credential{}, errors.New("不支持的 GLM Coding Plan 账号类型")
	}
	if k.Provider == "" {
		k.Provider = k.Type
	}
	if k.Type != k.Provider {
		return credential{}, errors.New("GLM Coding Plan 认证类型不一致")
	}
	for _, v := range []string{k.APIKey, k.Secret, k.JWT, k.OAuthAccessToken} {
		if len(v) > 8192 || strings.ContainsAny(v, " \t\r\n") {
			return credential{}, errors.New("GLM Coding Plan 认证字段格式无效")
		}
	}
	if k.APIKey == "" && k.JWT == "" {
		return credential{}, errors.New("GLM Coding Plan 认证文件缺少凭据，请重新登录")
	}
	return k, nil
}

func (k credential) credentialString() string {
	if k.Secret != "" {
		return k.APIKey + "." + k.Secret
	}
	return k.APIKey
}

// readToken is used by the model catalog and quota endpoints. Older auth files
// created before the creation response's secret was persisted fall back to the
// OAuth token, which the monitor/catalog endpoints accept.
func (k credential) readToken() string {
	if k.Secret != "" {
		return k.credentialString()
	}
	if k.OAuthAccessToken != "" {
		return k.OAuthAccessToken
	}
	return k.APIKey
}

func (k credential) apiKeyID() string {
	if i := strings.IndexByte(k.APIKey, '.'); i >= 0 {
		return k.APIKey[:i]
	}
	return k.APIKey
}

func (k credential) auth(raw []byte, name string) api.AuthData {
	identity := k.Type + "\x00" + k.APIKey + "\x00" + k.OAuthAccessToken + "\x00" + k.JWT
	sum := sha256.Sum256([]byte(identity))
	id := fmt.Sprintf("%s-%x", k.Type, sum[:10])
	if name == "" {
		name = id + ".json"
	}
	label := providerLabel(k.Type) + " · " + id[len(id)-6:]
	if k.Email != "" {
		label = providerLabel(k.Type) + " · " + k.Email
	}
	meta := object{
		"note":      k.Note,
		"type":      k.Type,
		"label":     label,
		"auth_kind": "oauth",
	}
	if k.Email != "" {
		meta["email"] = k.Email
	}
	if k.UserID != "" {
		meta["user_id"] = k.UserID
	}
	return api.AuthData{
		ID:               id,
		Provider:         k.Type,
		FileName:         name,
		Label:            label,
		Disabled:         k.Disabled,
		Prefix:           k.Prefix,
		ProxyURL:         k.Proxy,
		StorageJSON:      raw,
		Metadata:         meta,
		Attributes:       map[string]string{"auth_provider": k.Type},
		NextRefreshAfter: time.Now().Add(12 * time.Hour),
	}
}
