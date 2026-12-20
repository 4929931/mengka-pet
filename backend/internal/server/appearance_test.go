package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
)

func TestAppearanceRoutes(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}

	router := NewRouter(db, config.Config{CookieName: "session"}, slog.Default())
	read := func(want string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/appearance", nil)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("GET appearance got %d: %s", res.Code, res.Body)
		}
		var result struct{ Data json.RawMessage }
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil || string(result.Data) != want {
			t.Fatalf("GET appearance got %s, want %s, err=%v", result.Data, want, err)
		}
	}

	const defaults = `{"accent":"#3678ed","radius":10,"font_size":15,"content_width":1440,"compact":false,"dark_sidebar":false}`
	const saved = `{"accent":"#000000","radius":0,"font_size":13,"content_width":1120,"compact":true,"dark_sidebar":false}`
	read(defaults)
	if _, err := db.Exec(`INSERT INTO system_settings(setting_key, setting_value) VALUES ('appearance', ?)
		ON CONFLICT(setting_key) DO UPDATE SET setting_value=excluded.setting_value`, saved); err != nil {
		t.Fatal(err)
	}
	read(saved)
	if _, err := db.Exec(`UPDATE system_settings SET setting_value='invalid' WHERE setting_key='appearance'`); err != nil {
		t.Fatal(err)
	}
	read(defaults)
	req := httptest.NewRequest(http.MethodPut, "/api/admin/appearance", nil)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusNotFound {
		t.Fatalf("removed appearance update returned %d", res.Code)
	}
}
