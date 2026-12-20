package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"

	"qq-pet/backend/internal/admin"
	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/autocontrol"
	"qq-pet/backend/internal/autopk"
	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/response"
	"qq-pet/backend/internal/secure"
	"qq-pet/backend/internal/timeutil"

	"github.com/go-chi/chi/v5"
)

var petSnapshotMu sync.Mutex

func NewRouter(db database.Store, cfg config.Config, logger *slog.Logger, clients ...any) http.Handler {
	mokantClient := mokant.NewClient(cfg, logger)
	var mokantManager *mokant.Manager
	var autoControlScheduler *autocontrol.Scheduler
	var autoPKScheduler *autopk.Scheduler
	for _, item := range clients {
		switch value := item.(type) {
		case *mokant.Client:
			mokantClient = value
		case *mokant.Manager:
			mokantManager = value
		case *autocontrol.Scheduler:
			autoControlScheduler = value
		case *autopk.Scheduler:
			autoPKScheduler = value
		}
	}
	if mokantManager != nil {
		mokantClient = mokant.NewManagerClient(cfg, logger, mokantManager)
	}
	router := chi.NewRouter()
	router.Use(requestIDMiddleware)
	router.Get("/healthz", healthHandler(db))
	router.Get("/api/version", versionHandler(cfg))
	authService := auth.NewService(db, cfg)
	router.Mount("/", authService.Routes())
	adminService := admin.NewService(db)
	router.Get("/api/system/settings", adminService.PublicSettings)
	router.Get("/api/appearance", appearanceHandler(db))
	if mokantManager != nil {
		router.With(authService.RequireAdmin).Get("/api/admin/mokant/status", mokantManagerStatusHandler(mokantManager))
		router.With(authService.RequireAdmin).Post("/api/admin/mokant/connect", mokantManagerConnectionHandler(mokantManager, true))
		router.With(authService.RequireAdmin).Post("/api/admin/mokant/disconnect", mokantManagerConnectionHandler(mokantManager, false))
	} else {
		router.With(authService.RequireAdmin).Get("/api/admin/mokant/status", func(w http.ResponseWriter, r *http.Request) {
			response.JSON(w, http.StatusOK, 0, "ok", mokantClient.Status())
		})
		router.With(authService.RequireAdmin).Post("/api/admin/mokant/connect", mokantConnectHandler(mokantClient))
		router.With(authService.RequireAdmin).Post("/api/admin/mokant/disconnect", mokantDisconnectHandler(mokantClient))
	}
	if mokantManager != nil {
		router.With(authService.RequireAdmin).Get("/api/admin/mokant/nodes", mokantNodesHandler(db, mokantManager))
		router.With(authService.RequireAdmin).Post("/api/admin/mokant/nodes", mokantNodeCreateHandler(db, mokantManager))
		router.With(authService.RequireAdmin).Put("/api/admin/mokant/nodes/{id}", mokantNodeUpdateHandler(db, mokantManager))
		router.With(authService.RequireAdmin).Delete("/api/admin/mokant/nodes/{id}", mokantNodeDeleteHandler(db, mokantManager))
		router.With(authService.RequireAdmin).Post("/api/admin/mokant/nodes/{id}/connect", mokantNodeConnectionHandler(mokantManager, true))
		router.With(authService.RequireAdmin).Post("/api/admin/mokant/nodes/{id}/disconnect", mokantNodeConnectionHandler(mokantManager, false))
		router.With(authService.RequireAdmin).Get("/api/admin/mokant/nodes/{id}/status", mokantNodeStatusHandler(mokantManager))
	}
	router.With(authService.RequireAdmin).Get("/api/admin/mokant/config", mokantConfigGet(db))
	if mokantManager != nil {
		router.With(authService.RequireAdmin).Put("/api/admin/mokant/config", mokantConfigUpdateManager(db, mokantManager))
	} else {
		router.With(authService.RequireAdmin).Put("/api/admin/mokant/config", mokantConfigUpdate(db, mokantClient))
	}
	router.With(authService.RequireAdmin).Get("/api/admin/mokant/bots", mokantBotsHandler(db, mokantClient))
	friendBatch := newFriendRefreshBatch(db, mokantClient)
	router.With(authService.RequireAdmin).Get(friendBatchPath, friendBatch.get)
	router.With(authService.RequireAdmin).Get(friendBatchPath+"/preview", friendBatch.preview)
	router.With(authService.RequireAdmin).Post(friendBatchPath, friendBatch.start)
	router.With(authService.RequireAdmin).Post(friendBatchPath+"/stop", friendBatch.stop)
	router.With(authService.RequireAdmin).Get("/api/admin/qq-accounts/binding-users", qqBindingUsersHandler(db))
	router.With(authService.RequireAdmin).Patch("/api/admin/qq-accounts/{qq}/binding", qqBindingUpdateHandler(db, autoControlScheduler))
	router.With(authService.RequireAdmin).Delete("/api/admin/qq-accounts/{qq}/binding", qqBindingDeleteHandler(db, mokantClient, autoControlScheduler, autoPKScheduler))
	router.With(authService.RequireUser).Get("/api/qq/account", qqAccountHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/qq/account/{qq}/info", qqAccountInfoHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets", petProfilesHandler(db, mokantClient, logger))
	router.With(authService.RequireUser).Get("/api/pets/accounts", petAccountsHandler(db, mokantClient))
	friendsHandler, refreshFriendsHandler, filterPetFriendsHandler, friendRefreshStateHandler, pokeFriendPetHandler, bindFriendPetHandler, friendPetProfileHandler := friendRefreshRoutes(db, mokantClient)
	router.With(authService.RequireUser).Get("/api/pets/{qq}/friends", friendsHandler)
	router.With(authService.RequireUser).Get("/api/pets/{qq}/friend-library", friendLibraryHandler(db))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/friends/refresh", refreshFriendsHandler)
	router.With(authService.RequireUser).Post("/api/pets/{qq}/friends/filter", filterPetFriendsHandler)
	router.With(authService.RequireUser).Get("/api/pets/{qq}/friends/refresh-state", friendRefreshStateHandler)
	router.With(authService.RequireUser).Put("/api/pets/{qq}/friends/{friend_id}/pet-id", bindFriendPetHandler)
	router.With(authService.RequireUser).Get("/api/pets/{qq}/friends/{friend_id}/pet-profile", friendPetProfileHandler)
	router.With(authService.RequireUser).Post("/api/pets/{qq}/friends/{friend_id}/poke", pokeFriendPetHandler)
	router.With(authService.RequireUser).Post("/api/pets/{qq}/friends/{friend_id}/pet-poke", operationPokeFriendPetHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/friends/{friend_id}/feed", feedFriendPetHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/friends/{friend_id}/bathe", friendPetCareHandler(db, mokantClient, true))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/friends/{friend_id}/visit", friendPetCareHandler(db, mokantClient, false))
	router.With(authService.RequireUser).Get("/api/pets/{qq}", petProfileHandler(db, mokantClient, logger))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/operation-catalog", petOperationCatalogHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/pk-friends", petPKFriendsHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/vitals", petVitalsHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/attributes", petDetailsOperationHandler(db, mokantClient, "attributes"))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/fatigue", petDetailsOperationHandler(db, mokantClient, "fatigue"))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/pk-start", startPetPKHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/pk-status", petPKStatusHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/pk-settle", settlePetPKHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/daily-stats", petDailyStatsHandler(db))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/feed", feedPetHandler(db, mokantClient, logger))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/food-purchase", buyPetFoodHandler(db, mokantClient, logger))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/bathe", bathePetHandler(db, mokantClient, logger))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/care-preview", petCarePreviewHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/bath-purchase", buyPetBathItemHandler(db, mokantClient, logger))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/medals", petMedalGalleryHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/interaction-messages", petInteractionMessagesHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/activity-overview", petActivityOverviewHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/activity-options", petActivityOptionsHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/activity-start", startPetActivityHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/activity-settle", settlePetActivityHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/activity-status", petActivityStatusHandler(db, mokantClient, logger))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/activity-recall", manualActivityRecallHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/activity-encourage", encouragePetActivityHandler(db, mokantClient, logger))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/auto-control/inventory", autoControlInventoryHandler(db, mokantClient))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/auto-control/config", autoControlConfigHandler(db, false, autoControlScheduler))
	router.With(authService.RequireUser).Put("/api/pets/{qq}/auto-control/config", autoControlConfigHandler(db, true, autoControlScheduler))
	router.With(authService.RequireUser).Patch("/api/pets/{qq}/auto-control/config", autoControlSwitchHandler(db, autoControlScheduler))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/auto-control/welfare", autoControlWelfareHandler(db, autoControlScheduler))
	router.With(authService.RequireUser).Patch("/api/pets/{qq}/auto-control/welfare", autoControlWelfareHandler(db, autoControlScheduler))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/auto-control/welfare/claim", manualPetHandler(db, autoControlScheduler, "welfare"))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/coin-bag/claim", manualPetHandler(db, autoControlScheduler, "coin-bag"))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/friends/touch-spark", manualPetHandler(db, autoControlScheduler, "touch"))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/auto-control/rhythm", autoControlRhythmHandler(db, autoControlScheduler))
	router.With(authService.RequireUser).Put("/api/pets/{qq}/auto-control/rhythm", autoControlRhythmHandler(db, autoControlScheduler))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/auto-control/state", autoControlStateHandler(db))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/auto-control/logs", autoControlLogsHandler(db))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/auto-control/reset-daily-plan", autoControlResetDailyPlanHandler(db))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/auto-pk/config", autoPKConfigHandler(db, autoPKScheduler, false))
	router.With(authService.RequireUser).Put("/api/pets/{qq}/auto-pk/config", autoPKConfigHandler(db, autoPKScheduler, true))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/auto-pk/start", autoPKStartHandler(db, autoPKScheduler))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/auto-pk/stop", autoPKStopHandler(db, autoPKScheduler))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/auto-pk/state", autoPKStateHandler(db, autoPKScheduler))
	router.With(authService.RequireUser).Get("/api/pets/{qq}/auto-pk/logs", autoPKLogsHandler(db))
	router.With(authService.RequireUser).Post("/api/pets/{qq}/auto-pk/hire/run", manualHirePKHandler(db, autoPKScheduler))
	router.With(authService.RequireUser).Get("/api/qq/account/nodes", qqAccountNodesHandler(db))
	router.With(authService.RequireUser).Get("/api/qq/account/options", qqAccountOptionsHandler(mokantClient))
	router.With(authService.RequireUser).Post("/api/qq/account/add", qqAccountAddHandler(db, mokantClient))
	router.With(authService.RequireUser).Patch("/api/qq/account/{qq}", qqAccountUpdateHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/login", qqAccountLoginHandler(db, mokantClient, autoControlScheduler))
	router.With(authService.RequireUser).Get("/api/qq/account/{qq}/security-methods", qqSecurityMethodsHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/security-qr", qqSecurityQRHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/security-qr/status", qqSecurityQRStatusHandler(db, mokantClient, autoControlScheduler))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/security-confirm", qqSecurityConfirmHandler(db, mokantClient, autoControlScheduler))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/security-sms", qqSecuritySMSHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/security-sms/check", qqSecuritySMSCheckHandler(db, mokantClient, autoControlScheduler))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/security-slider", qqSecuritySliderHandler(db, mokantClient, autoControlScheduler))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/register-captcha", qqRegisterCaptchaHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/captcha-heartbeat", qqCaptchaHeartbeatHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/identity-captcha", qqIdentityCaptchaHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/identity-phone", qqIdentityPhoneHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/identity-sms/confirm", qqIdentitySMSConfirmHandler(db, mokantClient, autoControlScheduler))
	// TCaptcha.js 是公共资源代理，滑块 iframe 场景不要求登录态
	router.Get("/api/qq/account/{qq}/security-slider/tcaptcha.js", qqTCaptchaJSHandler(db, mokantClient))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/captcha-proxy", qqCaptchaProxyHandler(db, mokantClient))
	router.With(authService.RequireUser).Handle("/api/qq/captcha-proxy/{qq}/*", qqCaptchaBrowserProxyHandler(db, mokantClient))
	router.With(authService.RequireUser).Handle("/api/qq/captcha-static/{qq}/*", qqCaptchaStaticProxyHandler(db, mokantClient))
	// 框架滑块托管页（HTTP）同源反代，仅转发 /openapi/captcha/ 下的 GET/POST。
	// 不挂登录态：框架托管页提交结果用 credentials:'omit'，且 uuid 一次性、白名单严格限定路径。
	router.Handle("/api/qq/captcha-host/{qq}/*", qqCaptchaHostProxyHandler(db))
	router.With(authService.RequireUser).Post("/api/qq/account/{qq}/offline", qqAccountOfflineHandler(db, mokantClient))
	router.With(authService.RequireUser).Delete("/api/qq/account/{qq}", qqAccountDeleteHandler(db, mokantClient, autoControlScheduler, autoPKScheduler))
	if mokantManager != nil {
		mokantManager.SetEventHandler(qqOfflineAutoReconnect(db, mokantClient, autoControlScheduler))
	}
	return router
}

type petProfileItem struct {
	QQNumber      string           `json:"qq_number"`
	QQNickname    string           `json:"qq_nickname"`
	Profile       any              `json:"profile"`
	Vitals        any              `json:"vitals"`
	Attributes    any              `json:"attributes"`
	Power         *int64           `json:"power"`
	BaselinePower *int64           `json:"baseline"`
	DominantType  *int64           `json:"dominant_type"`
	PowerChange   int64            `json:"power_change"`
	Fatigue       petFatigueStatus `json:"fatigue"`
}

type petFatigueStatus struct {
	TodayHours  float64 `json:"todayHours"`
	SchoolHours float64 `json:"schoolHours"`
	WorkHours   float64 `json:"workHours"`
}

func loadPetFatigueStatus(ctx context.Context, db database.Store, bindingID int64) (petFatigueStatus, error) {
	config, err := autocontrol.LoadConfig(ctx, db, bindingID)
	if err != nil {
		return petFatigueStatus{}, err
	}
	if config.LastResetDate != timeutil.Current().Format("2006-01-02") {
		return petFatigueStatus{}, nil
	}
	schoolSeconds := config.SchoolDurationUsed
	workSeconds := config.WorkDurationUsed
	// 官方“今日学习/打工小时”包含当前正在进行的活动；已完成时长在 school/work_duration_executed，
	// 进行中时长需要从 states 表的活动开始时间（last_run_at）补算，否则上课期间页面始终显示 0。
	var running int
	var activity, storyID, lastRun string
	var durationSec int64
	if scanErr := db.QueryRowContext(ctx, `SELECT running, COALESCE(current_activity,''), COALESCE(current_story_id,''), activity_started_at, COALESCE(current_duration_seconds,0) FROM pet_auto_control_states WHERE qq_binding_id = ?`, bindingID).Scan(&running, &activity, &storyID, &lastRun, &durationSec); scanErr == nil && running == 1 && storyID != "" && lastRun != "" {
		if start, perr := time.Parse(time.RFC3339, lastRun); perr == nil {
			elapsed := int64(timeutil.Current().Sub(start).Seconds())
			if durationSec > 0 && elapsed > durationSec {
				elapsed = durationSec
			}
			if elapsed > 0 {
				switch activity {
				case "school":
					schoolSeconds += elapsed
				case "work":
					workSeconds += elapsed
				}
			}
		}
	}
	schoolHours := float64(schoolSeconds) / 3600
	workHours := float64(workSeconds) / 3600
	return petFatigueStatus{TodayHours: schoolHours + workHours, SchoolHours: schoolHours, WorkHours: workHours}, nil
}

type petIdentity struct {
	ID     string
	Name   string
	Avatar string
}

type petMetricChanges struct {
	Gold       int64            `json:"gold"`
	Attributes map[string]int64 `json:"attributes"`
}

func petNumericMetrics(attributes, vitals any) (map[string]int64, int64, bool) {
	values := make(map[string]int64)
	var gold int64
	var hasGold bool
	var visit func(any)
	visit = func(value any) {
		switch item := value.(type) {
		case map[string]any:
			// 属性项形如 {name, value}；value 可能是 float64（JSON 解析）或 int（atoi 构造），都要认。
			if name, ok := item["name"].(string); ok && strings.TrimSpace(name) != "" {
				switch number := item["value"].(type) {
				case float64:
					values[name] = int64(number)
				case int:
					values[name] = int64(number)
				case int64:
					values[name] = number
				}
			}
			for key, child := range item {
				if key == "gold" || key == "coins" {
					switch number := child.(type) {
					case float64:
						gold = int64(number)
						hasGold = true
					case int:
						gold = int64(number)
						hasGold = true
					case int64:
						gold = number
						hasGold = true
					}
				}
				visit(child)
			}
		case []any:
			for _, child := range item {
				visit(child)
			}
		}
	}
	visit(attributes)
	visit(vitals)
	return values, gold, hasGold
}

func savePetMetricChanges(ctx context.Context, db database.Store, bindingID int64, attributes, vitals any) (petMetricChanges, error) {
	current, gold, hasGold := petNumericMetrics(attributes, vitals)
	var baselineJSON sql.NullString
	var baselineGold sql.NullInt64
	if err := db.QueryRowContext(ctx, "SELECT baseline_attributes, baseline_gold FROM pet_profiles WHERE qq_binding_id = ?", bindingID).Scan(&baselineJSON, &baselineGold); err != nil {
		return petMetricChanges{}, err
	}
	changes := petMetricChanges{Attributes: make(map[string]int64)}
	var baseline map[string]int64
	if baselineJSON.Valid {
		_ = json.Unmarshal([]byte(baselineJSON.String), &baseline)
	} else if len(current) > 0 {
		encoded, err := json.Marshal(current)
		if err != nil {
			return changes, err
		}
		if _, err := db.ExecContext(ctx, "UPDATE pet_profiles SET baseline_attributes = ?, updated_at = ? WHERE qq_binding_id = ?", string(encoded), time.Now(), bindingID); err != nil {
			return changes, err
		}
		baseline = current
	}
	if !baselineGold.Valid && hasGold {
		if _, err := db.ExecContext(ctx, "UPDATE pet_profiles SET baseline_gold = ?, updated_at = ? WHERE qq_binding_id = ?", gold, time.Now(), bindingID); err != nil {
			return changes, err
		}
		baselineGold = sql.NullInt64{Int64: gold, Valid: true}
	}
	for name, value := range current {
		if previous, ok := baseline[name]; ok && value != previous {
			changes.Attributes[name] = value - previous
		}
	}
	if hasGold && baselineGold.Valid && gold != baselineGold.Int64 {
		changes.Gold = gold - baselineGold.Int64
	}
	return changes, nil
}

func savePetDailySnapshot(ctx context.Context, db database.Store, bindingID int64, attributes, vitals any, power int64) error {
	petSnapshotMu.Lock()
	defer petSnapshotMu.Unlock()
	metrics, gold, hasGold := petNumericMetrics(attributes, vitals)
	encoded, err := json.Marshal(metrics)
	if err != nil {
		return err
	}
	date := timeutil.Current().Format("2006-01-02")
	var goldValue any
	if hasGold {
		goldValue = gold
	}
	_, err = db.ExecContext(ctx, `INSERT INTO pet_daily_snapshots (qq_binding_id, snapshot_date, attributes, gold, pk_power, updated_at)
		VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(qq_binding_id, snapshot_date) DO UPDATE SET attributes = excluded.attributes, gold = excluded.gold, pk_power = excluded.pk_power, updated_at = CURRENT_TIMESTAMP`, bindingID, date, string(encoded), goldValue, power)
	return err
}

func petDailyStatsHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		rangeValue := r.URL.Query().Get("range")
		if rangeValue != "30d" {
			rangeValue = "7d"
		}
		days := 7
		if rangeValue == "30d" {
			days = 30
		}
		var bindingID int64
		if err := db.QueryRowContext(r.Context(), "SELECT id FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&bindingID); err != nil {
			response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
			return
		}
		startDate := timeutil.Current().AddDate(0, 0, -(days - 1)).Format("2006-01-02")
		rows, err := db.QueryContext(r.Context(), `SELECT snapshot_date, attributes, gold, pk_power FROM pet_daily_snapshots WHERE qq_binding_id = ? AND snapshot_date >= ? ORDER BY snapshot_date`, bindingID, startDate)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "每日数据加载失败", nil)
			return
		}
		defer rows.Close()
		items := make([]map[string]any, 0)
		for rows.Next() {
			var date, encoded string
			var gold, power sql.NullInt64
			if rows.Scan(&date, &encoded, &gold, &power) != nil {
				continue
			}
			var attributes map[string]int64
			if json.Unmarshal([]byte(encoded), &attributes) != nil {
				attributes = map[string]int64{}
			}
			item := map[string]any{"date": date, "attributes": attributes, "gold": nil, "power": nil}
			if gold.Valid {
				item["gold"] = gold.Int64
			}
			if power.Valid {
				item["power"] = power.Int64
			}
			items = append(items, item)
		}
		response.JSON(w, http.StatusOK, 0, "ok", items)
	}
}

type petAccountItem struct {
	QQNumber         string        `json:"qq_number"`
	Nickname         string        `json:"nickname"`
	ServiceMonths    int64         `json:"service_months"`
	ServiceExpiresAt string        `json:"service_expires_at"`
	Expired          bool          `json:"expired"`
	Online           bool          `json:"online"`
	NodeID           int64         `json:"node_id"`
	NodeName         string        `json:"node_name"`
	NodeStatus       mokant.Status `json:"node_status"`
}

// parseSingleMokantBot 解析 get_bot_info 返回的单个 BotInfo（兼容外层 data 包裹）。
func parseSingleMokantBot(data []byte) *mokantBot {
	if len(data) == 0 {
		return nil
	}
	var raw any
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	if object, ok := raw.(map[string]any); ok {
		if _, isBot := object["self_id"]; !isBot {
			if d, exists := object["data"]; exists {
				raw = d
			}
		}
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var b mokantBot
	if json.Unmarshal(encoded, &b) != nil {
		return nil
	}
	return &b
}

func petAccountsHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		rows, err := db.QueryContext(r.Context(), "SELECT q.qq_number, q.node_id, q.service_months, COALESCE(q.service_expires_at, ''), COALESCE(p.pet_name, '') FROM qq_bindings q LEFT JOIN pet_profiles p ON p.qq_binding_id = q.id WHERE q.user_id = ? ORDER BY q.id DESC", user.ID)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "账号列表加载失败", nil)
			return
		}
		defer rows.Close()
		items := make([]petAccountItem, 0)
		for rows.Next() {
			var item petAccountItem
			var cachedNickname string
			if err := rows.Scan(&item.QQNumber, &item.NodeID, &item.ServiceMonths, &item.ServiceExpiresAt, &cachedNickname); err != nil {
				continue
			}
			item.Nickname = cachedNickname
			if item.Nickname == "" {
				item.Nickname = item.QQNumber
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "账号列表加载失败", nil)
			return
		}
		// 好友管理只需要账号选择项，不等框架查询在线状态，也不触发设备自愈。
		if r.URL.Query().Get("cached") == "1" {
			response.JSON(w, http.StatusOK, 0, "ok", items)
			return
		}
		// 在线状态逐账号查询：用 get_bot_info（单账号），不再依赖全量 get_bot_list。
		// 全量接口会在节点上任一账号绑定了已删除的设备配置时整体失败，导致本账号也被误判离线；
		// 单账号查询相互隔离，节点上的其它坏账号不影响本账号状态。
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for index := range items {
			nodeID := items[index].NodeID
			selfID, perr := strconv.ParseInt(items[index].QQNumber, 10, 64)
			if perr != nil {
				continue
			}
			nodeClient, nodeErr := client.Node(nodeID)
			if nodeErr != nil {
				continue
			}
			wg.Add(1)
			go func(i int, nc *mokant.Client, sid int64) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				cctx, ccancel := context.WithTimeout(r.Context(), 6*time.Second)
				defer ccancel()
				info, ierr := nc.GetBotInfo(cctx, sid)
				if ierr != nil {
					return
				}
				if b := parseSingleMokantBot(info); b != nil {
					if b.Nickname != "" {
						items[i].Nickname = b.Nickname
					}
					items[i].Online = b.Status == 1
				}
			}(index, nodeClient, selfID)
		}
		wg.Wait()
		response.JSON(w, http.StatusOK, 0, "ok", items)
	}
}

func writePetReadError(w http.ResponseWriter, err error, subject string) {
	switch {
	case errors.Is(err, mokant.ErrPetActionRemoved):
		response.JSON(w, http.StatusBadGateway, 5035, "当前节点已移除"+subject+"接口", nil)
	case errors.Is(err, mokant.ErrNotConnected):
		response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
	default:
		response.JSON(w, http.StatusBadGateway, 5032, subject+"加载失败", nil)
	}
}

func writeCachedPetProfile(w http.ResponseWriter, ctx context.Context, db database.Store, qq string, bindingID int64, fatigue petFatigueStatus, reason string) bool {
	var petID, petName, avatar string
	var power, baseline, dominantType *int64
	err := db.QueryRowContext(ctx, "SELECT pet_id, pet_name, avatar_url, pk_power, baseline_pk_power, dominant_type FROM pet_profiles WHERE qq_binding_id = ?", bindingID).Scan(&petID, &petName, &avatar, &power, &baseline, &dominantType)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		response.JSON(w, http.StatusInternalServerError, 9002, "宠物资料缓存读取失败", nil)
		return true
	}
	if strings.TrimSpace(petID) == "" {
		return false
	}
	response.JSON(w, http.StatusOK, 0, "ok", map[string]any{
		"qq_number": qq, "qq_nickname": "", "profile": map[string]any{"pet_id": petID, "pet_name": petName, "avatar_url": avatar},
		"vitals": nil, "attributes": nil, "metric_changes": petMetricChanges{Attributes: map[string]int64{}},
		"power": power, "baseline": baseline, "dominant_type": dominantType, "power_change": int64(0),
		"fatigue": fatigue, "cached": true, "profile_notice": reason,
	})
	return true
}

func petProfileHandler(db database.Store, client *mokant.Client, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || !validQQ(qq) {
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		var bindingID, nodeID int64
		if err := db.QueryRowContext(r.Context(), "SELECT id, node_id FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&bindingID, &nodeID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
			} else {
				response.JSON(w, http.StatusInternalServerError, 9002, "账号绑定校验失败", nil)
			}
			return
		}
		fatigue, fatigueErr := loadPetFatigueStatus(r.Context(), db, bindingID)
		if fatigueErr != nil {
			logger.Error("宠物今日执行统计读取失败", "binding_id", bindingID, "error", fatigueErr)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if node, err := client.Node(nodeID); err == nil {
			checkCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			info, statusErr := node.GetBotInfo(checkCtx, selfID)
			stop()
			if bot := parseSingleMokantBot(info); statusErr == nil && bot != nil && bot.Status == 0 {
				if !writeCachedPetProfile(w, r.Context(), db, qq, bindingID, fatigue, "QQ 当前离线") {
					response.JSON(w, http.StatusServiceUnavailable, 5031, "QQ 当前离线，且没有已保存的宠物资料", nil)
				}
				return
			}
		}
		profileData, err := client.GetPetProfile(ctx, selfID)
		if err != nil {
			reason := "实时宠物资料暂时无法获取"
			if errors.Is(err, mokant.ErrPetActionRemoved) {
				reason = "当前节点已移除宠物资料接口"
			}
			if !writeCachedPetProfile(w, r.Context(), db, qq, bindingID, fatigue, reason) {
				writePetReadError(w, err, "宠物资料")
			}
			return
		}
		identity, err := syncPetIdentity(r.Context(), db, user.ID, qq, profileData)
		if err != nil {
			logger.Error("宠物资料保存失败", "binding_id", bindingID, "error", err)
			response.JSON(w, http.StatusInternalServerError, 9002, "宠物资料保存失败", nil)
			return
		}
		profile := normalizePetProfile(profileData)

		// 性能：护理状态、属性、学园三维原本是串行、且 school overview 重复调用两次。
		// 这里改为并行拉取，并用一次 school overview 同时填充 vitals 三维与 attributes 数组。
		var (
			vitalsRaw, attrsRaw, schoolRaw json.RawMessage
			vitalsErr, attrsErr, schoolErr error
		)
		var wg sync.WaitGroup
		wg.Add(3)
		go func() { defer wg.Done(); vitalsRaw, vitalsErr = client.GetPetVitals(ctx, selfID, identity.ID) }()
		go func() { defer wg.Done(); attrsRaw, attrsErr = client.GetPetAttributes(ctx, selfID, identity.ID) }()
		go func() {
			defer wg.Done()
			schoolRaw, schoolErr = client.GetPetActivityOverview(ctx, selfID, identity.ID, "school")
		}()
		wg.Wait()

		var vitals any
		if vitalsErr == nil {
			vitals = normalizeVitals(vitalsRaw)
		}
		var attributes any
		if attrsErr == nil {
			attributes = unwrapActionResult(attrsRaw)
		}
		if schoolErr == nil && mokant.PetOperationResponse(schoolRaw, "activity.overview") == nil {
			var vroot struct {
				Data struct {
					Response struct {
						Attributes struct {
							Field1 struct {
								Name  string `json:"name"`
								Value string `json:"value"`
							} `json:"field_1"`
							Field2 struct {
								Name  string `json:"name"`
								Value string `json:"value"`
							} `json:"field_2"`
							Field3 struct {
								Name  string `json:"name"`
								Value string `json:"value"`
							} `json:"field_3"`
						} `json:"attributes"`
					} `json:"response"`
				} `json:"data"`
			}
			if json.Unmarshal(schoolRaw, &vroot) == nil && vroot.Data.Response.Attributes.Field1.Name != "" {
				attrs := vroot.Data.Response.Attributes
				attributes = map[string]any{"attributes": []any{
					map[string]any{"name": attrs.Field1.Name, "value": atoi(attrs.Field1.Value)},
					map[string]any{"name": attrs.Field2.Name, "value": atoi(attrs.Field2.Value)},
					map[string]any{"name": attrs.Field3.Name, "value": atoi(attrs.Field3.Value)},
				}}
				if vm, ok := vitals.(map[string]any); ok {
					vm["strength"] = atoi(attrs.Field1.Value)
					vm["intelligence"] = atoi(attrs.Field2.Value)
					vm["charm"] = atoi(attrs.Field3.Value)
				}
			} else {
				logger.Info("activity-overview parse failed", "raw", string(schoolRaw[:min(300, len(schoolRaw))]))
			}
		}
		metricChanges, _ := savePetMetricChanges(r.Context(), db, bindingID, attributes, vitals)
		power, baseline, dominantType, powerChange, _ := refreshPetPower(ctx, db, client, bindingID, selfID, identity.ID)
		if power != nil {
			_ = savePetDailySnapshot(r.Context(), db, bindingID, attributes, vitals, *power)
		}
		response.JSON(w, http.StatusOK, 0, "ok", map[string]any{"qq_number": qq, "qq_nickname": "", "profile": profile, "vitals": vitals, "attributes": attributes, "metric_changes": metricChanges, "power": power, "baseline": baseline, "dominant_type": dominantType, "power_change": powerChange, "fatigue": fatigue})
	}
}

func petProfilesHandler(db database.Store, client *mokant.Client, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		rows, err := db.QueryContext(r.Context(), "SELECT qq_number FROM qq_bindings WHERE user_id = ? ORDER BY id DESC", user.ID)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "宠物资料加载失败", nil)
			return
		}
		defer rows.Close()
		var qqNumbers []string
		for rows.Next() {
			var qq string
			if err := rows.Scan(&qq); err != nil {
				response.JSON(w, http.StatusInternalServerError, 9002, "宠物资料加载失败", nil)
				return
			}
			qqNumbers = append(qqNumbers, qq)
		}
		if err := rows.Err(); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "宠物资料加载失败", nil)
			return
		}
		botsData, err := client.ListBots(r.Context())
		if err != nil {
			if errors.Is(err, mokant.ErrNotConnected) {
				response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
				return
			}
			response.JSON(w, http.StatusBadGateway, 5032, "在线账号列表获取失败", nil)
			return
		}
		bots, valid := parseMokantBots(botsData)
		if !valid {
			response.JSON(w, http.StatusBadGateway, 5033, "萌卡框架返回的账号列表格式无效", nil)
			return
		}
		bound := make(map[string]bool, len(qqNumbers))
		for _, qq := range qqNumbers {
			bound[qq] = true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		items := make([]petProfileItem, 0)
		eligible, removed := 0, 0
		for _, bot := range bots {
			qq := strconv.FormatInt(bot.SelfID, 10)
			if bot.Status != 1 || !bound[qq] {
				continue
			}
			eligible++
			data, profileErr := client.GetPetProfile(ctx, bot.SelfID)
			if errors.Is(profileErr, mokant.ErrPetActionRemoved) {
				removed++
			}
			if profileErr != nil || len(data) == 0 {
				continue
			}
			var profile any
			if err := json.Unmarshal(data, &profile); err != nil {
				logger.Error("萌卡框架宠物资料原始响应格式无效", "action", "get_pet_profile", "self_id", bot.SelfID, "error", err, "raw_response", string(data))
				continue
			}
			if mokant.PetOperationResponse(data, "profile") != nil {
				profile = normalizePetProfile(data)
			}
			identity, err := syncPetIdentity(ctx, db, user.ID, qq, data)
			if err != nil {
				logger.Error("宠物资料保存失败", "qq", qq, "error", err)
				continue
			}
			var vitals any
			if vitalsData, vitalsErr := client.GetPetVitals(ctx, bot.SelfID, identity.ID); vitalsErr == nil && len(vitalsData) > 0 {
				vitals = normalizeVitals(vitalsData)
			}
			var attributes any
			if attributesData, attributesErr := client.GetPetAttributes(ctx, bot.SelfID, identity.ID); attributesErr == nil && len(attributesData) > 0 {
				attributes = unwrapActionResult(attributesData)
			}
			// 调 activity-overview 获取力量/智力/魅力并转成数组
			if vo, e := client.GetPetActivityOverview(ctx, bot.SelfID, identity.ID, "school"); e == nil && mokant.PetOperationResponse(vo, "activity.overview") == nil {
				var vroot struct {
					Data struct {
						Response struct {
							Attributes struct {
								Field1 struct {
									Name  string `json:"name"`
									Value string `json:"value"`
								} `json:"field_1"`
								Field2 struct {
									Name  string `json:"name"`
									Value string `json:"value"`
								} `json:"field_2"`
								Field3 struct {
									Name  string `json:"name"`
									Value string `json:"value"`
								} `json:"field_3"`
							} `json:"attributes"`
						} `json:"response"`
					} `json:"data"`
				}
				if json.Unmarshal(vo, &vroot) == nil && vroot.Data.Response.Attributes.Field1.Name != "" {
					attributes = map[string]any{"attributes": []any{
						map[string]any{"name": vroot.Data.Response.Attributes.Field1.Name, "value": atoi(vroot.Data.Response.Attributes.Field1.Value)},
						map[string]any{"name": vroot.Data.Response.Attributes.Field2.Name, "value": atoi(vroot.Data.Response.Attributes.Field2.Value)},
						map[string]any{"name": vroot.Data.Response.Attributes.Field3.Name, "value": atoi(vroot.Data.Response.Attributes.Field3.Value)},
					}}
				}
			}
			var bindingID int64
			_ = db.QueryRowContext(ctx, "SELECT id FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&bindingID)
			fatigue, fatigueErr := loadPetFatigueStatus(ctx, db, bindingID)
			if fatigueErr != nil {
				logger.Error("宠物今日执行统计读取失败", "binding_id", bindingID, "error", fatigueErr)
			}
			power, baseline, dominantType, powerChange, _ := refreshPetPower(ctx, db, client, bindingID, bot.SelfID, identity.ID)
			if power != nil {
				_ = savePetDailySnapshot(ctx, db, bindingID, attributes, vitals, *power)
			}
			items = append(items, petProfileItem{QQNumber: qq, QQNickname: bot.Nickname, Profile: profile, Vitals: vitals, Attributes: attributes, Power: power, BaselinePower: baseline, DominantType: dominantType, PowerChange: powerChange, Fatigue: fatigue})
		}
		if eligible > 0 && eligible == removed {
			writePetReadError(w, mokant.ErrPetActionRemoved, "宠物资料")
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", items)
	}
}

func findCatalogID(data []byte, name, idKey string) string {
	var value any
	if json.Unmarshal(data, &value) != nil {
		return ""
	}
	var walk func(any) string
	walk = func(item any) string {
		switch typed := item.(type) {
		case map[string]any:
			itemName, _ := typed["name"].(string)
			if strings.TrimSpace(itemName) == strings.TrimSpace(name) {
				switch id := typed[idKey].(type) {
				case string:
					return id
				case float64:
					return strconv.FormatInt(int64(id), 10)
				}
			}
			for _, child := range typed {
				if found := walk(child); found != "" {
					return found
				}
			}
		case []any:
			for _, child := range typed {
				if found := walk(child); found != "" {
					return found
				}
			}
		}
		return ""
	}
	if found := walk(value); found != "" {
		return found
	}
	return name
}

// normalizeInteractionMessages 把互动记录的 field_* 结构映射成前端期望的字段
// normalizeMedalGallery 把 qqpet_get_medal_gallery 的 tabs[].categories[].medals 展平成前端可识别的数组。
// 每个勋章的核心字段在 info 里；前端用 acquired / equipped，故同时映射 is_owned→acquired、is_equipped→equipped。
func normalizeMedalGallery(data []byte) any {
	if mokant.PetOperationResponse(data, "medals") != nil {
		return unwrapActionResult(data)
	}
	var root struct {
		Data struct {
			Response struct {
				Tabs []struct {
					Categories []struct {
						Medals []struct {
							Info struct {
								MedalID     string `json:"medal_id"`
								Name        string `json:"name"`
								IconURL     string `json:"icon_url"`
								Description string `json:"description"`
								Detail      string `json:"description_detail"`
								Toast       string `json:"toast_text"`
								Level       int64  `json:"level"`
								Category    int64  `json:"category"`
								Field5      string `json:"field_5"`
							} `json:"info"`
							IsOwned        bool   `json:"is_owned"`
							IsEquipped     bool   `json:"is_equipped"`
							ObtainTime     string `json:"obtain_time"`
							CurrentCount   string `json:"current_count"`
							RequireCount   string `json:"require_count"`
							ObtainRateText string `json:"obtain_rate_text"`
						} `json:"medals"`
					} `json:"categories"`
				} `json:"tabs"`
			} `json:"response"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &root) != nil {
		return unwrapActionResult(data)
	}
	out := []map[string]any{}
	for _, tab := range root.Data.Response.Tabs {
		for _, cat := range tab.Categories {
			for _, m := range cat.Medals {
				out = append(out, map[string]any{
					"medal_id":         m.Info.MedalID,
					"name":             m.Info.Name,
					"icon_url":         m.Info.IconURL,
					"image_url":        m.Info.IconURL,
					"description":      m.Info.Description,
					"detail":           m.Info.Detail,
					"toast_text":       m.Info.Toast,
					"level":            m.Info.Level,
					"category":         m.Info.Category,
					"category_name":    m.Info.Field5,
					"acquired":         m.IsOwned,
					"is_owned":         m.IsOwned,
					"equipped":         m.IsEquipped,
					"is_equipped":      m.IsEquipped,
					"obtain_time":      m.ObtainTime,
					"current_count":    m.CurrentCount,
					"require_count":    m.RequireCount,
					"obtain_rate_text": m.ObtainRateText,
				})
			}
		}
	}
	return map[string]any{"medals": out, "count": len(out)}
}

// normalizeInteractionMessages 把 qqpet_get_interaction_history 的返回解析成前端互动记录数组。
func normalizeInteractionMessages(data []byte) any {
	if mokant.PetOperationResponse(data, "interactions") != nil {
		return unwrapActionResult(data)
	}
	asString := func(v any) string {
		switch t := v.(type) {
		case string:
			return t
		case float64:
			return strconv.FormatInt(int64(t), 10)
		}
		return ""
	}
	var root struct {
		Data struct {
			Response struct {
				HasMore  bool             `json:"has_more"`
				Messages []map[string]any `json:"messages"`
			} `json:"response"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		var v any
		json.Unmarshal(data, &v)
		return v
	}
	out := []map[string]any{}
	for _, m := range root.Data.Response.Messages {
		userID := asString(m["field_1"])
		// field_2 = 富文本片段 JSON 数组字符串（含 text / font_weight）
		segs := []interactionSegment{}
		if raw := asString(m["field_2"]); raw != "" {
			_ = json.Unmarshal([]byte(raw), &segs)
		}
		if len(segs) == 0 {
			segs = []interactionSegment{{Text: asString(m["field_5"])}}
		}
		// field_3 = 毫秒时间戳字符串
		timestamp := int64(0)
		if t := asString(m["field_3"]); t != "" {
			timestamp, _ = strconv.ParseInt(t, 10, 64)
		}
		// field_4 = UUID（message_id）
		messageID := asString(m["field_4"])
		// field_11.field_1.field_1 = 对方宠物名；field_11.field_21.field_1 = 关联活动ID
		petName := ""
		storyID := ""
		if f11, ok := m["field_11"].(map[string]any); ok {
			if f1, ok := f11["field_1"].(map[string]any); ok {
				petName = asString(f1["field_1"])
			}
			if f21, ok := f11["field_21"].(map[string]any); ok {
				storyID = asString(f21["field_1"])
			}
		}
		out = append(out, map[string]any{
			"user_id":    userID,
			"pet_name":   petName,
			"segments":   segs,
			"timestamp":  timestamp,
			"message_id": messageID,
			"event_type": inferInteractionEventType(storyID, segs),
		})
	}
	return map[string]any{"has_more": root.Data.Response.HasMore, "limit": len(out), "messages": out}
}

type interactionSegment struct {
	Text       string `json:"text"`
	FontWeight string `json:"font_weight"`
}

// inferInteractionEventType 推断互动事件类型：1喂食、2来访、4抚摸、6900 PK，默认来访。
func inferInteractionEventType(storyID string, segs []interactionSegment) int {
	if strings.HasPrefix(storyID, "6900") {
		return 6900
	}
	text := ""
	for _, s := range segs {
		text += s.Text
	}
	switch {
	case strings.Contains(text, "喂"):
		return 1
	case strings.Contains(text, "摸"):
		return 4
	case strings.Contains(text, "PK") || strings.Contains(text, "对战"):
		return 6900
	default:
		return 2
	}
}

// unwrapActionResult 从 action_result 里提取 data.response 给前端
func unwrapActionResult(data []byte) any {
	var root struct {
		Data struct {
			Response json.RawMessage `json:"response"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &root); err != nil || len(root.Data.Response) == 0 {
		var v any
		json.Unmarshal(data, &v)
		return v
	}
	var v any
	json.Unmarshal(root.Data.Response, &v)
	return v
}

// normalizeVitals 把 qqpet_get_numeric_metrics 的原始返回解析成前端期望的字段
func normalizeVitals(data []byte) any {
	if mokant.PetOperationResponse(data, "vitals") != nil {
		return unwrapActionResult(data)
	}
	var root struct {
		Data struct {
			Response struct {
				Items []struct {
					MsgType int    `json:"msg_type"`
					Payload string `json:"payload"`
				} `json:"items"`
			} `json:"response"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		slog.Default().Error("normalizeVitals unmarshal error", "error", err)
		return nil
	}
	slog.Default().Info("normalizeVitals items", "count", len(root.Data.Response.Items))
	result := map[string]any{}
	for _, item := range root.Data.Response.Items {
		raw, err := base64.StdEncoding.DecodeString(item.Payload)
		if err != nil {
			continue
		}
		switch item.MsgType {
		case 5: // 金币
			if v := parseVarint(raw, 1); v > 0 {
				result["gold"] = v
			}
		case 3: // 等级
			if v := parseVarint(raw, 1); v > 0 {
				result["level"] = v
			}
		case 9: // 照料状态：真实值在结构化 field3.field1（条目按 field6 分类），field_2 字符串只是官方环形展示的综合进度，与真实值不符，不使用
			if moodV, hungerV, cleanV, totalV, gotCare := parseCareVitalsPB(raw); gotCare {
				result["mood"] = int64(moodV)
				result["hunger"] = int64(hungerV)
				result["cleanliness"] = int64(cleanV)
				result["total"] = int64(totalV)
			}
		}
	}
	return result
}

// pbVarint 从 buf 起始处读取一个 varint，返回值与占用字节数。
func pbVarint(buf []byte) (int64, int) {
	var v int64
	i := 0
	for shift := 0; shift < 64; shift += 7 {
		if i >= len(buf) {
			return 0, i
		}
		b := buf[i]
		i++
		v |= int64(b&0x7f) << shift
		if b&0x80 == 0 {
			return v, i
		}
	}
	return v, i
}

// pbWalk 遍历 protobuf 顶层字段，对每个字段调用 cb(field, wireType, rawValue)；cb 返回 false 提前终止。
func pbWalk(buf []byte, cb func(field int, wt int, val []byte) bool) {
	i := 0
	for i < len(buf) {
		tag, n := pbVarint(buf[i:])
		if n <= 0 {
			return
		}
		i += n
		field := int(tag >> 3)
		wt := int(tag & 7)
		switch wt {
		case 0:
			if i >= len(buf) {
				return
			}
			_, n1 := pbVarint(buf[i:])
			if n1 <= 0 {
				return
			}
			if !cb(field, wt, buf[i:i+n1]) {
				return
			}
			i += n1
		case 1:
			if i+8 > len(buf) {
				return
			}
			if !cb(field, wt, buf[i:i+8]) {
				return
			}
			i += 8
		case 2:
			ln, n1 := pbVarint(buf[i:])
			if n1 <= 0 {
				return
			}
			i += n1
			l := int(ln)
			if i+l > len(buf) {
				return
			}
			if !cb(field, wt, buf[i:i+l]) {
				return
			}
			i += l
		case 5:
			if i+4 > len(buf) {
				return
			}
			if !cb(field, wt, buf[i:i+4]) {
				return
			}
			i += 4
		default:
			return
		}
	}
}

// parseCareVitalsPB 解析 msg_type=9 的照料状态 payload。
// 真实状态在 payload.field3.field1（repeated 条目）：每个条目 field3=float32 当前值、field6=类型
// （2=心情、3=饱腹、5=清洁、缺省/0=平均）。field_2 字符串（"1=..|2=.."）只是官方环形展示的综合进度，
// 与真实值不符，不使用。
func parseCareVitalsPB(raw []byte) (mood, hunger, clean, total float64, ok bool) {
	// raw.field3（674 状态容器）
	var stateWrap []byte
	pbWalk(raw, func(field int, wt int, val []byte) bool {
		if field == 3 && wt == 2 {
			stateWrap = val
		}
		return true
	})
	if stateWrap == nil {
		return
	}
	// stateWrap.field1（93 条目容器）
	var entryWrap []byte
	pbWalk(stateWrap, func(field int, wt int, val []byte) bool {
		if field == 1 && wt == 2 {
			entryWrap = val
		}
		return true
	})
	if entryWrap == nil {
		return
	}
	// entryWrap 内 repeated 条目（field1/2/3/4）
	pbWalk(entryWrap, func(field int, wt int, entry []byte) bool {
		if wt != 2 {
			return true
		}
		var val float64
		typ := int64(0) // 平均条目缺省 field6，按 0 处理
		pbWalk(entry, func(f2 int, w2 int, v2 []byte) bool {
			if f2 == 3 && w2 == 5 && len(v2) == 4 {
				bits := uint32(v2[0]) | uint32(v2[1])<<8 | uint32(v2[2])<<16 | uint32(v2[3])<<24
				val = float64(math.Float32frombits(bits))
			}
			if f2 == 6 && w2 == 0 {
				t, _ := pbVarint(v2)
				typ = t
			}
			return true
		})
		switch typ {
		case 2:
			mood = val
		case 3:
			hunger = val
		case 5:
			clean = val
		case 0:
			total = val
		}
		return true
	})
	return mood, hunger, clean, total, true
}

// parseVarint 从 protobuf bytes 里取指定 field 的 varint 值（简化版，只处理顶层 field）
func parseVarint(buf []byte, field int) int64 {
	i := 0
	for i < len(buf) {
		b := buf[i]
		f := int(b >> 3)
		wt := b & 7
		i++
		if wt == 0 {
			var val int64
			for shift := 0; ; shift += 7 {
				v := buf[i]
				i++
				val |= int64(v&0x7f) << shift
				if v&0x80 == 0 {
					break
				}
			}
			if f == field {
				return val
			}
		} else if wt == 5 {
			i += 4
		} else if wt == 2 {
			ln := 0
			for shift := 0; ; shift += 7 {
				v := buf[i]
				i++
				ln |= int(v&0x7f) << shift
				if v&0x80 == 0 {
					break
				}
			}
			i += ln
		}
	}
	return 0
}

// findStatusString 在 msg_type=9 的 payload 里找 "1=xx|2=xx|3=xx|4=xx" 字符串
func findStatusString(buf []byte) string {
	for i := 0; i < len(buf)-10; i++ {
		if buf[i] == '1' && i+2 < len(buf) && buf[i+1] == '=' {
			s := string(buf[i:])
			if strings.Contains(s, "|2=") && strings.Contains(s, "|3=") && strings.Contains(s, "|4=") {
				if end := strings.IndexAny(s, "\x00"); end > 0 {
					return s[:end]
				}
				return s
			}
		}
	}
	return ""
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func normalizePetProfile(data []byte) any {
	if current := mokant.PetOperationResponse(data, "profile"); current != nil {
		var profile map[string]any
		if json.Unmarshal(current, &profile) != nil || profile == nil {
			return nil
		}
		switch career := profile["career"].(type) {
		case string:
			profile["job_name"] = career
		case map[string]any:
			for _, key := range []string{"name", "career_name", "job_name"} {
				if name, ok := career[key].(string); ok && name != "" {
					profile["job_name"] = name
					break
				}
			}
		}
		return profile
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil
	}
	payload, _ := root["data"].(map[string]any)
	resp, _ := payload["response"].(map[string]any)
	pet, _ := resp["pet"].(map[string]any)
	sub, _ := pet["profile"].(map[string]any)
	if sub == nil {
		return root
	}
	// field_11=名字 field_3=头像 field_7=性格 field_17.field_1=职业 field_8=pet_id field_15=成长值
	job, _ := sub["field_17"].(map[string]any)
	jobName, _ := job["field_1"].(string)
	identity, _ := parsePetIdentity(data)
	return map[string]any{
		"pet_name":    sub["pet_name"],
		"avatar_url":  sub["field_3"],
		"species":     sub["field_11"],
		"pet_id":      identity.ID,
		"job_name":    jobName,
		"personality": sub["field_7"],
		"level":       sub["field_15"],
		"raw":         pet,
	}
}

func parsePetIdentity(data []byte) (petIdentity, error) {
	if current := mokant.PetOperationResponse(data, "profile"); current != nil {
		data = current
	}
	var profile map[string]any
	if err := json.Unmarshal(data, &profile); err != nil {
		return petIdentity{}, err
	}
	// 新格式：data.response.pet.field_101 = pet_id；
	// 宠物名在 pet.profile.pet_name，头像在 pet.profile.field_3（实测均为框架已解析的标量）。
	if data, ok := profile["data"].(map[string]any); ok {
		if resp, ok := data["response"].(map[string]any); ok {
			if pet, ok := resp["pet"].(map[string]any); ok {
				if pid, ok := pet["field_101"].(string); ok && pid != "" {
					identity := petIdentity{ID: strings.TrimSpace(pid)}
					if prof, ok := pet["profile"].(map[string]any); ok {
						if name, ok := prof["pet_name"].(string); ok {
							identity.Name = strings.TrimSpace(name)
						}
						if avatar, ok := prof["field_3"].(string); ok {
							identity.Avatar = strings.TrimSpace(avatar)
						}
					}
					return identity, nil
				}
			}
		}
	}
	petID, ok := profile["pet_id"]
	if !ok || petID == nil {
		return petIdentity{}, errors.New("pet_id missing")
	}
	petIDValue := strings.TrimSpace(fmt.Sprint(petID))
	if petIDValue == "" || petIDValue == "<nil>" {
		return petIdentity{}, errors.New("pet_id empty")
	}
	petName, _ := profile["pet_name"].(string)
	avatar, _ := profile["avatar_url"].(string)
	return petIdentity{ID: petIDValue, Name: strings.TrimSpace(petName), Avatar: strings.TrimSpace(avatar)}, nil
}

func syncPetIdentity(ctx context.Context, db database.Store, userID int64, qq string, data []byte) (petIdentity, error) {
	identity, err := parsePetIdentity(data)
	if err != nil {
		return petIdentity{}, err
	}
	var bindingID int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, userID).Scan(&bindingID); err != nil {
		return petIdentity{}, err
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO pet_profiles (qq_binding_id, pet_id, pet_name, avatar_url, updated_at)
		VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(qq_binding_id) DO UPDATE SET
		pet_id = excluded.pet_id,
		pet_name = COALESCE(NULLIF(excluded.pet_name, ''), pet_profiles.pet_name),
		avatar_url = COALESCE(NULLIF(excluded.avatar_url, ''), pet_profiles.avatar_url),
		updated_at = CURRENT_TIMESTAMP`, bindingID, identity.ID, identity.Name, identity.Avatar)
	if err != nil {
		return petIdentity{}, err
	}
	return identity, nil
}

func ensurePetIdentity(ctx context.Context, db database.Store, client *mokant.Client, userID int64, qq string, selfID int64) (petIdentity, error) {
	var identity petIdentity
	err := db.QueryRowContext(ctx, `
		SELECT pet_id, pet_name
		FROM pet_profiles
		WHERE qq_binding_id = (SELECT id FROM qq_bindings WHERE qq_number = ? AND user_id = ?)`, qq, userID).Scan(&identity.ID, &identity.Name)
	if err == nil && identity.ID != "" {
		return identity, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return petIdentity{}, err
	}
	data, err := client.GetPetProfile(ctx, selfID)
	if err != nil {
		return petIdentity{}, err
	}
	return syncPetIdentity(ctx, db, userID, qq, data)
}

func refreshPetPower(ctx context.Context, db database.Store, client *mokant.Client, bindingID, selfID int64, petID string) (*int64, *int64, *int64, int64, error) {
	data, err := client.GetPetPKPower(ctx, selfID, petID)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	var payload any
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, nil, nil, 0, err
	}
	power, dominantType := petPKPowerValues(payload)
	if power == nil {
		return nil, nil, nil, 0, errors.New("pk power missing")
	}
	var baseline sql.NullInt64
	if err := db.QueryRowContext(ctx, "SELECT baseline_pk_power FROM pet_profiles WHERE qq_binding_id = ?", bindingID).Scan(&baseline); err != nil {
		return nil, nil, nil, 0, err
	}
	if !baseline.Valid {
		baseline = sql.NullInt64{Int64: *power, Valid: true}
	}
	change := *power - baseline.Int64
	now := timeutil.Now()
	_, err = db.ExecContext(ctx, "UPDATE pet_profiles SET pk_power = ?, baseline_pk_power = ?, dominant_type = ?, pk_updated_at = ?, updated_at = ? WHERE qq_binding_id = ?", *power, baseline.Int64, dominantType, now, now, bindingID)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	return power, &baseline.Int64, dominantType, change, nil
}

func validatePetActivityRequest(db database.Store, r *http.Request) (int64, int64, error) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		return 0, 0, errors.New("unauthorized")
	}
	qq := strings.TrimSpace(r.PathValue("qq"))
	selfID, err := strconv.ParseInt(qq, 10, 64)
	if err != nil || !validQQ(qq) {
		return 0, 0, errors.New("invalid qq")
	}
	var bindingID int64
	if err := db.QueryRowContext(r.Context(), "SELECT id FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&bindingID); err != nil {
		return 0, 0, err
	}
	return selfID, bindingID, nil
}

func petPKPowerValues(payload any) (*int64, *int64) {
	var power, dominantType *int64
	var walk func(any)
	walk = func(value any) {
		switch item := value.(type) {
		case map[string]any:
			if power == nil {
				for _, key := range []string{"power", "pk_power", "pet_power"} {
					if number, ok := item[key].(float64); ok {
						parsed := int64(number)
						power = &parsed
						break
					}
				}
			}
			if dominantType == nil {
				if number, ok := item["dominant_type"].(float64); ok {
					parsed := int64(number)
					dominantType = &parsed
				}
			}
			for _, child := range item {
				walk(child)
			}
		case []any:
			for _, child := range item {
				walk(child)
			}
		}
	}
	walk(payload)
	return power, dominantType
}

func writePetPKResult(w http.ResponseWriter, data json.RawMessage, errorMessage string) {
	data = bytes.TrimPrefix(bytes.TrimSpace(data), []byte{0xef, 0xbb, 0xbf})
	var result any
	if err := json.Unmarshal(data, &result); err != nil {
		response.JSON(w, http.StatusBadGateway, 5033, "宠物 PK 数据格式无效", nil)
		return
	}
	for depth := 0; depth < 2; depth++ {
		encoded, ok := result.(string)
		if !ok {
			break
		}
		encodedData := bytes.TrimPrefix(bytes.TrimSpace([]byte(encoded)), []byte{0xef, 0xbb, 0xbf})
		if err := json.Unmarshal(encodedData, &result); err != nil {
			response.JSON(w, http.StatusBadGateway, 5033, "宠物 PK 数据格式无效", nil)
			return
		}
	}
	response.JSON(w, http.StatusOK, 0, errorMessage, result)
}

func startPetPKHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			FriendID    string `json:"friend_id"`
			FriendPetID string `json:"friend_pet_id"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.FriendID) == "" || strings.TrimSpace(input.FriendPetID) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "宠物 PK 参数不完整", nil)
			return
		}
		_, err = strconv.ParseInt(strings.TrimSpace(input.FriendID), 10, 64)
		if err != nil || !validQQ(strings.TrimSpace(input.FriendID)) {
			response.JSON(w, http.StatusBadRequest, 4003, "对手账号不合法", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		petID := ""
		_ = db.QueryRowContext(ctx, "SELECT pet_id FROM pet_profiles WHERE qq_binding_id = (SELECT id FROM qq_bindings WHERE qq_number = ?)", strconv.FormatInt(selfID, 10)).Scan(&petID)
		data, err := client.StartPetPK(ctx, selfID, petID, strings.TrimSpace(input.FriendID), strings.TrimSpace(input.FriendPetID))
		if err != nil {
			if errors.Is(err, mokant.ErrNotConnected) {
				response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
				return
			}
			response.JSON(w, http.StatusBadGateway, 5032, "宠物 PK 开始失败", nil)
			return
		}
		var receipt map[string]any
		if json.Unmarshal(mokant.PetOperationResponse(data, "pk.start"), &receipt) != nil || receipt == nil {
			writePetPKResult(w, data, "ok")
			return
		}
		receipt["friend_id"] = strings.TrimSpace(input.FriendID)
		receipt["friend_pet_id"] = strings.TrimSpace(input.FriendPetID)
		response.JSON(w, http.StatusOK, 0, "PK 已开始", receipt)
	}
}

func petPKStatusHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		storyID := strings.TrimSpace(r.URL.Query().Get("story_id"))
		if storyID == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "story_id 不能为空", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		petID := ""
		_ = db.QueryRowContext(ctx, "SELECT pet_id FROM pet_profiles WHERE qq_binding_id = (SELECT id FROM qq_bindings WHERE qq_number = ?)", strconv.FormatInt(selfID, 10)).Scan(&petID)
		data, err := client.GetPetPKStatus(ctx, selfID, petID, storyID)
		if err != nil {
			if errors.Is(err, mokant.ErrNotConnected) {
				response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
				return
			}
			response.JSON(w, http.StatusBadGateway, 5032, "宠物 PK 状态加载失败", nil)
			return
		}
		var status map[string]any
		if json.Unmarshal(mokant.PetOperationResponse(data, "pk.status"), &status) != nil || status == nil {
			writePetPKResult(w, data, "ok")
			return
		}
		status["response_empty"] = status["status_known"] == true && status["finished"] == true
		status["status_received"] = status["status_known"] == true
		response.JSON(w, http.StatusOK, 0, "ok", status)
	}
}

func settlePetPKHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			StoryID string `json:"story_id"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.StoryID) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "story_id 不能为空", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		petID := ""
		_ = db.QueryRowContext(ctx, "SELECT pet_id FROM pet_profiles WHERE qq_binding_id = (SELECT id FROM qq_bindings WHERE qq_number = ?)", strconv.FormatInt(selfID, 10)).Scan(&petID)
		storyID := strings.TrimSpace(input.StoryID)
		if !strings.HasPrefix(storyID, "6900_") || len(storyID) == len("6900_") {
			response.JSON(w, http.StatusBadRequest, 4003, "PK 任务 ID 不合法", nil)
			return
		}
		data, err := client.SettlePetPK(ctx, selfID, petID, storyID)
		if err != nil {
			if errors.Is(err, mokant.ErrNotConnected) {
				response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
				return
			}
			response.JSON(w, http.StatusBadGateway, 5032, "宠物 PK 结算失败", nil)
			return
		}
		message := "PK 结算已提交，效果待确认"
		if mokant.PetMutationVerified(data, "pk.settle") {
			message = "PK 结算成功"
			var settlement mokant.PKSettlement
			if json.Unmarshal(mokant.PetOperationResponse(data, "pk.settle"), &settlement) == nil && settlement.Result != "" {
				message += "：" + settlement.Summary()
			}
		}
		writePetPKResult(w, mokant.PetOperationResponse(data, "pk.settle"), message)
	}
}

func petMedalGalleryHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, _, err := validatePetActivityRequest(db, r)
		if err != nil {
			if err.Error() == "unauthorized" {
				response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
				return
			}
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		user, _ := auth.UserFromContext(r.Context())
		identity, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID)
		if err != nil {
			writePetReadError(w, err, "宠物资料")
			return
		}
		data, err := client.GetPetMedalGallery(ctx, selfID, identity.ID)
		if err != nil {
			writePetReadError(w, err, "宠物勋章")
			return
		}
		var result any
		if err := json.Unmarshal(data, &result); err != nil {
			response.JSON(w, http.StatusBadGateway, 5033, "宠物勋章格式无效", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", normalizeMedalGallery(data))
	}
}

func petInteractionMessagesHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, _, err := validatePetActivityRequest(db, r)
		if err != nil {
			if err.Error() == "unauthorized" {
				response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
				return
			}
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		limit := int64(-1)
		if value := strings.TrimSpace(r.URL.Query().Get("limit")); value != "" {
			if limit, err = strconv.ParseInt(value, 10, 64); err != nil || limit < 0 || limit > 9007199254740991 {
				response.JSON(w, http.StatusBadRequest, 4003, "limit 不合法", nil)
				return
			}
		}
		data, err := client.GetPetInteractionMessages(ctx, selfID, limit)
		if err != nil {
			writePetReadError(w, err, "互动记录")
			return
		}
		var result any
		if err := json.Unmarshal(data, &result); err != nil {
			response.JSON(w, http.StatusBadGateway, 5033, "互动记录格式无效", nil)
			return
		}
		result = normalizeInteractionMessages(data)
		response.JSON(w, http.StatusOK, 0, "ok", result)
	}
}

func activityRequestData(db database.Store, r *http.Request) (int64, string, string, error) {
	selfID, _, err := validatePetActivityRequest(db, r)
	if err != nil {
		return 0, "", "", err
	}
	activity := strings.TrimSpace(r.URL.Query().Get("activity"))
	if activity != "school" && activity != "work" && activity != "adventure" {
		return 0, "", "", errors.New("activity_invalid")
	}
	petID := ""
	_ = db.QueryRowContext(r.Context(), "SELECT pet_id FROM pet_profiles WHERE qq_binding_id = (SELECT id FROM qq_bindings WHERE qq_number = ?)", strconv.FormatInt(selfID, 10)).Scan(&petID)
	return selfID, petID, activity, nil
}

func writeActivityRequestError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if err.Error() == "unauthorized" {
		response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
		return true
	}
	if errors.Is(err, sql.ErrNoRows) {
		response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
		return true
	}
	response.JSON(w, http.StatusBadRequest, 4003, "活动类型不合法", nil)
	return true
}

// petBotStatusQuick 快速预检账号在线状态（带 3 秒短超时），仅用于活动类实时接口在“确认离线”时快速短路，
// 避免 pet action 在账号离线/不在节点时一直等到 15 秒超时（前端 10 秒即中断并报“无法连接服务器”）。
// 返回：1=在线，0=确认离线/不在节点，-1=无法确认（框架抖动或未连接）。
func petBotStatusQuick(ctx context.Context, client *mokant.Client, selfID int64) int {
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	status, _, err := client.BotStatusForQQ(checkCtx, selfID)
	if err != nil {
		return -1
	}
	return status
}

// petBotOfflineShortCircuit 账号确认离线时写入离线响应并返回 true（实时接口立即结束、不再等超时）；
// 无法确认（-1，框架抖动/未连接）时返回 false 放行，交由原逻辑快速失败（ErrNotConnected 本就立即返回）。
func petBotOfflineShortCircuit(w http.ResponseWriter, ctx context.Context, client *mokant.Client, selfID int64) bool {
	if petBotStatusQuick(ctx, client, selfID) == 0 {
		response.JSON(w, http.StatusServiceUnavailable, 5031, "账号当前离线，活动信息暂不可用，请先登录该账号", nil)
		return true
	}
	return false
}

func petActivityOverviewHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, petID, activity, err := activityRequestData(db, r)
		if writeActivityRequestError(w, err) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if petBotOfflineShortCircuit(w, ctx, client, selfID) {
			return
		}
		if petID == "" {
			user, _ := auth.UserFromContext(r.Context())
			identity, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID)
			if err != nil {
				writePetReadError(w, err, "宠物资料")
				return
			}
			petID = identity.ID
		}
		data, err := client.GetPetActivityOverview(ctx, selfID, petID, activity)
		if err != nil {
			writePetReadError(w, err, "活动概览")
			return
		}
		result := unwrapActionResult(data)
		if result == nil {
			response.JSON(w, http.StatusBadGateway, 5033, "活动概览格式无效", nil)
			return
		}
		// 打工的职业分类在真实帧 data.stories（field_1=名称、field_20=career_type、field_4=0 可解锁/非 0 未解锁），
		// 前端职业分类下拉读 data.entries，这里做一次归一映射，否则下拉恒为“无数据”。
		if activity == "work" && mokant.PetOperationResponse(data, "activity.overview") == nil {
			if obj, ok := result.(map[string]any); ok {
				entries := make([]any, 0)
				if stories, ok := obj["stories"].([]any); ok {
					for _, s := range stories {
						sm, ok := s.(map[string]any)
						if !ok {
							continue
						}
						name, _ := sm["field_1"].(string)
						name = strings.TrimSpace(name)
						if name == "" || name == "???" {
							continue
						}
						entry := map[string]any{"career_type": int64(findJSONNumber(sm, "field_20")), "name": name, "status_code": int64(0)}
						if locked := int64(findJSONNumber(sm, "field_4")); locked != 0 {
							entry["status_code"] = locked
							entry["message"] = "暂未解锁"
						}
						entries = append(entries, entry)
					}
				}
				obj["entries"] = entries
			}
		}
		response.JSON(w, http.StatusOK, 0, "ok", result)
	}
}

func petActivityOptionsHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, petID, activity, err := activityRequestData(db, r)
		if writeActivityRequestError(w, err) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if petBotOfflineShortCircuit(w, ctx, client, selfID) {
			return
		}
		if petID == "" {
			user, _ := auth.UserFromContext(r.Context())
			identity, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID)
			if err != nil {
				writePetReadError(w, err, "宠物资料")
				return
			}
			petID = identity.ID
		}
		careerType := int64(0)
		schoolStage := int64(0)
		var overview any
		overviewData, overviewErr := client.GetPetActivityOverview(ctx, selfID, petID, activity)
		if overviewErr == nil {
			overview = unwrapActionResult(overviewData)
			careerType = int64(findJSONNumber(overview, "current_career_type"))
			schoolStage = int64(findJSONNumber(overview, "school_stage"))
			if mokant.PetOperationResponse(overviewData, "activity.overview") != nil {
				schoolStage = int64(findJSONNumber(overview, "current_stage"))
			}
		}
		if value := strings.TrimSpace(r.URL.Query().Get("career_type")); value != "" {
			careerType, err = strconv.ParseInt(value, 10, 64)
			if err != nil {
				response.JSON(w, http.StatusBadRequest, 4003, "career_type 不合法", nil)
				return
			}
		}
		data, err := client.GetPetActivityOptions(ctx, selfID, petID, activity, careerType, schoolStage)
		if err != nil {
			writePetReadError(w, err, "活动选项")
			return
		}
		result := unwrapActionResult(data)
		if object, ok := result.(map[string]any); ok {
			object["overview"] = overview
			object["current_career_type"] = careerType
			// 真实返回的活动项在 items，前端读 options；逐项映射 event_name→name、event_icon→icon_url、
			// cost_time→duration、possible_event→description。
			if items, ok := object["items"].([]any); ok {
				options := make([]any, 0, len(items))
				for _, it := range items {
					im, ok := it.(map[string]any)
					if !ok {
						continue
					}
					op := map[string]any{}
					for k, v := range im {
						op[k] = v
					}
					op["name"] = im["event_name"]
					op["icon_url"] = im["event_icon"]
					op["duration"] = im["cost_time"]
					op["description"] = im["possible_event"]
					options = append(options, op)
				}
				object["options"] = options
			}
		}
		response.JSON(w, http.StatusOK, 0, "ok", result)
	}
}

func findJSONNumber(value any, key string) float64 {
	switch item := value.(type) {
	case map[string]any:
		if number, ok := item[key].(float64); ok {
			return number
		}
		for _, child := range item {
			if number := findJSONNumber(child, key); number != 0 {
				return number
			}
		}
	case []any:
		for _, child := range item {
			if number := findJSONNumber(child, key); number != 0 {
				return number
			}
		}
	}
	return 0
}

func startPetActivityHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, bindingID, err := validatePetActivityRequest(db, r)
		if err != nil {
			if err.Error() == "unauthorized" {
				response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
				return
			}
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		var input struct {
			Activity     string `json:"activity"`
			OptionName   string `json:"option_name"`
			SubEventType *int64 `json:"sub_event_type"`
			HireMode     string `json:"hire_mode"`
			HireFriendQQ string `json:"hire_friend_qq"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			response.JSON(w, http.StatusBadRequest, 4003, "活动参数不合法", nil)
			return
		}
		if (input.Activity != "school" && input.Activity != "work" && input.Activity != "adventure") || strings.TrimSpace(input.OptionName) == "" ||
			input.SubEventType == nil || *input.SubEventType < 0 || (input.Activity != "adventure" && *input.SubEventType == 0) {
			response.JSON(w, http.StatusBadRequest, 4003, "活动参数不合法", nil)
			return
		}
		ctx, cancel := petMutationContext(w, r)
		defer cancel()
		user, _ := auth.UserFromContext(r.Context())
		identity, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID)
		if err != nil {
			writePetReadError(w, err, "宠物资料")
			return
		}
		petID := identity.ID
		flow, release, err := client.AcquirePetStateFlow(ctx, selfID)
		if err != nil {
			writePetMutationError(w, "活动开始", "活动状态", err)
			return
		}
		defer release()
		ctx = flow
		status, err := client.GetPetActivityStatus(ctx, selfID, petID)
		if err != nil {
			writePetReadError(w, err, "活动状态")
			return
		}
		if current := mokant.PetOperationResponse(status, "activity.status"); current != nil {
			snapshot, valid := mokant.ReadPetActivitySnapshot(status)
			if !valid || !snapshot.Idle() {
				response.JSON(w, http.StatusConflict, 4006, "当前宠物有活动或状态待确认，请刷新活动状态", nil)
				return
			}
		}
		var data json.RawMessage
		if input.Activity == "work" {
			data, err = autocontrol.StartManualWork(ctx, db, client, bindingID, selfID, petID, strings.TrimSpace(input.OptionName), *input.SubEventType, input.HireMode, input.HireFriendQQ)
		} else {
			data, err = client.StartPetActivity(ctx, selfID, petID, input.Activity, strings.TrimSpace(input.OptionName), *input.SubEventType, mokant.HireTarget{})
		}
		if err != nil {
			writePetMutationError(w, "活动开始", "活动状态", err)
			return
		}
		// story_id 在 data.response.story_id（整个 action_result 帧的顶层不存在），用 unwrapActionResult 提取。
		storyID := ""
		if resp, ok := unwrapActionResult(data).(map[string]any); ok {
			storyID, _ = resp["story_id"].(string)
		}
		if strings.TrimSpace(storyID) == "" {
			response.JSON(w, http.StatusBadGateway, 5033, "活动结果缺少 story_id", nil)
			return
		}
		if _, err := db.ExecContext(r.Context(), "UPDATE pet_profiles SET story_id = ?, updated_at = CURRENT_TIMESTAMP WHERE qq_binding_id = ?", storyID, bindingID); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "活动已提交，进度保存失败，请刷新活动状态", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "活动已开始", unwrapActionResult(data))
	}
}

func petMutationContext(w http.ResponseWriter, r *http.Request) (context.Context, context.CancelFunc) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(63 * time.Second))
	return context.WithTimeout(r.Context(), 60*time.Second)
}

func writePetMutationError(w http.ResponseWriter, action, status string, err error) {
	switch {
	case errors.Is(err, mokant.ErrNotConnected):
		response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
	case errors.Is(err, mokant.ErrPetAccountRestricted):
		response.JSON(w, http.StatusForbidden, 4035, action+"被萌卡节点拒绝：账号当前部分功能使用受限", nil)
	case errors.Is(err, mokant.ErrPetActionRemoved):
		response.JSON(w, http.StatusBadGateway, 5035, "当前节点已移除"+action+"接口", nil)
	default:
		response.JSON(w, http.StatusBadGateway, 5032, action+"未确认，请先刷新"+status, nil)
	}
}

func settlePetActivityHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			StoryID string `json:"story_id"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil || !settleableStoryID(input.StoryID) {
			response.JSON(w, http.StatusBadRequest, 4003, "活动任务 ID 不合法", nil)
			return
		}
		ctx, cancel := petMutationContext(w, r)
		defer cancel()
		user, _ := auth.UserFromContext(ctx)
		identity, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID)
		if err != nil {
			writePetReadError(w, err, "宠物资料")
			return
		}
		flow, release, err := client.AcquirePetStateFlow(ctx, selfID)
		if err != nil {
			writePetMutationError(w, "活动结算", "活动状态", err)
			return
		}
		defer release()
		status, err := client.GetPetActivityStatus(flow, selfID, identity.ID)
		if err != nil {
			writePetReadError(w, err, "活动状态")
			return
		}
		if !maySettlePetActivity(status, input.StoryID) {
			response.JSON(w, http.StatusConflict, 4006, "当前活动尚未结束或任务已变更，请刷新活动状态", nil)
			return
		}
		raw, err := client.SettlePetActivity(flow, selfID, identity.ID, input.StoryID)
		if err != nil {
			writePetMutationError(w, "活动结算", "活动状态", err)
			return
		}
		var receipt map[string]any
		_ = json.Unmarshal(mokant.PetOperationResponse(raw, "activity.settle"), &receipt)
		if receipt != nil && receipt["effect_verified"] != true {
			check, cancel := context.WithTimeout(flow, 4*time.Second)
			after, readErr := client.GetPetActivityStatus(check, selfID, identity.ID)
			cancel()
			if snapshot, valid := mokant.ReadPetActivitySnapshot(after); readErr == nil && valid &&
				(snapshot.Idle() || (*snapshot.StoryID != "" && *snapshot.StoryID != input.StoryID)) {
				receipt["effect_verified"] = true
			}
		}
		if receipt != nil && receipt["effect_verified"] == true {
			if strings.HasPrefix(input.StoryID, "6400_") {
				// Keep tracked work on the scheduler's normal accounting path.
				_, err := db.ExecContext(flow, `INSERT OR IGNORE INTO pet_auto_control_completions
					(qq_binding_id, story_id, activity, completed_at)
					SELECT b.id, ?, 'work', ? FROM qq_bindings b WHERE b.qq_number=? AND b.user_id=?
					AND NOT EXISTS (SELECT 1 FROM pet_auto_control_states s WHERE s.qq_binding_id=b.id AND s.current_story_id=?)`,
					input.StoryID, timeutil.Now(), strconv.FormatInt(selfID, 10), user.ID, input.StoryID)
				if err != nil {
					slog.Error("手动打工结算记录保存失败", "error", err)
				}
			}
			response.JSON(w, http.StatusOK, 0, "活动已结算", receipt)
			return
		}
		writePetMutationResult(w, raw, "activity.settle", "活动已结算", "结算已提交，请刷新活动状态确认")
	}
}

func settleableStoryID(storyID string) bool {
	prefix, id, ok := strings.Cut(storyID, "_")
	return ok && id != "" && (prefix == "6100" || prefix == "6400" || prefix == "6700")
}

func maySettlePetActivity(raw []byte, storyID string) bool {
	status, ok := normalizeActivityStatus(raw).(map[string]any)
	return ok && settleableStoryID(storyID) && status["story_id"] == storyID && status["finished"] == true
}

func writePetMutationResult(w http.ResponseWriter, raw []byte, operation, confirmed, pending string) {
	var result any
	_ = json.Unmarshal(raw, &result)
	message := confirmed
	if current := mokant.PetOperationResponse(raw, operation); current != nil {
		_ = json.Unmarshal(current, &result)
		if receipt, ok := result.(map[string]any); !ok || receipt["effect_verified"] != true {
			message = pending
		}
	}
	response.JSON(w, http.StatusOK, 0, message, result)
}

// normalizeActivityStatus 把 qqpet_get_pet_story_status 的 field_* 结构映射成前端期望的 story_id / remaining_seconds。
// field_2=story_id；field_1.field_1=状态码，field_1.field_2=剩余秒，field_1.field_3=总时长。
func normalizeActivityStatus(data []byte) any {
	result := unwrapActionResult(data)
	object, ok := result.(map[string]any)
	if !ok {
		return result
	}
	if mokant.PetOperationResponse(data, "activity.status") != nil {
		if snapshot, valid := mokant.ReadPetActivitySnapshot(data); valid && snapshot.Idle() {
			object["story_id"] = ""
			object["finished"] = false
			object["recallable"] = false
		}
		return object
	}
	storyID, _ := object["field_2"].(string)
	if storyID != "" {
		object["story_id"] = storyID
	}
	if f1, ok := object["field_1"].(map[string]any); ok {
		object["state_code"] = f1["field_1"]
		object["duration_seconds"] = jsonToInt64(f1["field_3"])
		object["remaining_seconds"] = jsonToInt64(f1["field_2"])
		remaining := fmt.Sprint(f1["field_2"])
		state := jsonToInt64(f1["field_1"])
		object["finished"] = remaining == "0" && settleableStoryID(storyID) && (state == 2 || state == 51 || state == 101)
	}
	return object
}

// jsonToInt64 把 JSON 解析后的数字（float64）或数字字符串转成 int64。
func jsonToInt64(v any) int64 {
	switch t := v.(type) {
	case string:
		n, _ := strconv.ParseInt(t, 10, 64)
		return n
	case float64:
		return int64(t)
	}
	return 0
}

func petActivityStatusHandler(db database.Store, client *mokant.Client, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, _, err := validatePetActivityRequest(db, r)
		if err != nil {
			if err.Error() == "unauthorized" {
				response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
				return
			}
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		petID := ""
		_ = db.QueryRowContext(ctx, "SELECT pet_id FROM pet_profiles WHERE qq_binding_id = (SELECT id FROM qq_bindings WHERE qq_number = ?)", strconv.FormatInt(selfID, 10)).Scan(&petID)
		if petBotOfflineShortCircuit(w, ctx, client, selfID) {
			return
		}
		if petID == "" {
			user, _ := auth.UserFromContext(r.Context())
			identity, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID)
			if err != nil {
				writePetReadError(w, err, "宠物资料")
				return
			}
			petID = identity.ID
		}
		data, err := client.GetPetActivityStatus(ctx, selfID, petID)
		if err != nil {
			writePetReadError(w, err, "活动状态")
			return
		}
		var result any
		if err := json.Unmarshal(data, &result); err != nil {
			response.JSON(w, http.StatusBadGateway, 5033, "活动状态格式无效", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", normalizeActivityStatus(data))
	}
}

func encouragePetActivityHandler(db database.Store, client *mokant.Client, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, _, err := validatePetActivityRequest(db, r)
		if err != nil {
			if err.Error() == "unauthorized" {
				response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
				return
			}
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		petID := ""
		_ = db.QueryRowContext(ctx, "SELECT pet_id FROM pet_profiles WHERE qq_binding_id = (SELECT id FROM qq_bindings WHERE qq_number = ?)", strconv.FormatInt(selfID, 10)).Scan(&petID)
		if petID == "" {
			user, _ := auth.UserFromContext(r.Context())
			identity, err := ensurePetIdentity(ctx, db, client, user.ID, r.PathValue("qq"), selfID)
			if err != nil {
				writePetReadError(w, err, "宠物资料")
				return
			}
			petID = identity.ID
		}
		statusData, err := client.GetPetActivityStatus(ctx, selfID, petID)
		if err != nil {
			writePetReadError(w, err, "活动状态")
			return
		}
		status, _ := normalizeActivityStatus(statusData).(map[string]any)
		storyID, _ := status["story_id"].(string)
		if storyID == "" || status["finished"] == true {
			response.JSON(w, http.StatusConflict, 4003, "当前没有可鼓励的活动，请刷新活动状态", nil)
			return
		}
		data, err := client.EncouragePet(ctx, selfID, petID, storyID)
		if err != nil {
			if errors.Is(err, mokant.ErrNotConnected) {
				response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
				return
			}
			response.JSON(w, http.StatusBadGateway, 5032, "鼓励活动失败", nil)
			return
		}
		writePetMutationResult(w, data, "activity.encourage", "鼓励成功", "鼓励已提交，效果待确认")
	}
}

func petVitalsHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		user, _ := auth.UserFromContext(r.Context())
		identity, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID)
		if err != nil {
			writePetReadError(w, err, "宠物资料")
			return
		}
		raw, err := client.GetPetVitals(ctx, selfID, identity.ID)
		if err != nil {
			writePetReadError(w, err, "宠物数值")
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", normalizeVitals(raw))
	}
}

func petCarePreviewHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		user, _ := auth.UserFromContext(ctx)
		identity, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID)
		if err != nil {
			writePetReadError(w, err, "宠物资料")
			return
		}
		preview, err := client.GetPetCarePreview(ctx, selfID, identity.ID)
		if err != nil {
			writePetReadError(w, err, "原生护理说明")
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", preview)
	}
}

func validPetCatalogID(id string) bool {
	return len(id) <= 128 && !strings.ContainsFunc(id, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

func feedPetHandler(db database.Store, client *mokant.Client, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		foodName := strings.TrimSpace(r.URL.Query().Get("food_name"))
		foodID := strings.TrimSpace(r.URL.Query().Get("food_id"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || !validQQ(qq) || !validPetCatalogID(foodID) || (foodID != "" && foodName != "") {
			response.JSON(w, http.StatusBadRequest, 4003, "账号或食物参数不合法", nil)
			return
		}
		var boundQQ string
		if err := db.QueryRowContext(r.Context(), "SELECT qq_number FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&boundQQ); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusInternalServerError, 9002, "账号绑定校验失败", nil)
			return
		}
		ctx, cancel := petMutationContext(w, r)
		defer cancel()
		identity, err := ensurePetIdentity(ctx, db, client, user.ID, qq, selfID)
		if err != nil {
			logger.Error("宠物资料读取失败", "action", "get_pet_profile", "self_id", selfID, "error", err)
			response.JSON(w, http.StatusBadGateway, 5032, "宠物资料读取失败", nil)
			return
		}
		if foodName != "" {
			catalog, err := client.GetPetFoodCatalog(ctx, selfID)
			if err != nil {
				writePetReadError(w, err, "食物目录")
				return
			}
			foodID = findCatalogID(catalog, foodName, "food_id")
		}
		started := time.Now()
		data, err := client.FeedPet(ctx, selfID, identity.ID, foodID)
		if err != nil {
			logger.Error("萌卡框架喂食请求失败", "elapsed_ms", time.Since(started).Milliseconds(), "error", err)
			writePetMutationError(w, "喂食", "宠物数值或库存", err)
			return
		}
		writePetMutationResult(w, data, "food.feed", "喂食成功", "喂食已提交，请刷新宠物数值或库存确认")
	}
}

func bathePetHandler(db database.Store, client *mokant.Client, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq, itemName := strings.TrimSpace(r.PathValue("qq")), strings.TrimSpace(r.URL.Query().Get("item_name"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || !validQQ(qq) || itemName == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "账号或洗护用品不合法", nil)
			return
		}
		var boundQQ string
		if err := db.QueryRowContext(r.Context(), "SELECT qq_number FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&boundQQ); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusInternalServerError, 9002, "账号绑定校验失败", nil)
			return
		}
		ctx, cancel := petMutationContext(w, r)
		defer cancel()
		identity, err := ensurePetIdentity(ctx, db, client, user.ID, qq, selfID)
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "宠物资料读取失败", nil)
			return
		}
		itemID := itemName
		if catalog, catalogErr := client.GetPetBathCatalog(ctx, selfID); catalogErr == nil {
			itemID = findCatalogID(catalog, itemName, "item_id")
		}
		data, err := client.BathePet(ctx, selfID, identity.ID, itemID, 1)
		if err != nil {
			logger.Error("萌卡框架洗护请求失败", "error", err)
			writePetMutationError(w, "洗护", "宠物数值或库存", err)
			return
		}
		writePetMutationResult(w, data, "bath.use", "洗护成功", "洗护已提交，请刷新宠物数值或库存确认")
	}
}

func buyPetFoodHandler(db database.Store, client *mokant.Client, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || !validQQ(qq) {
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		var boundQQ string
		if err := db.QueryRowContext(r.Context(), "SELECT qq_number FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&boundQQ); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusInternalServerError, 9002, "账号绑定校验失败", nil)
			return
		}
		ctx, cancel := petMutationContext(w, r)
		defer cancel()
		var data json.RawMessage
		var confirmed map[string]any
		err = client.WithPetStateFlow(ctx, selfID, func(flow context.Context) error {
			before, _ := client.GetPetFoodCatalog(flow, selfID)
			stock, known := mokant.BiscuitStock(before)
			var buyErr error
			data, buyErr = client.BuyPetFood(flow, selfID, 1)
			if buyErr != nil || !known || mokant.PetMutationVerified(data, "food.buy") {
				return buyErr
			}
			var receipt map[string]any
			if json.Unmarshal(mokant.PetOperationResponse(data, "food.buy"), &receipt) != nil {
				return nil
			}
			bought, _ := receipt["bought"].(float64)
			if bought < 1 {
				return nil
			}
			after, _ := client.GetPetFoodCatalog(flow, selfID)
			if updated, ok := mokant.BiscuitStock(after); ok && float64(updated-stock) >= bought {
				receipt["effect_verified"] = true
				confirmed = receipt
			}
			return nil
		})
		if err != nil {
			logger.Error("萌卡框架购买食物请求失败", "error", err)
			writePetMutationError(w, "购买食物", "库存", err)
			return
		}
		if confirmed != nil {
			response.JSON(w, http.StatusOK, 0, "购买成功，库存已更新", confirmed)
			return
		}
		writePetMutationResult(w, data, "food.buy", "购买食物成功", "购买已提交，库存暂未确认，请稍后刷新")
	}
}

func buyPetBathItemHandler(db database.Store, client *mokant.Client, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq, itemName := strings.TrimSpace(r.PathValue("qq")), strings.TrimSpace(r.URL.Query().Get("item_name"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || !validQQ(qq) || itemName == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "账号或洗护用品不合法", nil)
			return
		}
		var boundQQ string
		if err := db.QueryRowContext(r.Context(), "SELECT qq_number FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&boundQQ); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusInternalServerError, 9002, "账号绑定校验失败", nil)
			return
		}
		ctx, cancel := petMutationContext(w, r)
		defer cancel()
		identity, err := ensurePetIdentity(ctx, db, client, user.ID, qq, selfID)
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "宠物资料读取失败", nil)
			return
		}
		catalog, err := client.GetPetBathCatalog(ctx, selfID)
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "洗护目录读取失败", nil)
			return
		}
		itemID := findCatalogID(catalog, itemName, "item_id")
		if itemID == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "洗护用品名称不存在", nil)
			return
		}
		before, _ := client.GetPetBathInventory(ctx, selfID)
		stock, known := mokant.BathStock(before, itemID)
		data, err := client.BuyPetBathItem(ctx, selfID, identity.ID, itemID, 1)
		if err != nil {
			logger.Error("萌卡框架购买洗护用品请求失败", "error", err)
			writePetMutationError(w, "购买洗护用品", "库存", err)
			return
		}
		if receipt := mokant.PetOperationResponse(data, "bath.buy"); receipt != nil && known {
			after, _ := client.GetPetBathInventory(ctx, selfID)
			if updated, ok := mokant.BathStock(after, itemID); ok && updated > stock {
				var result map[string]any
				if json.Unmarshal(receipt, &result) == nil {
					result["effect_verified"] = true
					response.JSON(w, http.StatusOK, 0, "购买成功，库存已更新", result)
					return
				}
			}
		}
		writePetMutationResult(w, data, "bath.buy", "购买成功", "洗护订单已提交，请刷新库存确认")
	}
}

type qqAccountItem struct {
	QQNumber         string `json:"qq_number"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
	Nickname         string `json:"nickname"`
	Status           int    `json:"status"`
	ProtocolID       int64  `json:"protocol_id"`
	ProtocolName     string `json:"protocol_name"`
	DeviceProfileID  int64  `json:"device_profile_id"`
	ServiceMonths    int64  `json:"service_months"`
	ServiceExpiresAt string `json:"service_expires_at"`
	Expired          bool   `json:"expired"`
	NodeID           int64  `json:"node_id"`
	NodeName         string `json:"node_name"`
	NT               int64  `json:"nt"`
}

// 保留绑定协议供编辑使用，展示时优先匹配在线会话，其次匹配绑定协议。
func applyAccountBot(item *qqAccountItem, bots []mokantBot) {
	var best *mokantBot
	bestScore := -1
	for i := range bots {
		b := &bots[i]
		if strconv.FormatInt(b.SelfID, 10) != item.QQNumber || (item.NodeID > 0 && b.NodeID > 0 && b.NodeID != item.NodeID) {
			continue
		}
		score := 0
		if b.Status == 1 {
			score = 4
		} else if b.Status == 2 {
			score = 2
		}
		if b.protocolIDKnown && b.ProtocolID == item.ProtocolID {
			score++
		}
		if score > bestScore {
			best, bestScore = b, score
		}
	}
	if best == nil {
		return
	}
	item.Nickname, item.Status, item.DeviceProfileID = best.Nickname, best.Status, best.DeviceProfileID
	if best.NodeID > 0 {
		item.NodeID = best.NodeID
	}
	if best.ProtocolName != "" && (best.Status != 0 || best.ProtocolID == item.ProtocolID) {
		item.ProtocolName = best.ProtocolName
	}
}

func qqAccountHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		rows, err := db.QueryContext(r.Context(), "SELECT b.qq_number, b.created_at, b.updated_at, b.service_months, COALESCE(b.service_expires_at, ''), COALESCE(b.node_id, 0), COALESCE(n.name, ''), COALESCE(b.protocol_id, 0), COALESCE(b.nt, 1) FROM qq_bindings b LEFT JOIN mokant_nodes n ON n.id = b.node_id WHERE b.user_id = ? ORDER BY b.id DESC", user.ID)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "账号列表加载失败", nil)
			return
		}
		defer rows.Close()
		items := make([]qqAccountItem, 0)
		for rows.Next() {
			var item qqAccountItem
			if err := rows.Scan(&item.QQNumber, &item.CreatedAt, &item.UpdatedAt, &item.ServiceMonths, &item.ServiceExpiresAt, &item.NodeID, &item.NodeName, &item.ProtocolID, &item.NT); err != nil {
				response.JSON(w, http.StatusInternalServerError, 9002, "账号列表加载失败", nil)
				return
			}
			item.ProtocolName = protocolName(item.ProtocolID)
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "账号列表加载失败", nil)
			return
		}
		if data, listErr := client.ListBots(r.Context()); listErr == nil {
			if bots, valid := parseMokantBots(data); valid {
				for index := range items {
					applyAccountBot(&items[index], bots)
				}
			}
		}
		// 定制版框架已无登录节点概念，所属节点显示服务端连接节点（mokant_nodes.name），不再读 login_node_name。
		response.JSON(w, http.StatusOK, 0, "ok", items)
	}
}

func qqAccountInfoHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || !validQQ(qq) {
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		var boundQQ string
		if err := db.QueryRowContext(r.Context(), "SELECT qq_number FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&boundQQ); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusInternalServerError, 9002, "账号绑定校验失败", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		data, err := client.GetBotInfo(ctx, selfID)
		if err != nil {
			if errors.Is(err, mokant.ErrNotConnected) {
				response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
				return
			}
			response.JSON(w, http.StatusBadGateway, 5032, "获取账号信息失败", nil)
			return
		}
		var info any
		if len(data) == 0 || json.Unmarshal(data, &info) != nil {
			response.JSON(w, http.StatusBadGateway, 5033, "萌卡框架返回的账号信息格式无效", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", info)
	}
}

type qqAccountOption struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func qqAccountNodesHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 供添加/编辑 QQ 表单的节点下拉：返回全部已配置节点的 id/name，默认节点排在最前。
		rows, err := db.QueryContext(r.Context(), "SELECT id, name FROM mokant_nodes ORDER BY is_default DESC, id")
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "节点加载失败", nil)
			return
		}
		defer rows.Close()
		type nodeOption struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}
		items := make([]nodeOption, 0)
		for rows.Next() {
			var n nodeOption
			if err := rows.Scan(&n.ID, &n.Name); err != nil {
				continue
			}
			items = append(items, n)
		}
		response.JSON(w, http.StatusOK, 0, "ok", items)
	}
}

func qqAccountOptionsHandler(client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		nodeClient := client
		if node := r.URL.Query().Get("node_id"); node != "" {
			nodeID, err := strconv.ParseInt(node, 10, 64)
			if err != nil || nodeID < 1 {
				response.JSON(w, http.StatusBadRequest, 4003, "节点参数不合法", nil)
				return
			}
			if manager := client.Manager(); manager != nil {
				nodeClient, err = manager.Client(nodeID)
				if err != nil {
					response.JSON(w, http.StatusServiceUnavailable, 5031, "选择的节点尚未连接", nil)
					return
				}
			}
		}
		protocolData, err := nodeClient.ListProtocols(ctx)
		if err != nil {
			response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
			return
		}
		protocols := parseMokantProtocols(protocolData)
		if len(protocols) == 0 {
			response.JSON(w, http.StatusBadGateway, 5033, "当前节点没有可用的安卓协议", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", map[string]any{"protocols": protocols})
	}
}

var errFrameworkOtherNode = errors.New("该账号已存在于其他节点，当前节点无法自动清理，请联系管理员处理")

func locateFrameworkAccount(ctx context.Context, client *mokant.Client, selfID int64) (found bool, protocolID int64, status int, err error) {
	data, listErr := client.ListBots(ctx)
	if listErr != nil {
		return false, 0, 0, listErr
	}
	bots, ok := parseMokantBots(data)
	if !ok {
		return false, 0, 0, errors.New("框架账号列表解析失败")
	}
	for _, b := range bots {
		if b.SelfID == selfID {
			return true, effectiveProtocolID(b.ProtocolID), b.Status, nil
		}
	}
	return false, 0, 0, nil
}

// forceRemoveFrameworkAccount 在当前节点强制下线并删除指定 QQ（本地无绑定的框架孤儿）。
// 在线/登录中先 offline，等待离线后 delete，并轮询确认移除；当前节点找不到则返回 errFrameworkOtherNode。
func forceRemoveFrameworkAccount(ctx context.Context, client *mokant.Client, selfID int64) error {
	found, protoID, status, err := locateFrameworkAccount(ctx, client, selfID)
	if err != nil {
		return fmt.Errorf("读取框架账号失败：%w", err)
	}
	if !found {
		return errFrameworkOtherNode
	}
	// 在线(1)或登录中(2)：先下线/取消登录；已离线(0)无需调用，offline 对离线号会报错。
	if status != 0 {
		_, _ = client.OfflineAccount(ctx, selfID, protoID)
	}
	// 等待账号变为离线（delete 仅支持离线号）；若已从列表消失则视为已清理。
	offlineDeadline := time.Now().Add(20 * time.Second)
	for {
		curFound, curProto, curStatus, lerr := locateFrameworkAccount(ctx, client, selfID)
		if lerr == nil && !curFound {
			return nil
		}
		if lerr == nil && curFound && curStatus == 0 {
			protoID = curProto
			break
		}
		if !time.Now().Before(offlineDeadline) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
	if _, err := client.DeleteAccount(ctx, selfID, protoID); err != nil {
		return fmt.Errorf("删除框架账号失败：%w", err)
	}
	// 轮询确认账号已从当前节点列表移除。
	confirmDeadline := time.Now().Add(20 * time.Second)
	for {
		curFound, _, _, lerr := locateFrameworkAccount(ctx, client, selfID)
		if lerr == nil && !curFound {
			return nil
		}
		if !time.Now().Before(confirmDeadline) {
			return errors.New("框架账号删除后仍在列表中，请稍后重试")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func qqAccountAddHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		var input struct {
			QQNumber              string          `json:"qq_number"`
			Password              string          `json:"password"`
			ProtocolID            *int64          `json:"protocol_id"`
			LegacyDeviceProfileID json.RawMessage `json:"device_profile_id"` // 兼容旧版前端，设备由萌卡分配。

			NodeID int64  `json:"node_id"`
			NT     *int64 `json:"nt"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if decodeErr := decoder.Decode(&input); decodeErr != nil {
			response.JSON(w, http.StatusBadRequest, 4003, "请求参数不合法", nil)
			return
		}
		// 登录模式：省略 nt 或传 1 时默认 NT（1）；显式传 0 才用 WT。
		ntMode := int64(1)
		if input.NT != nil && *input.NT == 0 {
			ntMode = 0
		}
		if !validQQ(input.QQNumber) || strings.TrimSpace(input.Password) == "" || input.ProtocolID == nil || *input.ProtocolID < 0 {
			response.JSON(w, http.StatusBadRequest, 4003, "请输入有效的账号、密码和协议", nil)
			return
		}
		var ownerID sql.NullInt64
		if err := db.QueryRowContext(r.Context(), "SELECT user_id FROM qq_bindings WHERE qq_number = ?", input.QQNumber).Scan(&ownerID); err == nil {
			if ownerID.Valid && ownerID.Int64 != user.ID {
				response.JSON(w, http.StatusConflict, 4006, "该账号已绑定其他用户", nil)
			} else {
				response.JSON(w, http.StatusConflict, 4007, "该账号已添加，无法修改", nil)
			}
			return
		}
		var connectionNodeID int64
		nodeQuery := "SELECT id FROM mokant_nodes WHERE is_default = 1 ORDER BY id LIMIT 1"
		nodeArgs := []any{}
		if input.NodeID > 0 {
			nodeQuery = "SELECT id FROM mokant_nodes WHERE id = ?"
			nodeArgs = append(nodeArgs, input.NodeID)
		}
		if err := db.QueryRowContext(r.Context(), nodeQuery, nodeArgs...).Scan(&connectionNodeID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusBadRequest, 4003, "连接节点不可用", nil)
				return
			}
			response.JSON(w, http.StatusInternalServerError, 9002, "连接节点读取失败", nil)
			return
		}
		nodeClient := client
		if manager := client.Manager(); manager != nil {
			var err error
			nodeClient, err = manager.Client(connectionNodeID)
			if err != nil {
				response.JSON(w, http.StatusServiceUnavailable, 5031, "选择的节点尚未连接", nil)
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		protocolData, err := nodeClient.ListProtocols(ctx)
		if err != nil {
			response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
			return
		}
		if !optionContains(parseMokantProtocols(protocolData), *input.ProtocolID) {
			response.JSON(w, http.StatusBadRequest, 4003, "当前节点不支持所选协议", nil)
			return
		}
		selfID, _ := strconv.ParseInt(input.QQNumber, 10, 64)
		protocolID := effectiveProtocolID(*input.ProtocolID)
		password := strings.TrimSpace(input.Password)
		// 新号登录可能触发设备验证/滑块/短信或代理较慢，单独给 add_account 更长的
		// 等待时间（90 秒），避免后端先超时、框架却继续持锁，导致后续添加被“正在处理中”拦截。
		addCtx, addCancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer addCancel()
		result, err := nodeClient.AddAccount(addCtx, selfID, password, protocolID, ntMode)
		if err != nil {
			frameworkMsg := err.Error()
			frameworkCode := 0
			var actionErr *mokant.ActionError
			if errors.As(err, &actionErr) {
				frameworkCode = actionErr.Code
				if actionErr.Message != "" {
					frameworkMsg = actionErr.Message
				}
			}
			slog.Default().Error("add_account 失败", "qq", input.QQNumber, "framework_code", frameworkCode, "error", err)
			if !strings.Contains(frameworkMsg, "正在运行或变更中") {
				response.JSON(w, http.StatusBadGateway, 5032, "添加账号失败："+frameworkMsg, map[string]any{"framework_message": frameworkMsg})
				return
			}
			// 命中“正在运行或变更中”：该 QQ 在本地无任何绑定（前面已拦截有绑定的情况），
			// 是框架上的在线/登录中/离线残留号。自动在当前节点下线并删除，再重试一次 add，让添加继续。
			cleanupCtx, cleanupCancel := context.WithTimeout(r.Context(), 50*time.Second)
			cleanErr := forceRemoveFrameworkAccount(cleanupCtx, nodeClient, selfID)
			cleanupCancel()
			if cleanErr != nil {
				if errors.Is(cleanErr, errFrameworkOtherNode) {
					// 账号归属其他节点，当前节点无法触达：给出独立友好提示，不做破坏性重试。
					response.JSON(w, http.StatusConflict, 5034, cleanErr.Error(), map[string]any{"framework_message": frameworkMsg})
				} else {
					response.JSON(w, http.StatusBadGateway, 5032, cleanErr.Error(), map[string]any{"framework_message": frameworkMsg})
				}
				return
			}
			// 清理成功，用独立 90s 预算重试 add（承载新号登录等待）。
			retryCtx, retryCancel := context.WithTimeout(r.Context(), 90*time.Second)
			result, err = nodeClient.AddAccount(retryCtx, selfID, password, protocolID, ntMode)
			retryCancel()
			if err != nil {
				retryMsg := err.Error()
				var retryAction *mokant.ActionError
				if errors.As(err, &retryAction) && retryAction.Message != "" {
					retryMsg = retryAction.Message
				}
				slog.Default().Error("清理后重试 add_account 失败", "qq", input.QQNumber, "error", err)
				response.JSON(w, http.StatusBadGateway, 5032, "添加账号失败："+retryMsg, map[string]any{"framework_message": retryMsg})
				return
			}
		}
		encryptedPassword, encErr := secure.Encrypt(password)
		if encErr != nil {
			encryptedPassword = ""
		}
		now := timeutil.Now()
		_, err = db.ExecContext(r.Context(), "INSERT INTO qq_bindings (qq_number, user_id, node_id, login_node_id, login_node_name, service_months, service_expires_at, protocol_id, password_encrypted, device_profile_id, nt, created_at, updated_at) VALUES (?, ?, ?, 0, '', 0, '', ?, ?, ?, ?, ?, ?)", input.QQNumber, user.ID, connectionNodeID, protocolID, encryptedPassword, registeredDeviceProfileID(result), ntMode, now, now)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "框架已添加账号，但本地绑定保存失败", nil)
			return
		}
		client.RefreshBindingNodes(r.Context())
		response.JSON(w, http.StatusOK, 0, "账号添加成功，当前尚未登录", map[string]any{"qq_number": input.QQNumber, "result": json.RawMessage(result)})
	}
}

func qqAccountUpdateHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qqNumber := strings.TrimSpace(r.PathValue("qq"))
		if !validQQ(qqNumber) {
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		var input struct {
			Password   string `json:"password"`
			ProtocolID *int64 `json:"protocol_id"`
			NodeID     int64  `json:"node_id"`
			NT         *int64 `json:"nt"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.Password) == "" || input.ProtocolID == nil || *input.ProtocolID < 0 {
			response.JSON(w, http.StatusBadRequest, 4003, "请输入账号密码和协议", nil)
			return
		}
		var ownerID int64
		if err := db.QueryRowContext(r.Context(), "SELECT user_id FROM qq_bindings WHERE qq_number = ?", qqNumber).Scan(&ownerID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "账号不存在", nil)
			} else {
				response.JSON(w, http.StatusInternalServerError, 9002, "账号读取失败", nil)
			}
			return
		}
		if ownerID != user.ID {
			response.JSON(w, http.StatusForbidden, 1003, "无权修改该账号", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		// 节点选择：传了 node_id 则校验节点存在；传 0 表示保持当前节点不变。
		if input.NodeID > 0 {
			var nodeExists int64
			if err := db.QueryRowContext(r.Context(), "SELECT id FROM mokant_nodes WHERE id = ?", input.NodeID).Scan(&nodeExists); err != nil {
				response.JSON(w, http.StatusBadRequest, 4003, "选择的节点不存在", nil)
				return
			}
		}
		var currentNodeID int64
		_ = db.QueryRowContext(r.Context(), "SELECT COALESCE(node_id, 1) FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qqNumber, user.ID).Scan(&currentNodeID)
		if currentNodeID == 0 {
			currentNodeID = 1
		}
		movingNode := input.NodeID > 0 && input.NodeID != currentNodeID
		newProtocolID := effectiveProtocolID(*input.ProtocolID)
		if newProtocolID == mokant.ProtocolAndroidPhone || newProtocolID == 4 || newProtocolID == 6 {
			protocolClient := client
			if manager := client.Manager(); manager != nil {
				protocolNode := currentNodeID
				if movingNode {
					protocolNode = input.NodeID
				}
				var err error
				protocolClient, err = manager.Client(protocolNode)
				if err != nil {
					response.JSON(w, http.StatusServiceUnavailable, 5031, "选择的节点尚未连接", nil)
					return
				}
			}
			protocolData, err := protocolClient.ListProtocols(ctx)
			if err != nil {
				response.JSON(w, http.StatusServiceUnavailable, 5031, "无法确认安卓手机协议是否可用", nil)
				return
			}
			if !optionContains(parseMokantProtocols(protocolData), newProtocolID) {
				response.JSON(w, http.StatusBadRequest, 4003, "当前框架不支持安卓手机协议", nil)
				return
			}
		}
		// 登录模式：传了 nt 用新值（0=WT，1=NT）；没传则保留账号当前模式（默认 NT）。
		oldNTMode := bindingNTMode(r.Context(), db, qqNumber, user.ID)
		ntMode := oldNTMode
		if input.NT != nil {
			if *input.NT == 0 {
				ntMode = 0
			} else {
				ntMode = 1
			}
		}
		// 判断该 QQ 是否已在框架中注册
		inFramework := false
		frameworkProtocolID := bindingProtocolID(r.Context(), db, qqNumber, user.ID)
		if botData, err := client.ListBots(ctx); err == nil {
			if bots, ok := parseMokantBots(botData); ok {
				for _, b := range bots {
					if strconv.FormatInt(b.SelfID, 10) == qqNumber {
						inFramework = true
						if b.protocolIDKnown {
							frameworkProtocolID = effectiveProtocolID(b.ProtocolID)
						}
						break
					}
				}
			}
		}
		slog.Default().Info("account-update framework check", "qq", qqNumber, "in_framework", inFramework, "framework_protocol", frameworkProtocolID, "new_protocol", newProtocolID, "nt_mode", ntMode)
		var result json.RawMessage
		var err error
		// 换节点：按文档流程真正提交框架——目标节点 add_account、旧节点下线后
		// delete_account。此前只改本地 node_id 不提交框架，账号仍留在旧节点，
		// 导致后续所有动作报「bot 不属于本节点」。
		if movingNode {
			mgr := client.Manager()
			if mgr == nil {
				response.JSON(w, http.StatusBadGateway, 5032, "节点管理器不可用，无法迁移节点", nil)
				return
			}
			// 旧协议优先取框架实例当前值；未返回协议时才用本地绑定值。
			_, err = mgr.MoveAccountToNode(ctx, input.NodeID, mustParseQQ(qqNumber), frameworkProtocolID, newProtocolID, strings.TrimSpace(input.Password), oldNTMode, ntMode)
			slog.Default().Info("account-move attempt", "qq", qqNumber, "from_node", currentNodeID, "to_node", input.NodeID, "err", err)
			if err == nil {
				result = json.RawMessage("null")
			}
		} else {
			// 0 是有效的安卓手机协议，不视为框架未返回协议。
			oldProtocolID := frameworkProtocolID
			// update_account 要求账号离线，先强制下线该协议实例（账号不在线时忽略错误）
			_, _ = client.OfflineAccount(ctx, mustParseQQ(qqNumber), oldProtocolID)
			result, err = client.UpdateAccount(ctx, mustParseQQ(qqNumber), oldProtocolID, newProtocolID, strings.TrimSpace(input.Password), ntMode)
			slog.Default().Info("account-update attempt1", "qq", qqNumber, "err", err, "code", decodeMokantCode(result))
			if err != nil || decodeMokantCode(result) != 0 {
				// 一次未成功时再次强制下线并重试（覆盖离线协议不一致等场景）
				_, _ = client.OfflineAccount(ctx, mustParseQQ(qqNumber), oldProtocolID)
				result, err = client.UpdateAccount(ctx, mustParseQQ(qqNumber), oldProtocolID, newProtocolID, strings.TrimSpace(input.Password), ntMode)
				slog.Default().Info("account-update attempt2", "qq", qqNumber, "err", err, "code", decodeMokantCode(result))
			}
			if err != nil || decodeMokantCode(result) != 0 {
				// 账号在框架中的实际所在节点可能与系统映射不一致（框架侧漂移或人工调整），
				// 例如映射节点1但实例在节点2 → 节点1 报「账号不属于当前节点」。
				// 跨全部已连接节点重试；在哪个节点成功就把绑定归属纠正到哪个节点，避免反复失败。
				if mgr := client.Manager(); mgr != nil && (inFramework || err == nil || !frameworkAccountMissing(err.Error())) {
					crossResult, foundNode, crossErr := mgr.UpdateAccountAcrossNodes(ctx, mustParseQQ(qqNumber), oldProtocolID, newProtocolID, strings.TrimSpace(input.Password), ntMode)
					slog.Default().Info("account-update cross-node retry", "qq", qqNumber, "err", crossErr, "found_node", foundNode)
					if crossErr == nil {
						result, err = crossResult, nil
						_, _ = db.ExecContext(r.Context(), "UPDATE qq_bindings SET node_id = ?, updated_at = ? WHERE qq_number = ?", foundNode, timeutil.Now(), qqNumber)
						client.RefreshBindingNodes(r.Context())
					}
				}
			}
			// 离线实例可能未出现在列表中，优先用 update 保留萌卡已分配的设备。
			if !inFramework && err != nil && frameworkAccountMissing(err.Error()) {
				result, err = client.AddAccount(ctx, mustParseQQ(qqNumber), strings.TrimSpace(input.Password), newProtocolID, ntMode)
			}
		}

		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "账号修改失败，请确认账号已下线", nil)
			return
		}
		if decodeMokantCode(result) != 0 {
			response.JSON(w, http.StatusBadGateway, 5032, "账号修改失败，请确认账号已下线", result)
			return
		}
		// 同步加密密码，供框架账号丢失时自动重新注册。
		encryptedPassword, encErr := secure.Encrypt(strings.TrimSpace(input.Password))
		if encErr != nil {
			encryptedPassword = ""
		}
		deviceID := registeredDeviceProfileID(result)
		resetDevice := deviceID != 0 || movingNode || frameworkProtocolID != newProtocolID
		if movingNode {
			// 显式切换节点：迁移已提交框架，更新 node_id 并立即刷新内存路由映射。
			_, _ = db.ExecContext(r.Context(), "UPDATE qq_bindings SET login_node_id = ?, login_node_name = ?, protocol_id = ?, password_encrypted = ?, device_profile_id = CASE WHEN ? THEN ? ELSE device_profile_id END, nt = ?, node_id = ?, updated_at = ? WHERE qq_number = ? AND user_id = ?", 0, "", newProtocolID, encryptedPassword, resetDevice, deviceID, ntMode, input.NodeID, timeutil.Now(), qqNumber, user.ID)
			client.RefreshBindingNodes(r.Context())
		} else {
			_, _ = db.ExecContext(r.Context(), "UPDATE qq_bindings SET login_node_id = ?, login_node_name = ?, protocol_id = ?, password_encrypted = ?, device_profile_id = CASE WHEN ? THEN ? ELSE device_profile_id END, nt = ?, updated_at = ? WHERE qq_number = ? AND user_id = ?", 0, "", newProtocolID, encryptedPassword, resetDevice, deviceID, ntMode, timeutil.Now(), qqNumber, user.ID)
		}
		msg := "账号修改成功"
		if movingNode {
			msg = "账号修改成功，已迁移到新节点"
		}
		response.JSON(w, http.StatusOK, 0, msg, result)
	}
}

func completeQQLogin(ctx context.Context, db database.Store, scheduler *autocontrol.Scheduler, userID int64, qq string) {
	now := timeutil.Now()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		slog.Default().Error("QQ 登录后恢复本地状态失败", "qq", qq, "error", err)
		return
	}
	defer tx.Rollback()
	var bindingID int64
	if err = tx.QueryRowContext(ctx, "SELECT id FROM qq_bindings WHERE qq_number = ? AND user_id = ? AND manual_offline = 0", qq, userID).Scan(&bindingID); err == nil {
		// 上线成功：刷新时间并清除自动重登熔断，恢复下一次掉线的自动重登资格。
		_, err = tx.ExecContext(ctx, "UPDATE qq_bindings SET updated_at = ?, auto_reconnect_blocked = 0 WHERE id = ?", now, bindingID)
	}
	if err == nil {
		// Keep the first-login default but never overwrite a saved user switch.
		_, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_control_configs (qq_binding_id, enabled, created_at, updated_at) VALUES (?, 1, ?, ?) ON CONFLICT(qq_binding_id) DO NOTHING`, bindingID, now, now)
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO pet_auto_control_states (qq_binding_id, message, updated_at)
			VALUES (?, '登录成功，按已保存的自动控制设置运行', ?) ON CONFLICT(qq_binding_id) DO NOTHING`, bindingID, now)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		slog.Default().Error("QQ 登录后恢复本地状态失败", "qq", qq, "error", err)
		return
	}
	if config, loadErr := autocontrol.LoadConfig(ctx, db, bindingID); loadErr == nil && scheduler != nil &&
		(config.Enabled || autocontrol.HasAnyIndependentFeature(config)) {
		scheduler.StartBinding(context.Background(), bindingID, qq)
	}
}

// 保留已支持的协议号，未知旧绑定回落到默认平板。
func effectiveProtocolID(id int64) int64 {
	switch id {
	case 0, 1, 2, 4, 6:
		return id
	default:
		return mokant.DefaultProtocolID
	}
}

// bindingProtocolID 读取该账号在本地配置的有效协议 ID，供滑块注册/提交使用；
// 读取失败时回退默认平板协议。
func bindingProtocolID(ctx context.Context, db database.Store, qq string, userID int64) int64 {
	var protocolID int64
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(protocol_id, 0) FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, userID).Scan(&protocolID); err != nil {
		return mokant.DefaultProtocolID
	}
	return effectiveProtocolID(protocolID)
}

// bindingNTMode 读取账号登录模式：1=NT（默认），0=WT。
func bindingNTMode(ctx context.Context, db database.Store, qq string, userID int64) int64 {
	var nt sql.NullInt64
	if err := db.QueryRowContext(ctx, "SELECT nt FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, userID).Scan(&nt); err != nil || !nt.Valid {
		return 1
	}
	if nt.Int64 == 0 {
		return 0
	}
	return 1
}

func registeredDeviceProfileID(result json.RawMessage) int64 {
	var data struct {
		ID int64 `json:"device_profile_id"`
	}
	_ = json.Unmarshal(result, &data)
	return data.ID
}

// reRegisterAccount 在萌卡账号库中缺少实例时，用本地加密密码重新注册。
func reRegisterAccount(ctx context.Context, db database.Store, client *mokant.Client, selfID int64, qq string, userID int64, protocolID int64) bool {
	var encryptedPassword string
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(password_encrypted, '') FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, userID).Scan(&encryptedPassword); err != nil {
		return false
	}
	password, err := secure.Decrypt(encryptedPassword)
	if err != nil || strings.TrimSpace(password) == "" {
		return false
	}
	result, err := client.AddAccount(ctx, selfID, strings.TrimSpace(password), protocolID, bindingNTMode(ctx, db, qq, userID))
	if err != nil {
		return false
	}
	if code := decodeMokantCode(result); code != 0 && code != 1000100 && code != 1000120 {
		return false
	}
	_, _ = db.ExecContext(ctx, "UPDATE qq_bindings SET device_profile_id = ? WHERE qq_number = ? AND user_id = ?", registeredDeviceProfileID(result), qq, userID)
	return true
}

func frameworkAccountMissing(message string) bool {
	return strings.Contains(message, "账号不存在") || strings.Contains(message, "实例不存在")
}

func isAccountMissing(result mokantLoginResult) bool {
	return result.Next == "failed" && frameworkAccountMissing(result.Message)
}

// performAccountLogin 执行一次完整的账号登录（缓存优先、再密码登录），自动处理
// 卡住的登录会话、账号缺失重注册等可恢复情况；成功时遵循已保存的自动控制配置。
// 供 HTTP 登录 handler 与掉线自动重连复用。返回最终登录结果（done/slider/security/identity/failed）。
func performAccountLogin(ctx context.Context, db database.Store, client *mokant.Client, scheduler *autocontrol.Scheduler, selfID int64, qq string, userID int64) mokantLoginResult {
	var protocolID int64
	_ = db.QueryRowContext(ctx, "SELECT COALESCE(protocol_id, 0) FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, userID).Scan(&protocolID)
	protocolID = effectiveProtocolID(protocolID)

	// login_account / cache_login 都要求账号处于离线状态，否则框架直接返回「账号当前不是离线状态」。
	// 卡在「登录中」(status=2) 的会话必须先取消，否则登录会一直报「登录失败」。
	status, _, statusErr := client.BotStatusForQQ(ctx, selfID)
	if statusErr == nil {
		switch status {
		case 1:
			finishAccountLogin(ctx, db, scheduler, userID, selfID, qq)
			return mokantLoginResult{Code: 0, Message: "登录成功", Next: "done"}
		case 2:
			_, _ = client.OfflineAccount(ctx, selfID, protocolID)
			waitForOffline(ctx, client, selfID, 10)
		}
	}

	ntMode := bindingNTMode(ctx, db, qq, userID)
	// attemptLogin：NT 缓存优先、缓存失效再走密码登录；WT 直接走 wtlogin_login_account（无缓存登录）。
	attemptLogin := func() mokantLoginResult {
		if ntMode == 0 {
			wtResult, err := client.WTLoginAccount(ctx, selfID, protocolID)
			if err != nil {
				return mokantLoginResult{Code: 5032, Message: "登录请求失败：" + err.Error(), Next: "failed"}
			}
			return decodeMokantLoginResult(wtResult)
		}
		if cacheData, cacheErr := client.CheckCache(ctx, selfID, protocolID); cacheErr == nil && mokantCacheValid(cacheData) {
			if cacheResult, err := client.CacheLogin(ctx, selfID, protocolID); err == nil {
				lr := decodeMokantLoginResult(cacheResult)
				if lr.Done() || lr.Next == "slider" || lr.Next == "security" || lr.Next == "identity" || lr.Next == "qr" {
					return lr
				}
			}
		}
		pwdResult, err := client.NTLoginAccount(ctx, selfID, protocolID)
		if err != nil {
			return mokantLoginResult{Code: 5032, Message: "登录请求失败：" + err.Error(), Next: "failed"}
		}
		return decodeMokantLoginResult(pwdResult)
	}

	loginResult := attemptLogin()
	// 若因「账号不是离线状态」失败（上面的取消可能未及时生效），再取消一次并重试。
	if loginResult.Next == "failed" && strings.Contains(loginResult.Message, "不是离线状态") {
		_, _ = client.OfflineAccount(ctx, selfID, protocolID)
		waitForOffline(ctx, client, selfID, 10)
		loginResult = attemptLogin()
	}
	// 框架账号库被重置/迁移导致「账号不存在」：用本地加密保存的密码重新注册后再登录。
	if isAccountMissing(loginResult) && reRegisterAccount(ctx, db, client, selfID, qq, userID, protocolID) {
		waitForOffline(ctx, client, selfID, 10)
		loginResult = attemptLogin()
	}
	if loginResult.Done() {
		finishAccountLogin(ctx, db, scheduler, userID, selfID, qq)
	}
	return loginResult
}

func qqOfflineAutoReconnect(db database.Store, client *mokant.Client, scheduler *autocontrol.Scheduler) func([]byte) {
	return func(raw []byte) {
		// 框架事件帧：{"type":"event","data":{"post_type":"bot_offline","self_id":...}}
		var event struct {
			Type string `json:"type"`
			Data struct {
				PostType string `json:"post_type"`
				SelfID   int64  `json:"self_id"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &event) != nil || event.Type != "event" || event.Data.SelfID <= 0 {
			return
		}
		selfID := event.Data.SelfID
		qq := strconv.FormatInt(selfID, 10)
		if event.Data.PostType == "bot_online" {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				restoreQQOnline(ctx, db, scheduler, selfID)
			}()
			return
		}
		if event.Data.PostType != "bot_offline" {
			return
		}
		key := reconnectKey{db, selfID}
		if _, exists := pendingQQReconnects.LoadOrStore(key, struct{}{}); exists {
			return
		}
		go func() {
			defer pendingQQReconnects.Delete(key)
			// 等待框架完成离线清理，避免旧会话未释放时立即重连报「不是离线状态」。
			time.Sleep(15 * time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			userID, eligible := autoReconnectEligible(ctx, db, qq)
			if !eligible {
				return
			}
			result := performAccountLogin(context.WithValue(ctx, automaticLoginKey{}, true), db, client, scheduler, selfID, qq, userID)
			slog.Default().Info("掉线自动重连结果", "qq", qq, "next", result.Next, "message", result.Message)
			// 只自动重登一次：未成功上线（失败或需人工验证）即熔断，后续掉线不再自动重登，
			// 直到人工/自动上线成功由 completeQQLogin 清除标记。
			if !result.Done() {
				if _, err := db.ExecContext(ctx, "UPDATE qq_bindings SET auto_reconnect_blocked = 1, updated_at = ? WHERE qq_number = ?", timeutil.Now(), qq); err != nil {
					slog.Default().Warn("掉线自动重连：熔断标记写入失败", "qq", qq, "error", err)
				} else {
					slog.Default().Info("掉线自动重连：已熔断，等待人工上线", "qq", qq)
				}
			}
		}()
	}
}

func qqAccountLoginHandler(db database.Store, client *mokant.Client, scheduler *autocontrol.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || !validQQ(qq) {
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		var boundQQ string
		if err := db.QueryRowContext(r.Context(), "SELECT qq_number FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&boundQQ); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusInternalServerError, 9002, "账号绑定校验失败", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, `UPDATE qq_bindings SET manual_offline=0 WHERE qq_number=? AND user_id=?`, qq, user.ID); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "上线意图保存失败", nil)
			return
		}
		loginResult := performAccountLogin(ctx, db, client, scheduler, selfID, qq, user.ID)
		// 仍报「账号不存在」且无法自动恢复（多为旧账号从未保存密码）：引导用户修改账号重新输入密码。
		if isAccountMissing(loginResult) {
			response.JSON(w, http.StatusBadGateway, 5032, "框架账号库已重置且未保存该账号密码，请点击「修改账号」重新输入账号密码后再登录", nil)
			return
		}
		if loginResult.Next == "failed" && loginResult.Code == 5032 {
			response.JSON(w, http.StatusBadGateway, 5032, loginResult.Message, nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, loginResult.Message, loginResult)
	}
}

// waitForOffline 轮询账号状态，直到账号回到离线（status=0）或达到最大尝试次数。
func waitForOffline(ctx context.Context, client *mokant.Client, selfID int64, maxAttempts int) {
	for i := 0; i < maxAttempts; i++ {
		if st, _, err := client.BotStatusForQQ(ctx, selfID); err == nil && st == 0 {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// reconcileVerifyResult 处理验证（滑块/扫码/短信/身份）通过后框架异步完成登录的时序：
// 验证票据通过后框架会自动继续登录，但该过程可能在验证接口返回时仍未完成，导致前端误判
// 「登录失败」。这里在返回非 done 时复查账号在线状态，若已在线则按成功处理；验证未通过时
// 账号不会上线，复查后仍保持原结果，前端可继续验证。
// extractAnyInt 兼容 float64 / int / json.Number，从框架响应中安全取整数（如 status_code）。
func extractAnyInt(value any) int {
	switch number := value.(type) {
	case float64:
		return int(number)
	case int:
		return number
	case int64:
		return int(number)
	case json.Number:
		parsed, _ := strconv.Atoi(number.String())
		return parsed
	default:
		return 0
	}
}

// securityQRStatusName 把安全验证二维码状态码映射为状态名（定制版 query_security_verify_qr）：
// 0=waiting、1=confirmed、2=expired、3=scanned、4=canceled。
func securityQRStatusName(code int) string {
	switch code {
	case 1:
		return "confirmed"
	case 2:
		return "expired"
	case 3:
		return "scanned"
	case 4:
		return "canceled"
	default:
		return "waiting"
	}
}

// probeQQOnlineOnce 单次探测账号是否已在线（短超时，避免阻塞前端每秒轮询）。
// 仅 status==1（在线）返回 true；离线(0)、不在列表(0)、查询失败(-1)一律 false，
// 绝不把"连接抖动 / 未知"误判为在线。
func probeQQOnlineOnce(parent context.Context, client *mokant.Client, selfID int64) bool {
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	status, _, err := client.BotStatusForQQ(ctx, selfID)
	return err == nil && status == 1
}

func reconcileVerifyResult(ctx context.Context, client *mokant.Client, selfID int64, result mokantLoginResult) mokantLoginResult {
	if result.Done() {
		return result
	}
	for i := 0; i < 6; i++ {
		if ctx.Err() != nil {
			break
		}
		if st, _, err := client.BotStatusForQQ(ctx, selfID); err == nil && st == 1 {
			return mokantLoginResult{Code: 0, Message: "登录成功", Next: "done"}
		}
		select {
		case <-ctx.Done():
			return result
		case <-time.After(500 * time.Millisecond):
		}
	}
	return result
}

func qqSecurityMethodsHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		ntMode := bindingNTMode(r.Context(), db, qq, user.ID)
		var protocolID int64
		_ = db.QueryRowContext(r.Context(), "SELECT COALESCE(protocol_id, 1) FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&protocolID)
		protocolID = effectiveProtocolID(protocolID)
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		var data json.RawMessage
		if ntMode == 0 {
			// WT 仅在等待短信时可取安全验证方式。
			data, err = client.WTGetSecurityVerifyMethods(ctx, selfID, protocolID)
		} else {
			data, err = client.NTGetSecurityVerifyMethods(ctx, selfID, protocolID)
		}
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "安全验证方式查询失败", nil)
			return
		}
		var body map[string]any
		if json.Unmarshal(data, &body) != nil {
			response.JSON(w, http.StatusBadGateway, 5033, "安全验证方式响应无效", nil)
			return
		}
		reason, _ := body["reason"].(map[string]any)
		methods, _ := body["methods"].(map[string]any)
		prompt := firstString(reason, "prompt")
		if prompt == "" {
			prompt = firstString(methods, "prompt")
		}
		response.JSON(w, http.StatusOK, 0, "安全验证方式查询成功", map[string]any{"prompt": prompt, "reason": reason, "methods": methods})
	}
}

func qqSecurityQRHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		protocolID := bindingProtocolID(r.Context(), db, strings.TrimSpace(r.PathValue("qq")), user.ID)
		// 安全验证扫码二维码仅 NT 模式提供（WT 无扫码安全验证）。
		data, err := client.NTGetSecurityVerifyQR(ctx, selfID, protocolID)
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "登录二维码创建失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "登录二维码创建成功", data)
	}
}

func qqSecurityQRStatusHandler(db database.Store, client *mokant.Client, scheduler *autocontrol.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			GuaranteeToken string `json:"guarantee_token"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.GuaranteeToken) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "二维码验证参数不完整", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		protocolID := bindingProtocolID(r.Context(), db, strings.TrimSpace(r.PathValue("qq")), user.ID)
		data, err := client.NTQuerySecurityVerifyQR(ctx, selfID, protocolID, strings.TrimSpace(input.GuaranteeToken))
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "二维码状态查询失败", nil)
			return
		}
		var query map[string]any
		_ = json.Unmarshal(data, &query)
		loginResult := decodeQRLoginResult(data)
		statusCode := extractAnyInt(query["status_code"])
		status, _ := query["status"].(string)
		if status == "" {
			status = securityQRStatusName(statusCode)
		}
		confirmed := loginResult.Done() || status == "confirmed" || statusCode == 1
		// 兜底：扫码确认后框架可能直接把账号上线，但二维码状态帧因异步/重连未回到 confirmed，
		// 此时以 get_bot_list 的实际在线状态为最终权威信号，避免网站一直卡在验证页。
		if !confirmed && probeQQOnlineOnce(r.Context(), client, selfID) {
			confirmed = true
			status = "confirmed"
			statusCode = 1
			loginResult = mokantLoginResult{Code: 0, Message: "登录成功", Next: "done"}
		}
		result := map[string]any{"status": status, "raw": query}
		if statusCode != 0 {
			result["status_code"] = statusCode
		}
		// 定制版扫码确认（status=confirmed / status_code=1 / next=done / 实际已在线）时框架自动完成登录
		if confirmed {
			loginResult = reconcileVerifyResult(ctx, client, selfID, loginResult)
			if loginResult.Done() {
				status = "confirmed"
				result["status"] = status
				result["status_code"] = 1
				completeQQLogin(r.Context(), db, scheduler, user.ID, strings.TrimSpace(r.PathValue("qq")))
			}
			result["login_result"] = loginResult
		}
		response.JSON(w, http.StatusOK, 0, "二维码状态查询成功", result)
	}
}

func qqSecurityConfirmHandler(db database.Store, client *mokant.Client, scheduler *autocontrol.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			GuaranteeToken string `json:"guarantee_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&input)
		token := strings.TrimSpace(input.GuaranteeToken)
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		qqStr := strings.TrimSpace(r.PathValue("qq"))

		var result mokantLoginResult
		if token != "" {
			// 标准安全验证二维码流程（verify_list 含 10）：用 guarantee_token 查询
			// query_security_verify_qr。定制版扫码确认后框架自动继续登录，没有独立的
			// “继续登录”接口，直接查询扫码状态即可。
			data, qerr := client.NTQuerySecurityVerifyQR(ctx, selfID, bindingProtocolID(r.Context(), db, qqStr, user.ID), token)
			if qerr != nil {
				response.JSON(w, http.StatusBadGateway, 5032, "二维码状态查询失败，请确认已完成扫码", nil)
				return
			}
			result = decodeQRLoginResult(data)
			var body map[string]any
			_ = json.Unmarshal(data, &body)
		} else {
			// 「其他方式验证」：verify_list 不含 3/4/10（如 16）时，文档要求直接用登录结果
			// 里的 security_url 在手机 QQ/浏览器完成验证，此流程没有 guarantee_token。
			// 不能再像以前那样直接报“缺少二维码凭据”，否则用户扫码完成后点“继续登录”必卡死。
			result = mokantLoginResult{Code: 140022010, Message: "请在手机端完成安全验证", Next: "security"}
		}

		// 兜底：框架已实际在线即视为确认完成，不依赖二维码状态字符串。
		if !result.Done() && probeQQOnlineOnce(r.Context(), client, selfID) {
			result = mokantLoginResult{Code: 0, Message: "登录成功", Next: "done"}
		}
		// 短轮询在线状态，覆盖框架异步上线、二维码状态帧未及时回 confirmed 的情况。
		result = reconcileVerifyResult(ctx, client, selfID, result)

		// 「其他方式验证」（无 token）且仍未上线：用户已在 security_url 页面完成验证并点击“我已完成”。
		// 文档新增 ntlogin_retry_security_verify，在当前登录会话继续登录（无需 offline、无需重新
		// login_account，避免重开会话/5 分钟计时）；若会话已超时离线导致 retry 被拒（ok:false），
		// 按文档回退为重新发起密码登录。验证尚未完成时返回新的 security_url/security_verify，
		// 前端据此继续展示验证入口，而不是报错。
		if !result.Done() && token == "" {
			var protocolID int64
			_ = db.QueryRowContext(r.Context(), "SELECT COALESCE(protocol_id, 0) FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qqStr, user.ID).Scan(&protocolID)
			protocolID = effectiveProtocolID(protocolID)
			// 兜底：ntlogin_retry_security_verify 仅适用 NT。WT 账号在 security 阶段应走
			// wtlogin_get_sms/check_sms（前端 isWTAccount 正确时不会进入此入口）。若仍有请求打到
			// 这里，直接返回明确提示，绝不静默调用 NT 接口导致模式不符 ok:false 而卡住。
			if bindingNTMode(r.Context(), db, qqStr, user.ID) == 0 {
				slog.Default().Warn("security-confirm rejected WT account", "qq", qqStr, "user_id", user.ID)
				response.JSON(w, http.StatusBadRequest, 4003, "WT 账号请使用密保短信验证，不支持此入口", nil)
				return
			}
			// 文档：外部页面完成验证后，点“我已完成”调用 ntlogin_retry_security_verify 在当前会话继续登录。
			// 外部验证状态同步存在延迟，首次可能仍返回 security，文档允许“完成验证后再次调用”，
			// 因此在有限时间内重试，避免用户必须取消再重新登录。
			retryCtx, retryCancel := context.WithTimeout(r.Context(), 10*time.Second)
			defer retryCancel()
			for attempt := 0; attempt < 3; attempt++ {
				if result.Done() || retryCtx.Err() != nil {
					break
				}
				if attempt > 0 {
					select {
					case <-retryCtx.Done():
					case <-time.After(2 * time.Second):
					}
					if retryCtx.Err() != nil {
						break
					}
				}
				data, lerr := client.NTRetrySecurityVerify(retryCtx, selfID, protocolID)
				if lerr != nil {
					if !securitySessionRejected(lerr) {
						// A transport timeout can hide a successful continuation.
						// Reconcile first, never blindly create a fresh login session.
						result.Message = "继续登录结果尚未确认，请稍后核对在线状态"
						break
					}
					slog.Default().Warn("security-confirm session rejected, fallback login", "qq", qqStr, "attempt", attempt, "error", lerr)
					// retry 被拒（会话超时/离线）：按文档回退为重新发起密码登录，仅一次，随后结束循环。
					if data2, lerr2 := client.NTLoginAccount(retryCtx, selfID, protocolID); lerr2 == nil {
						result = decodeMokantLoginResult(data2)
					} else {
						slog.Default().Error("security-confirm fallback login failed", "qq", qqStr, "error", lerr2)
					}
					break
				}
				relogin := decodeMokantLoginResult(data)
				slog.Default().Info("security-confirm retry result", "qq", qqStr, "attempt", attempt, "next", relogin.Next)
				if relogin.Next != "security" {
					// done / slider / identity / failed：采用该结果并结束重试。
					result = relogin
					break
				}
				// 仍在安全验证：刷新入口与票据，探测是否已异步上线，未上线则等待后再次 retry。
				result.Message = relogin.Message
				if relogin.SecurityURL != "" {
					result.SecurityURL = relogin.SecurityURL
				}
				if relogin.SecurityVerify != nil {
					result.SecurityVerify = relogin.SecurityVerify
				}
				if probeQQOnlineOnce(retryCtx, client, selfID) {
					result = mokantLoginResult{Code: 0, Message: "登录成功", Next: "done"}
					break
				}
			}
			finishCtx, finishCancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer finishCancel()
			result = reconcileVerifyResult(finishCtx, client, selfID, result)
		}

		if result.Done() {
			completeQQLogin(r.Context(), db, scheduler, user.ID, qqStr)
		}
		slog.Default().Info("security-confirm finished", "qq", qqStr, "next", result.Next, "done", result.Done())
		response.JSON(w, http.StatusOK, 0, result.Message, result)
	}
}

func qqSecuritySMSHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		qqStr := strings.TrimSpace(r.PathValue("qq"))
		ntMode := bindingNTMode(r.Context(), db, qqStr, user.ID)
		var input struct {
			VerifyType int    `json:"verify_type"`
			Sign       string `json:"sign"`
		}
		_ = json.NewDecoder(r.Body).Decode(&input)
		// NT 必须带 verify_type/sign；WT 只需账号标识，无需这些参数。
		if ntMode != 0 && ((input.VerifyType != 3 && input.VerifyType != 4) || strings.TrimSpace(input.Sign) == "") {
			response.JSON(w, http.StatusBadRequest, 4003, "短信验证参数不合法", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		var data json.RawMessage
		if ntMode == 0 {
			protocolID := bindingProtocolID(r.Context(), db, qqStr, user.ID)
			data, err = client.WTGetSMS(ctx, selfID, protocolID)
		} else {
			data, err = client.NTGetSMS(ctx, selfID, bindingProtocolID(r.Context(), db, qqStr, user.ID), input.VerifyType, strings.TrimSpace(input.Sign))
		}
		if err != nil {
			slog.Default().Error("security-sms request failed", "qq", qqStr, "nt_mode", ntMode, "error", err)
			response.JSON(w, http.StatusBadGateway, 5032, "短信验证请求失败", nil)
			return
		}
		slog.Default().Info("security-sms requested", "qq", qqStr, "nt_mode", ntMode)
		response.JSON(w, http.StatusOK, 0, "短信验证请求成功", data)
	}
}

func qqSecuritySMSCheckHandler(db database.Store, client *mokant.Client, scheduler *autocontrol.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			VerifyType int    `json:"verify_type"`
			Sign       string `json:"sign"`
			Code       string `json:"code"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			response.JSON(w, http.StatusBadRequest, 4003, "短信验证参数不合法", nil)
			return
		}
		qqStr := strings.TrimSpace(r.PathValue("qq"))
		ntMode := bindingNTMode(r.Context(), db, qqStr, user.ID)
		// NT 必须带 verify_type/sign；WT 只需 code，无需 verify_type/sign。
		if ntMode != 0 {
			if (input.VerifyType != 3 && input.VerifyType != 4) || strings.TrimSpace(input.Sign) == "" || input.VerifyType == 4 && strings.TrimSpace(input.Code) == "" {
				response.JSON(w, http.StatusBadRequest, 4003, "短信验证参数不合法", nil)
				return
			}
		} else if strings.TrimSpace(input.Code) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "请输入短信验证码", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		var data json.RawMessage
		if ntMode == 0 {
			// WT：只需账号标识与验证码，校验通过后自动继续登录并返回 LoginResult。
			protocolID := bindingProtocolID(r.Context(), db, qqStr, user.ID)
			data, err = client.WTCheckSMS(ctx, selfID, protocolID, strings.TrimSpace(input.Code))
		} else {
			// NT：ntlogin_check_sms 内部按 verify_type 决定是否携带 code。
			data, err = client.NTCheckSMS(ctx, selfID, bindingProtocolID(r.Context(), db, qqStr, user.ID), input.VerifyType, strings.TrimSpace(input.Sign), strings.TrimSpace(input.Code))
		}
		if err != nil {
			slog.Default().Error("security-sms check failed", "qq", qqStr, "nt_mode", ntMode, "error", err)
			response.JSON(w, http.StatusBadGateway, 5032, "短信验证提交失败", nil)
			return
		}
		var checked map[string]any
		_ = json.Unmarshal(data, &checked)
		loginResult := reconcileVerifyResult(ctx, client, selfID, decodeSMSLoginResult(data))
		slog.Default().Info("security-sms checked", "qq", qqStr, "nt_mode", ntMode, "done", loginResult.Done(), "next", loginResult.Next)
		// 出现 result.state 表示校验未通过（state=2/code=3 表示尚未收到短信，可同 sign 重试）。
		if resultNode, ok := checked["result"].(map[string]any); ok {
			if _, hasState := resultNode["state"]; hasState && !loginResult.Done() && loginResult.Code == 5033 {
				response.JSON(w, http.StatusOK, 0, "短信验证结果已返回", map[string]any{"verified": false, "result": checked})
				return
			}
		}
		if loginResult.Done() {
			completeQQLogin(r.Context(), db, scheduler, user.ID, strings.TrimSpace(r.PathValue("qq")))
			response.JSON(w, http.StatusOK, 0, "短信验证结果已返回", map[string]any{"verified": true, "login_result": loginResult})
			return
		}
		response.JSON(w, http.StatusOK, 0, "短信验证结果已返回", map[string]any{"verified": false, "result": checked, "login_result": loginResult})
	}
}

func qqIdentityCaptchaHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			Ticket  string `json:"ticket"`
			Randstr string `json:"randstr"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.Ticket) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "身份验证参数不完整", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		protocolID := bindingProtocolID(r.Context(), db, strings.TrimSpace(r.PathValue("qq")), user.ID)
		data, err := client.SubmitAccountIdentityCaptcha(ctx, selfID, protocolID, strings.TrimSpace(input.Ticket), strings.TrimSpace(input.Randstr))
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "身份验证提交失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "身份验证已提交", data)
	}
}

func qqIdentityPhoneHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			Mobile   string `json:"mobile"`
			AreaCode string `json:"area_code"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.Mobile) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "请输入绑定手机号", nil)
			return
		}
		areaCode := strings.TrimPrefix(strings.TrimSpace(input.AreaCode), "+")
		if areaCode == "" {
			areaCode = "86"
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		protocolID := bindingProtocolID(r.Context(), db, strings.TrimSpace(r.PathValue("qq")), user.ID)
		data, err := client.SubmitAccountIdentityPhone(ctx, selfID, protocolID, strings.TrimSpace(input.Mobile), areaCode)
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "身份验证短信请求失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "身份验证短信已返回", data)
	}
}

func qqIdentitySMSConfirmHandler(db database.Store, client *mokant.Client, scheduler *autocontrol.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			Mobile   string `json:"mobile"`
			AreaCode string `json:"area_code"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.Mobile) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "身份验证参数不完整", nil)
			return
		}
		areaCode := strings.TrimPrefix(strings.TrimSpace(input.AreaCode), "+")
		if areaCode == "" {
			areaCode = "86"
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		data, err := client.ConfirmAccountIdentitySMS(ctx, selfID, bindingProtocolID(r.Context(), db, strings.TrimSpace(r.PathValue("qq")), user.ID), strings.TrimSpace(input.Mobile), areaCode)
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "身份验证短信确认失败", nil)
			return
		}
		result := reconcileVerifyResult(ctx, client, selfID, decodeMokantLoginResult(data))
		if result.Done() {
			completeQQLogin(r.Context(), db, scheduler, user.ID, strings.TrimSpace(r.PathValue("qq")))
		}
		response.JSON(w, http.StatusOK, 0, result.Message, result)
	}
}

func qqSecuritySliderHandler(db database.Store, client *mokant.Client, scheduler *autocontrol.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			Ticket  string `json:"ticket"`
			Randstr string `json:"randstr"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.Ticket) == "" || strings.TrimSpace(input.Randstr) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "滑块验证参数不完整", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		qqStr := strings.TrimSpace(r.PathValue("qq"))
		protocolID := bindingProtocolID(r.Context(), db, qqStr, user.ID)
		ntMode := bindingNTMode(r.Context(), db, qqStr, user.ID)
		var data json.RawMessage
		if ntMode == 0 {
			data, err = client.WTSubmitSlider(ctx, selfID, protocolID, strings.TrimSpace(input.Ticket), strings.TrimSpace(input.Randstr))
		} else {
			data, err = client.NTSubmitSlider(ctx, selfID, protocolID, strings.TrimSpace(input.Ticket), strings.TrimSpace(input.Randstr))
		}
		if err != nil {
			slog.Warn("captcha submit_slider failed", "qq", r.PathValue("qq"), "err", err.Error())
			response.JSON(w, http.StatusBadGateway, 5032, "滑块验证提交失败", nil)
			return
		}
		result := reconcileVerifyResult(ctx, client, selfID, decodeMokantLoginResult(data))
		if result.Done() {
			completeQQLogin(r.Context(), db, scheduler, user.ID, strings.TrimSpace(r.PathValue("qq")))
		}
		response.JSON(w, http.StatusOK, 0, result.Message, result)
	}
}

// qqRegisterCaptchaHandler 为等待滑块验证的账号注册框架托管验证页面，
// 返回 uuid 与 captcha_url（框架服务端需配置 MENGKA_PUBLIC_URL）。
func qqRegisterCaptchaHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			SliderURL string `json:"slider_url"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.SliderURL) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "缺少滑块地址", nil)
			return
		}
		protocolID := bindingProtocolID(r.Context(), db, strings.TrimSpace(r.PathValue("qq")), user.ID)
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		data, err := client.RegisterCaptcha(ctx, selfID, protocolID, strings.TrimSpace(input.SliderURL))
		if err != nil {
			slog.Error("captcha register failed", "qq", r.PathValue("qq"), "err", err.Error())
			response.JSON(w, http.StatusBadGateway, 5032, "滑块验证页面注册失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", json.RawMessage(data))
	}
}

// qqCaptchaHeartbeatHandler 查询已注册滑块的验证状态（pending/ready/expired）。
func qqCaptchaHeartbeatHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.UserFromContext(r.Context()); !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			UUID string `json:"uuid"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.UUID) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "缺少验证会话标识", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		data, err := client.CaptchaHeartbeat(ctx, selfID, strings.TrimSpace(input.UUID))
		if err != nil {
			slog.Warn("captcha heartbeat failed", "qq", r.PathValue("qq"), "err", err.Error())
			response.JSON(w, http.StatusBadGateway, 5032, "滑块状态查询失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", json.RawMessage(data))
	}
}

var (
	tcaptchaMu      sync.Mutex
	tcaptchaBody    []byte
	tcaptchaFetched time.Time
)

// qqTCaptchaJSHandler 从服务器侧抓取腾讯官方 TCaptcha.js 并同源返回，
// 避免用户手机直接访问腾讯 CDN 失败导致滑块空白。
func qqTCaptchaJSHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tcaptchaMu.Lock()
		defer tcaptchaMu.Unlock()
		if len(tcaptchaBody) == 0 || time.Since(tcaptchaFetched) > 10*time.Minute {
			resp, err := http.Get("https://captcha.gtimg.com/TCaptcha.js")
			if err != nil {
				http.Error(w, "tcaptcha unavailable", http.StatusBadGateway)
				return
			}
			body, rerr := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
			resp.Body.Close()
			if rerr != nil || resp.StatusCode != 200 || len(body) == 0 {
				http.Error(w, "tcaptcha unavailable", http.StatusBadGateway)
				return
			}
			tcaptchaBody = body
			tcaptchaFetched = time.Now()
		}
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		// 按当前 QQ 把主 JS 里的腾讯域名改写为同源代理，frame/点选资源随之全部走后端。
		_, _ = w.Write(rewriteCaptchaBody(tcaptchaBody, strings.TrimSpace(r.PathValue("qq"))))
	}
}

func qqCaptchaProxyHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := verifyQQAccess(r, db); err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			URL     string            `json:"url"`
			Method  string            `json:"method"`
			Headers map[string]string `json:"headers"`
			Body    string            `json:"body"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || !captchaProxyURLAllowed(input.URL) {
			response.JSON(w, http.StatusBadRequest, 4003, "验证码代理地址不合法", nil)
			return
		}
		method := strings.ToUpper(strings.TrimSpace(input.Method))
		if method == "" {
			method = http.MethodGet
		}
		// 定制版框架不再提供 captcha_proxy，由后端直接转发腾讯验证码资源。
		status, hdr, data, err := captchaDirectRequest(strings.TrimSpace(input.URL), method, input.Headers, []byte(input.Body))
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "验证码代理请求失败", nil)
			return
		}
		writeCaptchaDirectResponse(w, status, hdr, data, strings.TrimSpace(r.PathValue("qq")))
	}
}

func qqCaptchaBrowserProxyHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := verifyQQAccess(r, db); err != nil {
			writeQQAccessError(w, err)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		path := strings.TrimLeft(chi.URLParam(r, "*"), "/")
		if path == "" {
			http.Error(w, "missing captcha path", http.StatusBadRequest)
			return
		}
		target := "https://t.captcha.qq.com/" + path
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			http.Error(w, "captcha request too large", http.StatusRequestEntityTooLarge)
			return
		}
		headers := make(map[string]string)
		for _, name := range []string{"Accept", "Content-Type", "Origin", "Referer", "User-Agent", "X-Requested-With"} {
			if value := strings.TrimSpace(r.Header.Get(name)); value != "" {
				headers[name] = value
			}
		}
		status, hdr, data, err := captchaDirectRequestTo(target, r.Method, headers, body, "t.captcha.qq.com")
		if err != nil {
			slog.Default().Error("captcha-proxy upstream error", "qq", qq, "path", captchaLogPath(path), "ua", captchaLogUA(r), "has_cookie", r.Header.Get("Cookie") != "", "err", err)
			http.Error(w, "captcha proxy request failed", http.StatusBadGateway)
			return
		}
		slog.Default().Info("captcha-proxy", "qq", qq, "method", r.Method, "path", captchaLogPath(path), "ua", captchaLogUA(r), "mobile", captchaIsMobile(r), "has_cookie", r.Header.Get("Cookie") != "", "status", status, "up_ct", hdr.Get("Content-Type"), "bytes", len(data))
		writeCaptchaDirectResponse(w, status, hdr, data, qq)
	}
}

// qqCaptchaStaticProxyHandler 代理腾讯验证码静态资源域名 captcha.gtimg.com
// （frame JS、点选/滑块 template HTML、dy-jy/dy-ele 脚本、样式等），让手机端无需直连该 CDN。
func qqCaptchaStaticProxyHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := verifyQQAccess(r, db); err != nil {
			writeQQAccessError(w, err)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		path := strings.TrimLeft(chi.URLParam(r, "*"), "/")
		if path == "" {
			http.Error(w, "missing captcha path", http.StatusBadRequest)
			return
		}
		target := "https://captcha.gtimg.com/" + path
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			http.Error(w, "captcha request too large", http.StatusRequestEntityTooLarge)
			return
		}
		headers := make(map[string]string)
		for _, name := range []string{"Accept", "Content-Type", "Origin", "Referer", "User-Agent", "X-Requested-With"} {
			if value := strings.TrimSpace(r.Header.Get(name)); value != "" {
				headers[name] = value
			}
		}
		status, hdr, data, err := captchaDirectRequestTo(target, r.Method, headers, body, "captcha.gtimg.com")
		if err != nil {
			slog.Default().Error("captcha-static upstream error", "qq", qq, "path", captchaLogPath(path), "ua", captchaLogUA(r), "has_cookie", r.Header.Get("Cookie") != "", "err", err)
			http.Error(w, "captcha static request failed", http.StatusBadGateway)
			return
		}
		slog.Default().Info("captcha-static", "qq", qq, "method", r.Method, "path", captchaLogPath(path), "ua", captchaLogUA(r), "mobile", captchaIsMobile(r), "has_cookie", r.Header.Get("Cookie") != "", "status", status, "up_ct", hdr.Get("Content-Type"), "bytes", len(data))
		writeCaptchaDirectResponse(w, status, hdr, data, qq)
	}
}

// qqCaptchaHostProxyHandler 把萌卡框架的滑块托管页（MENGKA_PUBLIC_URL，节点仅提供 HTTP）
// 通过后端同源 HTTPS 反向代理给手机端：宠物后台是 https，框架托管页是 http，直接用 iframe 加载
// 会被浏览器按 mixed content 拦截导致页面空白。仅转发 /openapi/captcha/ 下的 GET/POST，
// 目标主机由 QQ 绑定节点（或默认节点）固定，不接受客户端传入，避免成为通用代理（SSRF）。
func qqCaptchaHostProxyHandler(db database.Store) http.HandlerFunc {
	// 严格白名单：托管页 HTML、sdk.js、result 提交、以及框架对腾讯验证码资源的同源 proxy。
	// 域名段仅允许域名字符，路径段不得穿越，防止该反代被当成通用 HTTP 代理（SSRF）。
	pathRe := regexp.MustCompile(`^openapi/captcha/[A-Za-z0-9_-]+(?:/(?:sdk\.js|result|proxy/[A-Za-z0-9._-]+(?:/.*)?))?/?$`)
	return func(w http.ResponseWriter, r *http.Request) {
		qq := strings.TrimSpace(r.PathValue("qq"))
		rest := strings.TrimLeft(chi.URLParam(r, "*"), "/")
		if !pathRe.MatchString(rest) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		host, port := captchaNodeHostPortByQQ(r.Context(), db, qq)
		if strings.TrimSpace(host) == "" || port <= 0 {
			http.Error(w, "节点未配置", http.StatusBadGateway)
			return
		}
		target := fmt.Sprintf("http://%s:%d/%s", host, port, rest)
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		reqBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			http.Error(w, "请求体过大", http.StatusRequestEntityTooLarge)
			return
		}
		upReq, err := http.NewRequest(r.Method, target, bytes.NewReader(reqBody))
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		for _, name := range []string{"Content-Type", "Cookie", "User-Agent", "Accept", "Accept-Language"} {
			if value := strings.TrimSpace(r.Header.Get(name)); value != "" {
				upReq.Header.Set(name, value)
			}
		}
		// 托管页可能校验来源，统一伪装成框架自身地址。
		origin := fmt.Sprintf("http://%s:%d", host, port)
		upReq.Header.Set("Referer", origin+"/")
		upReq.Header.Set("Origin", origin)
		proxyClient := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		resp, err := proxyClient.Do(upReq)
		if err != nil {
			slog.Default().Error("captcha-host upstream error", "qq", qq, "path", captchaLogPath(rest), "err", err)
			http.Error(w, "托管验证页请求失败", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			http.Error(w, "托管验证页读取失败", http.StatusBadGateway)
			return
		}
		prefix := "/api/qq/captcha-host/" + qq
		contentType := resp.Header.Get("Content-Type")
		lowerCT := strings.ToLower(contentType)
		// 透传响应头，重写跳转/回包内的框架地址与 Cookie Path。
		for key, values := range resp.Header {
			switch strings.ToLower(key) {
			case "transfer-encoding", "connection", "content-length", "content-security-policy", "x-frame-options":
				continue
			case "set-cookie":
				for _, raw := range resp.Header.Values("Set-Cookie") {
					if c, perr := http.ParseSetCookie(raw); perr == nil {
						c.Path = prefix
						c.Domain = ""
						// 我们的后台通过 https 访问，给托管页 Cookie 补 Secure 才能在 iframe 内稳定回传。
						c.Secure = true
						w.Header().Add("Set-Cookie", c.String())
					}
				}
			case "location":
				for _, v := range values {
					w.Header().Add(key, rewriteCaptchaHostURL(v, host, port, prefix))
				}
			default:
				for _, v := range values {
					w.Header().Add(key, v)
				}
			}
		}
		if strings.Contains(lowerCT, "text/html") || strings.Contains(lowerCT, "javascript") ||
			strings.Contains(lowerCT, "json") || strings.Contains(lowerCT, "text/css") || strings.Contains(lowerCT, "text/plain") {
			data = rewriteCaptchaHostBody(data, host, port, prefix)
		}
		// 正常资源（sdk/点选图/result）每次验证会有几十条，成功时不刷屏；仅在框架返回非 2xx 时记录。
		if resp.StatusCode >= 400 {
			slog.Default().Warn("captcha-host non-2xx", "qq", qq, "method", r.Method, "path", captchaLogPath(rest), "status", resp.StatusCode)
		}
		status := resp.StatusCode
		if status < 100 || status > 599 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write(data)
	}
}

// captchaNodeHostPortByQQ 返回 QQ 绑定节点的 host/port，绑定节点缺失时回退到默认节点。
// 验证码托管页公开访问（框架提交结果不带 cookie），故不按用户归属校验，目标节点始终来自数据库。
func captchaNodeHostPortByQQ(ctx context.Context, db database.Store, qq string) (string, int) {
	var host, portText string
	err := db.QueryRowContext(ctx, `
		SELECT n.host, n.port FROM qq_bindings b
		JOIN mokant_nodes n ON n.id = b.node_id
		WHERE b.qq_number = ? ORDER BY b.id LIMIT 1`, qq).Scan(&host, &portText)
	if err != nil || strings.TrimSpace(host) == "" {
		_ = db.QueryRowContext(ctx, `SELECT host, port FROM mokant_nodes WHERE is_default = 1 ORDER BY id LIMIT 1`).Scan(&host, &portText)
	}
	port := 0
	_, _ = fmt.Sscanf(strings.TrimSpace(portText), "%d", &port)
	return strings.TrimSpace(host), port
}

// rewriteCaptchaHostURL 把 Location/跳转中的框架绝对地址或绝对路径改写为同源反代前缀。
func rewriteCaptchaHostURL(value, host string, port int, prefix string) string {
	out := value
	out = strings.ReplaceAll(out, fmt.Sprintf("http://%s:%d", host, port), prefix)
	if strings.HasPrefix(out, "/openapi/") {
		out = prefix + out
	}
	return out
}

// rewriteCaptchaHostBody 把托管页 HTML/JS 中硬编码的框架 HTTP 地址与绝对路径改写为同源反代前缀。
func rewriteCaptchaHostBody(body []byte, host string, port int, prefix string) []byte {
	out := body
	out = bytes.ReplaceAll(out, []byte(fmt.Sprintf("http://%s:%d", host, port)), []byte(prefix))
	out = bytes.ReplaceAll(out, []byte(`"/openapi/`), []byte(`"`+prefix+`/openapi/`))
	out = bytes.ReplaceAll(out, []byte(`'/openapi/`), []byte(`'`+prefix+`/openapi/`))
	out = bytes.ReplaceAll(out, []byte(`=/openapi/`), []byte(`=`+prefix+`/openapi/`))
	return out
}

// captchaDirectRequest 由后端直接请求腾讯验证码资源（定制版框架不再提供 captcha_proxy）。
// 仅允许 POST 接口里显式传入的 t.captcha.qq.com 地址。
func captchaDirectRequest(target, method string, headers map[string]string, body []byte) (int, http.Header, []byte, error) {
	if !captchaProxyURLAllowed(target) {
		return 0, nil, nil, errors.New("captcha url not allowed")
	}
	return captchaDirectRequestTo(target, method, headers, body, "t.captcha.qq.com")
}

// captchaDirectRequestTo 转发到指定腾讯验证码主机（t.captcha.qq.com 或 captcha.gtimg.com），
// 主机由后端固定，不接受客户端控制，避免 SSRF。
func captchaDirectRequestTo(target, method string, headers map[string]string, body []byte, allowedHost string) (int, http.Header, []byte, error) {
	parsed, perr := url.Parse(strings.TrimSpace(target))
	if perr != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), allowedHost) {
		return 0, nil, nil, errors.New("captcha url not allowed")
	}
	if method == "" {
		method = http.MethodGet
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, target, reader)
	if err != nil {
		return 0, nil, nil, err
	}
	for key, value := range headers {
		if strings.EqualFold(key, "Host") || strings.EqualFold(key, "Content-Length") {
			continue
		}
		req.Header.Set(key, value)
	}
	proxyClient := &http.Client{Timeout: 15 * time.Second}
	resp, err := proxyClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header, data, nil
}

func writeCaptchaDirectResponse(w http.ResponseWriter, status int, hdr http.Header, body []byte, qq string) {
	contentType := ""
	for key, values := range hdr {
		if strings.EqualFold(key, "content-type") || strings.EqualFold(key, "cache-control") {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		if strings.EqualFold(key, "content-type") && len(values) > 0 {
			contentType = values[0]
		}
	}
	// 对所有文本类响应（HTML/JS/JSONP/CSS/JSON）统一把腾讯域名改写为同源代理，
	// 这样滑块、点选 frame、prehandle 数据与脚本都不会再要求手机直连腾讯域名。
	lowerCT := strings.ToLower(contentType)
	if strings.Contains(lowerCT, "text/html") || strings.Contains(lowerCT, "javascript") ||
		strings.Contains(lowerCT, "json") || strings.Contains(lowerCT, "text/css") ||
		strings.Contains(lowerCT, "text/plain") {
		body = rewriteCaptchaBody(body, qq)
	}
	if status < 100 || status > 599 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// rewriteCaptchaBody 把腾讯验证码资源里硬编码的腾讯域名改写为后端同源代理路径：
// captcha.gtimg.com（静态资源）→ /api/qq/captcha-static/{qq}；
// t.captcha.qq.com（数据接口/页面）→ /api/qq/captcha-proxy/{qq}。
// 只替换未转义的 https:// 形式，JS 正则里的 https:\/\/ 域名校验保持不变。
func rewriteCaptchaBody(body []byte, qq string) []byte {
	qq = strings.TrimSpace(qq)
	if qq == "" {
		return body
	}
	apiProxy := []byte("/api/qq/captcha-proxy/" + qq)
	staticProxy := []byte("/api/qq/captcha-static/" + qq)
	out := body
	out = bytes.ReplaceAll(out, []byte("https://captcha.gtimg.com"), staticProxy)
	out = bytes.ReplaceAll(out, []byte("https://t.captcha.qq.com"), apiProxy)
	// 点选/滑块 frame 用 window.name 第一段做 apiDomain 白名单校验，放行同源代理前缀。
	const marker = "var matches=[/localhost/,"
	const replacement = `var matches=[/^\/api\/qq\/captcha-proxy\//,/localhost/,`
	out = bytes.Replace(out, []byte(marker), []byte(replacement), 1)
	return out
}

// captchaLogPath 把验证码代理路径裁剪成可记录的短标识（去掉超长 sess/image 参数）。
func captchaLogPath(p string) string {
	p = strings.TrimSpace(p)
	if len(p) > 120 {
		// 保留接口名与前几个查询参数键
		if i := strings.IndexByte(p, '?'); i > 0 {
			base := p[:i]
			q := p[i+1:]
			keys := []string{}
			for _, kv := range strings.Split(q, "&") {
				if j := strings.IndexByte(kv, '='); j > 0 {
					keys = append(keys, kv[:j])
				} else {
					keys = append(keys, kv)
				}
			}
			return base + "?[" + strings.Join(keys, ",") + "]"
		}
		return p[:120]
	}
	return p
}

// captchaIsMobile 依据请求头判断是否为移动端浏览器。
func captchaIsMobile(r *http.Request) bool {
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	if ua == "" {
		return false
	}
	return strings.Contains(ua, "mobile") || strings.Contains(ua, "iphone") ||
		strings.Contains(ua, "android") || strings.Contains(ua, "harmony") || strings.Contains(ua, "huawei")
}

// captchaLogUA 返回精简的 UA 标签用于日志。
func captchaLogUA(r *http.Request) string {
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	switch {
	case strings.Contains(ua, "iphone") || strings.Contains(ua, "ipad"):
		return "iOS"
	case strings.Contains(ua, "harmony"):
		return "Harmony"
	case strings.Contains(ua, "android"):
		return "Android"
	case strings.Contains(ua, "chrome"):
		return "Chrome"
	case strings.Contains(ua, "firefox"):
		return "Firefox"
	case ua == "":
		return "none"
	default:
		return "other"
	}
}

func captchaProxyURLAllowed(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && parsed.Scheme == "https" && strings.EqualFold(parsed.Hostname(), "t.captcha.qq.com")
}

func verifyQQAccess(r *http.Request, db database.Store) (int64, error) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		return 0, errors.New("unauthorized")
	}
	qq := strings.TrimSpace(r.PathValue("qq"))
	selfID, err := strconv.ParseInt(qq, 10, 64)
	if err != nil || !validQQ(qq) {
		return 0, errors.New("invalid_qq")
	}
	var bound string
	if err := db.QueryRowContext(r.Context(), "SELECT qq_number FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&bound); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, errors.New("not_bound")
		}
		return 0, errors.New("database")
	}
	return selfID, nil
}

func writeQQAccessError(w http.ResponseWriter, err error) {
	switch err.Error() {
	case "unauthorized":
		response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
	case "invalid_qq":
		response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
	case "not_bound":
		response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
	default:
		response.JSON(w, http.StatusInternalServerError, 9002, "账号绑定校验失败", nil)
	}
}

func qqAccountOfflineHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || !validQQ(qq) {
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		var bound string
		if err := db.QueryRowContext(r.Context(), "SELECT qq_number FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&bound); err != nil {
			response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		var protocolID int64
		_ = db.QueryRowContext(r.Context(), "SELECT COALESCE(protocol_id, 0) FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).Scan(&protocolID)
		defer cancel()
		// Persist intent before asking the framework to disconnect, since the
		// offline notification can arrive before OfflineAccount returns.
		if _, err := db.ExecContext(ctx, `UPDATE qq_bindings SET manual_offline=1,auto_reconnect_blocked=1
			WHERE qq_number=? AND user_id=?`, qq, user.ID); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "离线意图保存失败", nil)
			return
		}
		data, err := client.OfflineAccount(ctx, selfID, protocolID)
		if err != nil {
			response.JSON(w, http.StatusBadGateway, 5032, "停止登录会话失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "登录会话已停止", data)
	}
}

// qqAccountDeleteHandler 删除当前用户名下的 QQ：先从框架下线并删除该账号，再删除本地绑定记录，
// 关联表（宠物资料/好友/自动控制与自动 PK 的配置、状态、日志等）通过外键 ON DELETE CASCADE 自动清理。
func qqAccountDeleteHandler(db database.Store, client *mokant.Client, scheduler *autocontrol.Scheduler, pkScheduler *autopk.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || !validQQ(qq) {
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		var bindingID int64
		var dbProtocolID int64
		if err := db.QueryRowContext(r.Context(),
			"SELECT id, COALESCE(protocol_id, 0) FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, user.ID).
			Scan(&bindingID, &dbProtocolID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
				return
			}
			response.JSON(w, http.StatusInternalServerError, 9002, "读取账号绑定失败", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		// 查框架当前实例：若该 QQ 仍在框架中，先下线、再删除，确保框架侧彻底移除。
		frameworkProtocolID := effectiveProtocolID(dbProtocolID)
		if botData, listErr := client.ListBots(ctx); listErr == nil {
			if bots, ok := parseMokantBots(botData); ok {
				for _, b := range bots {
					if b.SelfID == selfID {
						frameworkProtocolID = effectiveProtocolID(b.ProtocolID)
						// 账号在线时先强制下线（不在线时忽略错误）。
						_, _ = client.OfflineAccount(ctx, selfID, frameworkProtocolID)
						break
					}
				}
			}
		}
		// 从框架删除该账号（含离线残留实例）；删除失败不阻断本地清理，仅在结果中提示。
		if delData, delErr := client.DeleteAccount(ctx, selfID, frameworkProtocolID); delErr == nil {
			if code := decodeMokantCode(delData); code != 0 {
				// 框架返回非 0（多为账号已不存在），不影响本地删除。
				_ = code
			}
		}
		// 停止该账号的自动控制与自动 PK 工作协程。
		if scheduler != nil {
			scheduler.StopBinding(bindingID)
		}
		if pkScheduler != nil {
			pkScheduler.StopBinding(bindingID)
		}
		if _, err := db.ExecContext(r.Context(), "DELETE FROM qq_bindings WHERE id = ? AND user_id = ?", bindingID, user.ID); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "删除本地账号记录失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "账号及其关联数据已删除", nil)
	}
}

func mokantCacheValid(data json.RawMessage) bool {
	var result struct {
		Valid    bool `json:"valid"`
		HasCache bool `json:"hasCache"`
		HasSnake bool `json:"has_cache"`
	}
	return json.Unmarshal(data, &result) == nil && (result.Valid || result.HasCache || result.HasSnake)
}

type mokantLoginResult struct {
	Code           int    `json:"code"`
	Message        string `json:"message"`
	Next           string `json:"next,omitempty"`
	SliderURL      string `json:"slider_url,omitempty"`
	IdentityURL    string `json:"identity_url,omitempty"`
	SecurityURL    string `json:"security_url,omitempty"`
	URL            string `json:"url,omitempty"`
	SecurityVerify any    `json:"security_verify,omitempty"`
}

// Done 判定登录是否成功。定制版以 next=="done" 为准；
// 兼容少数只返回 code=0 的响应。
func (r mokantLoginResult) Done() bool {
	return r.Next == "done" || (r.Next == "" && r.Code == 0)
}

func decodeMokantLoginResult(data json.RawMessage) mokantLoginResult {
	var explicit struct {
		Code *int   `json:"code"`
		Next string `json:"next"`
		Data struct {
			Code *int   `json:"code"`
			Next string `json:"next"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &explicit) != nil || explicit.Code == nil && explicit.Next == "" && explicit.Data.Code == nil && explicit.Data.Next == "" {
		return mokantLoginResult{Code: 5033, Next: "failed", Message: "尚未收到有效登录结果，请等待状态确认"}
	}
	var result mokantLoginResult
	var raw struct {
		Data struct {
			SliderURL        string `json:"sliderUrl"`
			SliderURLSnake   string `json:"slider_url"`
			IdentityURL      string `json:"identityUrl"`
			IdentityURLSnake string `json:"identity_url"`
			SecurityURL      string `json:"securityUrl"`
			SecurityURLSnake string `json:"security_url"`
			URL              string `json:"url"`
			Next             string `json:"next"`
			Code             int    `json:"code"`
			Message          string `json:"message"`
		} `json:"data"`
	}
	_ = json.Unmarshal(data, &result)
	_ = json.Unmarshal(data, &raw)
	if result.SliderURL == "" {
		result.SliderURL = raw.Data.SliderURL
		if result.SliderURL == "" {
			result.SliderURL = raw.Data.SliderURLSnake
		}
	}
	if result.IdentityURL == "" {
		result.IdentityURL = raw.Data.IdentityURL
		if result.IdentityURL == "" {
			result.IdentityURL = raw.Data.IdentityURLSnake
		}
	}
	if raw.Data.SecurityURL != "" {
		result.SecurityURL = raw.Data.SecurityURL
	} else if raw.Data.SecurityURLSnake != "" {
		result.SecurityURL = raw.Data.SecurityURLSnake
	}
	if result.URL == "" {
		result.URL = raw.Data.URL
	}
	// 定制版统一把登录结果放在 data 层，这里做嵌套兜底
	if result.Next == "" {
		result.Next = raw.Data.Next
	}
	if result.Code == 0 && raw.Data.Code != 0 {
		result.Code = raw.Data.Code
	}
	if result.Message == "" {
		result.Message = raw.Data.Message
	}
	if result.Message == "" {
		result.Message = "登录未完成"
	}
	return normalizeLoginResultCode(result)
}

// normalizeLoginResultCode 按 next 把 code 标准化为前端可路由的取值。
// NT 结果已带与 next 对应的 code（slider=140022008/security=140022010/identity=140022007）；
// WT 结果固定 code=0、真实步骤只在 next，若不补齐，前端会把 next=security/slider/identity 的
// WT 中间态误判成 code=0「登录成功」。仅当 code 与 next 不匹配时才补齐，不覆盖 NT 已有的码。
func normalizeLoginResultCode(result mokantLoginResult) mokantLoginResult {
	switch result.Next {
	case "done":
		result.Code = 0
	case "slider":
		if result.Code != 140022008 {
			result.Code = 140022008
		}
	case "security":
		if result.Code != 140022010 {
			result.Code = 140022010
		}
	case "identity":
		if result.Code != 140022007 {
			result.Code = 140022007
		}
	case "failed":
		// 框架未给明确错误码时补一个失败码（账号/密码错误），避免 code=0 被误判成功。
		if result.Code == 0 {
			result.Code = 140022013
		}
	}
	return result
}

func firstString(value map[string]any, key string) string {
	if current, ok := value[key]; ok {
		if text, ok := current.(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	for _, current := range value {
		if nested, ok := current.(map[string]any); ok {
			if text := firstString(nested, key); text != "" {
				return text
			}
		}
	}
	return ""
}

func decodeMokantCode(data json.RawMessage) int {
	var result struct {
		Code int `json:"code"`
	}
	if json.Unmarshal(data, &result) != nil {
		return 1
	}
	return result.Code
}

func mustParseQQ(value string) int64 {
	result, _ := strconv.ParseInt(value, 10, 64)
	return result
}

func parseMokantProtocols(data json.RawMessage) []qqAccountOption {
	var raw any
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	if object, ok := raw.(map[string]any); ok {
		if value, exists := object["data"]; exists {
			raw = value
		} else if value, exists := object["items"]; exists {
			raw = value
		}
	}
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	options := make([]qqAccountOption, 0, len(list))
	var phone *qqAccountOption
	for _, item := range list {
		value, ok := item.(map[string]any)
		if !ok {
			continue
		}
		pid, hasID := value["id"].(float64)
		// 仅显示框架实际返回的安卓手机（0）和受支持的平板协议。
		if !hasID || (pid != mokant.ProtocolAndroidPhone && pid != 1 && pid != 4 && pid != 6) {
			continue
		}
		name, _ := value["name"].(string)
		if name == "" {
			name = fmt.Sprintf("协议 %d", int(pid))
		}
		option := qqAccountOption{ID: int64(pid), Name: name}
		if option.ID == mokant.ProtocolAndroidPhone {
			if phone == nil {
				phone = &option
			}
			continue
		}
		options = append(options, option)
	}
	if phone != nil {
		options = append(options, *phone)
	}
	return options
}

func optionContains(options []qqAccountOption, id int64) bool {
	for _, option := range options {
		if option.ID == id {
			return true
		}
	}
	return false
}

func validQQ(value string) bool {
	if len(value) < 5 || len(value) > 10 {
		return false
	}
	_, err := strconv.ParseInt(value, 10, 64)
	return err == nil
}

type mokantBot struct {
	DeviceProfileID  int64  `json:"device_profile_id"`
	ExtraInfo        string `json:"extra_info"`
	FriendCount      int64  `json:"friend_count"`
	GroupCount       int64  `json:"group_count"`
	LastActive       int64  `json:"last_active"`
	Level            int64  `json:"level"`
	LoginTime        int64  `json:"login_time"`
	Nickname         string `json:"nickname"`
	OnlineTime       int64  `json:"online_time"`
	ProtocolID       int64  `json:"protocol_id"`
	protocolIDKnown  bool
	ProtocolName     string  `json:"protocol_name"`
	Received         int64   `json:"received"`
	SelfID           int64   `json:"self_id"`
	Sent             int64   `json:"sent"`
	Status           int     `json:"status"`
	BoundUserID      *int64  `json:"bound_user_id"`
	BoundUsername    *string `json:"bound_username"`
	ServiceExpiresAt string  `json:"service_expires_at"`
	NodeID           int64   `json:"node_id"`
	NodeName         string  `json:"node_name"`
	FrameworkPresent bool    `json:"framework_present"`
	FrameworkChecked bool    `json:"framework_checked"`
	DatabasePresent  bool    `json:"database_present"`
	NT               int64   `json:"nt"`
}

func mokantBotsHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		bots := []mokantBot{}
		frameworkChecked := false
		if data, err := client.ListBots(ctx); err == nil {
			if parsed, ok := parseMokantBots(data); ok {
				bots = parsed
				frameworkChecked = true
			}
		}

		byQQ := make(map[string]int, len(bots))
		for index := range bots {
			bots[index].FrameworkPresent = true
			bots[index].FrameworkChecked = frameworkChecked
			byQQ[strconv.FormatInt(bots[index].SelfID, 10)] = index
		}

		rows, err := db.QueryContext(r.Context(), "SELECT b.qq_number, b.user_id, u.username, COALESCE(b.service_expires_at, ''), COALESCE(b.node_id, 0), COALESCE(n.name, ''), COALESCE(b.nt, 1) FROM qq_bindings b LEFT JOIN users u ON u.id = b.user_id LEFT JOIN mokant_nodes n ON n.id = b.node_id ORDER BY b.id")
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "读取本地账号列表失败", nil)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var qq, serviceExpiresAt, nodeName string
			var userID sql.NullInt64
			var username sql.NullString
			var nodeID, nt int64
			if err := rows.Scan(&qq, &userID, &username, &serviceExpiresAt, &nodeID, &nodeName, &nt); err != nil {
				response.JSON(w, http.StatusInternalServerError, 9002, "读取本地账号列表失败", nil)
				return
			}
			index, exists := byQQ[qq]
			if !exists {
				selfID, parseErr := strconv.ParseInt(qq, 10, 64)
				if parseErr != nil {
					continue
				}
				bots = append(bots, mokantBot{SelfID: selfID, FrameworkChecked: frameworkChecked})
				index = len(bots) - 1
				byQQ[qq] = index
			}
			bots[index].DatabasePresent = true
			bots[index].ServiceExpiresAt = serviceExpiresAt
			bots[index].NT = nt
			if bots[index].NodeID == 0 {
				bots[index].NodeID = nodeID
			}
			if bots[index].NodeName == "" {
				bots[index].NodeName = nodeName
			}
			if userID.Valid {
				bots[index].BoundUserID = &userID.Int64
			}
			if username.Valid {
				bots[index].BoundUsername = &username.String
			}
		}
		if err := rows.Err(); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "读取本地账号列表失败", nil)
			return
		}
		// 定制版框架已无登录节点概念，所属节点显示服务端连接节点（mokant_nodes.name），不再读 login_node_name。
		response.JSON(w, http.StatusOK, 0, "ok", bots)
	}
}

func parseMokantBots(data []byte) ([]mokantBot, bool) {
	var raw any
	if len(data) == 0 || json.Unmarshal(data, &raw) != nil {
		return nil, false
	}
	if object, ok := raw.(map[string]any); ok {
		if value, exists := object["data"]; exists {
			raw = value
		} else if value, exists := object["bots"]; exists {
			raw = value
		}
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	bots := make([]mokantBot, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		bot := mokantBot{}
		if v, ok := m["self_id"].(float64); ok {
			bot.SelfID = int64(v)
		}
		if v, ok := m["status"].(float64); ok {
			bot.Status = int(v)
		}
		if v, ok := m["nickname"].(string); ok {
			bot.Nickname = v
		}
		if v, ok := m["friend_count"].(float64); ok {
			bot.FriendCount = int64(v)
		}
		if v, ok := m["group_count"].(float64); ok {
			bot.GroupCount = int64(v)
		}
		if v, ok := m["level"].(float64); ok {
			bot.Level = int64(v)
		}
		if v, ok := m["login_time"].(float64); ok {
			bot.LoginTime = int64(v)
		}
		if v, ok := m["online_time"].(float64); ok {
			bot.OnlineTime = int64(v)
		}
		if v, ok := m["received"].(float64); ok {
			bot.Received = int64(v)
		}
		if v, ok := m["sent"].(float64); ok {
			bot.Sent = int64(v)
		}
		if v, ok := m["extra_info"].(string); ok {
			bot.ExtraInfo = v
		}
		if dev, ok := m["device"].(map[string]any); ok {
			if v, ok := dev["id"].(float64); ok {
				bot.DeviceProfileID = int64(v)
			}
		}
		if proto, ok := m["protocol"].(map[string]any); ok {
			if v, ok := proto["id"].(float64); ok {
				bot.ProtocolID = int64(v)
				bot.protocolIDKnown = true
			}
			protoType, _ := proto["type"].(string)
			protoVer, _ := proto["version"].(string)
			if protoType != "" && protoVer != "" {
				typeCN := map[string]string{"Pad": "平板", "Phone": "手机", "Linux": "Linux", "Windows": "Windows", "Watch": "手表"}
				if cn, ok := typeCN[protoType]; ok {
					protoType = cn
				}
				bot.ProtocolName = protoType + " " + protoVer
			}
		}
		if bot.ProtocolName == "" && bot.protocolIDKnown {
			bot.ProtocolName = protocolName(bot.ProtocolID)
		}
		bots = append(bots, bot)
	}
	return bots, true
}

func protocolName(id int64) string {
	switch id {
	case 0:
		return "安卓手机"
	case 1, 4, 6:
		return fmt.Sprintf("平板（协议 %d）", id)
	default:
		return fmt.Sprintf("协议 %d", id)
	}
}

func qqBindingUsersHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		type bindingUser struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		}
		rows, err := db.QueryContext(r.Context(), "SELECT id, username FROM users WHERE status = 'active' ORDER BY username, id")
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "可绑定用户读取失败", nil)
			return
		}
		defer rows.Close()
		users := []bindingUser{}
		for rows.Next() {
			var user bindingUser
			if err := rows.Scan(&user.ID, &user.Username); err != nil {
				response.JSON(w, http.StatusInternalServerError, 9002, "可绑定用户读取失败", nil)
				return
			}
			users = append(users, user)
		}
		if err := rows.Err(); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "可绑定用户读取失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", users)
	}
}

func qqBindingUpdateHandler(db database.Store, scheduler *autocontrol.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		qq := strings.TrimSpace(r.PathValue("qq"))
		if _, err := strconv.ParseInt(qq, 10, 64); err != nil || qq == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		var input struct {
			UserID int64 `json:"user_id"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || input.UserID < 1 {
			response.JSON(w, http.StatusBadRequest, 4003, "请选择有效用户", nil)
			return
		}
		var username, status string
		if err := db.QueryRowContext(r.Context(), "SELECT username, status FROM users WHERE id = ?", input.UserID).Scan(&username, &status); err != nil || status != "active" {
			response.JSON(w, http.StatusBadRequest, 4003, "目标用户不存在或已禁用", nil)
			return
		}
		now := timeutil.Now()
		_, err := db.ExecContext(r.Context(), "INSERT INTO qq_bindings (qq_number, user_id, service_months, service_expires_at, created_at, updated_at) VALUES (?, ?, 0, '', ?, ?) ON CONFLICT(qq_number) DO UPDATE SET user_id = excluded.user_id, updated_at = excluded.updated_at", qq, input.UserID, now, now)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "绑定账号失败", nil)
			return
		}
		if scheduler != nil {
			var bindingID int64
			if db.QueryRowContext(r.Context(), "SELECT id FROM qq_bindings WHERE qq_number = ?", qq).Scan(&bindingID) == nil {
				config, configErr := autocontrol.LoadConfig(r.Context(), db, bindingID)
				if configErr == nil && (config.Enabled || config.AutoPokeEnabled || config.AutoFeedFriendEnabled) {
					scheduler.StartBinding(context.Background(), bindingID, qq)
				}
			}
		}
		response.JSON(w, http.StatusOK, 0, "账号绑定已更新", map[string]any{"qq_number": qq, "user_id": input.UserID, "username": username})
	}
}

func qqBindingDeleteHandler(db database.Store, client *mokant.Client, scheduler *autocontrol.Scheduler, pkScheduler *autopk.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		qq := strings.TrimSpace(r.PathValue("qq"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || qq == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		// 框架侧：若该 QQ 仍在框架中，先下线、再删除，彻底移除（管理员强制删除，不再拒绝在线账号）。
		frameworkProtocolID := int64(0)
		inFramework := false
		if botData, listErr := client.ListBots(ctx); listErr == nil {
			if bots, ok := parseMokantBots(botData); ok {
				for _, b := range bots {
					if b.SelfID == selfID {
						inFramework = true
						frameworkProtocolID = effectiveProtocolID(b.ProtocolID)
						_, _ = client.OfflineAccount(ctx, selfID, frameworkProtocolID)
						break
					}
				}
			}
		}
		if inFramework {
			_, _ = client.DeleteAccount(ctx, selfID, frameworkProtocolID)
		}
		// 本地侧：查绑定（仅框架账号可能无本地记录）。
		var bindingID int64
		hasLocal := true
		if err := db.QueryRowContext(r.Context(), "SELECT id FROM qq_bindings WHERE qq_number = ?", qq).Scan(&bindingID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				hasLocal = false
			} else {
				response.JSON(w, http.StatusInternalServerError, 9002, "解除绑定失败", nil)
				return
			}
		}
		if hasLocal {
			if scheduler != nil {
				scheduler.StopBinding(bindingID)
			}
			if pkScheduler != nil {
				pkScheduler.StopBinding(bindingID)
			}
			if _, err := db.ExecContext(r.Context(), "DELETE FROM qq_bindings WHERE id = ?", bindingID); err != nil {
				response.JSON(w, http.StatusInternalServerError, 9002, "删除本地账号记录失败", nil)
				return
			}
		}
		if !hasLocal && !inFramework {
			response.JSON(w, http.StatusNotFound, 4004, "账号不存在于框架或本地", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "账号及其关联数据已删除", nil)
	}
}

func mokantConfigGet(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var host, port, token string
		_ = db.QueryRowContext(r.Context(), "SELECT COALESCE((SELECT setting_value FROM system_settings WHERE setting_key = 'mokant_host'), '127.0.0.1'), COALESCE((SELECT setting_value FROM system_settings WHERE setting_key = 'mokant_port'), '3001'), COALESCE((SELECT setting_value FROM system_settings WHERE setting_key = 'mokant_token'), '')").Scan(&host, &port, &token)
		p, _ := strconv.Atoi(port)
		response.JSON(w, http.StatusOK, 0, "ok", map[string]any{"mokant_host": host, "mokant_port": p, "mokant_token": token, "mokant_token_set": token != ""})
	}
}

func mokantConfigUpdateManager(db database.Store, manager *mokant.Manager) http.HandlerFunc {
	client, err := manager.DefaultClient(context.Background())
	if err != nil {
		return func(w http.ResponseWriter, r *http.Request) {
			response.JSON(w, http.StatusServiceUnavailable, 5031, "默认萌卡节点不存在", nil)
		}
	}
	return mokantConfigUpdate(db, client)
}

func mokantManagerStatusHandler(manager *mokant.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		client, err := manager.DefaultClient(r.Context())
		if err != nil {
			response.JSON(w, http.StatusServiceUnavailable, 5031, "默认萌卡节点不存在", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", client.Status())
	}
}

func mokantManagerConnectionHandler(manager *mokant.Manager, connect bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		client, err := manager.DefaultClient(r.Context())
		if err != nil {
			response.JSON(w, http.StatusServiceUnavailable, 5031, "默认萌卡节点不存在", nil)
			return
		}
		if connect {
			_ = client.Connect(context.Background())
		} else {
			client.Disconnect()
		}
		response.JSON(w, http.StatusOK, 0, "ok", client.Status())
	}
}

func mokantConfigUpdate(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Host  string `json:"mokant_host"`
			Port  int    `json:"mokant_port"`
			Token string `json:"mokant_token"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.Host) == "" || input.Port < 1 || input.Port > 65535 {
			response.JSON(w, http.StatusBadRequest, 4004, "萌卡框架连接配置不合法", nil)
			return
		}
		var oldToken string
		_ = db.QueryRowContext(r.Context(), "SELECT COALESCE((SELECT setting_value FROM system_settings WHERE setting_key = 'mokant_token'), '')").Scan(&oldToken)
		if strings.TrimSpace(input.Token) == "" {
			input.Token = oldToken
		}
		now := timeutil.Now()
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			response.JSON(w, 500, 9002, "服务暂时不可用", nil)
			return
		}
		defer tx.Rollback()
		for key, value := range map[string]string{"mokant_host": strings.TrimSpace(input.Host), "mokant_port": strconv.Itoa(input.Port), "mokant_token": input.Token} {
			if _, err = tx.ExecContext(r.Context(), "INSERT INTO system_settings (setting_key, setting_value, updated_at) VALUES (?, ?, ?) ON CONFLICT(setting_key) DO UPDATE SET setting_value = excluded.setting_value, updated_at = excluded.updated_at", key, value, now); err != nil {
				response.JSON(w, 500, 9002, "服务暂时不可用", nil)
				return
			}
		}
		if _, err = tx.ExecContext(r.Context(), "UPDATE mokant_nodes SET host = ?, port = ?, token = ?, updated_at = ? WHERE is_default = 1", strings.TrimSpace(input.Host), input.Port, input.Token, now); err != nil {
			response.JSON(w, 500, 9002, "服务暂时不可用", nil)
			return
		}
		if err = tx.Commit(); err != nil {
			response.JSON(w, 500, 9002, "服务暂时不可用", nil)
			return
		}
		client.Configure(strings.TrimSpace(input.Host), input.Port, input.Token)
		response.JSON(w, http.StatusOK, 0, "萌卡框架连接配置已更新，正在连接", map[string]any{"mokant_host": input.Host, "mokant_port": input.Port, "mokant_token_set": input.Token != ""})
	}
}

func mokantConnectHandler(client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		client.Connect(context.Background())
		response.JSON(w, http.StatusOK, 0, "萌卡框架正在连接", client.Status())
	}
}

func mokantDisconnectHandler(client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		client.Disconnect()
		response.JSON(w, http.StatusOK, 0, "萌卡框架已断开", client.Status())
	}
}

func mokantNodesHandler(db database.Store, manager *mokant.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodes, err := manager.Nodes(r.Context())
		if err != nil {
			response.JSON(w, 500, 9002, "节点列表加载失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", nodes)
	}
}

func decodeNodeInput(r *http.Request) (string, string, int, string, bool, error) {
	var input struct {
		Name      string `json:"name"`
		Host      string `json:"host"`
		Port      int    `json:"port"`
		Token     string `json:"token"`
		IsDefault bool   `json:"is_default"`
	}
	err := json.NewDecoder(r.Body).Decode(&input)
	input.Name, input.Host = strings.TrimSpace(input.Name), strings.TrimSpace(input.Host)
	if err == nil && (input.Name == "" || input.Host == "" || input.Port < 1 || input.Port > 65535) {
		err = errors.New("invalid node")
	}
	return input.Name, input.Host, input.Port, input.Token, input.IsDefault, err
}

func mokantNodeCreateHandler(db database.Store, manager *mokant.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, host, port, token, def, err := decodeNodeInput(r)
		if err != nil {
			response.JSON(w, 400, 4004, "节点配置不合法", nil)
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			response.JSON(w, 500, 9002, "节点创建失败", nil)
			return
		}
		defer tx.Rollback()
		if def {
			_, err = tx.ExecContext(r.Context(), "UPDATE mokant_nodes SET is_default = 0")
		}
		var result sql.Result
		if err == nil {
			result, err = tx.ExecContext(r.Context(), "INSERT INTO mokant_nodes(name,host,port,token,is_default,created_at,updated_at) VALUES(?,?,?,?,?,?,?)", name, host, port, token, def, timeutil.Now(), timeutil.Now())
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			response.JSON(w, 409, 4006, "节点名称已存在", nil)
			return
		}
		id, _ := result.LastInsertId()
		_ = manager.Reload(r.Context())
		response.JSON(w, 201, 0, "节点已创建", map[string]any{"id": id})
	}
}

func mokantNodeUpdateHandler(db database.Store, manager *mokant.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		name, host, port, token, def, inputErr := decodeNodeInput(r)
		if err != nil || inputErr != nil {
			response.JSON(w, 400, 4004, "节点配置不合法", nil)
			return
		}
		var oldToken string
		if db.QueryRowContext(r.Context(), "SELECT token FROM mokant_nodes WHERE id = ?", id).Scan(&oldToken) != nil {
			response.JSON(w, 404, 4004, "节点不存在", nil)
			return
		}
		if token == "" {
			token = oldToken
		}
		tx, _ := db.BeginTx(r.Context(), nil)
		defer tx.Rollback()
		if def {
			_, err = tx.ExecContext(r.Context(), "UPDATE mokant_nodes SET is_default = 0")
		}
		if err == nil {
			_, err = tx.ExecContext(r.Context(), "UPDATE mokant_nodes SET name=?,host=?,port=?,token=?,is_default=?,updated_at=? WHERE id=?", name, host, port, token, def, timeutil.Now(), id)
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			response.JSON(w, 409, 4006, "节点更新失败", nil)
			return
		}
		_ = manager.Reload(r.Context())
		response.JSON(w, 200, 0, "节点已更新", nil)
	}
}

func mokantNodeDeleteHandler(db database.Store, manager *mokant.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			response.JSON(w, 400, 4004, "节点不存在", nil)
			return
		}
		var count int
		var def bool
		if db.QueryRowContext(r.Context(), "SELECT is_default,(SELECT COUNT(*) FROM qq_bindings WHERE node_id=?) FROM mokant_nodes WHERE id=?", id, id).Scan(&def, &count) != nil {
			response.JSON(w, 404, 4004, "节点不存在", nil)
			return
		}
		if def || count > 0 {
			response.JSON(w, 409, 4006, "默认节点或已有账号的节点不能删除", nil)
			return
		}
		_, err = db.ExecContext(r.Context(), "DELETE FROM mokant_nodes WHERE id=?", id)
		if err != nil {
			response.JSON(w, 500, 9002, "节点删除失败", nil)
			return
		}
		_ = manager.Reload(r.Context())
		response.JSON(w, 200, 0, "节点已删除", nil)
	}
}

func mokantNodeConnectionHandler(manager *mokant.Manager, connect bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		client, e := manager.Client(id)
		if err != nil || e != nil {
			response.JSON(w, 404, 4004, "节点不存在", nil)
			return
		}
		if connect {
			client.Connect(context.Background())
		} else {
			client.Disconnect()
		}
		response.JSON(w, 200, 0, "ok", client.Status())
	}
}
func mokantNodeStatusHandler(manager *mokant.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		client, e := manager.Client(id)
		if err != nil || e != nil {
			response.JSON(w, 404, 4004, "节点不存在", nil)
			return
		}
		response.JSON(w, 200, 0, "ok", client.Status())
	}
}

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if requestID == "" || len(requestID) > 128 {
			requestID = uuid.NewString()
		}
		w.Header().Set("X-Request-ID", requestID)
		next.ServeHTTP(w, r.WithContext(r.Context()))
	})
}

func healthHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := db.PingContext(r.Context()); err != nil {
			response.JSON(w, http.StatusServiceUnavailable, 9001, "数据库不可用", map[string]string{"status": "error", "database": "error"})
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", map[string]string{"status": "ok", "database": "ok"})
	}
}

func versionHandler(cfg config.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		response.JSON(w, http.StatusOK, 0, "ok", map[string]string{"name": "qq-pet", "version": cfg.Version, "environment": cfg.Environment})
	}
}
