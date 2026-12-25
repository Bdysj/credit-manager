package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yuluo688/credit-manager/internal/money"
	"github.com/yuluo688/credit-manager/internal/store"
)

func voiceTestKey(t *testing.T, s *Service, quota money.MicroUSD) store.PluginKey {
	t.Helper()
	key, _, err := s.MintKey(context.Background(), BootstrapCallerID, "voice", quota, nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestRecordVoiceUsageChargesOnceEvenWithFreeCatchAllRule(t *testing.T) {
	ctx := context.Background()
	s := quotaService(t)
	// A new database starts with an enabled, free ".*" rule.
	if rule, err := s.Store().ResolvePricingRule(ctx, RealtimeVoiceModel); err != nil || rule.Price.Input != 0 {
		t.Fatalf("catch-all rule = %#v, %v", rule, err)
	}
	key := voiceTestKey(t, s, 0)
	call := VoiceUsage{RequestID: "call", Principal: key.Principal, Model: LiveVoiceModel, Executor: "CodexLiveVoice", Duration: 90 * time.Second}
	reply := VoiceUsage{
		RequestID: "reply", Principal: key.Principal, Model: RealtimeVoiceModel, TokenPriced: true,
		Usage: money.TokenUsage{Input: 118, Output: 60, ReportedTotal: 178}, Audio: VoiceAudioTokens{Output: 42},
	}
	for range 2 {
		for _, voice := range []VoiceUsage{call, reply} {
			if err := s.RecordVoiceUsage(ctx, voice); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 90 s at $0.05/min, then 118 text in, 18 text out and 42 audio out.
	const want = 75_000 + 472 + 288 + 2_688
	got, err := s.Store().GetPluginKey(ctx, key.ID)
	if err != nil || got.SettledSpendMicroUSD != want {
		t.Fatalf("spend = %d, want %d (%v)", got.SettledSpendMicroUSD, want, err)
	}
	entries, err := s.Store().ListUsage(ctx, store.UsageFilter{PluginKeyID: key.ID, Limit: 10})
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %d, %v", len(entries), err)
	}
}

func TestRealtimeCostSeparatesAudioAndCache(t *testing.T) {
	cost, err := realtimeCost("gpt-realtime", money.TokenUsage{Input: 1_000_000, CacheRead: 500_000, Cached: 500_000},
		VoiceAudioTokens{Input: 400_000, CachedInput: 100_000})
	// audio 300k*32 + 100k*0.4; text 200k*4 + 400k*0.4
	if want := money.MicroUSD(9_600_000 + 40_000 + 800_000 + 160_000); err != nil || cost != want {
		t.Fatalf("cost = %d, want %d (%v)", cost, want, err)
	}
}

func TestVoiceUsageOverQuotaIsKeptAndBlocksNextSession(t *testing.T) {
	ctx := context.Background()
	s := quotaService(t)
	key := voiceTestKey(t, s, 10_000)
	if err := s.AdmitVoice(ctx, key.Principal, LiveVoiceModel); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := s.RecordVoiceUsage(ctx, VoiceUsage{RequestID: id, Principal: key.Principal, Model: LiveVoiceModel, Duration: time.Minute}); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.Store().GetPluginKey(ctx, key.ID)
	if got.SettledSpendMicroUSD != 100_000 || got.HeldAmountMicroUSD != 0 {
		t.Fatalf("key = %#v", got)
	}
	if err := s.AdmitVoice(ctx, key.Principal, LiveVoiceModel); !errors.Is(err, store.ErrInsufficientQuota) {
		t.Fatalf("admission error = %v", err)
	}
}

func TestWarmupFailureNoticeClears(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) *Service {
		s := quotaService(t)
		s.SetAuthQuotaSource(&fakeQuotaSource{
			files:     []AuthQuotaFile{{ID: "auth-1", AuthIndex: "idx-1", Provider: "claude", Label: "ops"}},
			auth:      quotaJSON("claude"),
			responses: map[string]string{"oauth/usage": `{"five_hour":{"utilization":0.1,"resets_at":"2030-01-01T00:00:00Z"}}`},
		})
		s.SetAuthWarmupExecutor(&fakeAuthWarmupExecutor{err: errors.New("warmup request returned status 404")})
		item, err := s.WarmupAuthQuota(ctx, "claude", "auth-1", "idx-1", []string{"claude-old"})
		if err != nil || item.Warmup == nil || item.Warmup.Status != "failed" {
			t.Fatalf("failed warmup must be shown: %#v %v", item.Warmup, err)
		}
		// Background refreshes keep a failure visible.
		if item, err = s.RefreshAuthQuota(ctx, "", "claude", "auth-1", "idx-1"); err != nil || item.Warmup == nil {
			t.Fatalf("background refresh hid the failure: %v", err)
		}
		return s
	}
	t.Run("operator sync", func(t *testing.T) {
		s := setup(t)
		if item, err := s.SyncAuthQuota(ctx, "", "claude", "auth-1", "idx-1"); err != nil || item.Warmup != nil {
			t.Fatalf("warmup = %#v, %v", item.Warmup, err)
		}
		if item, err := s.WarmupAuthQuota(ctx, "claude", "auth-1", "idx-1", []string{"claude-old"}); err != nil || item.Warmup == nil {
			t.Fatalf("a new failure must be shown again: %v", err)
		}
	})
	t.Run("later successful request", func(t *testing.T) {
		s := setup(t)
		time.Sleep(3 * time.Millisecond)
		key := voiceTestKey(t, s, 0)
		if err := s.RecordVoiceUsage(ctx, VoiceUsage{RequestID: "ok", Principal: key.Principal, Model: "claude-x",
			Usage: money.TokenUsage{Input: 1, Output: 1}, Auth: store.AuthIdentity{AuthID: "auth-1", Provider: "claude"}}); err != nil {
			t.Fatal(err)
		}
		if item, err := s.RefreshAuthQuota(ctx, "", "claude", "auth-1", "idx-1"); err != nil || item.Warmup != nil {
			t.Fatalf("warmup = %#v, %v", item.Warmup, err)
		}
	})
}
