package main

import (
	"net/http"
	"slices"
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type executorRequest struct {
	pluginapi.ExecutorRequest
	Callback string `json:"host_callback_id"`
}

type modelRequest struct {
	pluginapi.HostModelExecutionRequest
	Callback string `json:"host_callback_id"`
}

type streamResponse struct {
	Headers http.Header                     `json:"headers"`
	Chunks  []pluginapi.ExecutorStreamChunk `json:"chunks"`
}

func nonStreamingRequest(request executorRequest, selected *rule) modelRequest {
	body := ojson.NewDoc(request.OriginalRequest)
	_ = body.Delete("stream_options")
	if request.SourceFormat == "gemini" {
		_ = body.Delete("stream")
		for _, root := range []string{"toolConfig", "tool_config"} {
			for _, config := range []string{"functionCallingConfig", "function_calling_config"} {
				path := root + "." + config
				_ = body.Delete(path + ".streamFunctionCallArguments")
				_ = body.Delete(path + ".stream_function_call_arguments")
			}
		}
	} else {
		_ = body.Set("stream", false)
	}
	headers := request.Headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	headers.Set("Accept", "application/json")
	headers.Del("Content-Length")
	query := request.Query
	query.Del("alt")
	query.Del("$alt")
	query.Del("stream")
	scope, _ := request.Metadata["caller_scope"].(string)
	path, _ := request.Metadata["request_path"].(string)
	path = strings.Replace(path, ":streamGenerateContent", ":generateContent", 1)
	return modelRequest{Callback: request.Callback, HostModelExecutionRequest: pluginapi.HostModelExecutionRequest{
		EntryProtocol: request.SourceFormat, ExitProtocol: selected.protocol.String(), ForcedProvider: selected.provider,
		Model: request.Model, Stream: false, Body: body.Bytes(), Headers: headers, Query: query, Path: path, CallerScope: scope,
	}}
}

func (plugin *Plugin) executeStream(raw []byte) ([]byte, error) {
	var request executorRequest
	if json.Unmarshal(raw, &request) != nil || strings.TrimSpace(request.Callback) == "" || strings.TrimSpace(request.Model) == "" || !eligible(request.Stream, request.SourceFormat, request.Alt, request.Headers, request.Metadata) || !slices.Contains(formats, request.Format) {
		return failure("invalid_request", "expected a routed streaming model request", 400)
	}
	if !ojson.ValidBytes(request.OriginalRequest) || !ojson.ParseBytes(request.OriginalRequest).IsObject() {
		return failure("invalid_request", "original JSON object is required", 400)
	}
	model, _ := request.Metadata["requested_model"].(string)
	if model == "" {
		model = request.Model
	}
	selected := plugin.config.Load().match(model)
	if selected == nil {
		return failure("rule_unavailable", "no active disable-stream rule", 409)
	}
	nested := nonStreamingRequest(request, selected)
	payload, err := json.Marshal(nested)
	if err != nil || plugin.call == nil {
		return failure("host_unavailable", "cannot execute host callback", 503)
	}
	answer, err := plugin.call(pluginabi.MethodHostModelExecute, payload)
	var response struct {
		OK     bool                                 `json:"ok"`
		Result pluginapi.HostModelExecutionResponse `json:"result"`
		Error  *pluginabi.Error                     `json:"error"`
	}
	if err != nil || json.Unmarshal(answer, &response) != nil {
		return failure("callback_failed", "invalid host callback response", 502)
	}
	if !response.OK {
		if response.Error != nil {
			return json.Marshal(pluginabi.Envelope{Error: response.Error})
		}
		return failure("callback_failed", "non-streaming model execution failed", 502)
	}
	upstream := response.Result
	if upstream.StatusCode >= 400 && upstream.StatusCode <= 599 {
		return failure("upstream_error", http.StatusText(upstream.StatusCode), upstream.StatusCode)
	}
	chunks, err := streamChunks(selected.protocol, translator.FromString(request.Format), request.Model, request.OriginalRequest, upstream.Body)
	if err != nil {
		return failure("invalid_response", err.Error(), 502)
	}
	headers := upstream.Headers
	if headers == nil {
		headers = make(http.Header)
	}
	headers.Del("Content-Length")
	headers.Del("Content-Encoding")
	headers.Del("Transfer-Encoding")
	headers.Set("Content-Type", "text/event-stream")
	return success(streamResponse{Headers: headers, Chunks: chunks})
}
