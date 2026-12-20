package mokant

import "testing"

func TestCareDialogsKeepOwnAndFriendTargetsSeparate(t *testing.T) {
	dialog := func(description string) []byte {
		b := appendPacketBytes(nil, 3, "care")
		b = appendPacketBytes(b, 4, description)
		return appendPacketBytes(b, 5, "supplies")
	}
	body := appendPacketBytes(nil, 3, string(dialog("own target 100")))
	body = appendPacketBytes(body, 4, string(dialog("friend target 80")))
	packet, err := readWireMessage(appendPacketBytes(nil, 4, string(body)))
	if err != nil {
		t.Fatal(err)
	}
	for section, want := range map[uint64]string{3: "own target 100", 4: "friend target 80"} {
		preview, err := parseCarePreviewSection(packet, section)
		if err != nil || preview.Description != want {
			t.Fatalf("section %d: %+v %v", section, preview, err)
		}
	}
}
