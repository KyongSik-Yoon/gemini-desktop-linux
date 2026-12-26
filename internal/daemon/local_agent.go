package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sam/gemini-remote-linux/internal/localapi"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

const (
	defaultLocalAgentPollInterval = 2 * time.Second
	defaultLocalAgentSettleDelay  = 2 * time.Second
	// 1분이 넘게 걸리는 일은 조금 더 천천히 확인한다.
	slowLocalAgentPollInterval = 5 * time.Second
	slowLocalAgentPollAfter    = time.Minute
	// 방금 만든 대화는 몇 초 동안 "없음"으로 답한다. 그동안만 다시 물어본다.
	newLocalAgentChatGrace = 5 * time.Second
	maxLocalAgentRun       = time.Hour
	localAgentStopTimeout  = 15 * time.Second
	finishedTurnTries      = 3
	finishedTurnPageSize   = 5 // 묻는 사이에 시작된 새 턴 뒤에서도 끝난 턴을 찾을 만큼
)

var (
	errLocalAgentStopped = errors.New("this worker was stopped by the user")
	errLocalAgentSilent  = errors.New("the worker ended without an answer, so its task may not be done; check before you delegate it again")
)

// localAgentRun은 로컬 도우미에게 맡긴 일 하나다.
//
// 부모의 호출은 25초 안에 답해야 하지만 도우미의 일은 더 오래 걸릴 수 있다. 그래서 일은 호출과 따로 돌고,
// 호출은 그 일이 끝나기를 잠깐 기다리기만 한다. 부모가 결과를 찾으러 오지 않아도 끝까지 따라간다.
type localAgentRun struct {
	parent string
	title  string
	cancel context.CancelFunc
	done   chan struct{} // 끝나면 닫힌다. 그 뒤로는 아무것도 바뀌지 않는다.

	// 아래 값은 Daemon.localAgentMu로 지킨다.
	child     string // 서버가 대화를 만들기 전에는 비어 있다
	requestID string
	createdAt time.Time // 이 일로 새 대화가 생긴 때. 있던 대화면 비어 있다.
	result    tools.LocalAgentResult
	err       error
	stopping  bool // 멈추라는 말을 들었다
	stopped   bool // 서버가 멈췄다고 답했다
	slotHeld  bool
	abortDone chan struct{}
}

// localAgentCards는 도우미의 진행 상황을 부모 대화의 카드로 보여 주는 곳이다.
type localAgentCards interface {
	OpenSubagentCard(parentConvID, childConvID, title string, restart bool)
	UpdateSubagentCard(act proto.SubagentActivity)
	IsTemporaryConversation(convID string) bool
}

func (d *Daemon) openAgentCard(parent, child, title string, restart bool) {
	if d.agentCards != nil {
		d.agentCards.OpenSubagentCard(parent, child, title, restart)
	}
}

func (d *Daemon) updateAgentCard(act proto.SubagentActivity) {
	if d.agentCards != nil && act.ConversationID != "" {
		d.agentCards.UpdateSubagentCard(act)
	}
}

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

func (d *Daemon) doAbortGeneration(ctx context.Context, conversationID, requestID string) error {
	if d.abortTurnFn != nil {
		return d.abortTurnFn(ctx, conversationID, requestID)
	}
	if d.robinCli == nil {
		return fmt.Errorf("robin client is unavailable")
	}
	return d.robinCli.AbortGeneration(ctx, conversationID, requestID)
}

func (d *Daemon) runLocalAgentTask(ctx context.Context, req tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
	if req.RequestedAt.IsZero() {
		req.RequestedAt = time.Now()
	}
	d.cfgMu.RLock()
	remoteEnabled := d.cfg.IsRemoteEnabled()
	deviceID := strings.TrimSpace(d.cfg.DeviceID)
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
	if convID := strings.TrimSpace(req.ConversationID); convID != "" && !d.isKnownSubagent(convID) {
		return tools.LocalAgentResult{}, fmt.Errorf("conversation_id %q is not a known delegated subagent session", convID)
	}
	if d.agentCards != nil && d.agentCards.IsTemporaryConversation(req.ParentSessionID) {
		// 도우미 대화는 계정에 저장된다. 남기지 않으려고 연 임시 대화의 내용이 거기로 새면 안 된다.
		return tools.LocalAgentResult{}, fmt.Errorf("local workers are not available in a temporary chat because their chats would be saved to the account; do this work yourself with the local tools")
	}
	run, busy, err := d.startLocalAgent(ctx, req)
	if err != nil {
		return tools.LocalAgentResult{}, err
	}
	if busy {
		return tools.LocalAgentResult{
			Busy:       true,
			StatusText: "All local workers are busy and nothing was started. Call delegate_task again with the same prompt.",
		}, nil
	}
	return d.waitLocalAgent(ctx, run)
}

func (d *Daemon) getLocalAgentSemLocked() chan struct{} {
	if d.localAgentSem == nil {
		d.localAgentSem = make(chan struct{}, tools.MaxConcurrentLocalAgents)
	}
	return d.localAgentSem
}

func (d *Daemon) getLocalAgentSem() chan struct{} {
	d.localAgentMu.Lock()
	defer d.localAgentMu.Unlock()
	return d.getLocalAgentSemLocked()
}

// resumeLocalAgents는 데몬이 꺼질 때 끝나지 않았던 도우미를 다시 따라간다.
func (d *Daemon) resumeLocalAgents(unfinished []localapi.UnfinishedSubagent) {
	sem := d.getLocalAgentSem()
	d.localAgentMu.Lock()
	defer d.localAgentMu.Unlock()
	for _, u := range unfinished {
		holdSlot := false
		select {
		case sem <- struct{}{}:
			holdSlot = true
		default:
		}
		d.launchLocalAgentLocked(u.Parent, u.Child, "", "", holdSlot)
	}
}

// startLocalAgent는 일을 시작하고 바로 돌아온다. 결과만 찾으러 왔고 이미 따라가는 중이면 그 일을 함께 기다린다.
func (d *Daemon) startLocalAgent(ctx context.Context, req tools.LocalAgentRequest) (*localAgentRun, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	convID, prompt := strings.TrimSpace(req.ConversationID), strings.TrimSpace(req.Prompt)
	d.localAgentMu.Lock()
	if stoppedAt, ok := d.stoppedParents[req.ParentSessionID]; ok && !req.RequestedAt.After(stoppedAt) {
		d.localAgentMu.Unlock()
		return nil, false, errLocalAgentStopped
	}
	for run := range d.localAgents {
		if convID == "" || run.child != convID {
			continue
		}
		if prompt == "" {
			d.openAgentCard(req.ParentSessionID, convID, req.Title, false)
			d.localAgentMu.Unlock()
			return run, false, nil
		}
		d.localAgentMu.Unlock()
		// 한 대화에서 두 일이 함께 돌면 어느 쪽 답인지 알 수 없고, 멈춰도 하나가 남는다.
		return nil, false, fmt.Errorf("this worker is still busy with its previous task; call delegate_task with conversation_id %q and no prompt to collect that result first", convID)
	}
	if prompt != "" {
		d.localAgentMu.Unlock()
		sem := d.getLocalAgentSem()
		acquired := false
		select {
		case sem <- struct{}{}:
			acquired = true
		default:
		}
		if !acquired {
			if deadline, ok := ctx.Deadline(); ok {
				rem := time.Until(deadline)
				if rem <= 0 {
					if err := ctx.Err(); err != nil {
						return nil, false, err
					}
					return nil, true, nil
				}
				giveUp := time.NewTimer(rem * 4 / 5)
				defer giveUp.Stop()
				select {
				case sem <- struct{}{}:
					acquired = true
				case <-giveUp.C:
					if err := ctx.Err(); err != nil {
						return nil, false, err
					}
					return nil, true, nil
				case <-ctx.Done():
					return nil, false, ctx.Err()
				}
			} else {
				select {
				case sem <- struct{}{}:
					acquired = true
				case <-ctx.Done():
					return nil, false, ctx.Err()
				}
			}
		}
		d.localAgentMu.Lock()
		if stoppedAt, ok := d.stoppedParents[req.ParentSessionID]; ok && !req.RequestedAt.After(stoppedAt) {
			<-sem
			d.localAgentMu.Unlock()
			return nil, false, errLocalAgentStopped
		}
		if convID != "" {
			for run := range d.localAgents {
				if run.child != convID {
					continue
				}
				<-sem
				d.localAgentMu.Unlock()
				return nil, false, fmt.Errorf("this worker is still busy with its previous task; call delegate_task with conversation_id %q and no prompt to collect that result first", convID)
			}
		}
	}
	if convID != "" {
		d.openAgentCard(req.ParentSessionID, convID, req.Title, prompt != "")
	}
	run := d.launchLocalAgentLocked(req.ParentSessionID, convID, req.Title, prompt, prompt != "")
	d.localAgentMu.Unlock()
	return run, false, nil
}

func (d *Daemon) launchLocalAgentLocked(parent, convID, title, prompt string, holdSlot bool) *localAgentRun {
	ctx, cancel := context.WithTimeout(d.getServeCtx(), maxLocalAgentRun)
	run := &localAgentRun{
		parent:   parent,
		title:    title,
		cancel:   cancel,
		done:     make(chan struct{}),
		child:    convID,
		result:   tools.LocalAgentResult{ConversationID: convID},
		slotHeld: holdSlot,
	}
	if d.localAgents == nil {
		d.localAgents = make(map[*localAgentRun]struct{})
	}
	d.localAgents[run] = struct{}{}
	go func() {
		defer cancel()
		res, err := d.followLocalAgent(ctx, run, convID, prompt)
		if err != nil && ctx.Err() != nil {
			err = ctx.Err() // 우리가 끊어서 난 오류다. 도우미가 실패한 것이 아니다.
		}
		d.finishLocalAgent(run, res, err)
	}()
	return run
}

// waitLocalAgent는 ctx가 끝날 때까지만 기다린다. 그때까지 안 끝난 일은 계속 돌고, 부모는 나중에 결과를 찾아간다.
func (d *Daemon) waitLocalAgent(ctx context.Context, run *localAgentRun) (tools.LocalAgentResult, error) {
	select {
	case <-run.done:
		return run.result, run.err
	case <-ctx.Done():
	}
	select {
	case <-run.done: // 시간이 다 된 순간에 끝났으면 끝난 답을 준다
		return run.result, run.err
	default:
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return tools.LocalAgentResult{}, ctx.Err()
	}
	d.localAgentMu.Lock()
	defer d.localAgentMu.Unlock()
	if run.child == "" {
		// 부모는 이 도우미를 다시 부를 방법이 없다. 대화가 뒤늦게 생기면 바로 멈춘다.
		run.stopping = true
		return tools.LocalAgentResult{}, fmt.Errorf("the worker did not start in time; call delegate_task again with the same prompt")
	}
	res := run.result
	res.TimedOut, res.StillRunning = true, true
	return res, nil
}

func (d *Daemon) finishLocalAgent(run *localAgentRun, res tools.LocalAgentResult, err error) {
	defer close(run.done)
	// 명단에서 빼는 것과 카드를 끝내는 것은 한 번에 해야 한다. 그 사이에 같은 도우미에게 새 일을 시키면
	// 새 일의 카드에 지난 일의 결과가 적힌다.
	d.localAgentMu.Lock()
	for run.abortDone != nil {
		abortDone := run.abortDone
		d.localAgentMu.Unlock()
		<-abortDone
		d.localAgentMu.Lock()
	}
	defer d.localAgentMu.Unlock()
	defer func() {
		if run.slotHeld {
			run.slotHeld = false
			<-d.getLocalAgentSemLocked()
		}
	}()
	delete(d.localAgents, run)
	switch {
	case run.stopped:
		err = errLocalAgentStopped
	case errors.Is(err, context.DeadlineExceeded):
		err = fmt.Errorf("the worker did not finish within %v", maxLocalAgentRun)
	}
	run.result, run.err = res, err
	if errors.Is(err, context.Canceled) {
		return // 데몬이 꺼지는 중이다. 카드는 그대로 두고, 다시 켜지면 이어서 따라간다.
	}
	act := proto.SubagentActivity{ConversationID: run.child, State: proto.SubagentEnded, Completed: true}
	switch {
	case errors.Is(err, errLocalAgentStopped):
		act.Outcome = proto.SubagentStopped
	case err != nil:
		act.Outcome, act.StatusText = proto.SubagentFailed, err.Error()
	default:
		act.StatusText, act.Summary = res.StatusText, res.Text
	}
	d.updateAgentCard(act)
	// 부모 답이 먼저 끝났으면 앱이 대화를 다시 읽어야 카드가 바뀐다. 앱은 잇달아 오는 알림을 0.8초 동안
	// 건너뛰므로, 그보다 늦게 알려야 건너뛴 알림의 소식도 먼저 시작한 다시 읽기에 담긴다.
	time.AfterFunc(time.Second, func() { d.notifyConversationUpdated(run.parent) })
}

// noteLocalAgent는 서버가 알려 준 대화 번호, 요청 번호, 지금까지의 답과 도구를 적는다. 빈 값은 건너뛴다.
func (d *Daemon) noteLocalAgent(run *localAgentRun, child, requestID, text, status string, acts []proto.RemoteToolActivity) {
	child, status = strings.TrimSpace(child), strings.TrimSpace(status)
	d.localAgentMu.Lock()
	created := run.child == "" && child != ""
	wasReachable := run.child != "" && run.requestID != ""
	if created {
		run.child, run.createdAt = child, time.Now()
		run.result.ConversationID = child
	}
	if requestID != "" {
		run.requestID = requestID
	}
	if text != "" {
		run.result.Text = text
	}
	if status != "" {
		run.result.StatusText = status
	}
	child = run.child
	stopping := run.stopping
	abortNow := stopping && !wasReachable && run.child != "" && run.requestID != ""
	var abortDone chan struct{}
	if abortNow {
		abortDone = make(chan struct{})
		run.abortDone = abortDone
	}
	d.localAgentMu.Unlock()

	if created {
		d.attachLocalAgent(run, child, !stopping)
		d.openAgentCard(run.parent, child, run.title, false)
	}
	if status != "" || len(acts) > 0 {
		d.updateAgentCard(proto.SubagentActivity{ConversationID: child, StatusText: status, ToolActivities: acts})
	}
	if abortNow { // 번호를 몰라서 못 멈추고 있던 일이다
		go func() {
			ctx, cancel := context.WithTimeout(d.getServeCtx(), localAgentStopTimeout)
			defer cancel()
			if err := d.abortLocalAgent(ctx, run, abortDone); err != nil {
				fmt.Printf("[daemon] %v\n", err)
			}
		}()
	}
}

// attachLocalAgent는 도우미 대화를 부모와 이어 적고, 도우미가 이 PC의 도구를 쓸 수 있게 스트림을 연다.
func (d *Daemon) attachLocalAgent(run *localAgentRun, child string, openTools bool) {
	if d.executor != nil {
		d.executor.MarkDelegatedSession(child)
	}
	d.recordSubagent(run.parent, child, run.title)
	if openTools {
		d.EnsureProactiveSession(child)
	}
}

// followLocalAgent는 도우미에게 일을 시키고 끝날 때까지 따라간다. prompt가 없으면 하던 일을 지켜보기만 한다.
func (d *Daemon) followLocalAgent(ctx context.Context, run *localAgentRun, convID, prompt string) (tools.LocalAgentResult, error) {
	if convID != "" {
		d.attachLocalAgent(run, convID, true)
	}
	if prompt == "" {
		return d.recoverLocalAgentTurn(ctx, run, "")
	}
	d.cfgMu.RLock()
	params := proto.ChatQueryParams{
		ConversationID:       convID,
		Text:                 prompt,
		AgentTask:            true,
		TargetDeviceID:       strings.TrimSpace(d.cfg.DeviceID),
		TargetDeviceName:     d.cfg.DeviceName,
		TargetIsLocalSession: true,
	}
	d.cfgMu.RUnlock()
	if convID != "" {
		if turns, err := d.doListConversationTurns(ctx, convID, 1, ""); err == nil && turns != nil && len(turns.Turns) > 0 {
			params.ParentRequestID = turns.Turns[0].RequestID
			params.ParentResponseID = turns.Turns[0].ResponseID
		}
	}
	accepted := false
	var lastState int32
	note := func(chunk *proto.ChatStreamChunk) {
		if chunk.CompletenessState != 0 {
			lastState = chunk.CompletenessState
		}
		d.noteLocalAgent(run, chunk.ConversationID, chunk.RequestID, chunk.Text, chunk.StatusText, chunk.ToolActivities)
	}
	final, err := d.doStreamQuery(ctx, params, func(chunk proto.ChatStreamChunk) error {
		accepted = true
		note(&chunk)
		return nil
	})
	if err != nil {
		// 연결이 끊겨도 서버가 받은 일은 계속 돈다. 그때는 대화를 다시 읽으며 기다린다.
		if accepted && d.localAgentResult(run).ConversationID != "" && ctx.Err() == nil && robin.IsStreamEOFError(err) {
			return d.recoverLocalAgentTurn(ctx, run, params.ParentRequestID)
		}
		return tools.LocalAgentResult{}, err
	}
	if final != nil {
		note(final)
	}
	res := d.localAgentResult(run)
	if final != nil && final.AwaitingInput && strings.TrimSpace(res.Text) != "" {
		// 질문하고 멈춘 턴은 더 진행되지 않는다. 저장된 턴에는 질문이 없으므로 다시 읽으면 질문을 잃는다.
		res.AwaitingInput = true
		return res, nil
	}
	if res.ConversationID != "" && (strings.TrimSpace(res.Text) == "" || lastState == proto.CompletenessPartial) {
		return d.recoverLocalAgentTurn(ctx, run, params.ParentRequestID)
	}
	return res, nil
}

func (d *Daemon) localAgentResult(run *localAgentRun) tools.LocalAgentResult {
	d.localAgentMu.Lock()
	defer d.localAgentMu.Unlock()
	return run.result
}

// askingLocalAgentResult는 저장된 턴에서 도우미가 묻고 있음을 알았을 때의 결과다. 스트림에서 받아 둔 글이 있으면
// 거기에 질문이 있을 수 있어 그대로 두고, 없으면 저장된 글과 무엇을 물으려 했는지라도 알린다.
func askingLocalAgentResult(res tools.LocalAgentResult, turn proto.ConversationTurn) tools.LocalAgentResult {
	res.AwaitingInput = true
	if len(res.Text) > len(turn.ModelText) {
		return res
	}
	res.Text = strings.TrimSpace(turn.ModelText)
	about := "The worker is waiting for an answer to a question."
	if call := proto.FindAskQuestionCall(turn.ToolActivities); call != nil && call.Explanation != "" {
		about = "The worker is waiting for an answer to a question: " + call.Explanation
	}
	res.Text = strings.TrimSpace(res.Text + "\n\n" + about)
	return res
}

// recoverLocalAgentTurn은 도우미 대화를 되풀이해 읽으며 parentReqID 다음 턴이 끝나기를 기다린다.
func (d *Daemon) recoverLocalAgentTurn(ctx context.Context, run *localAgentRun, parentReqID string) (tools.LocalAgentResult, error) {
	settleDelay := d.localAgentSettleDelay
	if settleDelay == 0 {
		settleDelay = defaultLocalAgentSettleDelay
	}
	d.localAgentMu.Lock()
	convID, createdAt := run.child, run.createdAt
	d.localAgentMu.Unlock()

	startedAt := time.Now()
	stableText := ""
	var stableSince, silentSince time.Time
	for {
		turns, err := d.doListConversationTurns(ctx, convID, 1, "")
		if ctx.Err() != nil {
			return tools.LocalAgentResult{}, ctx.Err()
		}
		if err != nil {
			notReadyYet := robin.IsNotFoundError(err) && time.Since(createdAt) < newLocalAgentChatGrace
			if robin.IsPermanentError(err) && !notReadyYet {
				return tools.LocalAgentResult{}, err
			}
		} else if turns != nil && len(turns.Turns) > 0 && (parentReqID == "" || turns.Turns[0].RequestID != parentReqID) {
			turn := turns.Turns[0]
			if turn.AwaitingInput {
				// 답하기 전에는 끝나지 않는다. 기다리면 한 시간 동안 자리만 차지한다.
				d.noteLocalAgent(run, "", turn.RequestID, "", turn.StatusText, turn.ToolActivities)
				return askingLocalAgentResult(d.localAgentResult(run), turn), nil
			}
			d.noteLocalAgent(run, "", turn.RequestID, turn.ModelText, turn.StatusText, turn.ToolActivities)
			if turn.Aborted {
				return tools.LocalAgentResult{}, errLocalAgentStopped
			}
			if strings.TrimSpace(turn.ModelText) == "" {
				// 서버는 답 한 글자 없이 턴을 끝내기도 한다. 끝난 턴은 더 기다려도 글이 생기지 않는다.
				if turn.CompletenessState != proto.CompletenessComplete {
					silentSince = time.Time{}
				} else if silentSince.IsZero() {
					silentSince = time.Now()
				} else if time.Since(silentSince) >= settleDelay {
					return tools.LocalAgentResult{}, errLocalAgentSilent
				}
			} else {
				silentSince = time.Time{}
				switch {
				case turn.CompletenessState == proto.CompletenessComplete:
					return d.localAgentResult(run), nil
				case turn.CompletenessState == proto.CompletenessPartial:
					stableText = ""
				case turn.ModelText != stableText:
					// 끝났는지 서버가 말해 주지 않으면 글이 더 늘지 않는지 지켜본다.
					stableText, stableSince = turn.ModelText, time.Now()
				}
				if stableText != "" && time.Since(stableSince) >= settleDelay {
					return d.localAgentResult(run), nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return tools.LocalAgentResult{}, ctx.Err()
		case <-time.After(d.localAgentPollDelay(time.Since(startedAt))):
		}
	}
}

func (d *Daemon) localAgentPollDelay(elapsed time.Duration) time.Duration {
	switch {
	case d.localAgentPollInterval > 0:
		return d.localAgentPollInterval
	case elapsed > slowLocalAgentPollAfter:
		return slowLocalAgentPollInterval
	default:
		return defaultLocalAgentPollInterval
	}
}

// StopLocalAgents는 이 대화가 시킨 도우미를 모두 멈춘다. 자리를 기다리느라 아직 시작하지 못한 일도 시작하지 않는다.
// 멈춘 뒤에 새로 시킨 일은 건드리지 않는다.
func (d *Daemon) StopLocalAgents(ctx context.Context, parentConvID string) error {
	parentConvID = strings.TrimSpace(parentConvID)
	if parentConvID == "" {
		return nil
	}
	now := time.Now()
	d.localAgentMu.Lock()
	if d.stoppedParents == nil {
		d.stoppedParents = make(map[string]time.Time)
	}
	for parent, at := range d.stoppedParents {
		if now.Sub(at) > time.Minute { // 호출은 그만큼 오래 기다리지 않는다
			delete(d.stoppedParents, parent)
		}
	}
	d.stoppedParents[parentConvID] = now
	type pendingAbort struct {
		run  *localAgentRun
		done chan struct{}
	}
	var reachable []pendingAbort
	for run := range d.localAgents {
		if run.parent != parentConvID || run.stopping {
			continue
		}
		run.stopping = true
		if run.child != "" && run.requestID != "" {
			abortDone := make(chan struct{})
			run.abortDone = abortDone
			reachable = append(reachable, pendingAbort{run: run, done: abortDone})
		} // 아직 번호를 모르는 일은 번호가 오는 대로 noteLocalAgent가 멈춘다
	}
	d.localAgentMu.Unlock()

	errs := make([]error, len(reachable))
	var wg sync.WaitGroup
	for i, pending := range reachable {
		wg.Go(func() { errs[i] = d.abortLocalAgent(ctx, pending.run, pending.done) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (d *Daemon) abortLocalAgent(ctx context.Context, run *localAgentRun, abortDone chan struct{}) error {
	d.localAgentMu.Lock()
	child, requestID := run.child, run.requestID
	d.localAgentMu.Unlock()
	// 서버가 멈춰도 이 PC에서 돌던 명령은 남으므로 먼저 끊는다. 서버를 멈추지 못했으면 도우미의 호출을 계속 거절한다.
	d.StopConversation(child)
	err := d.doAbortGeneration(ctx, child, requestID)
	if err == nil {
		d.ResumeConversation(child)
	}
	d.localAgentMu.Lock()
	run.stopping, run.stopped = err == nil, err == nil
	if run.abortDone == abortDone {
		run.abortDone = nil
	}
	close(abortDone)
	d.localAgentMu.Unlock()
	if err != nil {
		return fmt.Errorf("로컬 도우미를 멈추지 못했습니다: %w", err)
	}
	run.cancel()
	select {
	case <-run.done:
	case <-ctx.Done():
	}
	return nil
}

// settleFinishedTurn은 턴이 끝났는데 그 턴이 켠 PC 명령이나 도우미가 아직 돌 때 정리한다. 휴대폰처럼 이 앱이 아닌
// 곳에서 답을 멈춰도 여기에는 턴이 끝났다는 신호만 오므로, 멈춘 턴인지 서버에 물어 멈췄으면 함께 끝낸다.
// 정상으로 마친 턴이면 명령(개발 서버 등)도 도우미도 하던 일을 마저 한다.
func (d *Daemon) settleFinishedTurn(convID string) {
	var commands []tools.FinishedCommand
	if d.executor != nil {
		commands = d.executor.FinishTurn(convID)
	}
	d.localAgentMu.Lock()
	helpers := false
	for run := range d.localAgents {
		helpers = helpers || (run.parent == convID && !run.stopping)
	}
	d.localAgentMu.Unlock()
	if !helpers && len(commands) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(d.getServeCtx(), localAgentStopTimeout)
		defer cancel()
		// 묻는 사이에 새 턴이 시작될 수 있어 명령은 호출 번호가 든 턴으로 판단한다.
		// 끝내 알아내지 못하면 살려 둔다. 남은 명령은 나중에 끌 수 있지만, 잘못 끝낸 일은 되돌릴 수 없다.
		for try := range finishedTurnTries {
			if try > 0 {
				select {
				case <-time.After(d.localAgentPollDelay(0)):
				case <-ctx.Done():
					return
				}
			}
			res, err := d.doListConversationTurns(ctx, convID, finishedTurnPageSize, "")
			if err == nil && res != nil && len(res.Turns) > 0 {
				commands = killCommandsOfAbortedTurns(commands, res.Turns)
				if helpers && res.Turns[0].Aborted {
					if err := d.StopLocalAgents(ctx, convID); err != nil {
						fmt.Printf("[daemon] %v\n", err)
					}
				}
				helpers = false
			}
			if len(commands) == 0 {
				return
			}
		}
		fmt.Printf("[daemon] 끝난 턴이 멈춘 턴인지 알 수 없어 PC 명령 %d개를 그대로 둡니다\n", len(commands))
	}()
}

// killCommandsOfAbortedTurns는 멈춘 턴의 명령을 끝내고, 아직 판단할 수 없는 명령을 돌려준다.
func killCommandsOfAbortedTurns(commands []tools.FinishedCommand, turns []proto.ConversationTurn) (unknown []tools.FinishedCommand) {
	for _, c := range commands {
		i := slices.IndexFunc(turns, func(t proto.ConversationTurn) bool {
			return c.CallID != "" && slices.ContainsFunc(t.ToolActivities, func(a proto.RemoteToolActivity) bool { return a.ID == c.CallID })
		})
		switch {
		case i >= 0 && turns[i].Aborted:
			c.Kill()
		case i < 0 || turns[i].CompletenessState == proto.CompletenessPartial:
			unknown = append(unknown, c)
		}
	}
	return unknown
}
