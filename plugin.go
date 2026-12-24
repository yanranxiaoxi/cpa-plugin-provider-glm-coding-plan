package main

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	abi "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const (
	executorID     = "glm-coding-plan"
	pluginID       = "provider-glm-coding-plan"
	display        = "GLM Coding Plan"
	cnProvider     = "glm-coding-plan-cn"
	globalProvider = "glm-coding-plan-global"
	cnHost         = "https://open.bigmodel.cn"
	globalHost     = "https://api.z.ai"
	bigmodelHost   = "https://bigmodel.cn"
	zcodeBase      = "https://zcode.z.ai/api/v1"
	appVersion     = "4.0.0"
)

var (
	//go:embed assets/logo.png
	logo []byte
	//go:embed assets/oauth.png
	oauthLogo    []byte
	logoURL      = "data:image/png;base64," + base64.StdEncoding.EncodeToString(logo)
	oauthLogoURL = "data:image/png;base64," + base64.StdEncoding.EncodeToString(oauthLogo)
)

type object = map[string]any
type hostFunc func(string, []byte) ([]byte, error)

type service struct {
	host       hostFunc
	mu         sync.Mutex
	pending    map[string]*pendingLogin
	catalogMu  sync.Mutex
	catalogs   map[[32]byte]*snapshot
	mdMu       sync.Mutex
	mdCatalogs map[string]mdCatalog
}

func newService(host hostFunc) *service {
	return &service{host: host, pending: make(map[string]*pendingLogin), catalogs: make(map[[32]byte]*snapshot), mdCatalogs: make(map[string]mdCatalog)}
}

func (s *service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.pending)
}

func (s *service) Call(method string, raw []byte) []byte {
	result, err := s.dispatch(method, raw)
	if err != nil {
		var detail *abi.Error
		if !errors.As(err, &detail) {
			return failure("glm_coding_plan_error", err.Error())
		}
		b, _ := json.Marshal(abi.Envelope{Error: detail})
		return b
	}
	b, err := json.Marshal(object{"ok": true, "result": result})
	if err != nil {
		return failure("encode", "invalid plugin response")
	}
	return b
}

func (s *service) dispatch(method string, raw []byte) (any, error) {
	var meta struct {
		Callback string `json:"host_callback_id"`
		Stream   string `json:"stream_id"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &meta) != nil {
		return nil, errors.New("invalid RPC request")
	}
	c := client{s.host, meta.Callback}
	switch method {
	case abi.MethodPluginRegister, abi.MethodPluginReconfigure:
		return object{
			"schema_version": abi.SchemaVersion,
			"metadata": api.Metadata{
				Name:             display + " Provider",
				Version:          version,
				Author:           "XiaoXi",
				GitHubRepository: "https://gitlab.soraharu.com/XiaoXi/cpa-plugin-provider-glm-coding-plan",
				Logo:             logoURL,
			},
			"capabilities": object{
				"auth_provider":           true,
				"model_provider":          true,
				"quota_provider":          true,
				"executor":                true,
				"executor_model_scope":    api.ExecutorModelScopeOAuth,
				"executor_input_formats":  []string{"anthropic"},
				"executor_output_formats": []string{"anthropic"},
			},
		}, nil
	case abi.MethodPluginQuiesce:
		s.Close()
		return object{"quiesced": true}, nil
	case abi.MethodPluginShutdown:
		s.Close()
		return object{"shutdown": true}, nil
	case abi.MethodAuthIdentifier:
		return object{
			"identifier":           cnProvider,
			"identifiers":          []string{cnProvider, globalProvider},
			"credential_providers": []string{cnProvider, globalProvider},
			"entries": []api.AuthProviderEntry{
				{Identifier: cnProvider, Name: display + " (CN)", Logo: oauthLogoURL},
				{Identifier: globalProvider, Name: display + " (Global)", Logo: oauthLogoURL},
			},
		}, nil
	case abi.MethodExecutorIdentifier, abi.MethodQuotaIdentifier:
		return object{"identifier": executorID}, nil
	case abi.MethodManagementRegister:
		return object{"resources": []api.ResourceRoute{}, "routes": []api.ManagementRoute{}}, nil
	case abi.MethodManagementHandle:
		return api.ManagementResponse{StatusCode: 404, Body: []byte(`{"message":"not found"}`)}, nil
	case abi.MethodAuthLoginStart:
		var r api.AuthLoginStartRequest
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		provider := r.Provider
		if provider == "" {
			provider = cnProvider
		}
		if !isProvider(provider) {
			return nil, errors.New("invalid provider")
		}
		return s.start(c, provider)
	case abi.MethodAuthLoginPoll:
		var r api.AuthLoginPollRequest
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		return s.poll(c, r.Provider, r.State)
	case abi.MethodAuthParse:
		var r api.AuthParseRequest
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		k, err := parse(r.RawJSON)
		if err != nil {
			return api.AuthParseResponse{}, nil
		}
		return api.AuthParseResponse{Handled: true, Auth: k.auth(r.RawJSON, r.FileName)}, nil
	case abi.MethodAuthRefresh:
		var r api.AuthRefreshRequest
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		k, err := parse(r.StorageJSON)
		if err != nil {
			return nil, err
		}
		auth := k.auth(r.StorageJSON, "")
		if r.AuthID != "" {
			auth.ID = r.AuthID
		}
		return api.AuthRefreshResponse{Auth: auth, NextRefreshAfter: time.Now().Add(12 * time.Hour)}, nil
	case abi.MethodModelStatic:
		return api.ModelResponse{Provider: executorID, Models: []api.ModelInfo{}}, nil
	case abi.MethodModelForAuth:
		var r api.AuthModelRequest
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		if r.AuthProvider != "" && !isProvider(r.AuthProvider) {
			return api.ModelResponse{}, nil
		}
		k, err := parse(r.StorageJSON)
		if err != nil {
			return nil, err
		}
		if r.AuthProvider != "" && r.AuthProvider != k.Type {
			return api.ModelResponse{}, nil
		}
		return s.catalog(c, k, true)
	case abi.MethodQuotaDescribe:
		return api.QuotaDescribeResponse{DisplayName: display, SupportedProviders: []string{cnProvider, globalProvider}}, nil
	case abi.MethodQuotaFetch:
		var r api.QuotaFetchRequest
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		k, err := parse(r.StorageJSON)
		if err != nil {
			return nil, err
		}
		return c.quota(k)
	case abi.MethodExecutorExecute, abi.MethodExecutorExecuteStream:
		var r api.ExecutorRequest
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		return s.execute(c, r, meta.Stream, method == abi.MethodExecutorExecuteStream)
	default:
		return nil, abi.NewError("unsupported_method", "unsupported GLM Coding Plan method", 501)
	}
}

func isProvider(p string) bool {
	return p == cnProvider || p == globalProvider
}

func isCN(p string) bool {
	return p == cnProvider
}

func endpointHost(p string) string {
	if isCN(p) {
		return cnHost
	}
	return globalHost
}

func providerLabel(p string) string {
	if isCN(p) {
		return "GLM Coding Plan (CN)"
	}
	return "GLM Coding Plan (Global)"
}

type client struct {
	host     hostFunc
	callback string
}

func (c client) call(method string, in object, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	raw, err := c.host(method, b)
	var env abi.Envelope
	if err != nil || json.Unmarshal(raw, &env) != nil || !env.OK {
		return fmt.Errorf("CPA %s failed", method)
	}
	if out != nil && json.Unmarshal(env.Result, out) != nil {
		return fmt.Errorf("invalid CPA %s response", method)
	}
	return nil
}

func (c client) hostDo(method, target string, headers http.Header, body []byte) (api.HTTPResponse, error) {
	req := object{
		"host_callback_id": c.callback,
		"url":              target,
		"method":           method,
		"headers":          headers,
		"body":             body,
	}
	var res api.HTTPResponse
	err := c.call(abi.MethodHostHTTPDo, req, &res)
	return res, err
}

func (c client) request(target, token string, body []byte) object {
	hdr := http.Header{"Accept": {"application/json"}, "User-Agent": {"glm-coding-plan-cpa/" + version}}
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	method := "GET"
	if body != nil {
		method = "POST"
		hdr.Set("Content-Type", "application/json")
	}
	return object{"host_callback_id": c.callback, "url": target, "method": method, "headers": hdr, "body": body}
}

func status(code int, headers http.Header) error {
	if code >= 200 && code < 300 {
		return nil
	}
	e := abi.NewError("glm_coding_plan_http", fmt.Sprintf("GLM Coding Plan HTTP %d", code), code)
	e.Retryable = code == 429 || code >= 500
	if n, err := strconv.Atoi(headers.Get("Retry-After")); err == nil && n > 0 {
		e.RetryAfterSeconds = n
	}
	return e
}

func parseBizEnvelope(raw []byte) (json.RawMessage, int, string, error) {
	var env struct {
		Code    json.Number     `json:"code"`
		Status  json.Number     `json:"status"`
		Msg     string          `json:"msg"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
		Success *bool           `json:"success"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return nil, 0, "", errors.New("GLM 响应格式异常")
	}
	code := 0
	if env.Code != "" {
		if n, err := strconv.Atoi(env.Code.String()); err == nil {
			code = n
		}
	} else if env.Status != "" {
		if n, err := strconv.Atoi(env.Status.String()); err == nil {
			code = n
		}
	}
	msg := strings.TrimSpace(env.Message)
	if msg == "" {
		msg = strings.TrimSpace(env.Msg)
	}
	if env.Success != nil && !*env.Success && code == 0 {
		code = -1
	}
	if code != 0 && code != 200 {
		return env.Data, code, msg, fmt.Errorf("GLM 平台错误 %d: %s", code, msg)
	}
	if len(env.Data) > 0 {
		return env.Data, code, msg, nil
	}
	return raw, code, msg, nil
}

func trimJSON(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(string(raw))
}
