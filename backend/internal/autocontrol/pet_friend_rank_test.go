package autocontrol

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"testing"

	"qq-pet/backend/internal/friendlibrary"
)

func bagTestRank(items [][3]string) string {
	var body []byte
	for _, it := range items {
		pet := append(shareTestText(5, it[0]), shareTestText(8, it[1])...)
		entry := shareTestText(1, string(pet))
		if it[2] != "" {
			hint := shareTestText(1, it[2])
			tag := binary.AppendUvarint(nil, 21<<3|2)
			entry = append(entry, append(binary.AppendUvarint(tag, uint64(len(hint))), hint...)...)
		}
		body = append(body, shareTestText(1, string(entry))...)
	}
	return hex.EncodeToString(shareTestText(4, string(body)))
}

func TestBagScanInspectsOnlyUnsubmittedHintedLibraryFriends(t *testing.T) {
	var probes []string
	s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
		if action != "send_packet" {
			return nil, fmt.Errorf("unexpected action %s", action)
		}
		if request["cmd"] == "OidbSvcTrpcTcp.0x985d_0" {
			return bagTestRank([][3]string{
				{"20001", "pet-20001", ""}, // no bag hint
				{"20002", "pet-20002", "already-submitted"},
				{"20003", "pet-20003", "available"},
				{"20004", "pet-20004", "outside-library"},
				{"20005", "pet-20005", "already-opened"},
			}), nil
		}
		if request["cmd"] != "OidbSvcTrpcTcp.0x9acb_0" {
			t.Fatalf("unexpected mutation %v", request["cmd"])
		}
		pet := bagTestRequestPet(request)
		probes = append(probes, pet)
		if pet == "pet-20005" {
			raw, _ := hex.DecodeString(bagTestMetrics(pet, "already-opened"))
			entry := bagTestField(bagTestField(raw, 4), 1)
			data := append(bagTestField(entry, 2), 0xf0, 1, 1) // field 30 opened_by_me
			entry = append([]byte{8, 14}, shareTestText(2, string(data))...)
			return hex.EncodeToString(shareTestText(4, string(shareTestText(1, string(entry))))), nil
		}
		return bagTestMetrics(pet, "available"), nil
	})
	entries := []friendlibrary.Entry{interactionEntry("20001"), interactionEntry("20002"), interactionEntry("20003"), interactionEntry("20005")}
	if err := publishInteractionLibrary(s.db, 1, entries); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reserveProtocol(context.Background(), 1, "native_coinbag_claim", "already-submitted"); err != nil {
		t.Fatal(err)
	}
	s.workers[1] = &bindingWorker{coinBagClaimSignal: make(chan struct{}, 1)}
	s.runCoinBagFriend(context.Background(), 1, "10001", "my-pet", Config{})
	queue := s.workers[1].coinBagClaimQueue
	if len(probes) != 2 || probes[0] != "pet-20003" || probes[1] != "pet-20005" || len(queue) != 1 || queue[0].coinbagID != "available" {
		t.Fatalf("probes=%v queue=%v", probes, queue)
	}
	// A different account's receipt must not suppress this account's new bag.
	if ok, err := s.reserveProtocol(context.Background(), 2, "native_coinbag_claim", "available"); err != nil || !ok {
		t.Fatalf("account isolation %v %v", ok, err)
	}
}
