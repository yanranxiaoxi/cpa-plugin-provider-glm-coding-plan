[English](#) | [简体中文](./README.zh-Hans.md)

# GLM Coding Plan Provider

A native [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) (CPA) v8 plugin that connects the
GLM Coding Plan, both the China edition ([BigModel](https://bigmodel.cn/)) and the global edition
([Z.AI](https://z.ai/)). You sign in through the browser with the official ZCode CLI OAuth flow.

This is an unofficial plugin, not affiliated with Zhipu, Z.AI or ZCode.

## Features

| | |
|---|---|
| **Two editions** | Separate sign-in entries, account types and endpoints. Tokens, keys and quota are never mixed |
| **Live model catalogue** | Follows the upstream response, with no built-in list |
| **Quota** | 5-hour and weekly credits, and personal reset cards when the account may view them |
| **Protocol** | Anthropic Messages passed straight through; CPA converts Chat Completions and Responses |

## Quick start

You need CPA v8 with plugin support and its management panel, CPAMC.

### 1. Install

Add the plugin registry to your CPA config, then install and enable `provider-glm-coding-plan` from the plugin store:

```yaml
plugins:
  enabled: true
  store-sources:
    - https://cpa.registry.soraharu.com/registry.json
```

<details>
<summary>Install manually</summary>

Download the package for your platform from [Releases](https://gitlab.soraharu.com/XiaoXi/cpa-plugin-provider-glm-coding-plan/-/releases) and put the library in the
matching plugin directory, for example `plugins/linux/amd64/provider-glm-coding-plan.so` (`.dylib` on macOS,
`.dll` on Windows). Merge this into your config and restart CPA:

```yaml
plugins:
  enabled: true
  configs:
    provider-glm-coding-plan:
      enabled: true
```

</details>

| Channel | Platforms | Registry |
|---|---|---|
| Stable | Linux, macOS 12+, Windows; amd64 and arm64 | `https://cpa.registry.soraharu.com/registry.json` |
| Nightly | Linux amd64 | `https://cpa.registry.soraharu.com/nightly/registry.json` |

Use one channel at a time. Linux builds need glibc 2.17 or later, so Alpine and other musl systems are not supported.

### 2. Connect an account

In CPAMC open **OAuth Login**, pick the entry that matches your account and authorise in the browser within
about 5 minutes.

| Entry | Account type | API host |
|---|---|---|
| GLM Coding Plan (CN) | `glm-coding-plan-cn` | `open.bigmodel.cn` |
| GLM Coding Plan (Global) | `glm-coding-plan-global` | `api.z.ai` |

The plugin then finds or creates a Coding Plan API key named `zcode-api-key` in the default project.
BigModel no longer lets existing secrets be read back, so signing in again may create another key named
`zcode-api-key-<random suffix>`. You can delete unused keys in the console.

### 3. Check the result

The account appears under **Auth Files**, where you can view its models and set aliases or exclusions.
Refresh **Quota Management** to see the balance.

## Models

- Every model returned upstream is registered under its original ID. The catalogue is cached for about 5 minutes per credential and checked before each request.
- Missing context, modality or thinking details are filled in from the public [models.dev](https://models.dev) catalogue. That request carries no credentials.
- If the catalogue is empty or unavailable, the plugin does not fall back to another model or a paid endpoint.

## Quota

- Shows remaining credits and percentages for the windows returned upstream. Unknown fields are not shown as zero.
- Trial accounts without Coding Plan windows show their trial balance instead.
- Trial balances use a separate JWT. A rejected balance login (401) calls for a new browser login, not renewal of the model key. Check permissions on 403 and retry temporary connection errors. CPA refresh does not rotate these credentials; quota errors alone do not disable inference.
- Reset cards are read-only: the plugin shows the count and nearest expiry, and never uses one. A missing entry does not prove you have none. Use cards on the [China](https://bigmodel.cn/coding-plan/personal/usage) or [global](https://z.ai/manage-apikey/coding-plan/personal/usage) usage page.

## Errors

| Upstream code | Meaning |
|---|---|
| `1302`, `1305` | Temporary rate limit |
| `1005`, `1308`, `1310`, `1316`–`1321` | Quota used up; the credential cools down |
| `1309` | Plan expired |
| `1301` | Rejected by content safety |
| `1113` | Insufficient balance or resource pack |

An ordinary 403 is not treated as used-up quota, and `Retry-After` is preserved.

## Security

- Credential files grant access to your account. Restrict who can read them and the management panel, and never commit, share or log them.
- Do not share sign-in links. Use HTTPS when CPA is reachable from a public network.
- Your account password is never requested or stored. Inference uses the Coding Plan API key, not the OAuth token.
- The plugin does not claim trial plans, solve captchas, make payments or spend beyond the plan.
- Upstream APIs and terms may change. Make sure your use is permitted.

## Development

Requires Go 1.26.12, CGO and a C compiler. On Linux:

```sh
go test -race -mod=readonly ./...
mkdir -p dist
CGO_ENABLED=1 go build -mod=readonly -trimpath -buildmode=c-shared \
  -ldflags '-s -w -X main.version=0.1.0-dev' \
  -o dist/provider-glm-coding-plan.so .
```

| Trigger | Published |
|---|---|
| Push to `main` | Nightly for Linux amd64; only the latest is kept |
| `vX.Y.Z` tag | Stable packages for 6 platforms and a GitLab Release |

Both refresh the [plugin registry](https://gitlab.soraharu.com/XiaoXi/cpa-plugins-registry), which also documents how
long older packages are kept.

## Licence

[MIT](LICENSE). Redistributions must keep [NOTICE](NOTICE). The provider's name and icon are used for identification only.

Protocol references are listed in [NOTICE](NOTICE).
