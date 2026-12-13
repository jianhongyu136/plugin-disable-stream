# Disable Stream

独立的 CLIProxyAPI v8 原生插件。客户端仍可请求流式响应。命中规则后，插件通过 CPA 的 `host.model.execute` 获取上游完整 JSON，再转换成客户端所用的流事件。第一个内容事件需要等上游完成，客户端的首包超时设置应覆盖完整生成时间。

## 安装

1. 从 [GitHub Releases](https://github.com/jianhongyu136/plugin-disable-stream/releases) 下载对应平台的动态库，或按 [构建说明](README.md#build-and-test) 在本地编译。放入 CPA 插件目录时，Windows 文件名用 `disable-stream.dll`，Linux 用 `disable-stream.so`。**请去掉下载文件名中的平台后缀**，以匹配下方的 `disable-stream` 配置键。无需安装 `.h` 文件。
2. 将 [配置示例](config.example.yaml) 中的 `disable-stream` 合并到已有的 `plugins.configs`，启用 `plugins.enabled` 并设置 `plugins.dir`。
3. 替换 `models` 中的示例别名和 `provider`。首次安装后启动或重启 CPA。更新规则时支持宿主热重载，配置无效时插件保留上一份有效规则。

```yaml
plugins:
  enabled: true
  dir: plugins
  configs:
    disable-stream:
      enabled: true
      priority: 0
      rules:
        - provider: gemini
          models: ["my-gemini-*"]
```

`models` 和 `model_aliases` 匹配客户端请求中的完整模型名，可使用 `*` 和 `?`，区分大小写。带前缀或思考后缀的模型也要匹配完整名称。按顺序使用第一条命中的规则。空规则、未匹配模型和普通非流式请求继续走原有路径。

**规则会将请求指定到所填的提供商。** CPA 在选取凭据之前执行模型路由，因此请使用独立的模型别名区分同名上游。`models: ["*"]` 会将所有支持的流式请求送往该规则的提供商。CPA 继续负责该提供商内的凭据选择、重试和网络代理。插件没有按单个密钥开关的能力。

| `provider` | 上游请求 |
| --- | --- |
| `gemini` | Gemini API key，调用 `generateContent` |
| `vertex` | Vertex API key，调用 `generateContent`，去掉流式函数参数开关 |
| `claude` | Claude Messages，使用原生 Claude 返回格式，关闭上游流式 |
| `openai-compatible-gateway` | 名为 `gateway` 的 OpenAI 兼容组，发送非流式 Chat Completions，移除 `stream_options` |

支持 HTTP Chat Completions、Responses、Claude Messages 和 Gemini `streamGenerateContent` 的 SSE 客户端。范围不包括 Codex 上游、Interactions、图像生成、WebSocket 或计数接口。不要用宿主的最终请求体规则重新设置 `stream: true`。插件拒绝无效响应和超过 50 MiB 的完整 JSON，宿主和插件均会在内存中缓冲数据。

## GitHub 发布

推送 `v*` 标签（如 `v1.0.0`）会触发 [Release 工作流](.github/workflows/release.yml)。工作流将完整标签写入插件版本，三个平台全部通过测试和构建后统一发布到 GitHub Releases。手动运行只上传 Actions 构建产物。

| 平台 | 发布文件 | 安装文件名 |
| --- | --- | --- |
| Windows amd64 | `disable-stream-windows-amd64.dll` | `disable-stream.dll` |
| Linux amd64 | `disable-stream-linux-amd64.so` | `disable-stream.so` |
| Linux arm64 | `disable-stream-linux-arm64.so` | `disable-stream.so` |
