package plugin

import (
	"testing"
	"time"
)

func TestUsageMetricsThinkingIntensityFields(t *testing.T) {
	cases := map[string]string{
		`{"thinking":{"type":"adaptive"},"output_config":{"effort":"medium"}}`: "medium",
		`{"reasoning":{"effort":"high"}}`:                                      "high",
		`{"reasoning_effort":"low"}`:                                           "low",
		`{"thinking":{"type":"enabled","budget_tokens":8192}}`:                 "",
	}
	for body, want := range cases {
		got := usageMetricsFromRequest([]byte(body), time.Time{}, time.Time{}, "success").ThinkingIntensity
		if (got == nil && want != "") || (got != nil && *got != want) {
			t.Errorf("%s: got %v, want %q", body, got, want)
		}
	}
}
