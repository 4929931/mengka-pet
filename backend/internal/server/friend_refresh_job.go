package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

var errFriendRefreshBusy = errors.New("好友刷新正在进行")
var errFriendRefreshObsolete = errors.New("好友刷新任务已失效")
var errFriendRefreshStorage = errors.New("好友探测缓存保存失败")

type friendRefreshKey struct {
	db        database.Store
	bindingID int64
}

type friendRefreshJob struct {
	key         friendRefreshKey
	token       string
	ctx         context.Context
	cancel      context.CancelFunc
	stopTimeout func() bool
}

type friendRefreshTokenKey struct{}

var activeFriendRefreshes sync.Map

func claimFriendRefresh(parent context.Context, db database.Store, bindingID int64, message string) (*friendRefreshJob, error) {
	token, now := uuid.NewString(), timeutil.Now()
	result, err := db.ExecContext(parent, `INSERT INTO qq_friend_refresh_states
		(qq_binding_id,status,message,error,started_at,finished_at,updated_at,job_token)
		VALUES (?, 'running', ?, '', ?, NULL, ?, ?)
		ON CONFLICT(qq_binding_id) DO UPDATE SET status='running',message=excluded.message,error='',
		started_at=excluded.started_at,finished_at=NULL,updated_at=excluded.updated_at,job_token=excluded.job_token,
		total_count=0,received_count=0,saved_count=0,stored_count=0
		WHERE qq_friend_refresh_states.status <> 'running'`, bindingID, message, now, now, token)
	if err != nil {
		return nil, err
	}
	if count, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if count != 1 {
		return nil, errFriendRefreshBusy
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	job := &friendRefreshJob{key: friendRefreshKey{db, bindingID}, token: token, cancel: cancel}
	job.ctx = context.WithValue(ctx, friendRefreshTokenKey{}, token)
	activeFriendRefreshes.Store(job.key, job)
	job.stopTimeout = context.AfterFunc(ctx, func() {
		finishFriendRefresh(job.ctx, db, bindingID, "failed", "好友刷新已中断或超时，已保留成功保存的列表", ctx.Err().Error())
		activeFriendRefreshes.CompareAndDelete(job.key, job)
	})
	return job, nil
}

func (job *friendRefreshJob) close() {
	job.stopTimeout()
	job.cancel()
	activeFriendRefreshes.CompareAndDelete(job.key, job)
}

func friendRefreshToken(ctx context.Context) string {
	token, _ := ctx.Value(friendRefreshTokenKey{}).(string)
	return token
}

func expireFriendRefresh(ctx context.Context, db database.Store, bindingID int64, token string) error {
	result, err := db.ExecContext(ctx, `UPDATE qq_friend_refresh_states SET status='failed',
		message='好友刷新已超时，请重新点击刷新',error='refresh timed out',finished_at=?,updated_at=?
		WHERE qq_binding_id=? AND job_token=? AND status='running'`, timeutil.Now(), timeutil.Now(), bindingID, token)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count == 1 {
		if value, ok := activeFriendRefreshes.Load(friendRefreshKey{db, bindingID}); ok {
			job := value.(*friendRefreshJob)
			if job.token == token {
				job.cancel()
			}
		}
	}
	return nil
}

func finishFriendRefresh(ctx context.Context, db database.Store, bindingID int64, status, message, refreshErr string) {
	if status == "completed" && ctx.Err() != nil {
		status, message, refreshErr = "failed", "好友刷新已中断，保留已保存的列表", ctx.Err().Error()
	}
	// The job's deadline may already have expired. Use a bounded independent
	// context to publish failure, but never let an old job overwrite a new one.
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := timeutil.Now()
	_, _ = db.ExecContext(saveCtx, `UPDATE qq_friend_refresh_states SET status=?,message=?,error=?,
		finished_at=?,updated_at=? WHERE qq_binding_id=? AND job_token=? AND status='running'`,
		status, message, refreshErr, now, now, bindingID, friendRefreshToken(ctx))
}

type friendListSnapshot struct {
	items      []map[string]any
	received   int
	duplicates int
}

// The current get_friend_list contract has no verified client pagination
// parameters. A matching total_count only validates this response's shape;
// never interpret it as proof of the account's complete friend directory.
func decodeFriendListSnapshot(raw []byte) (friendListSnapshot, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return friendListSnapshot{}, err
	}
	if err := rejectPartialFriendEnvelope(value); err != nil {
		return friendListSnapshot{}, err
	}
	var findList func(any) ([]any, bool)
	findList = func(v any) ([]any, bool) {
		if list, ok := v.([]any); ok {
			return list, true
		}
		if object, ok := v.(map[string]any); ok {
			for _, key := range []string{"data", "friends", "friend_list", "items"} {
				if list, ok := findList(object[key]); ok {
					return list, true
				}
			}
		}
		return nil, false
	}
	list, ok := findList(value)
	if !ok {
		return friendListSnapshot{}, errors.New("框架响应缺少好友数组，保留原列表")
	}
	var findCount func(any) (int, bool)
	findCount = func(v any) (int, bool) {
		object, ok := v.(map[string]any)
		if !ok {
			return 0, false
		}
		if count, present := object["total_count"]; present {
			n, ok := count.(float64)
			if !ok || n < 0 || n != float64(int(n)) {
				return -1, true
			}
			return int(n), true
		}
		for _, key := range []string{"data", "friends", "friend_list", "items"} {
			if n, ok := findCount(object[key]); ok {
				return n, true
			}
		}
		return 0, false
	}
	if count, present := findCount(value); present && count != len(list) {
		return friendListSnapshot{}, fmt.Errorf("框架声明返回 %d 位，实际数组 %d 位，未保存不完整列表", count, len(list))
	}
	snapshot := friendListSnapshot{received: len(list)}
	seen := make(map[int64]bool, len(list))
	for i, item := range list {
		friend, ok := item.(map[string]any)
		if !ok || friendNumber(friend, "user_id", "friend_id", "qq", "uin") < 1 {
			return friendListSnapshot{}, fmt.Errorf("第 %d 条好友资料缺少合法账号，列表未保存", i+1)
		}
		id := friendNumber(friend, "user_id", "friend_id", "qq", "uin")
		if seen[id] {
			snapshot.duplicates++
			continue
		}
		seen[id] = true
		snapshot.items = append(snapshot.items, friend)
	}
	return snapshot, nil
}

func rejectPartialFriendEnvelope(value any) error {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	for _, key := range []string{"has_more", "has_next", "is_complete", "complete", "partial", "truncated"} {
		if raw, exists := object[key]; exists {
			flag, valid := raw.(bool)
			if !valid {
				return fmt.Errorf("好友目录完整性标记%s无效，不能发布名单", key)
			}
			partial := flag
			if key == "is_complete" || key == "complete" {
				partial = !flag
			}
			if partial {
				return fmt.Errorf("框架返回部分好友目录（%s），未保存；需先确认框架的完整获取协议", key)
			}
		}
	}
	// Inspect known envelopes, not fields inside individual friend records.
	for _, key := range []string{"data", "response", "friends", "friend_list", "items", "pagination", "meta"} {
		if err := rejectPartialFriendEnvelope(object[key]); err != nil {
			return err
		}
	}
	return nil
}

func saveFriendListSnapshot(ctx context.Context, db database.Store, bindingID int64, snapshot friendListSnapshot) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now, token := timeutil.Now(), friendRefreshToken(ctx)
	result, err := tx.ExecContext(ctx, `UPDATE qq_friend_refresh_states SET updated_at=?
		WHERE qq_binding_id=? AND job_token=? AND status='running'`, now, bindingID, token)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return errFriendRefreshObsolete
	}
	for _, friend := range snapshot.items {
		qq := strconv.FormatInt(friendNumber(friend, "user_id", "friend_id", "qq", "uin"), 10)
		nickname, _ := friend["nickname"].(string)
		raw, marshalErr := json.Marshal(friend)
		if marshalErr != nil {
			return marshalErr
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO qq_friends (qq_binding_id,friend_qq,nickname,friend_data,updated_at)
			VALUES (?,?,?,?,?) ON CONFLICT(qq_binding_id,friend_qq) DO UPDATE SET nickname=excluded.nickname,
			friend_data=excluded.friend_data,updated_at=excluded.updated_at,missing_count=0,missing_since=''`,
			bindingID, qq, strings.TrimSpace(nickname), string(raw), now); err != nil {
			return err
		}
		if strings.HasPrefix(qq, "2854") {
			if _, err := tx.ExecContext(ctx, `UPDATE qq_friends SET has_pet=0,pet_id='',pet_data=NULL
				WHERE qq_binding_id=? AND friend_qq=?`, bindingID, qq); err != nil {
				return err
			}
		}
	}
	var stored int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM qq_friends WHERE qq_binding_id=?`, bindingID).Scan(&stored); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE qq_friend_refresh_states SET total_count=?,received_count=?,
		saved_count=?,stored_count=?,updated_at=? WHERE qq_binding_id=? AND job_token=?`,
		snapshot.received, snapshot.received, len(snapshot.items), stored, now, bindingID, token); err != nil {
		return err
	}
	return tx.Commit()
}

func probeFriendForRefresh(ctx context.Context, db database.Store, client mokant.API, bindingID, selfID int64, friend string) (hasPet, checked bool, err error) {
	now, token := timeutil.Current(), friendRefreshToken(ctx)
	result, err := db.ExecContext(ctx, `INSERT INTO pet_friend_checks
		(qq_binding_id,friend_qq,kind,checked_at,retry_after)
		SELECT ?, ?, 'pet_sync', ?, ? WHERE EXISTS (SELECT 1 FROM qq_friend_refresh_states
			WHERE qq_binding_id=? AND job_token=? AND status='running')
		ON CONFLICT(qq_binding_id,friend_qq,kind) DO UPDATE
		SET checked_at=excluded.checked_at,retry_after=excluded.retry_after
		WHERE pet_friend_checks.retry_after <= ?`,
		bindingID, friend, now.UnixNano(), now.Add(30*time.Second).Unix(), bindingID, token, now.Unix())
	if err != nil {
		return false, false, fmt.Errorf("%w: %v", errFriendRefreshStorage, err)
	}
	if count, _ := result.RowsAffected(); count == 0 {
		return false, false, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	petID, hasPet, recognized, raw, probeErr := client.InspectFriendPet(probeCtx, selfID, friend)
	cancel()
	if probeErr != nil || !recognized {
		if _, err := db.ExecContext(ctx, `UPDATE pet_friend_checks
			SET retry_after=?+MIN(1800,60*(1 << MIN(failures,5))),failures=MIN(failures+1,6)
			WHERE qq_binding_id=? AND friend_qq=? AND kind='pet_sync'
			AND EXISTS (SELECT 1 FROM qq_friend_refresh_states WHERE qq_binding_id=? AND job_token=? AND status='running')`,
			timeutil.Current().Unix(), bindingID, friend, bindingID, token); err != nil {
			return false, false, fmt.Errorf("%w: %v", errFriendRefreshStorage, err)
		}
		if probeErr == nil {
			probeErr = errors.New("好友宠物状态暂未识别，已保留原状态")
		}
		return false, false, probeErr
	}
	stamp := timeutil.Now()
	if _, err := db.ExecContext(ctx, `UPDATE qq_friends SET has_pet=?,pet_id=?,pet_data=?,pet_checked_at=?,updated_at=?
		WHERE qq_binding_id=? AND friend_qq=? AND pet_id=''
		AND EXISTS (SELECT 1 FROM qq_friend_refresh_states WHERE qq_binding_id=? AND job_token=? AND status='running')`,
		hasPet, petID, string(raw), stamp, stamp, bindingID, friend, bindingID, token); err != nil {
		return false, false, fmt.Errorf("%w: %v", errFriendRefreshStorage, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE pet_friend_checks SET retry_after=?,failures=0
		WHERE qq_binding_id=? AND friend_qq=? AND kind='pet_sync'
		AND EXISTS (SELECT 1 FROM qq_friend_refresh_states WHERE qq_binding_id=? AND job_token=? AND status='running')`,
		now.Add(10*time.Minute).Unix(), bindingID, friend, bindingID, token); err != nil {
		return false, false, fmt.Errorf("%w: %v", errFriendRefreshStorage, err)
	}
	return hasPet, true, nil
}
