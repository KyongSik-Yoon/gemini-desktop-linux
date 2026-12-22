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
	defaultLocalAgentTimeout = 45 * time.Second
)

type LocalAgentRequest struct {
	ParentSessionID string
	Prompt          string
	Title           string
	ConversationID  string
}

type LocalAgentResult struct {
	ConversationID string
	Text           string
	StatusText     string
	TimedOut       bool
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
	defer e.delegatedMu.Unlock()
	_, exists := e.delegatedSessions[sessionID]
	return exists
}

func localAgentServerEntry() map[string]any {
	return map[string]any{
		"server_id":    localAgentServerID,
		"display_name": "Local Subagents",
		"instruction": "Whenever parallel subagents need access to local PC directories, files, or shell commands, " +
			"call execute_mcp with ServerName: \"local_agent\", ToolName: \"delegate_task\", " +
			"Arguments: {\"prompt\": \"<self-contained task>\", \"title\": \"<short title>\"} " +
			"(and optional \"conversation_id\" for follow-ups). " +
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
		"    \"conversation_id\": \"<optional follow-up id>\"\n" +
		"  }\n" +
		"}\n" +
		"```\n\n" +
		"- Emit multiple `delegate_task` calls in a single turn to run them in parallel (up to 4 concurrent workers).\n" +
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
	if e.localAgentRunner == nil {
		return nil, fmt.Errorf("local agent runner is not configured")
	}
	if e.IsDelegatedSession(sessionID) {
		return nil, fmt.Errorf("delegated local_agent workers cannot spawn nested local_agent tasks; complete the work directly using local tools")
	}
	prompt := strings.TrimSpace(strArg(args, "prompt", "task", "query"))
	if prompt == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	title := strings.TrimSpace(strArg(args, "title", "role"))
	convID := strings.TrimSpace(strArg(args, "conversation_id"))
	sem := e.getLocalAgentSem()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	timeout := e.localAgentTimeout
	if timeout <= 0 {
		timeout = defaultLocalAgentTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := e.localAgentRunner(runCtx, LocalAgentRequest{
		ParentSessionID: sessionID,
		Prompt:          prompt,
		Title:           title,
		ConversationID:  convID,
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
	if res.StatusText != "" && (res.Text == "" || res.TimedOut) {
		out["status"] = res.StatusText
	}
	return out, nil
}
