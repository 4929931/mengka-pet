package friendlibrary

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"qq-pet/backend/internal/database"
)

func libraryDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001'),(2,'10002');
		INSERT INTO qq_friends(qq_binding_id,friend_qq,has_pet,pet_id) VALUES(1,'20001',1,'cached-pet');
		INSERT INTO pet_auto_control_configs(qq_binding_id,auto_poke_daily_count,auto_poke_enabled) VALUES(1,7,1)`); err != nil {
		t.Fatal(err)
	}
	return db
}

func claimLibrary(t *testing.T, db database.Store, id int64, token string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO qq_friend_refresh_states(qq_binding_id,status,job_token) VALUES(?,'running',?)
		ON CONFLICT(qq_binding_id) DO UPDATE SET status='running',job_token=excluded.job_token`, id, token); err != nil {
		t.Fatal(err)
	}
}

func publishLibrary(t *testing.T, db database.Store, id int64, entries []Entry) {
	t.Helper()
	claimLibrary(t, db, id, "manual")
	if err := PublishManual(context.Background(), db, id, "manual", entries, "manual test"); err != nil {
		t.Fatal(err)
	}
}

func entry(qq string) Entry {
	return Entry{FriendQQ: qq, Nickname: "manual", HasPet: true, PetKnown: true, PetID: "pet-" + qq, HasSpark: true}
}

func TestLibraryNeverImportsCacheOrSeedsOnRestart(t *testing.T) {
	db := libraryDB(t)
	for i := 0; i < 2; i++ {
		snapshot, err := Load(context.Background(), db, 1)
		if err != nil || snapshot.Initialized || len(snapshot.Friends) != 0 {
			t.Fatalf("auto import: %+v %v", snapshot, err)
		}
		if err = database.Migrate(db); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLibraryIsAccountScopedAndRuntimeCacheCannotChangeIt(t *testing.T) {
	db := libraryDB(t)
	publishLibrary(t, db, 1, []Entry{entry("20001"), entry("20002")})
	before, err := Load(context.Background(), db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, allowed, err := Allowed(context.Background(), db, 2, "20001", Poke); err != nil || allowed {
		t.Fatal("cross-account library access")
	}
	if _, err = db.Exec(`UPDATE qq_friends SET nickname='automatic',has_pet=0,pet_id='';
		DELETE FROM qq_friends;UPDATE pet_auto_control_configs SET auto_poke_daily_count=8`); err != nil {
		t.Fatal(err)
	}
	after, err := Load(context.Background(), db, 1)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("cache altered roster: %+v %v", after, err)
	}
}

func TestManualPublishFailureRollsBackRowsRevisionAndCompletion(t *testing.T) {
	db := libraryDB(t)
	publishLibrary(t, db, 1, []Entry{entry("20001"), entry("20002")})
	before, _ := Load(context.Background(), db, 1)
	claimLibrary(t, db, 1, "next")
	if _, err := db.Exec(`CREATE TRIGGER reject_library BEFORE INSERT ON pet_friend_library_entries
		WHEN NEW.friend_qq='20003' BEGIN SELECT RAISE(ABORT,'offline failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := PublishManual(context.Background(), db, 1, "next", []Entry{entry("20001"), entry("20003")}, "next"); err == nil {
		t.Fatal("failed publish succeeded")
	}
	after, _ := Load(context.Background(), db, 1)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("partial roster was visible")
	}
	var status string
	if err := db.QueryRow("SELECT status FROM qq_friend_refresh_states WHERE qq_binding_id=1").Scan(&status); err != nil || status != "running" {
		t.Fatal("completion committed outside snapshot transaction")
	}
}

func TestExpiredRefreshCannotOverwriteNewRevision(t *testing.T) {
	db := libraryDB(t)
	publishLibrary(t, db, 1, []Entry{entry("20001")})
	claimLibrary(t, db, 1, "new-token")
	err := PublishManual(context.Background(), db, 1, "old-token", []Entry{entry("20002")}, "stale")
	if !errors.Is(err, ErrObsolete) {
		t.Fatal(err)
	}
	if err = PublishManual(context.Background(), db, 1, "new-token", []Entry{entry("20002")}, "new"); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(context.Background(), db, 1)
	if got.Revision != 2 || !reflect.DeepEqual(got.Friends, []Entry{entry("20001"), entry("20002")}) {
		t.Fatalf("wrong generation: %+v", got)
	}
	var count int
	if err = db.QueryRow("SELECT auto_poke_daily_count FROM pet_auto_control_configs WHERE qq_binding_id=1").Scan(&count); err != nil || count != 7 {
		t.Fatal("publish reset interaction progress")
	}
}

func TestLibraryRejectsMalformedAndDuplicateEntries(t *testing.T) {
	db := libraryDB(t)
	publishLibrary(t, db, 1, []Entry{entry("20001")})
	for _, items := range [][]Entry{{entry("invalid")}, {entry("20002"), entry("20002")}} {
		claimLibrary(t, db, 1, "invalid")
		if err := PublishManual(context.Background(), db, 1, "invalid", items, "invalid"); err == nil {
			t.Fatal("invalid merge accepted")
		}
	}
	got, _ := Load(context.Background(), db, 1)
	if got.Revision != 1 || got.Friends[0].FriendQQ != "20001" {
		t.Fatal("invalid refresh changed library")
	}
}

func TestLibraryEmptyInitialListAndFeatureEligibility(t *testing.T) {
	db := libraryDB(t)
	publishLibrary(t, db, 2, nil)
	got, err := Load(context.Background(), db, 2)
	if err != nil || !got.Initialized || got.Revision != 1 || len(got.Friends) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	items := []Entry{{FriendQQ: "20001", HasSpark: true}, {FriendQQ: "20002", HasPet: true, PetKnown: true},
		{FriendQQ: "20003", HasPet: true, PetKnown: true, PetID: "real-pet"}}
	publishLibrary(t, db, 1, items)
	for _, test := range []struct {
		qq      string
		feature Feature
		want    bool
	}{
		{"20001", Touch, true}, {"20001", Poke, false}, {"20001", CoinBag, false},
		{"20002", Poke, true}, {"20002", CoinBag, false}, {"20003", CoinBag, true}, {"20003", Touch, false},
	} {
		_, allowed, err := Allowed(context.Background(), db, 1, test.qq, test.feature)
		if err != nil || allowed != test.want {
			t.Fatalf("%+v: %v %v", test, allowed, err)
		}
	}
}

func TestConcurrentLibraryReadsNeverMixMetadataAndEntries(t *testing.T) {
	db := libraryDB(t)
	first := entry("20001")
	first.Nickname = "1"
	publishLibrary(t, db, 1, []Entry{first})
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for revision := 2; revision <= 30; revision++ {
			if _, err := db.Exec("UPDATE qq_friend_refresh_states SET status='running',job_token='concurrent' WHERE qq_binding_id=1"); err != nil {
				errs <- err
				return
			}
			item := entry("20001")
			item.Nickname = fmt.Sprint(revision)
			if err := PublishManual(context.Background(), db, 1, "concurrent", []Entry{item}, "next"); err != nil {
				errs <- err
				return
			}
		}
	}()
	for i := 0; i < 100; i++ {
		got, err := Load(context.Background(), db, 1)
		if err != nil {
			errs <- err
			break
		}
		if len(got.Friends) != 1 || got.Friends[0].Nickname != fmt.Sprint(got.Revision) {
			errs <- fmt.Errorf("mixed snapshot %+v", got)
			break
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
