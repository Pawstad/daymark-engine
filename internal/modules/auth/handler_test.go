package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Pawstad/daymark-engine/internal/middleware"
	"github.com/Pawstad/daymark-engine/internal/shared/response"
)

type serviceSessionAdapter struct {
	svc *Service
}

func (a serviceSessionAdapter) VerifySession(ctx context.Context, rawToken string) (middleware.AuthenticatedUser, error) {
	v, err := a.svc.VerifySession(ctx, rawToken)
	if err != nil {
		return middleware.AuthenticatedUser{}, err
	}
	return middleware.AuthenticatedUser{
		UserID:     v.UserID,
		SessionID:  v.SessionID,
		FamilyID:   v.FamilyID,
		ClientType: string(v.ClientType),
	}, nil
}

func newAuthHandlerTestRouter(t *testing.T, cookieCfg CookieConfig) (*gin.Engine, *authServiceFixture) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	fx := newTestAuthService(t, fastTestArgon2Params())
	h := NewHandler(fx.svc, cookieCfg, nil)
	authMW := middleware.Authenticate(serviceSessionAdapter{fx.svc}, fx.svc, nil)

	r := gin.New()
	r.Use(middleware.RequestID())
	r.POST("/api/v1/auth/register", h.Register)
	r.POST("/api/v1/auth/login", h.Login)
	r.POST("/api/v1/auth/refresh", h.Refresh)
	r.POST("/api/v1/auth/logout", authMW, h.Logout)
	r.POST("/api/v1/auth/logout-all", authMW, h.LogoutAll)
	r.GET("/api/v1/auth/sessions", authMW, h.ListSessions)
	r.DELETE("/api/v1/auth/sessions/:sessionId", authMW, func(c *gin.Context) {
		h.RevokeSession(c, c.Param("sessionId"))
	})
	return r, fx
}

func TestAuthHandler_WebCookieAndMobileTokenResponses(t *testing.T) {
	r, _ := newAuthHandlerTestRouter(t, CookieConfig{Secure: true, Domain: ""})

	// 1. Web register sets HttpOnly, Secure, SameSite=Lax cookie, Cache-Control: no-store, and returns csrf_token only.
	wWeb := httptest.NewRecorder()
	reqWeb := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register",
		bytes.NewBufferString(`{"email":"web@daymark.app","password":"strong-password-1","client_type":"web"}`))
	reqWeb.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wWeb, reqWeb)

	if wWeb.Code != http.StatusCreated {
		t.Fatalf("web register: expected 201, got %d (%s)", wWeb.Code, wWeb.Body.String())
	}
	if wWeb.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("web register: expected Cache-Control=no-store, got %q", wWeb.Header().Get("Cache-Control"))
	}
	setCookie := wWeb.Header().Get("Set-Cookie")
	for _, attr := range []string{"daymark_session=", "HttpOnly", "Secure", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(setCookie, attr) {
			t.Fatalf("Set-Cookie missing %q: %q", attr, setCookie)
		}
	}
	var webEnv struct {
		Data AuthResponse `json:"data"`
	}
	if err := json.Unmarshal(wWeb.Body.Bytes(), &webEnv); err != nil {
		t.Fatalf("unmarshal web register: %v", err)
	}
	if webEnv.Data.CSRFToken == "" || webEnv.Data.AccessToken != "" || webEnv.Data.RefreshToken != "" {
		t.Fatalf("web response must expose csrf_token only (no access/refresh tokens): %+v", webEnv.Data)
	}

	var sessionCookie *http.Cookie
	for _, c := range wWeb.Result().Cookies() {
		if c.Name == middleware.SessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("expected daymark_session cookie")
	}

	// 2. Hardened Task 5 transport check: Web cookie token sent as Bearer MUST return 401.
	reqSwap := httptest.NewRequest(http.MethodGet, "/api/v1/auth/sessions", nil)
	reqSwap.Header.Set("Authorization", "Bearer "+sessionCookie.Value)
	wSwap := httptest.NewRecorder()
	r.ServeHTTP(wSwap, reqSwap)
	if wSwap.Code != http.StatusUnauthorized {
		t.Fatalf("web token sent via Bearer: expected 401, got %d", wSwap.Code)
	}

	// 3. Web logout clears daymark_session cookie (Max-Age=0).
	reqLogout := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	reqLogout.AddCookie(sessionCookie)
	reqLogout.Header.Set(middleware.CSRFHeaderName, webEnv.Data.CSRFToken)
	wLogout := httptest.NewRecorder()
	r.ServeHTTP(wLogout, reqLogout)

	if wLogout.Code != http.StatusNoContent {
		t.Fatalf("web logout: expected 204, got %d (%s)", wLogout.Code, wLogout.Body.String())
	}
	if !strings.Contains(wLogout.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("expected cleared cookie on web logout, got %q", wLogout.Header().Get("Set-Cookie"))
	}

	// 4. Mobile register returns access_token + refresh_token, Cache-Control: no-store, and NO cookies.
	wMob := httptest.NewRecorder()
	reqMob := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register",
		bytes.NewBufferString(`{"email":"mob@daymark.app","password":"strong-password-1","client_type":"mobile"}`))
	reqMob.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wMob, reqMob)

	if wMob.Code != http.StatusCreated {
		t.Fatalf("mobile register: expected 201, got %d (%s)", wMob.Code, wMob.Body.String())
	}
	if wMob.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("mobile register: expected Cache-Control=no-store, got %q", wMob.Header().Get("Cache-Control"))
	}
	if wMob.Header().Get("Set-Cookie") != "" {
		t.Fatalf("mobile register must not set cookie, got %q", wMob.Header().Get("Set-Cookie"))
	}
	var mobEnv struct {
		Data AuthResponse `json:"data"`
	}
	if err := json.Unmarshal(wMob.Body.Bytes(), &mobEnv); err != nil {
		t.Fatalf("unmarshal mobile register: %v", err)
	}
	if mobEnv.Data.AccessToken == "" || mobEnv.Data.RefreshToken == "" || mobEnv.Data.CSRFToken != "" {
		t.Fatalf("mobile response must return access+refresh tokens without csrf: %+v", mobEnv.Data)
	}

	// Mobile token sent as Cookie MUST return 401.
	reqMobCookie := httptest.NewRequest(http.MethodGet, "/api/v1/auth/sessions", nil)
	reqMobCookie.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: mobEnv.Data.AccessToken})
	wMobCookie := httptest.NewRecorder()
	r.ServeHTTP(wMobCookie, reqMobCookie)
	if wMobCookie.Code != http.StatusUnauthorized {
		t.Fatalf("mobile token sent via Cookie: expected 401, got %d", wMobCookie.Code)
	}
}

func TestAuthHandler_RefreshSessionsRevokeAndLogoutAll(t *testing.T) {
	r, _ := newAuthHandlerTestRouter(t, CookieConfig{})

	postJSON := func(path, body, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	wRegA := postJSON("/api/v1/auth/register", `{"email":"a@daymark.app","password":"strong-password-1","client_type":"mobile"}`, "")
	wLoginA2 := postJSON("/api/v1/auth/login", `{"email":"a@daymark.app","password":"strong-password-1","client_type":"mobile"}`, "")
	wRegB := postJSON("/api/v1/auth/register", `{"email":"b@daymark.app","password":"strong-password-2","client_type":"mobile"}`, "")

	var a1, a2, b1 struct{ Data AuthResponse `json:"data"` }
	_ = json.Unmarshal(wRegA.Body.Bytes(), &a1)
	_ = json.Unmarshal(wLoginA2.Body.Bytes(), &a2)
	_ = json.Unmarshal(wRegB.Body.Bytes(), &b1)

	// 1. Refresh rotates mobile token pair.
	wRef := postJSON("/api/v1/auth/refresh", fmt.Sprintf(`{"refresh_token":%q}`, a1.Data.RefreshToken), "")
	if wRef.Code != http.StatusOK || wRef.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("refresh failed: code=%d cache=%q body=%s", wRef.Code, wRef.Header().Get("Cache-Control"), wRef.Body.String())
	}
	var a1Rot struct{ Data AuthResponse `json:"data"` }
	_ = json.Unmarshal(wRef.Body.Bytes(), &a1Rot)

	// 2. GET /sessions lists both active sessions for User A, marks is_current, never leaks hashes.
	reqList := httptest.NewRequest(http.MethodGet, "/api/v1/auth/sessions", nil)
	reqList.Header.Set("Authorization", "Bearer "+a1Rot.Data.AccessToken)
	wList := httptest.NewRecorder()
	r.ServeHTTP(wList, reqList)
	if wList.Code != http.StatusOK || wList.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("list sessions: expected 200+no-store, got %d (%s)", wList.Code, wList.Body.String())
	}
	if strings.Contains(wList.Body.String(), "token_hash") {
		t.Fatalf("list sessions leaked token_hash: %s", wList.Body.String())
	}
	var listEnv struct {
		Data []SessionItemResponse `json:"data"`
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &listEnv); err != nil {
		t.Fatalf("unmarshal sessions: %v", err)
	}
	if len(listEnv.Data) != 2 {
		t.Fatalf("expected 2 active sessions, got %d", len(listEnv.Data))
	}

	// 3. DELETE /sessions/:sessionId rejects invalid UUID (400), blocks cross-user IDOR (404), revokes own session (204).
	deleteSession := func(id, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/auth/sessions/"+id, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if w := deleteSession("not-a-uuid", a1Rot.Data.AccessToken); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid UUID revoke: expected 400, got %d", w.Code)
	}
	if w := deleteSession(b1.Data.SessionID.String(), a1Rot.Data.AccessToken); w.Code != http.StatusNotFound {
		t.Fatalf("cross-user IDOR revoke: expected 404, got %d", w.Code)
	}
	if w := deleteSession(a2.Data.SessionID.String(), a1Rot.Data.AccessToken); w.Code != http.StatusNoContent {
		t.Fatalf("own session revoke: expected 204, got %d", w.Code)
	}

	// 4. POST /logout-all revokes remaining sessions -> subsequent GET /sessions returns 401.
	wLogoutAll := postJSON("/api/v1/auth/logout-all", "", a1Rot.Data.AccessToken)
	if wLogoutAll.Code != http.StatusNoContent {
		t.Fatalf("logout-all: expected 204, got %d", wLogoutAll.Code)
	}
	reqAfter := httptest.NewRequest(http.MethodGet, "/api/v1/auth/sessions", nil)
	reqAfter.Header.Set("Authorization", "Bearer "+a1Rot.Data.AccessToken)
	wAfter := httptest.NewRecorder()
	r.ServeHTTP(wAfter, reqAfter)
	if wAfter.Code != http.StatusUnauthorized {
		t.Fatalf("sessions after logout-all: expected 401, got %d", wAfter.Code)
	}
}

func TestAuthHandler_Login_UnknownEmailAndWrongPasswordByteIdentical(t *testing.T) {
	r, _ := newAuthHandlerTestRouter(t, CookieConfig{})

	reqReg := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register",
		bytes.NewBufferString(`{"email":"real@daymark.app","password":"valid-password-1","client_type":"mobile"}`))
	reqReg.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(httptest.NewRecorder(), reqReg)

	callLogin := func(payload string) (int, []byte) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(response.RequestIDHeader, "fixed-req-id")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.Bytes()
	}

	codeUnknown, bodyUnknown := callLogin(`{"email":"nobody@daymark.app","password":"wrong-password","client_type":"mobile"}`)
	codeWrongPw, bodyWrongPw := callLogin(`{"email":"real@daymark.app","password":"wrong-password","client_type":"mobile"}`)

	if codeUnknown != http.StatusUnauthorized || codeWrongPw != http.StatusUnauthorized {
		t.Fatalf("expected both 401, got unknown=%d wrongPw=%d", codeUnknown, codeWrongPw)
	}
	if !bytes.Equal(bodyUnknown, bodyWrongPw) {
		t.Fatalf("expected byte-identical 401 bodies:\nunknown: %s\nwrongPw: %s", bodyUnknown, bodyWrongPw)
	}
}
