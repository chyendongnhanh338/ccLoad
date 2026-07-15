# ccLoad AxonHub Protocol Engine Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Fully replace ccLoad `internal/protocol/builtin` protocol conversion with AxonHub `github.com/looplj/axonhub/llm` transformers (full Anthropic/OpenAI/Gemini/Codex matrix), deploy from `/root/docker/ccLoad-src` via `docker-compose` `build: .`.

**Architecture:** Keep ccLoad's `protocol.Registry` + `TransformPlan` + proxy forward/stream path. Implement a new `internal/protocol/axonhub` package that registers request/stream/non-stream handlers for every ordered protocol pair. Each handler runs star-topology conversion: `Inbound[client] → *llm.Request → Outbound[upstream] → body` (and reverse for responses). Delete builtin after tests pass. No dual-engine fallback.

**Tech Stack:** Go 1.26 (bump from 1.25), Gin, sonic (`-tags sonic`), `github.com/looplj/axonhub/llm` (published submodule pseudo-version), Docker multi-stage build.

**Spec:** `docs/superpowers/specs/2026-07-15-ccload-axonhub-protocol-engine-design.md`

---

## File map

| Path | Responsibility |
|------|----------------|
| `go.mod` / `go.sum` | Add `github.com/looplj/axonhub/llm`, bump `go` to 1.26 |
| `Dockerfile` | `golang:1.26-alpine` (or newer) base |
| `internal/protocol/axonhub/doc.go` | Package docs |
| `internal/protocol/axonhub/factory.go` | Protocol → Inbound / Outbound constructors (placeholder baseURL/key) |
| `internal/protocol/axonhub/sse.go` | SSE parse/format helpers (event type + data ↔ `httpclient.StreamEvent`) |
| `internal/protocol/axonhub/request.go` | Request translate: inbound → outbound body |
| `internal/protocol/axonhub/response_nonstream.go` | Non-stream response translate |
| `internal/protocol/axonhub/response_stream.go` | Stream session in `param *any`, chunk bridge |
| `internal/protocol/axonhub/register.go` | `Register(reg *protocol.Registry)` full matrix |
| `internal/protocol/axonhub/*_test.go` | Unit tests for request + non-stream + stream |
| `internal/app/server.go` | `protocolbuiltin.Register` → `protocolaxonhub.Register` |
| `internal/protocol/builtin/**` | Delete after migration |
| All tests importing `builtin` | Switch to `axonhub` |
| `docker-compose.yml` | `build: .`, local image tag, prod networks/volumes |
| `CLAUDE.md` / README protocol notes | Document engine change |

**Do not modify (unless a test forces a tiny glue fix):** selector, cooldown, cost calculator, storage schema, channel CRUD field names (`protocol_transform_mode` stays).

---

### Task 1: Module dependency + Go 1.26 toolchain

**Files:**
- Modify: `go.mod`, `go.sum`, `Dockerfile`
- Modify: `Makefile` only if it hardcodes Go 1.25

- [ ] **Step 1: Bump Go version in go.mod**

```go
// go.mod — change first lines to:
module ccLoad

go 1.26.0
```

- [ ] **Step 2: Add llm dependency (run in Docker if host has no Go)**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git && go get github.com/looplj/axonhub/llm@latest && go mod tidy'
```

Expected: `go.mod` contains a line like:

```
github.com/looplj/axonhub/llm v0.0.0-YYYYMMDDhhmmss-xxxxxxxxxxxx
```

No `replace` directive for llm.

- [ ] **Step 3: Update Dockerfile base image**

In `Dockerfile`, change:

```dockerfile
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS base
```

to:

```dockerfile
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS base
```

- [ ] **Step 4: Verify module resolves**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git && go list -m github.com/looplj/axonhub/llm'
```

Expected: prints module path + version (no error).

- [ ] **Step 5: Commit**

```bash
git add go.mod go.sum Dockerfile
git commit -m "build: bump Go 1.26 and add axonhub/llm dependency"
```

---

### Task 2: Factory — Inbound/Outbound per protocol

**Files:**
- Create: `internal/protocol/axonhub/doc.go`
- Create: `internal/protocol/axonhub/factory.go`
- Create: `internal/protocol/axonhub/factory_test.go`

- [ ] **Step 1: Write failing test for factory**

```go
// internal/protocol/axonhub/factory_test.go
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
	_, err := NewInbound(protocol.Protocol("nope"))
	if err == nil {
		t.Fatal("expected error")
	}
}
```

- [ ] **Step 2: Run test (expect fail)**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git gcc musl-dev && go test -tags sonic ./internal/protocol/axonhub/ -count=1 -run TestNewInbound'
```

Expected: FAIL — package or symbols undefined.

- [ ] **Step 3: Implement factory**

```go
// internal/protocol/axonhub/doc.go
// Package axonhub implements protocol.Registry transforms using
// github.com/looplj/axonhub/llm Inbound/Outbound transformers.
package axonhub

// internal/protocol/axonhub/factory.go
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

// Placeholder values only so Outbound constructors succeed.
// Real URL/API key injection remains in ccLoad forward layer.
const (
	placeholderBaseURL = "http://ccload.invalid"
	placeholderAPIKey  = "placeholder-key"
)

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
```

**Note:** If a constructor signature differs (e.g. `NewOutboundTransformerWithConfig` only), adapt to the published tag’s API. Prefer Config with `auth.NewStaticKeyProvider(placeholderAPIKey)` when required.

- [ ] **Step 4: Run test (expect pass)**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git gcc musl-dev && go test -tags sonic ./internal/protocol/axonhub/ -count=1 -run TestNew'
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/protocol/axonhub/
git commit -m "feat(protocol): add axonhub inbound/outbound factory"
```

---

### Task 3: SSE helpers

**Files:**
- Create: `internal/protocol/axonhub/sse.go`
- Create: `internal/protocol/axonhub/sse_test.go`

- [ ] **Step 1: Write SSE helper tests**

```go
// internal/protocol/axonhub/sse_test.go
package axonhub

import (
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

func TestFormatStreamEventSSE(t *testing.T) {
	out := formatStreamEventSSE("content_block_delta", []byte(`{"x":1}`))
	if !containsAll(string(out), "event: content_block_delta", "data: {\"x\":1}") {
		t.Fatalf("got %q", out)
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !stringContains(s, p) {
			return false
		}
	}
	return true
}

func stringContains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		(len(s) > 0 && (func() bool {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
			return false
		})()))
}
```

(Or use `strings.Contains` in the test file.)

- [ ] **Step 2: Implement helpers**

```go
// internal/protocol/axonhub/sse.go
package axonhub

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/looplj/axonhub/llm/httpclient"
)

func parseSSEToStreamEvent(raw []byte) (*httpclient.StreamEvent, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty sse event")
	}
	var eventType string
	var dataLines []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "event:"):
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	data := strings.TrimSpace(strings.Join(dataLines, "\n"))
	if data == "" && !strings.Contains(string(raw), "data:") {
		// bare JSON / data-only frames used by some OpenAI proxies
		data = string(raw)
	}
	return &httpclient.StreamEvent{Type: eventType, Data: []byte(data)}, nil
}

func formatStreamEventSSE(eventType string, data []byte) []byte {
	var b bytes.Buffer
	if eventType != "" {
		fmt.Fprintf(&b, "event: %s\n", eventType)
	}
	// split multi-line data per SSE rules
	for _, line := range bytes.Split(data, []byte("\n")) {
		b.WriteString("data: ")
		b.Write(line)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	return b.Bytes()
}

func formatDONE() []byte {
	return []byte("data: [DONE]\n\n")
}
```

- [ ] **Step 3: Run tests**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git gcc musl-dev && go test -tags sonic ./internal/protocol/axonhub/ -count=1 -run "TestParse|TestFormat"'
```

Expected: PASS.

- [ ] **Step 4: Commit**

```bash
git add internal/protocol/axonhub/sse.go internal/protocol/axonhub/sse_test.go
git commit -m "feat(protocol): axonhub SSE parse/format helpers"
```

---

### Task 4: Request translation

**Files:**
- Create: `internal/protocol/axonhub/request.go`
- Create: `internal/protocol/axonhub/request_test.go`

- [ ] **Step 1: Failing test — OpenAI chat → Anthropic messages**

```go
// internal/protocol/axonhub/request_test.go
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
		t.Fatalf("model=%v", m["model"])
	}
	// Anthropic uses "messages" array and max_tokens
	if _, ok := m["messages"]; !ok {
		t.Fatalf("missing messages: %s", out)
	}
	if _, ok := m["max_tokens"]; !ok {
		t.Fatalf("missing max_tokens: %s", out)
	}
}

func TestTranslateRequest_SameProtocolPassthrough(t *testing.T) {
	in := []byte(`{"model":"x","messages":[]}`)
	out, err := translateRequest(protocol.OpenAI, protocol.OpenAI, "x", in, false)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(in) {
		t.Fatalf("passthrough failed")
	}
}
```

- [ ] **Step 2: Run (expect fail)**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git gcc musl-dev && go test -tags sonic ./internal/protocol/axonhub/ -count=1 -run TestTranslateRequest'
```

- [ ] **Step 3: Implement request translate**

```go
// internal/protocol/axonhub/request.go
package axonhub

import (
	"context"
	"fmt"
	"net/http"

	"ccLoad/internal/protocol"

	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
)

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
		Body:        rawJSON,
		ContentType: "application/json",
		Headers:     http.Header{"Content-Type": []string{"application/json"}},
	}

	// Path hints help family detection inside some inbound transformers
	switch from {
	case protocol.OpenAI:
		httpReq.Path = "/v1/chat/completions"
	case protocol.Anthropic:
		httpReq.Path = "/v1/messages"
	case protocol.Codex:
		httpReq.Path = "/v1/responses"
	case protocol.Gemini:
		httpReq.Path = "/v1beta/models/model:generateContent"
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

	// Ensure RequestType/APIFormat sane defaults if inbound left empty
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
```

- [ ] **Step 4: Run tests (expect pass)**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git gcc musl-dev && go test -tags sonic ./internal/protocol/axonhub/ -count=1 -run TestTranslateRequest'
```

- [ ] **Step 5: Expand unit coverage for remaining pairs (minimal chat body)**

Add table-driven `TestTranslateRequest_AllPairs` iterating:

```
OpenAI→Anthropic, OpenAI→Gemini, OpenAI→Codex,
Anthropic→OpenAI, Anthropic→Gemini, Anthropic→Codex,
Gemini→OpenAI, Gemini→Anthropic, Gemini→Codex,
Codex→OpenAI, Codex→Anthropic, Codex→Gemini
```

Each input is a **minimal valid body for the client protocol** (copy shapes from existing `internal/protocol/registry_test.go` fixtures if needed). Assert: no error + non-empty JSON output + `model` field equals requested model when present in target schema.

- [ ] **Step 6: Commit**

```bash
git add internal/protocol/axonhub/
git commit -m "feat(protocol): axonhub request translation for all pairs"
```

---

### Task 5: Non-stream response translation

**Files:**
- Create: `internal/protocol/axonhub/response_nonstream.go`
- Create: `internal/protocol/axonhub/response_nonstream_test.go`

- [ ] **Step 1: Failing test Anthropic → OpenAI non-stream**

Use a minimal Anthropic message response JSON (static fixture in test). Assert OpenAI-shaped `choices` or `object` fields.

```go
func TestTranslateResponseNonStream_AnthropicToOpenAI(t *testing.T) {
	raw := []byte(`{
		"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-6",
		"content":[{"type":"text","text":"hello"}],
		"stop_reason":"end_turn",
		"usage":{"input_tokens":3,"output_tokens":1}
	}`)
	out, err := translateResponseNonStream(
		context.Background(),
		protocol.Anthropic, protocol.OpenAI,
		"claude-sonnet-4-6", nil, nil, raw,
	)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["choices"]; !ok {
		t.Fatalf("expected choices: %s", out)
	}
}
```

- [ ] **Step 2: Implement**

```go
// internal/protocol/axonhub/response_nonstream.go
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
	outbound, err := NewOutbound(from) // decode upstream format
	if err != nil {
		return nil, err
	}
	inbound, err := NewInbound(to) // encode client format
	if err != nil {
		return nil, err
	}

	httpResp := &httpclient.Response{
		StatusCode:  http.StatusOK,
		Body:        rawJSON,
		ContentType: "application/json",
		Headers:     http.Header{"Content-Type": []string{"application/json"}},
	}
	llmResp, err := outbound.TransformResponse(ctx, httpResp)
	if err != nil {
		return nil, fmt.Errorf("outbound decode %s: %w", from, err)
	}
	if modelName != "" && llmResp != nil {
		llmResp.Model = modelName
	}
	// originalRequestRawJSON / requestRawJSON reserved for future parity with Registry signature
	_ = originalRequestRawJSON
	_ = requestRawJSON

	clientHTTP, err := inbound.TransformResponse(ctx, llmResp)
	if err != nil {
		return nil, fmt.Errorf("inbound encode %s: %w", to, err)
	}
	return clientHTTP.Body, nil
}
```

- [ ] **Step 3: Pass test + add 1–2 more pair fixtures**

- [ ] **Step 4: Commit**

```bash
git add internal/protocol/axonhub/
git commit -m "feat(protocol): axonhub non-stream response translation"
```

---

### Task 6: Stream response bridge

**Files:**
- Create: `internal/protocol/axonhub/response_stream.go`
- Create: `internal/protocol/axonhub/response_stream_test.go`

This is the highest-risk task. Design:

```text
param *any holds *streamSession:
  upstream protocol, client protocol
  outbound transformer.Outbound
  inbound transformer.Inbound
  // optional: last llm responses for debugging

Per rawEvent []byte from ccLoad:
  1. parseSSEToStreamEvent(rawEvent)
  2. feed streams.SliceStream([]*httpclient.StreamEvent{ev})
  3. outStream, err := outbound.TransformStream(ctx, dummyReq, sliceStream)
  4. drain outStream into []*llm.Response
  5. inStream, err := inbound.TransformStream(ctx, slice of llm responses OR one-at-a-time)
  6. for each httpclient.StreamEvent from inbound, formatStreamEventSSE → [][]byte
```

**Important:** AxonHub `TransformStream` may expect a full long-lived stream with internal state. If calling it per-chunk with a new SliceStream loses state, keep a **persistent** custom `Stream` implementation on the session that blocks on a channel of events:

```go
type eventPipe struct {
	ch     chan *httpclient.StreamEvent
	cur    *httpclient.StreamEvent
	err    error
	closed bool
}

// Next waits on ch; Close closes ch
// Session starts goroutine once:
//   outStream := outbound.TransformStream(ctx, req, pipe)
//   inStream := inbound.TransformStream(ctx, mapStream(outStream))
// Per chunk: pipe.Push(event); non-blocking drain of ready client events
```

Implement the **simpler per-chunk** approach first in tests; if tool-call multi-chunk fails, upgrade to `eventPipe` long-lived stream in the same task before commit.

- [ ] **Step 1: Write stream test — Anthropic SSE chunks → OpenAI data frames**

Feed 2–3 Anthropic SSE event blocks sequentially with shared `var state any`, collect all client chunks, assert at least one contains `"choices"` or delta content and no error.

- [ ] **Step 2: Implement `streamSession` + `translateResponseStream`**

Signature must match Registry:

```go
func translateResponseStream(
	ctx context.Context,
	from, to protocol.Protocol, // from=upstream, to=client
	modelName string,
	originalRequestRawJSON, requestRawJSON, rawJSON []byte,
	param *any,
) ([][]byte, error)
```

Init session when `param != nil && (*param == nil)`.

Handle upstream `[DONE]` / Anthropic `message_stop` by flushing inbound and optionally appending OpenAI `data: [DONE]\n\n` when client is OpenAI.

- [ ] **Step 3: Run unit stream tests until green**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git gcc musl-dev && go test -tags sonic ./internal/protocol/axonhub/ -count=1 -run Stream'
```

- [ ] **Step 4: Commit**

```bash
git add internal/protocol/axonhub/
git commit -m "feat(protocol): axonhub streaming response bridge"
```

---

### Task 7: Register full matrix + wire Server

**Files:**
- Create: `internal/protocol/axonhub/register.go`
- Modify: `internal/app/server.go` (imports + Register call ~L187–189)
- Create: `internal/protocol/axonhub/register_test.go`

- [ ] **Step 1: Implement Register**

```go
// internal/protocol/axonhub/register.go
package axonhub

import "ccLoad/internal/protocol"

// Register installs AxonHub-backed translators for the full protocol matrix.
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
		from, to := p[0], p[1]
		// request: client from → upstream to
		reg.RegisterRequest(from, to, func(model string, rawJSON []byte, stream bool) ([]byte, error) {
			return translateRequest(from, to, model, rawJSON, stream)
		})
		// responses: upstream from → client to  (Registry uses from=upstream, to=client)
		reg.RegisterNonStreamResponse(from, to, func(ctx context.Context, model string, originalRequestRawJSON, requestRawJSON, rawJSON []byte) ([]byte, error) {
			return translateResponseNonStream(ctx, from, to, model, originalRequestRawJSON, requestRawJSON, rawJSON)
		})
		reg.RegisterStreamResponse(from, to, func(ctx context.Context, model string, originalRequestRawJSON, requestRawJSON, rawJSON []byte, param *any) ([][]byte, error) {
			return translateResponseStream(ctx, from, to, model, originalRequestRawJSON, requestRawJSON, rawJSON, param)
		})
	}
}
```

**Critical:** Match existing call sites:

- `TranslateRequest(client, upstream, ...)`
- `TranslateResponse*(upstream, client, ...)`

Registration directions in old `builtin.Register` are:

- Request: client→upstream  
- Response stream/non-stream: upstream→client  

Keep that exact orientation (see `internal/protocol/builtin/register.go`).

- [ ] **Step 2: Wire server**

In `internal/app/server.go`:

```go
// replace
protocolbuiltin "ccLoad/internal/protocol/builtin"
// with
protocolaxonhub "ccLoad/internal/protocol/axonhub"
```

```go
// replace
protocolbuiltin.Register(reg)
// with
protocolaxonhub.Register(reg)
```

- [ ] **Step 3: Smoke unit test Register**

```go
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
```

- [ ] **Step 4: Commit**

```bash
git add internal/protocol/axonhub/ internal/app/server.go
git commit -m "feat(protocol): wire axonhub registry as sole transform engine"
```

---

### Task 8: Migrate tests off builtin; delete builtin

**Files:**
- Modify: every file under `internal/` that imports `ccLoad/internal/protocol/builtin`
- Delete: `internal/protocol/builtin/**`

- [ ] **Step 1: Find all builtin imports**

```bash
rg -n 'protocol/builtin' --glob '*.go' -l
```

- [ ] **Step 2: Replace imports**

```go
// old
"ccLoad/internal/protocol/builtin"
// or
protocolbuiltin "ccLoad/internal/protocol/builtin"
builtin.Register(reg)

// new
"ccLoad/internal/protocol/axonhub"
// or
protocolaxonhub "ccLoad/internal/protocol/axonhub"
axonhub.Register(reg) // or protocolaxonhub.Register
```

Protocol package tests currently do:

```go
reg := protocol.NewRegistry()
builtin.Register(reg)
```

Change to `axonhub.Register(reg)`.

- [ ] **Step 3: Run protocol package tests**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git gcc musl-dev && go test -tags sonic ./internal/protocol/... -count=1'
```

Fix failures:

- Brittle exact JSON equality → assert structural client-compatible fields
- Stream event ordering differences → loosen assertions while keeping tool-call completeness
- Missing max_tokens defaults: if Anthropic inbound requires max_tokens, ensure request translator or test fixtures supply it

- [ ] **Step 4: Run app proxy transform tests**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git gcc musl-dev && go test -tags sonic ./internal/app/ -count=1 -run Transform'
```

Iterate until green (or document intentional expectation updates in commit message).

- [ ] **Step 5: Delete builtin package**

```bash
rm -rf internal/protocol/builtin
rg -n 'protocol/builtin' --glob '*.go'   # must be empty
```

- [ ] **Step 6: Full test suite (or high-value subset if full is too long)**

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine \
  sh -c 'apk add --no-cache git gcc musl-dev && go test -tags sonic ./internal/protocol/... ./internal/app/ -count=1'
```

- [ ] **Step 7: Commit**

```bash
git add -A internal/
git commit -m "refactor(protocol): remove builtin engine; axonhub only"
```

---

### Task 9: Deploy compose with `build: .`

**Files:**
- Modify: `/root/docker/ccLoad-src/docker-compose.yml`
- Possibly copy/link `data/` and `.env` from `/root/docker/ccLoad/`

- [ ] **Step 1: Rewrite compose**

```yaml
services:
  ccload:
    build: .
    image: ccload:axonhub-proto
    container_name: ccload
    user: root
    restart: unless-stopped
    environment:
      - PORT=8080
      - SQLITE_PATH=/app/data/ccload.db
      - GIN_MODE=release
      - CCLOAD_PASS=${CCLOAD_PASS:-your_admin_password}
      - TZ=Asia/Shanghai
    networks:
      - default
      - caddy-proxy
    volumes:
      - ./data:/app/data
    labels:
      traefik.enable: "true"
      traefik.docker.network: caddy-proxy
      traefik.http.routers.ccload.rule: Host(`api-load.16x.org`)
      traefik.http.routers.ccload.entrypoints: websecure
      traefik.http.routers.ccload.tls: "true"
      traefik.http.routers.ccload.tls.certresolver: cloudflare
      traefik.http.routers.ccload.middlewares: security-headers@file
      traefik.http.services.ccload.loadbalancer.server.port: "8080"
    healthcheck:
      test: ["CMD", "wget", "--no-verbose", "--tries=1", "--spider", "http://localhost:8080/health"]
      interval: 30s
      timeout: 10s
      retries: 3
      start_period: 40s
    deploy:
      resources:
        limits:
          memory: 512M
          cpus: "1"

networks:
  caddy-proxy:
    external: true
```

- [ ] **Step 2: Migrate runtime data**

```bash
# preserve production DB/env
cp -a /root/docker/ccLoad/data /root/docker/ccLoad-src/data
cp -a /root/docker/ccLoad/.env /root/docker/ccLoad-src/.env
```

- [ ] **Step 3: Build image**

```bash
cd /root/docker/ccLoad-src
docker compose build ccload
```

Expected: build success.

- [ ] **Step 4: Swap containers**

```bash
docker stop ccload || true
docker rm ccload || true
# ensure old /root/docker/ccLoad stack is not restarted
cd /root/docker/ccLoad-src
docker compose up -d
docker ps --filter name=ccload
docker inspect ccload --format '{{.State.Health.Status}}'
```

Expected: healthy.

- [ ] **Step 5: Manual smoke (if network allows)**

```bash
curl -sS -o /dev/null -w '%{http_code}\n' https://api-load.16x.org/health
# or inside network:
docker exec ccload wget -qO- http://localhost:8080/health
```

- [ ] **Step 6: Commit compose**

```bash
git add docker-compose.yml
git commit -m "deploy: build local image with axonhub protocol engine"
```

---

### Task 10: Docs touch-up

**Files:**
- Modify: `CLAUDE.md` protocol row
- Optional: short note in `README.zh-CN.md` protocol section

- [ ] **Step 1: Update CLAUDE.md architecture table**

Change protocol line to:

```
| 协议转换 | `protocol/registry.go`、`protocol/axonhub/`（AxonHub llm transformers） |
```

- [ ] **Step 2: Commit**

```bash
git add CLAUDE.md README.zh-CN.md 2>/dev/null || true
git commit -m "docs: protocol engine is axonhub/llm"
```

---

## Spec coverage checklist

| Spec requirement | Task |
|------------------|------|
| Full replace builtin | 7, 8 |
| Published llm only (no replace/vendor) | 1 |
| 4-protocol full matrix | 4, 5, 6, 7 |
| Keep scheduling/cooldown/cost | (no tasks touch those) |
| Registry adapter pattern | 4–7 |
| Stream via `param *any` | 6 |
| `protocol_transform_mode` unchanged | (no schema change) |
| Deploy `/root/docker/ccLoad-src` + `build: .` | 9 |
| Delete builtin | 8 |
| Tests | 2–8 |

---

## Risks during execution

1. **Go 1.26 image availability** — if `golang:1.26-alpine` missing on pull, use the newest available 1.26+ tag or `golang:1.26`.  
2. **Constructor API drift across llm pseudo-versions** — pin the version that compiles; adjust factory only.  
3. **Stream statefulness** — upgrade to long-lived `eventPipe` if per-chunk TransformStream loses tool index.  
4. **Gemini path** — continue using existing `buildGeminiGeneratePath` in `proxy_forward.go` after TranslateRequest (already there); do not rely on outbound URL.  
5. **Outbound injects Authorization** — ccLoad overwrites headers in `buildProxyRequest`; verify placeholder auth does not leak as the only auth (ccLoad must still set real key).

---

## Out of scope (do not do in this plan)

- Dual-engine flag  
- Vendor llm sources  
- AxonHub RBAC/tracing product  
- Changing channel admin JSON field names  
