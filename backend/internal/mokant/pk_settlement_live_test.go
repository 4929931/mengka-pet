package mokant

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// Explicit opt-in: querying a previously completed battle does not start a new PK.
func TestPKSettlementLiveInspect(t *testing.T) {
	story := os.Getenv("PK_LIVE_STORY")
	if story == "" {
		t.Skip("requires selected PK story")
	}
	c, _, ctx, qq, _, pet := capturedLiveClient(t)
	b := appendPacketBytes(nil, 1, pet)
	b = appendPacketBytes(b, 2, story)
	b = packetNumber(b, 3, 0)
	b = packetNumber(b, 4, 2)
	b = packetNumber(b, 100, 2)
	p, err := c.welfarePacket(ctx, qq, 0x9874, 1, b)
	if err != nil {
		t.Fatal(err)
	}
	body, ok := p.field(4)
	if !ok {
		t.Fatal("missing response body")
	}
	out, _ := json.MarshalIndent(map[string]any{"story_id": story, "body_hex": hex.EncodeToString(body.bytes)}, "", "  ")
	if path := os.Getenv("PK_LIVE_REPORT"); path != "" {
		if err := os.WriteFile(path, out, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Log(string(out))
}

// Explicit opt-in to verify the native settlement command on a selected battle.
func TestPKSettlementLiveSubmitExisting(t *testing.T) {
	story := os.Getenv("PK_LIVE_STORY")
	if os.Getenv("PK_LIVE_SUBMIT_EXISTING") != "1" || story == "" {
		t.Skip("requires explicit selected battle settlement")
	}
	c, _, ctx, qq, _, pet := capturedLiveClient(t)
	p, err := c.welfarePacket(ctx, qq, 0x9760, 1, pkSettleBody(pet, story))
	if err != nil {
		t.Fatal(err)
	}
	result, err := c.getNativePKSettlement(ctx, qq, pet, story)
	if err != nil || !result.EffectVerified {
		t.Fatalf("native settlement not verified: %+v %v", result, err)
	}
	b, _ := p.field(4)
	out, _ := json.MarshalIndent(map[string]any{"settlement": result, "settlement_command": "OidbSvcTrpcTcp.0x9760_1", "response_body_hex": hex.EncodeToString(b.bytes)}, "", "  ")
	if path := os.Getenv("PK_LIVE_REPORT"); path != "" {
		if err := os.WriteFile(path, out, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Log(string(out))
}

// Opt-in mutation: exactly one battle against the explicitly selected friend.
func TestPKSettlementLiveOnce(t *testing.T) {
	friend, target := os.Getenv("PK_LIVE_FRIEND"), os.Getenv("PK_LIVE_FRIEND_PET")
	if os.Getenv("PK_LIVE_START_ONCE") != "1" || friend == "" || target == "" {
		t.Skip("requires explicit single-battle opt-in and target")
	}
	c, _, ctx, qq, _, pet := capturedLiveClient(t)
	before, err := c.GetNativePetCoins(ctx, qq, pet)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.StartPetPK(ctx, qq, pet, friend, target)
	if err != nil {
		t.Fatal(err)
	}
	var start struct {
		Story string `json:"story_id"`
	}
	if err := json.Unmarshal(PetOperationResponse(raw, "pk.start"), &start); err != nil || start.Story == "" {
		t.Fatal("missing battle story")
	}
	t.Logf("started story=%s", start.Story)
	finished := false
	for i := 0; i < 20; i++ {
		time.Sleep(time.Second)
		raw, err = c.GetPetPKStatus(ctx, qq, pet, start.Story)
		if err != nil {
			t.Fatal(err)
		}
		var status struct {
			Known    bool `json:"status_known"`
			Finished bool `json:"finished"`
		}
		if json.Unmarshal(PetOperationResponse(raw, "pk.status"), &status) == nil && status.Known && status.Finished {
			finished = true
			break
		}
	}
	if !finished {
		t.Fatal("battle did not finish within polling limit; do not start another battle")
	}
	raw, err = c.SettlePetPK(ctx, qq, pet, start.Story)
	if err != nil {
		t.Fatal(err)
	}
	var result PKSettlement
	if err := json.Unmarshal(PetOperationResponse(raw, "pk.settle"), &result); err != nil || !result.EffectVerified {
		t.Fatal("settlement not verified")
	}
	after, err := c.GetNativePetCoins(ctx, qq, pet)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.MarshalIndent(map[string]any{"settlement": result, "coins_before": before, "coins_after": after, "coins_delta": after - before}, "", "  ")
	if path := os.Getenv("PK_LIVE_REPORT"); path != "" {
		if err := os.WriteFile(path, out, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Log(string(out))
	// Repeating settlement must resolve the same record without another write.
	raw, err = c.SettlePetPK(ctx, qq, pet, start.Story)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(PetOperationResponse(raw, "pk.settle"), &result); err != nil || !result.AlreadySettled {
		t.Fatal("existing settlement not recognized")
	}
}
