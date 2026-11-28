package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"halo/internal/id"
)

type PushTarget struct {
	ID     string
	Handle string
}

func (s *Store) SavePushRegistration(ctx context.Context, userID, sessionID, handle, secret string) error {
	_, err := s.db.Exec(ctx, `insert into push_registrations (id, user_id, session_id, handle, secret_sealed) values ($1, $2, $3, $4, $5)
		on conflict (session_id, handle) do update set secret_sealed = excluded.secret_sealed`, id.New("psh"), userID, sessionID, handle, s.Sealer.Seal([]byte(secret)))
	return err
}

func (s *Store) DeletePushRegistration(ctx context.Context, sessionID, handle string) error {
	_, err := s.db.Exec(ctx, `delete from push_registrations where session_id = $1 and handle = $2`, sessionID, handle)
	return err
}

func (s *Store) ForgetPushRegistration(ctx context.Context, registrationID string) error {
	_, err := s.db.Exec(ctx, `delete from push_registrations where id = $1`, registrationID)
	return err
}

func (s *Store) PushTargets(ctx context.Context, userID string) ([]PushTarget, error) {
	rows, err := s.db.Query(ctx, `select distinct on (p.handle) p.id, p.handle from push_registrations p join sessions s on s.id = p.session_id join users u on u.id = p.user_id
		where p.user_id = $1 and s.revoked_at is null and s.expires_at > now() and u.status = 'active' order by p.handle, p.created_at desc`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PushTarget])
}

func (s *Store) PushSecret(ctx context.Context, registrationID string) (string, error) {
	var sealed []byte
	if err := s.db.QueryRow(ctx, `select secret_sealed from push_registrations where id = $1`, registrationID).Scan(&sealed); err != nil {
		return "", notFound(err)
	}
	plain, err := s.Sealer.Open(sealed)
	return string(plain), err
}

func (s *Store) QueuePush(ctx context.Context, registrationID, requestID, eventType string, body []byte) error {
	return s.Tx(ctx, func(tx *Store) error {
		if _, err := tx.db.Exec(ctx, `delete from webhook_deliveries where push_registration_id = $1 and event_id = $2 and status = 'pending'`, registrationID, requestID); err != nil {
			return err
		}
		_, err := tx.db.Exec(ctx, `insert into webhook_deliveries (id, push_registration_id, event_id, event_type, body) values ($1, $2, $3, $4, $5)`,
			id.New("whd"), registrationID, requestID, eventType, string(body))
		return err
	})
}

func (s *Store) ClaimPushDeliveries(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]WebhookDelivery, error) {
	return s.claimDeliveries(ctx, `push_registration_id in (select p.id from push_registrations p join sessions s on s.id = p.session_id join users u on u.id = p.user_id
		where s.revoked_at is null and s.expires_at > $1::timestamptz and u.status = 'active') and created_at > $1::timestamptz - interval '10 minutes'`, now, lease, limit)
}
