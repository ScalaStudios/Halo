package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"halo/internal/access"
	"halo/internal/auth"
	"halo/internal/config"
	"halo/internal/httpx"
	"halo/internal/store"
	"halo/internal/testdb"
)

type requirePasskey struct{}

func (requirePasskey) Evaluate(context.Context, access.Input) (access.Decision, error) {
	return access.Decision{Effect: access.RequirePhishingResistant, Reason: "Admins need a passkey."}, nil
}

type qrEnv struct {
	*env
	tokens map[string]store.OIDCToken
}

type qrCode struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
	Interval  int       `json:"interval"`
}

type qrState struct {
	ID           string `json:"id"`
	State        string `json:"state"`
	Server       string `json:"server"`
	Organization string `json:"organization"`
	Browser      string `json:"browser"`
	OS           string `json:"os"`
	IP           string `json:"ip"`
	User         *struct {
		Name string `json:"name"`
	} `json:"user"`
	Redirect string `json:"redirect"`
	apiError
}

func newQREnv(t *testing.T, policy access.Engine) *qrEnv {
	st := testdb.New(t)
	q := &qrEnv{tokens: map[string]store.OIDCToken{}}
	public, _ := url.Parse("http://localhost:3200")
	resolve := func(ctx context.Context, token string) (store.User, store.OIDCToken, error) {
		tok, ok := q.tokens[token]
		if !ok {
			return store.User{}, tok, errors.New("unknown token")
		}
		u, err := st.GetUser(ctx, *tok.UserID)
		return u, tok, err
	}
	authn := &httpx.Auth{Store: st, Public: public, Dev: true, AccessTokens: resolve}
	mux := http.NewServeMux()
	deps := httpx.Deps{Config: config.Config{PublicURL: public, Dev: true, Organization: "Fernway Systems"}, Store: st, Auth: authn, Policy: policy}
	if err := auth.Register(mux, deps); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(authn.Resolve(mux))
	t.Cleanup(srv.Close)
	q.env = &env{t: t, st: st, srv: srv}
	return q
}

func (q *qrEnv) phone(email, clientID string) (store.User, string) {
	q.t.Helper()
	ctx := context.Background()
	u, err := q.st.CreateUser(ctx, store.NewUser{Email: email, Name: strings.Split(email, "@")[0], Status: "active"})
	if err != nil {
		q.t.Fatal(err)
	}
	browser, _, err := q.st.CreateSession(ctx, store.NewSession{UserID: u.ID, Method: "passkey"})
	if err != nil {
		q.t.Fatal(err)
	}
	sessionID, err := q.st.CreateClientSession(ctx, browser.ID, clientID, "", "", time.Now().Add(time.Hour))
	if err != nil {
		q.t.Fatal(err)
	}
	token := clientID + "-" + sessionID
	q.tokens[token] = store.OIDCToken{ClientID: clientID, UserID: &u.ID, SessionID: &sessionID}
	return u, token
}

func (q *qrEnv) call(token, method, path string, body any) (int, qrState) {
	q.t.Helper()
	payload, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, q.srv.URL+path, bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "Halo/1.0 CFNetwork/3826 Darwin/25.0.0")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		q.t.Fatal(err)
	}
	defer res.Body.Close()
	var out qrState
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (q *qrEnv) show(c *http.Client) (qrCode, string) {
	q.t.Helper()
	var code qrCode
	if status := q.do(c, "POST", "/api/v1/auth/qr", map[string]any{}, &code); status != http.StatusCreated {
		q.t.Fatalf("create: %d", status)
	}
	secret, ok := strings.CutPrefix(code.URL, "http://localhost:3200/qr#")
	if !ok || len(secret) < 40 || code.Interval != 2 || time.Until(code.ExpiresAt) > 2*time.Minute {
		q.t.Fatalf("unexpected code: %+v", code)
	}
	return code, secret
}

func (q *qrEnv) poll(c *http.Client, id string) (int, qrState) {
	q.t.Helper()
	var out qrState
	status := q.do(c, "GET", "/api/v1/auth/qr/"+id, nil, &out)
	return status, out
}

func TestQRSignIn(t *testing.T) {
	q := newQREnv(t, nil)
	ctx := context.Background()
	ada, phone := q.phone("ada@example.com", store.MobileClientID)
	_, other := q.phone("grace@example.com", store.MobileClientID)
	browser, elsewhere := client(), client()

	code, secret := q.show(browser)
	if _, s := q.poll(browser, code.ID); s.State != "pending" || s.User != nil {
		t.Fatalf("new code: %+v", s)
	}
	q.expect(browser, "POST", "/api/v1/auth/qr/"+code.ID+"/finish", nil, http.StatusConflict, "ERR_QR_NOT_APPROVED")

	status, scanned := q.call(phone, "POST", "/api/v1/me/qr/scan", map[string]string{"code": secret})
	if status != http.StatusOK || scanned.ID != code.ID || scanned.State != "scanned" || scanned.Organization != "Fernway Systems" || scanned.Server != "http://localhost:3200" || scanned.Browser == "" || scanned.OS != "Linux" || scanned.IP == "" {
		t.Fatalf("scan: %d %+v", status, scanned)
	}
	if status, again := q.call(phone, "POST", "/api/v1/me/qr/scan", map[string]string{"code": secret}); status != http.StatusOK || again.ID != code.ID {
		t.Fatalf("scanning twice on the same phone: %d %+v", status, again)
	}
	if status, s := q.call(other, "POST", "/api/v1/me/qr/scan", map[string]string{"code": secret}); status != http.StatusConflict || s.Error.Code != "ERR_QR_SCANNED" {
		t.Fatalf("second phone: %d %+v", status, s)
	}
	if status, s := q.call(other, "POST", "/api/v1/me/qr/"+code.ID+"/approve", nil); status != http.StatusNotFound || s.Error.Code != "ERR_QR_EXPIRED" {
		t.Fatalf("approval from a phone that did not scan: %d %+v", status, s)
	}
	if _, s := q.poll(browser, code.ID); s.State != "scanned" || s.User == nil || s.User.Name != "ada" {
		t.Fatalf("after scan: %+v", s)
	}

	if status, s := q.call(phone, "POST", "/api/v1/me/qr/"+code.ID+"/approve", nil); status != http.StatusOK || s.State != "approved" {
		t.Fatalf("approve: %d %+v", status, s)
	}
	q.expect(elsewhere, "GET", "/api/v1/auth/qr/"+code.ID, nil, http.StatusNotFound, "ERR_QR_EXPIRED")
	q.expect(elsewhere, "POST", "/api/v1/auth/qr/"+code.ID+"/finish", nil, http.StatusNotFound, "ERR_QR_EXPIRED")

	var done qrState
	if status := q.do(browser, "POST", "/api/v1/auth/qr/"+code.ID+"/finish", nil, &done); status != http.StatusOK || done.Redirect != "/account" {
		t.Fatalf("finish: %d %+v", status, done)
	}
	q.expect(browser, "POST", "/api/v1/auth/qr/"+code.ID+"/finish", nil, http.StatusNotFound, "ERR_QR_EXPIRED")
	if _, s := q.poll(browser, code.ID); s.State != "used" {
		t.Fatalf("after finish: %+v", s)
	}

	sessions, err := q.st.ListSessions(ctx, ada.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(sessions, func(s store.Session) bool {
		return s.Method == "qr" && slices.Equal(s.AMR(), []string{"mca"}) && s.StrongSignInAt().IsZero()
	}) {
		t.Fatalf("no QR session: %+v", sessions)
	}
	audit, err := q.st.ListAudit(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	actions := []string{}
	for _, a := range audit {
		actions = append(actions, a.Action)
	}
	for _, want := range []string{"qr_sign_in.create", "qr_sign_in.scan", "qr_sign_in.approve"} {
		if n := len(slices.DeleteFunc(slices.Clone(actions), func(a string) bool { return a != want })); n != 1 {
			t.Errorf("%s recorded %d times: %v", want, n, actions)
		}
	}
	events, err := q.st.ListSignIns(ctx, store.SignInFilter{UserID: ada.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Method != "qr" || events[0].Result != "success" {
		t.Fatalf("sign-in log: %+v", events)
	}
}

func TestQRSignInDenied(t *testing.T) {
	q := newQREnv(t, nil)
	ada, phone := q.phone("ada@example.com", store.MobileClientID)
	browser := client()
	code, secret := q.show(browser)
	q.call(phone, "POST", "/api/v1/me/qr/scan", map[string]string{"code": secret})
	if status, s := q.call(phone, "POST", "/api/v1/me/qr/"+code.ID+"/deny", nil); status != http.StatusOK || s.State != "denied" {
		t.Fatalf("deny: %d %+v", status, s)
	}
	if _, s := q.poll(browser, code.ID); s.State != "denied" || s.User != nil {
		t.Fatalf("after deny: %+v", s)
	}
	q.expect(browser, "POST", "/api/v1/auth/qr/"+code.ID+"/finish", nil, http.StatusNotFound, "ERR_QR_EXPIRED")
	if status, s := q.call(phone, "POST", "/api/v1/me/qr/"+code.ID+"/approve", nil); status != http.StatusNotFound || s.Error.Code != "ERR_QR_EXPIRED" {
		t.Fatalf("approve after deny: %d %+v", status, s)
	}
	if status, s := q.call(phone, "POST", "/api/v1/me/qr/scan", map[string]string{"code": secret}); status != http.StatusNotFound || s.Error.Code != "ERR_QR_EXPIRED" {
		t.Fatalf("scan after deny: %d %+v", status, s)
	}
	events, err := q.st.ListSignIns(context.Background(), store.SignInFilter{UserID: ada.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Result != "interrupted" || events[0].Method != "qr" {
		t.Fatalf("sign-in log: %+v", events)
	}
}

func TestQRSignInRefusals(t *testing.T) {
	q := newQREnv(t, nil)
	ctx := context.Background()
	u, phone := q.phone("ada@example.com", store.MobileClientID)
	_, cli := q.phone("grace@example.com", store.CLIClientID)
	browser := client()
	_, secret := q.show(browser)

	_, cookie, err := q.st.CreateSession(ctx, store.NewSession{UserID: u.ID, Method: "passkey"})
	if err != nil {
		t.Fatal(err)
	}
	signedIn := client()
	signedIn.Jar.SetCookies(mustURL(q.srv.URL), []*http.Cookie{{Name: httpx.SessionCookie, Value: cookie}})
	q.expect(signedIn, "POST", "/api/v1/me/qr/scan", map[string]string{"code": secret}, http.StatusForbidden, "ERR_MOBILE_ONLY")
	if status, s := q.call(cli, "POST", "/api/v1/me/qr/scan", map[string]string{"code": secret}); status != http.StatusForbidden || s.Error.Code != "ERR_MOBILE_ONLY" {
		t.Fatalf("CLI token: %d %+v", status, s)
	}
	for _, bad := range []string{"", "nope", strings.Repeat("a", 65)} {
		if status, s := q.call(phone, "POST", "/api/v1/me/qr/scan", map[string]string{"code": bad}); status == http.StatusOK {
			t.Fatalf("code %q: %d %+v", bad, status, s)
		}
	}

	if err := q.st.SetMethodEnabled(ctx, "qr", false); err != nil {
		t.Fatal(err)
	}
	q.expect(browser, "POST", "/api/v1/auth/qr", map[string]any{}, http.StatusForbidden, "ERR_QR_OFF")
	if status, s := q.call(phone, "POST", "/api/v1/me/qr/scan", map[string]string{"code": secret}); status != http.StatusForbidden || s.Error.Code != "ERR_QR_OFF" {
		t.Fatalf("scan while off: %d %+v", status, s)
	}
}

func TestQRSignInWithdrawnWhenThePhoneSignsOut(t *testing.T) {
	q := newQREnv(t, nil)
	_, phone := q.phone("ada@example.com", store.MobileClientID)
	browser := client()
	code, secret := q.show(browser)
	q.call(phone, "POST", "/api/v1/me/qr/scan", map[string]string{"code": secret})
	q.call(phone, "POST", "/api/v1/me/qr/"+code.ID+"/approve", nil)
	if err := q.st.RevokeSession(context.Background(), *q.tokens[phone].SessionID, ""); err != nil {
		t.Fatal(err)
	}
	q.expect(browser, "POST", "/api/v1/auth/qr/"+code.ID+"/finish", nil, http.StatusNotFound, "ERR_QR_EXPIRED")
}

func TestQRSignInIsNotPhishingResistant(t *testing.T) {
	q := newQREnv(t, requirePasskey{})
	_, phone := q.phone("ada@example.com", store.MobileClientID)
	browser := client()
	code, secret := q.show(browser)
	q.call(phone, "POST", "/api/v1/me/qr/scan", map[string]string{"code": secret})
	q.call(phone, "POST", "/api/v1/me/qr/"+code.ID+"/approve", nil)
	q.expect(browser, "POST", "/api/v1/auth/qr/"+code.ID+"/finish", nil, http.StatusForbidden, "ERR_STRONGER_AUTH_REQUIRED")
}

func TestQRCreationIsRateLimited(t *testing.T) {
	q := newQREnv(t, nil)
	browser := client()
	for range 10 {
		q.show(browser)
	}
	q.expect(browser, "POST", "/api/v1/auth/qr", map[string]any{}, http.StatusTooManyRequests, "ERR_RATE_LIMITED")
}

func mustURL(raw string) *url.URL {
	u, _ := url.Parse(raw)
	return u
}
