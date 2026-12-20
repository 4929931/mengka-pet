package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/autocontrol"
	"qq-pet/backend/internal/config"
)

func TestWelfareAPIRequiresOwnerAndRejectsArbitraryActions(t *testing.T) {

	db := newRefreshTestDB(t)
	if _, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES (1,'owner','unused'),(2,'other','unused');
        UPDATE qq_bindings SET user_id=1 WHERE id=1;
        INSERT INTO sessions(id,user_id,expires_at) VALUES ('owner',1,'2099-01-01T00:00:00Z'),('other',2,'2099-01-01T00:00:00Z');`); err != nil {
		t.Fatal(err)
	}
	service := auth.NewService(db, config.Config{CookieName: "session"})
	handler := service.RequireUser(autoControlWelfareHandler(db, nil))
	request := func(method, cookie, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/pets/10001/auto-control/welfare", strings.NewReader(body))
		req.SetPathValue("qq", "10001")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "session", Value: cookie})
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	const toggle = `{"key":"daily_cookie","enabled":true}`
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		for _, cookie := range []string{"", "other"} {
			if code := request(method, cookie, toggle).Code; code < 400 || code >= 500 {
				t.Fatalf("unauthorized %s: %d", method, code)
			}
		}
	}
	for _, invalid := range []string{
		`{"key":"daily_share"}`, `{"key":"auto_daily_share_enabled","enabled":true}`,
		`{"key":"daily_cookie","enabled":true,"action":"qqpet_claim_ad_gift"}`,
		`{"key":"daily_cookie","enabled":true} {}`, `{"key":"free_milk","enabled":true,"gift_id":"abc"}`,
	} {
		if got := request(http.MethodPatch, "owner", invalid).Code; got != 400 {
			t.Fatalf("invalid %s returned %d", invalid, got)
		}
	}
	for _, step := range []struct {
		method, body string
		enabled      bool
	}{
		{"GET", "", false}, {"PATCH", toggle, true}, {"GET", "", true},
	} {
		res := request(step.method, "owner", step.body)
		var resp struct {
			Data autocontrol.WelfareState `json:"data"`
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &resp) != nil || len(resp.Data.Items) != 16 || resp.Data.Date == "" {
			t.Fatalf("unexpected response %d: %s", res.Code, res.Body.String())
		}
		for _, item := range resp.Data.Items {
			if item.Enabled != (step.enabled && item.Key == "daily_cookie") || item.Name == "" || item.Message == "" ||
				item.LastRunAt != "" || !item.Available && !item.CanCheck && item.Status != "unavailable" {
				t.Fatalf("invalid task %+v", item)
			}
			if !item.Available {
				res := request("PATCH", "owner", `{"key":"`+item.Key+`","enabled":true}`)
				if res.Code != 400 {
					t.Fatalf("unsupported task accepted: %s", item.Key)
				}
			}
		}
	}
}
