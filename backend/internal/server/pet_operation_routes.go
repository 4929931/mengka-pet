package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/response"
)

func operationPokeFriendPetHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, bindingID, friendID, ok := friendRequestContext(w, r, db)
		if !ok {
			return
		}
		if strings.HasPrefix(friendID, "2854") {
			response.JSON(w, http.StatusBadRequest, 4003, "官方机器人没有宠物", nil)
			return
		}
		_, allowed, err := friendlibrary.Allowed(r.Context(), db, bindingID, friendID, friendlibrary.Poke)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "好友库读取失败", nil)
			return
		}
		if !allowed {
			response.JSON(w, http.StatusConflict, 4003, "该好友不在本账号已发布的可踩名单，请先手动刷新好友库", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		data, err := client.PokeFriendPet(ctx, selfID, friendID)
		if err != nil {
			writePetMutationError(w, "戳一戳", "宠物互动消息", err)
			return
		}
		writePetMutationResult(w, data, "friend.poke", "戳一戳成功", "戳一戳已提交，效果待确认")
	}
}

func petOperationCatalogHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		data, err := client.GetPetOperationCatalog(ctx, selfID)
		if err != nil {
			writePetReadError(w, err, "宠物操作目录")
			return
		}
		writePetPKResult(w, mokant.PetOperationResponse(data, "catalog"), "ok")
	}
}

func petPKFriendsHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		data, err := client.GetPetPKFriends(ctx, selfID, r.URL.Query().Get("cursor"))
		if err != nil {
			writePetReadError(w, err, "PK 好友列表")
			return
		}
		data, err = completePKFriendPower(ctx, mokant.PetOperationResponse(data, "pk.friends"), func(readCtx context.Context, petID string) (json.RawMessage, error) {
			return client.GetPetPKPower(readCtx, selfID, petID)
		})
		if err != nil {
			writePetReadError(w, err, "PK 好友战力")
			return
		}
		writePetPKResult(w, data, "ok")
	}
}

func petDetailsOperationHandler(db database.Store, client *mokant.Client, operation string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		user, _ := auth.UserFromContext(r.Context())
		identity, err := ensurePetIdentity(ctx, db, client, user.ID, r.PathValue("qq"), selfID)
		if err != nil {
			writePetReadError(w, err, "宠物资料")
			return
		}
		read := client.GetPetAttributes
		if operation == "fatigue" {
			read = client.GetPetFatigueStatus
		}
		data, err := read(ctx, selfID, identity.ID)
		if err != nil {
			writePetReadError(w, err, "宠物状态")
			return
		}
		if current := mokant.PetOperationResponse(data, operation); current != nil {
			data = current
		}
		writePetPKResult(w, data, "ok")
	}
}

func friendPetCareHandler(db database.Store, client *mokant.Client, bathe bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		friendID := r.PathValue("friend_id")
		if !validQQ(friendID) {
			response.JSON(w, http.StatusBadRequest, 4003, "好友账号不合法", nil)
			return
		}
		user, _ := auth.UserFromContext(r.Context())
		var petID string
		err = db.QueryRowContext(r.Context(), `SELECT coalesce(f.pet_id, '') FROM qq_friends f
			JOIN qq_bindings b ON b.id = f.qq_binding_id
			WHERE b.user_id = ? AND b.qq_number = ? AND f.friend_qq = ?`, user.ID, r.PathValue("qq"), friendID).Scan(&petID)
		if err != nil || strings.TrimSpace(petID) == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "请先查看好友宠物资料", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
		defer cancel()
		action, operation := "访问好友宠物", "friend.visit"
		var data json.RawMessage
		if bathe {
			var input struct {
				ItemID string `json:"item_id"`
				Count  *int64 `json:"count"`
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&input) != nil ||
				input.ItemID == "" || !validPetCatalogID(input.ItemID) ||
				(input.Count != nil && (*input.Count < 1 || *input.Count > 99)) {
				response.JSON(w, http.StatusBadRequest, 4003, "洗护用品或数量无效", nil)
				return
			}
			count := int64(1)
			if input.Count != nil {
				count = *input.Count
			}
			action, operation = "给好友宠物洗护", "friend.bathe"
			data, err = client.BatheFriendPet(ctx, selfID, friendID, petID, input.ItemID, count)
		} else {
			data, err = client.VisitFriendPet(ctx, selfID, friendID, petID)
		}
		if err != nil {
			writePetMutationError(w, action, "宠物数值或库存", err)
			return
		}
		message := action + "已提交，效果待确认"
		if mokant.PetMutationVerified(data, operation) {
			message = action + "成功"
		}
		writePetPKResult(w, mokant.PetOperationResponse(data, operation), message)
	}
}
