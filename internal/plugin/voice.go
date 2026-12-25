package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yuluo688/credit-manager/internal/service"
	"github.com/yuluo688/credit-manager/internal/store"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// Executor names set by the CLIProxyAPI voice usage patch, see
// host-patches/README.md. An unpatched host never reports voice usage.
const (
	realtimeVoiceExecutor = "CodexRealtimeVoice"
	liveVoiceExecutor     = "CodexLiveVoice"
	liveBackendExecutor   = "CodexLiveBackend"
)

// deniedAuthResponse carries the denial fields that hosts newer than the
// vendored SDK understand. Older hosts ignore them and answer 401.
type deniedAuthResponse struct {
	Authenticated  bool
	DenyStatusCode int
	DenyMessage    string
}

func isVoiceUsage(record pluginapi.UsageRecord) bool {
	switch record.ExecutorType {
	case realtimeVoiceExecutor, liveVoiceExecutor, liveBackendExecutor:
		return true
	}
	return false
}

// recordVoiceUsage charges a voice record directly. Voice sessions never pass
// through the plugin executor, so there is no reservation to match.
func recordVoiceUsage(svc *service.Service, raw []byte, record pluginapi.UsageRecord) {
	var root map[string]json.RawMessage
	if json.Unmarshal(raw, &root) != nil {
		return
	}
	detail := firstJSONObject(root, "Detail", "detail")
	auth := authIdentityFromUsage(record)
	if !auth.Empty() {
		auth = enrichAuthIdentity(auth)
	}
	voice := service.VoiceUsage{
		RequestID:   firstJSONString(root, "RequestID", "request_id"),
		Principal:   record.APIKey,
		Model:       record.Model,
		Executor:    record.ExecutorType,
		Usage:       usageFromHostRecord(record),
		TokenPriced: record.ExecutorType == realtimeVoiceExecutor,
		Auth:        auth,
		Audio: service.VoiceAudioTokens{
			Input:       firstJSONInt64(detail, "AudioInputTokens", "audio_input_tokens"),
			CachedInput: firstJSONInt64(detail, "CachedAudioTokens", "cached_audio_tokens"),
			Output:      firstJSONInt64(detail, "AudioOutputTokens", "audio_output_tokens"),
			Image:       firstJSONInt64(detail, "ImageInputTokens", "image_input_tokens"),
			CachedImage: firstJSONInt64(detail, "CachedImageTokens", "cached_image_tokens"),
		},
	}
	if record.ExecutorType == liveVoiceExecutor {
		voice.Duration = time.Duration(firstJSONInt64(root, "Latency", "latency"))
	}
	if err := svc.RecordVoiceUsage(context.Background(), voice); err != nil {
		log.Printf("credit-manager: record voice usage model=%s: %v", voice.Model, err)
	}
}

// voiceSessionModel reports the model of a request that starts a voice session.
// The body is not available during authentication, so a WebRTC call is checked
// against the default Live model.
func voiceSessionModel(method, rawPath string, query url.Values) (string, bool) {
	path, rawQuery, _ := strings.Cut(strings.TrimSpace(rawPath), "?")
	if len(query) == 0 {
		query, _ = url.ParseQuery(rawQuery)
	}
	switch path = strings.TrimRight(path, "/"); {
	case strings.EqualFold(method, http.MethodGet) && path == "/v1/realtime":
		if query.Get("call_id") != "" {
			return "", false
		}
		if model := strings.TrimSpace(query.Get("model")); model != "" {
			return model, true
		}
		return service.RealtimeVoiceModel, true
	case strings.EqualFold(method, http.MethodPost):
		switch path {
		case "/v1/live", "/v1/realtime", "/v1/realtime/calls":
			return service.LiveVoiceModel, true
		case "/v1/realtime/client_secrets", "/v1/realtime/sessions":
			return service.RealtimeVoiceModel, true
		}
	}
	return "", false
}

func voiceDenial(err error) deniedAuthResponse {
	denied := deniedAuthResponse{DenyStatusCode: http.StatusServiceUnavailable, DenyMessage: "voice session check failed"}
	switch {
	case errors.Is(err, store.ErrModelNotAllowed), errors.Is(err, store.ErrModelDisabled):
		denied.DenyStatusCode, denied.DenyMessage = http.StatusForbidden, err.Error()
	case errors.Is(err, store.ErrInsufficientQuota), errors.Is(err, store.ErrDailyQuotaExceeded),
		errors.Is(err, store.ErrWeeklyQuotaExceeded), errors.Is(err, store.ErrMonthlyQuotaExceeded),
		errors.Is(err, store.ErrDailyTokenLimitExceeded), errors.Is(err, store.ErrWeeklyTokenLimitExceeded),
		errors.Is(err, store.ErrMonthlyTokenLimitExceeded), errors.Is(err, store.ErrTotalTokenLimitExceeded),
		errors.Is(err, store.ErrConcurrentLimit):
		denied.DenyStatusCode, denied.DenyMessage = http.StatusTooManyRequests, err.Error()
	default:
		log.Printf("credit-manager: voice admission: %v", err)
	}
	return denied
}
