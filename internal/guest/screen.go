package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// TriState represents a boolean guest field that may be absent or unconfirmed.
type TriState string

const (
	TriUnknown TriState = "unknown"
	TriTrue    TriState = "true"
	TriFalse   TriState = "false"
)

func triStateFromBool(v *bool) TriState {
	if v == nil {
		return TriUnknown
	}
	if *v {
		return TriTrue
	}
	return TriFalse
}

func triStateFromInvertedBool(v *bool) TriState {
	if v == nil {
		return TriUnknown
	}
	if *v {
		return TriFalse
	}
	return TriTrue
}

// UnlockFailureKind classifies ordinary and resume unlock outcomes so callers
// can distinguish confirmed guest states from rejected or uncertain replies.
type UnlockFailureKind string

const (
	UnlockFailureNone          UnlockFailureKind = ""
	UnlockFailureStillLocked   UnlockFailureKind = "still_locked"
	UnlockFailureScreenOff     UnlockFailureKind = "screen_off"
	UnlockFailureFieldsMissing UnlockFailureKind = "fields_missing"
	UnlockFailureRejected      UnlockFailureKind = "rejected"
	UnlockFailureTimeout       UnlockFailureKind = "timeout"
	UnlockFailureReplyLost     UnlockFailureKind = "reply_lost"
)

// UnlockError wraps an unlock failure with its classified kind and optional
// non-sensitive tri-state observations.
type UnlockError struct {
	Kind           UnlockFailureKind
	Message        string
	Awake          TriState
	Locked         TriState
	Permanent      bool
	InFlightActive bool
	Err            error
}

func (e *UnlockError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" && e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Err)
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return string(e.Kind)
}

func (e *UnlockError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ClassifyUnlockError extracts the structured UnlockFailureKind from an error.
func ClassifyUnlockError(err error) UnlockFailureKind {
	if err == nil {
		return UnlockFailureNone
	}
	var ue *UnlockError
	if errors.As(err, &ue) && ue.Kind != UnlockFailureNone {
		return ue.Kind
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return UnlockFailureTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return UnlockFailureTimeout
	}
	var rej *RPCRejection
	if errors.As(err, &rej) {
		return UnlockFailureRejected
	}
	return UnlockFailureReplyLost
}

// UnlockResult reports the minimal non-sensitive state observed during unlock.
// Legacy guests returning only "locked" yield Awake=TriUnknown and
// AwakeConfirmed=false; an unknown awake state is never reported as confirmed.
type UnlockResult struct {
	Locked         *bool    `json:"locked,omitempty"`
	Awake          TriState `json:"awake"`
	AwakeConfirmed bool     `json:"awake_confirmed"`
	LegacyReply    bool     `json:"legacy_reply,omitempty"`
}

// ScreenStatus holds only minimal boolean/tri-state facts derived from
// device.screen. Raw payloads, snapshots, and sensitive guest metadata are
// never retained or persisted.
type ScreenStatus struct {
	Locked                 TriState `json:"locked"`
	Awake                  TriState `json:"awake"`
	OrientationAvailable   bool     `json:"orientation_available"`
	OrientationUnavailable bool     `json:"orientation_unavailable"`
	LockStateConfirmed     bool     `json:"lock_state_confirmed"`
	AwakeConfirmed         bool     `json:"awake_confirmed"`
	StateConfirmed         bool     `json:"state_confirmed"`
	// AllowPowerPress is true ONLY when Awake is explicitly confirmed as
	// TriFalse with no field contradictions. Unconfirmed states or missing
	// orientation must never trigger a blind power button press.
	AllowPowerPress bool `json:"allow_power_press"`
	LegacyReply     bool `json:"legacy_reply,omitempty"`
}

type unlockFlight struct {
	done           chan struct{}
	result         UnlockResult
	err            error
	requireAwake   bool
	uncertainReply bool
}

var (
	unlockFlightsMu sync.Mutex
	unlockFlights   = map[*Client]*unlockFlight{}
)

func acquireUnlockFlight(ctx context.Context, c *Client, requireAwake bool) (*unlockFlight, *unlockFlight, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	unlockFlightsMu.Lock()
	if existing := unlockFlights[c]; existing != nil {
		unlockFlightsMu.Unlock()
		return nil, existing, nil
	}
	flight := &unlockFlight{
		done:         make(chan struct{}),
		requireAwake: requireAwake,
	}
	unlockFlights[c] = flight
	unlockFlightsMu.Unlock()
	return flight, nil, nil
}

func finishUnlockFlight(c *Client, flight *unlockFlight, res UnlockResult, err error, uncertain bool) {
	unlockFlightsMu.Lock()
	flight.result = res
	flight.err = err
	flight.uncertainReply = uncertain
	if unlockFlights[c] == flight {
		delete(unlockFlights, c)
	}
	close(flight.done)
	unlockFlightsMu.Unlock()
}

// ParseScreenStatus decodes only lock, awake, and orientation availability
// indicators from a device.screen or screen.unlock result object.
// Orientation unavailability is tracked separately and never inferred as
// screen-off or used to authorize a blind power button press.
func ParseScreenStatus(raw json.RawMessage) (ScreenStatus, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return ScreenStatus{Locked: TriUnknown, Awake: TriUnknown}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体屏幕状态响应不是有效 JSON 对象",
			Awake:   TriUnknown,
			Locked:  TriUnknown,
			Err:     err,
		}
	}

	readOptionalBool := func(key string) (*bool, bool, error) {
		val, present := fields[key]
		if !present {
			return nil, false, nil
		}
		trimmed := strings.TrimSpace(string(val))
		if trimmed == "null" {
			return nil, true, nil
		}
		var b bool
		if err := json.Unmarshal(val, &b); err != nil {
			return nil, true, fmt.Errorf("字段 %s 不是布尔值", key)
		}
		return &b, true, nil
	}

	lockedVal, _, err := readOptionalBool("locked")
	if err != nil {
		return ScreenStatus{Locked: TriUnknown, Awake: TriUnknown}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体锁屏字段格式无效",
			Awake:   TriUnknown,
			Locked:  TriUnknown,
			Err:     err,
		}
	}
	screenLockedVal, _, err := readOptionalBool("screen_locked")
	if err != nil {
		return ScreenStatus{Locked: TriUnknown, Awake: TriUnknown}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体锁屏字段格式无效",
			Awake:   TriUnknown,
			Locked:  TriUnknown,
			Err:     err,
		}
	}
	unlockedVal, _, err := readOptionalBool("unlocked")
	if err != nil {
		return ScreenStatus{Locked: TriUnknown, Awake: TriUnknown}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体解锁字段格式无效",
			Awake:   TriUnknown,
			Locked:  TriUnknown,
			Err:     err,
		}
	}

	locked := mergeTriState(
		triStateFromBool(lockedVal),
		triStateFromBool(screenLockedVal),
		triStateFromInvertedBool(unlockedVal),
	)

	screenOffVal, _, err := readOptionalBool("screen_off")
	if err != nil {
		return ScreenStatus{Locked: locked, Awake: TriUnknown}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体亮屏字段格式无效",
			Awake:   TriUnknown,
			Locked:  locked,
			Err:     err,
		}
	}
	awakeVal, _, err := readOptionalBool("awake")
	if err != nil {
		return ScreenStatus{Locked: locked, Awake: TriUnknown}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体亮屏字段格式无效",
			Awake:   TriUnknown,
			Locked:  locked,
			Err:     err,
		}
	}
	screenOnVal, _, err := readOptionalBool("screen_on")
	if err != nil {
		return ScreenStatus{Locked: locked, Awake: TriUnknown}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体亮屏字段格式无效",
			Awake:   TriUnknown,
			Locked:  locked,
			Err:     err,
		}
	}
	displayOnVal, _, err := readOptionalBool("display_on")
	if err != nil {
		return ScreenStatus{Locked: locked, Awake: TriUnknown}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体亮屏字段格式无效",
			Awake:   TriUnknown,
			Locked:  locked,
			Err:     err,
		}
	}

	awake := mergeTriState(
		triStateFromInvertedBool(screenOffVal),
		triStateFromBool(awakeVal),
		triStateFromBool(screenOnVal),
		triStateFromBool(displayOnVal),
	)

	orientAvail, orientUnavail := parseOrientationAvailability(fields)

	status := ScreenStatus{
		Locked:                 locked,
		Awake:                  awake,
		OrientationAvailable:   orientAvail,
		OrientationUnavailable: orientUnavail,
		LockStateConfirmed:     locked != TriUnknown,
		AwakeConfirmed:         awake == TriTrue,
		StateConfirmed:         locked != TriUnknown && awake != TriUnknown,
		// Only explicitly confirmed screen-off permits a power wake press.
		// Missing or conflicting fields or orientation_unavailable never allow it.
		AllowPowerPress: awake == TriFalse,
		LegacyReply:     locked != TriUnknown && awake == TriUnknown,
	}
	return status, nil
}

// mergeTriState reconciles equivalent boolean fields; conflicting non-unknown
// values collapse to TriUnknown so ambiguous state is never trusted.
func mergeTriState(values ...TriState) TriState {
	out := TriUnknown
	for _, v := range values {
		if v == TriUnknown {
			continue
		}
		if out == TriUnknown {
			out = v
		} else if out != v {
			return TriUnknown
		}
	}
	return out
}

func parseOrientationAvailability(fields map[string]json.RawMessage) (available bool, unavailable bool) {
	if raw, ok := fields["orientation_unavailable"]; ok {
		var b bool
		if json.Unmarshal(raw, &b) == nil {
			if b {
				return false, true
			}
			available = true
		}
	}
	if raw, ok := fields["orientation_available"]; ok {
		var b bool
		if json.Unmarshal(raw, &b) == nil {
			if b {
				return true, false
			}
			return false, true
		}
	}
	if raw, ok := fields["orientation"]; ok {
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || trimmed == "null" {
			return available, true
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			norm := strings.ToLower(strings.TrimSpace(s))
			if norm == "" || norm == "unknown" || norm == "unavailable" || norm == "none" {
				return false, true
			}
			return true, false
		}
		var n int
		if json.Unmarshal(raw, &n) == nil {
			if n <= 0 {
				return false, true
			}
			return true, false
		}
	}
	return available, unavailable
}

// InspectScreen queries device.screen read-only and returns minimal boolean/
// tri-state status without persisting snapshots or sensitive guest fields.
func (c *Client) InspectScreen(ctx context.Context) (ScreenStatus, error) {
	if err := ctx.Err(); err != nil {
		return ScreenStatus{Locked: TriUnknown, Awake: TriUnknown}, err
	}
	response, err := c.RPC(ctx, "device.screen", map[string]any{})
	if err != nil {
		return ScreenStatus{Locked: TriUnknown, Awake: TriUnknown}, classifyRPCError("device.screen", err)
	}
	return ParseScreenStatus(response)
}

func classifyRPCError(method string, err error) *UnlockError {
	if err == nil {
		return nil
	}
	var ue *UnlockError
	if errors.As(err, &ue) {
		return ue
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &UnlockError{
			Kind:    UnlockFailureTimeout,
			Message: fmt.Sprintf("%s 等待客体回执超时", method),
			Awake:   TriUnknown,
			Locked:  TriUnknown,
			Err:     err,
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &UnlockError{
			Kind:    UnlockFailureTimeout,
			Message: fmt.Sprintf("%s 传输超时", method),
			Awake:   TriUnknown,
			Locked:  TriUnknown,
			Err:     err,
		}
	}
	var rej *RPCRejection
	if errors.As(err, &rej) {
		return &UnlockError{
			Kind:      UnlockFailureRejected,
			Message:   fmt.Sprintf("客体拒绝 %s", method),
			Awake:     TriUnknown,
			Locked:    TriUnknown,
			Permanent: isPermanentRejection(rej.Code, rej.Message),
			Err:       err,
		}
	}
	// Legacy error envelopes without an RPC id are formatted by Client.RPC as
	// "<method> 失败：<json>". They are explicit guest error replies, not lost replies.
	if strings.HasPrefix(err.Error(), method+" 失败：") {
		return &UnlockError{
			Kind:      UnlockFailureRejected,
			Message:   fmt.Sprintf("客体拒绝 %s", method),
			Awake:     TriUnknown,
			Locked:    TriUnknown,
			Permanent: isPermanentRejection("", err.Error()),
			Err:       err,
		}
	}
	return &UnlockError{
		Kind:    UnlockFailureReplyLost,
		Message: fmt.Sprintf("%s 回执丢失或无法匹配请求", method),
		Awake:   TriUnknown,
		Locked:  TriUnknown,
		Err:     err,
	}
}

// isPermanentRejection identifies explicit guest refusals that must not be
// retried or bypassed (such as passcode/authentication locks or unsupported RPCs).
func isPermanentRejection(code, message string) bool {
	combined := strings.ToLower(code + " " + message)
	for _, token := range []string{
		"passcode",
		"password",
		"pin_required",
		"pin required",
		"auth_required",
		"authentication",
		"biometric",
		"touchid",
		"faceid",
		"forbidden",
		"permission_denied",
		"unsupported",
		"not_supported",
		"method_not_found",
		"unknown_method",
	} {
		if strings.Contains(combined, token) {
			return true
		}
	}
	return false
}

func evaluateUnlockPayload(response json.RawMessage, requireAwake bool) (UnlockResult, *UnlockError) {
	status, err := ParseScreenStatus(response)
	if err != nil {
		var ue *UnlockError
		if errors.As(err, &ue) {
			return UnlockResult{Awake: TriUnknown}, ue
		}
		return UnlockResult{Awake: TriUnknown}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体解锁响应格式无效",
			Awake:   TriUnknown,
			Locked:  TriUnknown,
			Err:     err,
		}
	}
	if status.Locked == TriUnknown {
		return UnlockResult{Awake: status.Awake, AwakeConfirmed: status.AwakeConfirmed}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "guest unlock response omitted the lock state",
			Awake:   status.Awake,
			Locked:  TriUnknown,
		}
	}
	lockedBool := status.Locked == TriTrue
	res := UnlockResult{
		Locked:         &lockedBool,
		Awake:          status.Awake,
		AwakeConfirmed: status.AwakeConfirmed,
		LegacyReply:    status.LegacyReply,
	}
	if status.Awake == TriFalse {
		return res, &UnlockError{
			Kind:    UnlockFailureScreenOff,
			Message: "客体报告屏幕未亮",
			Awake:   status.Awake,
			Locked:  status.Locked,
		}
	}
	if lockedBool {
		return res, &UnlockError{
			Kind:    UnlockFailureStillLocked,
			Message: "guest screen remains locked",
			Awake:   status.Awake,
			Locked:  status.Locked,
		}
	}
	if requireAwake && !status.AwakeConfirmed {
		return res, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体未确认屏幕已亮（缺少亮屏字段）",
			Awake:   status.Awake,
			Locked:  status.Locked,
		}
	}
	return res, nil
}

// UnlockScreenOnce asks a resumed phone to wake and dismiss its lock screen.
// An ambiguous reply must not trigger a second gesture or a false confirmation.
func (c *Client) UnlockScreenOnce(ctx context.Context) error {
	_, err := c.UnlockScreenOnceWithResult(ctx)
	return err
}

// UnlockScreenOnceWithResult performs a single non-reentrant resume unlock
// request requiring explicit unlocked + awake confirmation.
func (c *Client) UnlockScreenOnceWithResult(ctx context.Context) (UnlockResult, error) {
	flight, existing, err := acquireUnlockFlight(ctx, c, true)
	if err != nil {
		return UnlockResult{Awake: TriUnknown}, err
	}
	if existing != nil {
		// Wait for the active guest unlock flight instead of sending a duplicate Home.
		select {
		case <-ctx.Done():
			kind := UnlockFailureTimeout
			if errors.Is(ctx.Err(), context.Canceled) {
				return UnlockResult{Awake: TriUnknown}, ctx.Err()
			}
			return UnlockResult{Awake: TriUnknown}, &UnlockError{
				Kind:           kind,
				Message:        "前一解锁请求仍在客体执行，已避免重复发送 Home",
				Awake:          TriUnknown,
				Locked:         TriUnknown,
				InFlightActive: true,
				Err:            ctx.Err(),
			}
		case <-existing.done:
			if existing.err == nil && existing.result.AwakeConfirmed {
				return existing.result, ctx.Err()
			}
			if existing.uncertainReply {
				// Previous unlock reply was uncertain; observe read-only instead of re-sending Home.
				status, inspectErr := c.InspectScreen(ctx)
				if inspectErr != nil {
					return UnlockResult{Awake: TriUnknown}, inspectErr
				}
				return screenStatusToUnlockResult(status, true)
			}
			if existing.err != nil {
				return existing.result, existing.err
			}
			// Existing flight succeeded only with a legacy reply (awake unknown);
			// verify awake state read-only without dispatching a second Home.
			status, inspectErr := c.InspectScreen(ctx)
			if inspectErr != nil {
				return existing.result, inspectErr
			}
			return screenStatusToUnlockResult(status, true)
		}
	}

	var (
		res       UnlockResult
		outErr    error
		uncertain bool
	)
	defer func() {
		finishUnlockFlight(c, flight, res, outErr, uncertain)
	}()

	response, rpcErr := c.RPC(ctx, "screen.unlock", map[string]int{"timeout_ms": 4000})
	if rpcErr != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			outErr = ctx.Err()
			return UnlockResult{Awake: TriUnknown}, outErr
		}
		ue := classifyRPCError("screen.unlock", rpcErr)
		uncertain = ue.Kind == UnlockFailureReplyLost || ue.Kind == UnlockFailureTimeout
		outErr = ue
		return UnlockResult{Awake: TriUnknown}, outErr
	}
	res, ue := evaluateUnlockPayload(response, true)
	if ue != nil {
		outErr = ue
		return res, outErr
	}
	if err := ctx.Err(); err != nil {
		outErr = err
		return res, outErr
	}
	return res, nil
}

func screenStatusToUnlockResult(status ScreenStatus, requireAwake bool) (UnlockResult, error) {
	if status.Locked == TriUnknown {
		return UnlockResult{Awake: status.Awake, AwakeConfirmed: status.AwakeConfirmed}, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体屏幕状态缺少锁定字段",
			Awake:   status.Awake,
			Locked:  TriUnknown,
		}
	}
	lockedBool := status.Locked == TriTrue
	res := UnlockResult{
		Locked:         &lockedBool,
		Awake:          status.Awake,
		AwakeConfirmed: status.AwakeConfirmed,
		LegacyReply:    status.LegacyReply,
	}
	if status.Awake == TriFalse {
		return res, &UnlockError{
			Kind:    UnlockFailureScreenOff,
			Message: "客体报告屏幕未亮",
			Awake:   status.Awake,
			Locked:  status.Locked,
		}
	}
	if lockedBool {
		return res, &UnlockError{
			Kind:    UnlockFailureStillLocked,
			Message: "客体仍处于锁屏状态",
			Awake:   status.Awake,
			Locked:  status.Locked,
		}
	}
	if requireAwake && !status.AwakeConfirmed {
		return res, &UnlockError{
			Kind:    UnlockFailureFieldsMissing,
			Message: "客体未确认屏幕已亮（缺少亮屏字段）",
			Awake:   status.Awake,
			Locked:  status.Locked,
		}
	}
	return res, nil
}

// UnlockScreen waits for the guest to confirm that its Lock Screen is gone.
// Cold boot can accept the gesture before SpringBoard finishes dismissing it.
func (c *Client) UnlockScreen(ctx context.Context) error {
	_, err := c.UnlockScreenWithResult(ctx)
	return err
}

// UnlockScreenWithResult waits under one shared deadline for confirmed unlock.
// It serializes against any in-flight unlock on the same client, stops
// immediately on cancellation or passcode/permanent rejection, and switches to
// read-only device.screen observation after an uncertain reply or timeout so it
// never blindly dispatches duplicate Home gestures.
func (c *Client) UnlockScreenWithResult(ctx context.Context) (UnlockResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	// Wait for any prior in-flight unlock on this client under the same deadline.
	var flight *unlockFlight
	priorUncertain := false
	for {
		var existing *unlockFlight
		var err error
		flight, existing, err = acquireUnlockFlight(ctx, c, false)
		if err != nil {
			return UnlockResult{Awake: TriUnknown}, err
		}
		if existing == nil {
			break
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.Canceled) {
				return UnlockResult{Awake: TriUnknown}, ctx.Err()
			}
			return UnlockResult{Awake: TriUnknown}, &UnlockError{
				Kind:           UnlockFailureTimeout,
				Message:        "等待前一客体解锁请求完成超时",
				Awake:          TriUnknown,
				Locked:         TriUnknown,
				InFlightActive: true,
				Err:            ctx.Err(),
			}
		case <-existing.done:
			if existing.err == nil {
				return existing.result, nil
			}
			if existing.uncertainReply {
				// Avoid immediately re-sending Home when the previous flight ended
				// with an uncertain reply; acquire ownership and observe read-only.
				priorUncertain = true
				continue
			}
		}
	}

	var (
		finalRes       UnlockResult
		finalErr       error
		uncertainState = priorUncertain
	)
	defer func() {
		finishUnlockFlight(c, flight, finalRes, finalErr, uncertainState)
	}()

	// 锁屏退出通常早于下一次固定轮询。短暂未就绪时快速确认，
	// 持续启动失败才逐步退回原间隔，避免长时间高频调用。
	delay := 250 * time.Millisecond
	observeOnly := priorUncertain
	var lastErr error

	for {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.Canceled) {
				finalErr = err
				return UnlockResult{Awake: TriUnknown}, finalErr
			}
			finalErr = deadlineUnlockError(ctx.Err(), lastErr)
			return UnlockResult{Awake: TriUnknown}, finalErr
		}

		if observeOnly {
			status, inspectErr := c.InspectScreen(ctx)
			if inspectErr == nil {
				res, ue := screenStatusToUnlockResult(status, false)
				if ue == nil {
					finalRes = res
					return finalRes, nil
				}
				// Read-only screen observation reported explicit state (still_locked
				// or screen_off); preserve the failure and keep observing until the
				// in-flight guest action finishes or deadline expires.
				lastErr = ue
			} else {
				if errors.Is(ctx.Err(), context.Canceled) {
					finalErr = ctx.Err()
					return UnlockResult{Awake: TriUnknown}, finalErr
				}
				var ue *UnlockError
				if errors.As(inspectErr, &ue) && ue.Permanent {
					// Guest does not support device.screen; do not resend Home on an
					// uncertain prior reply. Return the preserved uncertainty error.
					if lastErr != nil {
						finalErr = lastErr
					} else {
						finalErr = ue
					}
					return UnlockResult{Awake: TriUnknown}, finalErr
				}
				if lastErr == nil {
					lastErr = inspectErr
				}
			}
		} else {
			response, err := c.RPC(ctx, "screen.unlock", map[string]any{})
			if err == nil {
				res, ue := evaluateUnlockPayload(response, false)
				if ue == nil {
					finalRes = res
					return finalRes, nil
				}
				if ue.Kind == UnlockFailureFieldsMissing {
					finalRes = res
					finalErr = ue
					return finalRes, finalErr
				}
				lastErr = ue
			} else {
				if errors.Is(ctx.Err(), context.Canceled) {
					finalErr = ctx.Err()
					return UnlockResult{Awake: TriUnknown}, finalErr
				}
				ue := classifyRPCError("screen.unlock", err)
				if ue.Permanent {
					// Passcode/auth or unsupported rejection must stop immediately;
					// never retry or attempt to bypass passcode protection.
					finalErr = ue
					return UnlockResult{Awake: TriUnknown}, finalErr
				}
				lastErr = ue
				if ue.Kind == UnlockFailureReplyLost || ue.Kind == UnlockFailureTimeout {
					// Previous Home/unlock request may still be executing in the guest.
					// Switch to read-only device.screen observation instead of re-sending Home.
					uncertainState = true
					observeOnly = true
				}
			}
		}

		timer := time.NewTimer(delay)
		delay = min(2*delay, 5*time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.Canceled) {
				finalErr = ctx.Err()
				return UnlockResult{Awake: TriUnknown}, finalErr
			}
			finalErr = deadlineUnlockError(ctx.Err(), lastErr)
			return UnlockResult{Awake: TriUnknown}, finalErr
		case <-timer.C:
		}
	}
}

func deadlineUnlockError(ctxErr, lastErr error) *UnlockError {
	if lastErr == nil {
		return &UnlockError{
			Kind:    UnlockFailureTimeout,
			Message: "guest did not confirm screen unlock",
			Awake:   TriUnknown,
			Locked:  TriUnknown,
			Err:     ctxErr,
		}
	}
	return &UnlockError{
		Kind:    UnlockFailureTimeout,
		Message: "guest did not confirm screen unlock",
		Awake:   TriUnknown,
		Locked:  TriUnknown,
		Err:     errors.Join(ctxErr, lastErr),
	}
}
