package axonhub

import (
	"testing"

	"ccLoad/internal/protocol"
)

func TestRegister_HasOpenAIAnthropic(t *testing.T) {
	reg := protocol.NewRegistry()
	Register(reg)
	_, err := reg.TranslateRequest(protocol.OpenAI, protocol.Anthropic, "m", []byte(`{
		"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":16
	}`), false)
	if err != nil {
		t.Fatal(err)
	}
}
