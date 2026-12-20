package server

import (
	"context"
	"encoding/json"
	"testing"

	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
)

func TestFirstLibraryRejectsExplicitPartialEnvelopeBeforeSavingAnything(t *testing.T) {
	for _, meta := range []string{`"has_more":true`, `"has_next":true`, `"complete":false`,
		`"is_complete":false`, `"partial":true`, `"truncated":true`, `"has_more":"false"`} {
		t.Run(meta, func(t *testing.T) {
			db := newRefreshTestDB(t)
			job := claimRefreshFixture(t, db)
			client := &refreshTestClient{list: json.RawMessage(`{"data":{"friends":[{"user_id":"20001"}],"total_count":1,"meta":{` + meta + `}}}`)}
			refreshFriends(job.ctx, db, client, 1, 10001)
			var cache, states int
			if err := db.QueryRow("SELECT COUNT(*) FROM qq_friends").Scan(&cache); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT COUNT(*) FROM pet_friend_library_states").Scan(&states); err != nil {
				t.Fatal(err)
			}
			if cache != 0 || states != 0 {
				t.Fatal("known partial first response was saved")
			}
		})
	}
}

func TestFirstLibraryExplainsDuplicatesExclusionsAndSeparateRelationDirectory(t *testing.T) {
	db := newRefreshTestDB(t)
	job := claimRefreshFixture(t, db)
	client := &libraryRefreshClient{refreshTestClient: refreshTestClient{
		list: json.RawMessage(`{"data":{"friends":[{"user_id":"10001"},{"user_id":"28540001"},
			{"user_id":"2000001"},{"user_id":"2000001"},{"user_id":"2000002"}],"total_count":5}}`)},
		relations: []mokant.RelationFriend{{FriendUIN: "2000001", HasSpark: true},
			{FriendUIN: "9000001"}, {FriendUIN: "9000001"}}}
	refreshFriends(job.ctx, db, client, 1, 10001)
	got, err := friendlibrary.Load(context.Background(), db, 1)
	if err != nil || !got.Initialized || len(got.Friends) != 2 || got.Diagnostics == nil {
		t.Fatalf("snapshot=%+v err=%v", got, err)
	}
	d := got.Diagnostics
	if d.Received != 5 || d.Unique != 4 || d.Duplicates != 1 || d.ExcludedSelf != 1 ||
		d.ExcludedOfficialPrefix != 1 || d.Published != 2 || d.RelationUnique != 2 ||
		d.RelationOutsideDirectory != 1 || d.Completeness != "unverified" {
		t.Fatalf("wrong counts: %+v", d)
	}
	var message string
	if err := db.QueryRow(`SELECT message FROM qq_friend_refresh_states WHERE qq_binding_id=1`).Scan(&message); err != nil ||
		message != "刷新 3 位，保存 2 位到固定好友库" {
		t.Fatalf("message=%q err=%v", message, err)
	}
	for _, friend := range got.Friends {
		if friend.FriendQQ == "9000001" {
			t.Fatal("unverified relation member was silently imported")
		}
	}
}
