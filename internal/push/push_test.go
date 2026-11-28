package push

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"halo/internal/config"
	"halo/internal/httpx"
	"halo/internal/store"
	"halo/internal/testdb"
)

type fixture struct {
	t      *testing.T
	st     *store.Store
	h      http.Handler
	tokens map[string]store.OIDCToken
}

func newFixture(t *testing.T, gateway string) *fixture {
	t.Helper()
	f := &fixture{t: t, st: testdb.New(t), tokens: map[string]store.OIDCToken{}}
	public, _ := url.Parse("http://localhost:3200")
	resolve := func(ctx context.Context, token string) (store.User, store.OIDCToken, error) {
		tok, ok := f.tokens[token]
		if !ok {
			return store.User{}, tok, errors.New("unknown token")
		}
		u, err := f.st.GetUser(ctx, *tok.UserID)
		return u, tok, err
	}
	authn := &httpx.Auth{Store: f.st, Public: public, Dev: true, AccessTokens: resolve}
	mux := http.NewServeMux()
	if err := Register(mux, httpx.Deps{Config: config.Config{PublicURL: public, Dev: true, PushGateway: gateway}, Store: f.st, Auth: authn}); err != nil {
		t.Fatal(err)
	}
	f.h = authn.Resolve(mux)
	return f
}

func (f *fixture) user(email string) (store.User, string) {
	f.t.Helper()
	ctx := context.Background()
	u, err := f.st.CreateUser(ctx, store.NewUser{Email: email, Name: strings.Split(email, "@")[0], Status: "active"})
	if err != nil {
		f.t.Fatal(err)
	}
	browser, cookie, err := f.st.CreateSession(ctx, store.NewSession{UserID: u.ID, Method: "passkey"})
	if err != nil {
		f.t.Fatal(err)
	}
	return u, f.signIn(u, browser.ID, store.MobileClientID, cookie)
}

func (f *fixture) signIn(u store.User, browserID, clientID, label string) string {
	f.t.Helper()
	sessionID, err := f.st.CreateClientSession(context.Background(), browserID, clientID, "", "", time.Now().Add(time.Hour))
	if err != nil {
		f.t.Fatal(err)
	}
	token := clientID + "-" + label + "-" + sessionID
	f.tokens[token] = store.OIDCToken{ClientID: clientID, UserID: &u.ID, SessionID: &sessionID}
	return token
}

func (f *fixture) call(method, path, bearer, cookie, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: httpx.SessionCookie, Value: cookie})
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

func (f *fixture) register(token, handle string) {
	f.t.Helper()
	if rec := f.call("POST", "/api/v1/me/push", token, "", `{"handle":"`+handle+`","secret":"s3cret"}`); rec.Code != http.StatusNoContent {
		f.t.Fatalf("register %s: %d %s", handle, rec.Code, rec.Body)
	}
}

func (f *fixture) targets(userID string) []store.PushTarget {
	f.t.Helper()
	targets, err := f.st.PushTargets(context.Background(), userID)
	if err != nil {
		f.t.Fatal(err)
	}
	return targets
}

func (f *fixture) gone(registrationID string) bool {
	f.t.Helper()
	_, err := f.st.PushSecret(context.Background(), registrationID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		f.t.Fatal(err)
	}
	return errors.Is(err, store.ErrNotFound)
}

func TestRegistrationNeedsAMobileSession(t *testing.T) {
	f := newFixture(t, "https://push.scala.gg")
	ctx := context.Background()
	u, mobile := f.user("ada@example.com")
	browser, cookie, err := f.st.CreateSession(ctx, store.NewSession{UserID: u.ID, Method: "passkey"})
	if err != nil {
		t.Fatal(err)
	}
	cli := f.signIn(u, browser.ID, store.CLIClientID, "cli")
	body := `{"handle":"phd_one","secret":"s3cret"}`

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"cookie session": f.call("POST", "/api/v1/me/push", "", cookie, body),
		"CLI token":      f.call("POST", "/api/v1/me/push", cli, "", body),
		"CLI delete":     f.call("DELETE", "/api/v1/me/push/phd_one", cli, "", ""),
	} {
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "ERR_MOBILE_ONLY") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := f.call("POST", "/api/v1/me/push", "", "", body); rec.Code != http.StatusUnauthorized {
		t.Errorf("signed out: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{`{"handle":"","secret":"x"}`, `{"handle":"phd one","secret":"x"}`, `{"handle":"phd_one"}`, `{"handle":"` + strings.Repeat("a", 65) + `","secret":"x"}`} {
		if rec := f.call("POST", "/api/v1/me/push", mobile, "", bad); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
	if len(f.targets(u.ID)) != 0 {
		t.Fatal("a refused registration was stored")
	}

	f.register(mobile, "phd_one")
	if rec := f.call("POST", "/api/v1/me/push", mobile, "", `{"handle":"phd_one","secret":"rotated"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("register again: %d %s", rec.Code, rec.Body)
	}
	targets := f.targets(u.ID)
	if len(targets) != 1 || targets[0].Handle != "phd_one" {
		t.Fatalf("registering twice keeps one registration: %+v", targets)
	}
	if secret, err := f.st.PushSecret(ctx, targets[0].ID); err != nil || secret != "rotated" {
		t.Fatalf("the latest secret is kept: %q %v", secret, err)
	}
	for range 2 {
		if rec := f.call("DELETE", "/api/v1/me/push/phd_one", mobile, "", ""); rec.Code != http.StatusNoContent {
			t.Fatalf("delete: %d %s", rec.Code, rec.Body)
		}
	}
	if len(f.targets(u.ID)) != 0 {
		t.Fatal("delete left the registration")
	}

	off := newFixture(t, "")
	_, offMobile := off.user("ben@example.com")
	if rec := off.call("POST", "/api/v1/me/push", offMobile, "", body); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "ERR_PUSH_OFF") {
		t.Fatalf("without a gateway: %d %s", rec.Code, rec.Body)
	}
}

func TestEndingSessionsRemovesRegistrations(t *testing.T) {
	f := newFixture(t, "https://push.scala.gg")
	ctx := context.Background()
	u, current := f.user("ada@example.com")
	registered := func() (store.PushTarget, string) {
		t.Helper()
		browser, cookie, err := f.st.CreateSession(ctx, store.NewSession{UserID: u.ID, Method: "passkey"})
		if err != nil {
			t.Fatal(err)
		}
		token := f.signIn(u, browser.ID, store.MobileClientID, cookie)
		handle := "phd_" + strings.ToLower(browser.ID[4:])
		f.register(token, handle)
		for _, target := range f.targets(u.ID) {
			if target.Handle == handle {
				return target, *f.tokens[token].SessionID
			}
		}
		t.Fatal("registration missing")
		return store.PushTarget{}, ""
	}

	revoked, sessionID := registered()
	if err := f.st.RevokeSession(ctx, sessionID, u.ID); err != nil || !f.gone(revoked.ID) {
		t.Fatalf("revoking the session: %v", err)
	}
	signedOut, sessionID := registered()
	if err := f.st.EndClientSession(ctx, sessionID); err != nil || !f.gone(signedOut.ID) {
		t.Fatalf("signing out of the app: %v", err)
	}
	other, _ := registered()
	f.register(current, "phd_current")
	kept := f.targets(u.ID)
	if _, err := f.st.RevokeUserSessions(ctx, u.ID, *f.tokens[current].SessionID); err != nil || !f.gone(other.ID) {
		t.Fatalf("revoking other sessions: %v", err)
	}
	if targets := f.targets(u.ID); len(targets) != 1 || targets[0].Handle != "phd_current" || len(kept) != 2 {
		t.Fatalf("revoking other sessions keeps the current one: %+v", targets)
	}
	if err := f.st.SetUserStatus(ctx, u.ID, "suspended"); err != nil {
		t.Fatal(err)
	}
	if len(f.targets(u.ID)) != 0 {
		t.Fatal("a suspended person still gets notifications")
	}
	if _, err := f.st.RevokeUserSessions(ctx, u.ID, ""); err != nil || !f.gone(f.mustTarget(kept, "phd_current").ID) {
		t.Fatalf("suspending ends every session: %v", err)
	}

	erased, token := f.user("erin@example.com")
	f.register(token, "phd_erin")
	target := f.targets(erased.ID)[0]
	if _, err := f.st.ErasePerson(ctx, erased); err != nil || !f.gone(target.ID) {
		t.Fatalf("deleting the person: %v", err)
	}
}

func (f *fixture) mustTarget(targets []store.PushTarget, handle string) store.PushTarget {
	f.t.Helper()
	for _, target := range targets {
		if target.Handle == handle {
			return target
		}
	}
	f.t.Fatalf("no registration for %s in %+v", handle, targets)
	return store.PushTarget{}
}

func TestGoneHandleDeletesRegistration(t *testing.T) {
	status := http.StatusGone
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}))
	defer gateway.Close()
	f := newFixture(t, gateway.URL)
	ctx := context.Background()
	u, token := f.user("ada@example.com")
	f.register(token, "phd_one")
	target := f.targets(u.ID)[0]
	cfg := config.Config{PublicURL: &url.URL{Scheme: "https", Host: "auth.example.com"}, PushGateway: gateway.URL}

	status = http.StatusServiceUnavailable
	if err := Queue(ctx, f.st, cfg, u.ID, Waiting, Request{ID: "arq_1"}, 1); err != nil {
		t.Fatal(err)
	}
	if err := Deliver(ctx, f.st, gateway.URL, httpx.OutboundClient(true), time.Now()); err != nil {
		t.Fatal(err)
	}
	if f.gone(target.ID) {
		t.Fatal("a failing gateway must not delete the registration")
	}
	status = http.StatusGone
	if err := Deliver(ctx, f.st, gateway.URL, httpx.OutboundClient(true), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !f.gone(target.ID) {
		t.Fatal("410 from the gateway must delete the registration")
	}
}

func TestSendTimeModeWins(t *testing.T) {
	var bodies []map[string]any
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer gateway.Close()
	f := newFixture(t, gateway.URL)
	ctx := context.Background()
	u, token := f.user("ada@example.com")
	f.register(token, "phd_one")
	cfg := config.Config{PublicURL: &url.URL{Scheme: "https", Host: "auth.example.com"}, PushGateway: gateway.URL}
	mode := func(m string) {
		settings, err := f.st.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		settings.PushNotifications = m
		if err := f.st.SaveSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}
	}

	settings, err := f.st.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.OrganizationName = "Scala Studios"
	if err := f.st.SaveSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	if err := Queue(ctx, f.st, cfg, u.ID, Waiting, Request{ID: "arq_1", Requester: "Riley", Package: "Prod"}, 1); err != nil {
		t.Fatal(err)
	}
	mode("minimal")
	if err := Deliver(ctx, f.st, gateway.URL, httpx.OutboundClient(true), time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 || bodies[0]["detail"] != "minimal" || bodies[0]["organization"] != "Scala Studios" {
		t.Fatalf("minimal at send time: %v", bodies)
	}
	if req, _ := bodies[0]["request"].(map[string]any); req["requester"] != nil || req["package"] != nil || req["id"] != "arq_1" {
		t.Fatalf("names must not leave in minimal mode: %v", req)
	}

	mode("full")
	if err := Queue(ctx, f.st, cfg, u.ID, Waiting, Request{ID: "arq_2", Requester: "Riley", Package: "Prod"}, 2); err != nil {
		t.Fatal(err)
	}
	mode("off")
	if err := Deliver(ctx, f.st, gateway.URL, httpx.OutboundClient(true), time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 {
		t.Fatalf("nothing may be sent once push is off: %v", bodies)
	}
}
