package mokant

import (
	"os"
	"testing"
)

// Opt-in read-only checks; no account or task identifiers are stored in source.
func TestOperationDiagnosticLiveReadOnly(t *testing.T) {
	c, _, ctx, qq, _, petID := capturedLiveClient(t)
	raw, err := c.GetPetOperationCatalog(ctx, qq)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("catalog=%s", raw)
	raw, err = c.GetPetPKFriends(ctx, qq, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("friends=%s", raw)
	if target := os.Getenv("CAPTURE_LIVE_TARGET_PET"); target != "" {
		raw, err = c.GetPetPKPower(ctx, qq, target)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("power=%s", raw)
	}
	if story := os.Getenv("CAPTURE_LIVE_PK_STORY"); story != "" {
		raw, err = c.GetPetPKStatus(ctx, qq, petID, story)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("pk=%s", raw)
	}
	raw, err = c.GetPetActivityStatus(ctx, qq, petID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("activity=%s", raw)
}
