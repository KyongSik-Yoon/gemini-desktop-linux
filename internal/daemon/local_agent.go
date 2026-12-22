package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

const (
	defaultLocalAgentPollInterval = 2 * time.Second
	defaultLocalAgentSettleDelay  = 2 * time.Second
)

func (d *Daemon) setSubagentRecorder(fn func(parentConvID, childConvID, title string)) {
	d.subagentRecorderMu.Lock()
	d.subagentRecorder = fn
	d.subagentRecorderMu.Unlock()
}

func (d *Daemon) setSubagentChecker(fn func(convID string) bool) {
	d.subagentRecorderMu.Lock()
	d.subagentChecker = fn
	d.subagentRecorderMu.Unlock()
	if d.executor != nil {
		d.executor.SetDelegatedSessionChecker(fn)
	}
}

func (d *Daemon) recordSubagent(parentConvID, childConvID, title string) {
	d.subagentRecorderMu.RLock()
	fn := d.subagentRecorder
	d.subagentRecorderMu.RUnlock()
	if fn != nil {
		fn(parentConvID, childConvID, title)
	}
}

func (d *Daemon) isKnownSubagent(convID string) bool {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return false
	}
	if d.executor != nil && d.executor.IsDelegatedSession(convID) {
		return true
	}
	d.subagentRecorderMu.RLock()
	checker := d.subagentChecker
	d.subagentRecorderMu.RUnlock()
	return checker != nil && checker(convID)
}

func (d *Daemon) doStreamQuery(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
	if d.streamQueryFn != nil {
		return d.streamQueryFn(ctx, params, onChunk)
	}
	if d.robinCli == nil {
		return nil, fmt.Errorf("robin client is unavailable")
	}
	return d.robinCli.StreamQuery(ctx, params, onChunk)
}

func (d *Daemon) doListConversationTurns(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error) {
	if d.listTurnsFn != nil {
		return d.listTurnsFn(ctx, conversationID, pageSize, pageToken)
	}
	if d.robinCli == nil {
		return nil, fmt.Errorf("robin client is unavailable")
	}
	return d.robinCli.ListConversationTurns(ctx, conversationID, pageSize, pageToken)
}

func isLocalAgentStreamEOF(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "eof") || strings.Contains(low, "stream terminated") || strings.Contains(low, "internal_error")
}

func (d *Daemon) recoverLocalAgentTurn(ctx context.Context, convID, parentReqID, initialText, initialStatus string) (tools.LocalAgentResult, error) {
	pollInterval := d.localAgentPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultLocalAgentPollInterval
	}
	settleDelay := d.localAgentSettleDelay
	if settleDelay == 0 {
		settleDelay = defaultLocalAgentSettleDelay
	} else if settleDelay < 0 {
		settleDelay = 0
	}

	lastText := initialText
	lastStatus := initialStatus
	var textStableSince time.Time

	for {
		turns, err := d.doListConversationTurns(ctx, convID, 1, "")
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return tools.LocalAgentResult{
					ConversationID: convID,
					Text:           lastText,
					StatusText:     lastStatus,
					TimedOut:       true,
					StillRunning:   true,
				}, nil
			}
			if ctx.Err() != nil {
				return tools.LocalAgentResult{}, ctx.Err()
			}
			if robin.IsPermanentError(err) {
				return tools.LocalAgentResult{}, err
			}
		} else if turns != nil && len(turns.Turns) > 0 {
			turn := turns.Turns[0]
			if parentReqID == "" || turn.RequestID != parentReqID {
				if st := strings.TrimSpace(turn.StatusText); st != "" {
					lastStatus = st
				}
				if turn.Aborted {
					return tools.LocalAgentResult{}, fmt.Errorf("local agent turn aborted (conversation_id=%s)", convID)
				}
				if strings.TrimSpace(turn.ModelText) != "" {
					switch turn.CompletenessState {
					case proto.CompletenessComplete:
						return tools.LocalAgentResult{
							ConversationID: convID,
							Text:           turn.ModelText,
							StatusText:     lastStatus,
						}, nil
					case proto.CompletenessPartial:
						lastText = turn.ModelText
						textStableSince = time.Time{}
					default:
						if turn.ModelText != lastText || textStableSince.IsZero() {
							lastText = turn.ModelText
							textStableSince = time.Now()
							if settleDelay == 0 {
								return tools.LocalAgentResult{
									ConversationID: convID,
									Text:           turn.ModelText,
									StatusText:     lastStatus,
								}, nil
							}
						} else if time.Since(textStableSince) >= settleDelay {
							return tools.LocalAgentResult{
								ConversationID: convID,
								Text:           turn.ModelText,
								StatusText:     lastStatus,
							}, nil
						}
					}
				}
			}
		}

		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return tools.LocalAgentResult{
					ConversationID: convID,
					Text:           lastText,
					StatusText:     lastStatus,
					TimedOut:       true,
					StillRunning:   true,
				}, nil
			}
			return tools.LocalAgentResult{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func (d *Daemon) runLocalAgentTask(ctx context.Context, req tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
	d.cfgMu.RLock()
	remoteEnabled := d.cfg.IsRemoteEnabled()
	deviceID := strings.TrimSpace(d.cfg.DeviceID)
	deviceName := d.cfg.DeviceName
	d.cfgMu.RUnlock()

	if !remoteEnabled {
		return tools.LocalAgentResult{}, fmt.Errorf("remote control is disabled")
	}
	if deviceID == "" {
		return tools.LocalAgentResult{}, fmt.Errorf("device id is not configured")
	}
	if d.robinCli == nil && d.streamQueryFn == nil && d.listTurnsFn == nil {
		return tools.LocalAgentResult{}, fmt.Errorf("robin client is unavailable")
	}
	convID := strings.TrimSpace(req.ConversationID)
	prompt := strings.TrimSpace(req.Prompt)
	if convID != "" && !d.isKnownSubagent(convID) {
		return tools.LocalAgentResult{}, fmt.Errorf("conversation_id %q is not a known delegated subagent session", convID)
	}
	proactiveStarted := false
	recordedConvID := ""
	lastConvID := convID
	lastText := ""
	var lastState int32
	lastStatusText := ""
	attachChild := func(cid string) {
		cid = strings.TrimSpace(cid)
		if cid == "" {
			return
		}
		lastConvID = cid
		if d.executor != nil {
			d.executor.MarkDelegatedSession(cid)
		}
		if !proactiveStarted {
			proactiveStarted = true
			d.EnsureProactiveSession(cid)
		}
		if recordedConvID != cid {
			recordedConvID = cid
			d.recordSubagent(req.ParentSessionID, cid, req.Title)
		}
	}
	if convID != "" {
		attachChild(convID)
		if prompt == "" {
			return d.recoverLocalAgentTurn(ctx, convID, "", "", "")
		}
	}
	params := proto.ChatQueryParams{
		ConversationID:       convID,
		Text:                 prompt,
		AgentTask:            true,
		TargetDeviceID:       deviceID,
		TargetDeviceName:     deviceName,
		TargetIsLocalSession: true,
	}
	if convID != "" {
		if turns, err := d.doListConversationTurns(ctx, convID, 1, ""); err == nil && turns != nil && len(turns.Turns) > 0 {
			params.ParentRequestID = turns.Turns[0].RequestID
			params.ParentResponseID = turns.Turns[0].ResponseID
		}
	}
	final, err := d.doStreamQuery(ctx, params, func(chunk proto.ChatStreamChunk) error {
		attachChild(chunk.ConversationID)
		if chunk.Text != "" {
			lastText = chunk.Text
		}
		if chunk.CompletenessState != 0 {
			lastState = chunk.CompletenessState
		}
		if chunk.StatusText != "" {
			lastStatusText = chunk.StatusText
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && lastConvID != "" {
			return tools.LocalAgentResult{
				ConversationID: lastConvID,
				Text:           lastText,
				StatusText:     lastStatusText,
				TimedOut:       true,
				StillRunning:   true,
			}, nil
		}
		if isLocalAgentStreamEOF(err) && lastConvID != "" && ctx.Err() == nil {
			return d.recoverLocalAgentTurn(ctx, lastConvID, params.ParentRequestID, lastText, lastStatusText)
		}
		return tools.LocalAgentResult{}, err
	}
	if final != nil {
		attachChild(final.ConversationID)
		if final.Text != "" {
			lastText = final.Text
		}
		if final.CompletenessState != 0 {
			lastState = final.CompletenessState
		}
		if final.StatusText != "" {
			lastStatusText = final.StatusText
		}
	}
	incomplete := strings.TrimSpace(lastText) == "" || lastState == proto.CompletenessPartial
	if incomplete && lastConvID != "" {
		if ctx.Err() != nil {
			return tools.LocalAgentResult{
				ConversationID: lastConvID,
				Text:           lastText,
				StatusText:     lastStatusText,
				TimedOut:       errors.Is(ctx.Err(), context.DeadlineExceeded),
				StillRunning:   true,
			}, nil
		}
		return d.recoverLocalAgentTurn(ctx, lastConvID, params.ParentRequestID, lastText, lastStatusText)
	}
	return tools.LocalAgentResult{
		ConversationID: lastConvID,
		Text:           lastText,
		StatusText:     lastStatusText,
	}, nil
}
