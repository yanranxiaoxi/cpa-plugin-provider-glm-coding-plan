package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type modelDescriptor struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	DisplayName      string   `json:"display_name"`
	Description      string   `json:"description"`
	Object           string   `json:"object"`
	OwnedBy          string   `json:"owned_by"`
	Created          int64    `json:"created"`
	ContextLength    int64    `json:"context_length"`
	ContextWindow    int64    `json:"context_window"`
	MaxOutput        int64    `json:"max_output_tokens"`
	MaxCompletion    int64    `json:"max_completion_tokens"`
	MaxTokens        int64    `json:"max_tokens"`
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
	Architecture     struct {
		InputModalities  []string `json:"input_modalities"`
		OutputModalities []string `json:"output_modalities"`
	} `json:"architecture"`
	Capabilities     []string        `json:"capabilities"`
	Tags             []string        `json:"tags"`
	Reasoning        json.RawMessage `json:"reasoning"`
	ReasoningOptions []struct {
		Type   string   `json:"type"`
		Values []string `json:"values"`
	} `json:"reasoning_options"`
	SupportedParameters []string `json:"supported_parameters"`
}

type mdModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Reasoning   bool   `json:"reasoning"`
	ToolCall    bool   `json:"tool_call"`
	Attachment  bool   `json:"attachment"`
	Modalities  struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Limit struct {
		Context int64 `json:"context"`
		Output  int64 `json:"output"`
	} `json:"limit"`
}

type mdCatalog struct {
	Provider string
	Models   map[string]mdModel
	At       time.Time
}

func (c client) fetchPublicJSON(target string) ([]byte, error) {
	h := http.Header{"Accept": {"application/json"}, "User-Agent": {"glm-coding-plan-cpa/" + version}}
	res, err := c.hostDo(http.MethodGet, target, h, nil)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return res.Body, nil
}

func (s *service) mdFor(c client, region string) map[string]mdModel {
	key := "zhipuai-coding-plan"
	if region == globalProvider {
		key = "zai-coding-plan"
	}
	s.mdMu.Lock()
	if m, ok := s.mdCatalogs[key]; ok && time.Since(m.At) < 12*time.Hour {
		s.mdMu.Unlock()
		return m.Models
	}
	s.mdMu.Unlock()
	body, err := c.fetchPublicJSON("https://models.dev/api.json")
	if err != nil {
		return nil
	}
	var raw map[string]struct {
		Models map[string]mdModel `json:"models"`
	}
	if json.Unmarshal(body, &raw) != nil {
		return nil
	}
	out := map[string]mdModel{}
	if item, ok := raw[key]; ok {
		out = item.Models
	}
	s.mdMu.Lock()
	s.mdCatalogs[key] = mdCatalog{Provider: key, Models: out, At: time.Now()}
	s.mdMu.Unlock()
	return out
}

func (c client) models(k credential) (api.ModelResponse, error) {
	out := api.ModelResponse{Provider: k.Type, Models: []api.ModelInfo{}}
	if k.Disabled {
		return out, nil
	}
	token := k.readToken()
	if token == "" {
		return out, errors.New("GLM Coding Plan 凭据缺少令牌，请重新登录")
	}
	target := endpointHost(k.Type) + "/api/coding/paas/v4/models"
	h := http.Header{
		"Accept":        {"application/json"},
		"Authorization": {"Bearer " + token},
		"User-Agent":    {"ZCode/" + appVersion},
	}
	res, err := c.hostDo(http.MethodGet, target, h, nil)
	if err != nil {
		return out, errors.New("GLM 模型目录连接失败")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return out, fmt.Errorf("GLM 模型目录 HTTP %d", res.StatusCode)
	}
	var raw struct {
		Data   []modelDescriptor `json:"data"`
		Object string            `json:"object"`
	}
	if json.Unmarshal(res.Body, &raw) != nil {
		return out, errors.New("GLM 模型目录响应格式异常")
	}
	if len(raw.Data) == 0 {
		return out, errors.New("GLM 模型目录为空")
	}
	md := c.mdForModels(k.Type)
	seen := map[string]bool{}
	for _, m := range raw.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		info := modelInfo(m, md)
		out.Models = append(out.Models, info)
	}
	if len(out.Models) == 0 {
		return out, errors.New("GLM 模型目录没有可用对话模型")
	}
	return out, nil
}

// mdForModels is filled by service-level cache in catalogFor; see addMD below.
func (c client) mdForModels(region string) map[string]mdModel {
	return nil
}

func modelInfo(m modelDescriptor, md map[string]mdModel) api.ModelInfo {
	id := strings.TrimSpace(m.ID)
	found, hasMD := md[id]
	// Some upstream catalogs use upper-case canonical IDs while models.dev uses
	// lower-case; compare case-insensitively without rewriting the upstream ID.
	if !hasMD {
		for k, v := range md {
			if strings.EqualFold(k, id) {
				found, hasMD = v, true
				break
			}
		}
	}
	contextLen := m.ContextLength
	if contextLen == 0 {
		contextLen = m.ContextWindow
	}
	if contextLen == 0 && hasMD {
		contextLen = found.Limit.Context
	}
	maxOut := m.MaxOutput
	if maxOut == 0 {
		maxOut = m.MaxCompletion
	}
	if maxOut == 0 {
		maxOut = m.MaxTokens
	}
	if maxOut == 0 && hasMD {
		maxOut = found.Limit.Output
	}
	in := m.Architecture.InputModalities
	if len(in) == 0 {
		in = m.InputModalities
	}
	if len(in) == 0 && hasMD && len(found.Modalities.Input) > 0 {
		in = found.Modalities.Input
	}
	if len(in) == 0 {
		in = []string{"text"}
	}
	out := m.Architecture.OutputModalities
	if len(out) == 0 {
		out = m.OutputModalities
	}
	if len(out) == 0 && hasMD && len(found.Modalities.Output) > 0 {
		out = found.Modalities.Output
	}
	if len(out) == 0 {
		out = []string{"text"}
	}
	if !slices.Contains(out, "text") {
		out = append(out, "text")
	}
	name := m.DisplayName
	if name == "" {
		name = m.Name
	}
	if name == "" {
		name = found.Name
	}
	desc := m.Description
	if desc == "" && hasMD {
		desc = found.Description
	}
	owner := m.OwnedBy
	if owner == "" {
		if hasMD && found.ID != "" {
			owner = "zai"
		} else {
			owner = "zhipu"
		}
	}
	params := m.SupportedParameters
	if len(params) == 0 {
		params = []string{"stream", "max_tokens", "temperature", "top_p", "tools", "tool_choice"}
		if hasMD && found.Reasoning {
			params = append(params, "reasoning_effort")
		}
	}
	thinking := (*api.ThinkingSupport)(nil)
	reasoning := strings.TrimSpace(string(m.Reasoning))
	if len(m.ReasoningOptions) > 0 && reasoning != "null" {
		thinking = &api.ThinkingSupport{DynamicAllowed: true, ZeroAllowed: true}
	} else if hasMD && found.Reasoning {
		thinking = &api.ThinkingSupport{DynamicAllowed: true, ZeroAllowed: true}
	}
	return api.ModelInfo{
		ID: id, Name: name, DisplayName: cmp.Or(name, id), Description: desc,
		Object: "model", Type: "glm", Created: m.Created, OwnedBy: cmp.Or(owner, "zhipu"),
		ContextLength: max(0, contextLen), MaxCompletionTokens: max(0, maxOut), OutputTokenLimit: max(0, maxOut),
		SupportedGenerationMethods: []string{"chat"},
		SupportedInputModalities:   in, SupportedOutputModalities: out,
		SupportedParameters: params, Thinking: thinking,
	}
}

// ---- short-lived per-credential catalog snapshots ----

type snapshot struct {
	done  chan struct{}
	until time.Time
	out   api.ModelResponse
	err   error
}

func (s *service) catalog(c client, k credential, force bool) (api.ModelResponse, error) {
	if k.Disabled {
		return api.ModelResponse{Provider: k.Type, Models: []api.ModelInfo{}}, nil
	}
	id := sha256.Sum256([]byte(k.Type + "\x00" + k.credentialString()))
	now := time.Now()
	s.catalogMu.Lock()
	if old := s.catalogs[id]; old != nil && (old.until.IsZero() || (!force && now.Before(old.until))) {
		s.catalogMu.Unlock()
		<-old.done
		return old.out, old.err
	}
	for key, v := range s.catalogs {
		if !v.until.IsZero() && !now.Before(v.until) {
			delete(s.catalogs, key)
		}
	}
	entry := &snapshot{done: make(chan struct{})}
	s.catalogs[id] = entry
	s.catalogMu.Unlock()
	defer func() {
		s.catalogMu.Lock()
		defer s.catalogMu.Unlock()
		entry.until = time.Now().Add(5 * time.Minute)
		if entry.err != nil || len(entry.out.Models) == 0 {
			delete(s.catalogs, id)
		}
		close(entry.done)
	}()
	entry.out, entry.err = s.modelsFor(c, k)
	return entry.out, entry.err
}

func (s *service) modelsFor(c client, k credential) (api.ModelResponse, error) {
	out, err := c.models(k)
	if err != nil {
		return out, err
	}
	// Attach optional metadata from models.dev without ever sending credentials.
	md := s.mdFor(c, k.Type)
	for i := range out.Models {
		id := out.Models[i].ID
		var found mdModel
		ok := false
		if v, has := md[id]; has {
			found, ok = v, true
		} else {
			for kk, v := range md {
				if strings.EqualFold(kk, id) {
					found, ok = v, true
					break
				}
			}
		}
		if !ok {
			continue
		}
		if out.Models[i].ContextLength == 0 {
			out.Models[i].ContextLength = found.Limit.Context
		}
		if out.Models[i].MaxCompletionTokens == 0 {
			out.Models[i].MaxCompletionTokens = found.Limit.Output
			out.Models[i].OutputTokenLimit = found.Limit.Output
		}
		if len(found.Modalities.Input) > 0 && (len(out.Models[i].SupportedInputModalities) == 0 || (len(out.Models[i].SupportedInputModalities) == 1 && out.Models[i].SupportedInputModalities[0] == "text")) {
			out.Models[i].SupportedInputModalities = found.Modalities.Input
		}
		if len(out.Models[i].SupportedInputModalities) == 0 {
			out.Models[i].SupportedInputModalities = []string{"text"}
		}
		if out.Models[i].Thinking == nil && found.Reasoning {
			out.Models[i].Thinking = &api.ThinkingSupport{DynamicAllowed: true, ZeroAllowed: true}
		}
		if out.Models[i].Description == "" {
			out.Models[i].Description = found.Description
		}
	}
	return out, nil
}

var _ = http.MethodGet
