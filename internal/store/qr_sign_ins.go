package store

import (
	"context"
	"time"

	"halo/internal/id"
)

type QRSignIn struct {
	ID             string
	AuthRequest    string
	IP             string
	UserAgent      string
	State          string
	UserID         *string
	PhoneSessionID *string
	CreatedAt      time.Time
	ExpiresAt      time.Time
}

const qrColumns = `id, auth_request, ip, user_agent, state, user_id, phone_session_id, created_at, expires_at`

func scanQRSignIn(row rowScanner, extra ...any) (QRSignIn, error) {
	var q QRSignIn
	err := row.Scan(append([]any{&q.ID, &q.AuthRequest, &q.IP, &q.UserAgent, &q.State, &q.UserID, &q.PhoneSessionID, &q.CreatedAt, &q.ExpiresAt}, extra...)...)
	return q, notFound(err)
}

func (s *Store) CreateQRSignIn(ctx context.Context, codeHash, browserHash []byte, authRequest, ip, userAgent string, expires time.Time) (QRSignIn, error) {
	return scanQRSignIn(s.db.QueryRow(ctx, `insert into qr_sign_ins (id, code_hash, browser_hash, auth_request, ip, user_agent, expires_at) values ($1, $2, $3, $4, $5, $6, $7) returning `+qrColumns,
		id.New("qrs"), codeHash, browserHash, authRequest, ip, userAgent, expires))
}

func (s *Store) BrowserQRSignIn(ctx context.Context, id string, browserHash []byte) (QRSignIn, error) {
	return scanQRSignIn(s.db.QueryRow(ctx, `select id, auth_request, ip, user_agent,
		case when state in ('pending', 'scanned', 'approved') and expires_at <= now() then 'expired' else state end,
		user_id, phone_session_id, created_at, expires_at from qr_sign_ins where id = $1 and browser_hash = $2`, id, browserHash))
}

func (s *Store) ScanQRSignIn(ctx context.Context, codeHash []byte, userID, sessionID string, window time.Duration) (QRSignIn, bool, error) {
	var q QRSignIn
	first := false
	err := s.Tx(ctx, func(tx *Store) error {
		var err error
		q, err = scanQRSignIn(tx.db.QueryRow(ctx, `select `+qrColumns+` from qr_sign_ins where code_hash = $1 and expires_at > now() for update`, codeHash))
		switch {
		case err != nil:
			return err
		case q.State == "scanned" && q.UserID != nil && *q.UserID == userID && q.PhoneSessionID != nil && *q.PhoneSessionID == sessionID:
			return nil
		case q.State == "scanned" || q.State == "approved":
			return ErrConflict
		case q.State != "pending":
			return ErrNotFound
		}
		first = true
		q, err = scanQRSignIn(tx.db.QueryRow(ctx, `update qr_sign_ins set state = 'scanned', user_id = $2, phone_session_id = $3, expires_at = now() + make_interval(secs => $4) where id = $1 returning `+qrColumns,
			q.ID, userID, sessionID, window.Seconds()))
		return err
	})
	return q, first, err
}

func (s *Store) DecideQRSignIn(ctx context.Context, id, userID, sessionID string, approve bool, window time.Duration) (QRSignIn, error) {
	state := "denied"
	if approve {
		state = "approved"
	}
	return scanQRSignIn(s.db.QueryRow(ctx, `update qr_sign_ins set state = $4, expires_at = case when $4 = 'approved' then now() + make_interval(secs => $5) else expires_at end
		where id = $1 and user_id = $2 and phone_session_id = $3 and state = 'scanned' and expires_at > now() returning `+qrColumns,
		id, userID, sessionID, state, window.Seconds()))
}

func (s *Store) UseQRSignIn(ctx context.Context, id string, browserHash []byte) error {
	tag, err := s.db.Exec(ctx, `update qr_sign_ins set state = 'used' where id = $1 and browser_hash = $2 and state = 'approved' and expires_at > now()`, id, browserHash)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Store) ExpireQRSignIns(ctx context.Context) ([]QRSignIn, error) {
	rows, err := s.db.Query(ctx, `update qr_sign_ins set state = 'expired' where state in ('pending', 'scanned', 'approved') and expires_at <= now() returning `+qrColumns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	expired := []QRSignIn{}
	for rows.Next() {
		q, err := scanQRSignIn(rows)
		if err != nil {
			return nil, err
		}
		expired = append(expired, q)
	}
	return expired, rows.Err()
}
