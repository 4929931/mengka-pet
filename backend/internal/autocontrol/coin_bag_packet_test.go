package autocontrol

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"qq-pet/backend/internal/friendlibrary"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOwnBagQueryDenialIsLoggedInsteadOfTreatedAsNoBag(t *testing.T) {
	s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
		if action != "send_packet" || request["cmd"] != "OidbSvcTrpcTcp.0x9acb_0" {
			t.Fatalf("unexpected action %s %v", action, request["cmd"])
		}
		return nil, fmt.Errorf("当前 QQ 等级为 42 级，此 API 至少需要 64 级")
	})
	s.claimOwnCoinBag(t.Context(), 1, "10001", "own-pet")
	var message, details string
	if err := s.db.QueryRow(`SELECT message,details FROM pet_auto_control_logs WHERE qq_binding_id=1 AND action='coin_bag_self' AND success=0 ORDER BY id DESC LIMIT 1`).Scan(&message, &details); err != nil {
		t.Fatal("query failure was silently discarded:", err)
	}
	if !strings.Contains(message+details, "至少需要 64 级") {
		t.Fatalf("node denial lost: %s %s", message, details)
	}
}

func bagTestField(b []byte, field uint64) []byte {
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			return nil
		}
		b = b[n:]
		if tag&7 == 0 {
			_, n = binary.Uvarint(b)
			if n <= 0 {
				return nil
			}
			b = b[n:]
			continue
		}
		if tag&7 != 2 {
			return nil
		}
		size, n := binary.Uvarint(b)
		if n <= 0 || size > uint64(len(b)-n) {
			return nil
		}
		v := b[n : n+int(size)]
		b = b[n+int(size):]
		if tag>>3 == field {
			return v
		}
	}
	return nil
}

func TestClaimImmediatelySharesExactFriendBagAndHonorsSwitch(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			var claims, sends, reports, metrics atomic.Int64
			s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
				if action == "send_friend_msg" {
					if fmt.Sprint(request["user_id"]) != "10001" {
						t.Error("share was not addressed to self")
					}
					sends.Add(1)
					return map[string]any{}, nil
				}
				if action != "send_packet" {
					return nil, fmt.Errorf("unexpected action %s", action)
				}
				switch request["cmd"] {
				case "OidbSvcTrpcTcp.0x9acb_0":
					metrics.Add(1)
					if claims.Load() > 0 {
						return "2200", nil
					}
					return bagTestMetrics("pet-20002", "exact-bag"), nil
				case "OidbSvcTrpcTcp.0x9d71_0":
					claims.Add(1)
					return bagTestClaim("own-pet", "exact-bag"), nil
				case "OidbSvcTrpcTcp.0x9d70_0":
					b, _ := hex.DecodeString(fmt.Sprint(request["data"]))
					if string(bagTestField(bagTestField(b, 4), 3)) != "exact-bag" {
						t.Error("wrong bag shared")
					}
					detail := append(shareTestText(1, "exact-bag"), shareTestText(7, "pet-20002")...)
					return hex.EncodeToString(shareTestText(4, string(shareTestText(1, string(shareTestText(1, string(detail))))))), nil
				case "OidbSvcTrpcTcp.0x9ae7_0":
					return hex.EncodeToString(shareTestText(4, string(shareTestText(1, `{"app":"test"}`)))), nil
				case "OidbSvcTrpcTcp.0x96a6_1":
					reports.Add(1)
					return "22021806", nil
				}
				return nil, fmt.Errorf("unexpected packet %v", request["cmd"])
			})
			s.petIDCache.Store(int64(10001), "own-pet")
			if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{interactionEntry("20002")}); err != nil {
				t.Fatal(err)
			}
			if err := SaveSwitch(t.Context(), s.db, 1, "auto_coin_bag_friend_enabled", true); err != nil {
				t.Fatal(err)
			}
			if err := SaveWelfareSwitch(t.Context(), s.db, 1, bagFriendShareKey, enabled); err != nil {
				t.Fatal(err)
			}
			s.claimOneFriendCoinBag(t.Context(), 1, coinBagClaimItem{qq: "10001", myPetID: "own-pet", friendQQ: "20002", friendPetID: "pet-20002", coinbagID: "exact-bag"})
			want := int64(0)
			if enabled {
				want = 1
			}
			if claims.Load() != 1 || sends.Load() != want || reports.Load() != want || metrics.Load() != 1 {
				t.Fatalf("claims=%d sends=%d reports=%d metrics=%d", claims.Load(), sends.Load(), reports.Load(), metrics.Load())
			}
			if enabled {
				s.shareBagAfterClaim(t.Context(), 1, "10001", "20002", "pet-20002", "exact-bag", true)
				if sends.Load() != 1 {
					t.Fatal("same bag shared twice")
				}
			}
		})
	}
}

func TestNativeClaimReservationSurvivesSchedulerRestart(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprint(lost), func(t *testing.T) {
			calls := 0
			s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
				if action != "send_packet" || request["cmd"] != "OidbSvcTrpcTcp.0x9d71_0" {
					t.Errorf("unexpected action %s", action)
				}
				calls++
				if lost {
					return nil, fmt.Errorf("response unavailable")
				}
				return bagTestClaim("own-pet", "own-bag"), nil
			})
			_, err := s.claimCoinBagOnce(context.Background(), 1, 10001, "own-pet", "own-bag")
			if (err != nil) != lost {
				t.Fatalf("result: %v", err)
			}
			s = NewScheduler(s.db, s.client, s.log)
			if _, err = s.claimCoinBagOnce(context.Background(), 1, 10001, "own-pet", "own-bag"); err != errCoinBagClaimPending || calls != 1 {
				t.Fatalf("replayed claim: calls=%d err=%v", calls, err)
			}
		})
	}
}
func bagTestRequestPet(request map[string]any) string {
	b, _ := hex.DecodeString(fmt.Sprint(request["data"]))
	return string(bagTestField(bagTestField(b, 4), 1))
}
func bagTestMetrics(pet, bag string) string {
	if bag == "" {
		return "2200"
	}
	data := append(shareTestText(1, bag), shareTestText(7, pet)...)
	data = append(data, 0x28, 1, 0x68, 1, 0x70, 1)
	entry := append([]byte{8, 14}, shareTestText(2, string(data))...)
	return hex.EncodeToString(shareTestText(4, string(shareTestText(1, string(entry)))))
}
func bagTestClaim(pet, bag string) string {
	detail := shareTestText(1, string(shareTestText(1, bag)))
	info := append(shareTestText(2, pet), 0x20, 4)
	detail = append(detail, shareTestText(2, string(info))...)
	return hex.EncodeToString(shareTestText(4, string(shareTestText(1, string(detail)))))
}
