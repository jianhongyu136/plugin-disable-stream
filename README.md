# Disable Stream

[中文说明](README_CN.md) · [Configuration](config.example.yaml) · [Notices](NOTICE.md)

This CLIProxyAPI v8 plugin uses `model.route` and a static executor to handle selected HTTP streaming requests. It calls `host.model.execute` with the provider's native response protocol, then converts the full JSON reply into stream chunks for the client. The first content event waits for the complete response. The plugin rejects invalid replies and JSON bodies larger than 50 MiB after the host callback completes.

## Install

Download the library for your platform from [GitHub Releases](https://github.com/jianhongyu136/plugin-disable-stream/releases) or [build it locally](#build-and-test). Copy it into the host plugin directory as `disable-stream.dll` on Windows or `disable-stream.so` on Linux. **Remove the platform suffix** from downloaded filenames so CPA selects `plugins.configs.disable-stream`.

Merge the example into the existing `plugins` mapping. Adjust the provider keys and replace the example model aliases before starting CPA. Rules can be reloaded without rebuilding the library.

The first matching rule wins. `models` and `model_aliases` accept case-sensitive `*` and `?` patterns against the full client model name. Empty rules, unmatched models and non-streaming requests pass through. Each rule **pins a provider** before credential selection. Use distinct aliases if several providers expose the same model. A single `*` sends all eligible requests to one provider. CPA manages credentials and retries within that provider. Individual key selection is outside the scope of this plugin.

- `gemini` and `vertex` use the API key `generateContent` path.
- `claude` uses native Messages to avoid upstream streaming during protocol conversion.
- `openai-compatible-<group>` uses Chat Completions with streaming disabled.

Supported clients are HTTP Chat Completions, Responses, Messages and Gemini SSE. Codex upstream, Interactions, image generation, WebSocket and token counting are outside the tested scope. Host payload overrides that force streaming can defeat the setting.

## GitHub releases

Pushing a `v*` tag such as `v1.0.0` runs the [Release workflow](.github/workflows/release.yml). It embeds the full tag in the plugin version and publishes a single GitHub release after tests and builds succeed on Linux amd64, Linux arm64 and Windows amd64. Manual runs upload Actions artifacts only.

## Build and test

Use Go 1.26.10 and a C compiler. Run the following PowerShell commands from the plugin directory.

```powershell
$env:CGO_ENABLED = '1'
go build -trimpath -buildmode=c-shared -ldflags '-s -w' -o dist/disable-stream.dll .
go test ./...
go vet ./...
```

On Linux use `CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -o dist/disable-stream.so .`.

The optional integration tests start an isolated CPA process with temporary settings, synthetic credentials and a loopback mock upstream. Set `CPA_TEST_HOST` to an existing CPA executable or build one from a sibling checkout.

```powershell
go -C ../CLIProxyAPI build -mod=readonly -o ../plugin-disable-stream/.test-bin/cli-proxy-api.exe ./cmd/server
$env:CPA_TEST_HOST = '.\.test-bin\cli-proxy-api.exe'
go test -count=1 -v ./...
```
