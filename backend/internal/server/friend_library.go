package server

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/response"
)

func friendLibraryHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		if !validQQ(qq) {
			response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
			return
		}
		id, err := userBinding(r.Context(), db, user.ID, qq)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		snapshot, err := friendlibrary.Load(ctx, db, id)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "好友库读取失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", snapshot)
	}
}

// Publication uses the fresh directory for membership, not every cached row:
// the management cache also retains friends not returned in this refresh.
func publishRefreshedFriendLibrary(ctx context.Context, db database.Store, client mokant.API,
	bindingID, selfID int64, snapshot friendListSnapshot) error {
	type cachedPet struct {
		has, known  bool
		id, checked string
	}
	cache := map[string]cachedPet{}
	rows, err := db.QueryContext(ctx, `SELECT friend_qq,has_pet,COALESCE(pet_id,''),COALESCE(pet_checked_at,'')
		FROM qq_friends WHERE qq_binding_id=?`, bindingID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var qq string
		var item cachedPet
		if err = rows.Scan(&qq, &item.has, &item.id, &item.checked); err != nil {
			rows.Close()
			return err
		}
		item.known = item.has || item.checked != "" || item.id != ""
		cache[qq] = item
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	entries := make([]friendlibrary.Entry, 0, len(snapshot.items))
	diagnostics := friendlibrary.Diagnostics{Received: snapshot.received, Unique: len(snapshot.items),
		Duplicates: snapshot.duplicates, Completeness: "unverified"}
	directory := make(map[string]bool, len(snapshot.items))
	for _, friend := range snapshot.items {
		qq := strconv.FormatInt(friendNumber(friend, "user_id", "friend_id", "qq", "uin"), 10)
		directory[qq] = true
		if qq == strconv.FormatInt(selfID, 10) {
			diagnostics.ExcludedSelf++
			continue
		}
		if strings.HasPrefix(qq, "2854") {
			diagnostics.ExcludedOfficialPrefix++
			continue
		}
		nickname, _ := friend["nickname"].(string)
		item := cache[qq]
		// Some legacy cache writers clear has_pet but retain a stale pet_id.
		// Do not publish that contradictory ID as an actionable snapshot.
		if !item.has {
			item.id = ""
		}
		entries = append(entries, friendlibrary.Entry{FriendQQ: qq, Nickname: strings.TrimSpace(nickname),
			HasPet: item.has, PetKnown: item.known, PetID: item.id, PetCheckedAt: item.checked})
	}
	diagnostics.Published = len(entries)
	if len(entries) > 0 {
		relations, err := client.ListRelationFriends(ctx, selfID)
		if err != nil {
			return fmt.Errorf("火花好友目录读取失败，原好友库未更新: %w", err)
		}
		sparks := make(map[string]bool, len(relations))
		for _, item := range relations {
			sparks[item.FriendUIN] = item.HasSpark
		}
		for i := range entries {
			entries[i].HasSpark = sparks[entries[i].FriendQQ]
		}
		diagnostics.RelationUnique = len(sparks)
		for qq := range sparks {
			if !directory[qq] {
				diagnostics.RelationOutsideDirectory++
			}
		}
	}
	message := fmt.Sprintf("刷新 %d 位，保存 %d 位到固定好友库", diagnostics.Unique-diagnostics.ExcludedSelf, len(entries))
	return friendlibrary.PublishManual(ctx, db, bindingID, friendRefreshToken(ctx), entries, message, diagnostics)
}
