package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/MoeForge/moego/regexp"
)

const peerConfig = `    privacy-filter:
      enabled: true
      priority: 100
      mode: %s
      token_label: PRIVATE
      builtin_rules_enabled: false
      custom_value_rules:
        - {name: city, regex: 'BOUNDARY-[A-Z]{12}'}
    tool-emulation:
      enabled: true
      priority: 10
      fence_token: SEED1234
      rules:
        - {provider: openai-compatible-local, models: [mock-chat]}
        - {provider: claude, models: [mock-claude]}
        - {provider: gemini, models: [mock-gemini]}
        - {provider: vertex, models: [mock-vertex]}
`

const marker = "BOUNDARY-ABCDEFGHIJKL"

var toolBodies = map[string]string{
	"chat":      `{"model":"MODEL","stream":true,"messages":[{"role":"user","content":"weather for BOUNDARY-ABCDEFGHIJKL"}],"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}],"tool_choice":"required"}`,
	"responses": `{"model":"MODEL","stream":true,"input":"weather for BOUNDARY-ABCDEFGHIJKL","tools":[{"type":"function","name":"get_weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}],"tool_choice":"required"}`,
	"claude":    `{"model":"MODEL","stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"weather for BOUNDARY-ABCDEFGHIJKL"}]}],"max_tokens":500,"tools":[{"name":"get_weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}}}}],"tool_choice":{"type":"any"}}`,
	"gemini":    `{"contents":[{"role":"user","parts":[{"text":"weather for BOUNDARY-ABCDEFGHIJKL"}]}],"tools":[{"functionDeclarations":[{"name":"get_weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}]}],"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}}`,
}

func TestPluginCompatibility(test *testing.T) {
	host := os.Getenv("CPA_TEST_HOST")
	if host == "" || os.Getenv("CPA_TEST_PEERS") == "" {
		test.Skip("set CPA_TEST_HOST and CPA_TEST_PEERS to run the three-plugin tests")
	}
	opaque := regexp.MustCompile(`<PRIVATE_[0-9a-f]{16}>`)
	calls := make(chan upstreamCall, 32)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		calls <- upstreamCall{request.URL.RequestURI(), string(body)}
		response := ojson.NewDocString(chatReply)
		decoded := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(string(body))
		value := opaque.FindString(decoded)
		if strings.Contains(decoded, "get_weather") {
			value = "<CPA_TC|get_weather|SEED1234>\n<CPA_TA|city|SEED1234>\n" + value + "\n</CPA_TA|SEED1234>\n</CPA_TC|SEED1234>"
		}
		switch {
		case strings.HasSuffix(request.URL.Path, "/messages"):
			response = ojson.NewDocString(claudeReply)
			_ = response.Set("content.0.text", value)
		case strings.Contains(request.URL.Path, "generateContent"):
			response = ojson.NewDocString(geminiReply)
			_ = response.Set("candidates.0.content.parts.0.text", value)
		default:
			_ = response.Set("choices.0.message.content", value)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Write(response.Bytes())
	}))
	test.Cleanup(upstream.Close)
	test.Run("filter", func(test *testing.T) {
		base := startHost(test, host, upstream.URL, fmt.Sprintf(peerConfig, "filter"))
		for _, model := range []string{"mock-chat", "mock-claude", "mock-gemini", "mock-vertex"} {
			for _, protocol := range entries {
				for _, tools := range []bool{false, true} {
					test.Run(fmt.Sprintf("%s/%s/tools-%t", model, protocol.name, tools), func(test *testing.T) {
						entry := protocol
						entry.body = strings.ReplaceAll(entry.body, "hello", marker)
						if tools {
							entry.body = toolBodies[entry.name]
						}
						test.Cleanup(func() {
							for len(calls) > 0 {
								test.Errorf("extra upstream request %s", (<-calls).body)
							}
						})
						answer := post(test, base, entry, model)
						call := nextCall(test, calls)
						doc := ojson.Parse(call.body)
						if strings.Contains(call.body, marker) || !strings.Contains(call.body, "PRIVATE_") || doc.Get("tools").Exists() || strings.Contains(call.path, "streamGenerateContent") || doc.Get("stream").Bool() || doc.Get("stream_options").Exists() {
							test.Errorf("combined upstream mismatch %s", call.body)
						}
						if !strings.Contains(answer, marker) || strings.Contains(answer, "PRIVATE_") || strings.Contains(answer, "CPA_TC") || !strings.Contains(answer, entry.terminal) || (tools && !strings.Contains(answer, "get_weather")) {
							test.Errorf("combined downstream mismatch %s", answer)
						}
					})
				}
			}
		}
	})
	test.Run("block", func(test *testing.T) {
		base := startHost(test, host, upstream.URL, fmt.Sprintf(peerConfig, "block"))
		request, err := http.NewRequest("POST", base+entries[0].path, strings.NewReader(strings.ReplaceAll(toolBodies["chat"], "MODEL", "mock-chat")))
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
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode < 400 || strings.Contains(string(data), marker) || len(calls) > 0 {
			test.Fatalf("privacy rejection failed, status %d, calls %d", response.StatusCode, len(calls))
		}
	})
}
