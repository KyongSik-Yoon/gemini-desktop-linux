use iced::futures::{SinkExt, Stream, StreamExt};
use iced::stream;
use serde::{Deserialize, Serialize};
use std::path::PathBuf;
use std::sync::Mutex;
use tokio::io::{AsyncBufRead, AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::UnixStream;

static CACHED_SOCKET_PATH: Mutex<Option<PathBuf>> = Mutex::new(None);

fn resolve_socket_path() -> PathBuf {
    if let Ok(runtime_dir) = std::env::var("XDG_RUNTIME_DIR")
        && !runtime_dir.is_empty()
    {
        let p = PathBuf::from(runtime_dir).join("gemini-remote.sock");
        if p.exists() {
            return p;
        }
    }
    if let Ok(cfg_home) = std::env::var("XDG_CONFIG_HOME")
        && !cfg_home.is_empty()
    {
        return PathBuf::from(cfg_home)
            .join("gemini-remote")
            .join("daemon.sock");
    }
    if let Ok(home) = std::env::var("HOME") {
        return PathBuf::from(home)
            .join(".config")
            .join("gemini-remote")
            .join("daemon.sock");
    }
    PathBuf::from("/tmp/gemini-remote.sock")
}

/// 로컬 Go 데몬 Unix 도메인 소켓 경로를 결정한다(연결 성공 경로를 캐시해 반복 stat 제거).
pub fn socket_path() -> PathBuf {
    if let Ok(guard) = CACHED_SOCKET_PATH.lock()
        && let Some(cached) = guard.as_ref()
    {
        return cached.clone();
    }
    resolve_socket_path()
}

fn cache_socket_path(path: &std::path::Path) {
    if let Ok(mut guard) = CACHED_SOCKET_PATH.lock() {
        *guard = Some(path.to_path_buf());
    }
}

fn invalidate_socket_path() {
    if let Ok(mut guard) = CACHED_SOCKET_PATH.lock() {
        *guard = None;
    }
}

#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize)]
pub struct HealthResponse {
    pub ok: bool,
    #[serde(default)]
    pub device_name: String,
    #[serde(default)]
    pub device_id: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct UserProfile {
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub given_name: String,
    #[serde(default)]
    pub email: String,
    #[serde(default)]
    pub picture: String,
    #[serde(default)]
    pub tier: String,
    #[serde(default)]
    pub device_name: String,
    #[serde(default)]
    pub device_id: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize, PartialEq, Eq)]
pub struct BardModeOption {
    pub id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub description: String,
    #[serde(default)]
    pub title_for_picker: String,
    #[serde(default)]
    pub description_for_picker: String,
    #[serde(default)]
    pub mode_name: String,
    #[serde(default)]
    pub full_mode_name: String,
    #[serde(default)]
    pub bard_mode: i32,
    #[serde(default)]
    pub mode_category: i32,
    #[serde(default)]
    pub in_picker: bool,
    #[serde(default)]
    pub requires_advanced: bool,
    #[serde(default)]
    pub supports_thinking: bool,
}

impl BardModeOption {
    /// 입력창 툴바 필 버튼에 표시할 간결한 모델 이름.
    pub fn pill_label(&self) -> &str {
        if !self.title.is_empty() {
            &self.title
        } else if !self.mode_name.is_empty() {
            &self.mode_name
        } else if !self.title_for_picker.is_empty() {
            &self.title_for_picker
        } else {
            &self.id
        }
    }

    /// 팝오버 메뉴 항목 상단에 표시할 주요 제목 (원본 앱: 용도 설명 우선).
    pub fn picker_heading(&self) -> &str {
        if !self.title_for_picker.is_empty() {
            &self.title_for_picker
        } else if !self.title.is_empty() {
            &self.title
        } else {
            &self.id
        }
    }

    /// 팝오버 메뉴 항목 하단에 표시할 보조 모델명/설명 (원본 앱: 4 Hydrogen / 4 Neon / 4 카본 등).
    pub fn picker_subtitle(&self) -> String {
        let heading = self.picker_heading().trim();
        let desc = self.description_for_picker.trim();
        if !desc.is_empty() && desc != heading {
            return desc.to_string();
        }
        let title = self.title.trim();
        if !title.is_empty() && title != heading {
            return title.to_string();
        }
        let fallback_desc = self.description.trim();
        if !fallback_desc.is_empty() && fallback_desc != heading {
            fallback_desc.to_string()
        } else {
            String::new()
        }
    }
}

#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize)]
pub struct ModelsResponse {
    #[serde(default)]
    pub mode_picker_title: String,
    #[serde(default)]
    pub tier: String,
    #[serde(default)]
    pub models: Vec<BardModeOption>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize)]
pub struct BotSummary {
    pub id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub description: String,
    #[serde(default)]
    pub starters: Vec<String>,
    #[serde(default)]
    pub is_custom: bool,
}

#[derive(Debug, Clone, Deserialize)]
pub struct BotsResponse {
    #[serde(default)]
    pub bots: Vec<BotSummary>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize)]
pub struct RegisteredDevice {
    #[serde(rename = "DeviceID", default)]
    pub device_id: String,
    #[serde(rename = "DeviceName", default)]
    pub device_name: String,
    #[serde(rename = "RemoteEnabled", default)]
    pub remote_enabled: bool,
    #[serde(rename = "ToolCount", default)]
    pub tool_count: usize,
    #[serde(rename = "Folders", default)]
    pub folders: Option<Vec<String>>,
}

#[derive(Debug, Clone, Deserialize)]
pub struct DevicesResponse {
    #[serde(default)]
    pub devices: Vec<RegisteredDevice>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct RemoteMCPServerStatus {
    #[serde(default)]
    pub server_id: String,
    #[serde(default)]
    pub display_name: String,
    #[serde(default)]
    pub enabled: bool,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct ToolExecEvent {
    #[serde(default)]
    pub session_id: String,
    #[serde(default)]
    pub call_id: String,
    #[serde(default)]
    pub tool_name: String,
    #[serde(default)]
    pub args_brief: String,
    #[serde(default)]
    pub phase: String,
    #[serde(default)]
    pub error: String,
    #[serde(default)]
    pub duration_ms: i64,
    #[serde(default)]
    pub timestamp_unix: i64,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct RemoteStatusSnapshot {
    #[serde(default)]
    pub device_id: String,
    #[serde(default)]
    pub device_name: String,
    #[serde(default)]
    pub remote_enabled: bool,
    #[serde(default)]
    pub punctual_connected: bool,
    #[serde(default)]
    pub active_sessions: Vec<String>,
    #[serde(default)]
    pub running_sessions: Vec<String>,
    #[serde(default)]
    pub current_tool: String,
    #[serde(default)]
    pub current_tool_args: String,
    #[serde(default)]
    pub tool_count: usize,
    #[serde(default)]
    pub connected_folders: Vec<String>,
    #[serde(default)]
    pub mcp_servers: Vec<RemoteMCPServerStatus>,
    #[serde(default)]
    pub recent_events: Vec<ToolExecEvent>,
    #[serde(default)]
    pub last_sync_unix: i64,
    #[serde(default)]
    pub computer_use: Box<ComputerUseState>,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Deserialize, serde::Serialize)]
pub struct ComputerUseApp {
    pub id: String,
    #[serde(default)]
    pub name: String,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub struct ComputerUseConsent {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub session_id: String,
    #[serde(default)]
    pub app: ComputerUseApp,
}

/// 데몬 문지기(`internal/computeruse`)의 상태. 옛 데몬이면 비어 있어 꺼진 것으로 보인다.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(default)]
pub struct ComputerUseState {
    pub enabled: bool,
    pub allow_all_apps: bool,
    pub allowed_apps: Vec<ComputerUseApp>,
    pub blocked_apps: Vec<ComputerUseApp>,
    pub eligibility: String,
    pub active: bool,
    pub session_id: String,
    pub control: String,
    pub request_kind: String,
    pub pending: Option<ComputerUseConsent>,
    pub stopped_reason: String,
    pub fast_mode: bool,
    pub live: LiveInfo,
    /// 계획 모드(실험).
    pub fast_plan: bool,
    /// 이 PC에서는 이름을 읽을 수 없어 계획 모드가 보통 빠른 모드로 돈다.
    pub plan_unready: bool,
    /// 누군가 PC의 접근성 스위치를 켜 두었다. 크롬이 느려질 수 있다.
    pub a11y_on: bool,
    /// 크롬 조종(실험).
    pub chrome: bool,
    pub chrome_has_key: bool,
    /// 크롬 조종을 켰는데 아직 더 필요한 것(key, node, extension).
    pub chrome_need: String,
}

/// 빠른 모드 준비 상태와 이번 달 사용량. 금액은 데몬이 공개 요금으로 어림한 값이다.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(default)]
pub struct LiveInfo {
    pub has_key: bool,
    pub runs: u32,
    pub usd: f64,
}

#[allow(dead_code)]
#[derive(Debug, Clone)]
pub enum RemoteEvent {
    Status(RemoteStatusSnapshot),
    Tool(ToolExecEvent),
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct ConversationSummary {
    #[serde(default)]
    pub conversation_id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub pinned: bool,
    #[serde(default)]
    pub is_agent_chat: bool,
    #[serde(default)]
    pub agent_chat_status: i32,
    #[serde(default)]
    pub conversation_type: i32,
    #[serde(default)]
    pub has_unread: bool,
    #[serde(default)]
    pub in_progress: bool,
    #[serde(default)]
    pub timestamp_unix: i64,
    #[serde(default)]
    pub bot_id: String,
    #[serde(default)]
    pub project_id: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize)]
pub struct ListConversationsResponse {
    #[serde(default)]
    pub conversations: Vec<ConversationSummary>,
    #[serde(default)]
    pub next_page_token: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize)]
pub struct SearchHit {
    pub conversation_id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub snippet: String,
    #[serde(default)]
    pub request_id: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct SearchResponse {
    #[serde(default)]
    pub hits: Vec<SearchHit>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct Notebook {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub emoji: String,
    #[serde(default)]
    pub description: String,
    #[serde(default)]
    pub sources: Vec<String>,
    #[serde(default)]
    pub notes: String,
    #[serde(default)]
    pub source_count: usize,
    #[serde(default)]
    pub is_remote: bool,
    #[serde(default)]
    pub conversation_ids: Vec<String>,
    #[serde(default)]
    pub updated_at_unix: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct NotebooksResponse {
    #[serde(default)]
    pub notebooks: Vec<Notebook>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct ScheduledTask {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub prompt: String,
    #[serde(default)]
    pub schedule_type: String,
    #[serde(default)]
    pub time_of_day: String,
    #[serde(default)]
    pub schedule_desc: String,
    #[serde(default)]
    pub is_remote: bool,
    #[serde(default)]
    pub enabled: bool,
    #[serde(default)]
    pub last_run_unix: i64,
    #[serde(default)]
    pub last_conversation_id: String,
    #[serde(default)]
    pub last_status: String,
    #[serde(default)]
    pub last_excerpt: String,
    #[serde(default)]
    pub created_at_unix: i64,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct RecommendedSchedule {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub description: String,
    #[serde(default)]
    pub prompt: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct SchedulesResponse {
    #[serde(default)]
    pub schedules: Vec<ScheduledTask>,
    #[serde(default)]
    pub recommended: Vec<RecommendedSchedule>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize)]
pub struct ScheduleRunResult {
    #[serde(default)]
    pub ok: bool,
    #[serde(default)]
    pub conversation_id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub excerpt: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize)]
pub struct LibraryEntry {
    pub id: String,
    #[serde(default)]
    pub kind: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub path: String,
    #[serde(default)]
    pub url: String,
    #[serde(default)]
    pub preview: String,
    #[serde(default)]
    pub content_preview: String,
    #[serde(default)]
    pub is_remote: bool,
    #[serde(default)]
    pub conversation_id: String,
    #[serde(default)]
    pub created_at_unix: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct LibraryResponse {
    #[serde(default)]
    pub items: Vec<LibraryEntry>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct UsageBucket {
    #[serde(default)]
    pub bucket_type: i32,
    #[serde(default)]
    pub label: String,
    #[serde(default)]
    pub used_ratio: f32,
    #[serde(default)]
    pub reset_at_unix: i64,
    #[serde(default)]
    pub remaining_val: i64,
    #[serde(default)]
    pub max_val: i64,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct UsageInfo {
    #[serde(default)]
    pub buckets: Vec<UsageBucket>,
    #[serde(default)]
    pub notice_text: String,
    #[serde(default)]
    pub support_url: String,
}

fn default_close_to_tray() -> bool {
    true
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct UIPreferences {
    #[serde(default)]
    pub selected_model_id: String,
    #[serde(default)]
    pub thinking_level: i32,
    #[serde(default)]
    pub theme_mode: String,
    #[serde(default)]
    pub language: String,
    #[serde(default)]
    pub personal_intelligence: bool,
    #[serde(default)]
    pub custom_instructions: String,
    #[serde(default = "default_close_to_tray")]
    pub close_to_tray: bool,
    /// 앱을 켤 때와 새 채팅을 태스크 모드로 시작한다.
    #[serde(default)]
    pub start_in_task_mode: bool,
    #[serde(default)]
    pub sidebar_width: u16,
    /// 작은 창이 보통 모드에서 쓸 모델과 사고 수준. 없으면 앱에서 고른 것을 따른다.
    #[serde(default)]
    pub quick_model_id: String,
    #[serde(default)]
    pub quick_thinking_level: Option<i32>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct ShareResponse {
    #[serde(default)]
    pub ok: bool,
    #[serde(default)]
    pub url: String,
    #[serde(default)]
    pub remote: bool,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct BranchConversationResponse {
    #[serde(default)]
    pub conversation: ConversationSummary,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct RemoteSkill {
    #[serde(default)]
    pub skill_id: String,
    #[serde(default)]
    pub display_name: String,
    #[serde(default)]
    pub description: String,
    #[serde(default)]
    pub enabled: bool,
    #[serde(default)]
    pub is_draft: bool,
    #[serde(default)]
    pub is_shared: bool,
    #[serde(default)]
    pub updated_at_unix: i64,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct ListSkillsResponse {
    #[serde(default)]
    pub skills: Vec<RemoteSkill>,
    #[serde(default)]
    pub next_page_token: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct SetSkillEnabledResponse {
    #[serde(default)]
    pub skill: RemoteSkill,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct QuotaContext {
    #[serde(default)]
    pub mode: i32,
    #[serde(default)]
    pub action: i32,
    #[serde(default)]
    pub user_tier: i32,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct GeminiQuotaItem {
    #[serde(default)]
    pub context: QuotaContext,
    #[serde(default)]
    pub unit: i32,
    #[serde(default)]
    pub percentage: i32,
    #[serde(default)]
    pub next_refill_at_unix: i64,
    #[serde(default)]
    pub available_quota: f32,
    #[serde(default)]
    pub max_quota: f32,
    #[serde(default)]
    pub banner_text: String,
    #[serde(default)]
    pub subtitle_text: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct GeminiQuotaResult {
    #[serde(default)]
    pub quotas: Vec<GeminiQuotaItem>,
    #[serde(default)]
    pub best_bard_mode_for_next_turn: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct TurnAttachment {
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub url: String,
    #[serde(default)]
    pub mime_type: String,
    #[serde(default)]
    pub width: i32,
    #[serde(default)]
    pub height: i32,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct GeneratedImage {
    #[serde(default)]
    pub url: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub placeholder_id: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct TurnArtifact {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub language: String,
    #[serde(default)]
    pub content: String,
    #[serde(default)]
    pub url: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct FollowUpPrompt {
    #[serde(default)]
    pub label: String,
    #[serde(default)]
    pub query: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct ElicitationItem {
    #[serde(default)]
    pub label: String,
    #[serde(default)]
    pub query: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct ElicitationsGroup {
    #[serde(default)]
    pub message: String,
    #[serde(default)]
    pub items: Vec<ElicitationItem>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct ActionCard {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub url: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub description: String,
    #[serde(default)]
    pub details_label: String,
    #[serde(default)]
    pub details_body: String,
    #[serde(default)]
    pub allow_label: String,
    #[serde(default)]
    pub allow_reply: String,
    #[serde(default)]
    pub cancel_label: String,
    #[serde(default)]
    pub cancel_reply: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct ResponseSegmentBreak {
    #[serde(default)]
    pub previous_segment_id: String,
    #[serde(default)]
    pub previous_created_timestamp_micros: i64,
    #[serde(default)]
    pub next_segment_id: String,
    #[serde(default)]
    pub next_created_timestamp_micros: i64,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct CollapsedBrowserBlock {
    #[serde(default)]
    pub state: i32,
    #[serde(default)]
    pub conversation_id: String,
    #[serde(default)]
    pub request_id: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct ImportEntry {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub import_timestamp_unix: i64,
    #[serde(default)]
    pub conversation_ids: Vec<String>,
    #[serde(default)]
    pub conversation_count: usize,
    #[serde(default)]
    pub status: i32,
    #[serde(default)]
    pub status_label: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct ListImportsResponse {
    #[serde(default)]
    pub entries: Vec<ImportEntry>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct ConversationTurn {
    #[serde(default)]
    pub conversation_id: String,
    #[serde(default)]
    pub request_id: String,
    #[serde(default)]
    pub response_id: String,
    #[serde(default)]
    pub user_text: String,
    #[serde(default)]
    pub user_attachments: Vec<TurnAttachment>,
    #[serde(default)]
    pub model_text: String,
    #[serde(default)]
    pub thoughts: String,
    #[serde(default)]
    pub status_text: String,
    #[serde(default)]
    pub tool_activities: Vec<RemoteToolActivity>,
    #[serde(default)]
    pub subagents: Vec<SubagentActivity>,
    #[serde(default)]
    pub generated_images: Vec<GeneratedImage>,
    #[serde(default)]
    pub artifacts: Vec<TurnArtifact>,
    #[serde(default)]
    pub follow_up: Option<FollowUpPrompt>,
    #[serde(default)]
    pub elicitations: Option<ElicitationsGroup>,
    #[serde(default)]
    pub action_cards: Vec<ActionCard>,
    #[serde(default)]
    pub awaiting_input: bool,
    #[serde(default)]
    pub is_scheduled_run: bool,
    #[serde(default)]
    pub scheduled_title: String,
    #[serde(default)]
    pub model_attribution: String,
    #[serde(default)]
    pub model_display_name: String,
    #[serde(default)]
    pub memory_saved: bool,
    #[serde(default)]
    pub segment_breaks: Vec<ResponseSegmentBreak>,
    #[serde(default)]
    pub collapsed_browsers: Vec<CollapsedBrowserBlock>,
    #[serde(default)]
    pub aborted: bool,
    #[serde(default)]
    pub timestamp_unix: i64,
    #[serde(default)]
    pub ask_question: Option<AskQuestionPrompt>,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub struct ListTurnsResponse {
    #[serde(default)]
    pub turns: Vec<ConversationTurn>,
}

#[derive(Debug, Clone, Serialize)]
pub struct ChatStreamRequest {
    pub text: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub conversation_id: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub parent_request_id: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub parent_response_id: String,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub temporary: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub bot_id: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub project_id: String,
    #[serde(skip_serializing_if = "is_zero_i32")]
    pub mode_category: i32,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub mode_variant_id: String,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub skip_thinking: bool,
    #[serde(skip_serializing_if = "is_zero_i32")]
    pub thinking_level: i32,
    #[serde(skip_serializing_if = "is_zero_i32")]
    pub feature_mode: i32,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub personal_intelligence: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub agent_task: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub agent_direct_message: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub target_device_id: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub target_device_name: String,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub file_paths: Vec<String>,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub fast_computer_use: bool,
}

fn is_zero_i32(v: &i32) -> bool {
    *v == 0
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct RemoteToolActivity {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub action: String,
    #[serde(default)]
    pub summary: String,
    #[serde(default)]
    pub explanation: String,
    #[serde(default)]
    pub namespace: String,
    #[serde(default)]
    pub tool_name: String,
    #[serde(default)]
    pub policy_blocked: bool,
}

#[derive(Debug, Clone, Deserialize, Default, PartialEq)]
pub struct SubagentActivity {
    #[serde(default)]
    pub conversation_id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub status_text: String,
    #[serde(default)]
    pub summary: String,
    #[serde(default)]
    pub thought_summary: String,
    #[serde(default)]
    pub completed: bool,
    #[serde(default)]
    pub state: i32,
    /// "stopped"나 "failed". 잘 끝났거나 아직 도는 중이면 비어 있다.
    #[serde(default)]
    pub outcome: String,
    /// 이 PC의 데몬이 맡긴 도우미. 구글 쪽에서 도는 도우미는 답을 멈춰도 계속 돈다.
    #[serde(default)]
    pub local: bool,
    #[serde(default)]
    pub tool_activities: Vec<RemoteToolActivity>,
}

/// 도우미 카드를 어떤 모습으로 보여 줄지.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum SubagentLook {
    Running,
    Done,
    Stopped,
    Failed,
}

impl SubagentActivity {
    /// 도우미가 새 일을 시작했을 때 데몬이 보내는 `state`.
    pub const RUNNING: i32 = 1;
    const STOPPED: &'static str = "stopped";
    const FAILED: &'static str = "failed";

    pub fn look(&self) -> SubagentLook {
        match self.outcome.as_str() {
            _ if !self.completed => SubagentLook::Running,
            Self::STOPPED => SubagentLook::Stopped,
            Self::FAILED => SubagentLook::Failed,
            _ => SubagentLook::Done,
        }
    }

    /// 답을 멈출 때 함께 멈추는 도우미를 멈춘 모습으로 바꾼다.
    pub fn stop_with_parent(&mut self) {
        if self.local && !self.completed {
            self.completed = true;
            self.outcome = Self::STOPPED.into();
        }
    }
}

#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct AskQuestionItem {
    #[serde(default)]
    pub prompt: String,
    #[serde(default)]
    pub options: Vec<String>,
}

/// `ask_question` 도구가 물은 것. `text`는 답 글 끝에서 카드로 바꿀 부분이다.
#[derive(Debug, Clone, Default, Deserialize, PartialEq, Eq)]
pub struct AskQuestionPrompt {
    #[serde(default)]
    pub call_id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub text: String,
    #[serde(default)]
    pub questions: Vec<AskQuestionItem>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Deserialize)]
pub struct ChatStreamChunk {
    #[serde(rename = "type", default)]
    pub kind: String,
    #[serde(default)]
    pub conversation_id: String,
    #[serde(default)]
    pub request_id: String,
    #[serde(default)]
    pub response_id: String,
    #[serde(default)]
    pub text: String,
    #[serde(default)]
    pub delta: String,
    #[serde(default)]
    pub thoughts: String,
    #[serde(default)]
    pub thoughts_delta: String,
    #[serde(default)]
    pub status_text: String,
    #[serde(default)]
    pub tool_activities: Vec<RemoteToolActivity>,
    #[serde(default)]
    pub subagents: Vec<SubagentActivity>,
    #[serde(default)]
    pub artifacts: Vec<TurnArtifact>,
    #[serde(default)]
    pub follow_up: Option<FollowUpPrompt>,
    #[serde(default)]
    pub elicitations: Option<ElicitationsGroup>,
    #[serde(default)]
    pub action_cards: Vec<ActionCard>,
    #[serde(default)]
    pub awaiting_input: bool,
    /// 거짓이면 이 조각은 기다리는지를 말하지 않는다(`awaiting_input`을 믿지 않는다).
    #[serde(default)]
    pub has_task_state: bool,
    /// 이 앱이 아닌 곳에서 멈춘 답이다. 끝난 답(`done`)에만 온다.
    #[serde(default)]
    pub aborted: bool,
    #[serde(default)]
    pub target_device_name: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub model: String,
    #[serde(default)]
    pub model_display_name: String,
    #[serde(default)]
    pub memory_saved: bool,
    #[serde(default)]
    pub segment_breaks: Vec<ResponseSegmentBreak>,
    #[serde(default)]
    pub collapsed_browsers: Vec<CollapsedBrowserBlock>,
    #[serde(default)]
    pub done: bool,
    #[serde(default)]
    pub ask_question: Option<AskQuestionPrompt>,
}

#[derive(Debug, Clone)]
pub enum StreamEvent {
    Chunk(Box<ChatStreamChunk>),
    Done(Box<ChatStreamChunk>),
    Error(String),
}

fn url_encode_query(s: &str) -> String {
    let mut out = String::with_capacity(s.len() * 3);
    for b in s.as_bytes() {
        match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                out.push(*b as char);
            }
            b' ' => out.push_str("%20"),
            _ => out.push_str(&format!("%{:02X}", b)),
        }
    }
    out
}

const MAX_HTTP_BODY_BYTES: usize = 64 * 1024 * 1024;
const IPC_CONNECT_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(5);
const IPC_REQUEST_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(120);

async fn connect_unix_with_timeout(path: &std::path::Path) -> Result<UnixStream, String> {
    tokio::time::timeout(IPC_CONNECT_TIMEOUT, UnixStream::connect(path))
        .await
        .map_err(|_| format!("데몬 소켓 연결 시간 초과 ({})", path.display()))?
        .map_err(|e| format!("데몬 소켓 연결 실패 ({}): {e}", path.display()))
}

async fn send_http_request(
    method: &str,
    path: &str,
    body: Option<&[u8]>,
) -> Result<(u16, bool, Option<usize>, BufReader<UnixStream>), String> {
    let sock = socket_path();
    let mut stream = match connect_unix_with_timeout(&sock).await {
        Ok(s) => {
            cache_socket_path(&sock);
            s
        }
        Err(first_err) => {
            invalidate_socket_path();
            let fresh = resolve_socket_path();
            if fresh != sock {
                let s = connect_unix_with_timeout(&fresh).await?;
                cache_socket_path(&fresh);
                s
            } else {
                return Err(first_err);
            }
        }
    };

    let payload = body.unwrap_or(&[]);
    let mut req = format!(
        "{method} {path} HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n"
    );
    if body.is_some() {
        req.push_str(&format!(
            "Content-Type: application/json\r\nContent-Length: {}\r\n",
            payload.len()
        ));
    }
    req.push_str("\r\n");

    stream
        .write_all(req.as_bytes())
        .await
        .map_err(|e| format!("요청 헤더 전송 실패: {e}"))?;
    if !payload.is_empty() {
        stream
            .write_all(payload)
            .await
            .map_err(|e| format!("요청 본문 전송 실패: {e}"))?;
    }
    stream
        .flush()
        .await
        .map_err(|e| format!("소켓 플러시 실패: {e}"))?;

    let mut reader = BufReader::new(stream);
    let mut status_line = String::new();
    reader
        .read_line(&mut status_line)
        .await
        .map_err(|e| format!("응답 상태 읽기 실패: {e}"))?;
    let status: u16 = status_line
        .split_whitespace()
        .nth(1)
        .and_then(|s| s.parse().ok())
        .ok_or_else(|| format!("잘못된 HTTP 상태 줄: {status_line}"))?;

    let mut chunked = false;
    let mut content_len = None;
    loop {
        let mut line = String::new();
        let n = reader
            .read_line(&mut line)
            .await
            .map_err(|e| format!("응답 헤더 읽기 실패: {e}"))?;
        if n == 0 || line == "\r\n" || line == "\n" {
            break;
        }
        if let Some((k, v)) = line.split_once(':') {
            let kl = k.trim().to_ascii_lowercase();
            let vl = v.trim();
            if kl == "transfer-encoding" && vl.to_ascii_lowercase().contains("chunked") {
                chunked = true;
            } else if kl == "content-length" {
                content_len = vl.parse::<usize>().ok();
            }
        }
    }

    Ok((status, chunked, content_len, reader))
}

async fn read_body_bytes(
    chunked: bool,
    content_len: Option<usize>,
    reader: &mut BufReader<UnixStream>,
) -> Result<Vec<u8>, String> {
    if chunked {
        let mut out = Vec::new();
        loop {
            let mut size_line = String::new();
            let n = reader
                .read_line(&mut size_line)
                .await
                .map_err(|e| format!("chunk 크기 읽기 실패: {e}"))?;
            if n == 0 {
                break;
            }
            let hex = size_line.trim().split(';').next().unwrap_or("0");
            let sz = usize::from_str_radix(hex, 16)
                .map_err(|e| format!("잘못된 chunk 크기 ({hex}): {e}"))?;
            if sz == 0 {
                let mut trail = String::new();
                let _ = reader.read_line(&mut trail).await;
                break;
            }
            if sz > MAX_HTTP_BODY_BYTES || out.len().saturating_add(sz) > MAX_HTTP_BODY_BYTES {
                return Err(format!("응답 본문이 최대 허용 크기({MAX_HTTP_BODY_BYTES}B)를 초과했습니다"));
            }
            let mut buf = vec![0u8; sz];
            reader
                .read_exact(&mut buf)
                .await
                .map_err(|e| format!("chunk 본문 읽기 실패: {e}"))?;
            out.extend_from_slice(&buf);
            let mut crlf = [0u8; 2];
            reader
                .read_exact(&mut crlf)
                .await
                .map_err(|e| format!("chunk 종결 CRLF 읽기 실패: {e}"))?;
        }
        Ok(out)
    } else if let Some(len) = content_len {
        if len > MAX_HTTP_BODY_BYTES {
            return Err(format!("응답 본문이 최대 허용 크기({MAX_HTTP_BODY_BYTES}B)를 초과했습니다"));
        }
        let mut buf = vec![0u8; len];
        reader
            .read_exact(&mut buf)
            .await
            .map_err(|e| format!("응답 본문 읽기 실패: {e}"))?;
        Ok(buf)
    } else {
        let mut out = Vec::new();
        let mut limited = reader.take((MAX_HTTP_BODY_BYTES + 1) as u64);
        limited
            .read_to_end(&mut out)
            .await
            .map_err(|e| format!("응답 본문 EOF 읽기 실패: {e}"))?;
        if out.len() > MAX_HTTP_BODY_BYTES {
            return Err(format!("응답 본문이 최대 허용 크기({MAX_HTTP_BODY_BYTES}B)를 초과했습니다"));
        }
        Ok(out)
    }
}

fn format_http_error(status: u16, body: &[u8]) -> String {
    if let Ok(v) = serde_json::from_slice::<serde_json::Value>(body)
        && let Some(err) = v.get("error").and_then(|e| e.as_str())
    {
        let trimmed = err.trim();
        if !trimmed.is_empty() {
            return trimmed.to_string();
        }
    }
    let text = String::from_utf8_lossy(body);
    let trimmed = text.trim();
    if trimmed.is_empty() {
        format!("HTTP {status}")
    } else {
        format!("HTTP {status}: {trimmed}")
    }
}

async fn request_bytes(method: &str, path: &str, body: Option<&[u8]>) -> Result<Vec<u8>, String> {
    tokio::time::timeout(IPC_REQUEST_TIMEOUT, async {
        let (status, chunked, content_len, mut reader) =
            send_http_request(method, path, body).await?;
        let bytes = read_body_bytes(chunked, content_len, &mut reader).await?;
        if status >= 400 {
            return Err(format_http_error(status, &bytes));
        }
        Ok(bytes)
    })
    .await
    .map_err(|_| format!("IPC 요청 시간 초과 ({method} {path})"))?
}

async fn request_json<T: for<'de> Deserialize<'de>>(
    method: &str,
    path: &str,
    body: Option<&[u8]>,
) -> Result<T, String> {
    let bytes = request_bytes(method, path, body).await?;
    serde_json::from_slice(&bytes).map_err(|e| format!("JSON 파싱 실패: {e}"))
}

pub async fn health() -> Result<HealthResponse, String> {
    request_json("GET", "/health", None).await
}

pub async fn get_profile() -> Result<UserProfile, String> {
    request_json("GET", "/v1/profile", None).await
}

pub async fn get_avatar_bytes() -> Result<Vec<u8>, String> {
    request_bytes("GET", "/v1/profile/avatar", None).await
}

pub async fn list_models() -> Result<ModelsResponse, String> {
    request_json("GET", "/v1/models", None).await
}

pub async fn list_bots() -> Result<BotsResponse, String> {
    request_json("GET", "/v1/bots", None).await
}

pub async fn list_devices() -> Result<DevicesResponse, String> {
    request_json("GET", "/v1/devices", None).await
}

pub async fn get_remote_status() -> Result<RemoteStatusSnapshot, String> {
    request_json("GET", "/v1/remote/status", None).await
}

pub async fn toggle_remote(enabled: bool) -> Result<RemoteStatusSnapshot, String> {
    let body = serde_json::to_vec(&serde_json::json!({ "enabled": enabled }))
        .map_err(|e| e.to_string())?;
    request_json("POST", "/v1/remote/toggle", Some(&body)).await
}

pub async fn patch_computer_use(patch: serde_json::Value) -> Result<Box<ComputerUseState>, String> {
    let body = serde_json::to_vec(&patch).map_err(|e| e.to_string())?;
    request_json("PATCH", "/v1/computer-use", Some(&body)).await
}

/// 컴퓨터 사용에 쓰는 키를 `path`(live-key, chrome-key)에 저장한다. 빈 글이면 지운다.
pub async fn set_computer_use_key(path: &'static str, key: String) -> Result<Box<ComputerUseState>, String> {
    if key.is_empty() {
        return request_json("DELETE", path, None).await;
    }
    let body = serde_json::to_vec(&serde_json::json!({ "key": key })).map_err(|e| e.to_string())?;
    request_json("PUT", path, Some(&body)).await
}

pub async fn list_computer_use_apps() -> Result<Vec<ComputerUseApp>, String> {
    #[derive(Deserialize)]
    struct Apps {
        apps: Vec<ComputerUseApp>,
    }
    let res: Apps = request_json("GET", "/v1/computer-use/apps", None).await?;
    Ok(res.apps)
}

pub async fn answer_computer_use(id: String, decision: &'static str) -> Result<Box<ComputerUseState>, String> {
    let body = serde_json::to_vec(&serde_json::json!({ "id": id, "decision": decision }))
        .map_err(|e| e.to_string())?;
    request_json("POST", "/v1/computer-use/consent", Some(&body)).await
}

pub async fn control_computer_use(action: &'static str) -> Result<Box<ComputerUseState>, String> {
    let body = serde_json::to_vec(&serde_json::json!({ "action": action }))
        .map_err(|e| e.to_string())?;
    request_json("POST", "/v1/computer-use/control", Some(&body)).await
}

pub async fn register_remote() -> Result<RemoteStatusSnapshot, String> {
    request_json("POST", "/v1/remote/register", Some(b"{}")).await
}

pub async fn add_remote_folder(path: String) -> Result<RemoteStatusSnapshot, String> {
    let body = serde_json::to_vec(&serde_json::json!({ "path": path }))
        .map_err(|e| e.to_string())?;
    request_json("POST", "/v1/remote/folders", Some(&body)).await
}

pub async fn remove_remote_folder(path: String) -> Result<RemoteStatusSnapshot, String> {
    let body = serde_json::to_vec(&serde_json::json!({ "path": path }))
        .map_err(|e| e.to_string())?;
    request_json("DELETE", "/v1/remote/folders", Some(&body)).await
}

pub async fn list_conversations(page_size: usize) -> Result<ListConversationsResponse, String> {
    request_json(
        "GET",
        &format!("/v1/conversations?page_size={page_size}"),
        None,
    )
    .await
}

pub async fn list_conversations_page(
    page_size: usize,
    page_token: String,
) -> Result<ListConversationsResponse, String> {
    let enc = url_encode_query(page_token.trim());
    request_json(
        "GET",
        &format!("/v1/conversations?page_size={page_size}&page_token={enc}"),
        None,
    )
    .await
}

pub async fn search_conversations(query: String) -> Result<SearchResponse, String> {
    let q = url_encode_query(query.trim());
    request_json("GET", &format!("/v1/conversations/search?q={q}"), None).await
}

pub async fn list_turns(conv_id: String, page_size: usize) -> Result<ListTurnsResponse, String> {
    let enc_id = url_encode_query(&conv_id);
    request_json(
        "GET",
        &format!("/v1/conversations/{enc_id}/turns?page_size={page_size}"),
        None,
    )
    .await
}

pub async fn delete_conversation(conv_id: String) -> Result<String, String> {
    let enc_id = url_encode_query(&conv_id);
    let _: serde_json::Value =
        request_json("DELETE", &format!("/v1/conversations/{enc_id}"), None).await?;
    Ok(conv_id)
}

pub async fn rename_conversation(conv_id: String, title: String) -> Result<(String, String), String> {
    let enc_id = url_encode_query(&conv_id);
    let body = serde_json::to_vec(&serde_json::json!({ "title": title }))
        .map_err(|e| e.to_string())?;
    let _: serde_json::Value = request_json(
        "PATCH",
        &format!("/v1/conversations/{enc_id}"),
        Some(&body),
    )
    .await?;
    Ok((conv_id, title))
}

pub async fn pin_conversation(conv_id: String, pinned: bool) -> Result<(String, bool), String> {
    let enc_id = url_encode_query(&conv_id);
    let body = serde_json::to_vec(&serde_json::json!({ "pinned": pinned }))
        .map_err(|e| e.to_string())?;
    let _: serde_json::Value = request_json(
        "PATCH",
        &format!("/v1/conversations/{enc_id}"),
        Some(&body),
    )
    .await?;
    Ok((conv_id, pinned))
}

pub async fn list_notebooks() -> Result<NotebooksResponse, String> {
    request_json("GET", "/v1/notebooks", None).await
}

pub async fn upsert_notebook(nb: Notebook) -> Result<Notebook, String> {
    let body = serde_json::to_vec(&nb).map_err(|e| e.to_string())?;
    request_json("POST", "/v1/notebooks", Some(&body)).await
}

pub async fn delete_notebook(id: String) -> Result<String, String> {
    let enc_id = url_encode_query(&id);
    let _: serde_json::Value =
        request_json("DELETE", &format!("/v1/notebooks/{enc_id}"), None).await?;
    Ok(id)
}

pub async fn list_schedules() -> Result<SchedulesResponse, String> {
    request_json("GET", "/v1/schedules", None).await
}

pub async fn create_schedule(task: ScheduledTask) -> Result<ScheduledTask, String> {
    let body = serde_json::to_vec(&task).map_err(|e| e.to_string())?;
    request_json("POST", "/v1/schedules", Some(&body)).await
}

pub async fn patch_schedule(id: String, enabled: bool) -> Result<ScheduledTask, String> {
    let enc_id = url_encode_query(&id);
    let body = serde_json::to_vec(&serde_json::json!({ "enabled": enabled }))
        .map_err(|e| e.to_string())?;
    request_json("PATCH", &format!("/v1/schedules/{enc_id}"), Some(&body)).await
}

pub async fn delete_schedule(id: String) -> Result<String, String> {
    let enc_id = url_encode_query(&id);
    let _: serde_json::Value =
        request_json("DELETE", &format!("/v1/schedules/{enc_id}"), None).await?;
    Ok(id)
}

pub async fn run_schedule_now(id: String) -> Result<ScheduleRunResult, String> {
    let enc_id = url_encode_query(&id);
    request_json("POST", &format!("/v1/schedules/{enc_id}/run"), Some(b"{}")).await
}

pub async fn list_library() -> Result<LibraryResponse, String> {
    request_json("GET", "/v1/library", None).await
}

pub async fn fetch_library_image(url: String) -> Result<Vec<u8>, String> {
    let q = url_encode_query(&url);
    request_bytes("GET", &format!("/v1/library/image?url={q}"), None).await
}

pub async fn get_preferences() -> Result<UIPreferences, String> {
    request_json("GET", "/v1/preferences", None).await
}

pub async fn save_preferences(patch: serde_json::Value) -> Result<UIPreferences, String> {
    let body = serde_json::to_vec(&patch).map_err(|e| e.to_string())?;
    request_json("PATCH", "/v1/preferences", Some(&body)).await
}

pub async fn get_usage() -> Result<UsageInfo, String> {
    request_json("GET", "/v1/usage", None).await
}

pub async fn get_quota() -> Result<GeminiQuotaResult, String> {
    request_json("GET", "/v1/quota", None).await
}

pub async fn list_skills(force_refresh: bool) -> Result<ListSkillsResponse, String> {
    let path = if force_refresh {
        "/v1/skills?refresh=1"
    } else {
        "/v1/skills"
    };
    request_json("GET", path, None).await
}

pub async fn set_skill_enabled(skill_id: String, enabled: bool) -> Result<RemoteSkill, String> {
    let enc_id = url_encode_query(&skill_id);
    let body = serde_json::to_vec(&serde_json::json!({ "enabled": enabled }))
        .map_err(|e| e.to_string())?;
    let resp: SetSkillEnabledResponse =
        request_json("PATCH", &format!("/v1/skills/{enc_id}"), Some(&body)).await?;
    Ok(resp.skill)
}

pub async fn branch_conversation(
    conv_id: String,
    req_id: String,
    resp_id: String,
) -> Result<ConversationSummary, String> {
    let enc_id = url_encode_query(&conv_id);
    let body = serde_json::to_vec(&serde_json::json!({
        "request_id": req_id,
        "response_id": resp_id,
    }))
    .map_err(|e| e.to_string())?;
    let resp: BranchConversationResponse = request_json(
        "POST",
        &format!("/v1/conversations/{enc_id}/branch"),
        Some(&body),
    )
    .await?;
    Ok(resp.conversation)
}

pub async fn share_conversation(conv_id: String, title: String) -> Result<ShareResponse, String> {
    let enc_id = url_encode_query(&conv_id);
    let body = serde_json::to_vec(&serde_json::json!({ "title": title }))
        .map_err(|e| e.to_string())?;
    request_json(
        "POST",
        &format!("/v1/conversations/{enc_id}/share"),
        Some(&body),
    )
    .await
}

pub async fn mark_conversation_unread(
    conv_id: String,
    unread: bool,
) -> Result<(String, bool), String> {
    let enc_id = url_encode_query(&conv_id);
    let body = serde_json::to_vec(&serde_json::json!({ "unread": unread }))
        .map_err(|e| e.to_string())?;
    let _: serde_json::Value = request_json(
        "PATCH",
        &format!("/v1/conversations/{enc_id}"),
        Some(&body),
    )
    .await?;
    Ok((conv_id, unread))
}

pub async fn send_feedback(
    conv_id: String,
    req_id: String,
    resp_id: String,
    positive: bool,
) -> Result<(), String> {
    let body = serde_json::to_vec(&serde_json::json!({
        "conversation_id": conv_id,
        "request_id": req_id,
        "response_id": resp_id,
        "positive": positive,
    }))
    .map_err(|e| e.to_string())?;
    let _: serde_json::Value = request_json("POST", "/v1/feedback", Some(&body)).await?;
    Ok(())
}

pub async fn add_recommended_schedule(
    id: String,
    title: String,
    description: String,
    prompt: String,
) -> Result<String, String> {
    let body = serde_json::to_vec(&serde_json::json!({
        "id": id,
        "title": title,
        "description": description,
        "prompt": prompt,
    }))
    .map_err(|e| e.to_string())?;
    let _: serde_json::Value =
        request_json("POST", "/v1/schedules/recommended", Some(&body)).await?;
    Ok(title)
}

pub async fn add_conversation_to_notebook(
    notebook_id: String,
    conv_id: String,
) -> Result<(), String> {
    let enc_nb = url_encode_query(&notebook_id);
    let body = serde_json::to_vec(&serde_json::json!({ "conversation_id": conv_id }))
        .map_err(|e| e.to_string())?;
    let _: serde_json::Value = request_json(
        "POST",
        &format!("/v1/notebooks/{enc_nb}/conversations"),
        Some(&body),
    )
    .await?;
    Ok(())
}

/// 받던 답을 멈춘다. 서버가 임시 대화는 멈추지 못하므로, 데몬이 PC 쪽에서 막도록 임시 대화인지 알린다.
pub async fn abort_generation(
    conv_id: String,
    req_id: String,
    temporary: bool,
) -> Result<(), String> {
    let body = serde_json::to_vec(&serde_json::json!({
        "conversation_id": conv_id,
        "request_id": req_id,
        "temporary": temporary,
    }))
    .map_err(|e| e.to_string())?;
    let _: serde_json::Value = request_json("POST", "/v1/chat/abort", Some(&body)).await?;
    Ok(())
}

/// 여러 대화방을 한 번에 고정하거나 고정 해제한다(1.153 BatchPinConversations).
#[allow(dead_code)]
pub async fn batch_pin_conversations(
    conversation_ids: Vec<String>,
    pinned: bool,
) -> Result<(), String> {
    let body = serde_json::to_vec(&serde_json::json!({
        "conversation_ids": conversation_ids,
        "pinned": pinned,
    }))
    .map_err(|e| e.to_string())?;
    let _: serde_json::Value =
        request_json("POST", "/v1/conversations/batch-pin", Some(&body)).await?;
    Ok(())
}

/// 외부 AI 대화 가져오기 이력 목록을 조회한다(1.153 ListImports).
pub async fn list_imports(refresh: bool) -> Result<Vec<ImportEntry>, String> {
    let path = if refresh {
        "/v1/imports?refresh=1"
    } else {
        "/v1/imports"
    };
    let resp: ListImportsResponse = request_json("GET", path, None).await?;
    Ok(resp.entries)
}

/// 특정 외부 AI 가져오기 이력을 삭제한다(1.153 DeleteImport).
pub async fn delete_import(import_id: String) -> Result<(), String> {
    let path = format!("/v1/imports/{}", url_encode_query(&import_id));
    let _: serde_json::Value = request_json("DELETE", &path, None).await?;
    Ok(())
}

// =========================================================================
// Gemini 1.156 에이전트 (Monothread 연속 대화 · VegaTasks 백그라운드 실행)
// =========================================================================

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct MonothreadTopicCluster {
    #[serde(default)]
    pub cluster_id: String,
    #[serde(default)]
    pub label: String,
    #[serde(default)]
    pub start_request_id: String,
    #[serde(default)]
    pub end_request_id: String,
    #[serde(default)]
    pub turn_count: i32,
    #[serde(default)]
    pub start_unix: i64,
    #[serde(default)]
    pub end_unix: i64,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct MonothreadTosConsentCard {
    #[serde(default)]
    pub tos_version_no: i64,
    #[serde(default)]
    pub header_text: String,
    #[serde(default)]
    pub bullet_markdown: String,
    #[serde(default)]
    pub footer_markdown: String,
    #[serde(default)]
    pub continue_label: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct MonothreadConnectAppsCard {
    #[serde(default)]
    pub header_text: String,
    #[serde(default)]
    pub body_text: String,
    #[serde(default)]
    pub connect_label: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct MonothreadConversation {
    #[serde(default)]
    pub conversation_id: String,
    #[serde(default)]
    pub turns: Vec<ConversationTurn>,
    #[serde(default)]
    pub older_page_token: String,
    #[serde(default)]
    pub in_flight_request_id: String,
    #[serde(default)]
    pub active_interaction_id: String,
    #[serde(default)]
    pub tos_consent_card: Option<MonothreadTosConsentCard>,
    #[serde(default)]
    pub connect_apps_card: Option<MonothreadConnectAppsCard>,
    #[serde(default)]
    pub topic_clusters: Vec<MonothreadTopicCluster>,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct VegaTask {
    #[serde(default)]
    pub task_id: String,
    #[serde(default)]
    pub revision: i64,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub description: String,
    #[serde(default)]
    pub status: i32,
    #[serde(default)]
    pub status_label: String,
    #[serde(default)]
    pub schedule_summary: String,
    #[serde(default)]
    pub next_run_unix: i64,
    #[serde(default)]
    pub conversation_id: String,
    #[serde(default)]
    pub supports_run_now: bool,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct VegaChoiceOption {
    #[serde(default)]
    pub option_id: String,
    #[serde(default)]
    pub label: String,
    #[serde(default)]
    pub subtitle: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct VegaPendingInput {
    #[serde(default)]
    pub input_id: String,
    #[serde(default)]
    pub action_chip_label: String,
    #[serde(default)]
    pub prompt: String,
    #[serde(default)]
    pub options: Vec<VegaChoiceOption>,
    #[serde(default)]
    pub allow_free_text: bool,
    #[serde(default)]
    pub review_heading: String,
    #[serde(default)]
    pub confirm_label: String,
    #[serde(default)]
    pub pending_hash: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct VegaTrajectoryStep {
    #[serde(default)]
    pub state: i32,
    #[serde(default)]
    pub state_label: String,
    #[serde(default)]
    pub timestamp_unix: i64,
    #[serde(default)]
    pub text: String,
    #[serde(default)]
    pub detail: String,
    #[serde(default)]
    pub narration_markdown: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct VegaTaskRun {
    #[serde(default)]
    pub run_id: String,
    #[serde(default)]
    pub task_id: String,
    #[serde(default)]
    pub revision: i64,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub recurring: bool,
    #[serde(default)]
    pub state: i32,
    #[serde(default)]
    pub state_label: String,
    #[serde(default)]
    pub activity_text: String,
    #[serde(default)]
    pub summary: String,
    #[serde(default)]
    pub pending_input: Option<VegaPendingInput>,
    #[serde(default)]
    pub updated_unix: i64,
    #[serde(default)]
    pub steps: Vec<VegaTrajectoryStep>,
    #[serde(default)]
    pub conversation_id: String,
    #[serde(default)]
    pub can_retry: bool,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct ListVegaTasksResponse {
    #[serde(default)]
    pub tasks: Vec<VegaTask>,
    #[serde(default)]
    pub next_page_token: String,
    #[serde(default)]
    pub total_size: i32,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct ListVegaTaskRunsResponse {
    #[serde(default)]
    pub runs: Vec<VegaTaskRun>,
    #[serde(default)]
    pub next_page_token: String,
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Serialize)]
pub struct VegaTaskActionRequest {
    #[serde(skip_serializing_if = "String::is_empty")]
    pub task_id: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub run_id: String,
    #[serde(skip_serializing_if = "is_zero_i64")]
    pub expected_revision: i64,
    pub action: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub steer_message: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub input_id: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub selected_option_id: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub free_text: String,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub confirmed: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub pending_hash: String,
}

fn is_zero_i64(v: &i64) -> bool {
    *v == 0
}

#[allow(dead_code)]
#[derive(Debug, Clone, Default, Deserialize)]
pub struct VegaTaskActionResponse {
    #[serde(default)]
    pub client_action_id: String,
    #[serde(default)]
    pub code: i32,
    #[serde(default)]
    pub message: String,
    #[serde(default)]
    pub task: Option<VegaTask>,
    #[serde(default)]
    pub run: Option<VegaTaskRun>,
}

/// Gemini 1.156 에이전트 연속 대화(Monothread)를 조회한다.
pub async fn get_agent_monothread(
    conversation_id: String,
    page_size: i32,
    page_token: String,
) -> Result<MonothreadConversation, String> {
    let mut parts = vec![format!("page_size={}", page_size.clamp(1, 100))];
    if !conversation_id.is_empty() {
        parts.push(format!(
            "conversation_id={}",
            url_encode_query(&conversation_id)
        ));
    }
    if !page_token.is_empty() {
        parts.push(format!("page_token={}", url_encode_query(&page_token)));
    }
    let path = format!("/v1/agent/monothread?{}", parts.join("&"));
    request_json("GET", &path, None).await
}

/// Gemini 1.156 에이전트 태스크 실행(VegaTaskRun) 목록을 조회한다.
pub async fn list_agent_runs(refresh: bool) -> Result<Vec<VegaTaskRun>, String> {
    let path = if refresh {
        "/v1/agent/runs?refresh=1"
    } else {
        "/v1/agent/runs"
    };
    let resp: ListVegaTaskRunsResponse = request_json("GET", path, None).await?;
    Ok(resp.runs)
}

/// Gemini 1.156 에이전트 태스크/실행에 제어 액션(pause/resume/run_now/delete/stop_run/retry_run 등)을 적용한다.
pub async fn apply_agent_task_action(
    req: VegaTaskActionRequest,
) -> Result<VegaTaskActionResponse, String> {
    let body = serde_json::to_vec(&req).map_err(|e| e.to_string())?;
    request_json("POST", "/v1/agent/task-action", Some(&body)).await
}

/// 커서 기반 바이트 버퍼로 매 줄 `drain`에 의한 반복 `memmove`를 피하면서 `\n` 단위로 UTF-8 줄을 추출한다.
#[derive(Default)]
struct LineBuffer {
    buf: Vec<u8>,
    offset: usize,
}

impl LineBuffer {
    fn extend_from_slice(&mut self, data: &[u8]) {
        if self.offset > 0 && self.offset == self.buf.len() {
            self.buf.clear();
            self.offset = 0;
        } else if self.offset >= 4096 && self.offset * 2 >= self.buf.len() {
            self.buf.drain(..self.offset);
            self.offset = 0;
        }
        self.buf.extend_from_slice(data);
    }

    fn take_next_utf8_line(&mut self) -> Option<String> {
        let slice = &self.buf[self.offset..];
        let rel_nl = slice.iter().position(|&b| b == b'\n')?;
        let mut line_bytes = &slice[..rel_nl];
        if line_bytes.last() == Some(&b'\r') {
            line_bytes = &line_bytes[..line_bytes.len() - 1];
        }
        let s = String::from_utf8_lossy(line_bytes).into_owned();
        self.offset += rel_nl + 1;
        if self.offset == self.buf.len() {
            self.buf.clear();
            self.offset = 0;
        }
        Some(s)
    }

    fn take_remaining_utf8_line(&mut self) -> Option<String> {
        if self.offset >= self.buf.len() {
            return None;
        }
        let mut line_bytes = &self.buf[self.offset..];
        if line_bytes.last() == Some(&b'\r') {
            line_bytes = &line_bytes[..line_bytes.len() - 1];
        }
        let s = String::from_utf8_lossy(line_bytes).into_owned();
        self.buf.clear();
        self.offset = 0;
        Some(s)
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
struct SseFrame {
    event: String,
    data: String,
}

/// Chunked 또는 Plain HTTP 바디를 공통 크기·CRLF 가드와 `LineBuffer`로 읽어 SSE 이벤트 단위로 반환한다.
struct SseStreamReader<R> {
    reader: R,
    chunked: bool,
    max_chunk_bytes: usize,
    pending: LineBuffer,
    cur_event: String,
    cur_data: String,
    eof: bool,
}

impl<R: AsyncBufRead + Unpin> SseStreamReader<R> {
    fn new(reader: R, chunked: bool) -> Self {
        Self::with_max_chunk_bytes(reader, chunked, MAX_HTTP_BODY_BYTES)
    }

    fn with_max_chunk_bytes(reader: R, chunked: bool, max_chunk_bytes: usize) -> Self {
        Self {
            reader,
            chunked,
            max_chunk_bytes,
            pending: LineBuffer::default(),
            cur_event: String::new(),
            cur_data: String::new(),
            eof: false,
        }
    }

    async fn read_next_piece(&mut self) -> Result<Option<Vec<u8>>, String> {
        if self.chunked {
            let mut size_line = String::new();
            let n = self
                .reader
                .read_line(&mut size_line)
                .await
                .map_err(|e| format!("스트림 읽기 오류: {e}"))?;
            if n == 0 {
                return Ok(None);
            }
            let hex = size_line.trim().split(';').next().unwrap_or("0");
            let sz = usize::from_str_radix(hex, 16)
                .map_err(|e| format!("SSE chunk 크기 파싱 실패 ({hex}): {e}"))?;
            if sz == 0 {
                return Ok(None);
            }
            if sz > self.max_chunk_bytes {
                return Err(format!(
                    "SSE chunk 크기가 최대 허용 한도({}B)를 초과했습니다",
                    self.max_chunk_bytes
                ));
            }
            let mut buf = vec![0u8; sz];
            self.reader
                .read_exact(&mut buf)
                .await
                .map_err(|e| format!("SSE chunk 읽기 실패: {e}"))?;
            let mut crlf = [0u8; 2];
            self.reader
                .read_exact(&mut crlf)
                .await
                .map_err(|e| format!("SSE chunk 종결 CRLF 읽기 실패: {e}"))?;
            if crlf != *b"\r\n" {
                return Err("SSE chunk 종결자가 CRLF가 아닙니다".into());
            }
            Ok(Some(buf))
        } else {
            let mut line = Vec::new();
            let n = self
                .reader
                .read_until(b'\n', &mut line)
                .await
                .map_err(|e| format!("스트림 읽기 오류: {e}"))?;
            if n == 0 {
                return Ok(None);
            }
            if line.len() > self.max_chunk_bytes {
                return Err(format!(
                    "SSE 줄 크기가 최대 허용 한도({}B)를 초과했습니다",
                    self.max_chunk_bytes
                ));
            }
            Ok(Some(line))
        }
    }

    fn apply_sse_line(&mut self, line: &str) {
        if let Some(rest) = line.strip_prefix("event:") {
            self.cur_event = rest.trim().to_string();
        } else if let Some(rest) = line.strip_prefix("data:") {
            if !self.cur_data.is_empty() {
                self.cur_data.push('\n');
            }
            self.cur_data.push_str(rest.trim());
        }
    }

    async fn next_event(&mut self) -> Result<Option<SseFrame>, String> {
        loop {
            while let Some(line) = self.pending.take_next_utf8_line() {
                if line.is_empty() {
                    if !self.cur_data.is_empty() {
                        return Ok(Some(SseFrame {
                            event: std::mem::take(&mut self.cur_event),
                            data: std::mem::take(&mut self.cur_data),
                        }));
                    }
                    self.cur_event.clear();
                } else {
                    self.apply_sse_line(&line);
                }
            }

            if self.eof {
                // EOF 직전 개행 없이 남은 마지막 줄과 미플러시 이벤트를 정리한다.
                if let Some(last_line) = self.pending.take_remaining_utf8_line() {
                    self.apply_sse_line(&last_line);
                }
                if !self.cur_data.is_empty() {
                    return Ok(Some(SseFrame {
                        event: std::mem::take(&mut self.cur_event),
                        data: std::mem::take(&mut self.cur_data),
                    }));
                }
                return Ok(None);
            }

            match self.read_next_piece().await? {
                Some(piece) => self.pending.extend_from_slice(&piece),
                None => self.eof = true,
            }
        }
    }
}

async fn dispatch_chat_sse_event(
    ev: &str,
    data: &str,
    tx: &mut iced::futures::channel::mpsc::Sender<StreamEvent>,
    sent_terminal: &mut bool,
) -> bool {
    if ev == "error" {
        let msg = serde_json::from_str::<serde_json::Value>(data)
            .ok()
            .and_then(|v| v.get("error")?.as_str().map(String::from))
            .unwrap_or_else(|| data.to_string());
        *sent_terminal = true;
        return tx.send(StreamEvent::Error(msg)).await.is_ok();
    }
    match serde_json::from_str::<ChatStreamChunk>(data) {
        Ok(chunk) => {
            let item = if ev == "done" {
                *sent_terminal = true;
                StreamEvent::Done(Box::new(chunk))
            } else {
                StreamEvent::Chunk(Box::new(chunk))
            };
            if tx.send(item).await.is_err() {
                return false;
            }
        }
        Err(e) => {
            if ev == "done" {
                *sent_terminal = true;
                return tx
                    .send(StreamEvent::Error(format!(
                        "스트림 완료 응답(done) JSON 파싱 실패: {e}"
                    )))
                    .await
                    .is_ok();
            }
        }
    }
    true
}

/// Chunked 또는 Plain HTTP 바디에서 SSE 이벤트를 실시간 스트리밍으로 방출한다.
pub fn stream_chat(req: ChatStreamRequest) -> impl Stream<Item = StreamEvent> {
    stream::channel(64, move |mut tx: iced::futures::channel::mpsc::Sender<StreamEvent>| async move {
        let body = match serde_json::to_vec(&req) {
            Ok(b) => b,
            Err(e) => {
                let _ = tx.send(StreamEvent::Error(e.to_string())).await;
                return;
            }
        };

        let (status, chunked, _content_len, reader) =
            match send_http_request("POST", "/v1/chat/stream", Some(&body)).await {
                Ok(v) => v,
                Err(e) => {
                    let _ = tx.send(StreamEvent::Error(e)).await;
                    return;
                }
            };

        if status >= 400 {
            let mut rest = Vec::new();
            let _ = reader.take(64 * 1024).read_to_end(&mut rest).await;
            let _ = tx
                .send(StreamEvent::Error(format_http_error(status, &rest)))
                .await;
            return;
        }

        let mut sse = SseStreamReader::new(reader, chunked);
        let mut sent_terminal = false;

        loop {
            match sse.next_event().await {
                Ok(Some(frame)) => {
                    if !dispatch_chat_sse_event(
                        &frame.event,
                        &frame.data,
                        &mut tx,
                        &mut sent_terminal,
                    )
                    .await
                    {
                        return;
                    }
                }
                Ok(None) => break,
                Err(e) => {
                    sent_terminal = true;
                    let _ = tx.send(StreamEvent::Error(e)).await;
                    break;
                }
            }
        }

        if !sent_terminal {
            let _ = tx
                .send(StreamEvent::Error(
                    "스트림이 완료 신호 없이 종료되었습니다".into(),
                ))
                .await;
        }
    })
    .boxed()
}

/// 데몬 원격 제어 상태 및 실시간 도구 실행 SSE(`/v1/remote/events`)를 자동 재연결하며 구독한다.
pub fn stream_remote_events() -> impl Stream<Item = RemoteEvent> {
    stream::channel(
        32,
        move |mut tx: iced::futures::channel::mpsc::Sender<RemoteEvent>| async move {
            loop {
                if let Ok((status, chunked, _content_len, reader)) =
                    send_http_request("GET", "/v1/remote/events", None).await
                    && status < 400
                {
                    let mut sse = SseStreamReader::new(reader, chunked);
                    while let Ok(Some(frame)) = sse.next_event().await {
                        if frame.event == "status" {
                            if let Ok(snap) =
                                serde_json::from_str::<RemoteStatusSnapshot>(&frame.data)
                                && tx.send(RemoteEvent::Status(snap)).await.is_err()
                            {
                                return;
                            }
                        } else if frame.event == "tool"
                            && let Ok(tool_ev) = serde_json::from_str::<ToolExecEvent>(&frame.data)
                            && tx.send(RemoteEvent::Tool(tool_ev)).await.is_err()
                        {
                            return;
                        }
                    }
                }
                tokio::time::sleep(std::time::Duration::from_secs(3)).await;
            }
        },
    )
    .boxed()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn url_encode_query_handles_korean_and_spaces() {
        assert_eq!(url_encode_query("abc 123"), "abc%20123");
        assert_eq!(url_encode_query("가"), "%EA%B0%80");
    }

    #[test]
    fn 청크_경계_멀티바이트_utf8_줄_복원() {
        let raw = "data: {\"text\":\"한글 스트리밍\"}\r\n\r\n".as_bytes();
        // '한'(3바이트) 중간을 쪼개어 두 청크로 전달해도 손상 없이 복원되어야 한다.
        let split_at = 17;
        let mut pending = LineBuffer::default();
        pending.extend_from_slice(&raw[..split_at]);
        assert!(pending.take_next_utf8_line().is_none());

        pending.extend_from_slice(&raw[split_at..]);
        let line1 = pending.take_next_utf8_line().expect("첫 줄이 추출되어야 함");
        assert_eq!(line1, "data: {\"text\":\"한글 스트리밍\"}");
        let line2 = pending.take_next_utf8_line().expect("빈 구분 줄이 추출되어야 함");
        assert_eq!(line2, "");
    }

    #[test]
    fn 개행_없는_마지막_sse_줄_플러시_및_경로_인코딩() {
        let mut pending = LineBuffer::default();
        pending.extend_from_slice(b"data: {\"done\":true}");
        assert!(pending.take_next_utf8_line().is_none());
        assert_eq!(
            pending.take_remaining_utf8_line().as_deref(),
            Some("data: {\"done\":true}")
        );
        assert!(pending.take_remaining_utf8_line().is_none());
        assert_eq!(url_encode_query("c_1/2?x=1#a"), "c_1%2F2%3Fx%3D1%23a");
    }

    #[test]
    fn localapi_json_계약_및_미래_필드_하위호환_역직렬화() {
        // 1) /health 계약
        let health: HealthResponse = serde_json::from_str(
            r#"{"ok":true,"device_id":"TEST-DEVICE-0001","device_name":"test-ws","socket":"/tmp/a.sock","future_field":123}"#,
        )
        .expect("HealthResponse 역직렬화 성공");
        assert!(health.ok);
        assert_eq!(health.device_name, "test-ws");

        // 2) /v1/preferences 전체 필드 계약
        let prefs: UIPreferences = serde_json::from_str(
            r#"{
                "selected_model_id":"gemini-3-pro",
                "thinking_level":4,
                "theme_mode":"dark",
                "language":"ko",
                "personal_intelligence":true,
                "custom_instructions":"간결하게",
                "close_to_tray":false,
                "start_in_task_mode":true,
                "sidebar_width":320,
                "unknown_future_opt":{"nested":true}
            }"#,
        )
        .expect("UIPreferences 전체 역직렬화 성공");
        assert_eq!(prefs.selected_model_id, "gemini-3-pro");
        assert_eq!(prefs.thinking_level, 4);
        assert!(!prefs.close_to_tray);
        assert!(prefs.start_in_task_mode);
        assert_eq!(prefs.sidebar_width, 320);

        // 3) 구버전 데몬(필드 누락) 하위 호환 기본값 확인
        let minimal: UIPreferences =
            serde_json::from_str("{}").expect("빈 UIPreferences 역직렬화 성공");
        assert!(minimal.close_to_tray);
        assert!(!minimal.start_in_task_mode);
        assert_eq!(minimal.sidebar_width, 0);

        // 4) Gemini 1.153 신규 계약(model_display_name, memory_saved, segment_breaks, collapsed_browsers, imports)
        let turn: ConversationTurn = serde_json::from_str(
            r#"{
                "conversation_id":"c_1",
                "request_id":"r_1",
                "response_id":"rc_1",
                "model_attribution":"Gemini 3",
                "model_display_name":"Gemini 3 Pro",
                "memory_saved":true,
                "segment_breaks":[{"previous_segment_id":"s1","next_segment_id":"s2"}],
                "collapsed_browsers":[{"state":2,"conversation_id":"c_1","request_id":"r_1"}]
            }"#,
        )
        .expect("1.153 ConversationTurn 역직렬화 성공");
        assert_eq!(turn.model_display_name, "Gemini 3 Pro");
        assert!(turn.memory_saved);
        assert_eq!(turn.segment_breaks.len(), 1);
        assert_eq!(turn.collapsed_browsers.len(), 1);

        let imports: ListImportsResponse = serde_json::from_str(
            r#"{"entries":[{"id":"imp_1","import_timestamp_unix":1733500000,"conversation_count":3,"status":2,"status_label":"completed"}]}"#,
        )
        .expect("ListImportsResponse 역직렬화 성공");
        assert_eq!(imports.entries.len(), 1);
        assert_eq!(imports.entries[0].status_label, "completed");
    }

    #[test]
    fn sse_백프레셔로_포화_채널에서_유실_방지_및_수신자_해제_감지() {
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .expect("테스트 런타임 생성");
        rt.block_on(async {
            let (mut tx, mut rx) = iced::futures::channel::mpsc::channel::<StreamEvent>(1);
            let producer = tokio::spawn(async move {
                let mut sent_terminal = false;
                assert!(
                    dispatch_chat_sse_event(
                        "chunk",
                        r#"{"delta":"첫번째"}"#,
                        &mut tx,
                        &mut sent_terminal,
                    )
                    .await
                );
                assert!(!sent_terminal);
                assert!(
                    dispatch_chat_sse_event(
                        "chunk",
                        r#"{"delta":"두번째"}"#,
                        &mut tx,
                        &mut sent_terminal,
                    )
                    .await
                );
                assert!(
                    dispatch_chat_sse_event(
                        "done",
                        r#"{"text":"첫번째두번째","done":true}"#,
                        &mut tx,
                        &mut sent_terminal,
                    )
                    .await
                );
                assert!(sent_terminal);
            });

            let mut received = Vec::new();
            while let Some(ev) = rx.next().await {
                received.push(ev);
            }
            producer.await.expect("프로듀서 정상 종료");
            assert_eq!(received.len(), 3);
            assert!(matches!(&received[0], StreamEvent::Chunk(c) if c.delta == "첫번째"));
            assert!(matches!(&received[1], StreamEvent::Chunk(c) if c.delta == "두번째"));
            assert!(matches!(&received[2], StreamEvent::Done(c) if c.text == "첫번째두번째"));

            // 수신자가 해제된 경우에는 false를 반환해 스트림을 중단한다.
            let (mut tx2, rx2) = iced::futures::channel::mpsc::channel::<StreamEvent>(1);
            drop(rx2);
            let mut sent_terminal = false;
            assert!(
                !dispatch_chat_sse_event(
                    "error",
                    r#"{"error":"boom"}"#,
                    &mut tx2,
                    &mut sent_terminal,
                )
                .await
            );
            assert!(sent_terminal);
        });
    }

    #[test]
    fn 공통_sse_리더_청크_크기_상한_및_crlf_오류_검증() {
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .expect("테스트 런타임 생성");
        rt.block_on(async {
            // 1) 정상 chunked SSE 다중 이벤트 복원
            let ev1 = "event: status\ndata: {\"remote_enabled\":true}\n\n";
            let ev2 = "event: tool\ndata: {\"tool_name\":\"bash\"}\n\n";
            let chunked_raw = format!(
                "{:x}\r\n{}\r\n{:x}\r\n{}\r\n0\r\n\r\n",
                ev1.len(),
                ev1,
                ev2.len(),
                ev2
            );
            let mut reader = SseStreamReader::new(BufReader::new(chunked_raw.as_bytes()), true);
            assert_eq!(
                reader.next_event().await.unwrap(),
                Some(SseFrame {
                    event: "status".into(),
                    data: "{\"remote_enabled\":true}".into(),
                })
            );
            assert_eq!(
                reader.next_event().await.unwrap(),
                Some(SseFrame {
                    event: "tool".into(),
                    data: "{\"tool_name\":\"bash\"}".into(),
                })
            );
            assert_eq!(reader.next_event().await.unwrap(), None);

            // 2) MAX_HTTP_BODY_BYTES 초과 청크 크기 거부 (메모리 할당 전 즉시 차단)
            let oversized = format!("{:x}\r\n", MAX_HTTP_BODY_BYTES + 1);
            let mut over_reader = SseStreamReader::new(BufReader::new(oversized.as_bytes()), true);
            let err = over_reader
                .next_event()
                .await
                .expect_err("최대 청크 크기 초과 시 오류 반환");
            assert!(err.contains("최대 허용 한도"), "err={err}");

            // 3) 청크 종결 CRLF 누락/오류 감지
            let truncated_crlf = b"4\r\ndata";
            let mut crlf_reader = SseStreamReader::new(BufReader::new(&truncated_crlf[..]), true);
            let crlf_err = crlf_reader
                .next_event()
                .await
                .expect_err("CRLF 누락 시 오류 반환");
            assert!(crlf_err.contains("CRLF"), "crlf_err={crlf_err}");

            let bad_crlf = b"4\r\ndataXX";
            let mut bad_crlf_reader = SseStreamReader::new(BufReader::new(&bad_crlf[..]), true);
            let bad_err = bad_crlf_reader
                .next_event()
                .await
                .expect_err("잘못된 CRLF 시 오류 반환");
            assert!(bad_err.contains("CRLF"), "bad_err={bad_err}");

            // 4) Plain SSE 개행 없는 마지막 줄 플러시
            let plain_raw = b"event: done\ndata: {\"ok\":true}";
            let mut plain_reader = SseStreamReader::new(BufReader::new(&plain_raw[..]), false);
            assert_eq!(
                plain_reader.next_event().await.unwrap(),
                Some(SseFrame {
                    event: "done".into(),
                    data: "{\"ok\":true}".into(),
                })
            );
            assert_eq!(plain_reader.next_event().await.unwrap(), None);
        });
    }

    #[test]
    fn 신규_v150_dto_하위호환_역직렬화() {
        let br: BranchConversationResponse = serde_json::from_str(
            r#"{"conversation":{"conversation_id":"c_br","title":"분기됨","unknown_field":1}}"#,
        )
        .expect("BranchConversationResponse 파싱");
        assert_eq!(br.conversation.conversation_id, "c_br");
        assert_eq!(br.conversation.title, "분기됨");

        let sk: ListSkillsResponse = serde_json::from_str(
            r#"{"skills":[{"skill_id":"s1","display_name":"리뷰어","enabled":true,"is_shared":true,"extra":42}]}"#,
        )
        .expect("ListSkillsResponse 파싱");
        assert_eq!(sk.skills.len(), 1);
        assert!(sk.skills[0].enabled);
        assert!(sk.skills[0].is_shared);

        let qt: GeminiQuotaResult = serde_json::from_str(
            r#"{"quotas":[{"unit":2,"percentage":0,"available_quota":11999,"max_quota":12000,"banner_text":"정상"}],"best_bard_mode_for_next_turn":"neon"}"#,
        )
        .expect("GeminiQuotaResult 파싱");
        assert_eq!(qt.quotas.len(), 1);
        assert_eq!(qt.quotas[0].available_quota, 11999.0);
        assert_eq!(qt.best_bard_mode_for_next_turn, "neon");
    }

    #[test]
    fn sse_done_json_파싱_실패시_명시적_오류_전달() {
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .expect("테스트 런타임 생성");
        rt.block_on(async {
            let (mut tx, mut rx) = iced::futures::channel::mpsc::channel::<StreamEvent>(4);
            let mut sent_terminal = false;
            assert!(
                dispatch_chat_sse_event("done", "{broken-json", &mut tx, &mut sent_terminal).await
            );
            assert!(sent_terminal);
            let ev = rx.next().await.expect("파싱 실패 오류 이벤트 수신");
            assert!(
                matches!(ev, StreamEvent::Error(ref msg) if msg.contains("JSON 파싱 실패")),
                "예상과 다른 이벤트: {ev:?}"
            );
        });
    }

    #[test]
    fn http_오류_json_본문에서_error_필드만_추출() {
        assert_eq!(
            format_http_error(
                502,
                r#"{"error":"gRPC 오류 (status=13, msg=Dependency RPC failed)"}"#.as_bytes(),
            ),
            "gRPC 오류 (status=13, msg=Dependency RPC failed)"
        );
        assert_eq!(
            format_http_error(502, b"Bad Gateway"),
            "HTTP 502: Bad Gateway"
        );
        assert_eq!(format_http_error(503, b"   "), "HTTP 503");
    }

    #[test]
    fn 신규_v156_에이전트_dto_하위호환_역직렬화() {
        let mono: MonothreadConversation = serde_json::from_str(
            r#"{"conversation_id":"c_mono_1","turns":[],"older_page_token":"tok1","topic_clusters":[{"cluster_id":"cl1","label":"Morning Brief","turn_count":2}],"unknown_v157":true}"#,
        )
        .expect("MonothreadConversation 파싱");
        assert_eq!(mono.conversation_id, "c_mono_1");
        assert_eq!(mono.older_page_token, "tok1");
        assert_eq!(mono.topic_clusters.len(), 1);
        assert_eq!(mono.topic_clusters[0].label, "Morning Brief");

        let runs: ListVegaTaskRunsResponse = serde_json::from_str(
            r#"{"runs":[{"run_id":"r1","task_id":"t1","title":"Digest","state":2,"state_label":"running","activity_text":"Searching","steps":[{"state":2,"state_label":"done","text":"Fetched"}]}]}"#,
        )
        .expect("ListVegaTaskRunsResponse 파싱");
        assert_eq!(runs.runs.len(), 1);
        assert_eq!(runs.runs[0].state_label, "running");
        assert_eq!(runs.runs[0].steps.len(), 1);

        let req = ChatStreamRequest {
            text: "hello".into(),
            conversation_id: "c_mono_1".into(),
            parent_request_id: String::new(),
            parent_response_id: String::new(),
            temporary: false,
            bot_id: String::new(),
            project_id: String::new(),
            mode_category: 0,
            mode_variant_id: String::new(),
            skip_thinking: false,
            thinking_level: 0,
            feature_mode: 0,
            personal_intelligence: false,
            agent_task: true,
            agent_direct_message: true,
            target_device_id: String::new(),
            target_device_name: String::new(),
            file_paths: Vec::new(),
            fast_computer_use: false,
        };
        let encoded = serde_json::to_string(&req).expect("ChatStreamRequest 직렬화");
        assert!(encoded.contains("\"agent_direct_message\":true"));
    }

    #[test]
    fn subagent_activity_deserializes_and_defaults_when_omitted() {
        let turn: ConversationTurn = serde_json::from_str(
            r#"{
                "subagents": [{
                    "conversation_id": "sub_1",
                    "title": "Researcher",
                    "status_text": "Searching",
                    "summary": "Found 3 docs",
                    "thought_summary": "Comparing sources",
                    "completed": true,
                    "state": 2,
                    "tool_activities": [{"id": "t1", "name": "search", "explanation": "web query"}]
                }]
            }"#,
        )
        .expect("ConversationTurn with subagents");
        assert_eq!(turn.subagents.len(), 1);
        assert_eq!(turn.subagents[0].conversation_id, "sub_1");
        assert_eq!(turn.subagents[0].title, "Researcher");
        assert!(turn.subagents[0].completed);
        assert_eq!(turn.subagents[0].state, 2);
        assert_eq!(turn.subagents[0].tool_activities.len(), 1);

        let chunk: ChatStreamChunk = serde_json::from_str(
            r#"{
                "subagents": [{
                    "conversation_id": "sub_2",
                    "title": "Coder",
                    "status_text": "Editing"
                }]
            }"#,
        )
        .expect("ChatStreamChunk with subagents");
        assert_eq!(chunk.subagents.len(), 1);
        assert_eq!(chunk.subagents[0].conversation_id, "sub_2");
        assert!(!chunk.subagents[0].completed);

        let legacy_turn: ConversationTurn =
            serde_json::from_str(r#"{}"#).expect("legacy ConversationTurn");
        assert!(legacy_turn.subagents.is_empty());

        let legacy_chunk: ChatStreamChunk =
            serde_json::from_str(r#"{}"#).expect("legacy ChatStreamChunk");
        assert!(legacy_chunk.subagents.is_empty());
    }
}
