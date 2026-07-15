package axonhub

import (
	"encoding/json"
	"testing"

	"ccLoad/internal/protocol"
)

func TestTranslateRequest_OpenAIToAnthropic(t *testing.T) {
	in := []byte(`{
		"model":"gpt-4o",
		"messages":[{"role":"user","content":"hi"}],
		"stream":false,
		"max_tokens":64
	}`)
	out, err := translateRequest(protocol.OpenAI, protocol.Anthropic, "claude-sonnet-4-6", in, false)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if m["model"] != "claude-sonnet-4-6" {
		t.Fatalf("model=%v body=%s", m["model"], out)
	}
	if _, ok := m["messages"]; !ok {
		t.Fatalf("missing messages: %s", out)
	}
}

func TestTranslateRequest_SameProtocolPassthrough(t *testing.T) {
	in := []byte(`{"model":"x","messages":[]}`)
	out, err := translateRequest(protocol.OpenAI, protocol.OpenAI, "x", in, false)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Fatalf("passthrough failed: %s", out)
	}
}

func TestTranslateRequest_AllPairs(t *testing.T) {
	bodies := map[protocol.Protocol][]byte{
		protocol.OpenAI: []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":32}`),
		protocol.Anthropic: []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":32}`),
		protocol.Codex: []byte(`{"model":"m","input":[{"role":"user","content":[{"type":"input_text","text":"hi"}]}],"stream":false}`),
		protocol.Gemini: []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`),
	}
	protocols := []protocol.Protocol{protocol.OpenAI, protocol.Anthropic, protocol.Gemini, protocol.Codex}
	for _, from := range protocols {
		for _, to := range protocols {
			if from == to {
				continue
			}
			out, err := translateRequest(from, to, "target-model", bodies[from], false)
			if err != nil {
				t.Fatalf("%s -> %s: %v", from, to, err)
			}
			if len(out) == 0 {
				t.Fatalf("%s -> %s: empty body", from, to)
			}
			var m map[string]any
			if err := json.Unmarshal(out, &m); err != nil {
				t.Fatalf("%s -> %s: invalid json %v body=%s", from, to, err, out)
			}
		}
	}
}
