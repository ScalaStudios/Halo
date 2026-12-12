package mail

import (
	"cmp"
	"context"
	"log/slog"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"halo/internal/config"
	"halo/internal/store"
)

type brand struct {
	store.Theme
	Organization, Contact, Base, Logo, Host string
	CreditURL                               string
	OnAccent, OnBackground, Body, DarkLink  string
	AutoDark                                bool
}

func color(value, fallback string) string {
	if len(value) == 7 && value[0] == '#' {
		if _, err := strconv.ParseUint(value[1:], 16, 24); err == nil {
			return value
		}
	}
	return fallback
}

func luminance(hex string) float64 {
	channel := func(i int) float64 {
		n, _ := strconv.ParseUint(hex[i:i+2], 16, 8)
		c := float64(n) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(1) + 0.7152*channel(3) + 0.0722*channel(5)
}

func readable(bg, preferred string) string {
	l := luminance(bg) + 0.05
	p := luminance(preferred) + 0.05
	if max(l, p)/min(l, p) >= 4.5 {
		return preferred
	}
	if 1.05/l >= 4.5 {
		return "#ffffff"
	}
	return "#000000"
}

func organizationName(cfg config.Config, s store.Settings) string {
	if name := strings.TrimSpace(s.OrganizationName); name != "" {
		return name
	}
	name := strings.TrimSpace(cfg.Organization)
	if (name == "" || name == "Halo") && cfg.PublicURL != nil && cfg.Hostname() != "" {
		return cfg.Hostname()
	}
	return name
}

func branding(ctx context.Context, cfg config.Config, st *store.Store, s store.Settings) brand {
	b := brand{Organization: organizationName(cfg, s), Contact: s.ContactEmail}
	if s.ShowEmailBranding {
		b.CreditURL = "https://github.com/ScalaStudios/Halo"
	}
	b.Accent = color(s.Theme.Accent, "#7132ef")
	b.Background = color(s.Theme.Background, "#f5f5f7")
	b.Surface = color(s.Theme.Surface, "#ffffff")
	b.Border = color(s.Theme.Border, "#e4e3e9")
	b.Text = readable(b.Surface, color(s.Theme.Text, "#191820"))
	b.Body = readable(b.Surface, color(s.Theme.Text, "#494853"))
	b.Link = readable(b.Surface, color(s.Theme.Link, color(s.Theme.Accent, "#5524bc")))
	b.DarkLink = readable("#1b1b24", color(s.Theme.Link, "#cfb5ff"))
	b.OnAccent = readable(b.Accent, "#111111")
	b.OnBackground = readable(b.Background, color(s.Theme.Text, "#575660"))
	b.AutoDark = s.Theme.Background == "" && s.Theme.Surface == "" && s.Theme.Text == ""
	if cfg.PublicURL != nil {
		b.Base, b.Host = cfg.Issuer(), cfg.Hostname()
		if logo, _ := st.LogoURL(ctx); logo != nil {
			b.Logo = b.Base + *logo
		}
	}
	return b
}

type span struct {
	Text, Link string
}

func inlineSpans(line, link string, base *url.URL) []span {
	var spans []span
	for link != "" {
		before, after, found := strings.Cut(line, link)
		if !found {
			break
		}
		end := strings.IndexFunc(after, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune("<>\"'“”‘’", r)
		})
		if end == -1 {
			end = len(after)
		}
		suffix := strings.TrimRight(after[:end], ".,;:!?)]}…")
		dest := link + suffix
		u, err := url.Parse(dest)
		if err == nil && u.Scheme == base.Scheme && u.Host == base.Host && u.User == nil {
			spans = append(spans, span{Text: before, Link: dest})
		} else {
			spans = append(spans, span{Text: before + dest})
		}
		line = after[len(suffix):]
	}
	return append(spans, span{Text: line})
}

type paragraph struct {
	Lines   [][]span
	Code    string
	Button  bool
	Details bool
	Note    bool
}

type emailView struct {
	Brand                                     brand
	Lang, Title, Preheader, Art, Link, Action string
	Paragraphs                                []paragraph
	Digest                                    map[string]any
}

func (v emailView) render(m Message) (Message, error) {
	m.Text += "\n\n" + v.Brand.Organization + "\n"
	if v.Brand.CreditURL != "" {
		m.Text += "Halo by Scala Studios · " + v.Brand.CreditURL + "\n"
	}
	var out strings.Builder
	if err := emailTemplate.Execute(&out, v); err != nil {
		return m, err
	}
	m.HTML = out.String()
	return m, nil
}

func artwork(kind string) (string, phrase) {
	switch kind {
	case "invite":
		return "invite", phrase{"en": "Create a passkey", "es": "Crear una clave de acceso"}
	case "sign_up":
		return "invite", phrase{"en": "Confirm email address", "es": "Confirmar correo"}
	case "magic_link", "magic_code":
		return "key", phrase{"en": "Sign in", "es": "Iniciar sesión"}
	case "reset":
		return "key", phrase{"en": "Set up a new passkey", "es": "Crear una clave de acceso"}
	case "access_request":
		return "access", phrase{"en": "Review request", "es": "Revisar solicitud"}
	case "access_request_for_you", "access_approved", "access_denied", "access_expired":
		return "access", phrase{"en": "View requests", "es": "Ver solicitudes"}
	case "guest_expiring":
		return "access", phrase{"en": "Review guest access", "es": "Revisar acceso de invitado"}
	case "account_locked_admin", "emergency_sign_in":
		return "security", phrase{"en": "Review sign-ins", "es": "Revisar inicios de sesión"}
	case "emergency_bypass":
		return "security", phrase{"en": "Review audit log", "es": "Revisar auditoría"}
	default:
		return "security", phrase{"en": "Review account", "es": "Revisar cuenta"}
	}
}

func renderMessage(m Message, b brand, locale string, vars map[string]string) Message {
	art, action := artwork(m.kind)
	v := emailView{Brand: b, Lang: locale, Title: m.Subject, Preheader: b.Organization, Art: art, Action: cmp.Or(action[locale], action["en"])}
	base, err := url.Parse(vars["Link"])
	if err == nil && base.Hostname() != "" && base.User == nil && (base.Scheme == "https" || base.Scheme == "http") {
		v.Link = vars["Link"]
	}
	for block := range strings.SplitSeq(strings.ReplaceAll(m.Text, "\r\n", "\n"), "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		if block == vars["Code"] {
			v.Paragraphs = append(v.Paragraphs, paragraph{Code: block})
			continue
		}
		p := paragraph{}
		if v.Link != "" && (block == v.Link || strings.HasSuffix(block, ": "+v.Link)) {
			block = strings.TrimSpace(strings.TrimSuffix(block, v.Link))
			p.Button = true
		}
		if block != "" {
			for line := range strings.SplitSeq(block, "\n") {
				p.Lines = append(p.Lines, inlineSpans(line, v.Link, base))
			}
			p.Details = m.kind == "new_sign_in" && len(p.Lines) > 1 || m.kind == "emergency_bypass" && block == vars["Change"]
		}
		v.Paragraphs = append(v.Paragraphs, p)
	}
	if n := len(v.Paragraphs); n > 1 {
		prev := v.Paragraphs[n-2]
		v.Paragraphs[n-1].Note = prev.Button || prev.Code != ""
	}
	m, err = v.render(m)
	if err != nil {
		slog.Error("email HTML unavailable, sending plain text", "template", m.kind, "error", err)
	}
	return m
}
