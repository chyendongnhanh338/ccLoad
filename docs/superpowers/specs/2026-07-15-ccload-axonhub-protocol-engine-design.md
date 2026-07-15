# ccLoad × AxonHub Protocol Engine — Design Spec

**Date:** 2026-07-15  
**Status:** Draft for review  
**Workspace:** `/root/docker/ccLoad-src`  
**Deploy:** same directory, `docker-compose.yml` with `build: .`

---

## 1. Goal

Fork **ccLoad** and **fully replace** its built-in protocol conversion (`internal/protocol/builtin`) with **AxonHub’s published `llm` transformers**, while keeping ccLoad’s existing:

- channel selection / weighted RR
- multi-URL scheduling
- error classification & exponential cooldown
- cost limits / token accounting
- admin UI & SQLite/MySQL storage
- proxy forward / stream plumbing

**Success means:** a client can call Anthropic / OpenAI / Gemini / Codex surfaces against a channel whose native `channel_type` is any of those four, and request/response (stream + non-stream) are converted by AxonHub transformers inside the gateway when `protocol_transform_mode=local`.

---

## 2. Decisions (locked)

| Decision | Choice |
|----------|--------|
| Engine strategy | **C — Full replace** with AxonHub; no dual-engine switch; no silent fallback to builtin |
| Dependency | **C — `github.com/looplj/axonhub/llm@tag` only**; no `replace`, no vendor of llm sources |
| Protocol matrix | **A — Full 4×4** Anthropic / OpenAI / Gemini / Codex (same-protocol passthrough) |
| Deploy layout | Source + compose live under **`/root/docker/ccLoad-src`**, compose uses **`build: .`** |
| Data / runtime secrets | Prefer reusing existing DB/env from `/root/docker/ccLoad/data` and `.env` via volume path or copy; compose network/labels from current production deploy |

---

## 3. Non-goals (v1)

- AxonHub product features: RBAC, tracing UI, channel probe product, GraphQL admin
- Embedding / image / video as **acceptance** surfaces (if transformers work for free, OK; failures → clear 400, not silent passthrough of wrong shape)
- Keeping `internal/protocol/builtin` as runtime path
- Local `replace` to `/root/docker/axonhub/axonhub/llm` during production builds (local replace only allowed for developer experiments, not default go.mod)

---

## 4. Architecture

### 4.1 Keep ccLoad control plane

```
Client
  → detectClientProtocolFromPath
  → channel.ResolveUpstreamProtocol (local | upstream mode)
  → model redirect / fuzzy match (prepareRequestBody)
  → protocol.BuildTransformPlan
  → Registry.TranslateRequest          ← AxonHub-backed
  → forwardOnce* (ccLoad HTTP client, retries, cooldown)
  → Registry.TranslateResponse*        ← AxonHub-backed
  → client response
```

### 4.2 AxonHub conversion core (star topology)

For client protocol **C** and upstream protocol **U** (`C ≠ U`):

```
client body
  → Inbound[C].TransformRequest → *llm.Request
  → apply ActualModel / Stream flags from TransformPlan
  → Outbound[U].TransformRequest → provider body (+ path hints)
  → [ccLoad performs real HTTP with its URL/key/headers]
  → Outbound[U].TransformResponse | TransformStream → *llm.Response
  → Inbound[C].TransformResponse | TransformStream → client body / SSE chunks
```

Same protocol: **passthrough** (no transformer call).

### 4.3 Protocol ↔ transformer mapping

| ccLoad `Protocol` | Request family (typical path) | AxonHub package |
|-------------------|-------------------------------|-----------------|
| `openai` | `/v1/chat/completions` | `llm/transformer/openai` (chat completions) |
| `anthropic` | `/v1/messages` | `llm/transformer/anthropic` |
| `gemini` | `*:generateContent` / `*:streamGenerateContent` | `llm/transformer/gemini` |
| `codex` | `/v1/responses` | `llm/transformer/openai/responses` |

**Note:** ccLoad’s “Codex” is the OpenAI Responses surface; map to `APIFormatOpenAIResponse`, not a separate vendor package.

### 4.4 Outbound construction constraints

Outbound constructors often require `baseURL` + `apiKey`. Adapter policy:

- Use **placeholder** baseURL/apiKey (e.g. `http://ccload.invalid`, `placeholder`) solely so transformers can build **body** (and path templates).
- **Authoritative** upstream URL, API key, and auth headers remain **ccLoad forward layer** (existing channel key/URL selection).
- Adapter may return **suggested** path (e.g. `/v1/messages` vs `/v1/chat/completions` vs Gemini model path); ccLoad already rewrites upstream path via `TransformPlan.UpstreamPath` — keep that mechanism, feed path from adapter when `NeedsTransform`.

Headers:

- Body conversion is adapter responsibility.
- Protocol-specific required headers (`anthropic-version`, content-type, etc.) continue to be set by existing forward helpers; extend only if AxonHub-normalized bodies need extra headers.

---

## 5. Code structure

```
/root/docker/ccLoad-src/
  docker-compose.yml                 # build: .  (+ prod networks/labels as needed)
  Dockerfile                         # existing multi-stage build
  go.mod                             # + require github.com/looplj/axonhub/llm <tag>
  internal/protocol/
    registry.go                      # keep API
    types.go                         # keep TransformPlan / SupportsTransform*
    errors.go
    axonhub/                         # NEW — sole transform implementation
      register.go                    # Register all pairs into Registry
      factory.go                     # protocol → Inbound / Outbound
      request.go                     # request translation
      response_nonstream.go
      response_stream.go             # param *any stream state machine
      path.go                        # upstream path for transformed family
      doc.go
    builtin/                         # REMOVE runtime use; delete package after tests migrate
  internal/app/
    # only change registration call site + any header/path glue if needed
```

### 5.1 Registry surface (unchanged)

```go
TranslateRequest(from, to, model, rawJSON, stream) ([]byte, error)
TranslateResponseNonStream(ctx, from, to, model, originalReq, req, raw) ([]byte, error)
TranslateResponseStream(ctx, from, to, model, originalReq, req, raw, param *any) ([][]byte, error)
```

`axonhub.Register(reg *protocol.Registry)` registers every supported ordered pair `(from, to)` for request + stream + non-stream.

### 5.2 Stream state (`param *any`)

First chunk / first call:

1. Allocate `streamSession{ outboundDecoder, inboundEncoder, model, ... }`
2. Store in `*param`

Each upstream chunk:

1. Parse to `[]*httpclient.StreamEvent` (or single event) as required by Outbound.TransformStream
2. Outbound → `streams.Stream[*llm.Response]` incremental
3. Inbound → client-facing SSE/JSON bytes
4. Return `[][]byte` (0..N client frames)

End of stream / flush:

- Emit protocol-specific trailer (e.g. OpenAI `[DONE]`) if Inbound expects it and upstream end was seen

Dynamic stream detection (`maybePrepareDynamicStreamTransform`) stays in ccLoad; only the translate functions change engine.

### 5.3 `protocol_transform_mode` semantics (no DB migration)

| Mode | Behavior after change |
|------|------------------------|
| `local` | Extra exposed protocols are translated **in-gateway by AxonHub** to `channel_type` |
| `upstream` | Extra protocols forwarded **natively** (no local transform) — unchanged |

UI field names stay. Docs/comments update: “local” no longer means legacy builtin.

### 5.4 Deletion policy

1. Implement `protocol/axonhub` + full matrix registration  
2. Point startup registration to `axonhub.Register`  
3. Migrate tests off `builtin`  
4. Delete `internal/protocol/builtin`  
5. **Forbidden:** fallback to builtin if AxonHub fails — return error to client / fail attempt for cooldown classification as today

---

## 6. Dependency & build

```go
// go.mod (illustrative)
module ccLoad

go 1.26.0   // or minimum version required by chosen llm tag

require (
    github.com/looplj/axonhub/llm vX.Y.Z
    // existing: gin, sonic, sqlite, ...
)
```

- Select `vX.Y.Z` by: compile success + compatibility with behaviors of running `looplj/axonhub:latest` if possible; pin exact version in go.mod/go.sum.
- Keep **`-tags sonic`** for ccLoad builds (`Makefile` / CI).
- Adapter boundary is `[]byte` / standard structs; do not force sonic into llm internals.
- If Go toolchain on host is older than required, upgrade host/CI image and Dockerfile base as part of implementation.

Dockerfile / compose:

```yaml
# /root/docker/ccLoad-src/docker-compose.yml
services:
  ccload:
    build: .
    image: ccload:axonhub-proto   # local tag; do not pull caidaoli latest for this stack
    container_name: ccload
    # ... env, volumes, networks, traefik labels from current production compose
    volumes:
      - ./data:/app/data
```

Migration from `/root/docker/ccLoad`:

- Move or bind existing `data/` and `.env` into `/root/docker/ccLoad-src/` so SQLite and secrets continue.
- Stop old stack that uses `ghcr.io/caidaoli/ccload:latest` before starting new build-based stack (same `container_name: ccload`).

---

## 7. Error handling

| Situation | Behavior |
|-----------|----------|
| Unsupported pair / family | `SupportsTransform*` false → existing 400 / plan error |
| Transformer decode failure | return error; proxy treats as client or upstream error per current classifiers when possible |
| Partial stream transform failure | abort stream; existing 599 / stream interrupt paths if applicable |
| Same protocol | passthrough bytes |

No dual-engine: AxonHub error ≠ retry with builtin.

---

## 8. Testing strategy

1. **Unit:** adapter request/response golden cases for each ordered pair (minimal chat, tool call, thinking/reasoning where applicable).  
2. **Existing proxy integration:** keep `TestProxy_Success_*Transform` and protocol_response tests; update expectations only when AxonHub wire format legitimately differs but remains client-compatible.  
3. **Stream:** multi-chunk tool calls (esp. Gemini→Anthropic/Codex cases already in suite).  
4. **Passthrough:** same-protocol bodies unchanged.  
5. **Build:** `make build` / docker build with sonic tags.  
6. **Smoke (manual):** after deploy, one streaming Claude Messages and one OpenAI chat against an Anthropic-native channel with `local` + transforms.

---

## 9. Implementation phases

| Phase | Work | Done when |
|-------|------|-----------|
| P0 | Workspace + go.mod llm dep compiles | `go test`/`build` with empty adapter stub |
| P1 | factory + request translate all pairs | unit tests request bodies |
| P2 | non-stream response all pairs | integration non-stream green |
| P3 | stream bridge + state | stream integration green |
| P4 | path/header glue, delete builtin | no builtin import; full test suite |
| P5 | compose `build: .`, data migration, smoke | container healthy on api-load host path |

---

## 10. Risks & mitigations

| Risk | Mitigation |
|------|------------|
| Go version mismatch (llm 1.26 vs ccLoad 1.25) | Bump module/toolchain; fix Dockerfile |
| Outbound requires real URL/key | Placeholders; strip outbound auth; ccLoad injects real auth |
| Stream API impedance (chunk vs Stream interface) | Dedicated stream bridge + session in `param` |
| Behavioral drift vs old builtin tests | Prefer client-visible compatibility; update brittle asserts with comments |
| Binary size / deps from llm | Accept; strip symbols in release build as today |
| Codex-specific session helpers in ccLoad | Keep ccLoad codex session cache; only body convert via responses transformers |

---

## 11. File-level checklist (implementation)

- [ ] `go get github.com/looplj/axonhub/llm@<tag>`  
- [ ] `internal/protocol/axonhub/*`  
- [ ] Registration call site (search `builtin.Register` / protocol init)  
- [ ] `SupportsTransform` matrix still accurate  
- [ ] Remove `internal/protocol/builtin`  
- [ ] Update CLAUDE.md / README protocol section  
- [ ] `docker-compose.yml` → `build: .`  
- [ ] Wire `./data` + prod traefik/network from current `/root/docker/ccLoad`  
- [ ] Verify tests + image healthcheck  

---

## 12. Open points (resolved for v1 unless user reopens)

- Engine switch field: **not added** (full replace).  
- Vendor/replace: **not used** in default module.  
- Partial matrix: **rejected** — full 4 protocols.  
- Deploy path: **`/root/docker/ccLoad-src` + `build: .`**.

---

## 13. Approval

Please review this spec and reply:

- **approved** → proceed to implementation plan (`writing-plans`) then code  
- **changes:** … → revise spec first  

