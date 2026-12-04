package server

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"halo/internal/api"
	"halo/internal/apikeys"
	"halo/internal/approval"
	"halo/internal/auth"
	"halo/internal/authz"
	"halo/internal/avatars"
	"halo/internal/compliance"
	"halo/internal/config"
	"halo/internal/features"
	"halo/internal/forwardauth"
	"halo/internal/governance"
	"halo/internal/httpx"
	"halo/internal/jobs"
	"halo/internal/ldapserver"
	"halo/internal/ldapsync"
	"halo/internal/logexport"
	"halo/internal/mail"
	"halo/internal/metrics"
	"halo/internal/oidc"
	"halo/internal/policy"
	"halo/internal/proofing"
	"halo/internal/provisioning"
	"halo/internal/push"
	"halo/internal/radius"
	"halo/internal/remote"
	"halo/internal/saml"
	"halo/internal/scim"
	"halo/internal/settings"
	"halo/internal/sshca"
	"halo/internal/store"
	"halo/internal/webhooks"
)

var sensitiveRoutes = []string{
	"PUT /api/v1/users/{id}/roles",
	"PUT /api/v1/users/{id}/eligible-roles",
	"PUT /api/v1/users/{id}/guest",
	"POST /api/v1/me/role-activations",
	"POST /api/v1/service-accounts",
	"PUT /api/v1/service-accounts/{id}/roles",
	"POST /api/v1/service-accounts/{id}/keys",
	"POST /api/v1/service-accounts/{id}/federated-credentials",
	"DELETE /api/v1/service-accounts/{id}/federated-credentials/{credentialId}",
	"POST /api/v1/applications/{id}/secrets",
	"POST /api/v1/signing-keys/rotate",
	"POST /api/v1/saml/certificate/rotate",
	"POST /api/v1/policies",
	"PUT /api/v1/policies/order",
	"PUT /api/v1/policies/{id}",
	"DELETE /api/v1/policies/{id}",
	"PUT /api/v1/authentication-contexts/{id}",
	"DELETE /api/v1/authentication-contexts/{id}",
	"PUT /api/v1/methods/{method}",
	"PATCH /api/v1/settings",
	"POST /api/v1/users/{id}/reset-authentication",
	"POST /api/v1/users/{id}/access-pass",
	"POST /api/v1/users/{id}/identity-proofs",
	"POST /api/v1/sign-ups/{id}/identity-proofs",
	"PUT /api/v1/users/{id}/password",
	"DELETE /api/v1/users/{id}/methods/{methodId}",
	"POST /api/v1/identity-providers",
	"PUT /api/v1/identity-providers/{id}",
	"DELETE /api/v1/identity-providers/{id}",
	"POST /api/v1/identity-providers/{id}/enable",
	"POST /api/v1/identity-providers/{id}/disable",
	"POST /api/v1/certificate-authorities",
	"DELETE /api/v1/certificate-authorities/{id}",
	"PUT /api/v1/kerberos",
	"DELETE /api/v1/kerberos",
	"GET /api/v1/export",
	"POST /api/v1/import",
	"POST /api/v1/approvals/{id}/approve",
	"POST /api/v1/impersonations/{id}/start",
	"GET /api/v1/users/{id}/export",
	"DELETE /api/v1/users/{id}",
	"POST /api/v1/notification-rules",
	"PUT /api/v1/notification-rules/{id}",
	"DELETE /api/v1/notification-rules/{id}",
	"POST /api/v1/compliance-sources",
	"PUT /api/v1/compliance-sources/{id}",
	"DELETE /api/v1/compliance-sources/{id}",
	"POST /api/v1/ldap-directories",
	"PUT /api/v1/ldap-directories/{id}",
	"DELETE /api/v1/ldap-directories/{id}",
	"PUT /api/v1/applications/{id}/hook",
	"DELETE /api/v1/applications/{id}/hook",
	"POST /api/v1/ssh/hosts",
	"POST /api/v1/ssh/hosts/{id}/enrollment-token",
	"POST /api/v1/ssh/hosts/{id}/certificate",
	"PUT /api/v1/ssh/hosts/{id}/host-group",
	"POST /api/v1/ssh/host-groups",
	"PUT /api/v1/ssh/host-groups/{id}",
	"PUT /api/v1/applications/{id}/shared-signals",
	"DELETE /api/v1/applications/{id}/shared-signals",
	"PUT /api/v1/applications/{id}/remote",
	"POST /api/v1/outposts",
	"POST /api/v1/outposts/{id}/enrollment-token",
	"DELETE /api/v1/outposts/{id}",
}

var ownMethodRoutes = []string{
	"POST /api/v1/me/passkeys/begin",
	"POST /api/v1/me/passkeys/finish",
	"POST /api/v1/me/totp/begin",
	"POST /api/v1/me/totp/confirm",
	"POST /api/v1/me/recovery-codes",
	"DELETE /api/v1/me/methods/{id}",
	"DELETE /api/v1/me/identities/{id}",
	"PUT /api/v1/me/security-emails",
	"PUT /api/v1/me/password",
}

type App struct {
	Handler http.Handler
	Metrics http.Handler
	RADIUS  *radius.Server
	Jobs    *jobs.Scheduler
	LDAP    *ldapserver.Server
	st      *store.Store
	ready   atomic.Bool
}

func (a *App) Run(ctx context.Context) {
	var wg sync.WaitGroup
	listening := make(chan struct{})
	wg.Go(func() {
		retry(ctx, "settings changes", func() error { return a.st.WatchSettings(ctx, sync.OnceFunc(func() { close(listening) })) })
	})
	wg.Go(func() {
		retry(ctx, "background jobs", func() error { return a.st.Lead(ctx, a.Jobs.Run) })
	})
	select {
	case <-listening:
		a.ready.Store(true)
		<-ctx.Done()
	case <-ctx.Done():
	}
	a.ready.Store(false)
	wg.Wait()
}

func retry(ctx context.Context, what string, run func() error) {
	for ctx.Err() == nil {
		if err := run(); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, what+" lost the database connection", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func New(cfg config.Config, st *store.Store) (*App, error) {
	authn := &httpx.Auth{Store: st, Public: cfg.PublicURL, Dev: cfg.Dev, Keys: apikeys.Resolver(st), AccessTokens: oidc.AccessTokenResolver(st)}
	scheduler := &jobs.Scheduler{Skip: features.SkipJob(st)}
	httpx.TrustProxies(cfg.TrustedProxies)
	deps := httpx.Deps{Config: cfg, Store: st, Auth: authn, Policy: policy.NewEngine(st), Mailer: mail.New(cfg, st), Jobs: scheduler}
	scheduler.Every("purge expired records", time.Hour, func(ctx context.Context) error { return st.Purge(ctx) })
	scheduler.Every("weekly security digest", time.Hour, func(ctx context.Context) error {
		return mail.SendWeeklyDigest(ctx, deps.Mailer, cfg, st)
	})

	apiMux := http.NewServeMux()
	for _, register := range []func(*http.ServeMux, httpx.Deps) error{auth.Register, api.Register, authz.Register, governance.Register, policy.Register, compliance.Register, proofing.Register, apikeys.Register, provisioning.Register, ldapsync.Register, settings.Register, webhooks.Register, logexport.Register, oidc.Register, sshca.Register, remote.Register, avatars.Register, approval.Register, features.Register, push.Register} {
		if err := register(apiMux, deps); err != nil {
			return nil, err
		}
	}
	apiMux.Handle("GET /api/v1/organization", settings.Organization(deps))
	apiMux.Handle("/api/", httpx.Handle(func(http.ResponseWriter, *http.Request) error {
		return httpx.ErrNoRoute
	}))

	provider, err := oidc.New(deps)
	if err != nil {
		return nil, err
	}

	samlHandler, err := saml.New(deps)
	if err != nil {
		return nil, err
	}
	scimHandler, err := scim.New(deps)
	if err != nil {
		return nil, err
	}

	root := http.NewServeMux()
	root.Handle("/api/", authn.Resolve(authn.KeyScope("api", authn.RateLimit(authn.SameOrigin(authn.RecentSignIn(apiMux, sensitiveRoutes, ownMethodRoutes))))))
	root.Handle("/oauth2/", authn.Resolve(authn.KeyScope("", provider)))
	registration := api.Registration(deps)
	root.Handle("/oauth2/register", registration)
	root.Handle("/oauth2/register/", registration)
	root.Handle("/.well-known/", provider)
	root.HandleFunc("GET /.well-known/apple-app-site-association", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"applinks":{"details":[{"appIDs":["T26SRT9YNZ.gg.scala.halo"],"components":[{"/":"/qr","#":"?*"}]}]}}`))
	})
	root.HandleFunc("GET /.well-known/assetlinks.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"relation":["delegate_permission/common.handle_all_urls"],"target":{"namespace":"android_app","package_name":"gg.scala.halo","sha256_cert_fingerprints":["EC:45:72:BC:CE:9F:61:43:5C:33:CB:D8:82:F4:2C:F1:2C:64:88:03:9D:03:E8:80:62:1C:38:9F:F3:1D:9A:3C"]}}]`))
	})
	root.Handle("/saml/", authn.Resolve(authn.KeyScope("", samlHandler)))
	root.Handle("POST /saml/sp/{id}/acs", samlHandler)
	root.Handle("/scim/", authn.Resolve(authn.KeyScope("scim", scimHandler)))
	root.Handle("/forward-auth/", forwardauth.New(deps))
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := st.Ping(r.Context()); err != nil {
			http.Error(w, "database unreachable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
	directory, err := ldapserver.New(deps)
	if err != nil {
		return nil, err
	}
	app := &App{Handler: httpx.Logging(features.Gate(st, root)), RADIUS: radius.New(deps), Jobs: scheduler, LDAP: directory, st: st}
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if !app.ready.Load() {
			http.Error(w, "starting or stopping", http.StatusServiceUnavailable)
			return
		}
		if err := st.Ping(r.Context()); err != nil {
			http.Error(w, "database unreachable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
	if cfg.MetricsListen != "" || cfg.MetricsToken != "" {
		exporter := metrics.Handler(cfg.MetricsToken, func() []metrics.Gauge {
			pool := st.PoolStat()
			return []metrics.Gauge{
				{Name: "halo_db_pool_acquired_connections", Help: "Database connections in use.", Value: float64(pool.AcquiredConns())},
				{Name: "halo_db_pool_idle_connections", Help: "Idle database connections.", Value: float64(pool.IdleConns())},
				{Name: "halo_db_pool_total_connections", Help: "Open database connections.", Value: float64(pool.TotalConns())},
				{Name: "halo_db_pool_max_connections", Help: "Largest number of database connections the pool opens.", Value: float64(pool.MaxConns())},
			}
		})
		if cfg.MetricsListen != "" {
			app.Metrics = exporter
		} else {
			root.Handle("GET /metrics", exporter)
		}
	}
	return app, nil
}
