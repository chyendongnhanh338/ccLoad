package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ccLoad/internal/model"
)

func TestProxy_AutoMode_Upstream404ThenLocalSuccess(t *testing.T) {
	t.Parallel()

	var responsesHits atomic.Int64
	var chatHits atomic.Int64
	env := setupProxyTestEnv(t, []testChannel{
		{name: "openai-auto", channelType: "openai", models: "gpt-4o", apiKey: "sk-oai"},
	}, map[int]string{0: "https://openai-auto.example.com"})

	env.server.client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Path, "/responses"):
				responsesHits.Add(1)
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body: io.NopCloser(bytes.NewReader([]byte(
						`{"error":{"message":"Invalid URL (POST /v1/responses)","type":"invalid_request_error"}}`,
					))),
				}, nil
			case strings.Contains(r.URL.Path, "/chat/completions"):
				chatHits.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body: io.NopCloser(bytes.NewReader([]byte(
						`{"id":"chatcmpl_1","object":"chat.completion","created":0,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":5,"total_tokens":8}}`,
					))),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":"unexpected path ` + r.URL.Path + `"}`))),
				}, nil
			}
		}),
	}

	configs, err := env.store.ListConfigs(context.Background())
	if err != nil {
		t.Fatalf("ListConfigs: %v", err)
	}
	cfg := configs[0]
	cfg.ProtocolTransforms = []string{"codex"}
	cfg.ProtocolTransformMode = model.ProtocolTransformModeAuto
	if _, err := env.store.UpdateConfig(context.Background(), cfg.ID, cfg); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	env.server.InvalidateChannelListCache()

	w := doProxyRequest(t, env.engine, http.MethodPost, "/v1/responses", map[string]any{
		"model": "gpt-4o",
		"input": []map[string]any{{
			"type": "message",
			"role": "user",
			"content": []map[string]string{{
				"type": "input_text",
				"text": "hi",
			}},
		}},
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if responsesHits.Load() != 1 {
		t.Fatalf("responses hits=%d want 1", responsesHits.Load())
	}
	if chatHits.Load() != 1 {
		t.Fatalf("chat hits=%d want 1", chatHits.Load())
	}

	// Wait for dual logs: 404 auto_upstream + 200 auto_local
	ctx := context.Background()
	since := time.Now().Add(-time.Minute)
	deadline := time.Now().Add(3 * time.Second)
	var sawUpstreamFail, sawLocalOK bool
	for time.Now().Before(deadline) {
		logs, err := env.store.ListLogs(ctx, since, 50, 0, &model.LogFilter{LogSource: model.LogSourceProxy})
		if err != nil {
			t.Fatalf("ListLogs: %v", err)
		}
		for _, entry := range logs {
			if entry.ChannelID != cfg.ID {
				continue
			}
			if entry.StatusCode == 404 && strings.Contains(entry.Message, "[auto_upstream]") {
				sawUpstreamFail = true
			}
			if entry.StatusCode == 200 && strings.Contains(entry.Message, "[auto_local]") {
				sawLocalOK = true
			}
		}
		if sawUpstreamFail && sawLocalOK {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sawUpstreamFail || !sawLocalOK {
		t.Fatalf("dual logs missing: upstream_fail=%v local_ok=%v", sawUpstreamFail, sawLocalOK)
	}

	// Channel should not be cooled from protocol-miss.
	reloadedList, err := env.store.ListConfigs(ctx)
	if err != nil {
		t.Fatalf("ListConfigs: %v", err)
	}
	var reloaded *model.Config
	for _, item := range reloadedList {
		if item.ID == cfg.ID {
			reloaded = item
			break
		}
	}
	if reloaded == nil {
		t.Fatal("channel not found after request")
	}
	if reloaded.CooldownUntil > time.Now().Unix() {
		t.Fatalf("channel should not be cooled, cooldown_until=%d", reloaded.CooldownUntil)
	}
}

func TestProxy_AutoMode_NegCacheSkipsUpstream(t *testing.T) {
	t.Parallel()

	var responsesHits atomic.Int64
	var chatHits atomic.Int64
	env := setupProxyTestEnv(t, []testChannel{
		{name: "openai-auto-cache", channelType: "openai", models: "gpt-4o", apiKey: "sk-oai"},
	}, map[int]string{0: "https://openai-auto-cache.example.com"})

	env.server.client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/responses") {
				responsesHits.Add(1)
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body: io.NopCloser(bytes.NewReader([]byte(
						`{"error":{"message":"Invalid URL (POST /v1/responses)"}}`,
					))),
				}, nil
			}
			chatHits.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(bytes.NewReader([]byte(
					`{"id":"chatcmpl_1","object":"chat.completion","created":0,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
				))),
			}, nil
		}),
	}

	configs, err := env.store.ListConfigs(context.Background())
	if err != nil {
		t.Fatalf("ListConfigs: %v", err)
	}
	cfg := configs[0]
	cfg.ProtocolTransforms = []string{"codex"}
	cfg.ProtocolTransformMode = model.ProtocolTransformModeAuto
	if _, err := env.store.UpdateConfig(context.Background(), cfg.ID, cfg); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	env.server.InvalidateChannelListCache()

	body := map[string]any{
		"model": "gpt-4o",
		"input": []map[string]any{{
			"type": "message",
			"role": "user",
			"content": []map[string]string{{
				"type": "input_text",
				"text": "hi",
			}},
		}},
	}
	if w := doProxyRequest(t, env.engine, http.MethodPost, "/v1/responses", body, nil); w.Code != http.StatusOK {
		t.Fatalf("first request: %d %s", w.Code, w.Body.String())
	}
	if responsesHits.Load() != 1 || chatHits.Load() != 1 {
		t.Fatalf("after first: responses=%d chat=%d", responsesHits.Load(), chatHits.Load())
	}

	if w := doProxyRequest(t, env.engine, http.MethodPost, "/v1/responses", body, nil); w.Code != http.StatusOK {
		t.Fatalf("second request: %d %s", w.Code, w.Body.String())
	}
	if responsesHits.Load() != 1 {
		t.Fatalf("second request should skip upstream responses path, hits=%d", responsesHits.Load())
	}
	if chatHits.Load() != 2 {
		t.Fatalf("chat hits=%d want 2", chatHits.Load())
	}
}

func TestProxy_AutoMode_NoFallbackOn401(t *testing.T) {
	t.Parallel()

	var responsesHits atomic.Int64
	var chatHits atomic.Int64
	env := setupProxyTestEnv(t, []testChannel{
		{name: "openai-auto-401", channelType: "openai", models: "gpt-4o", apiKey: "sk-oai"},
	}, map[int]string{0: "https://openai-auto-401.example.com"})

	env.server.client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/responses") {
				responsesHits.Add(1)
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"message":"Invalid token"}}`))),
				}, nil
			}
			chatHits.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader([]byte(`{}`))),
			}, nil
		}),
	}

	configs, err := env.store.ListConfigs(context.Background())
	if err != nil {
		t.Fatalf("ListConfigs: %v", err)
	}
	cfg := configs[0]
	cfg.ProtocolTransforms = []string{"codex"}
	cfg.ProtocolTransformMode = model.ProtocolTransformModeAuto
	if _, err := env.store.UpdateConfig(context.Background(), cfg.ID, cfg); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	env.server.InvalidateChannelListCache()

	w := doProxyRequest(t, env.engine, http.MethodPost, "/v1/responses", map[string]any{
		"model": "gpt-4o",
		"input": []map[string]any{{
			"type": "message",
			"role": "user",
			"content": []map[string]string{{
				"type": "input_text",
				"text": "hi",
			}},
		}},
	}, nil)
	if w.Code == http.StatusOK {
		t.Fatalf("expected non-200 on auth failure, got %d", w.Code)
	}
	if responsesHits.Load() != 1 {
		t.Fatalf("responses hits=%d", responsesHits.Load())
	}
	if chatHits.Load() != 0 {
		t.Fatalf("must not fallback to local on 401, chat hits=%d", chatHits.Load())
	}
}

func TestProxy_AutoMode_NativeProtocolSingleAttempt(t *testing.T) {
	t.Parallel()

	var chatHits atomic.Int64
	var otherHits atomic.Int64
	env := setupProxyTestEnv(t, []testChannel{
		{name: "openai-auto-native", channelType: "openai", models: "gpt-4o", apiKey: "sk-oai"},
	}, map[int]string{0: "https://openai-auto-native.example.com"})

	env.server.client = &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/chat/completions") {
				chatHits.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body: io.NopCloser(bytes.NewReader([]byte(
						`{"id":"chatcmpl_1","object":"chat.completion","created":0,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
					))),
				}, nil
			}
			otherHits.Add(1)
			return &http.Response{StatusCode: 500, Body: io.NopCloser(bytes.NewReader(nil))}, nil
		}),
	}

	configs, err := env.store.ListConfigs(context.Background())
	if err != nil {
		t.Fatalf("ListConfigs: %v", err)
	}
	cfg := configs[0]
	cfg.ProtocolTransforms = []string{"codex"}
	cfg.ProtocolTransformMode = model.ProtocolTransformModeAuto
	if _, err := env.store.UpdateConfig(context.Background(), cfg.ID, cfg); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	env.server.InvalidateChannelListCache()

	w := doProxyRequest(t, env.engine, http.MethodPost, "/v1/chat/completions", map[string]any{
		"model":    "gpt-4o",
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if chatHits.Load() != 1 || otherHits.Load() != 0 {
		t.Fatalf("chat=%d other=%d", chatHits.Load(), otherHits.Load())
	}
}
