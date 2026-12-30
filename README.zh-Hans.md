[English](./README.md) | [简体中文](./README.zh-Hans.md)

# GLM Coding Plan Provider

[GitHub Releases](https://github.com/yanranxiaoxi/cpa-plugin-provider-glm-coding-plan/releases) · [GitLab Releases](https://gitlab.soraharu.com/XiaoXi/cpa-plugin-provider-glm-coding-plan/-/releases)

[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)（CPA）v8 原生插件，用于接入 GLM Coding Plan
中国版（[BigModel](https://bigmodel.cn/)）与国际版（[Z.AI](https://z.ai/)）。通过 ZCode 官方 CLI 的 OAuth 流程在浏览器中登录。

本项目为非官方插件，与智谱、Z.AI 或 ZCode 无隶属关系。

## 特性

| 功能 | 说明 |
|---|---|
| **双版本** | 登录入口、账号类型和接口地址各自独立，令牌、密钥和额度互不混用 |
| **动态模型目录** | 以上游响应为准，没有内置名单 |
| **额度** | 显示 5 小时及每周积分，账号有权限时显示个人重置卡 |
| **协议** | Anthropic Messages 直通，Chat Completions 与 Responses 由 CPA 转换 |

## 快速开始

需要支持插件的 CPA v8 及其管理面板 CPAMC。

### 1. 安装

将以下设置合并到 CPA 的现有配置中。示例使用 GitLab 正式源；如需 GitHub Releases 或 Nightly，请用下表中的对应地址替换示例地址。重启 CPA，在 CPAMC 插件商店安装并启用 `provider-glm-coding-plan`。

```yaml
plugins:
  enabled: true
  store-sources:
    - https://cpa.registry.soraharu.com/registry.json
```

<details>
<summary>手动安装</summary>

从上方任一发布页下载适用于 CPA 所在系统和处理器架构的 ZIP。对照同一版本的 `checksums.txt`（GitHub）或 `SHA256SUMS`（GitLab）校验 ZIP 的 SHA-256。只解压根目录下的动态库，保留原文件名，例如
`plugins/linux/amd64/provider-glm-coding-plan.so`（macOS 为 `.dylib`，Windows 为 `.dll`）。合并以下配置并重启 CPA：

```yaml
plugins:
  enabled: true
  configs:
    provider-glm-coding-plan:
      enabled: true
```

</details>

| 通道 | 平台 | 插件源 |
|---|---|---|
| GitLab Stable | Linux、macOS 12+、Windows，amd64 与 arm64 | `https://cpa.registry.soraharu.com/registry.json` |
| GitHub Releases | Linux、macOS 12+、Windows，amd64 与 arm64 | `https://cpa.registry.soraharu.com/github/registry.json` |
| Nightly | Linux amd64 | `https://cpa.registry.soraharu.com/nightly/registry.json` |

同一插件只选一个源。Linux 包需要 glibc 2.17 及以上，不支持 Alpine 等 musl 系统。

### 2. 接入账号

在 CPAMC 中打开 **OAuth 登录**，选择已开通 Coding Plan 的站点。在链接过期前完成浏览器授权，并保持管理页打开。插件会轮询授权结果，无需粘贴 API Key 或回调链接。

| 入口 | 账号类型 | 接口域名 |
|---|---|---|
| GLM Coding Plan (CN) | `glm-coding-plan-cn` | `open.bigmodel.cn` |
| GLM Coding Plan (Global) | `glm-coding-plan-global` | `api.z.ai` |

随后插件会在默认项目中查找或创建名为 `zcode-api-key` 的 Coding Plan API Key。BigModel 已不支持读取旧 Key 的 Secret，
因此再次登录时可能新建名为 `zcode-api-key-<随机后缀>` 的 Key，不用的 Key 可在控制台删除。

### 3. 确认结果

在 **认证文件** 中确认账号已保存并查看模型列表，再到 **额度管理** 刷新用量。首次测试请选择该账号实际列出的模型，发送一条简短消息；请求可能消耗额度。

自 v1.0.3 起，执行器与额度服务按区域注册。若自定义路由仍引用共享标识 `glm-coding-plan`，请改用 `glm-coding-plan-cn` 或 `glm-coding-plan-global`。已有分区凭据无需更换。

## 模型

- 上游返回的模型全部注册，并保留原始 ID。目录按凭据缓存约 5 分钟，每次请求前都会校验。
- 缺少上下文、模态或思考能力信息时，从公开的 [models.dev](https://models.dev) 目录补充，该请求不携带任何凭据。
- 目录为空或不可用时，不会回退到其他模型或付费端点。

## 额度

- 按上游返回的窗口显示剩余积分与百分比，未知字段不会显示为零。
- 没有 Coding Plan 窗口的体验账号，改为显示体验套餐余额。
- 体验余额使用独立 JWT。余额认证失败（401）时请重新进行浏览器登录，403 请检查套餐权限，连接错误请稍后重试。CPA「续期」不会换发这些凭据；额度查询失败本身不会禁用推理密钥。
- 重置卡为只读：只显示张数和最近到期时间，不会使用卡。未显示不代表没有卡。用卡请前往[中国版](https://bigmodel.cn/coding-plan/personal/usage)或[国际版](https://z.ai/manage-apikey/coding-plan/personal/usage)用量页面。

## 错误码

| 上游错误码 | 含义 |
|---|---|
| `1302`、`1305` | 临时限流 |
| `1005`、`1308`、`1310`、`1316`–`1321` | 额度用尽，冷却该凭据 |
| `1309` | 套餐过期 |
| `1301` | 内容安全拒绝 |
| `1113` | 余额或资源包不足 |

普通 403 不会被当作额度用尽，`Retry-After` 会保留。

## 安全

- 认证文件等同于账号访问权限。请限制认证文件和管理面板的访问，切勿提交、分享或写入日志。
- 不要分享登录链接。CPA 可从公网访问时，请使用 HTTPS。
- 插件不会索取或保存账号密码。推理使用 Coding Plan API Key，而不是 OAuth 令牌。
- 不提供领取体验套餐、处理验证码、支付或超额消费功能。
- 上游接口与条款可能变化，请确认你的使用方式符合平台规定。

## 开发

需要 Go 1.26.12、CGO 和 C 编译器。以 Linux 为例：

```sh
go test -race -mod=readonly ./...
mkdir -p dist
CGO_ENABLED=1 go build -mod=readonly -trimpath -buildmode=c-shared \
  -ldflags '-s -w -X main.version=0.1.0-dev' \
  -o dist/provider-glm-coding-plan.so .
```

| 触发 | 发布内容 |
|---|---|
| 推送 `main` | Linux amd64 Nightly，只保留最新一个 |
| `vX.Y.Z` 标签 | GitLab 发布 6 个平台的正式包，独立作业将相同 ZIP 同步到 GitHub Releases |

两者都会刷新[插件注册表](https://gitlab.soraharu.com/XiaoXi/cpa-plugins-registry)，旧包的保留规则也见该仓库。

## 许可证

[MIT](LICENSE)。再分发时请保留 [NOTICE](NOTICE)。服务商名称与图标仅用于标识。

协议实现的参考来源见 [NOTICE](NOTICE)。
