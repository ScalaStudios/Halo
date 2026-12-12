package mail

import (
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"halo/internal/config"
	"halo/internal/mail/mailtest"
	"halo/internal/store"
	"halo/internal/testdb"
)

func outbox(t *testing.T, smtp *mailtest.Server) (*Outbox, *store.Store) {
	st := testdb.New(t)
	cfg := config.Config{Organization: "Fernway Systems", PublicURL: &url.URL{Scheme: "https", Host: "auth.example.com"}}
	if smtp != nil {
		host, port, _ := net.SplitHostPort(smtp.Addr)
		cfg.SMTP = config.SMTP{Host: host, Port: port, Username: "halo", Password: "s3cret", From: "Halo <halo@fernway.example>"}
	}
	return New(cfg, st), st
}

func latest(t *testing.T, st *store.Store) store.OutboxMessage {
	t.Helper()
	messages, err := st.ListMail(context.Background(), 1)
	if err != nil || len(messages) != 1 {
		t.Fatalf("outbox: %v %v", messages, err)
	}
	return messages[0]
}

func alternatives(t *testing.T, msg *mail.Message) map[string]string {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" {
		t.Fatalf("Content-Type: %q %v", msg.Header.Get("Content-Type"), err)
	}
	parts := map[string]string{}
	reader := multipart.NewReader(msg.Body, params["boundary"])
	for _, kind := range []string{"text/plain", "text/html"} {
		p, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Header.Get("Content-Type"); got != kind+"; charset=utf-8" {
			t.Fatalf("got %q, want %s", got, kind)
		}
		body, err := io.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		parts[kind] = strings.ReplaceAll(string(body), "\r\n", "\n")
	}
	if _, err := reader.NextPart(); err != io.EOF {
		t.Fatalf("expected exactly two parts, got %v", err)
	}
	return parts
}

const defaultFooter = "\n\nFernway Systems\nHalo by Scala Studios · https://github.com/ScalaStudios/Halo\n"

func TestOutboxDeliversOverSMTP(t *testing.T) {
	server := mailtest.Start(t, 0)
	o, st := outbox(t, server)
	ctx := context.Background()
	expires := time.Date(2026, 10, 11, 14, 2, 0, 0, time.UTC)
	if err := o.Send(ctx, Invite("sam@example.com", "Sam Lee", "Uma Patel", "https://auth.example.com/enroll?token=abc", expires)); err != nil {
		t.Fatal(err)
	}

	got := server.Deliveries()
	if len(got) != 1 {
		t.Fatalf("deliveries: %+v", got)
	}
	d := got[0]
	credentials, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(d.Auth, "PLAIN "))
	if string(credentials) != "\x00halo\x00s3cret" || d.From != "FROM:<halo@fernway.example>" || d.To != "TO:<sam@example.com>" {
		t.Fatalf("envelope: %+v", d)
	}
	msg, err := mail.ReadMessage(strings.NewReader(d.Data))
	if err != nil {
		t.Fatal(err)
	}
	for header, want := range map[string]string{
		"From": `"Halo" <halo@fernway.example>`, "To": "<sam@example.com>", "Subject": "Join Fernway Systems",
		"Mime-Version": "1.0",
	} {
		if msg.Header.Get(header) != want {
			t.Errorf("%s = %q, want %q", header, msg.Header.Get(header), want)
		}
	}
	if date, err := msg.Header.Date(); err != nil || time.Since(date) > time.Minute {
		t.Errorf("Date header: %v %v", date, err)
	}
	queued := latest(t, st)
	if msg.Header.Get("Message-Id") != "<"+queued.ID+"@fernway.example>" {
		t.Errorf("Message-ID = %q", msg.Header.Get("Message-Id"))
	}
	parts := alternatives(t, msg)
	text, html := parts["text/plain"], parts["text/html"]
	if html != queued.HTML || !strings.Contains(html, `href="https://auth.example.com/enroll?token=abc"`) || !strings.Contains(html, "Uma Patel invited you to Fernway Systems for access to your work apps.") || !strings.Contains(html, "background:#7132ef") {
		t.Fatal("the HTML invitation must match the queued message and include the enrollment link")
	}
	if text != queued.Text || !strings.HasPrefix(text, "Hi Sam,\n\nUma Patel invited you to Fernway Systems for access to your work apps.") || !strings.Contains(text, "\nhttps://auth.example.com/enroll?token=abc\n") ||
		!strings.Contains(text, "expires 11 October 2026, 14:02 UTC.") || !strings.HasSuffix(text, defaultFooter) {
		t.Fatalf("body:\n%s", text)
	}
	if queued.SentAt == nil || queued.Attempts != 1 || queued.LastError != "" {
		t.Fatalf("outbox row: %+v", queued)
	}
}

func TestOutboxRetriesWithBackoff(t *testing.T) {
	server := mailtest.Start(t, 2)
	o, st := outbox(t, server)
	ctx := context.Background()
	start := time.Now()
	if err := o.Send(ctx, MagicLink("ada@example.com", "Ada", "", "https://auth.example.com/sign-in/magic?token=x", "")); err == nil || !strings.Contains(err.Error(), "451") {
		t.Fatalf("first attempt should fail with the server's 451: %v", err)
	}
	if m := latest(t, st); m.Attempts != 1 || m.SentAt != nil || !strings.Contains(m.LastError, "451") {
		t.Fatalf("after first failure: %+v", m)
	}
	step := func(after time.Duration, attempts int, sent bool) {
		t.Helper()
		if err := o.retry(ctx, start.Add(after)); err != nil {
			t.Fatal(err)
		}
		if m := latest(t, st); m.Attempts != attempts || (m.SentAt != nil) != sent {
			t.Fatalf("at +%s: want %d attempts, sent=%v, got %+v", after, attempts, sent, m)
		}
	}
	step(30*time.Second, 1, false)
	step(2*time.Minute, 2, false)
	step(3*time.Minute, 2, false)
	step(5*time.Minute, 3, true)
	if m := latest(t, st); m.LastError != "" || len(server.Deliveries()) != 1 {
		t.Fatalf("after recovery: %+v, %d deliveries", m, len(server.Deliveries()))
	}

	msg, err := mail.ReadMessage(strings.NewReader(server.Deliveries()[0].Data))
	if err != nil {
		t.Fatal(err)
	}
	if html := alternatives(t, msg)["text/html"]; html == "" || html != latest(t, st).HTML {
		t.Fatal("retry must deliver the original HTML")
	}

	server.Reject(100)
	if err := o.Send(ctx, MagicLink("ada@example.com", "Ada", "Grafana", "https://auth.example.com/sign-in/magic?token=y", "")); err == nil {
		t.Fatal("want a delivery error")
	}
	step(2*time.Minute, 2, false)
	step(5*time.Minute, 3, false)
	step(10*time.Minute, 4, false)
	step(20*time.Minute, 5, false)
	step(40*time.Minute, 5, false)
	step(3*time.Hour, 5, false)
	if m := latest(t, st); !strings.Contains(m.LastError, "451") {
		t.Fatalf("last error not recorded: %+v", m)
	}
}

func TestOutboxWithoutSMTP(t *testing.T) {
	o, st := outbox(t, nil)
	ctx := context.Background()
	if o.Configured() {
		t.Fatal("no SMTP host means not configured")
	}
	if err := o.Send(ctx, Reset("sam@example.com", "Sam Lee", "Uma Patel", "https://auth.example.com/enroll?token=r", time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if err := o.Retry(ctx); err != nil {
		t.Fatal(err)
	}
	m := latest(t, st)
	if m.Attempts != 0 || m.SentAt != nil || m.Subject != "Reset how you sign in to Halo" || !strings.Contains(m.Text, "https://auth.example.com/enroll?token=r") {
		t.Fatalf("queued message: %+v", m)
	}
}

func TestWeeklyDigestGoesToSecurityAdminsOncePerWeek(t *testing.T) {
	server := mailtest.Start(t, 0)
	o, st := outbox(t, server)
	ctx := context.Background()
	admin, err := st.CreateUser(ctx, store.NewUser{Email: "uma@example.com", Name: "Uma Patel", Status: "active", Roles: []string{"global_admin"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser(ctx, store.NewUser{Email: "sam@example.com", Name: "Sam Lee", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordRiskEvent(ctx, store.RiskEvent{Type: "risky-network", Level: "high", UserID: &admin.ID}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMethodEnabled(ctx, "password", true); err != nil {
		t.Fatal(err)
	}
	if err := st.DismissRecommendation(ctx, "global-admin-approval", "Only one administrator until we hire", admin.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SwapDigestRecommendations(ctx, []string{"admin-sign-in"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := SendWeeklyDigest(ctx, o, o.cfg, st); err != nil {
			t.Fatal(err)
		}
	}
	got := server.Deliveries()
	if len(got) != 1 || got[0].To != "TO:<uma@example.com>" {
		t.Fatalf("deliveries: %+v", got)
	}
	msg, err := mail.ReadMessage(strings.NewReader(got[0].Data))
	if err != nil {
		t.Fatal(err)
	}
	parts := alternatives(t, msg)
	if !strings.Contains(parts["text/plain"], "High-risk events             1") {
		t.Fatalf("text part:\n%s", parts["text/plain"])
	}
	for _, want := range []string{"1 risk event needs review", "Hi Uma,", "Fernway Systems", "1 high risk", "Global administrator", "https://auth.example.com/admin/risk", "Limit password sign-in to the groups that need it", "https://auth.example.com/admin/recommendations"} {
		if !strings.Contains(parts["text/html"], want) {
			t.Fatalf("html part missing %q:\n%s", want, parts["text/html"])
		}
	}
	for _, part := range parts {
		if strings.Count(part, "Halo by Scala Studios") != 1 || strings.Count(part, "https://github.com/ScalaStudios/Halo") != 1 {
			t.Fatal("weekly digest must include the credit once in each format")
		}
		if !strings.Contains(part, "Turn on bot protection") || strings.Contains(part, "Give every administrator a passkey") || strings.Contains(part, "Require approval to grant global administrator") {
			t.Fatalf("only new, undismissed recommendations:\n%s", part)
		}
	}
	reported, err := st.SwapDigestRecommendations(ctx, nil)
	if err != nil || !slices.Equal(reported, []string{"admin-sign-in", "emergency-access", "password-everyone", "bot-protection"}) {
		t.Fatalf("reported: %v %v", reported, err)
	}
}
