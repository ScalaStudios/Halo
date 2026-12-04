package auth

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"time"

	"halo/internal/httpx"
	"halo/internal/secret"
	"halo/internal/store"
)

const (
	qrLifetime     = 2 * time.Minute
	qrApproveTime  = 2 * time.Minute
	qrFinishTime   = time.Minute
	qrPollInterval = 2
	qrCreateLimit  = 10
	qrPollLimit    = 60
	qrPhoneLimit   = 20
)

var (
	errQRExpired  = httpx.Fail(http.StatusNotFound, "ERR_QR_EXPIRED", "This QR code expired or was already used. Show a new code on the sign-in page and scan it again.")
	errQROff      = httpx.Fail(http.StatusForbidden, "ERR_QR_OFF", "Sign-in with a QR code is turned off for this organization. Sign in another way.")
	errQRScanned  = httpx.Fail(http.StatusConflict, "ERR_QR_SCANNED", "This QR code was already scanned on another phone or tablet. Show a new code on the sign-in page and scan it again.")
	errQRPending  = httpx.Fail(http.StatusConflict, "ERR_QR_NOT_APPROVED", "This sign-in isn't approved in the Halo app yet. Approve it on your phone or tablet first.")
	errQRWithdraw = httpx.Fail(http.StatusNotFound, "ERR_QR_EXPIRED", "The Halo app that approved this sign-in was signed out. Show a new code on the sign-in page and scan it again.")
)

func (h *handler) qrEnabled(ctx context.Context) error {
	enabled, err := h.st.MethodEnabled(ctx, "qr")
	if err == nil && !enabled {
		return errQROff
	}
	return err
}

func browserHash(r *http.Request) []byte {
	return secret.Hash(httpx.DeviceToken(r))
}

func qrLabel(q store.QRSignIn) string {
	_, os, browser := store.ParseUserAgent(q.UserAgent)
	return "QR sign-in from " + browser + " on " + os + " (" + q.IP + ")"
}

func qrAudit(ctx context.Context, st *store.Store, actor *string, ip, action, summary string, q store.QRSignIn) error {
	return st.RecordAudit(ctx, store.AuditEvent{ActorID: actor, Action: action, Summary: summary, TargetType: "qr_sign_in", TargetID: q.ID, TargetLabel: qrLabel(q), IP: ip})
}

func (h *handler) createQR(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		AuthRequest string `json:"authRequest"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	ip := httpx.ClientIP(r)
	if e := h.auth.Limit(w, r, ip, "qr-create", qrCreateLimit, "network address"); e != nil {
		return e
	}
	if err := h.qrEnabled(ctx); err != nil {
		return err
	}
	if _, err := h.target(ctx, in.AuthRequest); err != nil {
		return err
	}
	code := secret.Token(32)
	var q store.QRSignIn
	err := h.st.Tx(ctx, func(tx *store.Store) error {
		var err error
		if q, err = tx.CreateQRSignIn(ctx, secret.Hash(code), browserHash(r), in.AuthRequest, ip, r.UserAgent(), time.Now().Add(qrLifetime)); err != nil {
			return err
		}
		return qrAudit(ctx, tx, nil, ip, "qr_sign_in.create", "Showed a QR code to sign in with the Halo app", q)
	})
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusCreated, map[string]any{"id": q.ID, "url": h.cfg.Issuer() + "/qr#" + code, "expiresAt": q.ExpiresAt, "interval": qrPollInterval})
}

func (h *handler) pollQR(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if e := h.auth.Limit(w, r, r.PathValue("id"), "qr-poll", qrPollLimit, "QR code"); e != nil {
		return e
	}
	q, err := h.st.BrowserQRSignIn(ctx, r.PathValue("id"), browserHash(r))
	if errors.Is(err, store.ErrNotFound) {
		return errQRExpired
	}
	if err != nil {
		return err
	}
	out := map[string]any{"state": q.State, "expiresAt": q.ExpiresAt}
	if q.UserID != nil && (q.State == "scanned" || q.State == "approved") {
		u, err := h.st.GetUser(ctx, *q.UserID)
		if err != nil {
			return err
		}
		out["user"] = map[string]any{"name": u.Name, "avatarUrl": u.AvatarURL}
	}
	return httpx.JSON(w, http.StatusOK, out)
}

func (h *handler) finishQR(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if e := h.auth.Limit(w, r, r.PathValue("id"), "qr-poll", qrPollLimit, "QR code"); e != nil {
		return e
	}
	q, err := h.st.BrowserQRSignIn(ctx, r.PathValue("id"), browserHash(r))
	switch {
	case errors.Is(err, store.ErrNotFound):
		return errQRExpired
	case err != nil:
		return err
	case q.State == "pending" || q.State == "scanned":
		return errQRPending
	case q.State != "approved" || q.UserID == nil || q.PhoneSessionID == nil:
		return errQRExpired
	}
	if active, err := h.st.SessionActive(ctx, *q.PhoneSessionID); err != nil {
		return err
	} else if !active {
		return errQRWithdraw
	}
	u, err := h.st.GetUser(ctx, *q.UserID)
	if err != nil {
		return err
	}
	a := attempt{method: "qr", user: &u, request: q.AuthRequest}
	if a.app, err = h.target(ctx, q.AuthRequest); err != nil {
		return err
	}
	return h.finish(w, r, a, nil, func(tx *store.Store) error {
		if err := tx.UseQRSignIn(ctx, q.ID, browserHash(r)); errors.Is(err, store.ErrNotFound) {
			return errQRExpired
		} else if err != nil {
			return err
		}
		return nil
	})
}

func (h *handler) scanQR(w http.ResponseWriter, r *http.Request) error {
	u, sessionID, err := httpx.RequireMobile(r)
	if err != nil {
		return err
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	if e := h.auth.Limit(w, r, u.ID, "qr-phone", qrPhoneLimit, "account"); e != nil {
		return e
	}
	if err := h.qrEnabled(ctx); err != nil {
		return err
	}
	if in.Code == "" || len(in.Code) > 64 {
		return httpx.Invalid("Send the code after # in the scanned address, such as https://halo.example.com/qr#…")
	}
	q, first, err := h.st.ScanQRSignIn(ctx, secret.Hash(in.Code), u.ID, sessionID, qrApproveTime)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return errQRExpired
	case errors.Is(err, store.ErrConflict):
		return errQRScanned
	case err != nil:
		return err
	}
	if first {
		if err := qrAudit(ctx, h.st, &u.ID, httpx.ClientIP(r), "qr_sign_in.scan", u.Name+" scanned a QR code to sign in a browser", q); err != nil {
			return err
		}
	}
	return h.qrDetails(w, r, q)
}

func (h *handler) qrDetails(w http.ResponseWriter, r *http.Request, q store.QRSignIn) error {
	ctx := r.Context()
	settings, err := h.st.Settings(ctx)
	if err != nil {
		return err
	}
	_, os, browser := store.ParseUserAgent(q.UserAgent)
	out := map[string]any{
		"id": q.ID, "state": q.State, "server": h.cfg.Issuer(), "organization": cmp.Or(settings.OrganizationName, h.cfg.Organization),
		"browser": browser, "os": os, "ip": q.IP, "requestedAt": q.CreatedAt, "expiresAt": q.ExpiresAt, "application": nil,
	}
	if app, err := h.target(ctx, q.AuthRequest); err != nil {
		return err
	} else if app != nil {
		out["application"] = map[string]any{"name": app.Name, "logoUrl": app.LogoURL}
	}
	return httpx.JSON(w, http.StatusOK, out)
}

func (h *handler) decideQR(approve bool) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		u, sessionID, err := httpx.RequireMobile(r)
		if err != nil {
			return err
		}
		ctx := r.Context()
		if e := h.auth.Limit(w, r, u.ID, "qr-phone", qrPhoneLimit, "account"); e != nil {
			return e
		}
		if approve {
			if err := h.qrEnabled(ctx); err != nil {
				return err
			}
		}
		var q store.QRSignIn
		err = h.st.Tx(ctx, func(tx *store.Store) error {
			var err error
			if q, err = tx.DecideQRSignIn(ctx, r.PathValue("id"), u.ID, sessionID, approve, qrFinishTime); err != nil {
				return err
			}
			if approve {
				return qrAudit(ctx, tx, &u.ID, httpx.ClientIP(r), "qr_sign_in.approve", u.Name+" approved a browser sign-in in the Halo app", q)
			}
			_, os, browser := store.ParseUserAgent(q.UserAgent)
			event := store.SignInEvent{Result: "interrupted", Method: "qr", UserID: &u.ID, Email: u.Email, IP: q.IP, Device: browser + " · " + os, Reason: "Denied in the Halo app."}
			if err := tx.RecordSignIn(ctx, event); err != nil {
				return err
			}
			return qrAudit(ctx, tx, &u.ID, httpx.ClientIP(r), "qr_sign_in.deny", u.Name+" denied a browser sign-in in the Halo app", q)
		})
		if errors.Is(err, store.ErrNotFound) {
			return errQRExpired
		}
		if err != nil {
			return err
		}
		return httpx.JSON(w, http.StatusOK, map[string]string{"id": q.ID, "state": q.State})
	}
}

func (h *handler) expireQR(ctx context.Context) error {
	return h.st.Tx(ctx, func(tx *store.Store) error {
		expired, err := tx.ExpireQRSignIns(ctx)
		if err != nil {
			return err
		}
		for _, q := range expired {
			if err := qrAudit(ctx, tx, nil, q.IP, "qr_sign_in.expire", "A QR code for the Halo app expired before anyone signed in with it", q); err != nil {
				return err
			}
		}
		return nil
	})
}
