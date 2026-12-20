package mokant

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestCapturedWorkAdState(t *testing.T) {
	raw, e := os.ReadFile("testdata/work-ad.json")
	if e != nil {
		t.Fatal(e)
	}
	var fixture map[string]string
	if e = json.Unmarshal(raw, &fixture); e != nil {
		t.Fatal(e)
	}
	for _, variant := range []string{"before", "after", "wrong_pet", "wrong_story"} {
		t.Run(variant, func(t *testing.T) {
			reads := 0
			client := connectedTestClient(t, func(req map[string]any) string {
				params := req["params"].(map[string]any)
				packet, _ := hex.DecodeString(params["data"].(string))
				outer, _ := readWireMessage(packet)
				body, _ := dailyShareMessage(outer, 4)
				result := fixture["before"]
				switch params["cmd"] {
				case "OidbSvcTrpcTcp.0x9874_1":
					reads++
					if wireText(body, 1) != "dynamic-pet" || wireText(body, 2) != "6400_dynamic-story" || wireNumber(body, 3) != 0 {
						t.Error("replayed captured parameters")
					}
					if variant == "after" {
						result = fixture["after"]
					}
					if variant == "wrong_pet" || variant == "wrong_story" {
						p, _ := hex.DecodeString(result)
						o, _ := readWireMessage(p)
						b, _ := dailyShareMessage(o, 4)
						d, _ := dailyShareMessage(b, 1)
						w, _ := dailyShareMessage(d, 16)
						pet, story := "dynamic-pet", "6400_dynamic-story"
						if variant == "wrong_pet" {
							pet = "other-pet"
						}
						if variant == "wrong_story" {
							story = "6400_other-story"
						}
						total := wireNumber(w, 7)

						nw := appendPacketBytes(nil, 3, string(appendPacketBytes(nil, 4, pet)))
						nw = packetNumber(nw, 7, total)
						for _, r := range w[18] {
							nw = appendPacketBytes(nw, 18, string(r.bytes))
						}
						nd := appendPacketBytes(nil, 6, story)
						nd = packetNumber(nd, 11, 6400)
						nd = appendPacketBytes(nd, 16, string(nw))
						result = hex.EncodeToString(appendPacketBytes(nil, 4, string(appendPacketBytes(nil, 1, string(nd)))))
					}
				default:
					t.Errorf("unexpected command: %v", params["cmd"])
				}
				return packetReply(req, result)
			})
			before, err := client.GetWorkAd(t.Context(), 10001, "dynamic-pet", "6400_dynamic-story", 0)
			if variant == "wrong_pet" || variant == "wrong_story" {
				if err == nil || reads != 1 {
					t.Fatal("accepted another work owner/story")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			claimed := variant == "after"
			want := uint64(625)
			if claimed {
				want = 638
			}
			if before.TotalCoins != want || before.Bonus != 13 || before.Claimed != claimed || before.Available == claimed {
				t.Fatalf("bad capture state: %+v", before)
			}
			if reads != 1 {
				t.Fatalf("reads=%d", reads)
			}
		})
	}
}

func TestWorkAdZeroCoinsWithoutVideoOffer(t *testing.T) {
	client := connectedTestClient(t, func(req map[string]any) string {
		work := appendPacketBytes(nil, 3, string(appendPacketBytes(nil, 4, "dynamic-pet")))
		detail := appendPacketBytes(nil, 6, "6400_dynamic-story")
		detail = packetNumber(detail, 11, 6400)
		detail = appendPacketBytes(detail, 16, string(work))
		body := appendPacketBytes(nil, 1, string(detail))
		return packetReply(req, hex.EncodeToString(appendPacketBytes(nil, 4, string(body))))
	})
	state, err := client.GetWorkAd(t.Context(), 10001, "dynamic-pet", "6400_dynamic-story", 0)
	if err != nil || state.TotalCoins != 0 || state.Available || state.Claimed {
		t.Fatalf("zero settlement without offer must remain waiting: %+v, %v", state, err)
	}
}

func TestWorkAdReportFlow(t *testing.T) {
	raw, err := os.ReadFile("testdata/work-ad.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]string
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, variant := range []string{"success", "unchanged", "changed_before_report", "bad_credential"} {
		t.Run(variant, func(t *testing.T) {
			reports, gets := 0, 0
			stamp := uint64(time.Now().Add(-25 * time.Second).Unix())
			client := connectedTestClient(t, func(req map[string]any) string {
				params := req["params"].(map[string]any)
				packet, _ := hex.DecodeString(params["data"].(string))
				fields, _ := readWireMessage(packet)
				checkBundle := func(bundle wireMessage) {
					var item map[string]string
					if wireNumber(bundle, 1) != 60 || json.Unmarshal([]byte(wireText(bundle, 2)), &item) != nil || item["petId"] != "dynamic-pet" || item["storyId"] != "6400_dynamic-story" || len(item) != 2 {
						t.Error("incorrect story reward scene")
					}
				}
				switch params["cmd"] {
				case "OidbSvcTrpcTcp.0x9874_1":
					result := fixture["before"]
					if (reports > 0 && variant != "unchanged") || (gets > 0 && variant == "changed_before_report") {
						result = fixture["after"]
					}
					return packetReply(req, result)
				case "MobileAdv.AdvGet":
					gets++
					bundle, _ := dailyShareMessage(fields, 7)
					checkBundle(bundle)
					cred := adNumber(adNumber(nil, 1, stamp), 2, 123)
					if variant != "bad_credential" {
						cred = appendPacketBytes(cred, 3, "live-signature")
					}
					return packetReply(req, hex.EncodeToString(appendPacketBytes(nil, 5, string(cred))))
				case "MobileAdv.AdvReport":
					reports++
					bundle, _ := dailyShareMessage(fields, 8)
					checkBundle(bundle)
					if wireNumber(bundle, 3) != stamp || wireNumber(bundle, 4) != 123 || wireText(bundle, 5) != "live-signature" {
						t.Error("credential changed")
					}
					return packetReply(req, "0800")
				default:
					t.Fatalf("unexpected command: %v", params["cmd"])
					return ""
				}
			})
			before, err := client.GetWorkAd(t.Context(), 10001, "dynamic-pet", "6400_dynamic-story", 0)
			if err != nil {
				t.Fatal(err)
			}
			after, err := client.ClaimWorkAd(t.Context(), 10001, "dynamic-pet", before)
			if variant == "success" {
				if err != nil || !after.Claimed || after.TotalCoins-before.TotalCoins != 13 {
					t.Fatalf("unconfirmed reward: %+v %v", after, err)
				}
			} else if err == nil {
				t.Fatal("accepted unconfirmed reward")
			}
			wantReports := 1
			if variant == "changed_before_report" || variant == "bad_credential" {
				wantReports = 0
			}
			if reports != wantReports {
				t.Fatalf("reports=%d want=%d", reports, wantReports)
			}
		})
	}
}
