package axonhub

import (
	"context"
	"fmt"
	"net/http"

	"ccLoad/internal/protocol"

	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
)

func clientPathHint(p protocol.Protocol, modelName string, stream bool) string {
	switch p {
	case protocol.OpenAI:
		return "/v1/chat/completions"
	case protocol.Anthropic:
		return "/v1/messages"
	case protocol.Codex:
		return "/v1/responses"
	case protocol.Gemini:
		name := modelName
		if name == "" {
			name = "model"
		}
		if stream {
			return "/v1beta/models/" + name + ":streamGenerateContent"
		}
		return "/v1beta/models/" + name + ":generateContent"
	default:
		return ""
	}
}

func translateRequest(from, to protocol.Protocol, modelName string, rawJSON []byte, stream bool) ([]byte, error) {
	if from == to {
		return rawJSON, nil
	}
	inbound, err := NewInbound(from)
	if err != nil {
		return nil, err
	}
	outbound, err := NewOutbound(to)
	if err != nil {
		return nil, err
	}

	httpReq := &httpclient.Request{
		Method:      http.MethodPost,
		Path:        clientPathHint(from, modelName, stream),
		Body:        rawJSON,
		ContentType: "application/json",
		Headers:     http.Header{"Content-Type": []string{"application/json"}},
	}

	ctx := context.Background()
	llmReq, err := inbound.TransformRequest(ctx, httpReq)
	if err != nil {
		return nil, fmt.Errorf("inbound %s: %w", from, err)
	}
	if modelName != "" {
		llmReq.Model = modelName
	}
	llmReq.Stream = &stream
	if llmReq.RequestType == "" {
		llmReq.RequestType = llm.RequestTypeChat
	}

	upReq, err := outbound.TransformRequest(ctx, llmReq)
	if err != nil {
		return nil, fmt.Errorf("outbound %s: %w", to, err)
	}
	if len(upReq.Body) == 0 && len(upReq.JSONBody) > 0 {
		return upReq.JSONBody, nil
	}
	return upReq.Body, nil
}
