package main

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// This value is owned by one windowBatch call. The recovery journal keeps
// the lease proof and ID continuously, never the reusable secret.
type subBatch struct {
	secret string
	parked *recoveryPlan
	prior  *batchInventory
}

// Only the exact, already verified prefix may be excluded from a target's
// invoice. The digest is over the full map, including request IDs and costs.
// A saved read-only recheck needs this commitment, not other accounts' rows.
type batchInventory struct {
	Count  int
	Digest string
}

func inventoryOf(rows map[string]probeReceipt) batchInventory {
	return batchInventory{Count: len(rows), Digest: identity("sub-batch-v1", rows)}
}

const batchPaused = "已停用批次 Key 并恢复调度"

func (r modelReport) subRestored() bool {
	return r.Recovery == "已撤权并恢复" || r.Recovery == batchPaused
}

var errBatchKey = errors.New("批次 Key 状态、余额或有效期无法确认，停止后续账号，不另建密钥")

func (p *recoveryPlan) batchKeyState(v leasedKey, state string) bool {
	k := p.Key
	return k != nil && k.Created && k.owns(v) && v.Group == p.Conn.Group && v.Status == state &&
		v.Quota == k.Quota && v.Used != nil && *v.Used >= 0 && *v.Used < k.Quota && v.Expires.Unix() == k.Expires &&
		time.Until(v.Expires) > 15*time.Second
}

func (p *recoveryPlan) readBatchKey(ctx context.Context, state string) error {
	k := p.Key
	if k == nil || !k.Created || k.ID <= 0 || p.Conn.cpa() {
		return errBatchKey
	}
	var current leasedKey
	if e := p.Conn.request(ctx, "GET", fmt.Sprintf("/api/v1/keys/%d", k.ID), nil, &current); e != nil {
		return e
	}
	if !p.batchKeyState(current, state) {
		return errBatchKey
	}
	return nil
}

// Change status alone. Never extend the deadline, reset quota_used, change
// group, or create a replacement on an ambiguous or unsupported update.
func (p *recoveryPlan) setBatchKey(ctx context.Context, active bool) error {
	from, to := "active", "inactive"
	if active {
		from, to = to, from
	}
	if e := p.readBatchKey(ctx, from); e != nil {
		return e
	}
	var updated leasedKey
	if e := p.Conn.request(ctx, "PUT", fmt.Sprintf("/api/v1/keys/%d", p.Key.ID), Fields{"status": to}, &updated); e != nil {
		return fmt.Errorf("%w · %w", errBatchKey, e)
	}
	if !p.batchKeyState(updated, to) {
		return errBatchKey
	}
	return p.readBatchKey(ctx, to)
}

// A stop between targets (including throttle waits, rechecks and failed
// preflights) still owns a disabled lease. Delete it before releasing the
// maintenance lock. The normal recovery path also handles a process crash.
func (b *subBatch) close(s windowStore) error {
	if b.parked == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	return s.restore(ctx, b.parked)
}

func (b *subBatch) resume(ctx context.Context, p *recoveryPlan) error {
	if b.prior == nil || p.Key == nil || p.Key.Proof != identity("window-key", b.secret) {
		return errBatchKey
	}
	// No additional rows (including late charges) may have appeared while
	// the lease was disabled. Check again after the next target finishes.
	q := auditBinding{KeyID: p.Key.ID, Group: p.Conn.Group, Account: p.Before[p.Target].ID, Until: p.Key.Expires, Prior: b.prior}
	if _, e := q.list(ctx, p.Conn, "", &auditVerification{}, func() bool { return ctx.Err() == nil }); e != nil {
		return e
	}
	if err := p.exclusive(ctx, true); err != nil {
		return err
	}
	return p.setBatchKey(ctx, true)
}

// Chanshui waits between submissions even when the previous job finished
// quickly. The wait may consume the remaining lease but cannot extend it.
func (b *subBatch) throttle(ctx context.Context, store windowStore, base string, progress func(string)) error {
	if b.parked != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadlineCause(ctx, time.Unix(b.parked.Key.Expires, 0).Add(-15*time.Second), errKeyTime)
		defer cancel()
	}
	err := store.throttle(ctx, base, false, progress)
	if ctx.Err() != nil {
		return stopped(ctx)
	}
	return err
}
