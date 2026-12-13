package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
)

const fixtureConfig = `config-version: 8
server: {host: 127.0.0.1, port: %d, shutdown-timeout: 0}
management: {disable-control-panel: true}
access: {api-keys: [fixture-client]}
oauth: {auth-dir: '%s/auths'}
routing: {retry: {request-retry: 0}}
api-keys:
  openai-compatibility:
    - name: local
      base-url: '%s/v1'
      keys: [{api-key: fixture-chat}]
      models: [{name: native-chat, alias: mock-chat}, {name: normal, alias: normal}]
  claude:
    - name: local-claude
      base-url: '%s'
      keys: [{api-key: fixture-claude, cloak: {mode: never}}]
      models: [{name: claude-native, alias: mock-claude}]
  gemini:
    - name: local-gemini
      base-url: '%s'
      keys: [{api-key: fixture-gemini}]
      models: [{name: gemini-native, alias: mock-gemini}]
  vertex:
    - name: local-vertex
      base-url: '%s'
      keys: [{api-key: fixture-vertex}]
      models: [{name: vertex-native, alias: mock-vertex}]
plugins:
  enabled: true
  dir: '%s/plugins'
  configs:
    disable-stream:
      enabled: true
      rules:
        - {provider: gemini, models: [mock-gemini]}
        - {provider: vertex, models: [mock-vertex]}
        - {provider: claude, models: [mock-claude]}
        - {provider: openai-compatible-local, models: [mock-chat]}
`

var client = &http.Client{Timeout: 10 * time.Second}

const chatReply = `{"id":"chatcmpl-fixture","object":"chat.completion","created":123456,"model":"native-chat","choices":[{"index":0,"message":{"role":"assistant","content":"mock-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`
const geminiReply = `{"responseId":"fixture","modelVersion":"gemini-native","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"mock-ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2,"totalTokenCount":7}}`
const claudeReply = `{"id":"msg_fixture","type":"message","role":"assistant","model":"claude-native","content":[{"type":"text","text":"mock-ok"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":5,"output_tokens":2}}`

type upstreamCall struct {
	path, body string
}

type clientEntry struct{ name, path, body, terminal string }

var entries = []clientEntry{
	{"chat", "/v1/chat/completions", `{"model":"MODEL","messages":[{"role":"user","content":"hello"}],"stream":true,"stream_options":{"include_usage":true}}`, "[DONE]"},
	{"responses", "/v1/responses", `{"model":"MODEL","input":"hello","stream":true}`, "response.completed"},
	{"claude", "/v1/messages", `{"model":"MODEL","messages":[{"role":"user","content":"hello"}],"max_tokens":100,"stream":true}`, "message_stop"},
	{"gemini", "/v1beta/models/MODEL:streamGenerateContent?alt=sse", `{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"toolConfig":{"functionCallingConfig":{"mode":"AUTO","streamFunctionCallArguments":true}}}`, "finishReason"},
}

func nextCall(test *testing.T, calls chan upstreamCall) upstreamCall {
	test.Helper()
	select {
	case call := <-calls:
		return call
	default:
		test.Fatal("no upstream call")
	}
	return upstreamCall{}
}

func post(test *testing.T, base string, entry clientEntry, model string) string {
	test.Helper()
	request, err := http.NewRequest("POST", base+strings.ReplaceAll(entry.path, "MODEL", model), strings.NewReader(strings.ReplaceAll(entry.body, "MODEL", model)))
	if err != nil {
		test.Fatal(err)
	}
	request.Header.Set("X-Api-Key", "fixture-client")
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		test.Fatal(err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		test.Fatal(err)
	}
	if response.StatusCode != 200 {
		test.Fatalf("HTTP %d %s", response.StatusCode, answer)
	}
	return string(answer)
}

func TestHostIntegration(test *testing.T) {
	host := os.Getenv("CPA_TEST_HOST")
	if host == "" {
		test.Skip("set CPA_TEST_HOST to run against a CPA executable")
	}
	calls := make(chan upstreamCall, 64)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(writer, "invalid request", 400)
			return
		}
		calls <- upstreamCall{request.URL.RequestURI(), string(body)}
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(request.URL.Path, "/messages"):
			io.WriteString(writer, claudeReply)
		case strings.Contains(request.URL.Path, "generateContent"):
			io.WriteString(writer, geminiReply)
		case ojson.GetBytes(body, "stream").Bool():
			writer.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(writer, "data: {\"id\":\"normal\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"direct\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			io.WriteString(writer, chatReply)
		}
	}))
	test.Cleanup(upstream.Close)
	base := startHost(test, host, upstream.URL, "")
	for _, provider := range []struct{ model, endpoint string }{
		{"mock-chat", "/chat/completions"}, {"mock-claude", "/messages"}, {"mock-gemini", "gemini-native:generateContent"}, {"mock-vertex", "vertex-native:generateContent"},
	} {
		for _, entry := range entries {
			test.Run(provider.model+"/"+entry.name, func(test *testing.T) {
				test.Cleanup(func() {
					for len(calls) > 0 {
						<-calls
						test.Error("unexpected additional upstream call")
					}
				})
				answer := post(test, base, entry, provider.model)
				call := nextCall(test, calls)
				doc := ojson.Parse(call.body)
				if !strings.Contains(call.path, provider.endpoint) || strings.Contains(call.path, "alt=sse") || doc.Get("stream").Bool() || doc.Get("stream_options").Exists() || strings.Contains(call.body, "streamFunctionCallArguments") || strings.Contains(call.body, "stream_function_call_arguments") {
					test.Fatalf("unexpected upstream request %s %s", call.path, call.body)
				}
				if !strings.Contains(answer, "mock-ok") || !strings.Contains(answer, "data: ") || !strings.Contains(answer, entry.terminal) || strings.Contains(answer, "data: data:") {
					test.Fatalf("invalid stream %s", answer)
				}
			})
		}
	}
	test.Run("unmatched", func(test *testing.T) {
		answer := post(test, base, entries[0], "normal")
		if !ojson.Get(nextCall(test, calls).body, "stream").Bool() || !strings.Contains(answer, "direct") {
			test.Fatalf("did not pass through: %s", answer)
		}
	})
	test.Run("non-stream", func(test *testing.T) {
		entry := entries[0]
		entry.body = strings.Replace(entry.body, `"stream":true`, `"stream":false`, 1)
		answer := post(test, base, entry, "mock-chat")
		if ojson.Get(nextCall(test, calls).body, "stream").Bool() || ojson.Get(answer, "choices.0.message.content").String() != "mock-ok" {
			test.Fatalf("non-stream changed: %s", answer)
		}
	})
}

func startHost(test *testing.T, host, upstream, extraConfig string) string {
	test.Helper()
	directory := test.TempDir()
	plugins := filepath.Join(directory, "plugins")
	if err := os.Mkdir(plugins, 0700); err != nil {
		test.Fatal(err)
	}
	library := "disable-stream.so"
	if runtime.GOOS == "windows" {
		library = "disable-stream.dll"
	}
	data, err := os.ReadFile(filepath.Join("dist", library))
	if err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugins, library), data, 0600); err != nil {
		test.Fatal(err)
	}
	if extraConfig != "" {
		for _, name := range []string{"privacy-filter", "tool-emulation"} {
			ext := filepath.Ext(library)
			source := filepath.Join("..", "plugin-"+name, "dist", name+"-"+runtime.GOOS+"-"+runtime.GOARCH+ext)
			binary, err := os.ReadFile(source)
			if err != nil {
				test.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(plugins, name+ext), binary, 0600); err != nil {
				test.Fatal(err)
			}
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		test.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		test.Fatal(err)
	}
	config := fmt.Sprintf(fixtureConfig, port, directory, upstream, upstream, upstream, upstream, directory) + extraConfig
	path := filepath.Join(directory, "config.yaml")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		test.Fatal(err)
	}
	host, err = filepath.Abs(host)
	if err != nil {
		test.Fatal(err)
	}
	command := exec.Command(host, "--config", path, "--local-model")
	command.Dir = directory
	var log strings.Builder
	command.Stdout, command.Stderr = &log, &log
	if err := command.Start(); err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
		if test.Failed() {
			test.Log(log.String())
		}
	})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(20 * time.Second)
	for {
		request, _ := http.NewRequest("GET", base+"/v1/models", nil)
		request.Header.Set("X-Api-Key", "fixture-client")
		response, err := client.Do(request)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == 200 {
				return base
			}
		}
		select {
		case <-ticker.C:
		case <-deadline:
			test.Fatal("host startup timed out")
		}
	}
}
