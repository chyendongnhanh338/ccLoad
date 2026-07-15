package axonhub

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/looplj/axonhub/llm/httpclient"
)

func parseSSEToStreamEvent(raw []byte) (*httpclient.StreamEvent, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty sse event")
	}

	var eventType string
	var dataLines []string
	hasDataField := false
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "event:"):
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			hasDataField = true
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	data := strings.TrimSpace(strings.Join(dataLines, "\n"))
	if !hasDataField {
		// bare JSON / data-only frames used by some OpenAI proxies
		data = string(trimmed)
	}
	return &httpclient.StreamEvent{Type: eventType, Data: []byte(data)}, nil
}

func formatStreamEventSSE(eventType string, data []byte) []byte {
	var b bytes.Buffer
	if eventType != "" {
		fmt.Fprintf(&b, "event: %s\n", eventType)
	}
	if len(data) == 0 {
		b.WriteString("data: \n")
	} else {
		for _, line := range bytes.Split(data, []byte("\n")) {
			b.WriteString("data: ")
			b.Write(line)
			b.WriteByte('\n')
		}
	}
	b.WriteByte('\n')
	return b.Bytes()
}

func formatDONE() []byte {
	return []byte("data: [DONE]\n\n")
}
