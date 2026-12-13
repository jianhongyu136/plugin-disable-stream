package main

import (
	"net/http"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const pluginIdentifier = "disable-stream"

var pluginVersion = "dev"
var formats = []string{"openai", "openai-response", "claude", "gemini"}
var nativePlugin = NewPlugin(nil)

type HostCall func(string, []byte) ([]byte, error)

type Plugin struct {
	call   HostCall
	config atomic.Pointer[config]
}

func NewPlugin(call HostCall) *Plugin { return &Plugin{call: call} }

func success(result any) ([]byte, error) {
	return json.Marshal(map[string]any{"ok": true, "result": result})
}

func failure(code, message string, status int) ([]byte, error) {
	return pluginabi.NewErrorEnvelope(code, message, status)
}

func registration() map[string]any {
	return map[string]any{
		"schema_version": pluginabi.SchemaVersion,
		"metadata": pluginapi.Metadata{Name: "Disable Stream", Version: pluginVersion,
			Author: "Disable Stream contributors", GitHubRepository: "https://github.com/jianhongyu136/plugin-disable-stream",
			ConfigFields: []pluginapi.ConfigField{{Name: "rules", Type: pluginapi.ConfigFieldTypeArray,
				Description: "First matching {provider, models: [glob]} routes a streaming request to the named native provider in non-streaming mode. Empty rules pass through."}}},
		"capabilities": map[string]any{
			"model_router": true, "executor": true, "executor_model_scope": pluginapi.ExecutorModelScopeStatic,
			"executor_input_formats": formats, "executor_output_formats": formats,
		},
	}
}

func eligible(stream bool, format, alt string, headers http.Header, metadata map[string]any) bool {
	if !stream || !slices.Contains(formats, format) || (alt != "" && alt != "sse") || strings.EqualFold(headers.Get("Upgrade"), "websocket") {
		return false
	}
	path, _ := metadata["request_path"].(string)
	return !strings.Contains(path, "/images/") && !strings.Contains(path, "/audio/") && !strings.Contains(path, "/interactions") && !strings.HasSuffix(path, "/compact")
}

func (plugin *Plugin) Handle(method string, raw []byte) (out []byte, err error) {
	defer func() {
		if recover() != nil {
			out, err = failure("plugin_panic", "disable-stream operation failed", 500)
		}
	}()
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		cfg, err := parseConfig(raw)
		if err != nil {
			return failure("invalid_config", err.Error(), 400)
		}
		plugin.config.Store(cfg)
		return success(registration())
	case pluginabi.MethodModelRoute:
		var request struct {
			pluginapi.ModelRouteRequest
			Alt string
		}
		if json.Unmarshal(raw, &request) != nil {
			return failure("invalid_request", "invalid route request", 400)
		}
		decision := pluginapi.ModelRouteResponse{}
		if eligible(request.Stream, request.SourceFormat, request.Alt, request.Headers, request.Metadata) && plugin.config.Load().match(request.RequestedModel) != nil {
			decision = pluginapi.ModelRouteResponse{Handled: true, TargetKind: pluginapi.ModelRouteTargetSelf, Reason: "disable_upstream_stream"}
		}
		return success(decision)
	case pluginabi.MethodExecutorIdentifier:
		return success(map[string]string{"identifier": pluginIdentifier})
	case pluginabi.MethodExecutorExecuteStream:
		return plugin.executeStream(raw)
	case pluginabi.MethodPluginQuiesce, pluginabi.MethodPluginShutdown:
		plugin.config.Store(nil)
		return success(struct{}{})
	default:
		return failure("unknown_method", "unsupported disable-stream method", 501)
	}
}
