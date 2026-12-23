package modelsdev

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

const effortCatalog = `{
	"anthropic":{"models":{
		"claude-opus-5-6":{"reasoning_options":[{"type":"toggle"},{"type":"effort","values":["low","medium","high","xhigh","max"]}]},
		"claude-haiku-4-5":{"reasoning_options":[{"type":"budget_tokens","min":1024}]}}},
	"xai":{"models":{"grok-imagine-image":{}}},
	"openai":{"models":"malformed"},
	"reseller":{"models":{"claude-opus-5-6":{"reasoning_options":[{"type":"effort","values":["low"]}]},"only-reseller":{"reasoning_options":[{"type":"effort","values":["low"]}]}}}
}`

func waitForEfforts(t *testing.T, client *Client, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("reasoning levels did not load")
		}
	}
}

func TestEffortLevels(t *testing.T) {
	var hits atomic.Int32
	var down atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if down.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(effortCatalog))
	}))
	t.Cleanup(server.Close)
	cache := filepath.Join(t.TempDir(), CacheFileName)
	newClient := func() *Client {
		client := NewClient(server.Client())
		client.Sources = []source{{Name: "test", URL: server.URL}}
		client.SetCacheFile(cache)
		return client
	}

	client := newClient()
	if got := client.EffortLevels("claude-opus-5-6"); got != nil || hits.Load() != 0 {
		t.Fatalf("lookup before warming = %v, downloads = %d", got, hits.Load())
	}
	client.WarmEfforts()
	waitForEfforts(t, client, func() bool { return client.EffortLevels("claude-opus-5-6") != nil })
	if got := client.EffortLevels(" Claude-Opus-5-6 "); !slices.Equal(got, []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Fatalf("levels = %v", got)
	}
	for _, id := range []string{"claude-haiku-4-5", "grok-imagine-image", "only-reseller", "unknown", ""} {
		if got := client.EffortLevels(id); got != nil {
			t.Fatalf("%q levels = %v, want none", id, got)
		}
	}

	// A restarted plugin answers from disk while models.dev is unreachable, and
	// repeated lookups do not each start a download.
	down.Store(true)
	restarted := newClient()
	restarted.WarmEfforts()
	waitForEfforts(t, restarted, func() bool {
		restarted.mu.Lock()
		defer restarted.mu.Unlock()
		return !restarted.effortsLoading
	})
	before := hits.Load()
	for range 20 {
		if restarted.EffortLevels("claude-opus-5-6") == nil {
			t.Fatal("disk cache was not used")
		}
	}
	if hits.Load() != before {
		t.Fatalf("lookups started %d downloads", hits.Load()-before)
	}
}
