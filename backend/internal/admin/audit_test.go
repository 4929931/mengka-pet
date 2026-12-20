package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"qq-pet/backend/internal/database"
)

func TestAuditLogsRedactionAndPagination(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO users (id, username, password_hash, role) VALUES (1,'912345679','unused','admin');
		INSERT INTO admin_audit_logs (admin_user_id, action, resource_type, resource_id, details) VALUES
		(1,'user.status.update','user','32','{"note":"private"}'),
		(1,'settings.registration.update','system_settings',NULL,'{"token":"private"}'),
		(1,'friends.refresh_batch.start','qq_batch','batch-token','{}'),
		(1,'qq.binding.update','qq','100009','{"qq":"100009"}')`)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(db)
	for i, wantIDs := range [][]string{{"1****9", ""}, {"", "32"}} {
		page := i + 1
		req := httptest.NewRequest(http.MethodGet, "/api/admin/audit-logs?page="+strconv.Itoa(page)+"&page_size=2", nil)
		res := httptest.NewRecorder()
		service.AuditLogs(res, req)
		if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status=%d headers=%v", res.Code, res.Header())
		}
		for _, secret := range []string{"batch-token", "private", "100009", "912345679"} {
			if strings.Contains(res.Body.String(), secret) {
				t.Fatalf("sensitive data returned on page %d", page)
			}
		}
		var body struct {
			Data struct {
				Total    int `json:"total"`
				Page     int `json:"page"`
				PageSize int `json:"page_size"`
				Items    []struct {
					ID         int    `json:"id"`
					ResourceID string `json:"resource_id"`
					Username   string `json:"admin_username"`
					Details    string `json:"details"`
				} `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		got := body.Data
		if got.Page != page || got.Total != 4 || got.PageSize != 2 || len(got.Items) != 2 {
			t.Fatalf("unexpected pagination: %+v", got)
		}
		for j, item := range got.Items {
			if item.ID != 4-i*2-j || item.ResourceID != wantIDs[j] || item.Username != "9*******9" || item.Details != "{}" {
				t.Fatalf("unexpected item on page %d: %+v", page, item)
			}
		}
	}
	var original string
	if err := db.QueryRow("SELECT resource_id FROM admin_audit_logs WHERE resource_type='qq_batch'").Scan(&original); err != nil || original != "batch-token" {
		t.Fatal("audit log data should remain intact")
	}
}
