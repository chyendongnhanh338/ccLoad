package axonhub

import (
	"context"
	"strings"
	"testing"

	"ccLoad/internal/protocol"
)

func TestTranslateResponseStream_AnthropicToOpenAI(t *testing.T) {
	events := [][]byte{
		[]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4-6\",\"content\":[],\"usage\":{\"input_tokens\":3,\"output_tokens\":0}}}\n\n"),
		[]byte("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"),
		[]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n"),
		[]byte("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"),
		[]byte("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n"),
		[]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"),
	}

	var state any
	var all []byte
	for _, ev := range events {
		chunks, err := translateResponseStream(
			context.Background(),
			protocol.Anthropic, protocol.OpenAI,
			"claude-sonnet-4-6", nil, nil, ev, &state,
		)
		if err != nil {
			t.Fatalf("stream translate: %v", err)
		}
		for _, c := range chunks {
			all = append(all, c...)
		}
	}
	joined := string(all)
	if !strings.Contains(joined, "choices") && !strings.Contains(joined, "hello") && !strings.Contains(joined, "[DONE]") {
		t.Fatalf("unexpected client stream output: %q", joined)
	}
}
