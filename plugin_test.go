package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func invoke(test *testing.T, plugin *Plugin, method string, value any) pluginabi.Envelope {
	test.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		test.Fatal(err)
	}
	answer, err := plugin.Handle(method, data)
	if err != nil {
		test.Fatal(err)
	}
	var envelope pluginabi.Envelope
	if err := json.Unmarshal(answer, &envelope); err != nil {
		test.Fatal(err)
	}
	return envelope
}

func configure(test *testing.T, plugin *Plugin, method, settings string) pluginabi.Envelope {
	test.Helper()
	return invoke(test, plugin, method, map[string]any{"schema_version": pluginabi.SchemaVersion, "config_yaml": []byte(settings)})
}

func TestRouteAndReload(test *testing.T) {
	plugin := NewPlugin(nil)
	request := pluginapi.ModelRouteRequest{Stream: true, SourceFormat: "openai", RequestedModel: "prefix/demo-a.1"}
	check := func(expected bool) {
		test.Helper()
		reply := invoke(test, plugin, pluginabi.MethodModelRoute, request)
		var decision pluginapi.ModelRouteResponse
		if !reply.OK || json.Unmarshal(reply.Result, &decision) != nil || decision.Handled != expected || (expected && decision.TargetKind != pluginapi.ModelRouteTargetSelf) {
			test.Fatalf("unexpected decision %s", reply.Result)
		}
	}
	check(false)
	cfg := `enabled: true
store: {source: fixture}
rules:
  - {provider: gemini, model_aliases: ['prefix/demo-?.1']}
  - {provider: claude, models: ['prefix/demo-*']}`
	registered := configure(test, plugin, pluginabi.MethodPluginRegister, cfg)
	if !registered.OK || !ojson.GetBytes(registered.Result, "capabilities.executor").Bool() {
		test.Fatal("registration failed")
	}
	check(true)
	if plugin.config.Load().match(request.RequestedModel).provider != "gemini" {
		test.Fatal("wrong rule selected")
	}
	request.Stream = false
	check(false)
	request.Stream = true
	request.SourceFormat = "interactions"
	check(false)
	request.SourceFormat = "openai"
	request.Metadata = map[string]any{"request_path": "/v1/images/generations"}
	check(false)
	request.Metadata = nil
	request.RequestedModel = "other"
	check(false)
	request.RequestedModel = "prefix/demo-a.1"
	for _, invalid := range []string{"{", "enabled: true\nrules: [{provider: claude}]", "enabled: true\nrules: [{provider: codex, models: ['*']}]"} {
		if configure(test, plugin, pluginabi.MethodPluginReconfigure, invalid).OK {
			test.Fatal("invalid config accepted")
		}
		check(true)
	}
	for _, settings := range []string{"enabled: true", strings.Replace(cfg, "enabled: true", "enabled: false", 1)} {
		if !configure(test, plugin, pluginabi.MethodPluginReconfigure, settings).OK {
			test.Fatal("valid config rejected")
		}
		check(false)
	}
	configure(test, plugin, pluginabi.MethodPluginReconfigure, cfg)
	check(true)
	invoke(test, plugin, pluginabi.MethodPluginQuiesce, struct{}{})
	check(false)
}

func fixtureRequest() executorRequest {
	return executorRequest{Callback: "lease", ExecutorRequest: pluginapi.ExecutorRequest{
		Model: "mock-vertex", SourceFormat: "gemini", Format: "gemini", Stream: true, AuthID: "plugin-auth",
		Query: url.Values{"$alt": {"sse"}, "other": {"kept"}}, Headers: http.Header{"Accept": {"text/event-stream"}},
		OriginalRequest: []byte(`{"contents":[],"tool_config":{"function_calling_config":{"stream_function_call_arguments":true,"mode":"AUTO"}}}`),
		Payload:         []byte(`{"ignore":true}`), Metadata: map[string]any{"caller_scope": "fixture", "request_path": "/v1beta/models/mock-vertex:streamGenerateContent"},
	}}
}

func TestModelCallbackAndFailures(test *testing.T) {
	calls := 0
	plugin := NewPlugin(func(method string, raw []byte) ([]byte, error) {
		calls++
		var nested modelRequest
		if method != pluginabi.MethodHostModelExecute || json.Unmarshal(raw, &nested) != nil {
			test.Fatal("wrong model callback")
		}
		if nested.Callback != "lease" || nested.Stream || nested.AuthID != "" || nested.ForcedProvider != "vertex" || nested.ExitProtocol != "gemini" || nested.CallerScope != "fixture" {
			test.Fatal("incorrect routing")
		}
		if nested.Headers.Get("Accept") != "application/json" || nested.Query.Has("$alt") || nested.Query.Get("other") != "kept" || !strings.HasSuffix(nested.Path, ":generateContent") {
			test.Fatal("incorrect transport")
		}
		if strings.Contains(string(nested.Body), "stream") || !ojson.GetBytes(nested.Body, "contents").Exists() || ojson.GetBytes(nested.Body, "tool_config.function_calling_config.mode").String() != "AUTO" {
			test.Fatalf("incorrect JSON %s", nested.Body)
		}
		switch calls {
		case 1:
			return success(pluginapi.HostModelExecutionResponse{StatusCode: 200, Headers: http.Header{"Content-Length": {"42"}, "Content-Encoding": {"gzip"}, "X-Request-Id": {"fixture"}}, Body: []byte(geminiReply)})
		case 2:
			return json.Marshal(pluginabi.Envelope{Error: &pluginabi.Error{Code: "rate_limit", HTTPStatus: 429, Message: "rate limited", RetryAfterSeconds: 5}})
		default:
			return success(pluginapi.HostModelExecutionResponse{StatusCode: 200, Body: []byte("not JSON")})
		}
	})
	configure(test, plugin, pluginabi.MethodPluginRegister, "enabled: true\nrules: [{provider: vertex, models: ['mock-*']}]")
	execute := func(req executorRequest) pluginabi.Envelope {
		return invoke(test, plugin, pluginabi.MethodExecutorExecuteStream, req)
	}
	request := fixtureRequest()
	reply := execute(request)
	var stream streamResponse
	if !reply.OK || json.Unmarshal(reply.Result, &stream) != nil || len(stream.Chunks) != 1 || string(stream.Chunks[0].Payload) != geminiReply {
		test.Fatalf("bad stream %s", reply.Result)
	}
	if stream.Headers.Get("Content-Type") != "text/event-stream" || stream.Headers.Get("Content-Length") != "" || stream.Headers.Get("Content-Encoding") != "" || stream.Headers.Get("X-Request-Id") != "fixture" {
		test.Fatal("bad stream headers")
	}
	if failed := execute(request); failed.Error == nil || failed.Error.StatusCode() != 429 || failed.Error.RetryAfterSeconds != 5 {
		test.Fatal("lost retry guidance")
	}
	if failed := execute(request); failed.Error == nil || failed.Error.StatusCode() != 502 {
		test.Fatal("expected invalid model reply to be rejected")
	}
	request.OriginalRequest = nil
	if execute(request).OK || calls != 3 {
		test.Fatal("finalized payload reused")
	}
}

func TestToolEvents(test *testing.T) {
	events, err := chatEvents([]byte(`{"choices":[{"index":0,"message":{"tool_calls":[{"id":"a"},{"id":"b"}]},"finish_reason":"tool_calls"}],"usage":{"total_tokens":7}}`))
	if err != nil || len(events) != 2 || ojson.GetBytes(events[0], "choices.0.delta.tool_calls.1.index").Int() != 1 || ojson.GetBytes(events[0], "usage").Exists() || ojson.GetBytes(events[1], "choices.0.finish_reason").String() != "tool_calls" || ojson.GetBytes(events[1], "usage.total_tokens").Int() != 7 {
		test.Fatalf("bad chat events %s", events)
	}
	events, err = claudeEvents([]byte(`{"type":"message","content":[{"type":"thinking","thinking":"thought","signature":"value"},{"type":"tool_use","name":"weather","input":{"city":"Tokyo"}}],"stop_reason":"tool_use","usage":{"output_tokens":8}}`))
	if err != nil || len(events) != 10 || ojson.GetBytes(events[3], "delta.signature").String() != "value" || ojson.GetBytes(events[6], "delta.partial_json").String() != `{"city":"Tokyo"}` || ojson.GetBytes(events[8], "usage.output_tokens").Int() != 8 {
		test.Fatalf("bad Claude events %s", events)
	}
}
