package mokant

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestCapturedEmploymentRankingAndRequest(t *testing.T) {
	b, err := os.ReadFile("testdata/pet-hire-rank.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]string
	if err = json.Unmarshal(b, &fixture); err != nil {
		t.Fatal(err)
	}
	c := connectedTestClient(t, func(req map[string]any) string {
		params := req["params"].(map[string]any)
		packet, e := readWireMessage(mustRankHex(t, params["data"].(string)))
		if e != nil {
			t.Fatal(e)
		}
		body, e := dailyShareMessage(packet, 4)
		if e != nil || params["cmd"] != "OidbSvcTrpcTcp.0x985d_0" || wireNumber(body, 2) != 6 || wireNumber(body, 6) != 0 {
			t.Error("must use captured employment list source=6")
		}
		return packetReply(req, hex.EncodeToString(appendPacketBytes(nil, 4, string(mustRankHex(t, fixture["response_body"])))))
	})
	items, err := c.ListPetHireFriends(t.Context(), 10001)
	if err != nil || len(items) != 3 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
	if items[0].QQ != "20001" || !items[0].StateKnown || items[0].State != 10 || !items[0].BonusKnown || items[0].Bonus != 38 || items[1].State != 50 || items[2].Bonus != 29 {
		t.Fatalf("captured fields decoded incorrectly: %+v", items)
	}
}

func TestEmploymentRankingPaginatesAndRejectsPartialList(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "repeated cursor"}[broken], func(t *testing.T) {
			calls := 0
			c := connectedTestClient(t, func(req map[string]any) string {
				calls++
				params := req["params"].(map[string]any)
				packet, _ := readWireMessage(mustRankHex(t, params["data"].(string)))
				body, _ := dailyShareMessage(packet, 4)
				if (calls == 1 && wireText(body, 1) != "") || (calls == 2 && wireText(body, 1) != "next") {
					t.Error("cursor not forwarded")
				}
				qq := "20001"
				if calls == 2 {
					qq = "20002"
				}
				pet := appendPacketBytes(appendPacketBytes(nil, 5, qq), 8, "pet-"+qq)
				entry := packetNumber(appendPacketBytes(nil, 1, string(pet)), 3, 10)
				entry = appendPacketBytes(entry, 13, string(packetNumber(nil, 1, 38)))
				response := appendPacketBytes(nil, 1, string(entry))
				if calls == 1 || broken {
					response = packetNumber(appendPacketBytes(response, 2, "next"), 3, 1)
				}
				return packetReply(req, hex.EncodeToString(appendPacketBytes(nil, 4, string(response))))
			})
			items, err := c.ListPetHireFriends(t.Context(), 10001)
			if calls != 2 || (err != nil) != broken || (broken && items != nil) || (!broken && len(items) != 2) {
				t.Fatalf("calls=%d items=%+v err=%v", calls, items, err)
			}
		})
	}
}

func TestEmploymentRankingDoesNotInventMissingStateOrBonus(t *testing.T) {
	pet := appendPacketBytes(appendPacketBytes(nil, 5, "20001"), 8, "pet")
	body, _ := readWireMessage(appendPacketBytes(nil, 1, string(appendPacketBytes(nil, 1, string(pet)))))
	items, _, _, err := decodePetHireFriends(body)
	if err != nil || len(items) != 1 || items[0].StateKnown || items[0].BonusKnown {
		t.Fatalf("unknown fields invented: %+v err=%v", items, err)
	}
}

func TestEmploymentRankingLiveReadOnly(t *testing.T) {
	c, _, ctx, qq, _, _ := capturedLiveClient(t)
	items, err := c.ListPetHireFriends(ctx, qq)
	if err != nil {
		t.Fatal(err)
	}
	var available int
	var highest uint64
	for _, item := range items {
		if item.StateKnown && item.State == 10 && item.BonusKnown {
			available++
			if item.Bonus > highest {
				highest = item.Bonus
			}
		}
	}
	t.Logf("employment friends=%d idle_with_known_bonus=%d highest_bonus=%d%%", len(items), available, highest)
}
