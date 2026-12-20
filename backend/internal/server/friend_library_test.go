package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
)

func TestCachedPetAccountsRequireLoginAndSkipFramework(t *testing.T) {
	db := newRefreshTestDB(t)
	if _, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES(1,'owner','test'),(2,'other','test');
		UPDATE qq_bindings SET user_id=1 WHERE id=1;
		INSERT INTO qq_bindings(id,user_id,qq_number) VALUES (2,2,'10002');
		INSERT INTO pet_profiles(qq_binding_id,pet_id,pet_name) VALUES(1,'p1','本地昵称');
		INSERT INTO sessions(id,user_id,expires_at) VALUES('owner-session',1,?)`,
		time.Now().Add(time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	cfg := config.Load()
	cfg.CookieName = "cached-accounts-test"
	service := auth.NewService(db, cfg)
	router := chi.NewRouter()
	// A nil framework client must work: this route variant is purely a local read.
	router.With(service.RequireUser).Get("/api/pets/accounts", petAccountsHandler(db, nil))
	req := httptest.NewRequest("GET", "/api/pets/accounts?cached=1", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous request: %d", rec.Code)
	}
	req = httptest.NewRequest("GET", "/api/pets/accounts?cached=1", nil)
	req.AddCookie(&http.Cookie{Name: cfg.CookieName, Value: "owner-session"})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner request: %d %s", rec.Code, rec.Body.String())
	}
	var body struct{ Data []petAccountItem }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 1 || body.Data[0].QQNumber != "10001" || body.Data[0].Nickname != "本地昵称" {
		t.Fatalf("unexpected accounts: %+v", body.Data)
	}
}

type libraryRefreshClient struct {
	refreshTestClient
	relations   []mokant.RelationFriend
	relationErr error
}

func (c *libraryRefreshClient) ListRelationFriends(context.Context, int64) ([]mokant.RelationFriend, error) {
	return c.relations, c.relationErr
}

func TestManualRefreshPublishesAccountLibraryWithSparkSnapshot(t *testing.T) {
	db := newRefreshTestDB(t)
	if _, err := db.Exec(`INSERT INTO qq_friends(qq_binding_id,friend_qq,has_pet,pet_id) VALUES
		(1,'2000001',1,'real-1'),(1,'2000002',1,'real-2'),(1,'stale-cache-only',1,'stale')`); err != nil {
		t.Fatal(err)
	}
	// A cache-only row not returned in this refresh must not enter the library.
	client := &libraryRefreshClient{refreshTestClient: refreshTestClient{list: refreshTestList(4)},
		relations: []mokant.RelationFriend{{FriendUIN: "2000001", HasSpark: true}, {FriendUIN: "2000002", HasSpark: false}}}
	job := claimRefreshFixture(t, db)
	refreshFriends(job.ctx, db, client, 1, 10001)
	got, err := friendlibrary.Load(context.Background(), db, 1)
	if err != nil || !got.Initialized || len(got.Friends) != 4 {
		t.Fatalf("library=%+v err=%v", got, err)
	}
	if got.Friends[0].FriendQQ != "2000001" || !got.Friends[0].HasSpark || got.Friends[0].PetID != "real-1" ||
		got.Friends[1].HasSpark {
		t.Fatalf("wrong snapshot: %+v", got)
	}
	for _, item := range got.Friends {
		if item.FriendQQ == "stale-cache-only" {
			t.Fatal("retained cache contaminated library")
		}
	}
	other, err := friendlibrary.Load(context.Background(), db, 2)
	if err != nil || other.Initialized {
		t.Fatal("other account initialized")
	}
}

func TestManualRefreshSavesNewFriendEvenWhenMostPreviousFriendsAreAbsent(t *testing.T) {
	db := newRefreshTestDB(t)
	initial := claimRefreshFixture(t, db)
	refreshFriends(initial.ctx, db, &refreshTestClient{list: refreshTestList(5)}, 1, 10001)
	before, err := friendlibrary.Load(context.Background(), db, 1)
	if err != nil || len(before.Friends) != 5 {
		t.Fatalf("initial library=%+v err=%v", before, err)
	}

	next := claimRefreshFixture(t, db)
	refreshFriends(next.ctx, db, &refreshTestClient{list: json.RawMessage(`[{"user_id":"3000001","nickname":"新好友"}]`)}, 1, 10001)
	after, err := friendlibrary.Load(context.Background(), db, 1)
	if err != nil || after.Revision != before.Revision+1 || len(after.Friends) != 6 ||
		!reflect.DeepEqual(after.Friends[:5], before.Friends) || after.Friends[5].Nickname != "新好友" {
		t.Fatalf("merged library=%+v err=%v", after, err)
	}
	checkStatus := func(want string) {
		t.Helper()
		var status, message, refreshErr string
		if err := db.QueryRow(`SELECT status,message,error FROM qq_friend_refresh_states WHERE qq_binding_id=1`).
			Scan(&status, &message, &refreshErr); err != nil || status != "completed" || message != want || refreshErr != "" {
			t.Fatalf("status=%s message=%q error=%q err=%v", status, message, refreshErr, err)
		}
	}
	checkStatus("刷新 1 位，保存 1 位到固定好友库")

	empty := claimRefreshFixture(t, db)
	refreshFriends(empty.ctx, db, &libraryRefreshClient{refreshTestClient: refreshTestClient{list: json.RawMessage(`[]`)},
		relationErr: errors.New("empty refresh should not need a relation request")}, 1, 10001)
	checkStatus("刷新 0 位，保存 0 位到固定好友库")
	got, err := friendlibrary.Load(context.Background(), db, 1)
	if err != nil || !reflect.DeepEqual(got.Friends, after.Friends) {
		t.Fatalf("empty refresh changed library: %+v err=%v", got, err)
	}
}

func TestFailedRelationRefreshPreservesPreviouslyPublishedLibrary(t *testing.T) {
	db := newRefreshTestDB(t)
	job := claimRefreshFixture(t, db)
	if err := friendlibrary.PublishManual(job.ctx, db, 1, job.token, []friendlibrary.Entry{{FriendQQ: "20001", HasSpark: true}}, "old"); err != nil {
		t.Fatal(err)
	}
	before, _ := friendlibrary.Load(context.Background(), db, 1)
	next := claimRefreshFixture(t, db)
	client := &libraryRefreshClient{refreshTestClient: refreshTestClient{list: refreshTestList(1)}, relationErr: errors.New("offline relation timeout")}
	refreshFriends(next.ctx, db, client, 1, 10001)
	after, _ := friendlibrary.Load(context.Background(), db, 1)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("failed refresh replaced existing library")
	}
	var status string
	if err := db.QueryRow("SELECT status FROM qq_friend_refresh_states WHERE qq_binding_id=1").Scan(&status); err != nil || status != "failed" {
		t.Fatalf("status=%s err=%v", status, err)
	}
}

func TestManualLibraryNormalizesLegacyNoPetCacheWithStaleID(t *testing.T) {
	db := newRefreshTestDB(t)
	if _, err := db.Exec(`INSERT INTO qq_friends(qq_binding_id,friend_qq,has_pet,pet_id)
		VALUES(1,'2000001',0,'stale-id-from-legacy-cache')`); err != nil {
		t.Fatal(err)
	}
	job := claimRefreshFixture(t, db)
	client := &libraryRefreshClient{refreshTestClient: refreshTestClient{list: refreshTestList(1)}}
	refreshFriends(job.ctx, db, client, 1, 10001)
	got, err := friendlibrary.Load(context.Background(), db, 1)
	if err != nil || !got.Initialized || len(got.Friends) != 1 || got.Friends[0].HasPet || got.Friends[0].PetID != "" {
		t.Fatalf("contradictory cache snapshot: %+v %v", got, err)
	}
	var retained string
	if err = db.QueryRow("SELECT pet_id FROM qq_friends WHERE qq_binding_id=1").Scan(&retained); err != nil || retained != "stale-id-from-legacy-cache" {
		t.Fatal("normalization overwrote runtime cache")
	}
}

func TestFriendLibraryReadRequiresOwnerAndNeverSeeds(t *testing.T) {
	db := newRefreshTestDB(t)
	if _, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES(1,'owner','test'),(2,'other','test');
		UPDATE qq_bindings SET user_id=1 WHERE id=1;
		INSERT INTO sessions(id,user_id,expires_at) VALUES('owner-session',1,?),('other-session',2,?)`,
		time.Now().Add(time.Hour).Format(time.RFC3339), time.Now().Add(time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	cfg := config.Load()
	cfg.CookieName = "library-test"
	service := auth.NewService(db, cfg)
	router := chi.NewRouter()
	router.With(service.RequireUser).Get("/api/pets/{qq}/friend-library", friendLibraryHandler(db))
	for _, test := range []struct {
		session string
		want    int
	}{{"", 401}, {"other-session", 404}, {"owner-session", 200}} {
		req := httptest.NewRequest("GET", "/api/pets/10001/friend-library", nil)
		if test.session != "" {
			req.AddCookie(&http.Cookie{Name: cfg.CookieName, Value: test.session})
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != test.want {
			t.Errorf("session=%s code=%d body=%s", test.session, rec.Code, rec.Body.String())
		}
	}
	var states int
	if err := db.QueryRow("SELECT COUNT(*) FROM pet_friend_library_states").Scan(&states); err != nil || states != 0 {
		t.Fatal("read initialized or wrote library")
	}
}
