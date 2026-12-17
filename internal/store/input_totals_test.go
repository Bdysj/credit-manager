package store

import (
	"context"
	"testing"
	"time"

	"github.com/yuluo688/credit-manager/internal/money"
)

func TestDisplayInputSQLMatchesProviderAccounting(t *testing.T) {
	st := newTestStore(t)
	defer st.Close()
	cases := []struct {
		name, model, provider string
		usage                 money.TokenUsage
		want                  int64
	}{
		{"claude", "claude-opus", "claude", money.TokenUsage{Input: 4, Output: 100, Reasoning: 20, Cached: 900, CacheRead: 900, CacheCreation: 96, ReportedTotal: 1100}, 1000},
		{"openai", "gpt", "openai", money.TokenUsage{Input: 1000, Output: 100, Reasoning: 20, Cached: 800, CacheRead: 800, ReportedTotal: 1100}, 1000},
		{"legacy_cached_aliases_creation", "claude", "claude", money.TokenUsage{Input: 5, Output: 5, Cached: 100, CacheCreation: 100, ReportedTotal: 110}, 105},
		{"claude_without_total", "alias", "anthropic", money.TokenUsage{Input: 4, Output: 100, CacheRead: 900, CacheCreation: 96}, 1000},
		{"openai_without_total", "gpt", "openai", money.TokenUsage{Input: 1000, Output: 100, Cached: 800}, 1000},
		{"empty", "m", "", money.TokenUsage{}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := tc.usage
			var got int64
			query := `WITH u AS (SELECT ? input_tokens, ? output_tokens, ? cached_tokens, ? cache_read_tokens, ? cache_creation_tokens, ? total_tokens, ? model, ? auth_provider) SELECT ` + usageInputTotalSQL("u.") + ` FROM u`
			err := st.db.QueryRow(query, u.Input, u.Output, u.Cached, u.CacheRead, u.CacheCreation, u.ReportedTotal, tc.model, tc.provider).Scan(&got)
			if err != nil || got != tc.want || money.DisplayInputTotal(u, tc.model, tc.provider) != tc.want {
				t.Fatalf("SQL=%d Go=%d want=%d err=%v", got, money.DisplayInputTotal(u, tc.model, tc.provider), tc.want, err)
			}
		})
	}
}

func TestCachedInputTotalsAgreeAcrossKeyModelOverviewAndTrend(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	defer st.Close()
	key := newTestKey(t, ctx, st, PluginKeySpec{QuotaMicroUSD: 10_000})
	if _, err := st.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		id, model          string
		input, read, write int64
	}{
		{"claude", "claude-opus", 4, 900, 96},
		{"openai", "gpt", 1000, 800, 0},
	}
	for _, row := range rows {
		_, err := st.db.Exec(`INSERT INTO usage_ledger(id,reservation_id,caller_id,plugin_key_id,model,input_tokens,output_tokens,reasoning_tokens,cached_tokens,cache_read_tokens,cache_creation_tokens,total_tokens,cost_micro_usd,created_at_unix_ms) VALUES(?,?,?,?,?,?,100,20,?,?,?,1100,7,?)`, row.id, "r-"+row.id, key.CallerID, key.ID, row.model, row.input, row.read, row.read, row.write, time.Now().UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
	}
	filter := UsageFilter{PluginKeyID: key.ID, Limit: 1}
	summary, err := st.SummarizeUsageFiltered(ctx, filter)
	if err != nil || summary.InputTokens != 1004 || summary.InputTotalTokens != 2000 || summary.OutputTokens != 200 || summary.TotalTokens != 2200 || summary.CostMicroUSD != 14 {
		t.Fatalf("summary=%+v err=%v", summary, err)
	}
	keys, err := st.SummarizeUsageByKeyFiltered(ctx, filter)
	if err != nil || len(keys) != 1 || keys[0].InputTotalTokens != 2000 || keys[0].TotalTokens != 2200 || keys[0].CacheReadTokens != 1700 || keys[0].CacheCreationTokens != 96 {
		t.Fatalf("keys=%+v err=%v", keys, err)
	}
	models, err := st.SummarizeUsageByModelFiltered(ctx, filter)
	if err != nil || len(models) != 2 {
		t.Fatalf("models=%+v err=%v", models, err)
	}
	for _, row := range models {
		if row.InputTotalTokens != 1000 || row.CacheRelatedTokens != 1000 || row.CacheReadTokens > row.CacheRelatedTokens {
			t.Fatalf("model=%+v", row)
		}
	}
	buckets, err := st.SummarizeUsageHourlyBuckets(ctx, filter, 480)
	if err != nil || len(buckets) != 1 || buckets[0].InputTotalTokens != 2000 || buckets[0].CacheRelatedTokens != 2000 || buckets[0].TotalTokens != 2200 {
		t.Fatalf("buckets=%+v err=%v", buckets, err)
	}
	daily, err := st.SummarizeUsageTrendFiltered(ctx, filter, "day")
	if err != nil || len(daily) != 1 || daily[0].InputTotalTokens != 2000 || daily[0].CacheRelatedTokens != 2000 {
		t.Fatalf("daily=%+v err=%v", daily, err)
	}
}
