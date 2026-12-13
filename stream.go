package main

import (
	"bytes"
	"context"
	"errors"
	"strconv"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin"
)

const maxResponseBytes = 50 << 20

func streamChunks(from, to translator.Format, model string, original, body []byte) ([]pluginapi.ExecutorStreamChunk, error) {
	if len(body) > maxResponseBytes || !ojson.ValidBytes(body) {
		return nil, errors.New("invalid or oversized non-streaming response")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, body); err != nil {
		return nil, errors.New("invalid upstream JSON")
	}
	body = compact.Bytes()
	if !ojson.ParseBytes(body).IsObject() || ojson.GetBytes(body, "error").IsObject() {
		return nil, errors.New("expected a successful model response")
	}
	var events [][]byte
	var err error
	switch from {
	case translator.FormatGemini:
		candidates := ojson.GetBytes(body, "candidates").Array()
		if len(candidates) == 0 && ojson.GetBytes(body, "promptFeedback.blockReason").String() == "" {
			return nil, errors.New("missing Gemini candidates")
		}
		for _, candidate := range candidates {
			if candidate.Get("finishReason").String() == "" {
				return nil, errors.New("incomplete Gemini candidate")
			}
		}
		events = [][]byte{body}
		if to == translator.FormatOpenAI && len(candidates) > 0 {
			content := ojson.NewDoc(bytes.Clone(body))
			finish := ojson.NewDoc(bytes.Clone(body))
			_ = content.Delete("usageMetadata")
			for index := range candidates {
				path := "candidates." + strconv.Itoa(index)
				_ = content.Delete(path + ".finishReason")
				_ = finish.Delete(path + ".content")
			}
			events = [][]byte{content.Bytes(), finish.Bytes()}
		}
	case translator.FormatOpenAI:
		events, err = chatEvents(body)
	case translator.FormatClaude:
		events, err = claudeEvents(body)
	default:
		return nil, errors.New("unsupported provider protocol")
	}
	if err != nil {
		return nil, err
	}
	if from != to {
		registry := builtin.Registry()
		if !registry.HasStreamResponseTransformer(to, from) {
			return nil, errors.New("unsupported client protocol")
		}
		if from != translator.FormatClaude {
			events = append(events, []byte("[DONE]"))
		}
		var state any
		var translated [][]byte
		for _, event := range events {
			if from != translator.FormatGemini {
				event = append([]byte("data: "), event...)
			}
			frames := registry.TranslateStream(context.Background(), from, to, model, original, original, event, &state)
			translated = append(translated, frames...)
		}
		events = translated
	} else if from == translator.FormatClaude {
		for index, event := range events {
			frame := []byte("event: " + ojson.GetBytes(event, "type").String() + "\ndata: ")
			events[index] = append(append(frame, event...), '\n', '\n')
		}
	}
	var chunks []pluginapi.ExecutorStreamChunk
	for _, event := range events {
		if len(event) > 0 {
			chunks = append(chunks, pluginapi.ExecutorStreamChunk{Payload: event})
		}
	}
	if len(chunks) == 0 {
		return nil, errors.New("empty translated stream")
	}
	return chunks, nil
}

func chatEvents(body []byte) ([][]byte, error) {
	choices := ojson.GetBytes(body, "choices").Array()
	if len(choices) == 0 {
		return nil, errors.New("missing chat completion choices")
	}
	content := ojson.NewDoc(bytes.Clone(body))
	finish := ojson.NewDoc(bytes.Clone(body))
	_ = content.Set("object", "chat.completion.chunk")
	_ = finish.Set("object", "chat.completion.chunk")
	_ = content.Delete("usage")
	for index, choice := range choices {
		message := choice.Get("message")
		if !message.IsObject() || choice.Get("finish_reason").String() == "" {
			return nil, errors.New("incomplete chat completion choice")
		}
		path := "choices." + strconv.Itoa(index)
		_ = content.SetRaw(path+".delta", message.Raw)
		_ = content.Delete(path + ".message")
		_ = content.SetRaw(path+".finish_reason", "null")
		for toolIndex := range message.Get("tool_calls").Array() {
			_ = content.Set(path+".delta.tool_calls."+strconv.Itoa(toolIndex)+".index", toolIndex)
		}
		_ = finish.Delete(path + ".message")
		_ = finish.Delete(path + ".logprobs")
		_ = finish.SetRaw(path+".delta", "{}")
	}
	return [][]byte{content.Bytes(), finish.Bytes()}, nil
}
