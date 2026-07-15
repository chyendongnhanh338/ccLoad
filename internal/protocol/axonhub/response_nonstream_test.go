package axonhub

import (
	"context"
	"encoding/json"
	"testing"

	"ccLoad/internal/protocol"
)

func TestTranslateResponseNonStream_AnthropicToOpenAI(t *testing.T) {
	raw := []byte(`{
		"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-6",
		"content":[{"type":"text","text":"hello"}],
		"stop_reason":"end_turn",
		"usage":{"input_tokens":3,"output_tokens":1}
	}`)
	out, err := translateResponseNonStream(
		context.Background(),
		protocol.Anthropic, protocol.OpenAI,
		"claude-sonnet-4-6", nil, nil, raw,
	)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["choices"]; !ok {
		t.Fatalf("expected choices: %s", out)
	}
}

func TestTranslateResponseNonStream_SameProtocol(t *testing.T) {
	raw := []byte(`{"ok":true}`)
	out, err := translateResponseNonStream(context.Background(), protocol.OpenAI, protocol.OpenAI, "m", nil, nil, raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(raw) {
		t.Fatalf("passthrough failed")
	}
}
