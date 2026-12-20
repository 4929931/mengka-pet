package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/response"
	"qq-pet/backend/internal/timeutil"
)

var friendCodePattern = regexp.MustCompile(`(?i)\b(?:error[_-]?code|code)\s*[=:]\s*["']?([0-9]+)`)

func friendRefreshRoutes(db database.Store, client mokant.API) (http.HandlerFunc, http.HandlerFunc, http.HandlerFunc, http.HandlerFunc, http.HandlerFunc, http.HandlerFunc, http.HandlerFunc) {
	return friendsHandler(db), refreshFriendsHandler(db, client), filterPetFriendsHandler(db, client), friendRefreshStateHandler(db), pokeFriendPetHandler(db, client), bindFriendPetHandler(db, client), friendPetProfileHandler(db, client)
}

func feedFriendPetHandler(db database.Store, client mokant.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		user, _ := auth.UserFromContext(r.Context())
		friendQQ := strings.TrimSpace(r.PathValue("friend_id"))
		_, err = strconv.ParseInt(friendQQ, 10, 64)
		if err != nil || !validQQ(friendQQ) {
			response.JSON(w, http.StatusBadRequest, 4003, "好友账号不合法", nil)
			return
		}
		var bindingID, hasPet int64
		if err := db.QueryRowContext(r.Context(), "SELECT id FROM qq_bindings WHERE qq_number = ? AND user_id = ?", r.PathValue("qq"), user.ID).Scan(&bindingID); err != nil {
			response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
			return
		}
		if strings.HasPrefix(friendQQ, "2854") {
			_, _ = db.ExecContext(r.Context(), `UPDATE qq_friends SET has_pet=0, pet_data=NULL, updated_at=? WHERE qq_binding_id=? AND friend_qq=?`, timeutil.Now(), bindingID, friendQQ)
			response.JSON(w, http.StatusBadRequest, 4003, "官方机器人没有宠物", nil)
			return
		}
		err = db.QueryRowContext(r.Context(), "SELECT has_pet FROM qq_friends WHERE qq_binding_id = ? AND friend_qq = ?", bindingID, friendQQ).Scan(&hasPet)
		if err != nil {
			response.JSON(w, http.StatusBadRequest, 4003, "该好友没有可喂食的宠物", nil)
			return
		}
		var input struct {
			PetID    string `json:"pet_id"`
			FoodID   string `json:"food_id"`
			FeedType int64  `json:"feed_type"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			response.JSON(w, http.StatusBadRequest, 4003, "请求参数无效", nil)
			return
		}
		petID := strings.TrimSpace(input.PetID)
		if petID == "" {
			_ = db.QueryRowContext(r.Context(), "SELECT pet_id FROM qq_friends WHERE qq_binding_id = ? AND friend_qq = ?", bindingID, friendQQ).Scan(&petID)
		}
		petID = strings.TrimSpace(petID)
		if petID == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "缺少好友宠物 Pet ID，请先查看好友宠物资料", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		data, err := client.FeedFriendPet(ctx, selfID, friendQQ, petID, strings.TrimSpace(input.FoodID), input.FeedType)
		if err != nil {
			if errors.Is(err, mokant.ErrPetAccountRestricted) {
				writePetMutationError(w, "好友喂食", "宠物数值", err)
				return
			}
			if errors.Is(err, mokant.ErrNotConnected) {
				response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
				return
			}
			response.JSON(w, http.StatusBadGateway, 5032, "好友喂食失败", map[string]any{"error": err.Error()})
			return
		}
		var result any
		if len(data) > 0 && json.Unmarshal(data, &result) != nil {
			result = string(data)
		}
		message := "喂食已提交，效果待确认"
		if mokant.PetMutationVerified(data, "friend.feed") {
			message = "喂食成功"
		}
		response.JSON(w, http.StatusOK, 0, message, result)
	}
}

func friendsHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		bindingID, err := userBinding(r.Context(), db, user.ID, r.PathValue("qq"))
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		// 2854 前缀官方机器人的清理改为异步执行：GET 接口保持纯读，
		// 避免在好友刷新大批量写入期间这个小 UPDATE 排队拖垮整个请求。
		go func() {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, _ = db.ExecContext(cleanCtx, `UPDATE qq_friends SET has_pet=0, pet_data=NULL, updated_at=? WHERE qq_binding_id=? AND friend_qq LIKE '2854%' AND has_pet<>0`, timeutil.Now(), bindingID)
		}()
		// 列表只回前端实际渲染用的字段；friend_data/pet_data 原始 JSON（单个有宠好友
		// pet_data 约 5KB，整体约 1.9MB）不再下发，避免移动端弱网下响应超 10s 被前端中止。
		rows, err := db.QueryContext(r.Context(), `SELECT friend_qq, nickname, has_pet, pet_id, updated_at FROM qq_friends WHERE qq_binding_id = ? ORDER BY id`, bindingID)
		if err != nil {
			response.JSON(w, 500, 9002, "好友列表加载失败", nil)
			return
		}
		defer rows.Close()
		items := make([]map[string]any, 0)
		for rows.Next() {
			var qq, nickname, petID, updated string
			var hasPet int
			if rows.Scan(&qq, &nickname, &hasPet, &petID, &updated) != nil {
				response.JSON(w, 500, 9002, "好友资料读取异常，未返回部分列表", nil)
				return
			}
			items = append(items, map[string]any{"friend_qq": qq, "nickname": nickname, "has_pet": hasPet == 1, "pet_id": petID, "updated_at": updated})
		}
		if rows.Err() != nil {
			response.JSON(w, 500, 9002, "好友列表读取中断，请重试", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", items)
	}
}

func pokeFriendPetHandler(db database.Store, client mokant.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		user, _ := auth.UserFromContext(r.Context())
		friendQQ := strings.TrimSpace(r.PathValue("friend_id"))
		_, err = strconv.ParseInt(friendQQ, 10, 64)
		if err != nil || !validQQ(friendQQ) {
			response.JSON(w, http.StatusBadRequest, 4003, "好友账号不合法", nil)
			return
		}
		var bindingID int64
		if err := db.QueryRowContext(r.Context(), "SELECT id FROM qq_bindings WHERE qq_number = ? AND user_id = ?", r.PathValue("qq"), user.ID).Scan(&bindingID); err != nil {
			response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
			return
		}
		if strings.HasPrefix(friendQQ, "2854") {
			_, _ = db.ExecContext(r.Context(), `UPDATE qq_friends SET has_pet=0, pet_data=NULL, updated_at=? WHERE qq_binding_id=? AND friend_qq=?`, timeutil.Now(), bindingID, friendQQ)
			response.JSON(w, http.StatusBadRequest, 4003, "官方机器人没有宠物", nil)
			return
		}
		_, allowed, err := friendlibrary.Allowed(r.Context(), db, bindingID, friendQQ, friendlibrary.Poke)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "好友库读取失败", nil)
			return
		}
		if !allowed {
			response.JSON(w, http.StatusConflict, 4003, "该好友不在本账号已发布的可踩名单，请先手动刷新好友库", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		// 当前节点统一通过 qqpet_operation / friend.poke 提交宠物互动。
		data, err := client.LikePet(ctx, selfID, map[string]any{"field_1": friendQQ})
		if err != nil {
			if errors.Is(err, mokant.ErrNotConnected) {
				response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
				return
			}
			response.JSON(w, http.StatusBadGateway, 5032, "踩一踩失败："+err.Error(), nil)
			return
		}
		if mokant.PetOperationResponse(data, "friend.poke") != nil {
			writePetMutationResult(w, data, "friend.poke", "踩一踩成功", "踩一踩已提交，效果待确认")
			return
		}
		var result any
		if len(data) > 0 && json.Unmarshal(data, &result) != nil {
			result = string(data)
		}
		if noPet, message := pokeResultHasNoPet(result); noPet {
			_, _ = db.ExecContext(r.Context(), `UPDATE qq_friends SET has_pet=0, pet_data=NULL, updated_at=? WHERE qq_binding_id=? AND friend_qq=?`, timeutil.Now(), bindingID, friendQQ)
			response.JSON(w, http.StatusBadRequest, 4003, message, nil)
			return
		}
		if _, ok, message := friendPetProfileValue(result); !ok {
			if message == "" {
				message = "踩一踩失败"
			}
			response.JSON(w, http.StatusBadGateway, 5032, message, result)
			return
		}
		response.JSON(w, http.StatusOK, 0, "已踩一踩", result)
	}
}

func bindFriendPetHandler(db database.Store, client mokant.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, bindingID, friendQQ, ok := friendRequestContext(w, r, db)
		if !ok {
			return
		}
		if strings.HasPrefix(friendQQ, "2854") {
			_, _ = db.ExecContext(r.Context(), `UPDATE qq_friends SET has_pet=0, pet_data=NULL, updated_at=? WHERE qq_binding_id=? AND friend_qq=?`, timeutil.Now(), bindingID, friendQQ)
			response.JSON(w, http.StatusBadRequest, 4003, "官方机器人没有宠物", nil)
			return
		}
		var input struct {
			PetID string `json:"pet_id"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || strings.TrimSpace(input.PetID) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "Pet ID 不能为空", nil)
			return
		}
		petID := strings.TrimSpace(input.PetID)
		profile, err := queryFriendPetProfile(r.Context(), client, selfID, friendQQ, petID)
		if err != nil {
			writeFriendPetProfileError(w, err)
			return
		}
		if profile.FriendUIN != friendQQ || profile.PetID != petID {
			response.JSON(w, http.StatusBadRequest, 4003, "Pet ID 与目标好友不匹配", nil)
			return
		}
		raw, _ := json.Marshal(profile.Data)
		result, err := db.ExecContext(r.Context(), `UPDATE qq_friends SET pet_id=?,has_pet=1,pet_data=?,updated_at=? WHERE qq_binding_id=? AND friend_qq=?`, petID, string(raw), timeutil.Now(), bindingID, friendQQ)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "好友 Pet ID 保存失败", nil)
			return
		}
		if affected, _ := result.RowsAffected(); affected == 0 {
			response.JSON(w, http.StatusNotFound, 4004, "好友不存在，请先刷新好友列表", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "好友 Pet ID 绑定成功", profile.Data)
	}
}

func friendPetProfileHandler(db database.Store, client mokant.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, bindingID, friendQQ, ok := friendRequestContext(w, r, db)
		if !ok {
			return
		}
		// 实时查询好友宠物，不依赖已绑定的 pet_id（按需补全，避免多数绑定 pet_id 为空时直接报错）。
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		raw, err := client.GetFriendPetProfile(ctx, selfID, friendQQ, "")
		if err != nil {
			writeFriendPetProfileError(w, err)
			return
		}
		actualPetID, hasPet, recognized := mokant.ParseFriendPetFrame(raw)
		if !recognized {
			response.JSON(w, http.StatusBadGateway, 5032, "好友宠物资料查询失败", nil)
			return
		}
		if !hasPet {
			empty := map[string]any{"friend_uin": friendQQ, "pet_id": "", "partial": true, "vitals": nil}
			_, _ = db.ExecContext(ctx, `UPDATE qq_friends SET has_pet=0,updated_at=? WHERE qq_binding_id=? AND friend_qq=?`, timeutil.Now(), bindingID, friendQQ)
			response.JSON(w, http.StatusOK, 0, "该好友还没有宠物", empty)
			return
		}
		profile := normalizeFriendPetProfile(raw, friendQQ)
		if profile == nil {
			response.JSON(w, http.StatusBadGateway, 5033, "好友宠物资料解析失败", nil)
			return
		}
		encoded, _ := json.Marshal(profile)
		// 按需补全 / 纠正 qq_friends.pet_id 与 pet_data（以实时返回为准，不再强校验与旧绑定一致）。
		_, _ = db.ExecContext(ctx, `UPDATE qq_friends SET has_pet=1,pet_id=?,pet_data=?,updated_at=? WHERE qq_binding_id=? AND friend_qq=?`, actualPetID, string(encoded), timeutil.Now(), bindingID, friendQQ)
		response.JSON(w, http.StatusOK, 0, "ok", profile)
	}
}

// normalizeFriendPetProfile 把 qqpet_get_other_user_pet 的完整帧归一化成前端 FriendPetProfile。
// 四维来自 pet.field_5.field_4，每项 field_6 为类型号（2=心情，3=饥饿/体力，5=清洁，0=体温），field_3 为当前值。
func normalizeFriendPetProfile(raw []byte, friendQQ string) map[string]any {
	if current := mokant.PetOperationResponse(raw, "friend.profile"); current != nil {
		var profile map[string]any
		if json.Unmarshal(current, &profile) != nil || profile == nil {
			return nil
		}
		profile["friend_uin"] = friendQQ
		return profile
	}
	var root struct {
		Data struct {
			Response struct {
				Pet struct {
					Field101 string `json:"field_101"`
					Field5   struct {
						Field4 map[string]struct {
							Field3 float64 `json:"field_3"`
							Field6 float64 `json:"field_6"`
						} `json:"field_4"`
					} `json:"field_5"`
				} `json:"pet"`
			} `json:"response"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &root) != nil {
		return nil
	}
	pet := root.Data.Response.Pet
	var mood, hunger, cleanliness, total float64
	var gotMood, gotHunger, gotClean bool
	for _, it := range pet.Field5.Field4 {
		switch int64(it.Field6) {
		case 2:
			mood, gotMood = it.Field3, true
		case 3:
			hunger, gotHunger = it.Field3, true
		case 5:
			cleanliness, gotClean = it.Field3, true
		}
	}
	// 综合状态取三维平均（体温口径不同，不直接当综合值）。
	if gotMood || gotHunger || gotClean {
		n, sum := 0.0, 0.0
		if gotMood {
			sum += mood
			n++
		}
		if gotHunger {
			sum += hunger
			n++
		}
		if gotClean {
			sum += cleanliness
			n++
		}
		total = sum / n
	}
	return map[string]any{
		"friend_uin": friendQQ,
		"pet_id":     pet.Field101,
		"source":     "qqpet_get_other_user_pet",
		"partial":    !(gotMood && gotHunger && gotClean),
		"vitals": map[string]any{
			"cleanliness": cleanliness,
			"hunger":      hunger,
			"mood":        mood,
			"total":       total,
			"pet_id":      pet.Field101,
		},
	}
}

type friendPetProfileResult struct {
	FriendUIN string
	PetID     string
	Data      map[string]any
}

func queryFriendPetProfile(parent context.Context, client mokant.API, selfID int64, friendQQ, petID string) (friendPetProfileResult, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	raw, err := client.GetFriendPetProfile(ctx, selfID, friendQQ, petID)
	if err != nil {
		return friendPetProfileResult{}, err
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return friendPetProfileResult{}, errors.New("好友宠物资料响应无法解析")
	}
	// 定制版：好友宠物的 base64 宠物 ID 在 data.response.pet.field_101；无宠物时 error 含 code=1000100。
	actualPetID, hasPet, recognized := friendPetInspection(raw)
	if !recognized {
		_, ok, message := friendPetProfileValue(value)
		if !ok {
			if message == "" {
				message = "好友宠物资料查询失败"
			}
			return friendPetProfileResult{}, errors.New(message)
		}
		return friendPetProfileResult{}, errors.New("好友宠物资料查询失败")
	}
	if !hasPet {
		return friendPetProfileResult{}, errors.New("该好友还没有宠物")
	}
	data, _, _ := friendPetProfileValue(value)
	if data == nil {
		data = map[string]any{}
	}
	return friendPetProfileResult{FriendUIN: strings.TrimSpace(friendQQ), PetID: actualPetID, Data: data}, nil
}

func pokeResultHasNoPet(value any) (bool, string) {
	object, ok := value.(map[string]any)
	if !ok {
		return false, ""
	}
	if message := strings.TrimSpace(fmt.Sprint(object["error"])); strings.Contains(message, "errorCode=136201") && strings.Contains(message, "没有宠物") {
		return true, message
	}
	for _, key := range []string{"data", "result"} {
		if child, exists := object[key]; exists {
			if noPet, message := pokeResultHasNoPet(child); noPet {
				return true, message
			}
		}
	}
	return false, ""
}

func friendPetProfileValue(value any) (map[string]any, bool, string) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, false, ""
	}
	if success, exists := object["ok"].(bool); exists {
		if !success {
			return nil, false, strings.TrimSpace(fmt.Sprint(object["error"]))
		}
		if data, ok := object["data"].(map[string]any); ok {
			return data, true, ""
		}
	}
	for _, key := range []string{"data", "result"} {
		if child, exists := object[key]; exists {
			if data, success, message := friendPetProfileValue(child); data != nil || success || message != "" {
				return data, success, message
			}
		}
	}
	return nil, false, ""
}

func friendRequestContext(w http.ResponseWriter, r *http.Request, db database.Store) (int64, int64, string, bool) {
	selfID, err := verifyQQAccess(r, db)
	if err != nil {
		writeQQAccessError(w, err)
		return 0, 0, "", false
	}
	user, _ := auth.UserFromContext(r.Context())
	friendQQ := strings.TrimSpace(r.PathValue("friend_id"))
	if _, err := strconv.ParseInt(friendQQ, 10, 64); err != nil || !validQQ(friendQQ) {
		response.JSON(w, http.StatusBadRequest, 4003, "好友账号不合法", nil)
		return 0, 0, "", false
	}
	var bindingID int64
	if err := db.QueryRowContext(r.Context(), `SELECT id FROM qq_bindings WHERE qq_number=? AND user_id=?`, r.PathValue("qq"), user.ID).Scan(&bindingID); err != nil {
		response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
		return 0, 0, "", false
	}
	return selfID, bindingID, friendQQ, true
}

func writeFriendPetProfileError(w http.ResponseWriter, err error) {
	if errors.Is(err, mokant.ErrPetActionRemoved) {
		writePetReadError(w, err, "好友宠物资料")
		return
	}
	if errors.Is(err, mokant.ErrNotConnected) {
		response.JSON(w, http.StatusServiceUnavailable, 5031, "萌卡框架尚未连接", nil)
		return
	}
	response.JSON(w, http.StatusBadRequest, 4003, err.Error(), nil)
}

func refreshFriendsHandler(db database.Store, client mokant.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, 401, 1001, "请先登录", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		selfID, err := strconv.ParseInt(qq, 10, 64)
		if err != nil || !validQQ(qq) {
			response.JSON(w, 400, 4003, "账号不合法", nil)
			return
		}
		bindingID, err := userBinding(r.Context(), db, user.ID, qq)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		job, err := claimFriendRefresh(r.Context(), db, bindingID, "正在刷新好友")
		if errors.Is(err, errFriendRefreshBusy) {
			response.JSON(w, http.StatusConflict, 4090, "好友刷新正在进行", nil)
			return
		}
		if err != nil {
			response.JSON(w, 500, 9002, "好友刷新状态保存失败", nil)
			return
		}
		go func() {
			defer job.close()
			refreshFriends(job.ctx, db, client, bindingID, selfID)
		}()
		response.JSON(w, http.StatusAccepted, 0, "好友刷新已开始", map[string]any{"status": "running"})
	}
}

func filterPetFriendsHandler(db database.Store, client mokant.API) http.HandlerFunc {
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
		bindingID, err := userBinding(r.Context(), db, user.ID, qq)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		job, err := claimFriendRefresh(r.Context(), db, bindingID, "正在过滤好友")
		if errors.Is(err, errFriendRefreshBusy) {
			response.JSON(w, http.StatusConflict, 4090, "好友刷新正在进行", nil)
			return
		}
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "好友过滤状态保存失败", nil)
			return
		}
		go func() {
			defer job.close()
			filterPetFriends(job.ctx, db, client, bindingID, selfID)
		}()
		response.JSON(w, http.StatusAccepted, 0, "好友过滤已开始", map[string]any{"status": "running"})
	}
}

func filterPetFriends(ctx context.Context, db database.Store, client mokant.API, bindingID, selfID int64) {
	rows, err := db.QueryContext(ctx, `SELECT friend_qq FROM qq_friends WHERE qq_binding_id=? AND has_pet=1 AND pet_id='' AND friend_qq NOT LIKE '2854%'`, bindingID)
	if err != nil {
		finishFriendRefresh(ctx, db, bindingID, "failed", "待过滤好友读取失败", err.Error())
		return
	}
	friends := make([]string, 0)
	for rows.Next() {
		var friendQQ string
		if scanErr := rows.Scan(&friendQQ); scanErr != nil {
			rows.Close()
			finishFriendRefresh(ctx, db, bindingID, "failed", "待过滤好友读取失败", scanErr.Error())
			return
		}
		friends = append(friends, friendQQ)
	}
	readErr := rows.Err()
	rows.Close()
	if readErr != nil {
		finishFriendRefresh(ctx, db, bindingID, "failed", "待过滤好友读取失败", readErr.Error())
		return
	}
	checked, removed := 0, 0
	pending := 0
	for _, friendQQ := range friends {
		hasPet, recognized, inspectErr := probeFriendForRefresh(ctx, db, client, bindingID, selfID, friendQQ)
		if errors.Is(inspectErr, errFriendRefreshStorage) || inspectErr != nil && strings.Contains(inspectErr.Error(), "135080") {
			finishFriendRefresh(ctx, db, bindingID, "failed", "好友过滤已暂停，原好友未删除", inspectErr.Error())
			return
		}
		if ctx.Err() != nil {
			finishFriendRefresh(ctx, db, bindingID, "failed", "好友过滤已中断", ctx.Err().Error())
			return
		}
		if inspectErr != nil || !recognized {
			pending++
			continue
		}
		if !hasPet {
			removed++
		}
		checked++
	}
	finishFriendRefresh(ctx, db, bindingID, "completed", fmt.Sprintf("过滤完成，确认 %d 位，%d 位无宠物（未删好友），%d 位待复查", checked, removed, pending), "")
}

func friendRefreshStateHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, 401, 1001, "请先登录", nil)
			return
		}
		bindingID, err := userBinding(r.Context(), db, user.ID, r.PathValue("qq"))
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var status, message, refreshErr, updated, jobToken string
		var started, finished sql.NullString
		var totalCount int
		var received, saved, stored int
		err = db.QueryRowContext(r.Context(), "SELECT status,message,error,started_at,finished_at,updated_at,total_count,job_token,received_count,saved_count,stored_count FROM qq_friend_refresh_states WHERE qq_binding_id = ?", bindingID).Scan(&status, &message, &refreshErr, &started, &finished, &updated, &totalCount, &jobToken, &received, &saved, &stored)
		if errors.Is(err, sql.ErrNoRows) {
			status, message = "idle", "尚未刷新"
		} else if err != nil {
			response.JSON(w, 500, 9002, "好友刷新状态加载失败", nil)
			return
		}
		if status == "running" {
			if updatedAt, parseErr := time.Parse(time.RFC3339, updated); parseErr == nil && timeutil.Current().Sub(updatedAt) > 10*time.Minute {
				status = "failed"
				message = "好友刷新已超时，请重新点击刷新"
				refreshErr = message
				if err := expireFriendRefresh(r.Context(), db, bindingID, jobToken); err != nil {
					response.JSON(w, 500, 9002, "好友刷新超时状态保存失败", nil)
					return
				}
			}
		}
		response.JSON(w, 200, 0, "ok", map[string]any{"status": status, "message": message, "error": refreshErr, "started_at": nullableString(started), "finished_at": nullableString(finished), "updated_at": updated, "total_count": totalCount, "received_count": received, "saved_count": saved, "stored_count": stored})
	}
}

func refreshFriends(ctx context.Context, db database.Store, client mokant.API, bindingID, selfID int64) {
	// 刷新前先做在线预检（3 秒短超时）：确认离线/登录中时直接给出明确提示，
	// 避免对无在线实例的账号发 action 后框架回生硬的「bot 不属于本节点」。
	// 无法确认（-1，框架抖动/未连接）时不拦截，保守放行，交由后续动作的错误处理兜底。
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	status, _, statusErr := client.BotStatusForQQ(checkCtx, selfID)
	cancel()
	if statusErr == nil {
		if status == 0 {
			finishFriendRefresh(ctx, db, bindingID, "failed", "账号未在线，无法刷新好友", friendOfflineHint)
			return
		}
		if status == 2 {
			finishFriendRefresh(ctx, db, bindingID, "failed", "账号登录中，暂无法刷新", friendLoggingInHint)
			return
		}
	}
	if ranks, ok := client.(interface {
		ListPetLevelFriends(context.Context, int64) ([]mokant.PetRankFriend, error)
	}); ok {
		pets, err := ranks.ListPetLevelFriends(ctx, selfID)
		if err == nil {
			entries := make([]friendlibrary.Entry, 0, len(pets))
			for _, pet := range pets {
				if pet.QQ == strconv.FormatInt(selfID, 10) || strings.HasPrefix(pet.QQ, "2854") {
					continue
				}
				entries = append(entries, friendlibrary.Entry{FriendQQ: pet.QQ, PetID: pet.PetID, HasPet: true, PetKnown: true, HasSpark: pet.HasSpark})
			}
			err = friendlibrary.PublishRank(ctx, db, bindingID, friendRefreshToken(ctx), entries)
		}
		if err != nil {
			finishFriendRefresh(ctx, db, bindingID, "failed", "等级榜同步失败，已保留原好友库", err.Error())
		}
		return
	}
	listCtx, listCancel := context.WithTimeout(ctx, 90*time.Second)
	data, err := client.GetFriendList(listCtx, selfID)
	listCancel()
	if err != nil {
		finishFriendRefresh(ctx, db, bindingID, "failed", "好友列表获取失败", friendlyFriendRefreshError(err))
		return
	}
	snapshot, err := decodeFriendListSnapshot(data)
	if err != nil {
		finishFriendRefresh(ctx, db, bindingID, "failed", "好友列表校验失败，原缓存未修改", err.Error())
		return
	}
	if err := saveFriendListSnapshot(ctx, db, bindingID, snapshot); err != nil {
		finishFriendRefresh(ctx, db, bindingID, "failed", "好友列表保存失败，已回滚本轮写入", err.Error())
		return
	}
	type cachedFriend struct {
		qq string
	}
	cached := make([]cachedFriend, 0, len(snapshot.items))
	for _, friend := range snapshot.items {
		friendID := friendNumber(friend, "user_id", "friend_id", "qq", "uin")
		friendQQ := strconv.FormatInt(friendID, 10)
		if friendID != selfID && !strings.HasPrefix(friendQQ, "2854") {
			cached = append(cached, cachedFriend{qq: friendQQ})
		}
	}

	// 先保存本轮返回的好友，再探测宠物状态。
	probeTotal, probeFail := 0, 0
	for _, friend := range cached {
		if ctx.Err() != nil {
			finishFriendRefresh(ctx, db, bindingID, "failed", "好友列表已保存，宠物探测已中断", ctx.Err().Error())
			return
		}
		var petID string
		var hasPet int
		var petCheckedAt string
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(pet_id,''), COALESCE(has_pet,0), COALESCE(pet_checked_at,'') FROM qq_friends WHERE qq_binding_id=? AND friend_qq=?`, bindingID, friend.qq).Scan(&petID, &hasPet, &petCheckedAt); err != nil {
			finishFriendRefresh(ctx, db, bindingID, "failed", "好友列表已保存，但探测缓存读取失败", err.Error())
			return
		}
		// 已绑定复合 pet_id 的好友无需重复探测；今天已确认无宠物的好友当天跳过，避免全量刷新反复请求。
		// 冷却依据专用的 pet_checked_at（宠物探测时间）；不能用 updated_at，因为列表同步也会把新好友
		// 的 updated_at 写成当天，会把首次刷新的新好友误判成“今天已探测”而整页跳过，导致 has_pet 全为 0。
		if petID != "" {
			continue
		}
		if hasPet == 0 && friendProbedToday(petCheckedAt) {
			continue
		}
		_, recognized, inspectErr := probeFriendForRefresh(ctx, db, client, bindingID, selfID, friend.qq)
		if errors.Is(inspectErr, errFriendRefreshStorage) {
			finishFriendRefresh(ctx, db, bindingID, "failed", "好友列表已保存，但宠物探测记账失败", inspectErr.Error())
			return
		}
		if inspectErr != nil || recognized {
			probeTotal++
		}
		if inspectErr != nil {
			probeFail++
			if strings.Contains(inspectErr.Error(), "135080") {
				finishFriendRefresh(ctx, db, bindingID, "failed", "好友列表已保存，宠物探测因游戏限制暂停", inspectErr.Error())
				return
			}
		}
		// 每个好友探测之间留出间隔，把突发请求速率压低，避免触发框架频率保护。
		select {
		case <-ctx.Done():
			finishFriendRefresh(ctx, db, bindingID, "failed", "好友列表已保存，宠物探测已中断", ctx.Err().Error())
			return
		case <-time.After(friendProbeInterval):
		}
	}
	if probeFail > 0 {
		// 真实发生探测失败才记录，不常态刷屏。
		log.Printf("好友刷新探测：本次实际探测 %d 位，%d 位因框架繁忙/超时未识别，将由后台自动补全，binding_id=%d", probeTotal, probeFail, bindingID)
	}
	if err := publishRefreshedFriendLibrary(ctx, db, client, bindingID, selfID, snapshot); err != nil {
		finishFriendRefresh(ctx, db, bindingID, "failed", "好友缓存已保存，但固定好友库未更新", err.Error())
	}
}

// friendProbeInterval 全量刷新时每位好友探测之间的间隔，避免突发请求触发框架频率保护。
const friendProbeInterval = 120 * time.Millisecond

// friendProbeMaxAttempts 单好友探测的最大尝试次数（含首次）。
const friendProbeMaxAttempts = 3

// friendProbeBackoff 返回第 attempt 次（0 起）失败后的退避时长：0.8s、1.6s、3.2s。
func friendProbeBackoff(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	return time.Duration(800<<attempt) * time.Millisecond
}

// friendProbedToday 判断好友记录的 updated_at 是否为北京时间今天（用于无宠物好友当天探测冷却）。
func friendProbedToday(updatedAt string) bool {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(updatedAt))
	if err != nil {
		return false
	}
	probe := t.In(timeutil.Beijing)
	now := timeutil.Current()
	return probe.Year() == now.Year() && probe.YearDay() == now.YearDay()
}

// 好友刷新在账号非在线状态下的明确提示文案，替代框架原始的「bot 不属于本节点」。
const (
	friendOfflineHint   = "该账号当前未在线（可能掉线或需要滑块验证），请先在「我的账号」完成上线后再刷新好友列表"
	friendLoggingInHint = "该账号正在登录中，请稍等片刻后再刷新好友列表"
)

// friendlyFriendRefreshError 把框架层错误翻译成用户可理解的提示：
// 账号无在线实例（离线/熔断/登录中）时框架会回 ActionError「...bot 不属于本节点」，
// 这里统一改成明确的离线提示；其余错误保留原始信息，便于排查。
func friendlyFriendRefreshError(err error) string {
	var actionErr *mokant.ActionError
	if errors.As(err, &actionErr) && strings.Contains(actionErr.Message, "bot 不属于本节点") {
		return friendOfflineHint
	}
	return err.Error()
}

func friendProfileHasPet(raw []byte) (bool, bool) {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return false, false
	}
	return friendProfileValueHasPet(value)
}

// friendPetInspection 解析 qqpet_get_other_user_pet 的返回帧，判定好友是否有宠物并提取其宠物 ID。
// 判定规则（field_101 base64、1000100 无宠物 / 1000120 旧版有宠物）统一由 mokant.ParseFriendPetFrame 实现，
// 服务端手动刷新与自动控制按需补全共用同一份逻辑，避免两处不一致。
func friendPetInspection(raw []byte) (petID string, hasPet, recognized bool) {
	return mokant.ParseFriendPetFrame(raw)
}

func friendProfileValueHasPet(value any) (bool, bool) {
	switch current := value.(type) {
	case map[string]any:
		// 宠物服务用错误码区分“有宠物”和“没有宠物”，不能只看 ok 字段。
		errText := fmt.Sprint(current["error"]) + " " + fmt.Sprint(current["message"])
		if match := friendCodePattern.FindStringSubmatch(errText); len(match) == 2 {
			switch match[1] {
			case "1000120":
				return true, true
			case "1000100":
				return false, true
			}
		}
		for _, child := range current {
			if hasPet, recognized := friendProfileValueHasPet(child); recognized {
				return hasPet, true
			}
		}
	case []any:
		for _, child := range current {
			if hasPet, recognized := friendProfileValueHasPet(child); recognized {
				return hasPet, true
			}
		}
	}

	// 没有明确的宠物业务错误码时，不判定宠物状态，避免把 action 成功误认为拥有宠物。
	return false, false
}

func friendListTotalCount(data []byte) int {
	var raw any
	if json.Unmarshal(data, &raw) != nil {
		return 0
	}
	return friendListTotalCountValue(raw)
}

func friendListTotalCountValue(value any) int {
	if object, ok := value.(map[string]any); ok {
		if count, ok := object["total_count"].(float64); ok && count >= 0 {
			return int(count)
		}
		for _, key := range []string{"data", "friends", "friend_list", "items"} {
			if child, exists := object[key]; exists {
				if count := friendListTotalCountValue(child); count > 0 {
					return count
				}
			}
		}
	}
	return 0
}

func friendItemsValue(raw any) []map[string]any {
	if list, ok := raw.([]any); ok {
		result := make([]map[string]any, 0, len(list))
		for _, v := range list {
			if item, ok := v.(map[string]any); ok {
				result = append(result, item)
			}
		}
		return result
	}
	if object, ok := raw.(map[string]any); ok {
		for _, key := range []string{"data", "friends", "friend_list", "items"} {
			if child, exists := object[key]; exists {
				if result := friendItemsValue(child); len(result) > 0 {
					return result
				}
			}
		}
	}
	return nil
}
func friendNumber(item map[string]any, keys ...string) int64 {
	for _, key := range keys {
		switch value := item[key].(type) {
		case float64:
			n := int64(value)
			if n > 0 && value == float64(n) {
				return n
			}
		case string:
			n, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if n > 0 {
				return n
			}
		}
	}
	return 0
}
func userBinding(ctx context.Context, db database.Store, userID int64, qq string) (int64, error) {
	if !validQQ(qq) {
		return 0, errors.New("invalid_qq")
	}
	var id int64
	err := db.QueryRowContext(ctx, "SELECT id FROM qq_bindings WHERE qq_number=? AND user_id=?", strings.TrimSpace(qq), userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errors.New("not_bound")
	}
	return id, err
}
func nullableString(value sql.NullString) any {
	if value.Valid {
		return value.String
	}
	return nil
}
