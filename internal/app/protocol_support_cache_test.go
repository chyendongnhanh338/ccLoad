package app

import (
	"strings"
	"testing"
	"time"
)

func TestProtocolSupportCache_PutGetExpire(t *testing.T) {
	t.Parallel()
	c := NewProtocolSupportCache()
	key := ProtocolSupportCacheKey{ChannelID: 1, BaseURL: "https://x", ClientProtocol: "codex", ActualModel: "gpt"}
	if c.IsUnsupported(key, time.Now()) {
		t.Fatal("empty cache should miss")
	}
	now := time.Now()
	c.MarkUnsupported(key, 404, "invalid url", now)
	if !c.IsUnsupported(key, now) {
		t.Fatal("expected hit")
	}
	if c.IsUnsupported(key, now.Add(12*time.Hour+time.Second)) {
		t.Fatal("expected expire after 12h")
	}
}

func TestProtocolSupportCache_DeleteOnSuccessAndChannelPurge(t *testing.T) {
	t.Parallel()
	c := NewProtocolSupportCache()
	key := ProtocolSupportCacheKey{ChannelID: 9, BaseURL: "https://a", ClientProtocol: "anthropic", ActualModel: "m"}
	now := time.Now()
	c.MarkUnsupported(key, 404, "invalid url", now)
	c.Clear(key)
	if c.IsUnsupported(key, now) {
		t.Fatal("cleared key should miss")
	}
	c.MarkUnsupported(key, 404, "invalid url", now)
	c.ClearChannel(9)
	if c.IsUnsupported(key, now) {
		t.Fatal("channel purge should miss")
	}
}

func TestIsAutoProtocolUnsupported(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"404 invalid url responses", 404, `{"error":{"message":"Invalid URL (POST /v1/responses)"}}`, true},
		{"404 invalid url messages", 404, `Invalid URL (POST /v1/messages/v1/messages)`, true},
		{"404 empty", 404, ``, true},
		{"401", 401, `invalid token`, false},
		{"403 quota", 403, `预扣费额度失败`, false},
		{"429", 429, `rate`, false},
		{"503 model", 503, `model_not_found`, false},
		{"400 arg", 400, `Argument not supported: external_web_access`, false},
		{"422 shape", 422, `ModelInput`, false},
		{"500", 500, `boom`, false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, _ := IsAutoProtocolUnsupported(tc.status, []byte(tc.body))
			if got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestAutoLogPrefix(t *testing.T) {
	t.Parallel()
	if !strings.Contains(WithAutoLogPrefix("upstream", false, "boom"), "[auto_upstream]") {
		t.Fatal("missing upstream prefix")
	}
	if !strings.Contains(WithAutoLogPrefix("local", true, "ok"), "neg_cache_hit=true") {
		t.Fatal("missing neg cache marker")
	}
}

func TestProtocolSupportCache_ClearAll(t *testing.T) {
	t.Parallel()
	c := NewProtocolSupportCache()
	now := time.Now()
	c.MarkUnsupported(ProtocolSupportCacheKey{ChannelID: 1, BaseURL: "https://a", ClientProtocol: "codex", ActualModel: "m"}, 404, "x", now)
	c.MarkUnsupported(ProtocolSupportCacheKey{ChannelID: 2, BaseURL: "https://b", ClientProtocol: "anthropic", ActualModel: "n"}, 404, "y", now)
	c.ClearAll()
	if c.IsUnsupported(ProtocolSupportCacheKey{ChannelID: 1, BaseURL: "https://a", ClientProtocol: "codex", ActualModel: "m"}, now) {
		t.Fatal("expected clear all")
	}
}

func TestInvalidateChannelListCache_ClearsProtocolSupport(t *testing.T) {
	t.Parallel()
	s := &Server{protocolSupportCache: NewProtocolSupportCache()}
	key := ProtocolSupportCacheKey{ChannelID: 3, BaseURL: "https://c", ClientProtocol: "codex", ActualModel: "m"}
	now := time.Now()
	s.protocolSupportCache.MarkUnsupported(key, 404, "invalid url", now)
	s.InvalidateChannelListCache()
	if s.protocolSupportCache.IsUnsupported(key, now) {
		t.Fatal("channel list invalidation should clear protocol support cache")
	}
}
