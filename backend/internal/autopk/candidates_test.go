package autopk

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"qq-pet/backend/internal/database"
)

 
 
func TestLoadFriendCandidatesScopesToBinding(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001'),(2,'20002');
		INSERT INTO qq_friends(qq_binding_id,friend_qq,nickname,has_pet,pet_id) VALUES
			(1,'30001','自己号的好友',1,'pet-a'),
			(2,'30002','别人号的好友',1,'pet-b'),
			(1,'30003','没宠物',0,'')`); err != nil {
		t.Fatal(err)
	}
	s := NewScheduler(db, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	items, err := s.loadFriendCandidates(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].UserID != "30001" || items[0].PetID != "pet-a" {
		t.Fatalf("candidates leaked across bindings: %+v", items)
	}
}

 
 
func TestSummarizeSettleResultHandlesFlatResponse(t *testing.T) {
	got := summarizeSettleResult([]byte(`{"submitted":true,"effect_verified":false,"pet_id":"p","story_id":"6900_x"}`))
	if got == "" || got == "不敌 对手｜本次未获得奖励" {
		t.Fatalf("flat settle response misreported: %q", got)
	}
	if gotNotSubmitted := summarizeSettleResult([]byte(`{"submitted":false}`)); gotNotSubmitted == "" {
		t.Fatal("missing message for unsubmitted settle")
	}
}

 
func TestPKPowerAllowedByMode(t *testing.T) {
	cases := []struct {
		mode           string
		self, opponent int64
		want           bool
	}{
		{"safe", 1100, 1000, true},
		{"safe", 1099, 1000, false},
		{"lower", 1001, 1000, true},
		{"lower", 1000, 1000, false},
		{"specified", 100, 9999, true},
		{"random", 100, 9999, true},
		{"", 1100, 1000, true},
	}
	for _, tc := range cases {
		if got := pkPowerAllowed(tc.mode, tc.self, tc.opponent); got != tc.want {
			t.Fatalf("mode=%s self=%d opp=%d got %v want %v", tc.mode, tc.self, tc.opponent, got, tc.want)
		}
	}
}

 
func TestFilterCandidatesByMode(t *testing.T) {
	items := []candidate{{UserID: "10001"}, {UserID: "10002"}, {UserID: "10003"}}
	got := filterCandidatesByMode(items, Config{OpponentMode: PKOpponentSpecified, OpponentWhitelist: []string{"10002", "10003", "bad", "10002"}})
	if len(got) != 2 || got[0].UserID != "10002" || got[1].UserID != "10003" {
		t.Fatalf("specified filter: %+v", got)
	}
	if len(filterCandidatesByMode(items, Config{OpponentMode: PKOpponentRandom})) != 3 {
		t.Fatal("random mode should keep all candidates")
	}
}

 
func TestNormalizeOpponentConfig(t *testing.T) {
	if got := NormalizeOpponentMode("unknown"); got != PKOpponentSafe {
		t.Fatalf("mode normalize: %s", got)
	}
	got := NormalizeOpponentWhitelist([]string{"10001", " 10001 ", "", "abc", "10002"})
	if len(got) != 2 || got[0] != "10001" || got[1] != "10002" {
		t.Fatalf("whitelist normalize: %+v", got)
	}
}
