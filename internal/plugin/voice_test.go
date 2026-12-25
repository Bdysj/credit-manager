package plugin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/yuluo688/credit-manager/internal/service"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestHandleUsageChargesVoiceToItsOwnKey(t *testing.T) {
	ctx := context.Background()
	svc := newLifecycleTestService(t)
	key, _, err := svc.MintKey(ctx, service.BootstrapCallerID, "voice", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"RequestID":"r1","ExecutorType":"CodexLiveVoice","Model":"gpt-live-1-codex","APIKey":"` + key.Principal + `","Latency":13200000000,"Detail":{}}`,
		`{"RequestID":"r2","ExecutorType":"CodexRealtimeVoice","Model":"gpt-realtime","APIKey":"` + key.Principal + `","Detail":{"InputTokens":118,"OutputTokens":60,"TotalTokens":178,"AudioInputTokens":0,"AudioOutputTokens":42}}`,
	} {
		if _, err := handleUsage([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.Store().GetPluginKey(ctx, key.ID)
	if err != nil || got.SettledSpendMicroUSD != 11_000+3_448 {
		t.Fatalf("spend = %d, %v", got.SettledSpendMicroUSD, err)
	}
}

func TestAuthenticateRefusesVoiceForUnlistedModel(t *testing.T) {
	svc := newLifecycleTestService(t)
	mint := func(models ...string) string {
		_, material, err := svc.MintKeyWithPolicy(context.Background(), service.MintKeyRequest{CallerID: service.BootstrapCallerID, Label: "k", AllowedModels: models})
		if err != nil {
			t.Fatal(err)
		}
		return material.Plaintext
	}
	call := func(token, method, path string, query url.Values) deniedAuthResponse {
		raw, _ := json.Marshal(pluginapi.FrontendAuthRequest{Method: method, Path: path, Query: query, Headers: http.Header{"Authorization": {"Bearer " + token}}})
		out, err := authenticate(raw)
		if err != nil {
			t.Fatal(err)
		}
		var envelope struct {
			Result deniedAuthResponse `json:"result"`
		}
		if err := json.Unmarshal(out, &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Result
	}
	text, voice := mint("gpt-6-luna"), mint("gpt-6-luna", service.LiveVoiceModel)
	if got := call(text, "POST", "/v1/live", nil); got.Authenticated || got.DenyStatusCode != http.StatusForbidden {
		t.Fatalf("unlisted live = %#v", got)
	}
	if got := call(text, "GET", "/v1/realtime", url.Values{"model": {"gpt-realtime"}}); got.Authenticated {
		t.Fatalf("unlisted realtime = %#v", got)
	}
	if got := call(voice, "POST", "/v1/live", nil); !got.Authenticated {
		t.Fatalf("listed live = %#v", got)
	}
	if got := call(text, "POST", "/v1/responses", nil); !got.Authenticated {
		t.Fatalf("text request = %#v", got)
	}
}

func TestWarmupRetriesOnlyModelFailures(t *testing.T) {
	for message, want := range map[string]bool{
		"warmup request returned status 404": true, "warmup request unauthorized": false, "warmup request rate limited": false,
	} {
		if got := warmupModelMayBeAtFault(errString(message)); got != want {
			t.Fatalf("%s: retry = %v", message, got)
		}
	}
}

type errString string

func (e errString) Error() string { return string(e) }
