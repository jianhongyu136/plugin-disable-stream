package main

import (
	"errors"

	"github.com/MoeForge/moego/ojson"
)

func claudeEvents(body []byte) ([][]byte, error) {
	message := ojson.ParseBytes(body)
	if !message.Get("content").IsArray() || message.Get("stop_reason").String() == "" {
		return nil, errors.New("incomplete Claude message")
	}
	var events [][]byte
	emit := func(kind string, index int, doc *ojson.Doc) {
		_ = doc.Set("type", kind)
		if index >= 0 {
			_ = doc.Set("index", index)
		}
		events = append(events, doc.Bytes())
	}
	start := ojson.NewDocString(`{}`)
	_ = start.SetRaw("message", message.Raw)
	_ = start.SetRaw("message.content", "[]")
	_ = start.SetRaw("message.stop_reason", "null")
	_ = start.SetRaw("message.stop_sequence", "null")
	_ = start.Set("message.usage.output_tokens", 0)
	emit("message_start", -1, start)
	for index, block := range message.Get("content").Array() {
		open := ojson.NewDocString(`{}`)
		_ = open.SetRaw("content_block", block.Raw)
		var deltas []*ojson.Doc
		add := func(kind, field, value string) {
			delta := ojson.NewDocString(`{}`)
			_ = delta.Set("delta.type", kind)
			_ = delta.Set("delta."+field, value)
			deltas = append(deltas, delta)
		}
		switch block.Get("type").String() {
		case "":
			return nil, errors.New("invalid Claude content block")
		case "text":
			_ = open.Set("content_block.text", "")
			add("text_delta", "text", block.Get("text").String())
		case "thinking":
			_ = open.Set("content_block.thinking", "")
			_ = open.Delete("content_block.signature")
			add("thinking_delta", "thinking", block.Get("thinking").String())
			if signature := block.Get("signature"); signature.Exists() {
				add("signature_delta", "signature", signature.String())
			}
		case "tool_use", "server_tool_use":
			if !block.Get("input").IsObject() {
				return nil, errors.New("invalid Claude tool input")
			}
			_ = open.SetRaw("content_block.input", "{}")
			add("input_json_delta", "partial_json", block.Get("input").Raw)
		}
		emit("content_block_start", index, open)
		for _, delta := range deltas {
			emit("content_block_delta", index, delta)
		}
		emit("content_block_stop", index, ojson.NewDocString(`{}`))
	}
	end := ojson.NewDocString(`{"delta":{"stop_sequence":null}}`)
	for _, field := range []string{"stop_reason", "stop_sequence", "stop_details"} {
		if value := message.Get(field); value.Exists() {
			_ = end.SetRaw("delta."+field, value.Raw)
		}
	}
	if usage := message.Get("usage"); usage.IsObject() {
		_ = end.SetRaw("usage", usage.Raw)
	}
	emit("message_delta", -1, end)
	emit("message_stop", -1, ojson.NewDocString(`{}`))
	return events, nil
}
