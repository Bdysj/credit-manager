package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	"github.com/yuluo688/credit-manager/internal/config"
	"github.com/yuluo688/credit-manager/internal/money"
	"github.com/yuluo688/credit-manager/internal/service"
	"github.com/yuluo688/credit-manager/internal/store"
	"net/http"
	"strings"
	"testing"
)

func TestKiroCreditsExecute(t *testing.T) {
	const metric = `{"name":"kiro4cpa:credits","unit":"credits","value":0.04256543548922055}`
	for _, tc := range []struct {
		name, provider, model, metric string
		disabled, late, stream        bool
		want                          money.MicroUSD
	}{
		{"early", "kiro4cpa", store.KiroCreditModel, metric, false, false, false, 4257},
		{"late", "kiro4cpa", store.KiroCreditModel, metric, false, true, false, 4257},
		{"stream", "kiro4cpa", store.KiroCreditModel, metric, false, false, true, 4257},
		{"disabled", "kiro4cpa", store.KiroCreditModel, metric, true, false, false, 30},
		{"other provider", "anthropic", store.KiroCreditModel, metric, false, false, false, 30},
		{"other model", "kiro4cpa", "claude-haiku", metric, false, false, false, 30},
		{"missing", "kiro4cpa", store.KiroCreditModel, "", false, false, false, 30},
		{"duplicate", "kiro4cpa", store.KiroCreditModel, metric + "," + metric, false, false, false, 30},
		{"zero", "kiro4cpa", store.KiroCreditModel, strings.Replace(metric, "0.04256543548922055", "0", 1), false, false, false, 0},
		{"overflow", "kiro4cpa", store.KiroCreditModel, strings.Replace(metric, "0.04256543548922055", "1e40", 1), false, false, false, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			cfg := config.Default()
			cfg.DataDir = t.TempDir()
			cfg.Pricing.KiroCredits = config.KiroCreditsConfig{Enabled: !tc.disabled, MicroUSDPerCredit: 100000}
			svc, err := service.Open(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			service.Replace(svc)
			defer service.Shutdown()
			if err := svc.Store().PutPricingRule(ctx, store.PricingRule{ID: "all", MatchKind: store.MatchGlob, Pattern: "*", Priority: 1, Enabled: true, Price: money.PricePerMTok{Input: 1000000, Output: 1000000}}); err != nil {
				t.Fatal(err)
			}
			key, material, err := svc.MintKey(ctx, service.BootstrapCallerID, "billing", 1000000, nil)
			if err != nil {
				t.Fatal(err)
			}
			old := HostCall
			defer func() { HostCall = old }()
			id := ""
			send := func(id, metric string) {
				t.Helper()
				raw := fmt.Sprintf(`{"auth_id":"test-auth","provider":%q,"model":%q,"credit_manager_reservation_id":%q,"detail":{"input_tokens":20,"output_tokens":10,"cache_read_tokens":7,"measurements":[%s]}}`, tc.provider, tc.model, id, metric)
				if _, err := handleUsage([]byte(raw)); err != nil {
					t.Fatal(err)
				}
			}
			response := `{"usage":{"prompt_tokens":20,"completion_tokens":10},"measurements":[{"name":"kiro4cpa:credits","unit":"credits","value":999}]}`
			reads := 0
			HostCall = func(method string, raw []byte) ([]byte, int, error) {
				var result any = map[string]any{}
				switch method {
				case pluginabi.MethodHostModelExecute, pluginabi.MethodHostModelExecuteStream:
					var nested hostModelExecutionRequest
					if err := json.Unmarshal(raw, &nested); err != nil {
						t.Fatal(err)
					}
					id = nested.Headers.Get(reservationHeader)
					if len(id) != 32 || id == strings.Repeat("a", 32) {
						t.Fatalf("bad nested ID %q", id)
					}
					if !tc.late {
						send(id, tc.metric)
					}
					if tc.stream {
						result = pluginapi.HostModelStreamResponse{StreamID: "stream", StatusCode: 200}
					} else {
						result = pluginapi.HostModelExecutionResponse{StatusCode: 200, Body: []byte(response)}
					}
				case pluginabi.MethodHostModelStreamRead:
					reads++
					if reads == 1 {
						result = pluginapi.HostModelStreamReadResponse{Payload: []byte("data: " + response + "\n\n")}
					} else {
						result = pluginapi.HostModelStreamReadResponse{Done: true}
					}
				case pluginabi.MethodHostModelStreamClose, pluginabi.MethodHostStreamEmit, pluginabi.MethodHostAuthList:
				default:
					return nil, 0, fmt.Errorf("unexpected method %s", method)
				}
				b, e := okEnvelope(result)
				return b, 0, e
			}
			req := rpcExecutorRequest{ExecutorRequest: pluginapi.ExecutorRequest{Model: tc.model, SourceFormat: "openai", Format: "openai", Stream: tc.stream, Headers: http.Header{"Authorization": {"Bearer " + material.Plaintext}, reservationHeader: {strings.Repeat("a", 32)}}, Payload: []byte(`{"messages":[{"role":"user","content":"ping"}],"detail":{"measurements":[{"name":"kiro4cpa:credits","unit":"credits","value":0}]}}`)}}
			if tc.stream {
				if err := runStream(ctx, svc, req, "out", ""); err != nil {
					t.Fatal(err)
				}
			} else {
				raw, _ := json.Marshal(req)
				if _, err := execute(raw); err != nil {
					t.Fatal(err)
				}
			}
			if tc.late {
				send(id, tc.metric)
			}
			if tc.want != 30 {
				send(id, metric)
				send(id, "")
			}
			rows, err := svc.Store().ListUsage(ctx, store.UsageFilter{PluginKeyID: key.ID})
			if err != nil || len(rows) != 1 {
				t.Fatal(rows, err)
			}
			entry := rows[0]
			if entry.CostMicroUSD != tc.want || entry.Usage.Input != 20 || entry.Usage.Output != 10 || entry.Usage.CacheRead != 7 || (entry.Source == store.KiroCreditSource) != (tc.want != 30) {
				t.Fatalf("want %d got %+v", tc.want, entry)
			}
			k, err := svc.Store().GetPluginKey(ctx, key.ID)
			if err != nil || k.SettledSpendMicroUSD != tc.want || k.HeldAmountMicroUSD != 0 {
				t.Fatal(k.SettledSpendMicroUSD, k.HeldAmountMicroUSD, err)
			}
			events, err := svc.Store().ListAuditEvents(ctx, key.CallerID, 100)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, event := range events {
				if event.EventType == "kiro_credits_settled" {
					count++
					if !strings.Contains(event.DetailsJSON, `"micro_usd_per_credit":100000`) || !strings.Contains(event.DetailsJSON, `"previous_micro_usd":30`) {
						t.Fatal(event.DetailsJSON)
					}
				}
			}
			if count > 1 || (count == 1) != (tc.want != 30) {
				t.Fatal(count)
			}
		})
	}
}

func TestMeterCallbackRejectsUntrustedFields(t *testing.T) {
	const id = "1234567890abcdef1234567890abcdef"
	const pattern = `{"credit_manager_reservation_id":"%s","failed":%t,"detail":{"measurements":[{"name":"kiro4cpa:credits","unit":"credits","value":%s}]}}`
	for _, raw := range []string{
		fmt.Sprintf(pattern, id, true, "1"),
		fmt.Sprintf(pattern, strings.ToUpper(id), false, "1"),
		fmt.Sprintf(pattern, "", false, "1"),
		fmt.Sprintf(pattern, id, false, "null"),
		fmt.Sprintf(pattern, id, false, "-2"),
		fmt.Sprintf(pattern, id, false, `"0.002"`),
		strings.Replace(fmt.Sprintf(pattern, id, false, "1"), `"unit":"credits"`, `"unit":"tokens"`, 1),
		strings.Replace(fmt.Sprintf(pattern, id, false, "1"), `"detail"`, `"metadata"`, 1),
	} {
		if _, credits, _ := hostReservationAndCredits([]byte(raw)); credits != "" {
			t.Fatalf("charged untrusted measurement: %s", raw)
		}
	}
}
