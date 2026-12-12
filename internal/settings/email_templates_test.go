package settings

import (
	"context"
	"strings"
	"testing"

	"halo/internal/store"
)

type emailTemplateResponse struct {
	Kind    string               `json:"kind"`
	Default store.EmailTemplate  `json:"default"`
	Custom  *store.EmailTemplate `json:"custom"`
}

func TestEmailTemplates(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.person("gia@example.com", "global_admin")
	security := e.person("sam@example.com", "security_admin")
	auditor := e.person("aud@example.com", "auditor")

	if err := e.st.SaveSettings(ctx, store.DefaultSettings); err != nil {
		t.Fatal(err)
	}
	list := decode[[]emailTemplateResponse](t, e.expect(e.call(auditor, "GET", "/api/v1/email-templates", nil), 200))
	if len(list) != 21 || list[0].Kind != "invite" || !strings.Contains(list[0].Default.Subject, "{{.Organization}}") || list[0].Custom != nil {
		t.Fatalf("list: %+v", list)
	}

	custom := map[string]string{"subject": " Welcome to {{.Organization}} ", "body": "Hello {{if .Name}}{{.Name}}{{else}}there{{end}}, {{.Administrator}} invited you: {{.Link}}\n"}
	e.expect(e.call(security, "PUT", "/api/v1/email-templates/invite", custom), 403)
	e.expect(e.call(admin, "PUT", "/api/v1/email-templates/welcome", custom), 404)
	for body, want := range map[string]string{
		"{{.Link}} {{.Password}}":        "{{.Password}} is not a variable of the invitation email",
		`{{template "secret"}}{{.Link}}`: "Templates can only use",
		"Hello {{.Name}}":                "Include {{.Link}}",
	} {
		rec := e.expect(e.call(admin, "PUT", "/api/v1/email-templates/invite", map[string]string{"subject": "Hi", "body": body}), 422)
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s: %s", body, rec.Body.String())
		}
	}

	preview := decode[map[string]string](t, e.expect(e.call(auditor, "POST", "/api/v1/email-templates/invite/preview", custom), 200))
	if preview["subject"] != "Welcome to Fernway Systems" || preview["text"] != "Hello Ada, Grace Hopper invited you: https://halo.example.com/2f9c4e\n\nFernway Systems\nHalo by Scala Studios · https://github.com/ScalaStudios/Halo\n" {
		t.Fatalf("preview: %+v", preview)
	}
	for _, want := range []string{"Welcome to Fernway Systems", "Hello Ada, Grace Hopper invited you", `href="https://halo.example.com/2f9c4e"`, "/brand/email-invite.jpg"} {
		if !strings.Contains(preview["html"], want) {
			t.Errorf("HTML preview missing %q", want)
		}
	}
	e.expect(e.call(auditor, "POST", "/api/v1/email-templates/invite/preview", map[string]string{"subject": "Hi", "body": "{{.Code}}"}), 422)

	saved := decode[emailTemplateResponse](t, e.expect(e.call(admin, "PUT", "/api/v1/email-templates/invite", custom), 200))
	if saved.Custom == nil || saved.Custom.Subject != "Welcome to {{.Organization}}" || !strings.HasSuffix(saved.Custom.Body, "{{.Link}}") {
		t.Fatalf("saved: %+v", saved)
	}
	e.expect(e.call(admin, "PUT", "/api/v1/email-templates/magic_code", map[string]string{"subject": "Your code", "body": "{{.Code}}"}), 200)
	settings := decode[settingsResponse](t, e.expect(e.call(auditor, "GET", "/api/v1/settings", nil), 200)).Settings
	if len(settings.EmailTemplates) != 2 || settings.EmailTemplates["magic_code"].Body != "{{.Code}}" {
		t.Fatalf("settings: %+v", settings.EmailTemplates)
	}

	e.expect(e.call(security, "DELETE", "/api/v1/email-templates/invite", nil), 403)
	reset := decode[emailTemplateResponse](t, e.expect(e.call(admin, "DELETE", "/api/v1/email-templates/invite", nil), 200))
	if reset.Custom != nil {
		t.Fatalf("reset: %+v", reset)
	}
	e.expect(e.call(admin, "DELETE", "/api/v1/email-templates/invite", nil), 200)
	list = decode[[]emailTemplateResponse](t, e.expect(e.call(auditor, "GET", "/api/v1/email-templates", nil), 200))
	if list[0].Custom != nil || list[3].Kind != "magic_code" || list[3].Custom == nil {
		t.Fatalf("after reset: %+v", list)
	}

	audit, _ := e.st.ListAudit(ctx, 10)
	if len(audit) != 3 || audit[0].Action != "email_template.reset" || audit[0].Summary != "Reset the invitation email to Halo's default" ||
		audit[1].Summary != "Changed the subject and body of the sign-in code email" || audit[2].Action != "email_template.update" {
		t.Fatalf("audit: %+v", audit)
	}

	if export := e.expect(e.call(admin, "GET", "/api/v1/export", nil), 200).Body.String(); !strings.Contains(export, `"magic_code":{"subject":"Your code","body":"{{.Code}}"}`) {
		t.Fatalf("export: %.400s", export)
	}
}

func TestEmailFooterBranding(t *testing.T) {
	e := setup(t)
	admin := e.person("gia@example.com", "global_admin")
	security := e.person("sam@example.com", "security_admin")
	custom := map[string]string{"subject": "Welcome", "body": "Open {{.Link}}"}

	e.expect(e.call(security, "PATCH", "/api/v1/settings", map[string]bool{"showEmailBranding": false}), 403)
	for _, show := range []bool{false, true} {
		e.expect(e.call(admin, "PATCH", "/api/v1/settings", map[string]bool{"showEmailBranding": show}), 200)
		e.st.ForgetSettings()
		settings := decode[settingsResponse](t, e.expect(e.call(admin, "GET", "/api/v1/settings", nil), 200)).Settings
		if settings.ShowEmailBranding != show {
			t.Fatalf("showEmailBranding after reload = %v, want %v", settings.ShowEmailBranding, show)
		}
		preview := decode[map[string]string](t, e.expect(e.call(admin, "POST", "/api/v1/email-templates/invite/preview", custom), 200))
		for _, part := range []string{"html", "text"} {
			if strings.Contains(preview[part], "Halo by Scala Studios") != show || strings.Contains(preview[part], "https://github.com/ScalaStudios/Halo") != show {
				t.Errorf("preview %s ignored showEmailBranding=%v", part, show)
			}
		}
	}
	audit, err := e.st.ListAudit(context.Background(), 10)
	if err != nil || len(audit) != 2 || audit[0].Action != "settings.update" || len(audit[0].Changes) != 1 || audit[0].Changes[0].Field != "showEmailBranding" {
		t.Fatalf("email footer audit: %v %v", audit, err)
	}
}
