package mail

import (
	"context"
	"encoding/json"
	"mime"
	"net/mail"
	"slices"
	"strings"
	"testing"
	"text/template/parse"
	"time"

	"halo/internal/mail/mailtest"
	"halo/internal/store"
)

func TestDefaultMessages(t *testing.T) {
	expires := time.Date(2026, 3, 4, 14, 5, 0, 0, time.UTC)
	magic, requests := "https://halo.example.com/sign-in/magic?token=t", "https://halo.example.com/account/access"
	days, groups := 30, []store.NamedRef{{Name: "Finance"}, {Name: "Payroll"}, {Name: "Audit"}}
	for _, c := range []struct {
		name          string
		got           Message
		subject, text string
	}{
		{"invite", Invite("sam@example.com", "Sam Lee", "Grace Hopper", "https://halo.example.com/enroll/abc", expires), "Set up your account", "Hi Sam,\n\nGrace Hopper invited you to set up your account. Create a passkey to sign in without a password.\n\nhttps://halo.example.com/enroll/abc\n\nThe link works once and expires 4 March 2026, 14:05 UTC. If you weren't expecting an invitation, you can ignore this email."},
		{"invite-noname", Invite("sam@example.com", "", "Grace Hopper", "https://halo.example.com/enroll/abc", expires), "Set up your account", "Hi,\n\nGrace Hopper invited you to set up your account. Create a passkey to sign in without a password.\n\nhttps://halo.example.com/enroll/abc\n\nThe link works once and expires 4 March 2026, 14:05 UTC. If you weren't expecting an invitation, you can ignore this email."},
		{"reset", Reset("sam@example.com", "Sam", "Grace Hopper", "https://halo.example.com/enroll/abc", expires), "Reset how you sign in to Halo", "Hi Sam,\n\nGrace Hopper reset how you sign in to Halo. Your passkeys, security keys, authenticator apps and recovery codes no longer work, and you were signed out everywhere.\n\nSet up a new passkey with this link:\n\nhttps://halo.example.com/enroll/abc\n\nThe link works once and expires 4 March 2026, 14:05 UTC. If you didn't expect this, contact your administrator before you use it."},
		{"reset-noname", Reset("sam@example.com", "  ", "Grace Hopper", "https://halo.example.com/enroll/abc", expires), "Reset how you sign in to Halo", "Hi,\n\nGrace Hopper reset how you sign in to Halo. Your passkeys, security keys, authenticator apps and recovery codes no longer work, and you were signed out everywhere.\n\nSet up a new passkey with this link:\n\nhttps://halo.example.com/enroll/abc\n\nThe link works once and expires 4 March 2026, 14:05 UTC. If you didn't expect this, contact your administrator before you use it."},
		{"magic", MagicLink("ada@example.com", "Ada Lovelace", "", magic, ""), "Your Halo sign-in link", "Hi Ada,\n\nOpen this link to sign in to Halo:\n\nhttps://halo.example.com/sign-in/magic?token=t\n\nIt works once and expires in 10 minutes. If you didn't ask to sign in, you can ignore this email."},
		{"magic-app", MagicLink("ada@example.com", "Ada", "Grafana", magic, ""), "Your Halo sign-in link", "Hi Ada,\n\nOpen this link to sign in to Grafana:\n\nhttps://halo.example.com/sign-in/magic?token=t\n\nIt works once and expires in 10 minutes. Open it in the browser where you started signing in. If you didn't ask to sign in, you can ignore this email."},
		{"magic-noname", MagicLink("ada@example.com", "", "", magic, ""), "Your Halo sign-in link", "Hi,\n\nOpen this link to sign in to Halo:\n\nhttps://halo.example.com/sign-in/magic?token=t\n\nIt works once and expires in 10 minutes. If you didn't ask to sign in, you can ignore this email."},
		{"code", MagicLink("ada@example.com", "Ada", "", "", "123456"), "Your Halo sign-in code", "Hi Ada,\n\nEnter this code on the sign-in page to sign in to Halo:\n\n123456\n\nIt works once and expires in 10 minutes. Don't share the code with anyone. If you didn't ask to sign in, you can ignore this email."},
		{"code-app", MagicLink("ada@example.com", "Ada", "Grafana", "", "123456"), "Your Halo sign-in code", "Hi Ada,\n\nEnter this code on the sign-in page to sign in to Grafana:\n\n123456\n\nIt works once and expires in 10 minutes. Don't share the code with anyone. If you didn't ask to sign in, you can ignore this email."},
		{"code-link", MagicLink("ada@example.com", "Ada", "", magic, "123456"), "Your Halo sign-in code", "Hi Ada,\n\nEnter this code on the sign-in page to sign in to Halo:\n\n123456\n\nOr open this link:\n\nhttps://halo.example.com/sign-in/magic?token=t\n\nEach works once and expires in 10 minutes. Don't share the code with anyone. If you didn't ask to sign in, you can ignore this email."},
		{"code-link-app", MagicLink("ada@example.com", "", "Grafana", magic, "123456"), "Your Halo sign-in code", "Hi,\n\nEnter this code on the sign-in page to sign in to Grafana:\n\n123456\n\nOr open this link in the browser where you started signing in:\n\nhttps://halo.example.com/sign-in/magic?token=t\n\nEach works once and expires in 10 minutes. Don't share the code with anyone. If you didn't ask to sign in, you can ignore this email."},
		{"request", AccessRequested("ap@example.com", "Sam Lee", "sam@example.com", "", "Finance tools", &days, false, "Quarter close", "", "https://halo.example.com/admin/requests"), "Sam Lee requests Finance tools", "Sam Lee (sam@example.com) requested the access package Finance tools for 30 days.\n\nReason: Quarter close\n\nApprove or deny it in Halo: https://halo.example.com/admin/requests"},
		{"request-noreason", AccessRequested("ap@example.com", "Sam Lee", "sam@example.com", "", "Finance tools", nil, false, "", "", "https://halo.example.com/admin/requests"), "Sam Lee requests Finance tools", "Sam Lee (sam@example.com) requested the access package Finance tools until revoked.\n\nApprove or deny it in Halo: https://halo.example.com/admin/requests"},
		{"approved", AccessDecided("sam@example.com", true, "Grace Hopper", "Finance tools", &expires, groups, "Ends with the quarter", requests), "Your request for Finance tools was approved", "Grace Hopper approved your request for Finance tools. You have access until 4 March 2026, 14:05 UTC.\n\nGroups: Finance, Payroll and Audit. Applications pick up the change the next time you sign in to them.\n\nNote from Grace Hopper: Ends with the quarter\n\nSee your requests: https://halo.example.com/account/access"},
		{"approved-open", AccessDecided("sam@example.com", true, "Grace Hopper", "Finance tools", nil, groups, "", requests), "Your request for Finance tools was approved", "Grace Hopper approved your request for Finance tools. You have access until it is revoked.\n\nGroups: Finance, Payroll and Audit. Applications pick up the change the next time you sign in to them.\n\nSee your requests: https://halo.example.com/account/access"},
		{"denied", AccessDecided("sam@example.com", false, "Grace Hopper", "Finance tools", nil, nil, "Ask your manager", requests), "Your request for Finance tools was denied", "Grace Hopper denied your request for Finance tools.\n\nNote from Grace Hopper: Ask your manager\n\nSee your requests: https://halo.example.com/account/access"},
		{"denied-nonote", AccessDecided("sam@example.com", false, "Grace Hopper", "Finance tools", nil, nil, "", requests), "Your request for Finance tools was denied", "Grace Hopper denied your request for Finance tools.\n\nSee your requests: https://halo.example.com/account/access"},
	} {
		if c.got.Subject != c.subject || c.got.Text != c.text {
			t.Errorf("%s:\n got %q\n     %q\nwant %q\n     %q", c.name, c.got.Subject, c.got.Text, c.subject, c.text)
		}
	}
}

func TestTemplateAllowsOnlyListedVariables(t *testing.T) {
	invite, _ := Lookup("invite")
	for body, want := range map[string]string{
		`{{define "x"}}hi{{end}}{{.Link}}`:              "Remove {{define}} and {{block}}",
		`{{block "x" .}}{{.Link}}{{end}}`:               "Remove {{define}} and {{block}}",
		`{{template "x"}}{{.Link}}`:                     `Remove {{template "x"}}`,
		`{{printf "%s" .Link}}`:                         `function "printf" not defined`,
		`{{.Link | html}}`:                              `function "html" not defined`,
		`{{call .Link}}{{.Link}}`:                       `function "call" not defined`,
		`{{index . "Link"}}`:                            `function "index" not defined`,
		`{{range .Name}}{{end}}{{.Link}}`:               "Remove {{range .Name}}",
		`{{with .Name}}{{end}}{{.Link}}`:                "Remove {{with .Name}}",
		`{{$link := .Link}}{{$link}}`:                   "Remove {{$link := .Link}}",
		`{{.}}{{.Link}}`:                                "Remove {{.}}",
		`{{.Link.Host}}`:                                "Remove {{.Link.Host}}",
		`{{"text"}}{{.Link}}`:                           `Remove {{"text"}}`,
		`{{.Password}}{{.Link}}`:                        "{{.Password}} is not a variable of the invitation email. Use {{.Name}}, {{.Administrator}}, {{.Link}}, {{.Expires}}, {{.Organization}}.",
		`{{if .Secret}}{{.Link}}{{end}}`:                "{{.Secret}} is not a variable",
		`{{if .Name}}{{else}}{{.Code}}{{end}}{{.Link}}`: "{{.Code}} is not a variable",
		`Set up your passkey.`:                          "Include {{.Link}} in the invitation email",
		`{{if .Link}}Set up your passkey.{{end}}`:       "Include {{.Link}} in the invitation email",
		`{{if .Name}}{{.Link}}{{end}}`:                  "Include {{.Link}} in the invitation email",
		`{{.Link`:                                       "The body can't be read",
	} {
		err := invite.Validate(store.EmailTemplate{Subject: "Welcome", Body: body})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", body, err, want)
		}
	}
	for subject, want := range map[string]string{
		"Welcome {{.Code}}":      "{{.Code}} is not a variable",
		"Welcome\nBcc: x@y":      "Write the subject on one line.",
		"":                       "Enter a subject and a body.",
		strings.Repeat("a", 201): "longer than 200 characters",
	} {
		err := invite.Validate(store.EmailTemplate{Subject: subject, Body: "{{.Link}}"})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("subject %q: got %v, want %q", subject, err, want)
		}
	}
	if err := invite.Validate(store.EmailTemplate{Subject: "Open {{.Link}}", Body: "Hello"}); err == nil || !strings.Contains(err.Error(), "Include {{.Link}}") {
		t.Errorf("a link only in the subject: %v", err)
	}
	if err := invite.Validate(store.EmailTemplate{Subject: "{{.Organization}} account for {{.Name}}", Body: "{{if .Name}}Dear {{.Name}}{{else}}Hello{{end}}, open {{.Link}} by {{.Expires}}."}); err != nil {
		t.Fatal(err)
	}
	for _, tpl := range deliveryTemplates {
		if err := tpl.Validate(tpl.Default); err != nil {
			t.Errorf("default %s: %v", tpl.Kind, err)
		}
	}
}

func TestPersonValuesAreNotEvaluated(t *testing.T) {
	invite, _ := Lookup("invite")
	name := `{{.Link}} <script>alert(1)</script> & "Bob"`
	subject, body, err := invite.Render(store.EmailTemplate{Subject: "For {{.Name}}", Body: "Hello {{.Name}}, open {{.Link}}"}, map[string]string{"Name": name, "Link": "https://halo.example.com/enroll/abc"})
	if err != nil || subject != "For "+name || body != "Hello "+name+", open https://halo.example.com/enroll/abc" {
		t.Fatalf("got %q %q %v", subject, body, err)
	}
}

func TestOutboxSendsCustomTemplate(t *testing.T) {
	server := mailtest.Start(t, 0)
	o, st := outbox(t, server)
	ctx := context.Background()
	settings := store.DefaultSettings
	settings.ShowEmailBranding = false
	settings.ContactEmail = "help@example.com"
	if err := st.SaveSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	expires := time.Date(2026, 10, 11, 14, 2, 0, 0, time.UTC)
	if err := st.SaveEmailTemplate(ctx, "invite", store.EmailTemplate{Subject: "Welcome to {{.Organization}} from {{.Administrator}}", Body: "Bonjour {{.Name}}, {{.Administrator}} vous invite : {{.Link}}"}); err != nil {
		t.Fatal(err)
	}
	st.ForgetSettings()
	if err := o.Send(ctx, Invite("sam@example.com", "Sam Lee", "Uma Patel\r\nBcc: eve@evil.example", "https://auth.example.com/enroll?token=abc", expires)); err != nil {
		t.Fatal(err)
	}
	if err := o.Send(ctx, MagicLink("sam@example.com", "Sam", "", "https://auth.example.com/sign-in/magic?token=xyz", "")); err != nil {
		t.Fatal(err)
	}
	got := server.Deliveries()
	if head, _, _ := strings.Cut(got[0].Data, "\n\n"); len(got) != 2 || strings.Contains(head, "\nBcc:") {
		t.Fatalf("deliveries: %+v", got)
	}
	msg, err := mail.ReadMessage(strings.NewReader(got[0].Data))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subject != "Welcome to Fernway Systems from Uma Patel  Bcc: eve@evil.example" || msg.Header.Get("Bcc") != "" {
		t.Fatalf("subject %q %v, headers %v", subject, err, msg.Header)
	}
	parts := alternatives(t, msg)
	if html := parts["text/html"]; !strings.Contains(html, "Bonjour Sam, Uma Patel<br>Bcc: eve@evil.example vous invite") || !strings.Contains(html, `href="https://auth.example.com/enroll?token=abc"`) {
		t.Fatal("custom invitation missing from the HTML part")
	}
	if text := parts["text/plain"]; text != "Bonjour Sam, Uma Patel\nBcc: eve@evil.example vous invite : https://auth.example.com/enroll?token=abc\n\nFernway Systems\n" {
		t.Fatalf("body %q", text)
	}
	if html := parts["text/html"]; strings.Contains(html, "Scala Studios") || strings.Contains(html, "github.com") || !strings.Contains(html, "auth.example.com &middot;") || !strings.Contains(html, "mailto:help@example.com") {
		t.Fatal("hiding the credit must preserve the domain and support link")
	}
	if !strings.Contains(got[1].Data, "Subject: Your Halo sign-in link") {
		t.Fatalf("magic link should keep the default: %s", got[1].Data)
	}

	if err := st.SaveEmailTemplate(ctx, "invite", store.EmailTemplate{Subject: "Broken", Body: "{{.Nope}} {{.Link}}"}); err != nil {
		t.Fatal(err)
	}
	st.ForgetSettings()
	if err := o.Send(ctx, Invite("sam@example.com", "Sam", "Uma Patel", "https://auth.example.com/enroll?token=abc", expires)); err != nil {
		t.Fatal(err)
	}
	if queued := latest(t, st); queued.Subject != "Join Fernway Systems" {
		t.Fatalf("a stored template that no longer renders should fall back to the default: %+v", queued)
	}
}

func TestEveryTemplateHasTranslations(t *testing.T) {
	fields := func(text string) []string {
		trees, err := parse.Parse("text", text, "", "")
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		var walk func(parse.Node)
		walk = func(node parse.Node) {
			switch n := node.(type) {
			case *parse.ListNode:
				if n != nil {
					for _, child := range n.Nodes {
						walk(child)
					}
				}
			case *parse.ActionNode:
				walk(n.Pipe)
			case *parse.IfNode:
				walk(n.Pipe)
				walk(n.List)
				walk(n.ElseList)
			case *parse.PipeNode:
				for _, cmd := range n.Cmds {
					for _, arg := range cmd.Args {
						if field, ok := arg.(*parse.FieldNode); ok {
							names = append(names, field.Ident...)
						}
					}
				}
			}
		}
		walk(trees["text"].Root)
		slices.Sort(names)
		return slices.Compact(names)
	}
	for _, locale := range store.Locales[1:] {
		if len(translations[locale]) != len(deliveryTemplates) {
			t.Errorf("%s has %d templates, English has %d", locale, len(translations[locale]), len(deliveryTemplates))
		}
		for _, tpl := range deliveryTemplates {
			text, ok := translations[locale][tpl.Kind]
			if !ok {
				t.Errorf("%s has no %s template", tpl.Kind, locale)
				continue
			}
			if err := tpl.Validate(text); err != nil {
				t.Errorf("%s %s: %v", locale, tpl.Kind, err)
			}
			for part, pair := range map[string][2]string{"subject": {tpl.Default.Subject, text.Subject}, "body": {tpl.Default.Body, text.Body}} {
				if want, got := fields(pair[0]), fields(pair[1]); !slices.Equal(want, got) {
					t.Errorf("%s %s %s uses %v, English uses %v", locale, tpl.Kind, part, got, want)
				}
			}
		}
		if _, ok := digestCopies[locale]; !ok {
			t.Errorf("the weekly digest has no %s version", locale)
		}
	}
}

func TestOutboxSendsInTheRecipientsLanguage(t *testing.T) {
	o, st := outbox(t, nil)
	ctx := context.Background()
	expires := time.Date(2026, 10, 11, 14, 2, 0, 0, time.UTC)
	ada, err := st.CreateUser(ctx, store.NewUser{Email: "ada@example.com", Name: "Ada Lovelace", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	spanish := "es"
	if err := st.SetUserLocale(ctx, ada.ID, &spanish); err != nil {
		t.Fatal(err)
	}
	if err := o.Send(ctx, Invite("ADA@example.com", "Ada Lovelace", "Uma Patel", "https://auth.example.com/enroll?token=abc", expires)); err != nil {
		t.Fatal(err)
	}
	if queued := latest(t, st); queued.Subject != "Únete a Fernway Systems" || !strings.Contains(queued.HTML, `<html lang="es">`) || !strings.Contains(queued.HTML, "Crear una clave de acceso") || !strings.HasPrefix(queued.Text, "Hola, Ada:\n\nUma Patel te invitó a Fernway Systems") || !strings.Contains(queued.Text, "caduca el 11 de octubre de 2026, 14:02 UTC.") {
		t.Fatalf("a person who chose Spanish: %+v", queued)
	}
	if err := o.Send(ctx, Invite("sam@example.com", "Sam", "Uma Patel", "https://auth.example.com/enroll?token=abc", expires)); err != nil {
		t.Fatal(err)
	}
	if queued := latest(t, st); queued.Subject != "Join Fernway Systems" {
		t.Fatalf("someone without a choice in an English organization: %+v", queued)
	}
	if err := st.SaveSettingValues(ctx, map[string]json.RawMessage{"locale": json.RawMessage(`"es"`)}); err != nil {
		t.Fatal(err)
	}
	st.ForgetSettings()
	days := 5
	if err := o.Send(ctx, AccessRequested("sam@example.com", "Sam Lee", "sam@example.com", "", "Finance tools", &days, true, "", "", "https://auth.example.com/admin/requests")); err != nil {
		t.Fatal(err)
	}
	if queued := latest(t, st); queued.Text != "Sam Lee (sam@example.com) solicitó el paquete de acceso Finance tools por 5 días más.\n\nAprueba o rechaza la solicitud en Halo: https://auth.example.com/admin/requests"+defaultFooter {
		t.Fatalf("someone without a choice in a Spanish organization: %q", queued.Text)
	}
	if err := st.SaveEmailTemplate(ctx, "invite", store.EmailTemplate{Subject: "Welcome", Body: "Open {{.Link}} by {{.Expires}}"}); err != nil {
		t.Fatal(err)
	}
	st.ForgetSettings()
	if err := o.Send(ctx, Invite("ada@example.com", "Ada", "Uma Patel", "https://auth.example.com/enroll?token=abc", expires)); err != nil {
		t.Fatal(err)
	}
	if queued := latest(t, st); queued.Subject != "Welcome" || !strings.HasPrefix(queued.Text, "Open https://auth.example.com/enroll?token=abc by 11 de octubre de 2026, 14:02 UTC") {
		t.Fatalf("a custom template applies in every language: %+v", queued)
	}
}

func TestEveryEmailRendersBrandedHTML(t *testing.T) {
	o, st := outbox(t, nil)
	ctx := context.Background()
	s := store.DefaultSettings
	s.OrganizationName = "Moss & Co."
	s.ContactEmail = "help@example.com"
	s.Theme = store.Theme{Accent: "#182ea1", Text: "#112233", Background: "#f1f4f7", Surface: "#fefefe", Border: "#ddeeff", Link: "#1f357e"}
	s.CustomCSS = "body{display:none}"
	if err := st.SetLogo(ctx, "image/png", []byte("logo")); err != nil {
		t.Fatal(err)
	}
	b := branding(ctx, o.cfg, st, s)
	for _, locale := range []string{"en", "es"} {
		for _, tpl := range deliveryTemplates {
			vars := tpl.examples()
			vars["Organization"] = s.OrganizationName
			subject, body, err := tpl.Render(tpl.DefaultFor(locale), vars)
			if err != nil {
				t.Fatal(err)
			}
			msg := renderMessage(Message{Subject: subject, Text: body, kind: tpl.Kind}, b, locale, vars)
			html := msg.HTML
			if strings.Count(html, `href="https://github.com/ScalaStudios/Halo">Halo by Scala Studios</a>`) != 1 || !strings.HasSuffix(msg.Text, "Moss & Co.\nHalo by Scala Studios · https://github.com/ScalaStudios/Halo\n") {
				t.Errorf("%s %s missing email footer credit", tpl.Kind, locale)
			}
			for _, want := range []string{`lang="` + locale + `"`, "Moss &amp; Co.", "mailto:help@example.com", "https://auth.example.com/api/v1/branding/logo?v=", "https://auth.example.com/brand/email-", "#112233", "#f1f4f7", "#fefefe", "#ddeeff"} {
				if !strings.Contains(html, want) {
					t.Errorf("%s %s missing %s", tpl.Kind, locale, want)
				}
			}
			if strings.Contains(html, "ZgotmplZ") || strings.Contains(html, s.CustomCSS) {
				t.Errorf("unsafe styling for %s", tpl.Kind)
			}
			if link := vars["Link"]; link != "" && (!strings.Contains(html, `href="`+link+`"`) || !strings.Contains(html, "background:#182ea1") || !strings.Contains(html, "color:#ffffff")) {
				t.Errorf("%s %s missing branded action", tpl.Kind, locale)
			}
			if tpl.Kind == "magic_code" && !strings.Contains(html, ">482913<") {
				t.Error("missing selectable code")
			}
		}
	}
}

func TestHTMLPreservesTextAndEscapesUntrustedValues(t *testing.T) {
	o, st := outbox(t, nil)
	ctx := context.Background()
	name := `<img src=x onerror="alert(1)">`
	link := "https://auth.example.com/open?a=123&b=456"
	if err := st.SaveEmailTemplate(ctx, "invite", store.EmailTemplate{Subject: "For {{.Administrator}}", Body: "<b>{{.Administrator}}</b>\r\nOpen {{.Link}} today."}); err != nil {
		t.Fatal(err)
	}
	st.ForgetSettings()
	if err := o.Send(ctx, Invite("sam@example.com", "Sam", name, link, time.Now())); err != nil {
		t.Fatal(err)
	}
	got := latest(t, st)
	if strings.Contains(got.HTML, name) || !strings.Contains(got.HTML, `&lt;b&gt;&lt;img`) || !strings.Contains(got.HTML, `<br>Open <a`) || !strings.Contains(got.HTML, `href="https://auth.example.com/open?a=123&amp;b=456"`) || !strings.Contains(got.Text, name) {
		t.Fatal("custom content must remain text and the inline link must preserve its query")
	}
	for _, link := range []string{"", "javascript:alert(1)"} {
		if err := o.Send(ctx, MagicLink("sam@example.com", "Sam", "App", link, "123456")); err != nil {
			t.Fatal(err)
		}
		html := latest(t, st).HTML
		if !strings.Contains(html, ">123456<") || strings.Count(html, `href="`) != 1 || !strings.Contains(html, `href="https://github.com/ScalaStudios/Halo"`) {
			t.Errorf("unexpected link in code email for %q", link)
		}
	}
}

func TestInlineEmailDestinations(t *testing.T) {
	const link = "https://auth.example.com/enroll"
	invite, _ := Lookup("invite")
	vars := map[string]string{"Link": link}
	_, body, err := invite.Render(store.EmailTemplate{Subject: "Welcome", Body: "Continue: {{.Link}}?source=mail&lang=es, or ({{.Link}}/help#setup)."}, vars)
	if err != nil {
		t.Fatal(err)
	}
	msg := renderMessage(Message{kind: "invite", Text: body}, brand{}, "en", vars)
	for _, want := range []string{
		`href="https://auth.example.com/enroll?source=mail&amp;lang=es"`,
		`>https://auth.example.com/enroll?source=mail&amp;lang=es</a>, or (`,
		`href="https://auth.example.com/enroll/help#setup"`,
		`>https://auth.example.com/enroll/help#setup</a>).`,
	} {
		if !strings.Contains(msg.HTML, want) {
			t.Errorf("missing %q in inline links", want)
		}
	}
	if !strings.HasPrefix(msg.Text, body) {
		t.Fatal("HTML rendering changed the plain text links")
	}
	vars["Link"] = "https://auth.example.com"
	for _, suffix := range []string{".other.example/path", "@other.example", ":8443/path", "/bad%xx"} {
		line := "Open " + vars["Link"] + suffix
		msg := renderMessage(Message{kind: "invite", Text: line}, brand{}, "en", vars)
		if strings.Contains(msg.HTML, `href="`) || !strings.Contains(msg.HTML, line) {
			t.Errorf("unexpected link or lost text for %q", line)
		}
	}
}

func TestEmergencyAlertsKeepTheirActions(t *testing.T) {
	o, st := outbox(t, nil)
	ctx := context.Background()
	actor := store.User{Name: "Lee & Co", Email: "lee@example.com"}
	for _, c := range []struct {
		msg                 Message
		path, label, detail string
	}{
		{EmergencySignIn(actor, "192.0.2.1", o.cfg.Issuer()+"/admin/sign-ins"), "/admin/sign-ins", "Review sign-ins", "192.0.2.1"},
		{EmergencyBypass(actor, "Change <role>", o.cfg.Issuer()+"/admin/audit"), "/admin/audit", "Review audit log", "Change &lt;role&gt;"},
	} {
		if _, ok := Lookup(c.msg.kind); ok {
			t.Fatal("emergency alerts must stay outside the editable templates")
		}
		c.msg.To = "admin@example.com"
		if err := o.Send(ctx, c.msg); err != nil {
			t.Fatal(err)
		}
		queued := latest(t, st)
		if !strings.Contains(queued.Text, o.cfg.Issuer()+c.path) || !strings.Contains(queued.HTML, `href="`+o.cfg.Issuer()+c.path+`"`) ||
			!strings.Contains(queued.HTML, c.label) || !strings.Contains(queued.HTML, c.detail) || !strings.Contains(queued.HTML, "Lee &amp; Co") {
			t.Fatalf("missing emergency details or log link in %s", c.msg.kind)
		}
	}
}

func TestInvitationNamesTheTenant(t *testing.T) {
	o, st := outbox(t, nil)
	ctx := context.Background()
	o.cfg.Organization = "Halo"
	msg := Invite("ada@example.com", "Ada", "Grace", "https://auth.example.com/enroll?token=abc", time.Now())
	if err := o.Send(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if got := latest(t, st); got.Subject != "Join auth.example.com" || !strings.Contains(got.Text, "Grace invited you to auth.example.com for access") {
		t.Fatal("unnamed installations should identify the host")
	}
	s := store.DefaultSettings
	s.OrganizationName = "Moss & Co."
	s.Theme = store.Theme{Accent: "#145844", Link: "#83dfc3"}
	if err := st.SaveSettings(ctx, s); err != nil {
		t.Fatal(err)
	}
	st.ForgetSettings()
	if err := o.Send(ctx, msg); err != nil {
		t.Fatal(err)
	}
	got := latest(t, st)
	if got.Subject != "Join Moss & Co." || !strings.Contains(got.Text, "Grace invited you to Moss & Co. for access") || !strings.Contains(got.HTML, "Grace invited you to Moss &amp; Co. for access") {
		t.Fatal("invitation must use the configured organization name in both formats")
	}
	for _, want := range []string{"background:#145844", "color:#83dfc3"} {
		if !strings.Contains(got.HTML, want) {
			t.Errorf("missing custom theme %q", want)
		}
	}
	if err := st.SaveSettingValues(ctx, map[string]json.RawMessage{"locale": json.RawMessage(`"es"`)}); err != nil {
		t.Fatal(err)
	}
	st.ForgetSettings()
	invite, _ := Lookup("invite")
	preview, err := Preview(ctx, o.cfg, st, invite, invite.DefaultFor("es"))
	if err != nil || preview.Subject != "Únete a Moss & Co." || !strings.Contains(preview.HTML, "4 de marzo de 2026") {
		t.Fatalf("expected a localized invitation preview: %v", err)
	}
}
