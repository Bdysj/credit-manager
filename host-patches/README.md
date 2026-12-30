# CLIProxyAPI 宿主补丁

`cliproxyapi.patch` 包含三项修改，已在 v8.1.11、v8.1.40、v8.1.41 上套用并编译通过：

- 把语音会话的用量交给插件。官方版不会这样做。
- `DISABLE_MANAGEMENT_IP_BAN=true` 时，管理密钥输错多次也不封 IP。
- 插件商店隐藏已安装插件在其他来源的同名条目。已安装来源拉取失败时不隐藏。

语音用量的来源和计费方式：

| 入口 | 用量来源 | 插件计费方式 |
|---|---|---|
| `GET /v1/realtime`（WebSocket） | 每次 `response.done` 里的 Token | 文本、音频、图片分别按 OpenAI 官方单价 |
| `POST /v1/live`（WebRTC） | 宿主旁听通话的 `session.usage.updated` | 通话时长，每分钟 0.05 美元 |

没有打补丁的宿主仍可使用本插件，只是没有语音记录。

## 编译

```bash
VERSION=v8.1.41
git clone --depth 1 --branch $VERSION https://github.com/router-for-me/CLIProxyAPI.git
cd CLIProxyAPI
git apply ../host-patches/cliproxyapi.patch
CGO_ENABLED=1 go build -ldflags="-s -w -X main.Version=$VERSION -X main.Commit=$(git rev-parse --short=7 HEAD)-magicbyte" -o CLIProxyAPI ./cmd/server
```

用编译结果替换同版本官方镜像里的 `/CLIProxyAPI/CLIProxyAPI`。直接换成新的官方镜像会丢掉补丁，需要对新版本重新套用并编译。

## 限制

- 额度和可用模型只在通话开始时检查，通话中途超额不会挂断。
- WebRTC 开始前插件看不到请求正文，因此统一按 `gpt-live-1-codex` 检查可用模型。
- 后端模型用量（`backend_model_usage`）的字段没有公开文档，实测一直为空，解析按常见字段名处理。
