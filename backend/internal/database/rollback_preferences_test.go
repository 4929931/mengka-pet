package database

import (
	"path/filepath"
	"testing"
)

func TestLegacyRollbackMigrationPreservesTaskPreferences(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "preferences.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001');
		INSERT INTO pet_auto_pk_configs(qq_binding_id,enabled,target_starts,start_time,hire_recall_interval)
		VALUES(1,1,37,'13:23',11);
		INSERT INTO pet_auto_control_configs(qq_binding_id,enabled,auto_poke_start_time)
		VALUES(1,1,'09:34')`); err != nil {
		t.Fatal(err)
	}
	for repeat := 0; repeat < 2; repeat++ {
		if err := Migrate(db); err != nil {
			t.Fatal(err)
		}
		var enabled, target, interval int
		var start, poke string
		if err := db.QueryRow("SELECT enabled,target_starts,start_time,hire_recall_interval FROM pet_auto_pk_configs WHERE qq_binding_id=1").
			Scan(&enabled, &target, &start, &interval); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT auto_poke_start_time FROM pet_auto_control_configs WHERE qq_binding_id=1").Scan(&poke); err != nil {
			t.Fatal(err)
		}
		if enabled != 1 || target != 37 || start != "13:23" || interval != 11 || poke != "09:34" {
			t.Fatalf("preferences overwritten: enabled=%d target=%d start=%s interval=%d poke=%s", enabled, target, start, interval, poke)
		}
	}
}
