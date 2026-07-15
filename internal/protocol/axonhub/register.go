package axonhub

import (
	"context"

	"ccLoad/internal/protocol"
)

// Register installs AxonHub-backed translators for the full protocol matrix.
//
// Request direction: client → upstream
// Response direction: upstream → client
func Register(reg *protocol.Registry) {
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
		client := p[0]
		upstream := p[1]

		c, u := client, upstream
		reg.RegisterRequest(c, u, func(model string, rawJSON []byte, stream bool) ([]byte, error) {
			return translateRequest(c, u, model, rawJSON, stream)
		})
		reg.RegisterNonStreamResponse(u, c, func(ctx context.Context, model string, originalRequestRawJSON, requestRawJSON, rawJSON []byte) ([]byte, error) {
			return translateResponseNonStream(ctx, u, c, model, originalRequestRawJSON, requestRawJSON, rawJSON)
		})
		reg.RegisterStreamResponse(u, c, func(ctx context.Context, model string, originalRequestRawJSON, requestRawJSON, rawJSON []byte, param *any) ([][]byte, error) {
			return translateResponseStream(ctx, u, c, model, originalRequestRawJSON, requestRawJSON, rawJSON, param)
		})
	}
}
