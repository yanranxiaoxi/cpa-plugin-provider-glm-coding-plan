# GLM Coding Plan Provider

CPA v8 原生插件，接入 **GLM Coding Plan 中国版（BigModel）** 与 **国际版（Z.AI）**。插件通过 ZCode 官方 CLI OAuth 流程登录，再从 OAuth 得到的账号凭据换取同账号下的 Coding Plan API Key 与 Secret，不需要用户粘贴账号密码。

| 项目 | 值 |
|---|---|
| 插件 ID | `provider-glm-coding-plan` |
| 执行器 ID | `glm-coding-plan` |
| 中国版账号类型 | `glm-coding-plan-cn` |
| 国际版账号类型 | `glm-coding-plan-global` |
| CPAMC OAuth 入口 | `GLM Coding Plan (CN)` / `GLM Coding Plan (Global)` |
| 模型标签 | `glm` |
| 模型目录 | 动态获取，无内置模型名单 |
| 额度 | 动态获取，不内置套餐额度 |
| 推理协议 | Anthropic Messages 直通；Chat Completions / Responses 由 CPA 转换 |

## 登录

在 CPAMC 的 **OAuth 登录**页面选择对应区域并点击登录。插件会：

1. 调用 ZCode CLI OAuth 登录入口，生成一个约 5 分钟有效的浏览器授权链接。
2. 浏览器授权成功后，轮询得到账号 OAuth JWT 和区域凭据。
3. 在中国版使用 BigModel 关联凭据、国际版使用 Z.AI 业务凭据，查询默认机构与项目。
4. 在该项目中查找或创建名为 `zcode-api-key` 的 Coding Plan API Key，并保存 API Key 与 Secret。

**注意：** BigModel 的旧 Key Secret 读取接口已不可用。如果项目里已经存在旧的 `zcode-api-key`，再次登录时会创建 `zcode-api-key-<随机后缀>` 新 Key 并取得其 Secret；这些 Key 可在智谱控制台管理或删除。插件不会保存账号密码。

OAuth 流程、`zcode-api-key` 名称及默认机构/项目的取法参考了公开的 ZCode 客户端实现；本插件不依赖 ZCode 桌面端、额外 Node 服务或验证码侧车。中国版和国际版的令牌、密钥、缓存、额度互不混用。

## 动态模型

登录后请求：

- 中国版：`GET https://open.bigmodel.cn/api/coding/paas/v4/models`
- 国际版：`GET https://api.z.ai/api/coding/paas/v4/models`

模型集合完全以上游响应为准，**不存在任何硬编码模型清单**。上游当前返回的模型会全部注册；模型 ID 保留上游原始大小写。插件不会以用户请求的模型名扩充目录。上下文、输入模态和 Thinking 能力优先使用上游返回字段；上游缺省时尝试用公开的 [models.dev](https://models.dev) 区域目录补充，公开请求不携带任何用户凭据。公开元数据不可用不会使账号模型目录失效。

模型目录按凭据缓存约 5 分钟，执行推理前会校验请求模型仍在当前目录中。目录为空、密钥无效或上游不可用时不会回退到其他模型或付费端点。

## 额度

个人版刷新额度时附带只读查询重置卡，按 5 小时、周分别显示可用张数；能确定到期时间时显示最近到期（北京时间）。[社区接口参考](https://github.com/yetone/magpie/blob/26c676e/internal/provider/zhipu_resets_test.go)，并非稳定公开契约；没有权限、缺少字段或请求失败时不显示该项，不影响额度。未识别时不代表没有卡。刷新不使用卡。需要用卡请前往[中国版用量统计](https://bigmodel.cn/coding-plan/personal/usage)或[国际版用量统计](https://z.ai/manage-apikey/coding-plan/personal/usage)确认；周卡同时恢复 5 小时额度，重算周期。使用后再刷新。

额度接口：

- 中国版：`GET https://open.bigmodel.cn/api/monitor/usage/quota/limit`
- 国际版：`GET https://api.z.ai/api/monitor/usage/quota/limit`

解析 `CREDIT_LIMIT`、旧 `TOKENS_LIMIT` 和 `TIME_LIMIT`，按 `unit`/`number` 识别 5 小时、7 天、每月等窗口；旧格式没有周期字段时按两条 `TOKENS_LIMIT` 的顺序兼容 5 小时和每周。显示剩余积分与百分比，积分最多保留两位小数且不使用科学计数法，重置时间转成 RFC3339 UTC。未知字段不会伪造为零。

若账号额度接口返回不了 Coding Plan 窗口（例如体验套餐或 start-plan 账号），插件会尝试用 OAuth JWT 查询 `zcode.z.ai` 的体验套餐余额并展示实际余额。额度查询失败会返回错误提示，不会显示为“已用尽”。

## 推理与错误

执行器声明输入/输出格式为 `anthropic`，直接向当前区域的 Coding Plan Anthropic 端点发送请求：

- 中国版：`https://open.bigmodel.cn/api/anthropic/v1/messages`
- 国际版：`https://api.z.ai/api/anthropic/v1/messages`

请求携带 `x-api-key`、`Authorization: Bearer`（均为 `apiKey.secret`）、`anthropic-version`，以及 ZCode 的 User-Agent / App 版本 / Platform / App-Id 头；保留 CPA 传入的 `anthropic-beta`。模型 ID 使用上游目录返回值，不额外改写。

明确识别 GLM 业务错误：`1302`/`1305` 和普通限流映射为临时限流，`1308`/`1310`/`1316`–`1321`/`1005` 或不含歧义的额度耗尽文本映射为凭据级 `credential_quota`，`1309` 为套餐过期，`1301` 为内容安全拒绝，`1113` 为余额/资源包不足。普通 403 不会被误判为额度耗尽；响应中的 `Retry-After` 会保留。

## 安全与范围

- 仅使用用户自己的账号和订阅权益；不共享账号、不转售、不绕过平台计费。OAuth 登录生成的是该账号的普通 Coding Plan API Key，后续请求使用该 Key；不会把 OAuth JWT 当作普通 API Key 用于推理。
- 不实现 start-plan 自动领取、验证码侧车、跨渠道自动回退、支付或超额消费功能。
- 建议只用个人账号调试，妥善保管 CPA 的 `auth` 目录和管理密钥；不要把 OAuth 授权链接、账号凭据写入日志或公开场合。
- 订阅与接口行为以智谱官方文档和实际账号为准；中国版与国际版使用说明、计费规则可能不同。

## 构建与测试

```sh
go test -race -mod=readonly ./...
mkdir -p dist
CGO_ENABLED=1 go build -buildmode=c-shared -trimpath \
  -ldflags '-s -w -X main.version=0.1.0-dev' \
  -o dist/provider-glm-coding-plan.so .
```

Linux 发布需要 `CGO_ENABLED=1`。仓库的 GitLab CI 使用 `[linux, docker]` Runner：main 分支发布 Linux amd64 Nightly，`v*` 标签构建 Linux/macOS/Windows × amd64/arm64，并由统一注册表收录。发布前请在本地用真实账号完成登录、目录、额度和一次低成本推理验证。

## 第三方参考

协议实现参考了公开的 ZCode / GLM Coding Plan 客户端与社区插件，详见 `NOTICE`。本仓库与智谱、Z.AI、ZCode 官方无隶属关系。
