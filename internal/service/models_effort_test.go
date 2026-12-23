package service

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestAnnotateModelEfforts(t *testing.T) {
	levels := func(model string) []string {
		return map[string][]string{
			"claude-opus-5-6":   {"low", "medium", "high", "xhigh", "max"},
			"claude-sonnet-4-6": {"low", "medium", "high", "max"},
			"gpt-6.1-sol":       {"none", "low", "high"},
			"only-none":         {"none"},
		}[model]
	}
	full := `{"supported":true,"low":{"supported":true},"medium":{"supported":true},"high":{"supported":true},"xhigh":{"supported":true},"max":{"supported":true}}`
	noXhigh := `{"supported":true,"low":{"supported":true},"medium":{"supported":true},"high":{"supported":true},"xhigh":{"supported":false},"max":{"supported":true}}`
	lowHigh := `{"supported":true,"low":{"supported":true},"medium":{"supported":false},"high":{"supported":true},"xhigh":{"supported":false},"max":{"supported":false}}`
	for _, test := range []struct{ name, body, want string }{
		{"openai",
			`{"object":"list","data":[{"id":"claude-sonnet-4-6","created":1797811200},{"id":"gpt-image-2"}]}`,
			`{"object":"list","data":[{"id":"claude-sonnet-4-6","created":1797811200,"supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"max"}]},{"id":"gpt-image-2"}]}`},
		{"anthropic with renamed model",
			`{"data":[{"id":"claude-opus-5-6"},{"id":"claude-sonnet-4-6"},{"id":"claude-fable-5-dd-los-1.6-tpg"},{"id":"only-none"}],"first_id":"claude-opus-5-6","last_id":"only-none","has_more":false}`,
			`{"data":[{"id":"claude-opus-5-6","capabilities":{"effort":` + full + `}},{"id":"claude-sonnet-4-6","capabilities":{"effort":` + noXhigh + `}},{"id":"claude-fable-5-dd-los-1.6-tpg","capabilities":{"effort":` + lowHigh + `}},{"id":"only-none"}],"first_id":"claude-opus-5-6","last_id":"only-none","has_more":false}`},
		{"keeps other capabilities",
			`{"data":[{"id":"claude-opus-5-6","capabilities":{"batch":{"supported":true}}}],"first_id":"a","last_id":"a"}`,
			`{"data":[{"id":"claude-opus-5-6","capabilities":{"batch":{"supported":true},"effort":` + full + `}}],"first_id":"a","last_id":"a"}`},
		{"keeps existing levels", `{"object":"list","data":[{"id":"claude-opus-5-6","supported_reasoning_levels":[]}]}`, ""},
		{"codex", `{"models":[{"slug":"claude-opus-5-6"}]}`, ""},
		{"gemini", `{"models":[{"name":"models/claude-opus-5-6"}]}`, ""},
		{"not a list", `{"id":"x","choices":[]}`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, changed, err := AnnotateModelEfforts([]byte(test.body), levels)
			if err != nil {
				t.Fatal(err)
			}
			if test.want == "" {
				if changed || string(got) != test.body {
					t.Fatalf("changed=%t body=%s", changed, got)
				}
				return
			}
			var gotValue, wantValue any
			if json.Unmarshal(got, &gotValue) != nil || json.Unmarshal([]byte(test.want), &wantValue) != nil {
				t.Fatalf("invalid JSON: %s", got)
			}
			if !changed || !reflect.DeepEqual(gotValue, wantValue) {
				t.Fatalf("changed=%t\n got %s\nwant %s", changed, got, test.want)
			}
		})
	}
}
