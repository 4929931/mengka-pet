package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
)

type refreshTestClient struct {
	mokant.API
	list    json.RawMessage
	inspect func(context.Context, string) (string, bool, bool, json.RawMessage, error)
}

func (c *refreshTestClient) ListRelationFriends(context.Context, int64) ([]mokant.RelationFriend, error) {
	return []mokant.RelationFriend{}, nil
}

func (c *refreshTestClient) BotStatusForQQ(context.Context, int64) (int, int64, error) {
	return 1, 1, nil
}

func (c *refreshTestClient) GetFriendList(ctx context.Context, _ int64) (json.RawMessage, error) {
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 90*time.Second {
		return nil, errors.New("missing bounded list deadline")
	}
	return c.list, nil
}

func (c *refreshTestClient) InspectFriendPet(ctx context.Context, _ int64, friend string) (string, bool, bool, json.RawMessage, error) {
	if c.inspect != nil {
		return c.inspect(ctx, friend)
	}
	return "pet-" + friend, true, true, json.RawMessage(`{}`), nil
}

func newRefreshTestDB(t *testing.T) database.Store {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "refresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO qq_bindings (id,qq_number) VALUES (1,'10001')`); err != nil {
		t.Fatal(err)
	}
	return db
}

func claimRefreshFixture(t *testing.T, db database.Store) *friendRefreshJob {
	t.Helper()
	job, err := claimFriendRefresh(context.Background(), db, 1, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(job.close)
	return job
}

func refreshTestList(count int) json.RawMessage {
	friends := make([]any, 0, count)
	for i := 1; i <= count; i++ {
		friends = append(friends, map[string]any{"user_id": fmt.Sprintf("200%04d", i), "nickname": "friend"})
	}
	raw, _ := json.Marshal(map[string]any{"data": map[string]any{"friends": friends, "total_count": count}})
	return raw
}

func TestFriendRefreshClaimIsAtomic(t *testing.T) {
	db := newRefreshTestDB(t)
	var claimed atomic.Int32
	var wg sync.WaitGroup
	jobs := make(chan *friendRefreshJob, 30)
	errs := make(chan error, 30)
	for range 30 {
		wg.Go(func() {
			job, err := claimFriendRefresh(context.Background(), db, 1, "test")
			if err == nil {
				claimed.Add(1)
				jobs <- job
			} else if !errors.Is(err, errFriendRefreshBusy) {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(jobs)
	close(errs)
	for job := range jobs {
		defer job.close()
	}
	for err := range errs {
		t.Fatal(err)
	}
	if claimed.Load() != 1 {
		t.Fatalf("%d concurrent jobs acquired same binding", claimed.Load())
	}
}

func TestFriendRefreshValidatesShapeAndReturnedCount(t *testing.T) {
	for _, test := range []struct {
		raw string
		ok  bool
	}{
		{`{"data":{"friends":[],"total_count":0}}`, true},
		{`{"data":{"friends":[{"user_id":"2000001"}],"total_count":1}}`, true},
		{`{"data":{"friends":[{"user_id":"2000001"}],"total_count":2}}`, false},
		{`{"data":{"friends":[{"nickname":"missing id"}],"total_count":1}}`, false},
		{`{"data":{"friends":[{"user_id":2000001.5}],"total_count":1}}`, false},
		{`{"data":{}}`, false},
		{`not json`, false},
	} {
		t.Run(test.raw, func(t *testing.T) {
			_, err := decodeFriendListSnapshot([]byte(test.raw))
			if (err == nil) != test.ok {
				t.Fatalf("unexpected decode error: %v", err)
			}
		})
	}
}

func TestFriendRefreshSavesFourHundredAndReportsSeparateCounts(t *testing.T) {
	db := newRefreshTestDB(t)
	job := claimRefreshFixture(t, db)
	snapshot, err := decodeFriendListSnapshot(refreshTestList(400))
	if err != nil {
		t.Fatal(err)
	}
	if err := saveFriendListSnapshot(job.ctx, db, 1, snapshot); err != nil {
		t.Fatal(err)
	}
	var received, saved, count int
	if err := db.QueryRow(`SELECT received_count,saved_count,stored_count FROM qq_friend_refresh_states`).Scan(&received, &saved, &count); err != nil {
		t.Fatal(err)
	}
	if received != 400 || saved != 400 || count != 400 {
		t.Fatalf("received=%d saved=%d stored=%d", received, saved, count)
	}
}

func TestFriendRefreshRollsBackOnAnyFriendWriteFailure(t *testing.T) {
	db := newRefreshTestDB(t)
	job := claimRefreshFixture(t, db)
	if _, err := db.Exec(`INSERT INTO qq_friends (qq_binding_id,friend_qq,nickname) VALUES (1,'99999','original');
		CREATE TRIGGER fail_one_friend BEFORE INSERT ON qq_friends WHEN NEW.friend_qq='2000002'
		BEGIN SELECT RAISE(ABORT,'injected friend insert failure'); END`); err != nil {
		t.Fatal(err)
	}
	refreshFriends(job.ctx, db, &refreshTestClient{list: refreshTestList(3)}, 1, 10001)
	var count, saved int
	var status string
	if err := db.QueryRow(`SELECT COUNT(*) FROM qq_friends`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT status,saved_count FROM qq_friend_refresh_states`).Scan(&status, &saved); err != nil {
		t.Fatal(err)
	}
	if count != 1 || status != "failed" || saved != 0 {
		t.Fatalf("partial write accepted: rows=%d status=%s saved=%d", count, status, saved)
	}
}

func TestFriendRefreshRejectsMalformedSnapshotBeforeAnyWrite(t *testing.T) {
	for _, raw := range []string{`{"data":{}}`, `{"data":{"friends":[{"user_id":"2000001"}],"total_count":2}}`} {
		t.Run(raw, func(t *testing.T) {
			db := newRefreshTestDB(t)
			job := claimRefreshFixture(t, db)
			refreshFriends(job.ctx, db, &refreshTestClient{list: json.RawMessage(raw)}, 1, 10001)
			var count int
			var status string
			if err := db.QueryRow(`SELECT COUNT(*) FROM qq_friends`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow(`SELECT status FROM qq_friend_refresh_states`).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if count != 0 || status != "failed" {
				t.Fatalf("invalid snapshot accepted: count=%d status=%s", count, status)
			}
		})
	}
}

func TestFriendRefreshPreservesCachedFriendsOnEmptyOrShrunkenList(t *testing.T) {
	for _, count := range []int{0, 1} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			db := newRefreshTestDB(t)
			job := claimRefreshFixture(t, db)
			snapshot, _ := decodeFriendListSnapshot(refreshTestList(20))
			if err := saveFriendListSnapshot(job.ctx, db, 1, snapshot); err != nil {
				t.Fatal(err)
			}
			snapshot, _ = decodeFriendListSnapshot(refreshTestList(count))
			if err := saveFriendListSnapshot(job.ctx, db, 1, snapshot); err != nil {
				t.Fatal(err)
			}
			var stored, missing int
			if err := db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(missing_count),0) FROM qq_friends`).Scan(&stored, &missing); err != nil || stored != 20 || missing != 0 {
				t.Fatalf("cached friends deleted or marked missing: stored=%d missing=%d err=%v", stored, missing, err)
			}
		})
	}
}

func TestExpiredFriendRefreshCannotWriteOrFinishNewJob(t *testing.T) {
	db := newRefreshTestDB(t)
	old := claimRefreshFixture(t, db)
	if err := expireFriendRefresh(context.Background(), db, 1, old.token); err != nil {
		t.Fatal(err)
	}
	select {
	case <-old.ctx.Done():
	default:
		t.Fatal("expired job context was not cancelled")
	}
	fresh := claimRefreshFixture(t, db)
	snapshot, _ := decodeFriendListSnapshot(refreshTestList(3))
	if err := saveFriendListSnapshot(context.WithoutCancel(old.ctx), db, 1, snapshot); !errors.Is(err, errFriendRefreshObsolete) {
		t.Fatalf("old token still allowed writes: %v", err)
	}
	finishFriendRefresh(old.ctx, db, 1, "completed", "stale result", "")
	var token, status string
	if err := db.QueryRow(`SELECT job_token,status FROM qq_friend_refresh_states`).Scan(&token, &status); err != nil {
		t.Fatal(err)
	}
	if token != fresh.token || status != "running" {
		t.Fatalf("new job was overwritten: token=%s status=%s", token, status)
	}
}

func TestFriendRefreshTimeoutCancelsInFlightProbe(t *testing.T) {
	db := newRefreshTestDB(t)
	job := claimRefreshFixture(t, db)
	probing := make(chan struct{})
	client := &refreshTestClient{list: refreshTestList(1), inspect: func(ctx context.Context, _ string) (string, bool, bool, json.RawMessage, error) {
		close(probing)
		<-ctx.Done()
		return "", false, false, nil, ctx.Err()
	}}
	ended := make(chan struct{})
	go func() {
		refreshFriends(job.ctx, db, client, 1, 10001)
		close(ended)
	}()
	select {
	case <-probing:
	case <-time.After(3 * time.Second):
		t.Fatal("probe never started")
	}
	if err := expireFriendRefresh(context.Background(), db, 1, job.token); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled refresh kept running")
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM qq_friends`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("completed list save was lost: count=%d err=%v", count, err)
	}
}

func TestFriendRefreshProbeFailureBacksOffWithoutErasingPetFlag(t *testing.T) {
	db := newRefreshTestDB(t)
	job := claimRefreshFixture(t, db)
	if _, err := db.Exec(`INSERT INTO qq_friends (qq_binding_id,friend_qq,has_pet) VALUES (1,'2000001',1)`); err != nil {
		t.Fatal(err)
	}
	var calls int
	client := &refreshTestClient{inspect: func(context.Context, string) (string, bool, bool, json.RawMessage, error) {
		calls++
		return "", false, false, nil, errors.New("temporary error")
	}}
	for range 2 {
		_, _, _ = probeFriendForRefresh(job.ctx, db, client, 1, 10001, "2000001")
	}
	var hasPet int
	var checkedAt string
	if err := db.QueryRow(`SELECT has_pet,pet_checked_at FROM qq_friends`).Scan(&hasPet, &checkedAt); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || hasPet != 1 || checkedAt != "" {
		t.Fatalf("temporary failure corrupted cache or retried immediately: calls=%d hasPet=%d checked=%q", calls, hasPet, checkedAt)
	}
}

func TestFriendRefreshDuplicateRowsDoNotInflateSavedCount(t *testing.T) {
	db := newRefreshTestDB(t)
	job := claimRefreshFixture(t, db)
	snapshot, err := decodeFriendListSnapshot([]byte(`{"data":{"friends":[{"user_id":"2000001"},{"user_id":"2000001"}],"total_count":2}}`))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.received != 2 || snapshot.duplicates != 1 || len(snapshot.items) != 1 {
		t.Fatalf("unexpected duplicate metadata: %+v", snapshot)
	}
	if err := saveFriendListSnapshot(job.ctx, db, 1, snapshot); err != nil {
		t.Fatal(err)
	}
}

func TestFilterFriendsSavesOnlyConfirmedProbeAndReleasesDB(t *testing.T) {
	db := newRefreshTestDB(t)
	job := claimRefreshFixture(t, db)
	if _, err := db.Exec(`INSERT INTO qq_friends (qq_binding_id,friend_qq,has_pet) VALUES (1,'2000001',1)`); err != nil {
		t.Fatal(err)
	}
	filterPetFriends(job.ctx, db, &refreshTestClient{}, 1, 10001)
	var pet, status, message string
	if err := db.QueryRow(`SELECT pet_id FROM qq_friends`).Scan(&pet); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT status,message FROM qq_friend_refresh_states`).Scan(&status, &message); err != nil {
		t.Fatal(err)
	}
	if pet == "" || status != "completed" || !strings.Contains(message, "确认 1 位") {
		t.Fatalf("filter did not complete: pet=%q status=%s message=%s", pet, status, message)
	}
}

type rankRefreshFixture struct{ refreshTestClient }

func (*rankRefreshFixture) ListPetLevelFriends(context.Context, int64) ([]mokant.PetRankFriend, error) {
	return []mokant.PetRankFriend{{QQ: "10001", PetID: "self"}, {QQ: "20002", PetID: "pet2"}}, nil
}
func TestRankFriendRefresh(t *testing.T) {
	db := newRefreshTestDB(t)
	job := claimRefreshFixture(t, db)
	if _, err := db.Exec("INSERT INTO qq_friends(qq_binding_id,friend_qq,nickname) VALUES(1,'20002','friend'),(1,'30003','old')"); err != nil {
		t.Fatal(err)
	}
	refreshFriends(job.ctx, db, &rankRefreshFixture{}, 1, 10001)
	var status, detail string
	if err := db.QueryRow("SELECT status,error FROM qq_friend_refresh_states WHERE qq_binding_id=1").Scan(&status, &detail); err != nil || status != "completed" {
		t.Fatal(status, detail, err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM qq_friends WHERE qq_binding_id=1").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM qq_friends JOIN pet_friend_library_entries USING(qq_binding_id,friend_qq,pet_id,nickname) WHERE qq_binding_id=1 AND pet_id='pet2' AND nickname='friend'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
