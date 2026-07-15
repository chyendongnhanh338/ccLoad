# Protocol Transform Mode `auto` Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add channel mode `protocol_transform_mode=auto` that tries a real upstream client-protocol request first, logs protocol-unsupported failures without cooldown, stores a 12h negative cache keyed by channel+URL+protocol+model, and retries once with local translation on the same channel/URL/key.

**Architecture:** Keep existing `local`/`upstream` paths unchanged. Add an in-process negative cache + 404-centric classifier. Orchestrate auto attempts inside `forwardAttempt` so key/channel cooldown loops stay outside. Mark dual logs via `[auto_upstream]` / `[auto_local]` message prefixes without DB migration.

**Tech Stack:** Go 1.24, existing Gin proxy stack, `internal/protocol` transform plans, in-memory `sync.RWMutex` map, admin validation, vanilla JS channel editor.

**Spec:** `docs/superpowers/specs/2026-07-15-protocol-transform-auto-fallback-design.md`

## Global Constraints

- Use `-tags sonic` for Go tests/builds.
- Default mode remains `upstream`; do not migrate existing channels.
- v1 classifier: primarily HTTP **404** protocol/endpoint misses; never 401/403/429/499/5xx/598.
- Same-request fallback at most once; only when client response is **not committed**.
- First protocol-miss: log failure + **no cooldown** + put 12h cache + local retry.
- Cache key: `channel_id|base_url|client_protocol|actual_model`.
- No new log columns in v1; use message prefixes.
- Exact URL marker `#` continues to force/keep `local` in UI; reject `auto` the same way as `upstream` when `#` is present (safe, matches current exact-URL restriction intent).

## File map

| File | Responsibility |
|------|----------------|
| `internal/model/config.go` | `auto` constant, normalize, resolve helpers, transform filtering |
| `internal/model/config_additional_test.go` or new model test | mode normalize / resolve unit tests |
| `internal/app/protocol_support_cache.go` | negative cache + classifier + log prefix helpers |
| `internal/app/protocol_support_cache_test.go` | unit tests for cache/classifier |
| `internal/app/proxy_forward.go` | auto orchestration in `forwardAttempt` |
| `internal/app/proxy_error.go` | optional log message prefix helper wiring (prefer keep logging call sites in forwardAttempt) |
| `internal/app/server.go` | own cache on `Server` |
| `internal/app/admin_types.go` | allow `auto`; exact-URL forbid `auto` like `upstream` |
| `internal/app/admin_types_test.go` | validation tests |
| `internal/app/proxy_integration_test.go` or new focused test file | end-to-end auto fallback behavior |
| `web/assets/js/channels-protocols.js` | mode list + normalize |
| `web/assets/js/channels-modals.js` | labels + exact-URL disable for `auto`/`upstream` |
| `web/assets/locales/en.js` / `zh-CN.js` | auto label strings |

---

### Task 1: Model layer — accept `auto`

**Files:**
- Modify: `internal/model/config.go`
- Test: `internal/model/config_additional_test.go` (create if needed) or extend existing model tests

- [ ] **Step 1: Write failing normalize/resolve tests**

Add tests:

```go
func TestNormalizeProtocolTransformMode_Auto(t *testing.T) {
	if got := model.NormalizeProtocolTransformMode("auto"); got != model.ProtocolTransformModeAuto {
		t.Fatalf("got %q", got)
	}
	if got := model.NormalizeProtocolTransformMode("AUTO"); got != model.ProtocolTransformModeAuto {
		t.Fatalf("got %q", got)
	}
}

func TestConfig_ResolveUpstreamProtocol_AutoPrefersClientWhenExposed(t *testing.T) {
	cfg := &model.Config{
		ChannelType:           "openai",
		ProtocolTransformMode: model.ProtocolTransformModeAuto,
		ProtocolTransforms:    []string{"anthropic", "codex"},
	}
	// For candidate selection / first-pass intent, auto exposes client protocol when configured.
	// Implementation helper may be ResolveAutoFirstProtocol or ResolveUpstreamProtocol with documented auto behavior.
	if got := cfg.ResolveUpstreamProtocol("anthropic"); got != "anthropic" {
		t.Fatalf("auto first resolve want anthropic, got %q", got)
	}
	if got := cfg.ResolveUpstreamProtocol("openai"); got != "openai" {
		t.Fatalf("native want openai, got %q", got)
	}
}

func TestConfig_GetProtocolTransforms_AutoKeepsUnsupportedLocalPairs(t *testing.T) {
	// auto must not drop advertised transforms just because local transform matrix would filter them in local mode
	cfg := &model.Config{
		ChannelType:           "openai",
		ProtocolTransformMode: model.ProtocolTransformModeAuto,
		ProtocolTransforms:    []string{"anthropic", "codex", "gemini"},
	}
	got := cfg.GetProtocolTransforms()
	if len(got) != 3 {
		t.Fatalf("auto transforms=%v want 3 entries", got)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

```bash
go test -tags sonic ./internal/model -run 'ProtocolTransformMode_Auto|ResolveUpstreamProtocol_Auto|GetProtocolTransforms_Auto' -count=1
```

Expected: FAIL (missing `auto` constant / normalize case).

- [ ] **Step 3: Implement model changes**

In `internal/model/config.go`:

```go
const (
	ProtocolTransformModeLocal    = "local"
	ProtocolTransformModeUpstream = "upstream"
	ProtocolTransformModeAuto     = "auto"
)

func NormalizeProtocolTransformMode(value string) string {
	switch strings.TrimSpace(strings.ToLower(value)) {
	case "", ProtocolTransformModeUpstream:
		return ProtocolTransformModeUpstream
	case ProtocolTransformModeLocal:
		return ProtocolTransformModeLocal
	case ProtocolTransformModeAuto:
		return ProtocolTransformModeAuto
	default:
		return ""
	}
}
```

Update `GetProtocolTransforms` filter:

```go
// Only local mode drops pairs that cannot be translated locally.
if mode == ProtocolTransformModeLocal && !protocolpkg.SupportsTransform(...) {
	continue
}
```

Update `ResolveUpstreamProtocol`:

```go
// auto and upstream: if client protocol is exposed by this channel, return client protocol.
// local: always channel native type.
if (c.GetProtocolTransformMode() == ProtocolTransformModeUpstream ||
	c.GetProtocolTransformMode() == ProtocolTransformModeAuto) &&
	c.SupportsProtocol(clientProtocol) {
	return clientProtocol
}
return c.GetChannelType()
```

Optional helper for clarity (recommended):

```go
func (c *Config) UsesLocalTransform(clientProtocol string) bool {
	up := c.ResolveUpstreamProtocol(clientProtocol)
	return up != strings.TrimSpace(strings.ToLower(clientProtocol))
}
```

Note: actual auto **retry** does not live here; model only decides first-pass protocol exposure.

- [ ] **Step 4: Re-run model tests**

```bash
go test -tags sonic ./internal/model -run 'ProtocolTransform|NormalizeProtocol' -count=1
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/model/config.go internal/model/*test.go
git commit -m "feat(model): accept protocol_transform_mode=auto"
```

---

### Task 2: Negative cache + protocol-unsupported classifier

**Files:**
- Create: `internal/app/protocol_support_cache.go`
- Create: `internal/app/protocol_support_cache_test.go`

- [ ] **Step 1: Write failing unit tests**

```go
package app_test

func TestProtocolSupportCache_PutGetExpire(t *testing.T) {
	c := app.NewProtocolSupportCache()
	key := app.ProtocolSupportCacheKey{ChannelID: 1, BaseURL: "https://x", ClientProtocol: "codex", ActualModel: "gpt"}
	if c.IsUnsupported(key, time.Now()) {
		t.Fatal("empty cache should miss")
	}
	c.MarkUnsupported(key, 404, "invalid url", time.Now())
	if !c.IsUnsupported(key, time.Now()) {
		t.Fatal("expected hit")
	}
	if c.IsUnsupported(key, time.Now().Add(12*time.Hour+time.Second)) {
		t.Fatal("expected expire after 12h")
	}
}

func TestProtocolSupportCache_DeleteOnSuccessAndChannelPurge(t *testing.T) {
	c := app.NewProtocolSupportCache()
	key := app.ProtocolSupportCacheKey{ChannelID: 9, BaseURL: "https://a", ClientProtocol: "anthropic", ActualModel: "m"}
	c.MarkUnsupported(key, 404, "invalid url", time.Now())
	c.Clear(key)
	if c.IsUnsupported(key, time.Now()) {
		t.Fatal("cleared")
	}
	c.MarkUnsupported(key, 404, "invalid url", time.Now())
	c.ClearChannel(9)
	if c.IsUnsupported(key, time.Now()) {
		t.Fatal("channel purge")
	}
}

func TestIsAutoProtocolUnsupported(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"404 invalid url responses", 404, `{"error":{"message":"Invalid URL (POST /v1/responses)"}}`, true},
		{"404 invalid url messages", 404, `Invalid URL (POST /v1/messages/v1/messages)`, true},
		{"404 empty", 404, ``, true}, // v1: bare 404 counts when auto path differs from native
		{"401", 401, `invalid token`, false},
		{"403 quota", 403, `预扣费额度失败`, false},
		{"429", 429, `rate`, false},
		{"503 model", 503, `model_not_found`, false},
		{"400 arg", 400, `Argument not supported: external_web_access`, false},
		{"422 shape", 422, `ModelInput`, false},
		{"500", 500, `boom`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := app.IsAutoProtocolUnsupported(tc.status, []byte(tc.body))
			if got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestAutoLogPrefix(t *testing.T) {
	if !strings.Contains(app.WithAutoLogPrefix("upstream", false, "boom"), "[auto_upstream]") {
		t.Fatal()
	}
	if !strings.Contains(app.WithAutoLogPrefix("local", true, "ok"), "neg_cache_hit=true") {
		t.Fatal()
	}
}
```

Export only what tests need; if package is `app` (internal tests), use `package app` instead of `app_test` to match repo style (`proxy_*_test.go` often `package app`).

- [ ] **Step 2: Run tests — expect FAIL**

```bash
go test -tags sonic ./internal/app -run 'ProtocolSupportCache|IsAutoProtocolUnsupported|AutoLogPrefix' -count=1
```

- [ ] **Step 3: Implement cache module**

Create `internal/app/protocol_support_cache.go`:

```go
package app

import (
	"strings"
	"sync"
	"time"
)

const protocolSupportNegativeTTL = 12 * time.Hour

type ProtocolSupportCacheKey struct {
	ChannelID       int64
	BaseURL         string
	ClientProtocol  string
	ActualModel     string
}

type protocolSupportEntry struct {
	StatusCode int
	Reason     string
	ExpiresAt  time.Time
}

type ProtocolSupportCache struct {
	mu   sync.RWMutex
	data map[ProtocolSupportCacheKey]protocolSupportEntry
}

func NewProtocolSupportCache() *ProtocolSupportCache {
	return &ProtocolSupportCache{data: make(map[ProtocolSupportCacheKey]protocolSupportEntry)}
}

func (c *ProtocolSupportCache) keyNorm(k ProtocolSupportCacheKey) ProtocolSupportCacheKey {
	k.BaseURL = strings.TrimSpace(k.BaseURL)
	k.ClientProtocol = strings.ToLower(strings.TrimSpace(k.ClientProtocol))
	k.ActualModel = strings.TrimSpace(k.ActualModel)
	return k
}

func (c *ProtocolSupportCache) IsUnsupported(k ProtocolSupportCacheKey, now time.Time) bool {
	if c == nil {
		return false
	}
	k = c.keyNorm(k)
	c.mu.RLock()
	ent, ok := c.data[k]
	c.mu.RUnlock()
	if !ok {
		return false
	}
	if now.After(ent.ExpiresAt) {
		c.mu.Lock()
		if cur, ok := c.data[k]; ok && now.After(cur.ExpiresAt) {
			delete(c.data, k)
		}
		c.mu.Unlock()
		return false
	}
	return true
}

func (c *ProtocolSupportCache) MarkUnsupported(k ProtocolSupportCacheKey, status int, reason string, now time.Time) {
	if c == nil {
		return
	}
	k = c.keyNorm(k)
	c.mu.Lock()
	c.data[k] = protocolSupportEntry{
		StatusCode: status,
		Reason:     reason,
		ExpiresAt:  now.Add(protocolSupportNegativeTTL),
	}
	c.mu.Unlock()
}

func (c *ProtocolSupportCache) Clear(k ProtocolSupportCacheKey) {
	if c == nil {
		return
	}
	k = c.keyNorm(k)
	c.mu.Lock()
	delete(c.data, k)
	c.mu.Unlock()
}

func (c *ProtocolSupportCache) ClearChannel(channelID int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	for k := range c.data {
		if k.ChannelID == channelID {
			delete(c.data, k)
		}
	}
	c.mu.Unlock()
}

// IsAutoProtocolUnsupported reports high-confidence protocol/endpoint unsupported failures for auto fallback.
func IsAutoProtocolUnsupported(status int, body []byte) (bool, string) {
	if status != 404 {
		return false, ""
	}
	msg := strings.ToLower(string(body))
	switch {
	case msg == "":
		return true, "http_404_empty"
	case strings.Contains(msg, "invalid url"):
		return true, "invalid_url"
	case strings.Contains(msg, "unknown endpoint"), strings.Contains(msg, "no route"):
		return true, "unknown_endpoint"
	case strings.Contains(msg, "not found"):
		return true, "not_found"
	default:
		// bare/unknown 404 still treated as endpoint miss in v1
		return true, "http_404"
	}
}

func WithAutoLogPrefix(phase string, negCacheHit bool, msg string) string {
	// phase: upstream|local
	prefix := "[auto_" + phase + "]"
	if negCacheHit {
		prefix += " neg_cache_hit=true"
	}
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return prefix
	}
	return prefix + " " + msg
}
```

- [ ] **Step 4: Run unit tests — expect PASS**

```bash
go test -tags sonic ./internal/app -run 'ProtocolSupportCache|IsAutoProtocolUnsupported|AutoLogPrefix' -count=1
```

- [ ] **Step 5: Wire cache onto Server**

In `internal/app/server.go` `Server` struct add:

```go
protocolSupportCache *ProtocolSupportCache
```

In `NewServer`:

```go
protocolSupportCache: NewProtocolSupportCache(),
```

On channel update/delete cache invalidation paths (search existing `invalidateChannelRelatedCache`), also:

```go
s.protocolSupportCache.ClearChannel(channelID)
```

- [ ] **Step 6: Commit**

```bash
git add internal/app/protocol_support_cache.go internal/app/protocol_support_cache_test.go internal/app/server.go
git commit -m "feat(app): add protocol support negative cache for auto mode"
```

---

### Task 3: Admin validation + UI accept `auto`

**Files:**
- Modify: `internal/app/admin_types.go`
- Modify: `internal/app/admin_types_test.go`
- Modify: `web/assets/js/channels-protocols.js`
- Modify: `web/assets/js/channels-modals.js`
- Modify: `web/assets/locales/en.js`
- Modify: `web/assets/locales/zh-CN.js`

- [ ] **Step 1: Failing admin validation test**

```go
func TestChannelRequestValidate_AcceptsAutoProtocolTransformMode(t *testing.T) {
	cr := ChannelRequest{
		Name: "x", URL: "https://example.com", ChannelType: "openai",
		ProtocolTransformMode: "auto",
		ProtocolTransforms:    []string{"codex"},
		// fill other required fields as sibling tests do
	}
	if err := cr.Validate(); err != nil {
		t.Fatalf("auto should be valid: %v", err)
	}
}

func TestChannelRequestValidate_RejectsAutoWithExactURLMarker(t *testing.T) {
	cr := ChannelRequest{
		Name: "x", URL: "https://example.com/v1/chat/completions#", ChannelType: "openai",
		ProtocolTransformMode: "auto",
	}
	err := cr.Validate()
	if err == nil || !strings.Contains(err.Error(), "exact upstream marker") {
		t.Fatalf("want exact-url rejection, got %v", err)
	}
}
```

Mirror existing test fixtures for required fields.

- [ ] **Step 2: Implement admin validation**

```go
// error text
return fmt.Errorf("invalid protocol_transform_mode: %q (allowed: local, upstream, auto)", rawProtocolTransformMode)

if model.HasExactUpstreamURLMarker(cr.URL) &&
	(cr.ProtocolTransformMode == model.ProtocolTransformModeUpstream ||
		cr.ProtocolTransformMode == model.ProtocolTransformModeAuto) {
	return fmt.Errorf("protocol_transform_mode %s is not allowed when url uses exact upstream marker #", cr.ProtocolTransformMode)
}
```

In `validateProtocolTransforms` / `normalizeProtocolTransforms`: treat `auto` like `upstream` for allowing advertised transforms (do **not** apply local-only SupportsTransform drop unless mode is local). Current code only drops on local — verify auto passes through.

- [ ] **Step 3: Frontend modes**

`web/assets/js/channels-protocols.js`:

```js
const PROTOCOL_TRANSFORM_MODES = Object.freeze(['upstream', 'local', 'auto']);

function normalizeProtocolTransformMode(value) {
  const mode = String(value || '').trim().toLowerCase();
  if (mode === 'local') return 'local';
  if (mode === 'auto') return 'auto';
  return 'upstream';
}
```

`channels-modals.js` labels:

```js
function protocolTransformModeLabel(mode) {
  const labels = {
    local: 'channels.protocolTransformModeLocal',
    upstream: 'channels.protocolTransformModeUpstream',
    auto: 'channels.protocolTransformModeAuto'
  };
  ...
}
```

Exact-URL sync: disable both `upstream` and `auto` when exact URL marker present; force `local`.

```js
function syncProtocolTransformModeForURLs() {
  const exactURL = hasExactURLInEditor();
  const localInput = document.querySelector('input[name="protocolTransformMode"][value="local"]');
  document.querySelectorAll('input[name="protocolTransformMode"]').forEach((input) => {
    if (input.value === 'upstream' || input.value === 'auto') {
      input.disabled = exactURL;
      if (exactURL && input.checked) input.checked = false;
    }
  });
  if (exactURL && localInput) localInput.checked = true;
}
```

Locales:

```js
// en.js
'channels.protocolTransformModeAuto': 'Auto (upstream then local)',
// zh-CN.js
'channels.protocolTransformModeAuto': '自动（先上游后本地）',
```

- [ ] **Step 4: Run admin tests + web verify if available**

```bash
go test -tags sonic ./internal/app -run 'ProtocolTransformMode' -count=1
make verify-web 2>/dev/null || true
```

- [ ] **Step 5: Commit**

```bash
git add internal/app/admin_types.go internal/app/admin_types_test.go \
  web/assets/js/channels-protocols.js web/assets/js/channels-modals.js \
  web/assets/locales/en.js web/assets/locales/zh-CN.js
git commit -m "feat(admin,ui): allow protocol_transform_mode=auto"
```

---

### Task 4: Auto orchestration in `forwardAttempt`

**Files:**
- Modify: `internal/app/proxy_forward.go`
- Possibly small helpers in `internal/app/protocol_support_cache.go`
- Test: `internal/app/proxy_auto_fallback_test.go` (new)

This is the core task. Keep changes localized to `forwardAttempt` (+ helpers), not the whole proxy stack.

- [ ] **Step 1: Write failing integration-style tests first**

Create `internal/app/proxy_auto_fallback_test.go` following existing `proxy_integration_test.go` patterns (httptest upstream, temp store, Server).

**Test A — 404 Invalid URL then local success (dual log, no cooldown):**

```go
func TestProxy_AutoMode_Upstream404ThenLocalSuccess(t *testing.T) {
	// channel_type=openai, mode=auto, transforms=[codex]
	// upstream server:
	//   POST /v1/responses -> 404 Invalid URL
	//   POST /v1/chat/completions -> 200 openai JSON
	// client calls Codex /v1/responses
	// expect: client 200
	// expect: logs has >=2 proxy rows for channel: one 404 with [auto_upstream], one 200 with [auto_local]
	// expect: channel/key not cooled
}
```

**Test B — negative cache hit skips upstream:**

```go
func TestProxy_AutoMode_NegCacheSkipsUpstream(t *testing.T) {
	// after first request warms cache, second request must not hit /v1/responses counter
}
```

**Test C — non-protocol errors do not fallback:**

```go
func TestProxy_AutoMode_NoFallbackOn401(t *testing.T) {
	// upstream returns 401 for client protocol path; expect single attempt, no local chat path hit
}
```

**Test D — native protocol ignores auto machinery:**

```go
func TestProxy_AutoMode_NativeProtocolSingleAttempt(t *testing.T) {
	// client openai == channel openai -> one request only
}
```

Use atomic counters on the mock server for path hits.

- [ ] **Step 2: Run tests — expect FAIL**

```bash
go test -tags sonic ./internal/app -run 'TestProxy_AutoMode_' -count=1
```

- [ ] **Step 3: Implement orchestration**

Refactor `forwardAttempt` flow conceptually:

```go
func (s *Server) forwardAttempt(...) (*proxyResult, cooldown.Action, error) {
	reqCtx.attemptStartTime = time.Now()
	reqCtx.baseURL = baseURL

	clientProto := reqCtx.clientProtocol
	mode := cfg.GetProtocolTransformMode()
	cacheKey := ProtocolSupportCacheKey{
		ChannelID: cfg.ID, BaseURL: baseURL,
		ClientProtocol: string(clientProto), ActualModel: actualModel,
	}

	// Determine attempt plan(s)
	type attempt struct {
		phase        string // upstream|local
		upProto      protocol.Protocol
		negCacheHit  bool
		skipCooldown bool // only for auto protocol-miss first failure logging path handled separately
	}

	var attempts []attempt
	if mode == model.ProtocolTransformModeAuto &&
		string(clientProto) != cfg.GetChannelType() &&
		cfg.SupportsProtocol(string(clientProto)) {

		if s.protocolSupportCache != nil && s.protocolSupportCache.IsUnsupported(cacheKey, time.Now()) {
			attempts = []attempt{{phase: "local", upProto: protocol.Protocol(cfg.GetChannelType()), negCacheHit: true}}
		} else {
			attempts = []attempt{
				{phase: "upstream", upProto: clientProto},
				// local appended only if first fails classifier & uncommitted
			}
		}
	} else {
		up := protocol.Protocol(cfg.ResolveUpstreamProtocol(string(clientProto)))
		phase := "local"
		if up == clientProto {
			phase = "upstream"
		}
		attempts = []attempt{{phase: phase, upProto: up}}
	}

	var lastResult *proxyResult
	var lastAction cooldown.Action

	for i := 0; i < len(attempts); i++ {
		at := attempts[i]
		body := bodyToSend
		body = prepareCodexResponsesBodyForUpstream(cfg, at.upProto, requestPath, body)
		plan, err := protocol.BuildTransformPlan(
			clientProto, at.upProto,
			reqCtx.requestPath, requestPath,
			reqCtx.body, body,
			reqCtx.originalModel, actualModel, reqCtx.isStreaming,
		)
		if err != nil {
			// build failure result; if auto local phase, log with prefix and return
			...
		}

		res, duration, err := s.forwardOnceAsync(ctx, cfg, selectedKey, reqCtx.requestMethod,
			plan, reqCtx.header, reqCtx.rawQuery, baseURL, w, reqCtx.observer)
		// codex 400 body retries (existing loop) using at.upProto + plan

		// success path
		if err == nil && res != nil && res.Status >= 200 && res.Status < 300 {
			if mode == model.ProtocolTransformModeAuto && at.phase == "upstream" {
				s.protocolSupportCache.Clear(cacheKey)
			}
			// prefix success log message if needed via handleProxySuccess path:
			// simplest: set reqCtx auto log marker fields or pass errMsg prefix through a thin wrapper
			return s.handleProxySuccess(...) // existing
		}

		// network error path
		if err != nil {
			// existing handleNetworkError — no auto fallback on network errors
			return s.handleNetworkError(...)
		}

		// HTTP error
		unsupported, reason := IsAutoProtocolUnsupported(res.Status, res.Body)
		canFallback := mode == model.ProtocolTransformModeAuto &&
			at.phase == "upstream" &&
			unsupported &&
			res != nil && !res.ResponseCommitted &&
			string(clientProto) != cfg.GetChannelType()

		if canFallback {
			// Log failure WITHOUT cooldown
			msg := WithAutoLogPrefix("upstream", false, fmt.Sprintf("protocol unsupported (%s); fallback to local", reason))
			// Prefer calling logProxyResult directly with status/body, then skip applyCooldownDecision
			s.logProxyResult(reqCtx, cfg, actualModel, selectedKey, res.Status,
				time.Since(reqCtx.channelStartTime).Seconds(), res, msg)
			// do not update success stats; failure stats OK if existing helpers allow without cooldown
			s.protocolSupportCache.MarkUnsupported(cacheKey, res.Status, reason, time.Now())
			// append local attempt if not already present
			attempts = append(attempts, attempt{phase: "local", upProto: protocol.Protocol(cfg.GetChannelType())})
			continue
		}

		// normal error handling (cooldown etc.)
		// if auto local phase, prefix message with [auto_local]
		return s.handleProxyErrorResponse(...)
	}
	return lastResult, lastAction, nil
}
```

**Critical implementation details:**

1. **Logging dual rows:** first protocol-miss uses `logProxyResult` + **must not** call `applyCooldownDecision`. Second attempt uses normal success/error handlers; for local phase set a short-lived marker on `reqCtx` (add fields):

```go
// proxyRequestContext additions
autoPhase     string // "", "upstream", "local"
autoNegCache  bool
```

Then in `logProxyResult` or `buildLogEntry`, if `reqCtx.autoPhase != ""`, prefix `ErrMsg`/message with `WithAutoLogPrefix`.

2. **Response writer reuse:** first upstream 404 must return `ResponseCommitted=false` (error responses already read body without writing client success). Confirm error path does not commit 404 to client; if it currently writes error to client immediately, auto fallback is impossible — inspect `handleErrorResponse` / non-2xx path and ensure auto mode buffers/suppresses client write on first miss. If current code writes error body to client on non-2xx, add a flag on observer/reqCtx `suppressClientWrite bool` for the first auto upstream attempt, or use a discarding/deferred writer for that attempt only.

** spiking note for implementer:** before coding fallback, read `handleErrorResponse` in `proxy_forward.go`. If non-2xx already writes to `w`, change first auto-upstream attempt to pass `http.Discard`/`httptest.ResponseRecorder` or deferred writer that is never committed on failure. Success path must still write to real `w`.

Recommended helper:

```go
func (s *Server) forwardOnceForAutoAttempt(..., writeToClient bool) (*fwResult, float64, error) {
	var writer http.ResponseWriter = w
	if !writeToClient {
		writer = newDiscardingResponseWriter() // Header/Write/WriteHeader no-op or buffer only
	}
	return s.forwardOnceAsync(..., writer, ...)
}
```

First auto upstream attempt: `writeToClient=false`.
Local / normal attempts: `writeToClient=true`.

3. **Body to send on local attempt:** use original `bodyToSend` / `reqCtx.body` prepared for client model redirect, not the already-translated upstream body from first attempt. Keep a copy before first attempt:

```go
originalBodyToSend := append([]byte(nil), bodyToSend...)
```

4. **Path for local attempt:** use channel-native path builders via `BuildTransformPlan` (it should recompute upstream path). Do not reuse Codex `/v1/responses` path when falling back to OpenAI.

- [ ] **Step 4: Run auto tests**

```bash
go test -tags sonic ./internal/app -run 'TestProxy_AutoMode_' -count=1 -v
```

Expected: PASS.

- [ ] **Step 5: Regression sample**

```bash
go test -tags sonic ./internal/app -run 'ProtocolTransform|Proxy_.*Transform|Proxy_.*Local|Proxy_.*Upstream' -count=1
```

- [ ] **Step 6: Commit**

```bash
git add internal/app/proxy_forward.go internal/app/proxy_util.go internal/app/request_context.go \
  internal/app/proxy_error.go internal/app/proxy_auto_fallback_test.go \
  internal/app/protocol_support_cache.go
git commit -m "feat(proxy): auto protocol mode upstream-first local fallback"
```

---

### Task 5: Cache invalidation on channel mutations

**Files:**
- Modify: existing channel update/delete handlers / `invalidateChannelRelatedCache`

- [ ] **Step 1: Find invalidation call sites**

```bash
rg -n 'invalidateChannelRelatedCache' internal/app --type go
```

- [ ] **Step 2: Clear protocol support cache**

```go
func (s *Server) invalidateChannelRelatedCache(channelID int64) {
	// existing...
	if s.protocolSupportCache != nil {
		s.protocolSupportCache.ClearChannel(channelID)
	}
}
```

- [ ] **Step 3: Tiny test or extend existing cache invalidation test**

```go
func TestInvalidateChannelRelatedCache_ClearsProtocolSupport(t *testing.T) {
	// mark unsupported, invalidate, assert miss
}
```

- [ ] **Step 4: Commit**

```bash
git commit -am "fix(app): clear protocol support cache on channel invalidation"
```

---

### Task 6: Full verification

- [ ] **Step 1: Focused packages**

```bash
go test -tags sonic ./internal/model -count=1
go test -tags sonic ./internal/app -run 'Auto|ProtocolSupport|ProtocolTransform' -count=1
```

- [ ] **Step 2: Broader app tests (may be long)**

```bash
go test -tags sonic ./internal/app -count=1
```

- [ ] **Step 3: Lint if available**

```bash
golangci-lint run ./internal/model/... ./internal/app/...
```

- [ ] **Step 4: Final commit only if fixes needed**

```bash
git status
# commit any fixups
```

---

## Spec coverage checklist

| Spec item | Task |
|-----------|------|
| Mode `auto` constant/normalize | Task 1 |
| Default remains upstream | Task 1 (no migration) |
| 12h neg cache key channel+url+protocol+model | Task 2 |
| Classifier 404-centric | Task 2 |
| Admin/UI allow auto | Task 3 |
| Exact URL rejects auto | Task 3 |
| Upstream-first same-request local fallback | Task 4 |
| Dual logs prefixes | Task 4 |
| No cooldown on protocol-miss | Task 4 |
| Stream/commit: first attempt discard client write | Task 4 |
| Cache hit direct local | Task 4 tests |
| No fallback 401/429/5xx | Task 4 tests |
| Clear cache on channel mutation | Task 5 |
| Upstream success clears neg entry | Task 4 |

## Placeholder / ambiguity scan

- No TBD left for v1 classifier (404 all treated unsupported; documented).
- Exact URL + auto: rejected like upstream.
- Client write suppression for first auto upstream attempt is explicitly required.

## Type consistency

- `ProtocolTransformModeAuto = "auto"`
- `ProtocolSupportCacheKey` fields used in Tasks 2/4/5
- Log prefixes `[auto_upstream]` / `[auto_local]`
- TTL `12 * time.Hour`

