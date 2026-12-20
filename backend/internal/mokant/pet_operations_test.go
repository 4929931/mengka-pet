package mokant

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestBiscuitStockDistinguishesEmptyFromUnknown(t *testing.T) {
	for _, tt := range []struct {
		payload string
		count   int64
		known   bool
	}{
		{`{"biscuit_count":0}`, 0, true},
		{`{"biscuit_count":null,"foods":[{"name":"饼干","balance":2}]}`, 2, true},
		{`{"biscuit_count":null,"foods":[{"name":"饼干","balance":null}]}`, 0, false},
		{`{"foods":[{"name":"虾仁","balance":3}]}`, 0, false},
	} {
		raw := []byte(`{"data":{"operation":"food.catalog","response":` + tt.payload + `}}`)
		if count, known := BiscuitStock(raw); count != tt.count || known != tt.known {
			t.Errorf("BiscuitStock(%s) = (%d, %t), want (%d, %t)", tt.payload, count, known, tt.count, tt.known)
		}
	}
}

func TestFriendProfileRecoversUsingMatchingDirectoryEntry(t *testing.T) {
	for _, owner := range []string{"10002", "10003"} {
		t.Run(owner, func(t *testing.T) {
			client := newActionWaitClient()
			peer := newActionWaitPeer(t, client, func(conn *websocket.Conn, frame actionWaitFrame) {
				operation := frame.Params["operation"]
				request, _ := frame.Params["request"].(map[string]any)
				reply := map[string]any{"type": "action_result", "id": frame.ID, "ok": true}
				var result any
				if operation == "pk.friends" {
					result = map[string]any{"friends": []map[string]string{
						{"user_id": "10003", "pet_id": "other-pet"},
						{"user_id": "10002", "pet_id": "friend-pet"},
					}}
				} else if request["pet_id"] == nil {
					reply["ok"] = false
					reply["error"] = "pet_owner_mismatch: 好友档案账号不匹配"
				} else {
					result = map[string]string{"user_id": owner, "pet_id": "friend-pet"}
				}
				if result != nil {
					reply["data"] = map[string]any{"operation": operation, "response": result}
				}
				_ = conn.WriteJSON(reply)
			})
			connectActionWaitClient(t, client, false)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			raw, err := client.GetFriendPetProfile(ctx, 10001, "10002", "")
			if owner == "10002" {
				if id, hasPet, recognized := ParseFriendPetFrame(raw); err != nil || !recognized || !hasPet || id != "friend-pet" {
					t.Fatalf("expected verified friend-pet, got %s, %v", raw, err)
				}
			} else if err == nil || raw != nil {
				t.Fatalf("expected mismatched profile to be rejected, got %s, %v", raw, err)
			}
			for _, operation := range []string{"friend.profile", "pk.friends", "friend.profile"} {
				frame := receiveActionWaitRequest(t, peer)
				if frame.Action != "qqpet_operation" || frame.Params["operation"] != operation {
					t.Fatalf("expected %s, got %+v", operation, frame)
				}
			}
		})
	}
}

func TestCurrentPetWriteOperations(t *testing.T) {
	const self = int64(10001)
	const pet = "pet-1"
	const story = "6400_story"
	tests := []struct {
		legacy, operation string
		request           map[string]any
		run               func(*Client, context.Context) (json.RawMessage, error)
	}{
		{"", "food.feed", map[string]any{"pet_id": pet, "food_id": "biscuit"}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.FeedPet(ctx, self, pet, "biscuit")
		}},
		{"", "food.feed", map[string]any{"pet_id": pet}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.FeedPet(ctx, self, pet, "")
		}},
		{"", "friend.feed", map[string]any{"pet_id": pet, "friend_id": "10002", "feed_type": float64(1001)}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.FeedFriendPet(ctx, self, "10002", pet, "", 1001)
		}},
		{"", "food.buy", map[string]any{"count": float64(10)}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.BuyPetFood(ctx, self, 10)
		}},
		{"", "bath.buy", map[string]any{"pet_id": pet, "item_id": "soap", "count": float64(1)}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.BuyPetBathItem(ctx, self, pet, "soap", 1)
		}},
		{"", "bath.use", map[string]any{"pet_id": pet, "item_id": "soap", "count": float64(1)}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.BathePet(ctx, self, pet, "soap", 1)
		}},
		{"", "activity.start", map[string]any{"pet_id": pet, "activity": "adventure", "option_name": "adventure-option", "sub_event_type": float64(0)}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.StartPetActivity(ctx, self, pet, "adventure", "adventure-option", 0, HireTarget{})
		}},
		{"", "activity.settle", map[string]any{"pet_id": pet, "story_id": story}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.SettlePetActivity(ctx, self, pet, story)
		}},
		{"", "activity.encourage", map[string]any{"pet_id": pet, "story_id": story}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.EncouragePet(ctx, self, pet, story)
		}},
		{"", "friend.bathe", map[string]any{"pet_id": "pet-2", "friend_id": "10002", "item_id": "soap", "count": float64(2)}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.BatheFriendPet(ctx, self, "10002", "pet-2", "soap", 2)
		}},
		{"", "friend.poke", map[string]any{"friend_id": "10002"}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.PokeFriendPet(ctx, self, "10002")
		}},
		{"", "friend.poke", map[string]any{"friend_id": "10002"}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.LikePet(ctx, self, map[string]any{"field_1": "10002"})
		}},
		{"", "friend.visit", map[string]any{"pet_id": "pet-2", "friend_id": "10002"}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.VisitFriendPet(ctx, self, "10002", "pet-2")
		}},
		{"", "pk.start", map[string]any{"pet_id": pet, "friend_id": "10002", "friend_pet_id": "pet-2"}, func(c *Client, ctx context.Context) (json.RawMessage, error) {
			return c.StartPetPK(ctx, self, pet, "10002", "pet-2")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.operation, func(t *testing.T) {
			client := newActionWaitClient()
			peer := newActionWaitPeer(t, client, func(conn *websocket.Conn, frame actionWaitFrame) {
				if frame.Action == tt.legacy {
					_ = conn.WriteJSON(map[string]any{"type": "action_result", "id": frame.ID, "ok": false, "code": "API_REMOVED"})
					return
				}
				_ = conn.WriteJSON(map[string]any{"type": "action_result", "id": frame.ID, "ok": true, "data": map[string]any{
					"self_id": self, "operation": tt.operation, "response": map[string]any{"submitted": true, "effect_verified": false, "story_id": story},
				}})
			})
			connectActionWaitClient(t, client, false)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			raw, err := tt.run(client, ctx)
			if err != nil {
				t.Fatal(err)
			}
			if PetOperationResponse(raw, tt.operation) == nil || PetMutationVerified(raw, tt.operation) {
				t.Fatalf("expected submitted receipt with unverified effect: %s", raw)
			}
			if tt.legacy != "" {
				if legacy := receiveActionWaitRequest(t, peer); legacy.Action != tt.legacy {
					t.Fatalf("legacy action = %q", legacy.Action)
				}
			}
			frame := receiveActionWaitRequest(t, peer)
			want := map[string]any{"self_id": float64(self), "protocol_id": float64(DefaultProtocolID), "operation": tt.operation, "request": tt.request}
			if frame.Action != "qqpet_operation" || !reflect.DeepEqual(frame.Params, want) {
				t.Fatalf("operation = %+v, want params %+v", frame, want)
			}
		})
	}
}

func TestPetWriteDoesNotRetryAfterTimeoutOrBuyDifferentFood(t *testing.T) {
	for _, removed := range []bool{false, true} {
		name := "timeout"
		if removed {
			name = "specific food cannot be replaced with default"
		}
		t.Run(name, func(t *testing.T) {
			client := newActionWaitClient()
			peer := newActionWaitPeer(t, client, func(conn *websocket.Conn, frame actionWaitFrame) {
				if removed {
					_ = conn.WriteJSON(map[string]any{"type": "action_result", "id": frame.ID, "ok": false, "code": "API_REMOVED"})
				}
			})
			connectActionWaitClient(t, client, false)
			ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			defer cancel()
			var err error
			if removed {
				_, err = client.BuyFood(ctx, 10001, "pet-1", "selected-food", 10)
			} else {
				_, err = client.BuyPetFood(ctx, 10001, 10)
			}
			if err == nil {
				t.Fatal("unexpected purchase success")
			}
			if !removed {
				if action := receiveActionWaitRequest(t, peer); action.Action != "qqpet_operation" {
					t.Fatalf("first action = %q", action.Action)
				}
			}
			select {
			case frame := <-peer.requests:
				t.Fatalf("unexpected repeat purchase: %+v", frame)
			case <-time.After(40 * time.Millisecond):
			}
		})
	}
}

func TestPetFeedReportsAccountRestriction(t *testing.T) {
	for _, removed := range []bool{false, true} {
		client := newActionWaitClient()
		peer := newActionWaitPeer(t, client, func(conn *websocket.Conn, frame actionWaitFrame) {
			if removed {
				_ = conn.WriteJSON(map[string]any{"type": "action_result", "id": frame.ID, "ok": false, "code": "API_REMOVED"})
				return
			}
			_ = conn.WriteJSON(map[string]any{"type": "action_result", "id": frame.ID, "ok": false, "code": 135080, "error": "账号当前部分功能使用受限"})
		})
		connectActionWaitClient(t, client, false)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err := client.FeedPet(ctx, 10001, "test-pet", "biscuit")
		cancel()
		want := ErrPetAccountRestricted
		if removed {
			want = ErrPetActionRemoved
		}
		if !errors.Is(err, want) {
			t.Fatalf("feed returned %v, want %v", err, want)
		}
		if !removed && !strings.Contains(err.Error(), "code=135080") {
			t.Fatalf("feed error did not retain node code: %v", err)
		}
		if request := receiveActionWaitRequest(t, peer); request.Action != "qqpet_operation" {
			t.Fatalf("unexpected action %s", request.Action)
		}
		select {
		case request := <-peer.requests:
			t.Fatalf("unexpected follow-up action %s", request.Action)
		default:
		}
	}
}
