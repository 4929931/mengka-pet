package friendlibrary

import (
	"context"
	"reflect"
	"testing"

	"qq-pet/backend/internal/database"
)

func TestManualDiagnosticsAreAtomicAndDoNotClaimCompleteness(t *testing.T) {
	db := libraryDB(t)
	claimLibrary(t, db, 1, "counts")
	d := Diagnostics{Received: 4, Unique: 3, Duplicates: 1, ExcludedSelf: 1,
		ExcludedOfficialPrefix: 1, Published: 1, RelationUnique: 2,
		RelationOutsideDirectory: 1, Completeness: "unverified"}
	if err := PublishManual(context.Background(), db, 1, "counts", []Entry{entry("20001")}, "counts", d); err != nil {
		t.Fatal(err)
	}
	before, err := Load(context.Background(), db, 1)
	if err != nil || !reflect.DeepEqual(before.Diagnostics, &d) {
		t.Fatalf("diagnostics=%+v err=%v", before, err)
	}
	claimLibrary(t, db, 1, "bad-counts")
	d.Received++
	if err = PublishManual(context.Background(), db, 1, "bad-counts", []Entry{entry("20001")}, "bad", d); err == nil {
		t.Fatal("inconsistent count accepted")
	}
	after, err := Load(context.Background(), db, 1)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("bad diagnostics changed published snapshot")
	}
}

func TestDiagnosticsMigrationPreservesExistingDeployedLibrary(t *testing.T) {
	db := libraryDB(t)
	publishLibrary(t, db, 1, []Entry{entry("20001")})
	before, _ := Load(context.Background(), db, 1)
	if _, err := db.Exec("ALTER TABLE pet_friend_library_states DROP COLUMN diagnostics_json"); err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	after, err := Load(context.Background(), db, 1)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("migration changed old library: %+v %v", after, err)
	}
	var count int
	if err := db.QueryRow("SELECT auto_poke_daily_count FROM pet_auto_control_configs WHERE qq_binding_id=1").Scan(&count); err != nil || count != 7 {
		t.Fatal("migration reset runtime count")
	}
}

func TestUnverifiedDirectoryMergesUpdatesAndRetainsMissingMembers(t *testing.T) {
	db := libraryDB(t)
	publishLibrary(t, db, 1, []Entry{entry("20001"), entry("20002")})
	claimLibrary(t, db, 1, "partial")
	d := Diagnostics{Received: 2, Unique: 2, Published: 2, Completeness: "unverified"}
	updated := entry("20001")
	updated.Nickname = "updated"
	if err := PublishManual(context.Background(), db, 1, "partial", []Entry{updated, entry("20003")}, "partial", d); err != nil {
		t.Fatal(err)
	}
	after, _ := Load(context.Background(), db, 1)
	want := []Entry{updated, entry("20002"), entry("20003")}
	if after.Revision != 2 || !reflect.DeepEqual(after.Friends, want) || !reflect.DeepEqual(after.Diagnostics, &d) {
		t.Fatalf("unexpected merge: %+v", after)
	}
	claimLibrary(t, db, 1, "empty")
	d = Diagnostics{Completeness: "unverified"}
	if err := PublishManual(context.Background(), db, 1, "empty", nil, "empty", d); err != nil {
		t.Fatal(err)
	}
	after, _ = Load(context.Background(), db, 1)
	if after.Revision != 3 || !reflect.DeepEqual(after.Friends, want) || !reflect.DeepEqual(after.Diagnostics, &d) {
		t.Fatalf("empty response changed membership: %+v", after)
	}
}
