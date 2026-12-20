package mokant

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func relationItem(qq string) map[string]any {
	return map[string]any{"field_1": map[string]any{"field_5": qq}, "spark_brief": map[string]any{"field_4": "spark"}}
}

func TestRelationLibraryRequiresCompleteValidPagination(t *testing.T) {
	for _, test := range []struct {
		name    string
		pages   []any
		want    int
		wantErr bool
	}{
		{"valid", []any{
			map[string]any{"response": map[string]any{"items": []any{relationItem("20001")}, "has_more": true, "next_cursor": "next"}},
			map[string]any{"response": map[string]any{"items": []any{relationItem("20002")}, "has_more": false}},
		}, 2, false},
		{"empty", []any{map[string]any{"response": map[string]any{"items": []any{}, "has_more": false}}}, 0, false},
		{"missing-response", []any{map[string]any{}}, 0, true},
		{"missing-array", []any{map[string]any{"response": map[string]any{"has_more": false}}}, 0, true},
		{"invalid-friend", []any{map[string]any{"response": map[string]any{"items": []any{relationItem("")}, "has_more": false}}}, 0, true},
		{"missing-cursor", []any{map[string]any{"response": map[string]any{"items": []any{}, "has_more": true}}}, 0, true},
		{"repeated-cursor", []any{
			map[string]any{"response": map[string]any{"items": []any{relationItem("20001")}, "has_more": true, "next_cursor": "same"}},
			map[string]any{"response": map[string]any{"items": []any{relationItem("20002")}, "has_more": true, "next_cursor": "same"}},
		}, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := newActionWaitClient()
			var page atomic.Int64
			newActionWaitPeer(t, client, func(conn *websocket.Conn, frame actionWaitFrame) {
				var data any = []any{map[string]any{"self_id": 10001, "status": 1, "protocol": map[string]any{"id": 1}}}
				if frame.Action == "qqpet_get_relation_list" {
					i := int(page.Add(1)) - 1
					if i >= len(test.pages) {
						t.Error("unexpected pagination request")
						return
					}
					data = test.pages[i]
				}
				if err := conn.WriteJSON(map[string]any{"type": "action_result", "id": frame.ID, "ok": true, "data": data}); err != nil {
					t.Error(err)
				}
			})
			connectActionWaitClient(t, client, false)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			friends, err := client.ListRelationFriends(ctx, 10001)
			if (err != nil) != test.wantErr || len(friends) != test.want {
				t.Fatalf("friends=%v err=%v", friends, err)
			}
			if test.wantErr && friends != nil {
				t.Fatal("partial relation roster exposed after pagination failure")
			}
		})
	}
}
