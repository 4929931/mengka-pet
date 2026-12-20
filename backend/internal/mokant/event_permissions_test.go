package mokant

import "testing"

func TestNodeEventPermissions(t *testing.T) {
	for _, primary := range []bool{true, false} {
		permissions := nodeEventPermissions(primary)
		for _, name := range []string{"group_message", "friend_message", "group_event", "friend_event", "bot_online", "bot_offline"} {
			want := primary && (name == "bot_online" || name == "bot_offline")
			if got, ok := permissions[name]; !ok || got != want {
				t.Fatalf("primary=%t event=%s present=%t enabled=%t", primary, name, ok, got)
			}
		}
	}
}
