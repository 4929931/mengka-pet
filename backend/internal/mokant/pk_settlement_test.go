package mokant

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func pkSettlementFixture(t *testing.T) (wireMessage, string) {
	t.Helper()
	raw, err := os.ReadFile("testdata/pk-settlement.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Body  string `json:"body_hex"`
		Story string `json:"story_id"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	b, err := hex.DecodeString(f.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, err := readWireMessage(b)
	if err != nil {
		t.Fatal(err)
	}
	return body, f.Story
}

func TestPKSettlementRealReceipt(t *testing.T) {
	body, story := pkSettlementFixture(t)
	pet := "fixture-owner-pet"
	state, err := parsePKSettlement(body, pet, story)
	if err != nil || !state.EffectVerified || state.Result != "大获全胜" || state.RewardMessage != "今日奖励已达上限，本次未获得额外奖励" || len(state.Rewards) != 0 {
		t.Fatalf("unexpected receipt: %+v %v", state, err)
	}
	if _, err := parsePKSettlement(body, "other-pet", story); err == nil {
		t.Fatal("accepted another owner")
	}
	if _, err := parsePKSettlement(body, pet, "6900_other-story"); err == nil {
		t.Fatal("accepted another battle")
	}
	b := appendPacketBytes(nil, 6, story)
	b = packetNumber(b, 11, 6400)
	mismatch, _ := readWireMessage(appendPacketBytes(nil, 1, string(b)))
	if _, err := parsePKSettlement(mismatch, pet, story); err == nil {
		t.Fatal("accepted work record as PK")
	}
}

func TestPKSettlementSubmitAndVerify(t *testing.T) {
	for _, variant := range []string{"pending", "already_finished", "wrong_owner", "unconfirmed"} {
		t.Run(variant, func(t *testing.T) {
			writes, reads := 0, 0
			pet, story := "dynamic-pet", "6900_dynamic-story"
			client := connectedTestClient(t, func(req map[string]any) string {
				if req["action"] != "send_packet" {
					t.Errorf("unexpected script operation: %v", req["action"])
				}
				params := req["params"].(map[string]any)
				p, _ := hex.DecodeString(params["data"].(string))
				outer, _ := readWireMessage(p)
				b, _ := dailyShareMessage(outer, 4)
				switch params["cmd"] {
				case "OidbSvcTrpcTcp.0x9760_1":
					writes++
					if wireText(b, 1) != story || wireText(b, 3) != pet || wireNumber(b, 2) != 1000 || wireNumber(b, 100) != 2 {
						t.Error("incorrect native settlement parameters")
					}
					return packetReply(req, "1800")
				case "OidbSvcTrpcTcp.0x9874_1":
					reads++
					if wireText(b, 1) != pet || wireText(b, 2) != story {
						t.Error("replayed captured account")
					}
					if (writes == 0 && variant == "pending") || variant == "unconfirmed" {
						return packetReply(req, "22020a00")
					}
					owner := pet
					if variant == "wrong_owner" {
						owner = "other-pet"
					}
					pk := appendPacketBytes(nil, 3, string(appendPacketBytes(nil, 4, owner)))
					pk = appendPacketBytes(pk, 8, "大获全胜")
					d := appendPacketBytes(nil, 6, story)
					d = packetNumber(d, 11, 6900)
					d = appendPacketBytes(d, 18, string(pk))
					return packetReply(req, hex.EncodeToString(appendPacketBytes(nil, 4, string(appendPacketBytes(nil, 1, string(d))))))
				default:
					t.Errorf("unexpected command %v", params["cmd"])
					return packetReply(req, "1801")
				}
			})
			raw, err := client.SettlePetPK(t.Context(), 10001, pet, story)
			if variant == "wrong_owner" || variant == "unconfirmed" {
				if err == nil {
					t.Fatal("accepted an unverified result")
				}
			} else if err != nil || !PetMutationVerified(raw, "pk.settle") {
				t.Fatalf("settlement not verified: %s %v", raw, err)
			}
			want := 1
			if variant == "already_finished" || variant == "wrong_owner" {
				want = 0
			}
			if writes != want {
				t.Fatalf("settlement writes=%d want=%d reads=%d", writes, want, reads)
			}
		})
	}
}
