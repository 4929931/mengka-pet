package mokant

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestCapturedPetFriendBagHintsAndOpenedState(t *testing.T) {
	b, err := os.ReadFile("testdata/pet-friend-bags.json")
	if err != nil {
		t.Fatal(err)
	}
	fixture := map[string]string{}
	if err = json.Unmarshal(b, &fixture); err != nil {
		t.Fatal(err)
	}
	var reply string
	c := connectedTestClient(t, func(req map[string]any) string {
		return packetReply(req, hex.EncodeToString(appendPacketBytes(nil, 4, string(mustRankHex(t, reply)))))
	})
	reply = fixture["level_list"]
	items, err := c.ListPetLevelFriends(t.Context(), 10001)
	if err != nil || len(items) != 4 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
	if items[0].BagID == "" || items[1].BagID != "" || items[2].BagID != "" || items[3].BagID == "" {
		t.Fatalf("incorrect captured bag hints %+v", items)
	}
	for _, tc := range []struct {
		key    string
		opened bool
	}{{"opened", true}, {"unopened", false}} {
		reply = fixture[tc.key]
		bag, err := c.GetNativeCoinBag(t.Context(), 10001, "fixture-pet")
		if err != nil || bag.OpenedByMe != tc.opened || bag.LeftTimes != 1 || bag.Status != 2 {
			t.Fatalf("%s: %+v %v", tc.key, bag, err)
		}
	}
}

func mustRankHex(t *testing.T, value string) []byte {
	t.Helper()
	b, err := hex.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPetLevelListPagesAndRejectsPartialResult(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "repeating cursor"}[broken], func(t *testing.T) {
			calls := 0
			c := connectedTestClient(t, func(req map[string]any) string {
				calls++
				params := req["params"].(map[string]any)
				packet, _ := readWireMessage(mustRankHex(t, params["data"].(string)))
				body, _ := dailyShareMessage(packet, 4)
				if params["cmd"] != "OidbSvcTrpcTcp.0x985d_0" || wireNumber(body, 2) != 2 {
					t.Error("must use pet level list")
				}
				cursor := wireText(body, 1)
				if (calls == 1 && cursor != "") || (calls == 2 && cursor != "opaque-cursor") {
					t.Errorf("wrong cursor %q", cursor)
				}
				qq, pet := "20001", "pet-one"
				if calls == 2 {
					qq, pet = "20002", "pet-two"
				}
				entry := appendPacketBytes(nil, 1, string(appendPacketBytes(appendPacketBytes(nil, 5, qq), 8, pet)))
				response := appendPacketBytes(nil, 1, string(entry))
				if calls == 1 || broken {
					response = appendPacketBytes(response, 2, "opaque-cursor")
					response = packetNumber(response, 3, 1)
				}
				return packetReply(req, hex.EncodeToString(appendPacketBytes(nil, 4, string(response))))
			})
			items, err := c.ListPetLevelFriends(t.Context(), 10001)
			if calls != 2 || (err != nil) != broken || (broken && items != nil) || (!broken && len(items) != 2) {
				t.Fatalf("calls=%d items=%v err=%v", calls, items, err)
			}
		})
	}
}

func TestRankSparkSummary(t *testing.T) {
	for _, spark := range []bool{false, true} {
		pet := appendPacketBytes(appendPacketBytes(nil, 5, "20001"), 8, "pet-one")
		entry := appendPacketBytes(nil, 1, string(pet))
		if spark {
			entry = appendPacketBytes(entry, 10, string(appendPacketBytes(nil, 4, "confirmed-spark")))
		}
		body, err := readWireMessage(appendPacketBytes(nil, 1, string(entry)))
		if err != nil {
			t.Fatal(err)
		}
		items, _, _, err := decodePetFriendRank(body)
		if err != nil || len(items) != 1 || items[0].HasSpark != spark {
			t.Fatalf("spark=%t items=%+v err=%v", spark, items, err)
		}
	}
}
