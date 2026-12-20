package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/autocontrol"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/response"
)

func manualPetHandler(db database.Store, scheduler *autocontrol.Scheduler, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		bindingID, err := userBindingID(r, db, user.ID)
		if err != nil {
			writeAutoControlBindingError(w, err)
			return
		}
		if scheduler == nil {
			response.JSON(w, http.StatusServiceUnavailable, 9002, "宠物服务暂不可用", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		ctx := r.Context()
		if action == "welfare" {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(128 * time.Second))
			var input struct {
				Key string `json:"key"`
			}
			if !decodePetTestInput(w, r, &input) || input.Key == "" {
				response.JSON(w, http.StatusBadRequest, 4003, "请选择福利项目", nil)
				return
			}
			state, err := scheduler.RunWelfareOnce(ctx, bindingID, qq, input.Key)
			if errors.Is(err, autocontrol.ErrUnknownSwitch) {
				response.JSON(w, http.StatusBadRequest, 4003, err.Error(), nil)
			} else if err != nil {
				response.JSON(w, http.StatusBadGateway, 9002, err.Error(), nil)
			} else {
				response.JSON(w, http.StatusOK, 0, "ok", state)
			}
			return
		}
		var input struct {
			Friend string `json:"friend_id"`
		}
		if !decodePetTestInput(w, r, &input) ||
			(input.Friend == "" && action == "touch") ||
			(input.Friend != "" && (input.Friend == qq || !validManualFriend(input.Friend))) {
			response.JSON(w, http.StatusBadRequest, 4003, "请选择有效的好友 QQ", nil)
			return
		}
		ctx, cancel := petMutationContext(w, r)
		defer cancel()
		var result autocontrol.ManualFriendResult
		if action == "touch" {
			result, err = scheduler.TouchFriendOnce(ctx, bindingID, qq, input.Friend)
		} else {
			result, err = scheduler.ClaimCoinBagOnce(ctx, bindingID, qq, input.Friend)
		}
		if err != nil {
			writePetMutationError(w, "操作", "好友或福袋状态", err)
			return
		}
		response.JSON(w, http.StatusOK, 0, result.Message, result)
	}
}

func decodePetTestInput(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target) == nil && decoder.Decode(new(any)) == io.EOF
}

func validManualFriend(qq string) bool {
	return len(qq) >= 5 && len(qq) <= 10 && strings.Trim(qq, "0123456789") == "" && qq[0] != '0'
}

func manualActivityRecallHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		var input struct {
			StoryID string `json:"story_id"`
		}
		if !decodePetTestInput(w, r, &input) || !settleableStoryID(input.StoryID) {
			response.JSON(w, http.StatusBadRequest, 4003, "活动任务 ID 不合法", nil)
			return
		}
		ctx, cancel := petMutationContext(w, r)
		defer cancel()
		user, _ := auth.UserFromContext(ctx)
		pet, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID)
		if err != nil {
			writePetReadError(w, err, "宠物资料")
			return
		}
		flow, release, err := client.AcquirePetStateFlow(ctx, selfID)
		if err != nil {
			writePetMutationError(w, "召回", "活动状态", err)
			return
		}
		defer release()
		var tracked bool
		if err = db.QueryRowContext(flow, `SELECT EXISTS (
			SELECT 1 FROM pet_auto_control_states s JOIN qq_bindings b ON b.id=s.qq_binding_id
			WHERE b.qq_number=? AND b.user_id=? AND s.current_story_id=?)`,
			strconv.FormatInt(selfID, 10), user.ID, input.StoryID).Scan(&tracked); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "自动照料状态读取失败", nil)
			return
		}
		if tracked {
			response.JSON(w, http.StatusConflict, 4006, "此活动由自动照料跟踪，请等待活动完成并结算", nil)
			return
		}
		raw, err := client.GetPetActivityStatus(flow, selfID, pet.ID)
		if err != nil {
			writePetReadError(w, err, "活动状态")
			return
		}
		status, _ := normalizeActivityStatus(raw).(map[string]any)
		if status["story_id"] != input.StoryID || status["recallable"] != true ||
			status["finished"] != false || jsonToInt64(status["remaining_seconds"]) <= 0 {
			response.JSON(w, http.StatusConflict, 4006, "当前活动状态未确认可以召回，请刷新活动状态", nil)
			return
		}
		if _, err := client.RecallPet(flow, selfID, pet.ID, input.StoryID); err != nil {
			writePetMutationError(w, "召回", "活动状态", err)
			return
		}
		response.JSON(w, http.StatusOK, 0, "召回已提交，正在刷新活动状态", nil)
	}
}
