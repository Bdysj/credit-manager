package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/yuluo688/credit-manager/internal/money"
)

const KiroCreditSource = "kiro_credits"
const KiroCreditModel = "claude-opus-5.5"

type KiroCharge struct {
	Previous money.MicroUSD `json:"previous_micro_usd"`
	Credits  json.Number    `json:"credits"`
	Rate     int64          `json:"micro_usd_per_credit"`
	Cost     money.MicroUSD `json:"cost_micro_usd"`
}

func (c KiroCharge) audit(ctx context.Context, tx *sql.Tx, caller, key, reservation string, now int64) error {
	details, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE reservations SET settlement_summary=COALESCE(settlement_summary,'') || '; kiro4cpa:credits=' || ? || '; micro_usd_per_credit=' || ? WHERE id=? AND status='settled'`, c.Credits.String(), c.Rate, reservation); err != nil {
		return err
	}
	return insertAudit(ctx, tx, caller, key, reservation, "kiro_credits_settled", c.Cost, string(details), now)
}
