package db

import (
	"context"
	"log"
	"time"
)

// ReconcileReservations releases token reservations left behind by a process
// that died mid-request.
//
// Pre-allocation reserves quota on entry and releases it on settlement. If the
// process is killed between those two points, the reservation is never
// released, and because admission tests "committed + reserved + estimate <=
// quota", leaked reservations permanently reduce a key's usable budget until it
// can no longer make any request. From the console this looks like a key with
// almost no usage that is nevertheless always rejected.
//
// Releasing them at startup is safe: by definition no request from the previous
// process is still in flight.
func (s *Store) ReconcileReservations(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE api_key_usage
		SET reserved_tokens = 0, updated_at = ?
		WHERE reserved_tokens <> 0
	`, time.Now())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		log.Printf("[db] released stale token reservations on %d key(s) from a previous run", n)
	}
	return n, nil
}

// ReleaseStaleReservations releases reservations older than maxAge for keys
// that appear idle. It is a safety net for requests that hang far beyond any
// plausible upstream timeout: those would otherwise hold quota indefinitely.
func (s *Store) ReleaseStaleReservations(ctx context.Context, maxAge time.Duration) (int64, error) {
	if maxAge <= 0 {
		return 0, nil
	}
	cutoff := time.Now().Add(-maxAge)
	res, err := s.db.ExecContext(ctx, `
		UPDATE api_key_usage
		SET reserved_tokens = 0, updated_at = ?
		WHERE reserved_tokens <> 0 AND updated_at < ?
	`, time.Now(), cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		log.Printf("[db] released stale token reservations on %d idle key(s)", n)
	}
	return n, nil
}

// StartReservationReaper periodically releases reservations that outlived any
// plausible request. It stops when ctx is done.
func (s *Store) StartReservationReaper(ctx context.Context, maxAge, interval time.Duration) {
	if maxAge <= 0 || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = s.ReleaseStaleReservations(ctx, maxAge)
			}
		}
	}()
}
