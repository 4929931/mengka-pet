package mokant

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"qq-pet/backend/internal/taskgroups"
)

type petReadKey struct {
	self     int64
	route    *Client
	protocol int64
	core     bool
	epoch    uint64
	action   string
	request  [32]byte
}
type petReadCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	raw     json.RawMessage
	err     error
}

func shareablePetRead(action string) bool {
	switch action {
	case "qqpet_get_user_pet", "qqpet_get_pet_status", "qqpet_get_pet_story_status",
		"qqpet_get_numeric_metrics", "qqpet_get_other_user_pet":
		return true
	}
	return false
}

// No completed-response TTL. Core cannot join a leader awaiting background
// admission. A cancelling waiter never cancels another caller's request.
func (c *Client) sharedPetRead(ctx context.Context, action string, selfID int64, route *Client, request map[string]any, run func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.inPetStateFlow(ctx, selfID) {
		return run(ctx)
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	key := petReadKey{self: selfID, route: route, protocol: selfIDToInt64(request["protocol_id"]),
		core: taskgroups.GroupOf(ctx) == taskgroups.Core, action: action, request: sha256.Sum256(encoded)}
	c.petReadMu.Lock()
	if c.petReadCalls == nil {
		c.petReadCalls = make(map[petReadKey]*petReadCall)
	}
	key.epoch = c.petReadEpoch[selfID]
	call := c.petReadCalls[key]
	joined := call != nil
	if call == nil {
		budget := DefaultActionTimeout
		if override, ok := ctx.Value(actionTimeoutKey{}).(time.Duration); ok && override > 0 {
			budget = override
		}
		operation, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
		call = &petReadCall{done: make(chan struct{}), cancel: cancel}
		c.petReadCalls[key] = call
		go func() {
			raw, err := func() (raw json.RawMessage, err error) {
				defer func() {
					if value := recover(); value != nil {
						// Do not expose panic values, which can contain credentials.
						err = fmt.Errorf("shared pet read panic (%T)", value)
					}
				}()
				return run(operation)
			}()
			cancel()
			c.petReadMu.Lock()
			call.raw = append(json.RawMessage(nil), raw...)
			call.err = err
			if c.petReadCalls[key] == call {
				delete(c.petReadCalls, key)
			}
			close(call.done)
			c.petReadMu.Unlock()
		}()
	}
	call.waiters++
	c.petReadMu.Unlock()
	started := time.Now()
	defer func() {
		if joined {
			taskgroups.RecordResource(ctx, "shared_read_wait", time.Since(started))
		}
		c.petReadMu.Lock()
		call.waiters--
		if call.waiters == 0 {
			if c.petReadCalls[key] == call {
				delete(c.petReadCalls, key)
			}
			call.cancel()
		}
		c.petReadMu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-call.done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return append(json.RawMessage(nil), call.raw...), call.err
	}
}

func (c *Client) invalidatePetReads(selfID int64) {
	c.petReadMu.Lock()
	if c.petReadEpoch == nil {
		c.petReadEpoch = make(map[int64]uint64)
	}
	c.petReadEpoch[selfID]++
	c.petReadMu.Unlock()
}

var (
	ErrPetActionRemoved     = errors.New("该 API 已移除，暂不支持调用")
	ErrPetAccountRestricted = errors.New("账号当前部分功能使用受限")
)

func (c *Client) rawPetAction(ctx context.Context, action string, params map[string]any) (json.RawMessage, error) {
	raw, err := c.RawAction(ctx, action, params)
	if err != nil {
		return nil, err
	}
	var frame struct {
		OK    *bool           `json:"ok"`
		Error string          `json:"error"`
		Code  json.RawMessage `json:"code"`
	}
	if json.Unmarshal(raw, &frame) == nil && frame.OK != nil && !*frame.OK {
		if string(frame.Code) == `"API_REMOVED"` || frame.Error == "API_REMOVED" || strings.Contains(frame.Error, "该 API 已移除") {
			return nil, ErrPetActionRemoved
		}
		if strings.Contains(frame.Error, ErrPetAccountRestricted.Error()) {
			return nil, fmt.Errorf("%w (action=%s, operation=%v, protocol_id=%v, code=%s): %s",
				ErrPetAccountRestricted, action, params["operation"], params["protocol_id"], frame.Code, frame.Error)
		}
		return nil, fmt.Errorf("操作失败: %s", frame.Error)
	}
	return raw, nil
}
