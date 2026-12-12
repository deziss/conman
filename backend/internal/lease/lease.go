// Package lease is a named, expiring lock with fencing tokens, stored in the
// controller_leases table. It is the primitive for "exactly one backend
// instance runs this controller" (Phase 6 replica reconciliation).
//
// Every state change is a single conditional UPDATE (or INSERT), so the
// guarantee holds on SQLite and PostgreSQL alike without advisory locks. A
// holder must present its fencing token to Renew or Release; a takeover
// increments the token, so a paused former holder can detect it lost the lease.
//
// Times are compared in UTC. Callers pass the clock through Now so tests can
// drive expiry without sleeping.
package lease

import (
	"errors"
	"time"

	"conman-backend/internal/models"

	"gorm.io/gorm"
)

// ErrNotHeld is returned by Renew and Release when the caller no longer holds
// the lease under the presented fencing token.
var ErrNotHeld = errors.New("lease: not held by this holder at this fencing token")

// Lease is a Manager handle over one controller_leases table.
type Lease struct {
	db  *gorm.DB
	Now func() time.Time
}

// New returns a Lease store. The table must already be migrated.
func New(db *gorm.DB) *Lease {
	return &Lease{db: db, Now: time.Now}
}

// Acquire tries to take the named lease for holder for ttl.
//
//   - If the lease is free or expired, it is taken and the fencing token is
//     incremented. ok is true and token is the new value.
//   - If holder already holds it and it has not expired, this is a renewal:
//     the expiry moves forward, the token is unchanged, ok is true.
//   - Otherwise ok is false and token is the current holder's token.
func (l *Lease) Acquire(name, holder string, ttl time.Duration) (token int64, ok bool, err error) {
	now := l.Now().UTC()
	expires := now.Add(ttl)

	// 1. Free or expired: take it over and bump the fencing token.
	res := l.db.Model(&models.ControllerLease{}).
		Where("name = ? AND expires_at < ?", name, now).
		Updates(map[string]interface{}{
			"holder":        holder,
			"fencing_token": gorm.Expr("fencing_token + 1"),
			"expires_at":    expires,
		})
	if res.Error != nil {
		return 0, false, res.Error
	}
	if res.RowsAffected == 1 {
		return l.claimed(name, holder)
	}

	// 2. Already ours and still live: renew without changing the token.
	res = l.db.Model(&models.ControllerLease{}).
		Where("name = ? AND holder = ? AND expires_at >= ?", name, holder, now).
		Update("expires_at", expires)
	if res.Error != nil {
		return 0, false, res.Error
	}
	if res.RowsAffected == 1 {
		return l.claimed(name, holder)
	}

	// 3. No row yet: create it. A concurrent creator loses on the primary key.
	row := models.ControllerLease{Name: name, Holder: holder, FencingToken: 1, ExpiresAt: expires}
	if err := l.db.Create(&row).Error; err == nil {
		return 1, true, nil
	}

	// Someone else created it between steps 1 and 3, or it is live and held
	// by another holder. Report the current holder without claiming.
	cur, err := l.current(name)
	if err != nil {
		return 0, false, err
	}
	return cur.FencingToken, false, nil
}

// claimed reads the token after a successful claim or renewal. The token is
// read by a second statement, so another instance may have taken the lease
// over in between (it expired, it was taken). The holder is checked, so a
// caller never walks away with ok=true and someone else's token.
func (l *Lease) claimed(name, holder string) (int64, bool, error) {
	cur, err := l.current(name)
	if err != nil {
		return 0, false, err
	}
	return cur.FencingToken, cur.Holder == holder, nil
}

// Renew extends a lease the caller holds at token. It fails with ErrNotHeld
// once the lease expired or was taken over.
func (l *Lease) Renew(name, holder string, token int64, ttl time.Duration) error {
	now := l.Now().UTC()
	res := l.db.Model(&models.ControllerLease{}).
		Where("name = ? AND holder = ? AND fencing_token = ? AND expires_at >= ?", name, holder, token, now).
		Update("expires_at", now.Add(ttl))
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrNotHeld
	}
	return nil
}

// Release gives the lease up immediately so another holder can take it
// without waiting for expiry. Releasing a lease that is not held at token is
// ErrNotHeld and changes nothing.
func (l *Lease) Release(name, holder string, token int64) error {
	now := l.Now().UTC()
	res := l.db.Model(&models.ControllerLease{}).
		Where("name = ? AND holder = ? AND fencing_token = ?", name, holder, token).
		Update("expires_at", now.Add(-time.Second))
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrNotHeld
	}
	return nil
}

// Holder reports the current holder and fencing token. ok is false when the
// lease has never been taken. An expired lease still reports its last holder;
// callers check ExpiresAt-based liveness themselves via Live.
func (l *Lease) Holder(name string) (holder string, token int64, live bool, err error) {
	cur, err := l.current(name)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	return cur.Holder, cur.FencingToken, cur.ExpiresAt.After(l.Now().UTC()), nil
}

func (l *Lease) current(name string) (models.ControllerLease, error) {
	var cur models.ControllerLease
	err := l.db.Where("name = ?", name).First(&cur).Error
	return cur, err
}
