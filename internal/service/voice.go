package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yuluo688/credit-manager/internal/money"
	"github.com/yuluo688/credit-manager/internal/store"
)

const (
	// LiveVoiceModel is the model of a WebRTC call started without a model.
	LiveVoiceModel = "gpt-live-1-codex"
	// RealtimeVoiceModel is the model of a Realtime socket opened without one.
	RealtimeVoiceModel = "gpt-realtime"

	voiceUsageSource = "voice_usage"
	// liveMicroUSDPerMinute is OpenAI's GPT-Live audio rate, billed per second.
	liveMicroUSDPerMinute = 50_000
)

// VoiceUsage is one metered slice of a voice session: either tokens from a
// Realtime response or backend model, or audio time from a Live call.
type VoiceUsage struct {
	RequestID   string
	Principal   string
	Model       string
	Executor    string
	Duration    time.Duration
	Usage       money.TokenUsage
	Audio       VoiceAudioTokens
	TokenPriced bool
	Auth        store.AuthIdentity
}

// VoiceAudioTokens is the audio and image share of the token totals in Usage.
type VoiceAudioTokens struct {
	Input, CachedInput, Output int64
	Image, CachedImage         int64
}

type voiceRates struct {
	text, audio money.PricePerMTok
	image       money.PricePerMTok
}

// realtimeRates returns OpenAI's list price, which charges audio and text
// tokens differently. Pricing rules hold one input and one output rate only.
func realtimeRates(model string) voiceRates {
	name := strings.ToLower(strings.TrimSpace(model))
	if strings.Contains(name, "mini") {
		return voiceRates{
			text:  money.PricePerMTok{Input: 600_000, Output: 2_400_000, CacheRead: 60_000},
			audio: money.PricePerMTok{Input: 10_000_000, Output: 20_000_000, CacheRead: 300_000},
			image: money.PricePerMTok{Input: 800_000, CacheRead: 80_000},
		}
	}
	rates := voiceRates{
		text:  money.PricePerMTok{Input: 4_000_000, Output: 16_000_000, CacheRead: 400_000},
		audio: money.PricePerMTok{Input: 32_000_000, Output: 64_000_000, CacheRead: 400_000},
		image: money.PricePerMTok{Input: 5_000_000, CacheRead: 500_000},
	}
	if strings.HasPrefix(name, "gpt-realtime-2") {
		rates.text.Output = 24_000_000
	}
	return rates
}

func realtimeCost(model string, usage money.TokenUsage, audio VoiceAudioTokens) (money.MicroUSD, error) {
	rates := realtimeRates(model)
	cached := max(usage.CacheRead, usage.Cached)
	var total money.MicroUSD
	for _, part := range []struct {
		price                 money.PricePerMTok
		input, cached, output int64
	}{
		{rates.audio, audio.Input, audio.CachedInput, audio.Output},
		{rates.image, audio.Image, audio.CachedImage, 0},
		{rates.text, usage.Input - audio.Input - audio.Image, cached - audio.CachedInput - audio.CachedImage, usage.Output - audio.Output},
	} {
		part.price.AccountingMode = money.AccountingInputIncludesCache
		cost, err := money.Cost(money.TokenUsage{
			Input: max(part.input, 0), CacheRead: max(part.cached, 0), Output: max(part.output, 0),
		}, part.price)
		if err != nil {
			return 0, err
		}
		total += cost
	}
	return total, nil
}

func liveCost(duration time.Duration) money.MicroUSD {
	millis := max(duration.Milliseconds(), 0)
	return money.MicroUSD((millis*liveMicroUSDPerMinute + 59_999) / 60_000)
}

// voiceCost prices one slice. A pricing rule that names the model exactly
// replaces the built-in Realtime rates. Pattern rules do not: the default
// catch-all rule is free and would hide every voice charge.
func (s *Service) voiceCost(ctx context.Context, voice VoiceUsage) (money.MicroUSD, *string, error) {
	if voice.Duration > 0 {
		return liveCost(voice.Duration), nil, nil
	}
	rule, err := s.store.ResolvePricingRule(ctx, voice.Model)
	if err == nil && (!voice.TokenPriced || rule.MatchKind == store.MatchExact) {
		cost, err := money.CostFor(voice.Usage, money.SelectPrice(rule.Price, rule.Tiers, voice.Usage, ""), voice.Model, "codex")
		return cost, &rule.ID, err
	}
	if err != nil && !errors.Is(err, store.ErrPricingRuleNotFound) {
		return 0, nil, err
	}
	if voice.TokenPriced {
		cost, err := realtimeCost(voice.Model, voice.Usage, voice.Audio)
		return cost, nil, err
	}
	return 0, nil, nil
}

// RecordVoiceUsage charges finished voice usage to the key that owns the
// session. It is safe to repeat: the host request ID identifies the slice.
func (s *Service) RecordVoiceUsage(ctx context.Context, voice VoiceUsage) error {
	if voice.Duration <= 0 && !voice.Usage.HasTokens() {
		return nil
	}
	if strings.TrimSpace(voice.RequestID) == "" {
		return fmt.Errorf("%w: voice usage needs a request id", store.ErrInvalidArgument)
	}
	ctx, cancel := accountingContext(ctx)
	defer cancel()
	key, err := s.store.GetPluginKeyByPrincipal(ctx, voice.Principal)
	if err != nil {
		return fmt.Errorf("find voice usage key: %w", err)
	}
	cost, ruleID, err := s.voiceCost(ctx, voice)
	if err != nil {
		return err
	}
	reservation, err := s.store.OpenPostpaidReservation(ctx, store.ReserveRequest{
		CallerID: key.CallerID, PluginKeyID: key.ID, IdempotencyKey: "voice:" + voice.RequestID,
		Model: voice.Model, RequestTokenEstimate: money.ReportedTotal(voice.Usage), RequestSummary: "voice",
	})
	if err != nil {
		return err
	}
	result := "success"
	metrics := store.UsageMetrics{Result: &result}
	summary := fmt.Sprintf("voice audio_in=%d audio_out=%d", voice.Audio.Input, voice.Audio.Output)
	if voice.Duration > 0 {
		metrics.GenerationDuration = &voice.Duration
		summary = fmt.Sprintf("voice seconds=%.1f", voice.Duration.Seconds())
	}
	_, err = s.store.Settle(ctx, store.Settlement{
		ReservationID: reservation.ID, ExecutorType: voice.Executor, Model: voice.Model, PricingRuleID: ruleID,
		Usage: voice.Usage, CostMicroUSD: cost, EstimatedCostMicroUSD: cost, Source: voiceUsageSource,
		Auth: voice.Auth, Metrics: metrics, SettlementSummary: summary,
	})
	return err
}

// AdmitVoice applies the key's model list, spend limits and concurrency before
// a voice session starts. The session itself is charged as usage arrives.
func (s *Service) AdmitVoice(ctx context.Context, principal, model string) error {
	disabled, err := s.ModelDisabled(ctx, model)
	if err != nil {
		return err
	}
	if disabled {
		return fmt.Errorf("%w: %s", store.ErrModelDisabled, model)
	}
	key, err := s.store.GetPluginKeyByPrincipal(ctx, principal)
	if err != nil {
		return err
	}
	probe, err := s.Reserve(ctx, key, ReservePlan{Model: model, TokenEstimate: 1}, "voice-admit:"+store.NewID())
	if err != nil {
		return err
	}
	s.ReleaseIfHeld(ctx, probe.ID, "voice_admission_check")
	return nil
}
