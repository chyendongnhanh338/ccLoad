package app

import (
	"strings"
	"sync"
	"time"
)

const protocolSupportNegativeTTL = 12 * time.Hour

// ProtocolSupportCacheKey identifies an upstream protocol support observation.
type ProtocolSupportCacheKey struct {
	ChannelID      int64
	BaseURL        string
	ClientProtocol string
	ActualModel    string
}

type protocolSupportEntry struct {
	StatusCode int
	Reason     string
	ExpiresAt  time.Time
}

// ProtocolSupportCache stores negative protocol-support observations in memory.
type ProtocolSupportCache struct {
	mu   sync.RWMutex
	data map[ProtocolSupportCacheKey]protocolSupportEntry
}

// NewProtocolSupportCache creates an empty negative-support cache.
func NewProtocolSupportCache() *ProtocolSupportCache {
	return &ProtocolSupportCache{data: make(map[ProtocolSupportCacheKey]protocolSupportEntry)}
}

func (c *ProtocolSupportCache) keyNorm(k ProtocolSupportCacheKey) ProtocolSupportCacheKey {
	k.BaseURL = strings.TrimSpace(k.BaseURL)
	k.ClientProtocol = strings.ToLower(strings.TrimSpace(k.ClientProtocol))
	k.ActualModel = strings.TrimSpace(k.ActualModel)
	return k
}

// IsUnsupported reports whether the key is currently marked unsupported.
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
	if !now.Before(ent.ExpiresAt) {
		c.mu.Lock()
		if cur, ok := c.data[k]; ok && !now.Before(cur.ExpiresAt) {
			delete(c.data, k)
		}
		c.mu.Unlock()
		return false
	}
	return true
}

// MarkUnsupported records a protocol-unsupported observation for 12 hours.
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

// Clear removes one cache entry.
func (c *ProtocolSupportCache) Clear(k ProtocolSupportCacheKey) {
	if c == nil {
		return
	}
	k = c.keyNorm(k)
	c.mu.Lock()
	delete(c.data, k)
	c.mu.Unlock()
}

// ClearChannel removes all entries for a channel.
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

// ClearAll drops every negative-support observation.
func (c *ProtocolSupportCache) ClearAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.data = make(map[ProtocolSupportCacheKey]protocolSupportEntry)
	c.mu.Unlock()
}

// IsAutoProtocolUnsupported reports high-confidence protocol/endpoint unsupported failures.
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
		return true, "http_404"
	}
}

// WithAutoLogPrefix adds auto-mode markers to a proxy log message.
func WithAutoLogPrefix(phase string, negCacheHit bool, msg string) string {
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
