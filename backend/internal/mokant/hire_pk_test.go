package mokant

import (
	"strings"
	"testing"
)

func TestHirePKPreviewHonorsBusinessRestriction(t *testing.T) {
	scene := append(pbText(t, 13, "当前剩余0次"), pbText(t, 51, "今天已经PK过了，明天再来吧～")...)
	err := hirePKPreviewRestriction(appendPBBytesField(nil, 1, scene))
	if err == nil || !strings.Contains(err.Error(), "今天已经PK过了") || !strings.Contains(err.Error(), "当前剩余0次") {
		t.Fatalf("missing game restriction: %v", err)
	}
	// Reward exhaustion alone still permits PK according to the game's text.
	scene = pbText(t, 8, "PK太多次了，宠物疲惫了，金币不再掉落")
	if err := hirePKPreviewRestriction(appendPBBytesField(nil, 1, scene)); err != nil {
		t.Fatalf("reward warning blocked challenge: %v", err)
	}
}

func TestHirePKReadyValidatesFinishedState(t *testing.T) {
	for _, tc := range []struct {
		body    string
		ready   bool
		invalid bool
	}{
		{`{"status_known":true,"finished":true,"pet_id":"own","story_id":"task"}`, true, false},
		{`{"status_known":true,"finished":false,"pet_id":"own","story_id":"task"}`, false, false},
		{`{"status_known":false,"finished":true,"pet_id":"own","story_id":"task"}`, false, true},
		{`{"status_known":true,"finished":true,"pet_id":"other","story_id":"task"}`, false, true},
		{`{"status_known":true,"finished":true,"pet_id":"own","story_id":"other"}`, false, true},
		{`{"status_known":true,"pet_id":"own","story_id":"task"}`, false, true},
		{`{}`, false, true},
	} {
		ready, err := hirePKOperationReady([]byte(tc.body), "own", "task")
		if ready != tc.ready || (err != nil) != tc.invalid {
			t.Fatalf("%s: ready=%v err=%v", tc.body, ready, err)
		}
	}
	finished := pbNum(t, 5, 6900)
	if ready, err := hirePKRawReady(finished); err != nil || !ready {
		t.Fatalf("omitted zero counters: %v %v", ready, err)
	}
	if ready, err := hirePKRawReady(append(finished, pbNum(t, 3, 7)...)); err != nil || ready {
		t.Fatalf("active battle: %v %v", ready, err)
	}
	if _, err := hirePKRawReady(nil); err == nil {
		t.Fatal("empty raw body treated as finished")
	}
}

func TestHirePKFriendsUsesPaidGuardList(t *testing.T) {
	for _, cursor := range []string{"", "next-page"} {
		b := hirePKFriendsBody(cursor)
		if milkNumber(b, 2) != 7 || string(milkBytes(b, 1)) != cursor {
			t.Fatal("paid PK guard list request does not match capture")
		}
	}
	brief := append(pbText(t, 5, "20002"), pbText(t, 8, "guard")...)
	item := append(appendPBBytesField(nil, 1, brief), pbNum(t, 15, 300)...)
	pets := hirePKPets(appendPBBytesField(nil, 1, item), 1)
	if len(pets) != 1 || pets[0].QQ != "20002" || pets[0].PetID != "guard" || pets[0].Price != 300 {
		t.Fatalf("wrong paid guard: %+v", pets)
	}
}

func TestHirePKStartSeparatesGuardAndOpponent(t *testing.T) {
	opponent := HirePKPet{QQ: "30003", PetID: "opponent"}
	guard := HirePKPet{QQ: "20002", PetID: "guard", Price: 300}
	b := hirePKStartBody("own", opponent, guard)
	if milkNumber(b, 1) != 6900 || milkNumber(b, 7) != 6901 || milkNumber(b, 100) != 2 {
		t.Fatal("wrong story kind")
	}
	o := milkBytes(b, 4)
	if string(milkBytes(o, 1)) != "opponent" || string(milkBytes(o, 2)) != "30003" || string(milkBytes(b, 5)) != "guard" {
		t.Fatal("wrong hire selection")
	}
}
func TestHirePKResultAcceptsExplicitEmptyBodyOnly(t *testing.T) {
	b := appendPBVarintField(nil, 1, 0x9bb3)
	// Present zero-length protobuf bytes are a valid acknowledgement.
	withBody := append(append([]byte{}, b...), byte(4<<3|2), 0)
	if _, err := hirePKResult(withBody, 0x9bb3); err != nil {
		t.Fatal(err)
	}
	if _, err := hirePKResult(b, 0x9bb3); err == nil {
		t.Fatal("missing body accepted")
	}
	if _, err := hirePKResult(withBody, 0x975e); err == nil {
		t.Fatal("wrong command accepted")
	}
	failed := appendPBVarintField(withBody, 3, 1000100)
	if _, err := hirePKResult(failed, 0x9bb3); err == nil {
		t.Fatal("server error accepted")
	}
}

func TestHirePKResultExplainsGuardStamina(t *testing.T) {
	packet := appendPBVarintField(nil, 1, 0x975e)
	packet = appendPBVarintField(packet, 3, 135066)
	_, err := hirePKResult(packet, 0x975e)
	if err == nil || !strings.Contains(err.Error(), "保镖体力不足") || !strings.Contains(err.Error(), "135066") {
		t.Fatalf("missing guard stamina failure reason: %v", err)
	}
}

func TestHirePKPaginationUsesHasMoreFlag(t *testing.T) {
	cursor := pbText(t, 2, "last-cursor")
	if _, more, err := hirePKNextPage(cursor); err != nil || more {
		t.Fatalf("final page: more=%v err=%v", more, err)
	}
	body := append(cursor, pbNum(t, 3, 1)...)
	if next, more, err := hirePKNextPage(body); err != nil || !more || next != "last-cursor" {
		t.Fatalf("next=%q more=%v err=%v", next, more, err)
	}
	if _, _, err := hirePKNextPage(pbNum(t, 3, 1)); err == nil {
		t.Fatal("missing cursor accepted")
	}
}
