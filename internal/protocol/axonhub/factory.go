package axonhub

import (
	"fmt"

	"ccLoad/internal/protocol"

	"github.com/looplj/axonhub/llm/transformer"
	"github.com/looplj/axonhub/llm/transformer/anthropic"
	"github.com/looplj/axonhub/llm/transformer/gemini"
	"github.com/looplj/axonhub/llm/transformer/openai"
	"github.com/looplj/axonhub/llm/transformer/openai/responses"
)

// Placeholder values so Outbound constructors succeed.
// Authoritative URL/API key injection remains in the ccLoad forward layer.
const (
	placeholderBaseURL = "http://ccload.invalid"
	placeholderAPIKey  = "placeholder-key"
)

// NewInbound returns an AxonHub inbound transformer for the client protocol.
func NewInbound(p protocol.Protocol) (transformer.Inbound, error) {
	switch p {
	case protocol.OpenAI:
		return openai.NewInboundTransformer(), nil
	case protocol.Anthropic:
		return anthropic.NewInboundTransformer(), nil
	case protocol.Gemini:
		return gemini.NewInboundTransformer(), nil
	case protocol.Codex:
		return responses.NewInboundTransformer(), nil
	default:
		return nil, fmt.Errorf("unsupported inbound protocol: %s", p)
	}
}

// NewOutbound returns an AxonHub outbound transformer for the upstream protocol.
func NewOutbound(p protocol.Protocol) (transformer.Outbound, error) {
	switch p {
	case protocol.OpenAI:
		return openai.NewOutboundTransformer(placeholderBaseURL, placeholderAPIKey)
	case protocol.Anthropic:
		return anthropic.NewOutboundTransformer(placeholderBaseURL, placeholderAPIKey)
	case protocol.Gemini:
		return gemini.NewOutboundTransformer(placeholderBaseURL, placeholderAPIKey)
	case protocol.Codex:
		return responses.NewOutboundTransformer(placeholderBaseURL, placeholderAPIKey)
	default:
		return nil, fmt.Errorf("unsupported outbound protocol: %s", p)
	}
}
