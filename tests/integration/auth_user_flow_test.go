//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pawstad/daymark-engine/config"
	"github.com/Pawstad/daymark-engine/internal/middleware"
	"github.com/Pawstad/daymark-engine/internal/modules/auth"
	"github.com/Pawstad/daymark-engine/internal/modules/user"
	"github.com/Pawstad/daymark-engine/internal/platform/cache"
	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	"github.com/Pawstad/daymark-engine/internal/platform/database"
	"github.com/Pawstad/daymark-engine/internal/platform/httpserver"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

var integrationIPCounter atomic.Uint32

func nextTestClientIP() string {
	// Unique per-run/per-test IP prevents stale 15m Redis rate-limit keys from breaking repeat test runs.
	u := uuid.New()
	seq := integrationIPCounter.Add(1)
	return fmt.Sprintf("10.%d.%d.%d:1234", u[0], u[1], (uint32(u[2])+seq)%254+1)
}

type integrationEnv struct {
	pool    *pgxpool.Pool
	redis   *cache.Client
	cfg     *config.Config
	router  http.Handler
	metrics *middleware.RateLimitMetrics
	logBuf  *bytes.Buffer
	testIP  string
}

func setupIntegrationEnv(t *testing.T, redisPortOverride int) *integrationEnv {
	t.Helper()
	ctx := context.Background()

	// Go executes package tests inside tests/integration/; locate root .env (or .env.dev) locally
	// while still honoring CI env vars or an explicit ENV_FILE override.
	if os.Getenv("ENV_FILE") == "" && os.Getenv("DB_PASSWORD") == "" {
		for _, rel := range []string{"../../.env", "../../.env.dev"} {
			if _, err := os.Stat(rel); err == nil {
				t.Setenv("ENV_FILE", filepath.Clean(rel))
				break
			}
		}
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load failed (ensure .env / Docker PG+Redis are running): %v", err)
	}
	cfg.App.Env = "test"
	cfg.Auth.CookieSecure = false

	pool, err := database.NewPool(ctx, cfg.Database)
	if err != nil {
		t.Fatalf("connect postgres failed: %v", err)
	}
	t.Cleanup(pool.Close)

	// Clean auth tables before each integration test.
	if _, err := pool.Exec(ctx, "TRUNCATE TABLE auth_sessions, user_profiles, users CASCADE"); err != nil {
		t.Fatalf("truncate tables failed: %v", err)
	}

	var redisClient *cache.Client
	if redisPortOverride > 0 {
		// Real go-redis client pointed at an unreachable local port so both RateLimitStore
		// (75ms timeout) and SessionCache (Postgres fallback) exercise real socket failures.
		badCfg := cfg.Redis
		badCfg.Host = "127.0.0.1"
		badCfg.Port = redisPortOverride
		redisClient = cache.NewWithoutPing(badCfg)
		t.Cleanup(func() { _ = redisClient.Close() })
	} else {
		redisClient, err = cache.New(ctx, cfg.Redis)
		if err != nil {
			t.Fatalf("connect redis failed: %v", err)
		}
		t.Cleanup(func() { _ = redisClient.Close() })
	}
	rlStore := redisClient
	sessionCache := redisClient
	redisPinger := redisClient

	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))
	clk := clock.NewReal()
	metrics := middleware.NewRateLimitMetrics()

	hasher, err := auth.NewArgon2Hasher(auth.Argon2Params{
		MemoryKiB:      19456,
		Iterations:     2,
		Parallelism:    1,
		SaltLength:     16,
		KeyLength:      32,
		MaxConcurrency: 8,
		AcquireTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewArgon2Hasher failed: %v", err)
	}
	csrfSigner, err := auth.NewCSRFSigner(cfg.Auth.CSRFSecret)
	if err != nil {
		t.Fatalf("NewCSRFSigner failed: %v", err)
	}

	authSvc := auth.NewService(auth.ServiceDeps{
		Repo:   auth.NewPostgresRepository(pool),
		Hasher: hasher,
		CSRF:   csrfSigner,
		Cache:  sessionCache,
		Clock:  clk,
		Logger: log,
		Config: auth.ServiceConfigFromConfig(cfg.Auth),
	})
	authHandler := auth.NewHandler(authSvc, auth.CookieConfig{Secure: false}, log)
	userHandler := user.NewHandler(user.NewService(user.NewPostgresRepository(pool), clk), log)

	router, err := httpserver.NewRouter(httpserver.RouterDeps{
		Config:           cfg,
		Logger:           log,
		DB:               pool,
		Redis:            redisPinger,
		RateLimitStore:   rlStore,
		RateLimitMetrics: metrics,
		Clock:            clk,
		AuthHandler:      authHandler,
		UserHandler:      userHandler,
		SessionVerifier:  httpserver.SessionVerifierAdapter{Service: authSvc},
		CSRFVerifier:     authSvc,
	})
	if err != nil {
		t.Fatalf("NewRouter failed: %v", err)
	}

	return &integrationEnv{
		pool:    pool,
		redis:   redisClient,
		cfg:     cfg,
		router:  router,
		metrics: metrics,
		logBuf:  &logBuf,
		testIP:  nextTestClientIP(),
	}
}

func (e *integrationEnv) doJSON(method, path, body string, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var r io.Reader
	if body != "" {
		r = bytes.NewBufferString(body)
	}
	req := httptest.NewRequest(method, path, r)
	req.RemoteAddr = e.testIP
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	return w
}

func findCookie(t *testing.T, w *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("expected cookie %q in response headers: %v", name, w.Header().Values("Set-Cookie"))
	return nil
}

func TestIntegration_WebFlow_RegisterLoginProfileCSRFTransportAndLogout(t *testing.T) {
	env := setupIntegrationEnv(t, 0)

	// 1. Register web account -> verify confirmed = false directly in Postgres.
	wReg := env.doJSON(http.MethodPost, "/api/v1/auth/register",
		`{"email":"web@daymark.app","password":"strong-password-123","display_name":"Web User","timezone":"UTC","client_type":"web"}`, nil)
	if wReg.Code != http.StatusCreated {
		t.Fatalf("register: expected 201, got %d (%s)", wReg.Code, wReg.Body.String())
	}
	var confirmed bool
	if err := env.pool.QueryRow(context.Background(), `SELECT confirmed FROM users WHERE email = 'web@daymark.app'`).Scan(&confirmed); err != nil {
		t.Fatalf("query users.confirmed failed: %v", err)
	}
	if confirmed {
		t.Fatal("users.confirmed must be FALSE after registration")
	}

	// 2. Immediate login works even while confirmed = false.
	wLogin := env.doJSON(http.MethodPost, "/api/v1/auth/login",
		`{"email":"web@daymark.app","password":"strong-password-123","client_type":"web"}`, nil)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("login: expected 200, got %d (%s)", wLogin.Code, wLogin.Body.String())
	}
	var loginEnv struct {
		Data auth.AuthResponse `json:"data"`
	}
	_ = json.Unmarshal(wLogin.Body.Bytes(), &loginEnv)
	cookie := findCookie(t, wLogin, middleware.SessionCookieName)

	// 3. Transport binding: Web cookie token sent as Bearer MUST fail 401.
	wSwap := env.doJSON(http.MethodGet, "/api/v1/me", "",
		map[string]string{"Authorization": "Bearer " + cookie.Value})
	if wSwap.Code != http.StatusUnauthorized {
		t.Fatalf("web session via Bearer: expected 401, got %d", wSwap.Code)
	}

	// 4. GET /api/v1/me returns email_verified: false.
	wMe := env.doJSON(http.MethodGet, "/api/v1/me", "", nil, cookie)
	if wMe.Code != http.StatusOK || !strings.Contains(wMe.Body.String(), `"email_verified":false`) {
		t.Fatalf("GET /me unexpected: %d %s", wMe.Code, wMe.Body.String())
	}

	// 5. PATCH /api/v1/me fails 403 without CSRF, succeeds 200 with CSRF.
	wNoCSRF := env.doJSON(http.MethodPatch, "/api/v1/me",
		`{"display_name":"Updated","timezone":"Asia/Jakarta"}`, nil, cookie)
	if wNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("PATCH /me without CSRF: expected 403, got %d", wNoCSRF.Code)
	}

	wWithCSRF := env.doJSON(http.MethodPatch, "/api/v1/me",
		`{"display_name":"Updated","timezone":"Asia/Jakarta"}`,
		map[string]string{middleware.CSRFHeaderName: loginEnv.Data.CSRFToken}, cookie)
	if wWithCSRF.Code != http.StatusOK || !strings.Contains(wWithCSRF.Body.String(), `"timezone":"Asia/Jakarta"`) {
		t.Fatalf("PATCH /me with CSRF failed: %d %s", wWithCSRF.Code, wWithCSRF.Body.String())
	}

	// 6. Logout revokes session -> subsequent GET /api/v1/me returns 401.
	wLogout := env.doJSON(http.MethodPost, "/api/v1/auth/logout", "",
		map[string]string{middleware.CSRFHeaderName: loginEnv.Data.CSRFToken}, cookie)
	if wLogout.Code != http.StatusNoContent {
		t.Fatalf("logout: expected 204, got %d", wLogout.Code)
	}
	wAfter := env.doJSON(http.MethodGet, "/api/v1/me", "", nil, cookie)
	if wAfter.Code != http.StatusUnauthorized {
		t.Fatalf("GET /me after logout: expected 401, got %d", wAfter.Code)
	}
}

func TestIntegration_MobileFlow_RefreshRotationAndReuseRevocation(t *testing.T) {
	env := setupIntegrationEnv(t, 0)

	wReg := env.doJSON(http.MethodPost, "/api/v1/auth/register",
		`{"email":"mobile@daymark.app","password":"strong-password-123","client_type":"mobile"}`, nil)
	if wReg.Code != http.StatusCreated {
		t.Fatalf("mobile register failed: %d %s", wReg.Code, wReg.Body.String())
	}
	var regEnv struct {
		Data auth.AuthResponse `json:"data"`
	}
	_ = json.Unmarshal(wReg.Body.Bytes(), &regEnv)

	// Transport binding: Mobile token sent as Cookie MUST fail 401.
	wMobCookie := env.doJSON(http.MethodGet, "/api/v1/me", "", nil,
		&http.Cookie{Name: middleware.SessionCookieName, Value: regEnv.Data.AccessToken})
	if wMobCookie.Code != http.StatusUnauthorized {
		t.Fatalf("mobile session via Cookie: expected 401, got %d", wMobCookie.Code)
	}

	// GET /me via Bearer succeeds.
	wMe := env.doJSON(http.MethodGet, "/api/v1/me", "",
		map[string]string{"Authorization": "Bearer " + regEnv.Data.AccessToken})
	if wMe.Code != http.StatusOK {
		t.Fatalf("mobile GET /me failed: %d", wMe.Code)
	}

	// Rotate tokens via /refresh.
	wRef := env.doJSON(http.MethodPost, "/api/v1/auth/refresh",
		fmt.Sprintf(`{"refresh_token":%q}`, regEnv.Data.RefreshToken), nil)
	if wRef.Code != http.StatusOK {
		t.Fatalf("refresh failed: %d %s", wRef.Code, wRef.Body.String())
	}
	var refEnv struct {
		Data auth.AuthResponse `json:"data"`
	}
	_ = json.Unmarshal(wRef.Body.Bytes(), &refEnv)

	// Replay old refresh token -> revokes entire family -> new access token immediately fails 401.
	wReuse := env.doJSON(http.MethodPost, "/api/v1/auth/refresh",
		fmt.Sprintf(`{"refresh_token":%q}`, regEnv.Data.RefreshToken), nil)
	if wReuse.Code != http.StatusUnauthorized {
		t.Fatalf("replayed refresh token: expected 401, got %d", wReuse.Code)
	}
	wRevoked := env.doJSON(http.MethodGet, "/api/v1/me", "",
		map[string]string{"Authorization": "Bearer " + refEnv.Data.AccessToken})
	if wRevoked.Code != http.StatusUnauthorized {
		t.Fatalf("new access token in compromised family must fail 401, got %d", wRevoked.Code)
	}
}

func TestIntegration_ConcurrentFailedLogins_AtomicLockoutRaceFree(t *testing.T) {
	env := setupIntegrationEnv(t, 0)

	wReg := env.doJSON(http.MethodPost, "/api/v1/auth/register",
		`{"email":"lock@daymark.app","password":"correct-password-1","client_type":"mobile"}`, nil)
	if wReg.Code != http.StatusCreated {
		t.Fatalf("register failed: %d", wReg.Code)
	}

	// 10 concurrent wrong-password attempts from distinct IPs (avoiding per-IP rate limit) test atomic Postgres lockout.
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
				bytes.NewBufferString(`{"email":"lock@daymark.app","password":"wrong-password-1","client_type":"mobile"}`))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = nextTestClientIP()
			env.router.ServeHTTP(httptest.NewRecorder(), req)
		}()
	}
	wg.Wait()

	var attemptCount int
	var lockedUntil *time.Time
	if err := env.pool.QueryRow(context.Background(),
		`SELECT attempt_count, locked_until FROM users WHERE email = 'lock@daymark.app'`).Scan(&attemptCount, &lockedUntil); err != nil {
		t.Fatalf("query lockout state failed: %v", err)
	}
	if attemptCount < 5 || lockedUntil == nil || !lockedUntil.After(time.Now().UTC()) {
		t.Fatalf("expected atomic lockout (>=5 attempts & future locked_until), got count=%d locked_until=%v", attemptCount, lockedUntil)
	}

	// Even with correct password, locked account returns uniform 401.
	wLocked := env.doJSON(http.MethodPost, "/api/v1/auth/login",
		`{"email":"lock@daymark.app","password":"correct-password-1","client_type":"mobile"}`, nil)
	if wLocked.Code != http.StatusUnauthorized || !strings.Contains(wLocked.Body.String(), auth.InvalidCredentialsMessage) {
		t.Fatalf("locked login unexpected response: %d %s", wLocked.Code, wLocked.Body.String())
	}
}

func TestIntegration_RedisDown_FailOpenFallbackAndMetrics(t *testing.T) {
	env := setupIntegrationEnv(t, 63999)

	// 1. Even with Redis down, registering and calling GET /me succeeds via Postgres session fallback.
	wReg := env.doJSON(http.MethodPost, "/api/v1/auth/register",
		`{"email":"fallback@daymark.app","password":"strong-password-1","client_type":"mobile"}`, nil)
	if wReg.Code != http.StatusCreated {
		t.Fatalf("register during Redis outage: expected 201, got %d (%s)", wReg.Code, wReg.Body.String())
	}
	var regEnv struct {
		Data auth.AuthResponse `json:"data"`
	}
	_ = json.Unmarshal(wReg.Body.Bytes(), &regEnv)
	wMe := env.doJSON(http.MethodGet, "/api/v1/me", "",
		map[string]string{"Authorization": "Bearer " + regEnv.Data.AccessToken})
	if wMe.Code != http.StatusOK {
		t.Fatalf("GET /me during Redis outage: expected 200 via Postgres fallback, got %d", wMe.Code)
	}

	// 2. 10 login attempts pass local auth fallback (returning 401, NOT 503); 11th hits 429!
	for i := 1; i <= 11; i++ {
		w := env.doJSON(http.MethodPost, "/api/v1/auth/login",
			`{"email":"nobody@daymark.app","password":"wrong-password","client_type":"mobile"}`, nil)
		if i <= 10 && w.Code != http.StatusUnauthorized {
			t.Fatalf("req #%d during Redis outage: expected 401 fail-open, got %d", i, w.Code)
		}
		if i == 11 && w.Code != http.StatusTooManyRequests {
			t.Fatalf("req #11 during Redis outage: expected 429 from local fallback, got %d", w.Code)
		}
	}

	snap := env.metrics.Snapshot()
	if snap.FailOpenCount == 0 || snap.FallbackRejectedCount == 0 || snap.CircuitOpenCount == 0 {
		t.Fatalf("expected degraded-mode metrics recorded, got %+v", snap)
	}
	if !strings.Contains(env.logBuf.String(), "ratelimit.fail_open") {
		t.Fatalf("expected ratelimit.fail_open structured log: %s", env.logBuf.String())
	}
	if !strings.Contains(env.logBuf.String(), "auth.session_cache_read_failed") {
		t.Fatalf("expected real Redis session-cache error fallback log: %s", env.logBuf.String())
	}
}

func TestIntegration_UniformErrorsAndCrossUserIDOR(t *testing.T) {
	env := setupIntegrationEnv(t, 0)

	wA := env.doJSON(http.MethodPost, "/api/v1/auth/register",
		`{"email":"usera@daymark.app","password":"password-user-a","client_type":"mobile"}`, nil)
	wB := env.doJSON(http.MethodPost, "/api/v1/auth/register",
		`{"email":"userb@daymark.app","password":"password-user-b","client_type":"mobile"}`, nil)
	var aEnv, bEnv struct {
		Data auth.AuthResponse `json:"data"`
	}
	_ = json.Unmarshal(wA.Body.Bytes(), &aEnv)
	_ = json.Unmarshal(wB.Body.Bytes(), &bEnv)

	// User A cannot revoke User B's session.
	wIDOR := env.doJSON(http.MethodDelete, "/api/v1/auth/sessions/"+bEnv.Data.SessionID.String(), "",
		map[string]string{"Authorization": "Bearer " + aEnv.Data.AccessToken})
	if wIDOR.Code != http.StatusNotFound {
		t.Fatalf("IDOR revoke: expected 404, got %d", wIDOR.Code)
	}
	// User B's session remains active.
	wBMe := env.doJSON(http.MethodGet, "/api/v1/me", "",
		map[string]string{"Authorization": "Bearer " + bEnv.Data.AccessToken})
	if wBMe.Code != http.StatusOK {
		t.Fatalf("User B session must stay active after failed IDOR, got %d", wBMe.Code)
	}

	// Uniform unknown-email vs wrong-password 401 response body.
	fixedReqID := uuid.NewString()[:8]
	wUnknown := env.doJSON(http.MethodPost, "/api/v1/auth/login",
		`{"email":"ghost@daymark.app","password":"wrong","client_type":"mobile"}`,
		map[string]string{response.RequestIDHeader: fixedReqID})
	wWrong := env.doJSON(http.MethodPost, "/api/v1/auth/login",
		`{"email":"usera@daymark.app","password":"wrong","client_type":"mobile"}`,
		map[string]string{response.RequestIDHeader: fixedReqID})
	if wUnknown.Code != http.StatusUnauthorized || !bytes.Equal(wUnknown.Body.Bytes(), wWrong.Body.Bytes()) {
		t.Fatalf("expected identical 401 payloads:\nunknown=%s\nwrong=%s", wUnknown.Body.String(), wWrong.Body.String())
	}
}
