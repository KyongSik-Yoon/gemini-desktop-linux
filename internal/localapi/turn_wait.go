package localapi

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

const (
	turnPollInterval     = 2 * time.Second
	slowTurnPollAfter    = time.Minute
	slowTurnPollInterval = 5 * time.Second
	// 서버가 시작한 턴은 글 없이 끝났다고 했다가 몇 초 뒤 다시 도는 때가 있어, 빈 답은 이만큼 그대로인지 본다.
	turnSettleDelay = 10 * time.Second
	turnIdleLimit   = time.Hour // 이만큼 아무것도 바뀌지 않으면 그만 지켜본다
	turnMissLimit   = 3         // 잇달아 이만큼 턴을 찾지 못하면 지워진 것으로 본다
)

// turnWaitTiming은 시험에서 기다리는 시간을 줄일 때만 채운다. 0이면 위의 값을 쓴다.
type turnWaitTiming struct {
	poll, settle, idle time.Duration
}

// streamLeftTurnRunning은 스트림이 오류 없이 닫혔지만 턴은 아직 끝나지 않았을 수 있는지 알려 준다.
//
// 서버는 30초쯤 새 소식이 없으면 PC 명령을 기다리는 중이어도 스트림을 정상 종료(end_of_data, grpc-status 0)로 닫는다.
// 정말 끝난 턴은 묻고 멈춘 턴까지 모두 COMPLETE로 끝나므로, 그 표시를 받지 못했으면 저장된 턴에 물어야 한다.
func streamLeftTurnRunning(final *proto.ChatStreamChunk) bool {
	return final.CompletenessState != proto.CompletenessComplete && !final.AwaitingInput &&
		final.ConversationID != "" && final.RequestID != ""
}

// turnEnded는 저장된 턴이 더 진행되지 않는 것이 확실한지 알려 준다.
func turnEnded(t proto.ConversationTurn) bool {
	if t.Aborted || t.AwaitingInput {
		return true
	}
	return t.CompletenessState == proto.CompletenessComplete &&
		(strings.TrimSpace(t.ModelText) != "" || len(t.Artifacts) > 0 || len(t.GeneratedImages) > 0 ||
			len(t.ActionCards) > 0 || t.FollowUp != nil || t.Elicitations != nil)
}

// waitTurnEnd는 스트림이 먼저 닫힌 턴이 끝날 때까지 저장된 턴을 되풀이해 읽고, 끝난 답을 돌려준다.
// 질문을 다시 보내지 않는다. 그사이 바뀐 상태는 onProgress로 알린다. ctx가 끝나거나 끝을 알 수 없으면 아는 데까지 돌려준다.
func (s *Server) waitTurnEnd(ctx context.Context, final *proto.ChatStreamChunk, onProgress func(proto.ChatStreamChunk) error) *proto.ChatStreamChunk {
	settle, idle := s.turnWait.settle, s.turnWait.idle
	if settle <= 0 {
		settle = turnSettleDelay
	}
	if idle <= 0 {
		idle = turnIdleLimit
	}
	convID, reqID := final.ConversationID, final.RequestID
	latest := final
	var seen proto.ConversationTurn
	startedAt := time.Now()
	changedAt := startedAt
	missed := 0
	for {
		res, err := s.robinCli.ListConversationTurns(ctx, convID, 5, "")
		if ctx.Err() != nil {
			return latest
		}
		var turn proto.ConversationTurn
		found := false
		if err == nil && res != nil {
			turn, found = findRecoveredTurn(res.Turns, reqID, "")
		}
		switch {
		case found:
			missed = 0
			changed := !reflect.DeepEqual(turn, seen)
			if changed {
				seen, changedAt = turn, time.Now()
				latest = mergeRecoveredTurn(final, convID, turn)
			}
			if turnEnded(turn) || (turn.CompletenessState != proto.CompletenessPartial && time.Since(changedAt) >= settle) {
				return latest
			}
			if changed {
				progress := *latest
				progress.Type, progress.TreeCompleted = "data", false
				if err := onProgress(progress); err != nil {
					return latest
				}
			}
		case err == nil || robin.IsPermanentError(err):
			if missed++; missed >= turnMissLimit {
				fmt.Printf("[localapi] 도는 턴을 더 찾을 수 없어 그만 지켜봄 (conv=%s, err=%v)\n", convID, err)
				return latest
			}
		}
		if time.Since(changedAt) >= idle {
			fmt.Printf("[localapi] 턴이 %v 동안 그대로여서 그만 지켜봄 (conv=%s)\n", idle, convID)
			return latest
		}
		select {
		case <-ctx.Done():
			return latest
		case <-time.After(s.turnPollDelay(time.Since(startedAt))):
		}
	}
}

func (s *Server) turnPollDelay(elapsed time.Duration) time.Duration {
	switch {
	case s.turnWait.poll > 0:
		return s.turnWait.poll
	case elapsed > slowTurnPollAfter:
		return slowTurnPollInterval
	default:
		return turnPollInterval
	}
}
