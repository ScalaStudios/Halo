package governance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"halo/internal/config"
	"halo/internal/httpx"
	"halo/internal/jobs"
	"halo/internal/push"
	"halo/internal/store"
	"halo/internal/testdb"
)

type pushed struct {
	Handle  string `json:"handle"`
	Type    string `json:"type"`
	Server  string `json:"server"`
	Detail  string `json:"detail"`
	Request struct {
		ID           string `json:"id"`
		Requester    string `json:"requester"`
		Package      string `json:"package"`
		DurationDays *int   `json:"durationDays"`
	} `json:"request"`
	Pending int    `json:"pending"`
	Secret  string `json:"-"`
}

type gateway struct {
	mu     sync.Mutex
	srv    *httptest.Server
	events []pushed
	status int
}

type pushEnv struct {
	*env
	gw  *gateway
	cfg config.Config
}

func setupPush(t *testing.T) *pushEnv {
	t.Helper()
	gw := &gateway{}
	gw.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e pushed
		if r.URL.Path != "/v1/events" || json.NewDecoder(r.Body).Decode(&e) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		e.Secret = r.Header.Get("Authorization")
		gw.mu.Lock()
		defer gw.mu.Unlock()
		if gw.status != 0 {
			w.WriteHeader(gw.status)
			return
		}
		gw.events = append(gw.events, e)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(gw.srv.Close)
	st := testdb.New(t)
	public, _ := url.Parse("http://localhost:3200")
	cfg := config.Config{PublicURL: public, Dev: true, PushGateway: gw.srv.URL}
	authn := &httpx.Auth{Store: st, Public: public, Dev: true}
	box := &outbox{}
	mux := http.NewServeMux()
	if err := Register(mux, httpx.Deps{Config: cfg, Store: st, Auth: authn, Mailer: box, Jobs: &jobs.Scheduler{}}); err != nil {
		t.Fatal(err)
	}
	return &pushEnv{env: &env{t: t, st: st, h: authn.Resolve(authn.SameOrigin(mux)), box: box}, gw: gw, cfg: cfg}
}

func (e *pushEnv) phone(u store.User, handle string) {
	e.t.Helper()
	ctx := context.Background()
	browser, _, err := e.st.CreateSession(ctx, store.NewSession{UserID: u.ID, Method: "passkey"})
	if err != nil {
		e.t.Fatal(err)
	}
	mobile, err := e.st.CreateClientSession(ctx, browser.ID, store.MobileClientID, "", "", time.Now().Add(time.Hour))
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SavePushRegistration(ctx, u.ID, mobile, handle, "secret-"+handle); err != nil {
		e.t.Fatal(err)
	}
}

func (e *pushEnv) deliver() []pushed {
	e.t.Helper()
	return e.deliverAt(time.Now())
}

func (e *pushEnv) fail(status int) {
	e.gw.mu.Lock()
	defer e.gw.mu.Unlock()
	e.gw.status = status
}

func (e *pushEnv) deliverAt(now time.Time) []pushed {
	e.t.Helper()
	if err := push.Deliver(context.Background(), e.st, e.cfg.PushGateway, httpx.OutboundClient(true), now); err != nil {
		e.t.Fatal(err)
	}
	e.gw.mu.Lock()
	defer e.gw.mu.Unlock()
	events := e.gw.events
	e.gw.events = nil
	return events
}

func (e *pushEnv) mode(mode string) {
	e.t.Helper()
	ctx := context.Background()
	s, err := e.st.Settings(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	s.PushNotifications = mode
	if err := e.st.SaveSettings(ctx, s); err != nil {
		e.t.Fatal(err)
	}
	e.st.ForgetSettings()
}

func only(t *testing.T, events []pushed, handle, kind, requestID string, pending int) pushed {
	t.Helper()
	if len(events) != 1 || events[0].Handle != handle || events[0].Type != kind || events[0].Request.ID != requestID || events[0].Pending != pending {
		t.Fatalf("want one %s to %s for %s with %d pending, got %+v", kind, handle, requestID, pending, events)
	}
	return events[0]
}

func TestPushWaitingCountsPendingApprovals(t *testing.T) {
	e := setupPush(t)
	_, admin := e.person("uma@example.com", "user_admin")
	priya, _ := e.person("priya@example.com")
	_, graceToken := e.person("grace@example.com")
	e.phone(priya, "phd_priya")
	first := e.pkg(admin, map[string]any{"name": "Production access", "groupIds": []string{e.group("Production").ID}, "approverIds": []string{priya.ID}, "maxDays": 7})
	second := e.pkg(admin, map[string]any{"name": "Billing", "groupIds": []string{e.group("Billing").ID}, "approverIds": []string{priya.ID}})

	a := e.request(graceToken, map[string]any{"packageId": first.ID, "durationDays": 3})
	got := only(t, e.deliver(), "phd_priya", push.Waiting, a.ID, 1)
	if got.Server != "http://localhost:3200" || got.Detail != "full" || got.Request.Requester != "grace" || got.Request.Package != "Production access" ||
		got.Request.DurationDays == nil || *got.Request.DurationDays != 3 || got.Secret != "Bearer secret-phd_priya" {
		t.Fatalf("waiting event: %+v", got)
	}
	b := e.request(graceToken, map[string]any{"packageId": second.ID})
	only(t, e.deliver(), "phd_priya", push.Waiting, b.ID, 2)
	if events := e.deliver(); len(events) != 0 {
		t.Fatalf("delivered events are sent once: %+v", events)
	}
}

func TestPushResolvedWhenApproversLoseTheRequest(t *testing.T) {
	e := setupPush(t)
	_, admin := e.person("uma@example.com", "user_admin")
	priya, priyaToken := e.person("priya@example.com")
	olga, olgaToken := e.person("olga@example.com")
	_, graceToken := e.person("grace@example.com")
	e.phone(priya, "phd_priya")
	e.phone(olga, "phd_olga")
	names := []string{"Approve", "Deny", "Cancel"}
	var requests []store.AccessRequest
	for _, name := range names {
		pkg := e.pkg(admin, map[string]any{"name": name, "groupIds": []string{e.group(name).ID}, "approverIds": []string{priya.ID}})
		requests = append(requests, e.request(graceToken, map[string]any{"packageId": pkg.ID}))
	}
	if events := e.deliver(); len(events) != 3 || events[2].Pending != 3 {
		t.Fatalf("three waiting events: %+v", events)
	}

	e.decide(priyaToken, requests[0].ID, "approve", 200)
	only(t, e.deliver(), "phd_priya", push.Resolved, requests[0].ID, 2)
	e.decide(priyaToken, requests[1].ID, "deny", 200)
	got := only(t, e.deliver(), "phd_priya", push.Resolved, requests[1].ID, 1)
	if got.Request.Requester != "" || got.Request.Package != "" || got.Request.DurationDays != nil {
		t.Fatalf("a resolved event carries only the request id: %+v", got.Request)
	}
	expect(t, e.call(graceToken, "POST", "/api/v1/me/access-requests/"+requests[2].ID+"/cancel", nil), 200)
	only(t, e.deliver(), "phd_priya", push.Resolved, requests[2].ID, 0)

	staged := e.pkg(admin, map[string]any{"name": "Staged", "groupIds": []string{e.group("Staged").ID},
		"stages": []map[string]any{{"approver": "people", "approverIds": []string{priya.ID}}, {"approver": "people", "approverIds": []string{olga.ID}}}})
	req := e.request(graceToken, map[string]any{"packageId": staged.ID})
	only(t, e.deliver(), "phd_priya", push.Waiting, req.ID, 1)
	e.decide(priyaToken, req.ID, "approve", 200)
	events := e.deliver()
	if len(events) != 2 {
		t.Fatalf("stage advance: %+v", events)
	}
	for _, ev := range events {
		switch ev.Handle {
		case "phd_olga":
			only(t, []pushed{ev}, "phd_olga", push.Waiting, req.ID, 1)
		case "phd_priya":
			only(t, []pushed{ev}, "phd_priya", push.Resolved, req.ID, 0)
		default:
			t.Fatalf("unexpected event: %+v", ev)
		}
	}
	e.decide(olgaToken, req.ID, "approve", 200)
	only(t, e.deliver(), "phd_olga", push.Resolved, req.ID, 0)
}

func TestPushResolvedWhenRequestExpires(t *testing.T) {
	e := setupPush(t)
	ctx := context.Background()
	_, admin := e.person("uma@example.com", "user_admin")
	olga, _ := e.person("olga@example.com")
	_, samToken := e.person("sam@example.com")
	e.phone(olga, "phd_olga")
	pkg := e.pkg(admin, map[string]any{"name": "Finance", "groupIds": []string{e.group("Finance").ID}, "requireJustification": false,
		"stages": []map[string]any{{"approver": "people", "approverIds": []string{olga.ID}, "timeoutDays": 1}}})
	req := e.request(samToken, map[string]any{"packageId": pkg.ID})
	only(t, e.deliver(), "phd_olga", push.Waiting, req.ID, 1)
	h := &handler{st: e.st, cfg: e.cfg, mailer: e.box}
	if err := h.timeOutRequests(ctx, time.Now().Add(25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	only(t, e.deliver(), "phd_olga", push.Resolved, req.ID, 0)
}

func TestPushDetailFollowsTheSetting(t *testing.T) {
	e := setupPush(t)
	_, admin := e.person("uma@example.com", "user_admin")
	priya, _ := e.person("priya@example.com")
	_, graceToken := e.person("grace@example.com")
	e.phone(priya, "phd_priya")
	pkg := func(name string) store.AccessPackage {
		return e.pkg(admin, map[string]any{"name": name, "groupIds": []string{e.group(name).ID}, "approverIds": []string{priya.ID}, "maxDays": 7})
	}

	e.mode("minimal")
	minimal := e.request(graceToken, map[string]any{"packageId": pkg("Minimal").ID, "durationDays": 2})
	got := only(t, e.deliver(), "phd_priya", push.Waiting, minimal.ID, 1)
	if got.Detail != "minimal" || got.Request.Requester != "" || got.Request.Package != "" || got.Request.DurationDays == nil {
		t.Fatalf("minimal leaves out names: %+v", got)
	}

	e.mode("off")
	e.request(graceToken, map[string]any{"packageId": pkg("Off").ID, "durationDays": 1})
	if events := e.deliver(); len(events) != 0 {
		t.Fatalf("off sends nothing: %+v", events)
	}
}

func TestGatewayDownDoesNotBreakDecisions(t *testing.T) {
	e := setupPush(t)
	_, admin := e.person("uma@example.com", "user_admin")
	priya, priyaToken := e.person("priya@example.com")
	_, graceToken := e.person("grace@example.com")
	e.phone(priya, "phd_priya")
	pkg := e.pkg(admin, map[string]any{"name": "Production access", "groupIds": []string{e.group("Production").ID}, "approverIds": []string{priya.ID}})
	e.gw.srv.Close()

	req := e.request(graceToken, map[string]any{"packageId": pkg.ID})
	if approved := e.decide(priyaToken, req.ID, "approve", 200); approved.Status != "approved" {
		t.Fatalf("approve with the gateway down: %+v", approved)
	}
	if err := push.Deliver(context.Background(), e.st, e.cfg.PushGateway, httpx.OutboundClient(true), time.Now()); err != nil {
		t.Fatalf("an unreachable gateway is recorded, not returned: %v", err)
	}
}

func TestPushEscalationWaitsOnFallbackApprovers(t *testing.T) {
	e := setupPush(t)
	_, admin := e.person("uma@example.com", "user_admin")
	olga, _ := e.person("olga@example.com")
	fred, _ := e.person("fred@example.com")
	_, samToken := e.person("sam@example.com")
	e.phone(olga, "phd_olga")
	e.phone(fred, "phd_fred")
	pkg := e.pkg(admin, map[string]any{"name": "Finance", "groupIds": []string{e.group("Finance").ID}, "requireJustification": false,
		"stages": []map[string]any{{"approver": "people", "approverIds": []string{olga.ID}, "fallbackIds": []string{fred.ID}, "timeoutDays": 2}}})
	req := e.request(samToken, map[string]any{"packageId": pkg.ID})
	only(t, e.deliver(), "phd_olga", push.Waiting, req.ID, 1)
	h := &handler{st: e.st, cfg: e.cfg, mailer: e.box}
	if err := h.timeOutRequests(context.Background(), time.Now().Add(49*time.Hour)); err != nil {
		t.Fatal(err)
	}
	only(t, e.deliver(), "phd_fred", push.Waiting, req.ID, 1)
}

func TestResolvedReplacesAnUndeliveredWaiting(t *testing.T) {
	e := setupPush(t)
	_, admin := e.person("uma@example.com", "user_admin")
	priya, priyaToken := e.person("priya@example.com")
	_, graceToken := e.person("grace@example.com")
	e.phone(priya, "phd_priya")
	pkg := e.pkg(admin, map[string]any{"name": "Production access", "groupIds": []string{e.group("Production").ID}, "approverIds": []string{priya.ID}})

	e.fail(http.StatusServiceUnavailable)
	req := e.request(graceToken, map[string]any{"packageId": pkg.ID})
	if events := e.deliver(); len(events) != 0 {
		t.Fatalf("the gateway refused the event: %+v", events)
	}
	e.decide(priyaToken, req.ID, "approve", 200)
	e.fail(0)
	only(t, e.deliver(), "phd_priya", push.Resolved, req.ID, 0)
	if events := e.deliverAt(time.Now().Add(5 * time.Minute)); len(events) != 0 {
		t.Fatalf("the stale waiting event must never arrive after resolved: %+v", events)
	}
}
