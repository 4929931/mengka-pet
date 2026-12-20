package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/autocontrol"
	"qq-pet/backend/internal/config"
)

func TestSwitchAPIRequiresTheBindingOwnerAndDoesNotSaveThePlan(t *testing.T) {
	db := newRefreshTestDB(t)
	if _, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES (1,'owner','unused'),(2,'other','unused');
		UPDATE qq_bindings SET user_id=1 WHERE id=1;
		INSERT INTO sessions(id,user_id,expires_at) VALUES ('owner',1,'2099-01-01T00:00:00Z'),('other',2,'2099-01-01T00:00:00Z');
		INSERT INTO pet_auto_control_configs(qq_binding_id,enabled,auto_coin_bag_self_enabled,school_executed)
		VALUES (1,1,1,7)`); err != nil {
		t.Fatal(err)
	}
	authConfig := config.Config{CookieName: "session"}
	handler := auth.NewService(db, authConfig).RequireUser(autoControlSwitchHandler(db, nil))
	send := func(cookie, body string) int {
		req := httptest.NewRequest(http.MethodPatch, "/api/pets/10001/auto-control/config", strings.NewReader(body))
		req.SetPathValue("qq", "10001")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: authConfig.CookieName, Value: cookie})
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	const closeMain = `{"field":"enabled","enabled":false}`
	if got := send("", closeMain); got != http.StatusUnauthorized {
		t.Fatalf("anonymous received %d", got)
	}
	if got := send("other", closeMain); got < 400 || got >= 500 {
		t.Fatalf("other user received %d", got)
	}
	if got := send("owner", `{"field":"enabled"}`); got != http.StatusBadRequest {
		t.Fatalf("missing boolean received %d", got)
	}
	for _, removed := range []string{"high_frequency_detect_enabled", "auto_claim_gift_enabled", "auto_use_props_enabled"} {
		if got := send("owner", `{"field":"`+removed+`","enabled":true}`); got != http.StatusBadRequest {
			t.Errorf("removed switch %s received %d", removed, got)
		}
	}
	before, err := autocontrol.LoadConfig(context.Background(), db, 1)
	if err != nil || !before.Enabled {
		t.Fatal("a rejected update changed the switch")
	}
	if got := send("owner", closeMain); got != http.StatusOK {
		t.Fatalf("owner received %d", got)
	}
	after, err := autocontrol.LoadConfig(context.Background(), db, 1)
	if err != nil || after.Enabled || !after.AutoCoinBagSelfEnabled || after.SchoolExecuted != 7 {
		t.Fatal("owner's main switch did not close cleanly")
	}
}
