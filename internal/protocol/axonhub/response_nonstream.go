package axonhub

import (
	"context"
	"fmt"
	"net/http"

	"ccLoad/internal/protocol"

	"github.com/looplj/axonhub/llm/httpclient"
)

func translateResponseNonStream(
	ctx context.Context,
	from, to protocol.Protocol, // from=upstream, to=client
	modelName string,
	originalRequestRawJSON, requestRawJSON, rawJSON []byte,
) ([]byte, error) {
	if from == to {
		return rawJSON, nil
	}
	_ = originalRequestRawJSON
	_ = requestRawJSON

	outbound, err := NewOutbound(from)
	if err != nil {
		return nil, err
	}
	inbound, err := NewInbound(to)
	if err != nil {
		return nil, err
	}

	httpResp := &httpclient.Response{
		StatusCode:  http.StatusOK,
		Body:        rawJSON,
		Headers:     http.Header{"Content-Type": []string{"application/json"}},
	}
	llmResp, err := outbound.TransformResponse(ctx, httpResp)
	if err != nil {
		return nil, fmt.Errorf("outbound decode %s: %w", from, err)
	}
	if modelName != "" && llmResp != nil {
		llmResp.Model = modelName
	}

	clientHTTP, err := inbound.TransformResponse(ctx, llmResp)
	if err != nil {
		return nil, fmt.Errorf("inbound encode %s: %w", to, err)
	}
	return clientHTTP.Body, nil
}
