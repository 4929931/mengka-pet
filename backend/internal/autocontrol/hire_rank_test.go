package autocontrol

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"

	"qq-pet/backend/internal/timeutil"
)

type hireRankTestItem struct {
	qq           string
	state, bonus uint64
}

func hireRankingTestReply(items []hireRankTestItem) string {
	text := func(b []byte, f uint64, v []byte) []byte {
		b = binary.AppendUvarint(b, f<<3|2)
		b = binary.AppendUvarint(b, uint64(len(v)))
		return append(b, v...)
	}
	var body []byte
	for _, item := range items {
		pet := text(nil, 5, []byte(item.qq))
		pet = text(pet, 8, []byte("pet-"+item.qq))
		entry := text(nil, 1, pet)
		entry = binary.AppendUvarint(append(entry, 24), item.state)
		entry = text(entry, 13, binary.AppendUvarint([]byte{8}, item.bonus))
		body = text(body, 1, entry)
	}
	return hex.EncodeToString(text(nil, 4, body))
}

func TestHireRankingChecksAllFriendsAndPrioritizesBonus(t *testing.T) {
	items := make([]hireRankTestItem, 65)
	for i := range items {
		items[i] = hireRankTestItem{fmt.Sprintf("200%04d", i+1), 10, uint64(i + 1)}
	}
	items[64].state = 50 // The largest bonus belongs to an occupied friend.
	calls := 0
	s := newFriendCareFixture(t, 65, func(action string, request map[string]any) (any, error) {
		if action != "send_packet" || request["cmd"] != "OidbSvcTrpcTcp.0x985d_0" {
			t.Errorf("unexpected action %s", action)
			return nil, errors.New("unexpected action")
		}
		calls++
		return hireRankingTestReply(items), nil
	})
	if _, err := s.db.Exec(`UPDATE qq_friends SET hire_seconds_date=?,hire_seconds_today=14400 WHERE friend_qq='2000064'`, timeutil.Current().Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	choices, d := s.selectWorkHire(context.Background(), 1, 10001, "10001", "pet-self", nil)
	if calls != 1 || len(choices) != 63 || choices[0].UIN != "2000063" || d.bonus != 63 || d.notIdle != 1 {
		t.Fatalf("choices=%v decision=%+v calls=%d", choices, d, calls)
	}
	// A blacklisted highest bonus must never enter the retry list.
	choices, d = selectPolicyHire(context.Background(), s.db, s.client, 1, 10001, "pet-self", "specified", `{"v":1,"mode":"random","allow":[],"deny":["2000063"]}`)
	if len(choices) != 62 || choices[0].UIN != "2000062" {
		t.Fatalf("blacklist ignored: %v %+v", choices, d)
	}
	choices, _ = s.selectWorkHire(context.Background(), 1, 10001, "10001", "pet-self", []string{"2000001", "2000002"})
	if len(choices) != 2 || choices[0].UIN != "2000002" {
		t.Fatalf("legacy whitelist or bonus order ignored: %v", choices)
	}
}

func TestHireRankingFailureIsNotReportedAsNoCandidates(t *testing.T) {
	s := newFriendCareFixture(t, 1, func(string, map[string]any) (any, error) { return nil, errors.New("employment ranking unavailable") })
	targets, d := selectPolicyHire(context.Background(), s.db, s.client, 1, 10001, "self", "random", "")
	if len(targets) != 0 || d.selection != "ranking_query_failed" || d.failed != 1 || d.errorMessage == "" {
		t.Fatalf("lost failure details: %+v", d)
	}
}

func TestSuccessfulHireTracksFriendsMissingFromCachedDirectory(t *testing.T) {
	s := newFriendCareFixture(t, 0, func(action string, request map[string]any) (any, error) {
		if action == "send_packet" {
			if request["cmd"] == "OidbSvcTrpcTcp.0x975e_1" {
				return hireStartTestReply(hireStartTestQQ(request)), nil
			}
			return hireRankingTestReply([]hireRankTestItem{{"2000009", 10, 38}}), nil
		}
		if action == "activity.start" {
			return map[string]any{"submitted": true, "story_id": "6400-work", "duration_seconds": 600}, nil
		}
		return nil, errors.New("unexpected action")
	})
	if _, err := StartManualWork(context.Background(), s.db, s.client, 1, 10001, "self", "job", 123, "random", ""); err != nil {
		t.Fatal(err)
	}
	var seconds int
	if err := s.db.QueryRow(`SELECT hire_seconds_today FROM qq_friends WHERE qq_binding_id=1 AND friend_qq='2000009'`).Scan(&seconds); err != nil || seconds != 600 {
		t.Fatalf("seconds=%d err=%v", seconds, err)
	}
}

func hireStartTestField(b []byte, field uint64) []byte {
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			return nil
		}
		b = b[n:]
		switch tag & 7 {
		case 0:
			_, n = binary.Uvarint(b)
			if n <= 0 {
				return nil
			}
			b = b[n:]
		case 2:
			size, n := binary.Uvarint(b)
			if n <= 0 || size > uint64(len(b)-n) {
				return nil
			}
			b = b[n:]
			v := b[:int(size)]
			b = b[int(size):]
			if tag>>3 == field {
				return v
			}
		default:
			return nil
		}
	}
	return nil
}
func hireStartTestQQ(request map[string]any) string {
	data, _ := hex.DecodeString(request["data"].(string))
	return string(hireStartTestField(hireStartTestField(hireStartTestField(data, 4), 4), 2))
}
func hireStartTestReply(qq string) string {
	text := func(b []byte, f uint64, v []byte) []byte {
		b = binary.AppendUvarint(b, f<<3|2)
		b = binary.AppendUvarint(b, uint64(len(v)))
		return append(b, v...)
	}
	friend := text(text(nil, 1, []byte("pet-"+qq)), 2, []byte(qq))
	status := binary.AppendUvarint([]byte{8, 51, 24}, 600)
	status = text(status, 6, friend)
	body := text(text(nil, 1, []byte("6400_work")), 4, status)
	return hex.EncodeToString(text(nil, 4, body))
}
