package push

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"halo/internal/config"
	"halo/internal/httpx"
	"halo/internal/store"
	"halo/internal/webhooks"
)

const (
	Waiting  = "approval.waiting"
	Resolved = "approval.resolved"
	timeout  = 5 * time.Second
)

type Request struct {
	ID           string `json:"id"`
	Requester    string `json:"requester,omitempty"`
	Package      string `json:"package,omitempty"`
	DurationDays *int   `json:"durationDays,omitempty"`
}

type event struct {
	Handle       string  `json:"handle"`
	Type         string  `json:"type"`
	Server       string  `json:"server"`
	Detail       string  `json:"detail"`
	Organization string  `json:"organization,omitempty"`
	Request      Request `json:"request"`
	Pending      int     `json:"pending"`
}

type handler struct {
	st  *store.Store
	cfg config.Config
}

func Register(mux *http.ServeMux, d httpx.Deps) error {
	h := &handler{st: d.Store, cfg: d.Config}
	if d.Jobs != nil && d.Config.PushGateway != "" {
		client := httpx.OutboundClient(d.Config.Dev)
		d.Jobs.Every("deliver push notifications", 5*time.Second, func(ctx context.Context) error {
			return Deliver(ctx, d.Store, d.Config.PushGateway, client, time.Now())
		})
	}
	mux.Handle("POST /api/v1/me/push", httpx.Handle(h.register))
	mux.Handle("DELETE /api/v1/me/push/{handle}", httpx.Handle(h.unregister))
	return nil
}

func mobileSession(r *http.Request) (store.User, string, error) {
	u, _, err := httpx.RequireUser(r)
	if err != nil {
		return u, "", err
	}
	t, ok := httpx.BearerToken(r)
	if !ok || t.ClientID != store.MobileClientID {
		return u, "", httpx.Fail(http.StatusForbidden, "ERR_MOBILE_ONLY", "Push notifications are only for the Halo app. Sign in to the Halo app on your phone and turn notifications on there.")
	}
	if t.SessionID == nil {
		return u, "", httpx.Fail(http.StatusForbidden, "ERR_MOBILE_ONLY", "This Halo app sign-in has no session to attach notifications to. Sign out of the Halo app and sign in again.")
	}
	return u, *t.SessionID, nil
}

func (h *handler) register(w http.ResponseWriter, r *http.Request) error {
	u, sessionID, err := mobileSession(r)
	if err != nil {
		return err
	}
	if h.cfg.PushGateway == "" {
		return httpx.Fail(http.StatusConflict, "ERR_PUSH_OFF", "This Halo server has no push gateway, so it can't send notifications. Ask your administrator to set HALO_PUSH_GATEWAY.")
	}
	var in struct {
		Handle string `json:"handle"`
		Secret string `json:"secret"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if !token(in.Handle, 64) || !token(in.Secret, 128) {
		return httpx.Invalid("Send the handle (up to 64 characters) and secret (up to 128 characters) that the push gateway returned when the device registered.")
	}
	if err := h.st.SavePushRegistration(r.Context(), u.ID, sessionID, in.Handle, in.Secret); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *handler) unregister(w http.ResponseWriter, r *http.Request) error {
	_, sessionID, err := mobileSession(r)
	if err != nil {
		return err
	}
	if err := h.st.DeletePushRegistration(r.Context(), sessionID, r.PathValue("handle")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func token(s string, limit int) bool {
	return s != "" && len(s) <= limit && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

func clean(s string, limit int) string {
	r := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
	return string(r[:min(len(r), limit)])
}

func Queue(ctx context.Context, st *store.Store, cfg config.Config, userID, kind string, req Request, pending int) error {
	if cfg.PushGateway == "" {
		return nil
	}
	settings, err := st.CurrentSettings(ctx)
	if err != nil || settings.PushNotifications == "off" {
		return err
	}
	targets, err := st.PushTargets(ctx, userID)
	if err != nil || len(targets) == 0 {
		return err
	}
	req.Requester, req.Package = clean(req.Requester, 80), clean(req.Package, 120)
	if kind == Resolved {
		req = Request{ID: req.ID}
	}
	if settings.PushNotifications == "minimal" {
		req.Requester, req.Package = "", ""
	}
	for _, t := range targets {
		body, err := json.Marshal(event{Handle: t.Handle, Type: kind, Server: cfg.Issuer(), Detail: settings.PushNotifications, Organization: clean(cmp.Or(settings.OrganizationName, cfg.Organization), 80), Request: req, Pending: pending})
		if err != nil {
			return err
		}
		if err := st.QueuePush(ctx, t.ID, req.ID, kind, body); err != nil {
			return err
		}
	}
	return nil
}

func Deliver(ctx context.Context, st *store.Store, gateway string, client *http.Client, now time.Time) error {
	due, err := st.ClaimPushDeliveries(ctx, now, time.Minute, 100)
	if err != nil || len(due) == 0 {
		return err
	}
	groups := map[string][]store.WebhookDelivery{}
	for _, d := range due {
		groups[d.PushID] = append(groups[d.PushID], d)
	}
	slots, errs := make(chan struct{}, 8), make(chan error, len(groups))
	var wg sync.WaitGroup
	for _, group := range groups {
		slices.SortFunc(group, func(a, b store.WebhookDelivery) int { return a.CreatedAt.Compare(b.CreatedAt) })
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			for _, d := range group {
				delivered, err := attempt(ctx, st, gateway, client, d, now)
				if err != nil {
					errs <- err
				}
				if err != nil || !delivered {
					return
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	return <-errs
}

func attempt(ctx context.Context, st *store.Store, gateway string, client *http.Client, d store.WebhookDelivery, now time.Time) (bool, error) {
	settings, err := st.CurrentSettings(ctx)
	if err != nil {
		return false, err
	}
	mode := settings.PushNotifications
	if mode == "off" {
		return false, st.RecordWebhookAttempt(ctx, d.ID, "failed", nil, "push notifications are off", now, now)
	}
	if mode == "minimal" {
		var e event
		if err := json.Unmarshal([]byte(d.Body), &e); err != nil {
			return false, err
		}
		e.Detail, e.Request.Requester, e.Request.Package = "minimal", "", ""
		body, err := json.Marshal(e)
		if err != nil {
			return false, err
		}
		d.Body = string(body)
	}
	secret, err := st.PushSecret(ctx, d.PushID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	sendCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(sendCtx, http.MethodPost, gateway+"/v1/events", strings.NewReader(d.Body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("User-Agent", "Halo-Push")
	code, message := webhooks.Post(client, req)
	switch {
	case code == http.StatusGone:
		return false, st.ForgetPushRegistration(ctx, d.PushID)
	case code >= 400 && code < 500 && code != http.StatusTooManyRequests:
		return false, st.RecordWebhookAttempt(ctx, d.ID, "failed", &code, message, now, now)
	}
	return code >= 200 && code <= 299, webhooks.Record(ctx, st, d, code, message, now)
}
