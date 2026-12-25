package store

import (
	"context"
	"fmt"
	"strings"
)

// OpenPostpaidReservation records work that upstream has already performed, so
// that Settle can charge it. It skips every admission check: refusing here would
// only lose real usage. The next request is still refused when over a limit.
func (s *Store) OpenPostpaidReservation(ctx context.Context, request ReserveRequest) (Reservation, error) {
	if strings.TrimSpace(request.CallerID) == "" || strings.TrimSpace(request.PluginKeyID) == "" ||
		strings.TrimSpace(request.IdempotencyKey) == "" || strings.TrimSpace(request.Model) == "" {
		return Reservation{}, fmt.Errorf("%w: caller, plugin key, idempotency key, and model are required", ErrInvalidArgument)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Reservation{}, err
	}
	defer tx.Rollback()
	now := nowUnixMilli()
	// execution_finished keeps the row out of the key's active request count.
	if _, err := tx.ExecContext(ctx, `INSERT INTO reservations(
		id, caller_id, plugin_key_id, idempotency_key, model, request_token_estimate, held_micro_usd, status,
		request_summary, created_at_unix_ms, updated_at_unix_ms, execution_finished_at_unix_ms
	) VALUES (?, ?, ?, ?, ?, ?, 0, 'held', ?, ?, ?, ?)
	ON CONFLICT(caller_id, idempotency_key) DO NOTHING`,
		newID(), request.CallerID, request.PluginKeyID, request.IdempotencyKey, request.Model,
		max(request.RequestTokenEstimate, 1), request.RequestSummary, now, now, now); err != nil {
		return Reservation{}, fmt.Errorf("create postpaid reservation: %w", err)
	}
	reservation, err := getReservationByIdempotency(ctx, tx, request.CallerID, request.IdempotencyKey)
	if err != nil {
		return Reservation{}, err
	}
	return reservation, tx.Commit()
}
