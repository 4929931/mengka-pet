package mokant

import (
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"
)

func TestAdMilkProtocolFlow(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		delta                  int
		badReceipt, bytesNonce bool
	}{
		{"success", 3, false, false}, {"omitted_zero_code", 3, false, false}, {"bytes_nonce", 3, false, true}, {"no_stock_change", 0, false, false}, {"opaque_receipt", 3, true, false}, {"unconfirmed_state", 3, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reports, stocks := 0, 0
			stamp := uint64(time.Now().Add(-25 * time.Second).Unix())
			client := connectedTestClient(t, func(request map[string]any) string {
				params := request["params"].(map[string]any)
				var data []byte
				switch params["cmd"] {
				case "OidbSvcTrpcTcp.0x9e9c_1":
					claimed := uint64(0)
					if reports > 0 && tc.name != "unconfirmed_state" {
						claimed = 1
					}
					entry := adNumber(adNumber(adNumber(adNumber(nil, 1, 10002), 9, 1+claimed), 10, claimed), 11, 1)
					data = appendPacketBytes(adNumber(nil, 3, 0), 4, string(appendPacketBytes(nil, 1, string(entry))))
				case "OidbSvcTrpcTcp.0x9bd6_1":
					stocks++
					count := 10
					if reports > 0 {
						count += tc.delta
					}
					stats := adNumber(nil, 5, uint64(count))
					item := appendPacketBytes(appendPacketBytes(nil, 7, "高钙奶"), 8, string(appendPacketBytes(nil, 2, string(stats))))
					data = appendPacketBytes(adNumber(nil, 3, 0), 4, string(appendPacketBytes(nil, 2, string(item))))
				case "MobileAdv.AdvGet":
					cred := adNumber(nil, 1, stamp)
					if tc.bytesNonce {
						cred = appendPacketBytes(cred, 2, "nonce")
					} else {
						cred = adNumber(cred, 2, 123)
					}
					cred = appendPacketBytes(cred, 3, "signature")
					data = appendPacketBytes(adNumber(nil, 1, 0), 5, string(cred))
				case "MobileAdv.AdvReport":
					reports++
					raw, _ := hex.DecodeString(params["data"].(string))
					fields, err := readWireMessage(raw)
					if err != nil {
						t.Error(err)
					}
					inner, _ := fields.field(8)
					nested, err := readWireMessage(inner.bytes)
					if err != nil {
						t.Error(err)
					}
					sig, _ := nested.field(5)
					if string(sig.bytes) != "signature" {
						t.Error("signature changed")
					}
					nonce, _ := nested.field(4)
					if nonce.wire != 0 || nonce.value != 123 {
						t.Error("nonce changed")
					}
					item, _ := nested.field(2)
					if len(nested[2]) != 1 || item.wire != 2 || !json.Valid(item.bytes) {
						t.Error("reward_item must remain a single JSON bytes field")
					}
					receipt := `{"bill_no":"mock-bill"}`
					if tc.badReceipt {
						receipt = `{}`
					}
					data = appendPacketBytes(adNumber(nil, 1, 0), 3, receipt)
				default:
					t.Errorf("unexpected request: %v", params["cmd"])
				}
				if tc.name == "omitted_zero_code" && (params["cmd"] == "MobileAdv.AdvGet" || params["cmd"] == "MobileAdv.AdvReport") {
					data = data[2:]
				}
				reply, _ := json.Marshal(map[string]any{"type": "action_result", "id": request["id"], "status": "ok", "retcode": 0, "data": hex.EncodeToString(data)})
				return string(reply)
			})
			result, err := client.ClaimAdMilk(t.Context(), 10001, "pet-1")
			if tc.bytesNonce {
				if err == nil || reports != 0 {
					t.Fatal("invalid nonce must be rejected before reporting")
				}
				return
			}
			if tc.delta == 3 && tc.name != "unconfirmed_state" {
				if err != nil || result.StockAfter-result.StockBefore != 3 {
					t.Fatalf("result %+v: %v", result, err)
				}
			} else if err == nil {
				t.Fatal("unconfirmed grant accepted")
			}
			if reports != 1 {
				t.Fatalf("reports = %d", reports)
			}
		})
	}
}
