package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/mokant"
)

func newOnlineLoginClient(t *testing.T) *mokant.Client {
	t.Helper()
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var auth map[string]any
		if conn.ReadJSON(&auth) != nil || conn.WriteJSON(map[string]any{"type": "auth_ok"}) != nil {
			return
		}
		for {
			var frame struct {
				ID     string `json:"id"`
				Action string `json:"action"`
			}
			if conn.ReadJSON(&frame) != nil {
				return
			}
			bots := []any{map[string]any{"self_id": 10001, "status": 1, "protocol": map[string]any{"id": 1}}}
			if conn.WriteJSON(map[string]any{"type": "action_result", "id": frame.ID, "ok": true, "data": bots}) != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	client := mokant.NewClient(config.Load(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	client.Configure(host, port, "test-only")
	client.Start(context.Background())
	t.Cleanup(client.Stop)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if status, _, err := client.BotStatusForQQ(ctx, 10001); err == nil && status == 1 {
			return client
		}
		select {
		case <-ctx.Done():
			t.Fatal("local login framework not ready")
		case <-ticker.C:
		}
	}
}

func TestAlreadyOnlineLoginKeepsAutomationOff(t *testing.T) {
	db := newRefreshTestDB(t)
	if _, err := db.Exec(`INSERT INTO users (id,username,password_hash) VALUES (1,'tester','unused');
		UPDATE qq_bindings SET user_id=1,auto_reconnect_blocked=1 WHERE id=1;
		INSERT INTO pet_auto_control_configs (qq_binding_id,enabled) VALUES (1,0)`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result := performAccountLogin(ctx, db, newOnlineLoginClient(t), nil, 10001, "10001", 1)
	if !result.Done() {
		t.Fatalf("already online result: %+v", result)
	}
	var enabled, blocked int
	if err := db.QueryRow(`SELECT c.enabled,q.auto_reconnect_blocked FROM qq_bindings q
		JOIN pet_auto_control_configs c ON q.id=c.qq_binding_id`).Scan(&enabled, &blocked); err != nil {
		t.Fatal(err)
	}
	if enabled != 0 || blocked != 0 {
		t.Fatalf("login changed the switch or did not clear reconnect block: enabled=%d blocked=%d", enabled, blocked)
	}
}

func TestOnlineEventPreservesDisabledSwitchAndManualOffline(t *testing.T) {
	db := newRefreshTestDB(t)
	if _, err := db.Exec(`INSERT INTO pet_auto_control_configs (qq_binding_id,enabled) VALUES (1,0);
		UPDATE qq_bindings SET auto_reconnect_blocked=1 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	restoreQQOnline(context.Background(), db, nil, 10001)
	var enabled, blocked int
	if err := db.QueryRow(`SELECT c.enabled,q.auto_reconnect_blocked FROM qq_bindings q
		JOIN pet_auto_control_configs c ON q.id=c.qq_binding_id`).Scan(&enabled, &blocked); err != nil {
		t.Fatal(err)
	}
	if enabled != 0 || blocked != 0 {
		t.Fatalf("online event changed user switch or failed to clear block")
	}
	if _, err := db.Exec(`UPDATE qq_bindings SET manual_offline=1,auto_reconnect_blocked=1 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	restoreQQOnline(context.Background(), db, nil, 10001)
	if err := db.QueryRow(`SELECT auto_reconnect_blocked FROM qq_bindings`).Scan(&blocked); err != nil {
		t.Fatal(err)
	}
	if blocked != 1 {
		t.Fatal("late online event overrode manual offline")
	}
}

func TestAutoReconnectRespectsManualOfflineBlockAndExpiry(t *testing.T) {
	for _, test := range []struct {
		name, values string
		want         bool
	}{
		{"eligible", `manual_offline=0,auto_reconnect_blocked=0,service_expires_at=NULL`, true},
		{"manual", `manual_offline=1,auto_reconnect_blocked=0`, false},
		{"blocked", `manual_offline=0,auto_reconnect_blocked=1`, false},
		{"legacy expiry does not block reconnect", `manual_offline=0,auto_reconnect_blocked=0,service_expires_at='2020-01-01T00:00:00+08:00'`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := newRefreshTestDB(t)
			if _, err := db.Exec(`INSERT INTO users (id,username,password_hash) VALUES (1,'tester','unused');
				UPDATE qq_bindings SET user_id=1,` + test.values + ` WHERE id=1`); err != nil {
				t.Fatal(err)
			}
			_, eligible := autoReconnectEligible(context.Background(), db, "10001")
			if eligible != test.want {
				t.Fatalf("eligible=%v", eligible)
			}
		})
	}
}

func TestMissingOrQRStatusOnlyResponseIsNotLoginSuccess(t *testing.T) {
	for _, raw := range []string{`{}`, `{"status":"waiting"}`, `{"status":"confirmed","status_code":1}`, `null`, `not json`} {
		if result := decodeMokantLoginResult(json.RawMessage(raw)); result.Done() {
			t.Fatalf("invented login success for %s", raw)
		}
		if result := decodeQRLoginResult(json.RawMessage(raw)); result.Done() {
			t.Fatalf("QR confirmation treated as online: %s", raw)
		}
	}
	if result := decodeQRLoginResult(json.RawMessage(`{"code":0,"next":"identity","status":"confirmed"}`)); result.Next != "identity" {
		t.Fatalf("QR dropped next challenge: %+v", result)
	}
	if result := decodeSMSLoginResult(json.RawMessage(`{"code":0,"result":{"state":2}}`)); result.Done() {
		t.Fatal("SMS pending state treated as login success")
	}
	if result := decodeSMSLoginResult(json.RawMessage(`{"code":0,"next":"slider","result":{"state":1}}`)); result.Next != "slider" {
		t.Fatal("SMS next challenge was discarded")
	}
	if result := decodeMokantLoginResult(json.RawMessage(`{"code":0,"next":"done"}`)); !result.Done() {
		t.Fatal("explicit login success rejected")
	}
}

func TestSecurityTimeoutDoesNotAuthorizeStartingAnotherSession(t *testing.T) {
	for _, err := range []error{context.DeadlineExceeded, mokant.ErrConnectionLost, errors.New("network timeout"),
		&mokant.ActionError{Message: "verification rejected"}} {
		if securitySessionRejected(err) {
			t.Fatalf("ambiguous error authorized a fresh login: %v", err)
		}
	}
	if !securitySessionRejected(&mokant.ActionError{Message: "当前账号已离线"}) {
		t.Fatal("explicit expired session was not recognized")
	}
}
