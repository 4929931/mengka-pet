package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
)

func TestParseMokantProtocolsKeepsTabletOrderAndRequiresExplicitPhone(t *testing.T) {
	data := json.RawMessage(`{"data":[{"id":0,"name":"Phone"},{"name":"missing ID"},{"id":4,"name":"Pad B"},{"id":2,"name":"Linux"},{"id":1,"name":"Pad A"},{"id":0,"name":"duplicate"},{"id":0.5}]}`)
	want := []qqAccountOption{{ID: 4, Name: "Pad B"}, {ID: 1, Name: "Pad A"}, {ID: 0, Name: "Phone"}}
	if got := parseMokantProtocols(data); !reflect.DeepEqual(got, want) {
		t.Fatalf("options = %+v, want %+v", got, want)
	}
	withoutPhone := json.RawMessage(`[{"id":1},{"id":null},{"id":"0"},{"name":"missing ID"}]`)
	if optionContains(parseMokantProtocols(withoutPhone), mokant.ProtocolAndroidPhone) {
		t.Fatal("a missing or malformed ID must not expose the phone protocol")
	}
}

type qqProtocolTestFrame struct {
	ID     string         `json:"id"`
	Action string         `json:"action"`
	Params map[string]any `json:"params"`
}

const (
	testPadProtocol           = `{"id":1,"platform":"Android","type":"Pad","state":true}`
	testPhoneProtocol         = `{"id":0,"platform":"Android","type":"Phone","state":true}`
	testDisabledPhoneProtocol = `{"id":0,"platform":"Android","type":"Phone","state":false}`
	testPhoneAndPadProtocols  = `[` + testPhoneProtocol + `,` + testPadProtocol + `]`
)

func newQQProtocolTestDB(t *testing.T) database.Store {
	t.Helper()
	return newRefreshTestDB(t)
}

func newQQProtocolTestClient(t *testing.T, protocols, bots string) (*mokant.Client, <-chan qqProtocolTestFrame) {
	t.Helper()
	actions := make(chan qqProtocolTestFrame, 16)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var authFrame map[string]any
		if conn.ReadJSON(&authFrame) != nil || conn.WriteJSON(map[string]any{"type": "auth_ok"}) != nil {
			return
		}
		for {
			var frame qqProtocolTestFrame
			if conn.ReadJSON(&frame) != nil {
				return
			}
			var data string
			switch frame.Action {
			case "get_protocol_list":
				data = protocols
			case "get_device_profile_list":
				if conn.WriteJSON(map[string]any{"type": "action_result", "id": frame.ID, "ok": false, "message": "API_REMOVED"}) != nil {
					return
				}
				actions <- frame
				continue
			case "add_account":
				actions <- frame
				data = `{"code":0,"device_profile_id":42}`
			case "get_bot_list":
				data = bots
			default:
				actions <- frame
				data = `{"code":0}`
			}
			if conn.WriteJSON(map[string]any{"type": "action_result", "id": frame.ID, "ok": true, "data": json.RawMessage(data)}) != nil {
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
	client.Configure(host, port, "local-test-only")
	client.Start(context.Background())
	t.Cleanup(client.Stop)
	deadline := time.Now().Add(3 * time.Second)
	for !client.Status().Connected {
		if time.Now().After(deadline) {
			t.Fatal("local test framework did not connect")
		}
		time.Sleep(time.Millisecond)
	}
	return client, actions
}

func TestQQAccountUpdatePhoneProtocol(t *testing.T) {
	for _, tt := range []struct {
		name, protocols, bot, input string
		status, oldID, newID        int
	}{
		{"tablet to phone", testPhoneAndPadProtocols, `,"protocol":{"id":1}`, `,"protocol_id":0`, 200, 1, 0},
		{"phone to tablet despite stale binding", testPhoneAndPadProtocols, `,"protocol":{"id":0}`, `,"protocol_id":1`, 200, 0, 1},
		{"missing framework protocol falls back to binding", testPhoneAndPadProtocols, ``, `,"protocol_id":0`, 200, 1, 0},
		{"phone unavailable", `[` + testPadProtocol + `]`, `,"protocol":{"id":1}`, `,"protocol_id":0`, 400, 0, 0},
		{"wrapped but disabled phone", `{"items":[` + testPadProtocol + `,` + testDisabledPhoneProtocol + `]}`, `,"protocol":{"id":1}`, `,"protocol_id":0`, 400, 0, 0},
		{"protocol omitted", testPhoneAndPadProtocols, `,"protocol":{"id":1}`, ``, 400, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := newQQProtocolTestDB(t)
			if _, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES(1,'owner','test');
				UPDATE qq_bindings SET user_id=1, protocol_id=1 WHERE id=1;
				INSERT INTO sessions(id,user_id,expires_at) VALUES('protocol-test',1,?)`,
				time.Now().Add(time.Hour).Format(time.RFC3339)); err != nil {
				t.Fatal(err)
			}
			client, actions := newQQProtocolTestClient(t, tt.protocols, `[{"self_id":10001,"status":1`+tt.bot+`}]`)
			cfg := config.Load()
			cfg.CookieName = "phone-protocol-test"
			handler := auth.NewService(db, cfg).RequireUser(qqAccountUpdateHandler(db, client))
			req := httptest.NewRequest(http.MethodPatch, "/api/qq/account/10001", strings.NewReader(`{"password":"fake","device_profile_id":1`+tt.input+`}`))
			req.SetPathValue("qq", "10001")
			req.AddCookie(&http.Cookie{Name: cfg.CookieName, Value: "protocol-test"})
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.status, rec.Body)
			}
			var frames []qqProtocolTestFrame
			for len(actions) > 0 {
				frames = append(frames, <-actions)
			}
			if tt.status != http.StatusOK {
				if len(frames) != 0 {
					t.Fatalf("rejected update sent actions: %v", frames)
				}
				return
			}
			if len(frames) != 2 || frames[0].Action != "offline_account" || frames[1].Action != "update_account" ||
				frames[0].Params["protocol_id"] != float64(tt.oldID) || frames[1].Params["protocol_id"] != float64(tt.oldID) ||
				frames[1].Params["new_protocol_id"] != float64(tt.newID) || frames[1].Params["device_profile_id"] != nil {
				t.Fatalf("unexpected update actions: %v", frames)
			}
			var savedProtocol int
			if err := db.QueryRow(`SELECT protocol_id FROM qq_bindings WHERE id=1`).Scan(&savedProtocol); err != nil || savedProtocol != tt.newID {
				t.Fatalf("saved protocol = %d, expected %d: %v", savedProtocol, tt.newID, err)
			}
		})
	}
}

func TestQQAccountOptionsAndAddAcceptExplicitPhone(t *testing.T) {
	db := newQQProtocolTestDB(t)
	if _, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES(1,'owner','test');
		INSERT INTO wallets(user_id,coins) VALUES(1,100);
		INSERT INTO qq_plans(id,name,price,service_days,status) VALUES(701,'fixture',10,30,'active');
		INSERT INTO sessions(id,user_id,expires_at) VALUES('protocol-test',1,?)`,
		time.Now().Add(time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	client, actions := newQQProtocolTestClient(t, testPhoneAndPadProtocols, `[]`)
	cfg := config.Load()
	cfg.CookieName = "phone-protocol-test"
	service := auth.NewService(db, cfg)
	send := func(method, path, body string, handler http.Handler) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: cfg.CookieName, Value: "protocol-test"})
		rec := httptest.NewRecorder()
		service.RequireUser(handler).ServeHTTP(rec, req)
		return rec
	}
	options := send(http.MethodGet, "/api/qq/account/options", "", qqAccountOptionsHandler(client))
	var payload struct {
		Data struct{ Protocols []qqAccountOption }
	}
	if err := json.Unmarshal(options.Body.Bytes(), &payload); err != nil || options.Code != http.StatusOK ||
		len(payload.Data.Protocols) != 2 || payload.Data.Protocols[0].ID != 1 || payload.Data.Protocols[1].ID != 0 {
		t.Fatalf("unexpected protocol options: status %d, %s (%v)", options.Code, options.Body, err)
	}
	const addPath = "/api/qq/account/add"
	const request = `{"qq_number":"10002","password":"local-test"`
	omitted := send(http.MethodPost, addPath, request+`}`, qqAccountAddHandler(db, client))
	if omitted.Code != http.StatusBadRequest || len(actions) != 0 {
		t.Fatalf("missing protocol did not reject before registration: %d %s", omitted.Code, omitted.Body)
	}
	added := send(http.MethodPost, addPath, request+`,"protocol_id":0,"nt":0}`, qqAccountAddHandler(db, client))
	if added.Code != http.StatusOK {
		t.Fatalf("explicit phone protocol rejected: %d %s", added.Code, added.Body)
	}
	if len(actions) != 1 {
		t.Fatalf("expected one action, got %d", len(actions))
	}
	if frame := <-actions; frame.Action != "add_account" || frame.Params["protocol_id"] != float64(0) || frame.Params["nt"] != float64(0) || frame.Params["device_profile_id"] != nil {
		t.Fatalf("unexpected register action: %+v", frame)
	}
	var protocol, device, nt int
	if err := db.QueryRow(`SELECT protocol_id, device_profile_id, nt FROM qq_bindings WHERE qq_number='10002'`).Scan(&protocol, &device, &nt); err != nil || protocol != 0 || device != 42 || nt != 0 {
		t.Fatalf("saved protocol = %d, device = %d, nt = %d: %v", protocol, device, nt, err)
	}
}

func TestAccountShowsLivePadWithoutChangingBinding(t *testing.T) {
	bots, ok := parseMokantBots([]byte(`[{"self_id":12345,"status":0,"protocol":{"id":1,"type":"Pad","version":"9.3.75"}},{"self_id":12345,"status":1,"protocol":{"id":6,"type":"Pad","version":"9.3.90"}}]`))
	if !ok {
		t.Fatal("invalid bot data")
	}
	item := qqAccountItem{QQNumber: "12345", ProtocolID: 1, ProtocolName: protocolName(1)}
	applyAccountBot(&item, bots)
	if item.ProtocolID != 1 || item.ProtocolName != "平板 9.3.90" || item.Status != 1 {
		t.Fatalf("unexpected display: %+v", item)
	}
	if !optionContains(parseMokantProtocols([]byte(`[{"id":6,"name":"Pad"}]`)), 6) || effectiveProtocolID(6) != 6 {
		t.Fatal("missing pad protocol 6")
	}
}
