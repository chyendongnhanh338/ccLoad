package axonhub

import (
	"testing"

	"ccLoad/internal/protocol"
)

func TestNewInboundOutbound_AllProtocols(t *testing.T) {
	for _, p := range []protocol.Protocol{
		protocol.OpenAI, protocol.Anthropic, protocol.Gemini, protocol.Codex,
	} {
		in, err := NewInbound(p)
		if err != nil {
			t.Fatalf("NewInbound(%s): %v", p, err)
		}
		if in == nil {
			t.Fatalf("NewInbound(%s): nil", p)
		}
		out, err := NewOutbound(p)
		if err != nil {
			t.Fatalf("NewOutbound(%s): %v", p, err)
		}
		if out == nil {
			t.Fatalf("NewOutbound(%s): nil", p)
		}
	}
}

func TestNewInbound_Unknown(t *testing.T) {
	if _, err := NewInbound(protocol.Protocol("nope")); err == nil {
		t.Fatal("expected error")
	}
}

func TestNewOutbound_Unknown(t *testing.T) {
	if _, err := NewOutbound(protocol.Protocol("nope")); err == nil {
		t.Fatal("expected error")
	}
}
