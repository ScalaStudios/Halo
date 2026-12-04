package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"halo/internal/secret"
	"halo/internal/store"
	"halo/internal/testdb"
)

func TestQRSignInExpiry(t *testing.T) {
	st := testdb.New(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, store.NewUser{Email: "ada@example.com", Name: "Ada", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	phone, _, err := st.CreateSession(ctx, store.NewSession{UserID: u.ID, Method: "passkey"})
	if err != nil {
		t.Fatal(err)
	}
	browser := secret.Hash("browser")
	q, err := st.CreateQRSignIn(ctx, secret.Hash("code"), browser, "", "203.0.113.7", "Firefox", time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Exec(ctx, `update qr_sign_ins set expires_at = now() - interval '1 second' where id = $1`, q.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := st.BrowserQRSignIn(ctx, q.ID, browser); err != nil || got.State != "expired" {
		t.Fatalf("browser view: %+v %v", got, err)
	}
	if _, _, err := st.ScanQRSignIn(ctx, secret.Hash("code"), u.ID, phone.ID, time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("scan after expiry: %v", err)
	}
	expired, err := st.ExpireQRSignIns(ctx)
	if err != nil || len(expired) != 1 || expired[0].ID != q.ID {
		t.Fatalf("expire: %+v %v", expired, err)
	}
	if again, err := st.ExpireQRSignIns(ctx); err != nil || len(again) != 0 {
		t.Fatalf("expired twice: %+v %v", again, err)
	}
	if err := st.UseQRSignIn(ctx, q.ID, browser); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("use after expiry: %v", err)
	}
}
