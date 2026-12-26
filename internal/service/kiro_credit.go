package service

import (
	"context"
	"encoding/json"
	"math/big"
	"strconv"
	"time"

	"github.com/yuluo688/credit-manager/internal/money"
	"github.com/yuluo688/credit-manager/internal/store"
)

// The SDK sends a finite decimal number. Limit its exponent before expanding it
// into a rational, then ceil once, never rounding via a floating point product.
func kiroCharge(value json.Number, rate int64) *store.KiroCharge {
	raw := value.String()
	if rate <= 0 || len(raw) == 0 || len(raw) > 64 || raw[0] < '0' || raw[0] > '9' || !json.Valid([]byte(raw)) {
		return nil
	}
	if _, err := strconv.ParseFloat(raw, 64); err != nil {
		return nil
	}
	rat, ok := new(big.Rat).SetString(raw)
	if !ok || rat.Sign() < 0 {
		return nil
	}
	rat.Mul(rat, new(big.Rat).SetInt64(rate))
	q, rem := new(big.Int).QuoRem(rat.Num(), rat.Denom(), new(big.Int))
	if rem.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	if !q.IsInt64() {
		return nil
	}
	return &store.KiroCharge{Credits: value, Rate: rate, Cost: money.MicroUSD(q.Int64())}
}

// Only an exact live reservation may receive an upstream charge. authMu covers
// the gap between publishing a ledger ID and committing the corresponding row.
func (s *Service) ObserveKiroUsage(ctx context.Context, id string, auth store.AuthIdentity, usage money.TokenUsage, executor string, credits json.Number) error {
	if id == "" || auth.Provider != "kiro4cpa" || !s.cfg.Pricing.KiroCredits.Enabled {
		return nil
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	s.pruneAuthPendingLocked(time.Now())
	p := s.authPending[id]
	if p == nil || p.kiroRate <= 0 || p.kiroCharge != nil || (p.auth.Provider != "" && p.auth.Provider != auth.Provider) || (p.auth.AuthID != "" && auth.AuthID != "" && p.auth.AuthID != auth.AuthID) || (p.auth.AuthIndex != "" && auth.AuthIndex != "" && p.auth.AuthIndex != auth.AuthIndex) {
		return nil
	}
	if p.auth.AuthID == "" || auth.AuthID != "" {
		p.auth = auth
	}
	p.auth.Provider = auth.Provider
	p.hasAuth = true
	p.upstreamResponseModel = store.KiroCreditModel
	p.upstreamModelFromHostUsage = true
	if executor != "" {
		p.executorType = executor
	}
	if usage.HasTokens() {
		p.usage = usage
		p.hasUsage = true
	}
	charge := kiroCharge(credits, p.kiroRate)
	if p.ledgerID == "" {
		p.kiroCharge = charge
		return nil
	}
	entry, err := s.store.GetUsage(ctx, p.ledgerID)
	if err != nil {
		return err
	}
	if entry.ReservationID != id || entry.Model != store.KiroCreditModel || entry.Source == store.KiroCreditSource || (entry.Auth.Provider != "" && entry.Auth.Provider != "kiro4cpa") || entry.Metrics.Result == nil || *entry.Metrics.Result != "success" {
		return nil
	}
	if !p.auth.Empty() {
		if err := s.store.UpdateUsageAuth(ctx, entry.ID, p.auth); err != nil {
			return err
		}
	} else if entry.Auth.Provider != "kiro4cpa" {
		return nil
	}
	if p.executorType != "" {
		if err := s.store.UpdateUsageExecutor(ctx, entry.ID, p.executorType); err != nil {
			return err
		}
	}
	if charge == nil {
		if usage.HasTokens() {
			return s.ApplyHostUsageRecord(ctx, entry.ID, usage, "")
		}
		return nil
	}
	if !usage.HasTokens() {
		usage = entry.Usage
	}
	if err := s.store.ApplyKiroCreditCost(ctx, entry.ID, usage, *charge); err != nil {
		return err
	}
	delete(s.authPending, id)
	return nil
}

func (s *Service) hasKiroCharge(id string) bool {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	p := s.authPending[id]
	return p != nil && p.expectsKiroCharge() && p.kiroCharge != nil
}

func (p *pendingAuthCapture) expectsKiroCharge() bool {
	return p.kiroRate > 0 && p.auth.Provider == "kiro4cpa"
}

func (p *pendingAuthCapture) attachKiroCharge(settlement *store.Settlement) {
	if !p.expectsKiroCharge() || settlement.Metrics.Result == nil || *settlement.Metrics.Result != "success" {
		return
	}
	if p.kiroCharge != nil {
		if p.hasUsage {
			settlement.Usage = p.usage
		}
		settlement.KiroCharge = p.kiroCharge
	} else {
		settlement.SettlementSummary += "; kiro_credits_unavailable"
	}
}
