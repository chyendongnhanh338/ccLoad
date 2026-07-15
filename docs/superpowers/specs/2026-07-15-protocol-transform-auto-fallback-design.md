# Protocol Transform Mode `auto` — Design Spec

**Date:** 2026-07-15  
**Status:** Approved for planning  
**Workspace:** `/root/docker/ccLoad-src`  
**Related runtime:** `/root/docker/ccLoad/data/ccload.db` log analysis (2434 rows, 577 errors)

---

## 1. Goal

Add a third channel protocol mode: **`auto`**.

When a channel is configured with `protocol_transform_mode=auto` and the client protocol differs from the channel native type:

1. Prefer a **real upstream request** using the client protocol (no local translation).
2. If that attempt fails with a **protocol/endpoint unsupported** signal, treat it as a normal failure for logging, **do not cool down**, write a **12h negative cache**, and **retry once** on the same channel/URL/key using **local protocol translation**.
3. Emit **two log rows** for that client request (upstream failure + local result).

Existing modes remain unchanged:

| Mode | Behavior |
|------|----------|
| `upstream` | Native/extra protocols are forwarded as-is. No automatic local fallback. |
| `local` | Extra protocols always translate to channel native protocol. |
| `auto` (new) | Try upstream first; on protocol-unsupported failure only, same-request local fallback. |

Default mode stays **`upstream`**. Channels are not migrated automatically.

---

## 2. Locked decisions

| Topic | Choice |
|-------|--------|
| Mode surface | New value `auto`; keep `local` / `upstream` |
| Fallback trigger | Conservative: primarily **HTTP 404 endpoint/path unsupported** |
| First failure handling | Log as failure; **no cooldown** when falling back |
| Same-request retry | Yes, exactly one upstream→local switch |
| Caching | Negative cache only, TTL **12 hours** |
| Cache key | `channel_id + base_url + client_protocol + actual_model` |
| Multi-URL | Cache and decision are **per URL**, not whole channel |
| Logging | Two proxy logs for fallback path |
| Stream | Fallback only before response is committed to client |
| Storage for cache | In-process memory map (restart loses cache; acceptable) |
| Schema | No DB migration required for mode string; no new log columns in v1 |

---

## 3. Non-goals (v1)

- Do not change default mode for existing channels.
- Do not fallback on 401/403/429/499/5xx/598.
- Do not fallback on generic 400/422 body errors.
- Do not fallback when local translation itself cannot build the request.
- Do not persist negative cache to SQLite/MySQL.
- Do not share support knowledge across channels.
- Do not add positive “definitely supported” long-term cache (only clear negative entry on upstream success).
- Do not redesign admin UI beyond accepting/displaying the new mode value where mode is already edited.

---

## 4. Evidence from production logs

From live `logs` table analysis:

- Dominant errors are **timeouts, 5xx, client cancel, model-group unavailable, rate limit** — these must **not** trigger protocol fallback.
- Clean protocol/endpoint failures that auto should catch:
  - `404 Invalid URL (POST /v1/responses)`
  - `404 Invalid URL (POST /v1/messages/v1/messages)`
- Noisy 400/422 examples that must **not** auto-fallback in v1:
  - `Argument not supported: external_web_access`
  - tool/content shape errors
  - local translate failures: `unsupported codex tool type "namespace"`
- Auth/quota errors (`401`, `403` 预扣费/额度/无权访问) must continue existing cooldown/return paths.

Therefore v1 classifier is intentionally narrow and high-precision.

---

## 5. Runtime behavior

### 5.1 Where it plugs in

Primary hook: channel attempt path around `forwardAttempt` / transform plan construction in `internal/app/proxy_forward.go`.

Current resolution:

```go
upstreamProtocol := cfg.ResolveUpstreamProtocol(clientProtocol)
// upstream mode + supported protocol => client protocol
// otherwise => channel native type
```

For `auto`, resolution becomes attempt-scoped:

1. If `clientProtocol == channelType` → native passthrough (no auto machinery).
2. Else if negative cache hit → force **local** plan (`upstreamProtocol = channelType`, transform on).
3. Else first attempt → force **upstream-direct** plan (`upstreamProtocol = clientProtocol`, transform off), even though mode is not the old pure `upstream` mode.
4. On protocol-unsupported failure and response not committed → second attempt with **local** plan.

`ResolveUpstreamProtocol` may gain an explicit helper such as `ResolveAutoAttemptProtocol(...)` rather than overloading the existing method with hidden retry state.

### 5.2 State machine (single channel attempt)

```text
input: cfg.mode=auto, clientProtocol, actualModel, baseURL, key

if clientProtocol == cfg.channelType:
  forward native once; done

cacheKey = (cfg.id, normalize(baseURL), clientProtocol, actualModel)

if cache.HasValid(cacheKey):
  plan = localTransformPlan
  res = forward(plan)
  log row with mode=auto_local, neg_cache_hit=true
  apply normal success/error/cooldown handling for this local result
  return

plan = upstreamDirectPlan
res = forward(plan)

if success:
  cache.Delete(cacheKey)   // recover if upstream became capable
  log success as normal (mode marker auto_upstream optional)
  return success

if responseCommitted:
  log failure (auto_upstream)
  if isProtocolUnsupported(res):
    cache.Put(cacheKey, reason, 12h)
  apply normal cooldown/error handling
  return failure

if !isProtocolUnsupported(res):
  log failure (auto_upstream)
  apply normal cooldown/error handling
  return failure

// protocol unsupported, can still switch
log failure (auto_upstream, fallback=pending)
// NO cooldown for this upstream protocol-miss
cache.Put(cacheKey, reason, 12h)
plan2 = localTransformPlan
res2 = forward(plan2)
log result (auto_local, fallback_from=upstream)
apply normal success/error/cooldown handling for res2
return res2
```

Hard limits:

- At most **one** upstream→local switch per client request per channel attempt.
- Local failure does not try upstream again in the same attempt.
- Existing Codex-specific 400 body retries remain inside a single plan attempt and run before declaring that attempt’s result.

### 5.3 Interaction with key/channel retry loop

Order:

1. Build/select channel + URL + key (existing).
2. Auto upstream attempt and optional local fallback (new, same channel/URL/key).
3. If final result of that attempt still fails with retriable class → existing `ActionRetryKey` / `ActionRetryChannel` / URL backoff.

The protocol-miss upstream attempt must not consume cooldown budget.

---

## 6. Protocol-unsupported classifier (v1)

Function sketch: `isAutoProtocolUnsupported(status int, body []byte, err error) (bool, reason string)`

### Trigger: true only if all apply

1. HTTP status is **404** (network errors are false).
2. Body/message matches at least one pattern (case-insensitive), including existing log shapes:
   - `invalid url`
   - `unknown endpoint` / `no route`
   - `not found` when clearly path/endpoint oriented
3. Prefer matching the live samples:
   - `Invalid URL (POST /v1/responses)`
   - `Invalid URL (POST /v1/messages/...)`

If status is 404 and body is empty/truncated but request path is a known foreign protocol endpoint for this channel type, implementation may still treat as unsupported. Spec default: **404 + (pattern match OR empty body)** is acceptable for v1 only when the attempted upstream path is not the channel-native family path. If uncertain, require pattern match.

### Explicit false

- 401, 402, 403, 429, 499
- 408 / 504 / 598 timeouts
- any 5xx except we already exclude them by requiring 404
- messages containing model group unavailability / no active keys / quota / auth
- local translation construction errors
- feature rejection like `Argument not supported:`

False negatives are preferred over false positives.

---

## 7. Negative cache

### Key

```text
channel_id|base_url|client_protocol|actual_model
```

Normalization:

- `base_url`: trimmed, exact selected upstream base used for the attempt (same string tracked in logs/`base_url`).
- `client_protocol`: lower-case anthropic|openai|gemini|codex.
- `actual_model`: post-redirect model name used for upstream, not the raw client alias when redirect exists.

### Value

- `reason` (short string)
- `status_code`
- `stored_at`
- `expires_at = stored_at + 12h`

### Semantics

| Event | Cache action |
|-------|--------------|
| Protocol-unsupported upstream miss | Put/refresh 12h |
| Upstream direct success | Delete key |
| Local success after fallback | Keep negative entry (upstream still unsupported) |
| Channel update/delete | Delete all keys for `channel_id` |
| Process restart | Cache empty |

Implementation module: `internal/app/protocol_support_cache.go` (name flexible) with mutex-protected map + periodic lazy expiry on read.

No cross-instance coordination required in v1.

---

## 8. Logging

### Two rows on fallback path

1. **Upstream miss row**
   - Normal failure fields (`status_code`, `message`, `channel_id`, `base_url`, model, duration, etc.).
   - Marker in `message` prefix or structured debug text:
     - `[auto_upstream] ...`
     - optional `fallback=pending`
2. **Local attempt row**
   - Success or failure of local request.
   - Marker:
     - `[auto_local] ...`
     - `fallback_from=upstream` or `neg_cache_hit=true`

### Single-row cases

- Cache hit direct local: one row marked `[auto_local] neg_cache_hit=true`.
- Upstream success: one normal success row; optional `[auto_upstream]`.
- Upstream non-protocol failure: one failure row; existing cooldown behavior; no second row.

### v1 storage choice

No new DB columns. Use message prefix markers so existing log UI works immediately.

Accepted consequence: error-rate metrics count the first failed row. This matches the product decision “first request failure is a failure.”

---

## 9. Stream / response commit rules

Reuse current deferred response writer behavior:

- If client response **not committed**: protocol-miss may switch to local and send only the local response to client.
- If client response **already committed**: no protocol switch; log failure; write negative cache if classifier matches; finish attempt as failure.

Never interleave upstream SSE with local-translated SSE on the same client response.

---

## 10. Request rebuild for local fallback

When switching:

1. Keep same `cfg`, `baseURL`, `apiKey`, `actualModel`, streaming flag, original client body.
2. Set `upstreamProtocol = channelType`.
3. `BuildTransformPlan(client → channelType)` with `NeedsTransform=true`.
4. Translate request body via protocol registry.
5. Recompute upstream path for native protocol family.
6. Rebuild headers for native upstream protocol (drop stale client-protocol-only headers as existing transform path already does).
7. Forward once.

If local plan/translate fails before HTTP, log that failure as the second row (or the only row on cache-hit path) and continue with normal error handling. Do not invent a third attempt.

---

## 11. Config / API / validation

### Model layer

- Add `ProtocolTransformModeAuto = "auto"`.
- `NormalizeProtocolTransformMode` accepts `auto`.
- Invalid values still rejected.

### Resolve semantics

- `GetProtocolTransformMode()` may return `auto`.
- `SupportsProtocol` for auto uses configured transforms the same way as upstream exposure: channel can advertise extra client protocols.
- For routing eligibility, auto channels that list a transform protocol remain candidates for that client protocol.
- Local transform capability is checked when building the local fallback plan; unsupported pairs fail clearly.

### Admin validation

- Allowed modes: `local | upstream | auto`.
- Exact-upstream URL marker constraints remain as today; if current code forbids certain mode+marker combos, apply the same conservative checks to auto as to upstream unless tests show otherwise. Prefer: exact URL marker still allowed with auto, because fallback local may need different path handling—if conflict exists, document and keep current exact-URL behavior (no auto path rewrite magic beyond existing transform path builders).

### UI / CSV

- Wherever mode is selected or imported, accept `auto`.
- No large UI redesign required in v1.

### Persistence

- Column `channels.protocol_transform_mode` already string-typed.
- No migration beyond accepting new value.

---

## 12. Observability & ops notes

- Expect higher raw error counts for auto channels that frequently miss upstream protocol support (by design: first miss logged).
- After cache warm-up, repeated traffic should mostly show single `[auto_local] neg_cache_hit=true` rows.
- 12h later, one probe upstream miss may reappear.

---

## 13. Testing plan

### Unit

- classifier true/false matrix from real log snippets
- cache put/get/expire/delete/channel purge
- mode normalization includes auto

### Integration / proxy

1. auto + upstream 404 Invalid URL → two logs, local success, no cooldown on first miss
2. second request same key → cache hit, only local attempt
3. auto + 401/403/429/503 → no fallback, existing cooldown/return behavior
4. auto + streaming committed response → no same-request fallback; cache written if classifier matches
5. auto + client protocol equals channel type → no double attempt
6. upstream/local modes regression unchanged
7. after 12h expiry (fake clock) → probe upstream again
8. channel update clears cache entries for that channel
9. local fallback translate failure surfaces as failure without loop

Commands (implementation phase):

```bash
go test -tags sonic ./internal/app -run 'Auto|ProtocolSupport|TransformMode'
go test -tags sonic ./internal/model -run 'ProtocolTransform'
go test -tags sonic ./internal/app -count=1
```

---

## 14. Implementation map

| Area | Change |
|------|--------|
| `internal/model/config.go` | mode constant, normalize, any resolve helpers |
| `internal/app/protocol_support_cache.go` | new cache + classifier helpers |
| `internal/app/proxy_forward.go` | auto attempt/fallback orchestration |
| `internal/app/admin_types.go` (+ tests) | validate `auto` |
| admin/CSV/UI touchpoints if they hardcode mode enums | allow `auto` |
| tests under `internal/app`, `internal/model` | coverage above |

Keep changes surgical; do not refactor unrelated retry stacks.

---

## 15. Rollout

1. Implement + unit/integration tests.
2. Deploy build from `ccLoad-src`.
3. Enable `auto` on a small set of multi-protocol channels (e.g. those exposing codex/anthropic transforms on openai-native gateways).
4. Watch logs for `[auto_upstream]` / `[auto_local]` markers and confirm 401/429/5xx are not being fallback-misclassified.
5. Broaden only after classifier precision looks good.

---

## 16. Open follow-ups (explicitly later)

- Expand classifier to selected 422 protocol-shape patterns after more labeled samples.
- Optional DB columns for `protocol_mode` / `fallback` instead of message prefixes.
- Optional persistent negative cache.
- Admin UI badge for “auto fallback used”.

---

## 17. Spec self-review

- No TBD placeholders left for v1 behavior.
- Conflicts resolved: first failure is logged, but cooldown suppressed only for protocol-miss fallback path.
- Scope is one feature (auto mode + cache + logging markers), suitable for a single implementation plan.
- Ambiguities closed: cache key includes model+URL; classifier v1 is 404-centric; stream only pre-commit.
