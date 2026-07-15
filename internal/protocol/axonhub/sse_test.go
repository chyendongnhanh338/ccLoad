package axonhub

import (
	"strings"
	"testing"
)

func TestParseSSEEventBlock(t *testing.T) {
	raw := []byte("event: message_start\ndata: {\"type\":\"message_start\"}\n\n")
	ev, err := parseSSEToStreamEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Type != "message_start" {
		t.Fatalf("type=%q", ev.Type)
	}
	if string(ev.Data) != `{"type":"message_start"}` {
		t.Fatalf("data=%q", ev.Data)
	}
}

func TestParseSSEBareJSON(t *testing.T) {
	raw := []byte(`{"id":"1"}`)
	ev, err := parseSSEToStreamEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(ev.Data) != `{"id":"1"}` {
		t.Fatalf("data=%q", ev.Data)
	}
}

func TestFormatStreamEventSSE(t *testing.T) {
	out := string(formatStreamEventSSE("content_block_delta", []byte(`{"x":1}`)))
	if !strings.Contains(out, "event: content_block_delta") {
		t.Fatalf("missing event: %q", out)
	}
	if !strings.Contains(out, `data: {"x":1}`) {
		t.Fatalf("missing data: %q", out)
	}
}
