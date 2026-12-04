package httpx

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"halo/internal/metrics"
	"halo/internal/secret"
	"halo/internal/store"
)

type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	return e.Code + ": " + e.Message
}

func Fail(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

var (
	ErrUnauthenticated = Fail(http.StatusUnauthorized, "ERR_UNAUTHENTICATED", "Sign in to continue. Your session may have expired.")
	ErrForbidden       = Fail(http.StatusForbidden, "ERR_FORBIDDEN", "Your role does not allow this change. Ask a global administrator for access.")
	ErrCrossSite       = Fail(http.StatusForbidden, "ERR_CROSS_SITE", "This request did not come from Halo, so it was blocked. Reload the page and try again.")
	ErrBadJSON         = Fail(http.StatusBadRequest, "ERR_INVALID_JSON", "The request body is not valid JSON.")
	ErrImpersonating   = Fail(http.StatusForbidden, "ERR_IMPERSONATING", "You are impersonating someone, so you can only look. End the impersonation to make changes or open applications as yourself.")
	ErrReauthRequired  = Fail(http.StatusUnauthorized, "ERR_REAUTH_REQUIRED", "Confirm it's you to make this change.")
	ErrNoReauthMethod  = Fail(http.StatusForbidden, "ERR_REAUTH_UNAVAILABLE", "This change needs you to confirm it's you with a passkey, security key or authenticator app. Add one on your account's Security page, then try again.")
	ErrNoRoute         = Fail(http.StatusNotFound, "ERR_NO_ROUTE", "This API route does not exist. Check the path and method.")
)

func NotFound(what string) *Error {
	return Fail(http.StatusNotFound, "ERR_NOT_FOUND", what+" was not found. It may have been deleted.")
}

func Invalid(message string) *Error {
	return Fail(http.StatusUnprocessableEntity, "ERR_INVALID", message)
}

type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

func Handle(fn HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			e := Problem(r, err)
			JSON(w, e.Status, map[string]any{"error": e})
		}
	}
}

func Problem(r *http.Request, err error) *Error {
	var e *Error
	switch {
	case errors.As(err, &e):
		return e
	case errors.Is(err, store.ErrNotFound):
		return NotFound("The item")
	case errors.Is(err, store.ErrConflict):
		return Fail(http.StatusConflict, "ERR_CONFLICT", "Something with the same name or address already exists.")
	}
	slog.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	return Fail(http.StatusInternalServerError, "ERR_INTERNAL", "Halo could not complete the request. Try again; if it keeps failing, check the server log.")
}

func JSON(w http.ResponseWriter, status int, body any) error {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(body)
}

func Decode(r *http.Request, dst any) error {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err != nil {
		return ErrBadJSON
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return Fail(http.StatusBadRequest, "ERR_UNKNOWN_FIELD", "Halo does not recognise the field "+field+". Check the field names against the API reference.")
		}
		return ErrBadJSON
	}
	return nil
}

var trustedProxies atomic.Pointer[[]*net.IPNet]

func TrustProxies(cidrs []string) {
	nets := []*net.IPNet{}
	for _, cidr := range cidrs {
		if _, n, err := net.ParseCIDR(cidr); err == nil {
			nets = append(nets, n)
		}
	}
	trustedProxies.Store(&nets)
}

func trusted(ip net.IP) bool {
	nets := trustedProxies.Load()
	return ip != nil && nets != nil && slices.ContainsFunc(*nets, func(n *net.IPNet) bool { return n.Contains(ip) })
}

func peer(r *http.Request) string {
	client, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return client
}

func ProxyHeader(r *http.Request, header string) string {
	values := r.Header.Values(header)
	if header == "" || len(values) != 1 || !trusted(net.ParseIP(peer(r))) {
		return ""
	}
	return values[0]
}

func ClientIP(r *http.Request) string {
	client := peer(r)
	if !trusted(net.ParseIP(client)) {
		return client
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(hops[i]))
		if ip == nil {
			break
		}
		client = ip.String()
		if !trusted(ip) {
			break
		}
	}
	return client
}

func ValidIssuer(issuer string, dev bool) bool {
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
	return u.Scheme == "https" || u.Scheme == "http" && local && dev
}

type contextKey int

const (
	userKey contextKey = iota
	sessionKey
	deviceKey
	apiKeyKey
	routeKey
	bearerKey
)

const (
	SessionCookie = "halo_session"
	DeviceCookie  = "halo_device"
)

type KeyResolver func(ctx context.Context, token string) (store.User, store.ResolvedKey, error)

type AccessTokenResolver func(ctx context.Context, token string) (store.User, store.OIDCToken, error)

type Auth struct {
	Store        *store.Store
	Public       *url.URL
	Dev          bool
	Keys         KeyResolver
	AccessTokens AccessTokenResolver
}

func (a *Auth) Resolve(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		device := ""
		if c, err := r.Cookie(DeviceCookie); err == nil && len(c.Value) >= 32 {
			device = c.Value
		} else {
			device = secret.Token(32)
			http.SetCookie(w, &http.Cookie{Name: DeviceCookie, Value: device, Path: "/", HttpOnly: true, Secure: !a.Dev, SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(2 * 365 * 24 * time.Hour)})
		}
		r = r.WithContext(context.WithValue(r.Context(), deviceKey, device))
		cookie, err := r.Cookie(SessionCookie)
		if err == nil && cookie.Value != "" {
			sess, err := a.Store.SessionByToken(r.Context(), cookie.Value)
			if err == nil && (!sess.AppOnly || appOnlyAllows(r.URL.Path)) {
				user, err := a.Store.GetUser(r.Context(), sess.UserID)
				if err == nil && user.Status != "suspended" && user.Status != "deprovisioned" && a.Store.ImpersonationValid(r.Context(), sess, user) {
					ctx := context.WithValue(r.Context(), userKey, user)
					ctx = context.WithValue(ctx, sessionKey, sess)
					r = r.WithContext(ctx)
				}
			}
		}
		if _, signedIn := CurrentUser(r); !signedIn && a.Keys != nil {
			if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && strings.HasPrefix(token, "hlk_") && !personalRoute(r.URL.Path) {
				user, key, err := a.Keys(r.Context(), token)
				if err == nil && user.Status == "active" {
					ctx := context.WithValue(r.Context(), userKey, user)
					r = r.WithContext(context.WithValue(ctx, apiKeyKey, key))
				}
			}
		}
		if _, signedIn := CurrentUser(r); !signedIn && a.AccessTokens != nil && (strings.HasPrefix(r.URL.Path, "/api/v1/me/") || r.Method == http.MethodGet && r.URL.Path == "/api/v1/me") {
			if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && token != "" && !strings.HasPrefix(token, "hlk_") {
				if user, t, err := a.AccessTokens(r.Context(), token); err == nil && user.Status == "active" {
					r = r.WithContext(context.WithValue(context.WithValue(r.Context(), userKey, user), bearerKey, t))
				}
			}
		}
		if sess, ok := CurrentSession(r); ok && sess.ImpersonationID != "" && !impersonationAllows(r, sess.ImpersonationID) {
			Handle(func(http.ResponseWriter, *http.Request) error { return ErrImpersonating })(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func impersonationAllows(r *http.Request, impersonationID string) bool {
	path := r.URL.Path
	switch r.Method {
	case http.MethodPost:
		return path == "/api/v1/impersonations/"+impersonationID+"/end"
	case http.MethodGet, http.MethodHead:
		return path == "/api/v1/me" || path == "/api/v1/organization" || strings.HasPrefix(path, "/api/v1/me/") ||
			strings.HasPrefix(path, "/api/v1/") && (strings.HasSuffix(path, "/avatar") || strings.HasSuffix(path, "/logo"))
	}
	return false
}

func personalRoute(path string) bool {
	return strings.HasPrefix(path, "/api/v1/me/") || path == "/api/v1/me" || strings.HasPrefix(path, "/api/v1/auth/")
}

func (a *Auth) KeyScope(scope string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if scopes, viaKey := KeyScopes(r); viaKey && !slices.Contains(scopes, scope) {
			ctx := context.WithValue(r.Context(), userKey, nil)
			r = r.WithContext(context.WithValue(ctx, apiKeyKey, nil))
		}
		next.ServeHTTP(w, r)
	})
}

func KeyScopes(r *http.Request) ([]string, bool) {
	key, ok := r.Context().Value(apiKeyKey).(store.ResolvedKey)
	return key.Scopes, ok
}

const (
	sessionRateLimit = 1200
	scimRateLimit    = 3000
	bulkRateLimit    = 20
)

func (a *Auth) Throttle(w http.ResponseWriter, r *http.Request, scope string) *Error {
	subject, limit, who := "", sessionRateLimit, "session"
	if key, viaKey := r.Context().Value(apiKeyKey).(store.ResolvedKey); viaKey {
		subject, limit, who = key.ID, key.RateLimit, "API key"
		if scope == "scim" {
			limit = scimRateLimit
		}
	} else if sess, ok := CurrentSession(r); ok {
		subject = sess.ID
	}
	if subject == "" {
		return nil
	}
	if scope == "bulk" {
		limit = bulkRateLimit
	}
	return a.Limit(w, r, subject, scope, limit, who)
}

func (a *Auth) Limit(w http.ResponseWriter, r *http.Request, subject, scope string, limit int, who string) *Error {
	n, reset, err := a.Store.CountRequest(r.Context(), subject, scope, limit, time.Minute)
	if err != nil {
		return nil
	}
	wait := max(int(math.Ceil(time.Until(reset).Seconds())), 1)
	w.Header().Set("RateLimit-Policy", fmt.Sprintf(`"%s";q=%d;w=60`, scope, limit))
	w.Header().Set("RateLimit", fmt.Sprintf(`"%s";r=%d;t=%d`, scope, max(limit-n, 0), wait))
	if n <= limit {
		return nil
	}
	metrics.RateLimited.Inc(scope)
	w.Header().Set("Retry-After", strconv.Itoa(wait))
	return Fail(http.StatusTooManyRequests, "ERR_RATE_LIMITED", fmt.Sprintf("This %s sent more than %d requests this minute. Wait for the next minute, then try again.", who, limit))
}

func (a *Auth) RateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if e := a.Throttle(w, r, "api"); e != nil {
			Handle(func(http.ResponseWriter, *http.Request) error { return e })(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func RequireRecentSignIn(r *http.Request, st *store.Store) error {
	if _, viaKey := KeyScopes(r); viaKey {
		return nil
	}
	u, ok := CurrentUser(r)
	if !ok {
		return nil
	}
	settings, err := st.Settings(r.Context())
	if err != nil {
		return err
	}
	if sess, ok := CurrentSession(r); ok && time.Since(sess.StrongSignInAt()) < settings.ReauthWindow() {
		return nil
	}
	if !u.CanReauthenticate() {
		return ErrNoReauthMethod
	}
	return ErrReauthRequired
}

func (a *Auth) RecentSignIn(mux *http.ServeMux, sensitive, ownMethods []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		if route, ok := r.Context().Value(routeKey).(*string); ok {
			*route = pattern
		}
		u, _ := CurrentUser(r)
		if _, browser := CurrentSession(r); slices.Contains(ownMethods, pattern) && !browser {
			Handle(func(http.ResponseWriter, *http.Request) error { return ErrUnauthenticated })(w, r)
			return
		}
		if slices.Contains(sensitive, pattern) || slices.Contains(ownMethods, pattern) && u.CanReauthenticate() {
			if err := RequireRecentSignIn(r, a.Store); err != nil {
				Handle(func(http.ResponseWriter, *http.Request) error { return err })(w, r)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *Auth) SetSession(w http.ResponseWriter, token string) {
	settings, err := a.Store.Settings(context.Background())
	if err != nil {
		settings = store.DefaultSettings
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   !a.Dev,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(settings.SessionLifetime()),
	})
}

func (a *Auth) ClearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: !a.Dev, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

func (a *Auth) SameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		site := r.Header.Get("Sec-Fetch-Site")
		allowed := site == "same-origin" || site == "none"
		if site == "" {
			origin := r.Header.Get("Origin")
			allowed = origin == "" || origin == a.Public.Scheme+"://"+a.Public.Host
		}
		if !allowed {
			Handle(func(http.ResponseWriter, *http.Request) error { return ErrCrossSite })(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func DeviceToken(r *http.Request) string {
	device, _ := r.Context().Value(deviceKey).(string)
	return device
}

func CurrentUser(r *http.Request) (store.User, bool) {
	u, ok := r.Context().Value(userKey).(store.User)
	return u, ok
}

func WithUser(ctx context.Context, u store.User) context.Context {
	return context.WithValue(context.WithValue(ctx, userKey, u), sessionKey, nil)
}

func CurrentSession(r *http.Request) (store.Session, bool) {
	s, ok := r.Context().Value(sessionKey).(store.Session)
	return s, ok
}

func BearerToken(r *http.Request) (store.OIDCToken, bool) {
	t, ok := r.Context().Value(bearerKey).(store.OIDCToken)
	return t, ok
}

func RequireUser(r *http.Request) (store.User, store.Session, error) {
	u, ok := CurrentUser(r)
	if !ok {
		return store.User{}, store.Session{}, ErrUnauthenticated
	}
	s, _ := CurrentSession(r)
	return u, s, nil
}

func RequireMobile(r *http.Request) (store.User, string, error) {
	u, _, err := RequireUser(r)
	if err != nil {
		return u, "", err
	}
	t, ok := BearerToken(r)
	if !ok || t.ClientID != store.MobileClientID {
		return u, "", Fail(http.StatusForbidden, "ERR_MOBILE_ONLY", "This works only in the Halo app on a phone or tablet. Sign in to the Halo app there and try again.")
	}
	if t.SessionID == nil {
		return u, "", Fail(http.StatusForbidden, "ERR_MOBILE_ONLY", "This Halo app sign-in has no session. Sign out of the Halo app and sign in again.")
	}
	return u, *t.SessionID, nil
}

func RequireRole(r *http.Request, roles ...string) (store.User, error) {
	u, _, err := RequireUser(r)
	if err != nil {
		return store.User{}, err
	}
	if u.HasRole("global_admin") || u.HasRole(roles...) {
		return u, nil
	}
	return store.User{}, ErrForbidden
}

func Logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		route := new(string)
		r = r.WithContext(context.WithValue(r.Context(), routeKey, route))
		defer func() {
			if v := recover(); v != nil {
				slog.ErrorContext(r.Context(), "panic", "path", r.URL.Path, "panic", v)
				if rec.status == http.StatusOK {
					Handle(func(http.ResponseWriter, *http.Request) error { return errors.New("panic") })(rec, r)
				}
			}
			elapsed := time.Since(started)
			slog.InfoContext(r.Context(), "http", "method", r.Method, "path", r.URL.Path, "status", rec.status, "duration", elapsed.Round(time.Millisecond))
			pattern := cmp.Or(*route, r.Pattern, "unmatched")
			metrics.HTTPRequests.Inc(pattern, strconv.Itoa(rec.status))
			metrics.HTTPDuration.Observe(elapsed.Seconds(), pattern)
		}()
		next.ServeHTTP(rec, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func (s *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	s.status = http.StatusSwitchingProtocols
	return http.NewResponseController(s.ResponseWriter).Hijack()
}
