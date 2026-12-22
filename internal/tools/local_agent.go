package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sam/gemini-remote-linux/internal/proto"
)

const (
	localAgentServerID       = "local_agent"
	localAgentDelegateTool   = "delegate_task"
	localAgentSkillName      = "local-subagents"
	maxConcurrentLocalAgents = 4
	maxDelegatedSessions     = 256
	// 서버는 30초 동안 조용하면 부모 답을 끝낸다. 자리를 기다린 시간까지 합쳐 그보다 먼저 답해야 한다.
	defaultLocalAgentTimeout = 25 * time.Second
)

type LocalAgentRequest struct {
	ParentSessionID string
	Prompt          string
	Title           string
	ConversationID  string
	RequestedAt     time.Time // 부탁이 온 때. 자리를 기다리는 사이에 사용자가 멈췄는지 알아볼 때 쓴다.
}

type LocalAgentResult struct {
	ConversationID string
	Text           string
	StatusText     string
	TimedOut       bool
	StillRunning   bool
}

type LocalAgentRunner func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error)

func localAgentArgs(name string, args map[string]any) (map[string]any, bool) {
	return builtinArgs(name, args, localAgentServerID, localAgentDelegateTool)
}

func IsLocalAgentDelegateCall(name string, args map[string]any) bool {
	_, ok := localAgentArgs(name, args)
	return ok
}

func (e *Executor) SetLocalAgentRunner(fn LocalAgentRunner) {
	e.localAgentRunner = fn
}

func (e *Executor) SetDelegatedSessionChecker(fn func(string) bool) {
	e.delegatedMu.Lock()
	e.delegatedChecker = fn
	e.delegatedMu.Unlock()
}

func (e *Executor) MarkDelegatedSession(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	e.delegatedMu.Lock()
	defer e.delegatedMu.Unlock()
	if e.delegatedSessions == nil {
		e.delegatedSessions = make(map[string]struct{})
	}
	if _, exists := e.delegatedSessions[sessionID]; exists {
		return
	}
	e.delegatedSessions[sessionID] = struct{}{}
	e.delegatedOrder = append(e.delegatedOrder, sessionID)
	for len(e.delegatedOrder) > maxDelegatedSessions {
		oldest := e.delegatedOrder[0]
		e.delegatedOrder = e.delegatedOrder[1:]
		delete(e.delegatedSessions, oldest)
	}
}

func (e *Executor) IsDelegatedSession(sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	e.delegatedMu.Lock()
	_, exists := e.delegatedSessions[sessionID]
	checker := e.delegatedChecker
	e.delegatedMu.Unlock()
	if exists {
		return true
	}
	return checker != nil && checker(sessionID)
}

func localAgentServerEntry() map[string]any {
	return map[string]any{
		"server_id":    localAgentServerID,
		"display_name": "Local Subagents",
		"instruction": "Whenever parallel subagents need access to local PC directories, files, or shell commands, " +
			"call execute_mcp with ServerName: \"local_agent\", ToolName: \"delegate_task\", " +
			"Arguments: {\"prompt\": \"<self-contained task>\", \"title\": \"<short title>\"} " +
			"(and optional \"conversation_id\" from an earlier delegate_task call for follow-ups). " +
			"If a call returns still_running: true or timed_out: true, call delegate_task again with that conversation_id " +
			"and no prompt to wait for and collect its completed response. " +
			"If a call returns busy: true, nothing was started: call delegate_task again with the same prompt. " +
			"Built-in invoke_subagent runs in an isolated cloud sandbox without local host access. " +
			"Multiple delegate_task calls in one turn run in parallel (up to 4).",
		"enabled": true,
		"tools":   []string{localAgentDelegateTool},
	}
}

func localAgentSkillDecl() proto.SkillDeclarationInfo {
	return proto.SkillDeclarationInfo{
		SkillNamespace: "builtin",
		Name:           localAgentSkillName,
		Description:    "Use execute_mcp(ServerName=\"local_agent\", ToolName=\"delegate_task\") instead of invoke_subagent whenever subagents need local PC directories or commands.",
	}
}

func localAgentSkillContent() string {
	return "# Local Subagents\n\n" +
		"Built-in `invoke_subagent` runs in an isolated cloud sandbox without access to this PC.\n" +
		"Whenever subagents need local directories, files, or shell commands, call `execute_mcp`:\n\n" +
		"```json\n" +
		"{\n" +
		"  \"ServerName\": \"local_agent\",\n" +
		"  \"ToolName\": \"delegate_task\",\n" +
		"  \"Arguments\": {\n" +
		"    \"prompt\": \"<self-contained task>\",\n" +
		"    \"title\": \"<short title>\",\n" +
		"    \"conversation_id\": \"<optional follow-up id from an earlier delegate_task call>\"\n" +
		"  }\n" +
		"}\n" +
		"```\n\n" +
		"- Emit multiple `delegate_task` calls in a single turn to run them in parallel (up to 4 concurrent workers).\n" +
		"- If a call returns `still_running: true` or `timed_out: true`, the worker is still executing. Call `delegate_task` again with that `conversation_id` and no `prompt` to wait for and collect the finished response.\n" +
		"- If a call returns `busy: true`, all workers were taken and nothing was started. Call `delegate_task` again with the same `prompt`.\n" +
		"- Only pass a `conversation_id` created by an earlier `delegate_task` call.\n" +
		"- Delegated workers cannot spawn nested `local_agent` tasks and must complete work directly using local tools.\n"
}

func (e *Executor) getLocalAgentSem() chan struct{} {
	e.delegatedMu.Lock()
	defer e.delegatedMu.Unlock()
	if e.localAgentSem == nil {
		e.localAgentSem = make(chan struct{}, maxConcurrentLocalAgents)
	}
	return e.localAgentSem
}

func (e *Executor) runLocalAgent(ctx context.Context, sessionID string, args map[string]any) (map[string]any, error) {
	requestedAt := time.Now()
	if e.localAgentRunner == nil {
		return nil, fmt.Errorf("local agent runner is not configured")
	}
	if e.IsDelegatedSession(sessionID) {
		return nil, fmt.Errorf("delegated local_agent workers cannot spawn nested local_agent tasks; complete the work directly using local tools")
	}
	prompt := strings.TrimSpace(strArg(args, "prompt", "task", "query"))
	title := strings.TrimSpace(strArg(args, "title", "role"))
	convID := strings.TrimSpace(strArg(args, "conversation_id"))
	if prompt == "" && convID == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	timeout := e.localAgentTimeout
	if timeout <= 0 {
		timeout = defaultLocalAgentTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// 결과만 찾아가는 호출은 새 일을 시작하지 않으므로 자리를 차지하지 않는다.
	if prompt != "" {
		sem := e.getLocalAgentSem()
		// 너무 늦게 자리를 얻으면 도우미 대화가 생기기도 전에 시간이 끝난다. 그래서 끝까지 기다리지 않는다.
		giveUp := time.NewTimer(timeout * 4 / 5)
		defer giveUp.Stop()
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-giveUp.C:
			busy := map[string]any{
				"busy":   true,
				"status": "All local workers are busy and nothing was started. Call delegate_task again with the same prompt.",
			}
			if title != "" {
				busy["title"] = title
			}
			return busy, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	res, err := e.localAgentRunner(runCtx, LocalAgentRequest{
		ParentSessionID: sessionID,
		Prompt:          prompt,
		Title:           title,
		ConversationID:  convID,
		RequestedAt:     requestedAt,
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"conversation_id": res.ConversationID,
		"response":        res.Text,
	}
	if title != "" {
		out["title"] = title
	}
	if res.TimedOut {
		out["timed_out"] = true
	}
	if res.StillRunning {
		out["still_running"] = true
	}
	if res.StatusText != "" && (res.Text == "" || res.TimedOut || res.StillRunning) {
		out["status"] = res.StatusText
	}
	return out, nil
}
