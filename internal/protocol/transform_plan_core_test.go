package protocol_test

import (
	"testing"

	"ccLoad/internal/protocol"
)

func TestBuildTransformPlan_SupportedDefaults(t *testing.T) {
	plan, err := protocol.BuildTransformPlan(
		protocol.OpenAI, protocol.Anthropic,
		"/v1/chat/completions", "",
		[]byte(`{}`), nil,
		"gpt", "claude", false,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.NeedsTransform {
		t.Fatal("expected NeedsTransform")
	}
	if plan.RequestFamily != protocol.RequestFamilyChatCompletions {
		t.Fatalf("family=%s", plan.RequestFamily)
	}
}

func TestBuildTransformPlan_SameProtocolNoOp(t *testing.T) {
	body := []byte(`{"a":1}`)
	plan, err := protocol.BuildTransformPlan(
		protocol.OpenAI, protocol.OpenAI,
		"/v1/chat/completions", "/v1/chat/completions",
		body, body, "m", "m", true,
	)
	if err != nil {
		t.Fatal(err)
	}
	if plan.NeedsTransform {
		t.Fatal("same protocol should not need transform")
	}
}

func TestSupportsTransform_Matrix(t *testing.T) {
	pairs := [][2]protocol.Protocol{
		{protocol.OpenAI, protocol.Anthropic},
		{protocol.OpenAI, protocol.Gemini},
		{protocol.OpenAI, protocol.Codex},
		{protocol.Anthropic, protocol.OpenAI},
		{protocol.Anthropic, protocol.Gemini},
		{protocol.Anthropic, protocol.Codex},
		{protocol.Gemini, protocol.OpenAI},
		{protocol.Gemini, protocol.Anthropic},
		{protocol.Gemini, protocol.Codex},
		{protocol.Codex, protocol.OpenAI},
		{protocol.Codex, protocol.Anthropic},
		{protocol.Codex, protocol.Gemini},
	}
	for _, p := range pairs {
		if !protocol.SupportsTransform(p[0], p[1]) {
			t.Fatalf("expected support %s -> %s", p[0], p[1])
		}
	}
}
