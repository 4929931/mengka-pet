package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/timeutil"
)

type batchTestClient struct {
	*refreshTestClient
	cache map[int64]int
	mu    sync.Mutex
	calls []int64
	fail  bool
}

func (c *batchTestClient) CachedBotStatus(qq int64) (int, time.Time, bool) {
	status, ok := c.cache[qq]
	return status, time.Now(), ok
}

func (c *batchTestClient) GetFriendList(ctx context.Context, qq int64) (json.RawMessage, error) {
	c.mu.Lock()
	c.calls = append(c.calls, qq)
	c.mu.Unlock()
	if c.fail {
		return nil, errors.New("code=135080")
	}
	return c.refreshTestClient.GetFriendList(ctx, qq)
}

func setupBatchDB(t *testing.T) database.Store {
	t.Helper()
	db := newRefreshTestDB(t)
	_, err := db.Exec(`INSERT INTO users(id,username,password_hash,role) VALUES
		(1,'administrator','unused','admin'),(2,'owner','unused','user');
		UPDATE qq_bindings SET user_id=2 WHERE id=1;
		INSERT INTO qq_bindings(id,qq_number,user_id,manual_offline,service_expires_at) VALUES
		(2,'10002',2,0,NULL),(3,'10003',2,0,NULL),(4,'10004',2,0,NULL),
		(5,'10005',2,1,NULL),(6,'10006',2,0,'2025-01-01T00:00:00+08:00'),(7,'10007',2,0,NULL);
		INSERT INTO pet_auto_control_configs(qq_binding_id,auto_poke_enabled) VALUES (1,1),(2,1),(3,1),(5,1),(6,1),(7,0);
		INSERT INTO pet_auto_pk_configs(qq_binding_id,enabled) VALUES (4,1);`)
	if err != nil {
		t.Fatal(err)
	}
	now := timeutil.Current()
	for id, token := range map[int]string{1: "admin-session", 2: "user-session"} {
		if _, err := db.Exec("INSERT INTO sessions (id,user_id,expires_at) VALUES (?,?,?)", token, id, now.Add(time.Hour).Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func batchStatusUntil(t *testing.T, service *friendRefreshBatch, state string) *friendBatchStatus {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if now := service.snapshot(); now != nil && now.State == state {
			return now
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("batch did not reach %s: %+v", state, service.snapshot())
	return nil
}

func TestSitewideFriendBatchUsesAdminAndOnlyOnlineActiveAccounts(t *testing.T) {
	db := setupBatchDB(t)
	job, err := claimFriendRefresh(t.Context(), db, 2, "seed manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := friendlibrary.PublishManual(job.ctx, db, 2, job.token, []friendlibrary.Entry{{FriendQQ: "29999"}}, "saved"); err != nil {
		job.close()
		t.Fatal(err)
	}
	job.close()
	client := &batchTestClient{refreshTestClient: &refreshTestClient{list: refreshTestList(1)},
		cache: map[int64]int{10001: 1, 10002: 1, 10004: 1, 10005: 1, 10006: 1, 10007: 1}}
	service := newFriendRefreshBatch(db, client)
	service.gap = time.Millisecond
	authService := auth.NewService(db, config.Config{CookieName: "test_session"})
	api := chi.NewRouter()
	api.With(authService.RequireAdmin).Get(friendBatchPath+"/preview", service.preview)
	api.With(authService.RequireAdmin).Post(friendBatchPath, service.start)
	send := func(method, path, body, session string, want int, dest any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if session != "" {
			req.AddCookie(&http.Cookie{Name: "test_session", Value: session})
		}
		out := httptest.NewRecorder()
		api.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("status=%d want=%d body=%s", out.Code, want, out.Body.String())
		}
		if dest != nil {
			var envelope struct{ Data json.RawMessage }
			if err := json.Unmarshal(out.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(envelope.Data, dest); err != nil {
				t.Fatal(err)
			}
		}
	}
	var preview friendBatchPreview
	send("GET", friendBatchPath+"/preview", "", "user-session", 403, nil)
	send("POST", friendBatchPath, "{}", "", 401, nil)
	send("GET", friendBatchPath+"/preview", "", "admin-session", 200, &preview)
	if preview.Total != 4 || preview.Missing != 3 || preview.Unknown != 1 || preview.Token == "" {
		t.Fatalf("preview=%+v", preview)
	}
	input := `{"token":"` + preview.Token + `"}`
	send("POST", friendBatchPath, input, "user-session", 403, nil)
	send("POST", friendBatchPath, input, "admin-session", 202, nil)
	send("POST", friendBatchPath, input, "admin-session", 202, nil)
	result := batchStatusUntil(t, service, "completed")
	if result.Published != 4 || result.Failed != 0 || result.Skipped != 0 {
		t.Fatalf("result=%+v", result)
	}
	client.mu.Lock()
	calls := append([]int64(nil), client.calls...)
	client.mu.Unlock()
	if !reflect.DeepEqual(calls, []int64{10001, 10004, 10006, 10002}) {
		t.Fatalf("the batch must visit each target once, missing library first: %v", calls)
	}
	lib, err := friendlibrary.Load(t.Context(), db, 2)
	if err != nil || len(lib.Friends) != 2 || lib.Friends[1].FriendQQ != "29999" {
		t.Fatalf("merging the refreshed library did not preserve the old friend: %+v, %v", lib, err)
	}
}

func TestSitewideFriendBatchStopsAfterRepeatedGamePressure(t *testing.T) {
	db := setupBatchDB(t)
	client := &batchTestClient{refreshTestClient: &refreshTestClient{}, fail: true,
		cache: map[int64]int{10001: 1, 10002: 1, 10003: 1, 10004: 1}}
	service := newFriendRefreshBatch(db, client)
	service.gap = time.Millisecond
	targets, err := service.plan(context.Background())
	if err != nil || targets.Total != 4 || targets.Unknown != 1 {
		t.Fatalf("targets=%+v error=%v", targets, err)
	}
	service.status = &friendBatchStatus{State: "running", Total: targets.Total}
	service.run(service.status, targets.targets)
	if status := service.snapshot(); status.State != "paused" || status.Published != 0 || status.Failed != 3 || len(client.calls) != 3 {
		t.Fatalf("did not pause after three limited accounts: %+v calls=%v", status, client.calls)
	}
}

func TestSitewideFriendBatchStopsWithoutReplayingUnknownPublication(t *testing.T) {
	db := setupBatchDB(t)
	if _, err := db.Exec(`CREATE TRIGGER block_refresh_result BEFORE UPDATE OF status ON qq_friend_refresh_states
		WHEN NEW.qq_binding_id=1 AND NEW.status IN ('completed','failed')
		BEGIN SELECT RAISE(ABORT, 'simulate storage failure'); END`); err != nil {
		t.Fatal(err)
	}
	client := &batchTestClient{refreshTestClient: &refreshTestClient{list: refreshTestList(1)},
		cache: map[int64]int{10001: 1, 10002: 1}}
	service := newFriendRefreshBatch(db, client)
	targets, err := service.plan(t.Context())
	if err != nil || targets.Total != 2 || targets.Unknown != 3 {
		t.Fatalf("targets=%+v error=%v", targets, err)
	}
	service.status = &friendBatchStatus{State: "running", Total: targets.Total}
	service.run(service.status, targets.targets)
	if status := service.snapshot(); status.State != "paused" || status.Published != 0 || len(client.calls) != 1 || client.calls[0] != 10001 {
		t.Fatalf("ambiguous state must pause without retry or next account: %+v calls=%v", status, client.calls)
	}
	if lib, err := friendlibrary.Load(t.Context(), db, 1); err != nil || lib.Initialized {
		t.Fatalf("the failed transaction published an inconsistent library: %+v, %v", lib, err)
	}
}
