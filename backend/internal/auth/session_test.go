package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/timeutil"
)

func expectAuthResponse(t *testing.T, handler http.Handler, method, path, token, input string, budget time.Duration, wantStatus, wantCode int) json.RawMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(input))
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "test_session", Value: token})
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	var body struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || res.Code != wantStatus || body.Code != wantCode {
		t.Fatalf("%s %s status=%d body=%s, want %d/%d (decode error=%v)", method, path, res.Code, res.Body.String(), wantStatus, wantCode, err)
	}
	if res.Header().Get("Set-Cookie") != "" {
		t.Fatal("session lookup unexpectedly modified the cookie")
	}
	return body.Data
}

func TestSessionRemainsValidWhenReaderPoolIsBusy(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	cfg := config.Load()
	cfg.CookieName = "test_session"
	service := NewService(db, cfg)
	if err := EnsureAdmin(db, "subject", "test-password"); err != nil {
		t.Fatal(err)
	}
	var userID int64
	if err := db.QueryRow("SELECT id FROM users WHERE username = ?", "subject").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	now := timeutil.Current()
	if _, err := service.db.Exec("INSERT INTO sessions (id, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)",
		"valid", userID, now.Add(time.Hour).Format(time.RFC3339), now.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	reached := 0
	protected := service.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		user, ok := UserFromContext(r.Context())
		if !ok || user.ID != userID {
			t.Errorf("handler received wrong user: %+v", user)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	execute := func(wantStatus int, budget time.Duration) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), budget)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/protected", nil)
		req.AddCookie(&http.Cookie{Name: "test_session", Value: "valid"})
		res := httptest.NewRecorder()
		protected.ServeHTTP(res, req)
		if res.Code != wantStatus || res.Header().Get("Set-Cookie") != "" {
			t.Fatalf("protected status=%d, want %d; body=%s", res.Code, wantStatus, res.Body.String())
		}
	}
	execute(http.StatusNoContent, time.Second)
	var held []*sql.Rows
	for range 2 {
		rows, err := service.db.Query("SELECT id FROM users")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { rows.Close() })
		held = append(held, rows)
	}
	execute(http.StatusServiceUnavailable, 35*time.Millisecond)
	routes := service.Routes()
	expectAuthResponse(t, routes, "GET", "/api/auth/me", "valid", "", 35*time.Millisecond, 503, 9002)
	expectAuthResponse(t, routes, "GET", "/api/auth/session", "valid", "", 35*time.Millisecond, 503, 9002)
	expectAuthResponse(t, routes, "POST", "/api/auth/password/change", "valid", `{}`, 35*time.Millisecond, 503, 9002)
	expectAuthResponse(t, routes, "POST", "/api/auth/login", "", `{"username":"subject","password":"anything"}`, 35*time.Millisecond, 503, 9002)
	expectAuthResponse(t, routes, "GET", "/api/auth/me", "", "", time.Second, 401, 1001)
	if data := expectAuthResponse(t, routes, "GET", "/api/auth/session", "", "", time.Second, 200, 0); string(data) != "null" {
		t.Fatalf("guest data=%s", data)
	}
	for _, rows := range held {
		rows.Close()
	}
	execute(http.StatusNoContent, time.Second)
	if reached != 2 {
		t.Fatalf("protected handler invoked %d times", reached)
	}
	data := expectAuthResponse(t, routes, "GET", "/api/auth/session", "valid", "", time.Second, 200, 0)
	var user User
	if err := json.Unmarshal(data, &user); err != nil || user.ID != userID {
		t.Fatalf("recovered session=%s, error=%v", data, err)
	}
	expectAuthResponse(t, routes, "GET", "/api/auth/me", "missing", "", time.Second, 401, 1001)
	expectAuthResponse(t, routes, "POST", "/api/auth/login", "", `{"username":"missing","password":"anything"}`, time.Second, 401, 1002)
}
