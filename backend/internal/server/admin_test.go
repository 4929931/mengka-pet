package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"log/slog"
	"os"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
)

func TestAdminEndpointsAndPermissions(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{CookieName: "admin_test_session", SessionHours: 1, LoginLimit: 20, LoginWindowSec: 60}
	if err := auth.EnsureAdmin(db, "admin", "adminpass123"); err != nil {
		t.Fatal(err)
	}
	adminPassword, _ := json.Marshal(map[string]string{"username": "admin", "password": "adminpass123"})
	if _, err := db.Exec("INSERT INTO users (username, password_hash) VALUES (?, ?)", "normal", "not-a-login-hash"); err != nil {
		t.Fatal(err)
	}
	router := NewRouter(db, cfg, slog.New(slog.NewTextHandler(os.Stdout, nil)))

	request := func(method, path string, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	if response := request(http.MethodGet, "/api/admin/qq-accounts/binding-users", "", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized returned %d", response.Code)
	}

	login := request(http.MethodPost, "/api/auth/login", string(adminPassword), nil)
	if login.Code != http.StatusOK {
		t.Fatalf("admin login returned %d: %s", login.Code, login.Body.String())
	}
	adminCookie := login.Result().Cookies()[0]
	const bindingUsers = "/api/admin/qq-accounts/binding-users"
	response := request(http.MethodGet, bindingUsers, "", adminCookie)
	if response.Code != http.StatusOK {
		t.Fatalf("binding users returned %d: %s", response.Code, response.Body.String())
	}
	var usersResponse struct {
		Data []struct {
			ID       int64
			Username string
		}
	}
	if err := json.NewDecoder(response.Body).Decode(&usersResponse); err != nil {
		t.Fatal(err)
	}
	if len(usersResponse.Data) != 2 || usersResponse.Data[0].Username != "admin" || usersResponse.Data[1].Username != "normal" {
		t.Fatalf("unexpected binding users: %+v", usersResponse.Data)
	}
	for _, path := range []string{"/api/admin/users", "/api/admin/audit-logs", "/api/admin/settings", "/api/admin/qq-plans", "/api/admin/internal-pets"} {
		if response := request(http.MethodGet, path, "", adminCookie); response.Code != http.StatusNotFound {
			t.Errorf("removed endpoint %s returned %d", path, response.Code)
		}
	}
}
