mod ask_question;
mod capture;
mod chat_view;
mod computer_use;
mod filepicker;
mod glow;
mod hotkey;
mod i18n;
mod icons;
mod ipc;
mod loading;
mod markdown_view;
mod mention;
mod modals;
mod pages;
mod popovers;
mod quick;
mod selectable_text;
mod sidebar;
#[cfg(test)]
mod snapshots;
mod theme;
mod tray;

use capture::VoiceRecorder;
use i18n::{LanguagePref, Locale, pick, t};
use iced::widget::{
    button, canvas, container, image, markdown, mouse_area, operation, row, space, stack,
    text_editor,
};
use iced::{
    Background, Border, Color, Element, Event, Fill, Length, Size, Subscription, Task, Theme,
    clipboard, event, keyboard, mouse, system, task, time, window,
};
use ipc::{
    BardModeOption, BotSummary, BotsResponse, ChatStreamChunk, ChatStreamRequest,
    CollapsedBrowserBlock, ConversationSummary, ConversationTurn, DevicesResponse,
    ActionCard, ElicitationsGroup, FollowUpPrompt, GeminiQuotaResult, GeneratedImage, HealthResponse,
    ImportEntry, LibraryEntry, LibraryResponse, ListConversationsResponse, ListSkillsResponse,
    ListTurnsResponse, ModelsResponse, MonothreadConversation, MonothreadTopicCluster, Notebook,
    NotebooksResponse, RecommendedSchedule, RegisteredDevice, RemoteEvent, RemoteSkill,
    RemoteStatusSnapshot, RemoteToolActivity, ResponseSegmentBreak, ScheduleRunResult,
    ScheduledTask, SchedulesResponse, SearchHit, SearchResponse, ShareResponse, StreamEvent,
    SubagentActivity, TurnArtifact, TurnAttachment, UIPreferences, UsageInfo, UserProfile,
    VegaTaskActionRequest, VegaTaskActionResponse, VegaTaskRun,
};
use std::collections::{HashMap, HashSet, VecDeque};
use std::path::PathBuf;
use std::time::{Duration, Instant};
use theme::{AppTheme, ThemeMode, font_regular};

pub(crate) const CHAT_SCROLL_ID: &str = "chat_scroll";

/// 스트리밍 중 구조가 바뀌는 마크다운을 다시 파싱하는 최소 간격.
const STREAM_REPARSE_INTERVAL: Duration = Duration::from_millis(80);

/// 채팅 스크롤 영역이 알려 주는 현재 위치.
#[derive(Debug, Clone, Copy, PartialEq)]
pub(crate) struct ChatViewport {
    /// 상대 위치(0 = 맨 위, 1 = 맨 아래).
    pub(crate) rel_y: f32,
    /// 맨 위에서부터의 스크롤 위치(px).
    pub(crate) abs_y: f32,
    /// 맨 아래까지 남은 거리(px).
    pub(crate) gap: f32,
    /// 내용이 화면보다 충분히 길어 ↓ 버튼을 보일 만한지.
    pub(crate) overflow: bool,
}
pub(crate) const SEARCH_INPUT_ID: &str = "search_modal_input";
pub(crate) const WELCOME_MAX_WIDTH: f32 = 660.0;
pub(crate) const CONTENT_MAX_WIDTH: f32 = 760.0;
pub(crate) const SIDEBAR_DEFAULT_WIDTH: f32 = 284.0;
pub(crate) const SIDEBAR_MIN_WIDTH: f32 = 220.0;
pub(crate) const SIDEBAR_MAX_WIDTH: f32 = 480.0;
const SIDEBAR_MAIN_MIN_RESERVE: f32 = 360.0;
const MAX_IMAGE_CACHE_ENTRIES: usize = 96;
const MAX_IMAGE_CACHE_BYTES: usize = 96 * 1024 * 1024;
const MAX_FAILED_IMAGE_KEYS: usize = 256;

// 기능 모드 코드 (서버 채팅 옵션 연동)
pub(crate) const FEATURE_MODE_DEEP_RESEARCH: i32 = 1;

// Gemini 1.153 공식 외부 AI 메모리 추출 프롬프트(V4)
const IMPORT_EXTERNAL_AI_EXPORT_PROMPT: &str = "\
You are helping me import context from one AI assistant to another. Your job is to go through our past conversations and sum up what you know about me.

In the output, please avoid using any first-person pronouns (I, my, me, mine) and any second-person pronouns (you, your, yours). Instead, refer to the individual you have learned about as \"the user\" or use neutral phrasing.

Preserve the user's words verbatim where possible, especially for instructions and preferences.

Categories (output in this order):
1. Demographics Information: Preferred names, profession, education, and general residence.
2. Interests & Preferences: Sustained, active engagements (not just owning an object or a one-time purchase).
3. Relationships: Confirmed, sustained relationships.
4. Dated Events, Projects & Plans: A log of significant, recent activities.
5. Instructions: Rules I've explicitly asked you to follow going forward, \"always do X\", \"never do Y\", and corrections to your behavior. Only include rules from stored memories, not from conversations.

Format:
Divide the content into the labeled section using the categories above. Try to include verbatim quotes from my prompts that justify each entry.

Output:
- Output ONLY the requested information. Do not include any conversational filler, intro text, or sign-offs.

Finally, complete the sentence \"Imported from: <name>\", where name is ChatGPT, Claude, Grok, etc. This must be the absolute final text in your response.";
pub(crate) const FEATURE_MODE_CANVAS: i32 = 2;
pub(crate) const FEATURE_MODE_FLASHCARDS: i32 = 9;
pub(crate) const FEATURE_MODE_QUIZ: i32 = 10;
pub(crate) const FEATURE_MODE_VIDEO: i32 = 11;
pub(crate) const FEATURE_MODE_IMAGE: i32 = 14;
pub(crate) const FEATURE_MODE_MUSIC: i32 = 21;
pub(crate) const FEATURE_MODE_GUIDED_LEARNING: i32 = 24;

// 사고 수준 코드
pub(crate) const THINKING_LOW: i32 = 1;
pub(crate) const THINKING_HIGH: i32 = 2;
pub(crate) const THINKING_MEDIUM: i32 = 4;

/// 묻고 고치며 이어 가는 도구라 같은 채팅에서 계속 켜 두는가. 나머지는 한 번 보내면 꺼진다.
fn feature_mode_stays_on(mode: i32) -> bool {
    matches!(mode, FEATURE_MODE_GUIDED_LEARNING | FEATURE_MODE_CANVAS)
}

pub(crate) fn feature_mode_label(mode: i32) -> Option<&'static str> {
    match mode {
        FEATURE_MODE_DEEP_RESEARCH => Some("Deep Research"),
        FEATURE_MODE_CANVAS => Some("Canvas"),
        FEATURE_MODE_FLASHCARDS => Some("플래시카드"),
        FEATURE_MODE_QUIZ => Some("퀴즈"),
        FEATURE_MODE_VIDEO => Some("동영상 만들기"),
        FEATURE_MODE_IMAGE => Some("이미지 생성"),
        FEATURE_MODE_MUSIC => Some("음악 만들기"),
        FEATURE_MODE_GUIDED_LEARNING => Some("가이드 학습"),
        _ => None,
    }
}

fn main() -> iced::Result {
    let mut launch_mode = match tray::LaunchMode::from_args(std::env::args()) {
        Ok(mode) => mode,
        Err(help) => {
            print!("{help}");
            return Ok(());
        }
    };

    if let tray::LaunchMode::Ask(ask) = launch_mode {
        // 창 위에 띄울 수 없는 데스크톱이면 앱 창을 대신 연다. 데몬이 부른 것이면 조용히 끝낸다.
        if quick::launch(ask) || ask == quick::Ask::Watch {
            return Ok(());
        }
        launch_mode = tray::LaunchMode::Normal;
    }

    if tray::try_activate_existing_instance(launch_mode) {
        return Ok(());
    }

    let _ = capture::cleanup_stale_media_files();

    let start_hidden = launch_mode == tray::LaunchMode::StartInTray;
    let open_settings = launch_mode == tray::LaunchMode::Settings;
    let boot = move || {
        let (app, start) = App::new(start_hidden);
        if open_settings {
            return (app, start.chain(Task::done(Message::OpenSettingsModal)));
        }
        (app, start)
    };
    iced::daemon(boot, App::update, App::view)
        .title(App::title)
        .subscription(App::subscription)
        .theme(App::theme)
        .default_font(font_regular())
        .run()
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Role {
    User,
    Model,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum ActiveSection {
    Chat,
    Library,
    Images,
    Schedules,
    Student,
    Notebooks,
    GemsHub,
    Videos,
    Personalize,
    UsageLimits,
    Gem(String),
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum ComposerMode {
    Chat,
    Task,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum ConvFilter {
    All,
    Ready,
    NeedsAttention,
    InProgress,
    PinnedOnly,
}

impl ConvFilter {
    pub(crate) fn label(self) -> &'static str {
        match self {
            Self::All => "전체",
            Self::Ready => "준비됨",
            Self::NeedsAttention => "확인 필요",
            Self::InProgress => "진행 중",
            Self::PinnedOnly => "고정됨",
        }
    }
}

pub(crate) struct ChatMessage {
    pub(crate) role: Role,
    pub(crate) raw_text: String,
    pub(crate) markdown: markdown_view::ParsedMarkdown,
    pub(crate) thoughts: String,
    pub(crate) thoughts_expanded: Option<bool>,
    pub(crate) model_name: String,
    pub(crate) model_display_name: String,
    pub(crate) memory_saved: bool,
    pub(crate) segment_breaks: Vec<ResponseSegmentBreak>,
    pub(crate) collapsed_browsers: Vec<CollapsedBrowserBlock>,
    pub(crate) request_id: String,
    pub(crate) response_id: String,
    pub(crate) status_text: String,
    pub(crate) tool_activities: Vec<RemoteToolActivity>,
    pub(crate) subagents: Vec<SubagentActivity>,
    pub(crate) expanded_subagents: HashSet<usize>,
    /// 사용자가 명시적으로 선택한 도구 활동 카드 펼침 상태(`None`이면 기본 동작: 실행 중 펼침, 그 외 접힘).
    pub(crate) tools_expanded: Option<bool>,
    pub(crate) target_device_name: String,
    pub(crate) attachments: Vec<String>,
    pub(crate) attachment_paths: Vec<PathBuf>,
    pub(crate) attachment_items: Vec<TurnAttachment>,
    pub(crate) generated_images: Vec<GeneratedImage>,
    pub(crate) artifacts: Vec<TurnArtifact>,
    pub(crate) artifact_metas: Vec<markdown_view::ArtifactRenderMeta>,
    pub(crate) follow_up: Option<FollowUpPrompt>,
    pub(crate) elicitations: Option<ElicitationsGroup>,
    pub(crate) action_cards: Vec<ActionCard>,
    pub(crate) action_card_details_expanded: bool,
    pub(crate) awaiting_input: bool,
    pub(crate) worked_secs: Option<u64>,
    pub(crate) is_scheduled_run: bool,
    pub(crate) scheduled_title: String,
    pub(crate) aborted: bool,
    pub(crate) timestamp_unix: i64,
    pub(crate) ask: Option<ask_question::AskCard>,
    /// 답 글 전부가 질문이라, 카드로 바꾸고 나면 따로 보일 글이 없다.
    pub(crate) ask_shows_all_text: bool,
    /// 바로 앞 질문 카드에 답으로 보이므로 말풍선은 그리지 않는다.
    pub(crate) shown_in_ask_card: bool,
}

impl ChatMessage {
    fn user(text: String, attachments: Vec<String>) -> Self {
        Self {
            role: Role::User,
            raw_text: text,
            markdown: markdown_view::ParsedMarkdown::empty(),
            thoughts: String::new(),
            thoughts_expanded: None,
            model_name: String::new(),
            model_display_name: String::new(),
            memory_saved: false,
            segment_breaks: Vec::new(),
            collapsed_browsers: Vec::new(),
            request_id: String::new(),
            response_id: String::new(),
            status_text: String::new(),
            tool_activities: Vec::new(),
            subagents: Vec::new(),
            expanded_subagents: HashSet::new(),
            tools_expanded: None,
            target_device_name: String::new(),
            attachments,
            attachment_paths: Vec::new(),
            attachment_items: Vec::new(),
            generated_images: Vec::new(),
            artifacts: Vec::new(),
            artifact_metas: Vec::new(),
            follow_up: None,
            elicitations: None,
            action_cards: Vec::new(),
            action_card_details_expanded: false,
            awaiting_input: false,
            worked_secs: None,
            is_scheduled_run: false,
            scheduled_title: String::new(),
            aborted: false,
            timestamp_unix: 0,
            ask: None,
            ask_shows_all_text: false,
            shown_in_ask_card: false,
        }
    }

    fn model(text: String, thoughts: String, model_name: String) -> Self {
        let md = markdown_view::ParsedMarkdown::parse(&text);
        Self {
            role: Role::Model,
            raw_text: text,
            markdown: md,
            thoughts,
            thoughts_expanded: None,
            model_name,
            model_display_name: String::new(),
            memory_saved: false,
            segment_breaks: Vec::new(),
            collapsed_browsers: Vec::new(),
            request_id: String::new(),
            response_id: String::new(),
            status_text: String::new(),
            tool_activities: Vec::new(),
            subagents: Vec::new(),
            expanded_subagents: HashSet::new(),
            tools_expanded: None,
            target_device_name: String::new(),
            attachments: Vec::new(),
            attachment_paths: Vec::new(),
            attachment_items: Vec::new(),
            generated_images: Vec::new(),
            artifacts: Vec::new(),
            artifact_metas: Vec::new(),
            follow_up: None,
            elicitations: None,
            action_cards: Vec::new(),
            action_card_details_expanded: false,
            awaiting_input: false,
            worked_secs: None,
            is_scheduled_run: false,
            scheduled_title: String::new(),
            aborted: false,
            timestamp_unix: 0,
            ask: None,
            ask_shows_all_text: false,
            shown_in_ask_card: false,
        }
    }

    fn set_artifacts(&mut self, artifacts: Vec<TurnArtifact>) {
        self.artifact_metas = artifacts
            .iter()
            .map(markdown_view::ArtifactRenderMeta::from_artifact)
            .collect();
        self.artifacts = artifacts;
    }

    pub(crate) fn primary_action_card(&self) -> Option<&ActionCard> {
        self.action_cards
            .iter()
            .find(|c| {
                !c.title.trim().is_empty()
                    || !c.description.trim().is_empty()
                    || !c.details_body.trim().is_empty()
            })
            .or_else(|| self.action_cards.first())
    }

    pub(crate) fn action_card_reply(&self, allow: bool) -> Option<String> {
        if !self.awaiting_input {
            return None;
        }
        let card = self.primary_action_card()?;
        let server_reply = if allow {
            card.allow_reply.trim()
        } else {
            card.cancel_reply.trim()
        };
        if !server_reply.is_empty() {
            Some(server_reply.to_string())
        } else if allow {
            Some("Allow".to_string())
        } else {
            Some("Cancel".to_string())
        }
    }

    pub(crate) fn display_model_label(&self) -> &str {
        if !self.model_display_name.trim().is_empty() {
            self.model_display_name.trim()
        } else {
            self.model_name.trim()
        }
    }

    fn append_raw_text(&mut self, delta: &str, full_text: &str) {
        if !delta.is_empty() && (full_text.is_empty() || full_text.starts_with(&self.raw_text)) {
            self.raw_text.push_str(delta);
        } else if !full_text.is_empty() && full_text != self.raw_text {
            self.raw_text = full_text.to_string();
        }
    }

    fn push_delta(&mut self, delta: &str, full_text: &str, defer_reparse: bool) -> bool {
        if !delta.is_empty() && (full_text.is_empty() || full_text.starts_with(&self.raw_text)) {
            let prev_ended_star = self.raw_text.ends_with('*');
            self.raw_text.push_str(delta);
            self.markdown
                .push_delta(prev_ended_star, delta, &self.raw_text, defer_reparse)
        } else if !full_text.is_empty() && full_text != self.raw_text {
            self.raw_text = full_text.to_string();
            if defer_reparse {
                true
            } else {
                self.markdown = markdown_view::ParsedMarkdown::parse(&self.raw_text);
                false
            }
        } else {
            false
        }
    }
}

fn merge_subagents(dst: &mut Vec<SubagentActivity>, incoming: &[SubagentActivity]) {
    for item in incoming {
        let existing = dst.iter_mut().find(|cur| {
            if !item.conversation_id.is_empty() {
                cur.conversation_id == item.conversation_id
            } else {
                !item.title.is_empty() && cur.title == item.title
            }
        });
        if let Some(cur) = existing {
            if cur.completed && item.state == SubagentActivity::RUNNING {
                // 끝났던 도우미가 새 일을 시작했다. 지난 일의 결과를 새 일의 결과로 보이게 두지 않는다.
                cur.completed = false;
                cur.outcome.clear();
                cur.summary.clear();
                cur.status_text.clear();
            }
            if !item.conversation_id.is_empty() {
                cur.conversation_id = item.conversation_id.clone();
            }
            if !item.title.is_empty() {
                cur.title = item.title.clone();
            }
            if !item.status_text.is_empty() {
                cur.status_text = item.status_text.clone();
            }
            if !item.summary.is_empty() {
                cur.summary = item.summary.clone();
            }
            if !item.thought_summary.is_empty() {
                cur.thought_summary = item.thought_summary.clone();
            }
            cur.completed = cur.completed || item.completed;
            if !item.outcome.is_empty() {
                cur.outcome = item.outcome.clone();
            }
            cur.local = cur.local || item.local;
            if item.state != 0 {
                cur.state = item.state;
            }
            for act in &item.tool_activities {
                let tool_exists = cur.tool_activities.iter_mut().find(|existing_act| {
                    (!act.id.is_empty() && existing_act.id == act.id)
                        || (act.id.is_empty()
                            && existing_act.name == act.name
                            && existing_act.explanation == act.explanation)
                });
                if let Some(existing_act) = tool_exists {
                    *existing_act = act.clone();
                } else {
                    cur.tool_activities.push(act.clone());
                }
            }
        } else {
            dst.push(item.clone());
        }
    }
}

/// 대화 턴 재조회(`TurnsLoaded`) 전후로 보존할 모델 메시지별 접기/펴기 UI 상태.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
struct MessageExpandState {
    tools_expanded: Option<bool>,
    thoughts_expanded: Option<bool>,
    /// 답을 받는 동안 잰 시간. 서버에는 없어서 다시 읽으면 사라진다.
    worked_secs: Option<u64>,
    /// 펼친 도우미 카드의 대화 번호. 다시 읽으면 카드 순서가 바뀔 수 있어 자리로 기억하지 않는다.
    subagents: Vec<String>,
}

impl MessageExpandState {
    fn of(m: &ChatMessage) -> Self {
        Self {
            tools_expanded: m.tools_expanded,
            thoughts_expanded: m.thoughts_expanded,
            worked_secs: m.worked_secs,
            subagents: m
                .expanded_subagents
                .iter()
                .filter_map(|&i| m.subagents.get(i))
                .map(|sub| sub.conversation_id.clone())
                .collect(),
        }
    }

    fn has_override(&self) -> bool {
        self.tools_expanded.is_some()
            || self.thoughts_expanded.is_some()
            || self.worked_secs.is_some()
            || !self.subagents.is_empty()
    }

    fn apply_to(&self, m: &mut ChatMessage) {
        m.tools_expanded = self.tools_expanded;
        m.thoughts_expanded = self.thoughts_expanded;
        m.worked_secs = self.worked_secs;
        m.expanded_subagents = (0..m.subagents.len())
            .filter(|&i| self.subagents.contains(&m.subagents[i].conversation_id))
            .collect();
    }
}

/// 기존 메시지 목록에서 사용자가 선택한 접기/펴기 상태를 추출해 새 턴에 매칭·복원한다.
#[derive(Default)]
struct ExpandedStateSnapshot {
    by_response_id: HashMap<String, MessageExpandState>,
    by_request_id: HashMap<String, MessageExpandState>,
    by_model_ordinal: Vec<(bool, MessageExpandState)>,
}

impl ExpandedStateSnapshot {
    fn capture(messages: &[ChatMessage]) -> Self {
        let has_any_override = messages.iter().any(|m| {
            m.role == Role::Model
                && (m.tools_expanded.is_some()
                    || m.thoughts_expanded.is_some()
                    || m.worked_secs.is_some()
                    || !m.expanded_subagents.is_empty())
        });
        if !has_any_override {
            return Self::default();
        }
        let mut snap = Self::default();
        for m in messages.iter().filter(|m| m.role == Role::Model) {
            let state = MessageExpandState::of(m);
            let has_id = !m.response_id.is_empty() || !m.request_id.is_empty();
            if state.has_override() {
                if !m.response_id.is_empty() {
                    snap.by_response_id.insert(m.response_id.clone(), state.clone());
                }
                if !m.request_id.is_empty() {
                    snap.by_request_id.insert(m.request_id.clone(), state.clone());
                }
            }
            snap.by_model_ordinal.push((has_id, state));
        }
        snap
    }

    fn restore(
        &self,
        response_id: &str,
        request_id: &str,
        model_ordinal: usize,
    ) -> Option<&MessageExpandState> {
        if self.by_model_ordinal.is_empty() {
            return None;
        }
        if !response_id.is_empty()
            && let Some(st) = self.by_response_id.get(response_id)
        {
            return Some(st);
        }
        if !request_id.is_empty()
            && let Some(st) = self.by_request_id.get(request_id)
        {
            return Some(st);
        }
        let new_has_id = !response_id.is_empty() || !request_id.is_empty();
        self.by_model_ordinal
            .get(model_ordinal)
            .and_then(|(old_has_id, st)| {
                (st.has_override() && (!new_has_id || !*old_has_id)).then_some(st)
            })
    }
}

pub(crate) struct CanvasPreviewState {
    pub(crate) msg_idx: usize,
    pub(crate) art_idx: usize,
    pub(crate) artifact: TurnArtifact,
    pub(crate) parsed_markdown: Option<markdown_view::ParsedMarkdown>,
    pub(crate) show_raw: bool,
}

pub(crate) struct App {
    pub(crate) palette: AppTheme,
    cached_iced_theme: Theme,
    pub(crate) theme_mode: ThemeMode,
    pub(crate) language_pref: LanguagePref,
    pub(crate) locale: Locale,
    system_dark_fallback: bool,

    // 데몬 · 계정 프로필 · 등록 기기 · 원격 제어 상태
    pub(crate) daemon_connected: bool,
    pub(crate) daemon_connecting: bool,
    pub(crate) daemon_label: String,
    pub(crate) profile: UserProfile,
    pub(crate) avatar_handle: Option<image::Handle>,
    pub(crate) devices: Vec<RegisteredDevice>,
    pub(crate) remote_status: RemoteStatusSnapshot,
    pub(crate) computer_use: computer_use::UiState,
    cached_remote_devices: Vec<RegisteredDevice>,
    pub(crate) selected_device_id: Option<String>,
    pub(crate) device_menu_open: bool,
    pub(crate) remote_busy: bool,
    pub(crate) folder_input_draft: String,
    pub(crate) usage_info: Option<UsageInfo>,
    pub(crate) usage_loading: bool,
    pub(crate) quota_info: Option<GeminiQuotaResult>,
    pub(crate) skills: Vec<RemoteSkill>,
    pub(crate) skills_loading: bool,
    pub(crate) skills_loaded: bool,
    pub(crate) toggling_skill_id: Option<String>,
    pub(crate) import_entries: Vec<ImportEntry>,
    pub(crate) imports_loading: bool,
    pub(crate) imports_loaded: bool,
    pub(crate) import_memory_draft: String,
    pub(crate) deleting_import_id: Option<String>,
    pub(crate) branching_msg_idx: Option<usize>,
    pub(crate) debug_info_msg_idx: Option<usize>,

    // 내비게이션 · 사이드바 · 팝오버 · 모달
    pub(crate) sidebar_open: bool,
    pub(crate) sidebar_width: f32,
    sidebar_resizing: bool,
    sidebar_resize_hovered: bool,
    sidebar_resize_start_width: Option<f32>,
    window_width: f32,
    pub(crate) window_height: f32,
    pub(crate) sidebar_scroll_y: f32,
    pub(crate) chat_scrolled_up: bool,
    /// 따라가기(맨 아래 고정) 중에 본 가장 아래 스크롤 위치. 여기서 위로 벗어나면 사용자가 올린 것이다.
    chat_follow_anchor_y: f32,
    pub(crate) hovered_conv_id: Option<String>,
    pub(crate) active_section: ActiveSection,
    pub(crate) more_menu_open: bool,
    pub(crate) filter_menu_open: bool,
    pub(crate) conv_filter: ConvFilter,
    pub(crate) conv_menu_target: Option<String>,
    pub(crate) conv_menu_notebook_sub: bool,
    search_modal_open: bool,
    pub(crate) search_query: String,
    pub(crate) search_hits: Vec<SearchHit>,
    pub(crate) search_loading: bool,
    search_seq: u64,
    settings_modal_open: bool,
    pub(crate) settings_menu_open: bool,
    pub(crate) settings_theme_sub: bool,
    pub(crate) settings_lang_sub: bool,
    pub(crate) header_conv_menu_open: bool,
    canvas_preview: Option<CanvasPreviewState>,
    pub(crate) local_tz_offset_secs: i64,

    // 모델 선택기 · 사고 수준 · 도구/기능 모드 · 맞춤설정
    pub(crate) mode_picker_title: String,
    pub(crate) models: Vec<BardModeOption>,
    pub(crate) models_loading: bool,
    pub(crate) selected_model_id: Option<String>,
    pub(crate) model_menu_open: bool,
    pub(crate) thinking_level: i32,
    pub(crate) thinking_submenu_open: bool,
    pub(crate) tools_menu_open: bool,
    pub(crate) selected_feature_mode: i32,
    pub(crate) personal_intelligence: bool,
    pub(crate) custom_instructions_draft: String,
    pub(crate) personalize_tab: String,
    pub(crate) personalize_search: String,
    pub(crate) mention_query: Option<String>,
    /// 멘션 창에서 고른 줄.
    pub(crate) mention_selected: usize,
    /// 멘션 창이 뜨거나 밀린 뒤 마우스 신호를 한 번 받았는가. 그다음 신호부터 마우스로 고른다.
    pub(crate) mention_hover_armed: bool,

    // Gems / 노트북 / 예약 / 라이브러리
    pub(crate) bots: Vec<BotSummary>,
    pub(crate) bots_loading: bool,
    pub(crate) active_bot_id: Option<String>,
    pub(crate) notebooks: Vec<Notebook>,
    pub(crate) notebooks_loading: bool,
    pub(crate) editing_notebook: Notebook,
    pub(crate) notebook_editor_open: bool,
    pub(crate) notebook_notes_editor: text_editor::Content,
    pub(crate) notebook_url_draft: String,
    pub(crate) notebook_text_draft: String,
    pub(crate) schedules: Vec<ScheduledTask>,
    pub(crate) recommended_schedules: Vec<RecommendedSchedule>,
    pub(crate) schedules_loading: bool,
    pub(crate) sched_filter: String,
    pub(crate) sched_options_open: bool,
    pub(crate) sched_title_draft: String,
    pub(crate) sched_prompt_draft: String,
    pub(crate) sched_type_draft: String,
    pub(crate) sched_time_draft: String,
    pub(crate) running_schedule_id: Option<String>,
    pub(crate) library_items: Vec<LibraryEntry>,
    pub(crate) library_loading: bool,
    pub(crate) library_filter: String,
    pub(crate) library_image_cache: HashMap<String, image::Handle>,
    library_image_sizes: HashMap<String, usize>,
    library_image_bytes: usize,
    library_image_order: VecDeque<String>,
    pub(crate) failed_image_keys: HashSet<String>,
    failed_image_order: VecDeque<String>,
    pub(crate) inflight_image_keys: HashSet<String>,

    // 이미지 · 동영상 스튜디오 상태
    pub(crate) image_prompt_draft: String,
    pub(crate) image_aspect: String,
    pub(crate) image_style: String,
    pub(crate) image_aspect_open: bool,
    pub(crate) image_style_open: bool,
    pub(crate) video_prompt_draft: String,
    pub(crate) video_aspect: String,
    pub(crate) video_duration: String,
    pub(crate) video_format: String,
    pub(crate) video_category: String,
    pub(crate) video_selected_template: Option<String>,

    // 대화 상태
    pub(crate) conversations: Vec<ConversationSummary>,
    pub(crate) conversations_loading: bool,
    pub(crate) conversations_next_page_token: Option<String>,
    pub(crate) loading_more_conversations: bool,
    conv_list_seq: u64,
    pub(crate) active_conv_id: Option<String>,
    pub(crate) active_conv_is_agent: bool,
    pub(crate) active_conv_is_monothread: bool,
    pub(crate) monothread_conv_id: Option<String>,
    pub(crate) monothread_topic_clusters: Vec<MonothreadTopicCluster>,
    pub(crate) agent_runs: Vec<VegaTaskRun>,
    pub(crate) agent_runs_open: bool,
    pub(crate) active_project_id: Option<String>,
    pub(crate) active_title: String,
    parent_request_id: String,
    parent_response_id: String,
    pending_scroll_request_id: Option<String>,
    pub(crate) messages: Vec<ChatMessage>,
    pub(crate) message_feedback: HashMap<usize, bool>,
    pub(crate) text_selection: selectable_text::SelectionContext,
    pub(crate) canvas_selection: selectable_text::SelectionContext,

    // 인라인 이름 변경
    pub(crate) renaming_conv_id: Option<String>,
    pub(crate) rename_draft: String,

    // 입력창 · 모드 · 첨부 · 화면 공유 · 마이크 녹음
    pub(crate) composer: text_editor::Content,
    pub(crate) composer_has_text: bool,
    pub(crate) composer_mode: ComposerMode,
    /// 앱을 켤 때와 새 채팅을 태스크 모드로 시작한다(설정).
    pub(crate) start_in_task_mode: bool,
    /// 시작 모드는 켤 때 한 번만 맞춘다. 데몬에 다시 붙을 때 쓰던 모드를 바꾸지 않는다.
    start_mode_applied: bool,
    pub(crate) attached_files: Vec<PathBuf>,
    pub(crate) file_hovering: bool,
    pub(crate) temporary_chat: bool,
    pub(crate) screen_capturing: bool,
    pub(crate) voice_recorder: Option<VoiceRecorder>,
    pub(crate) voice_stopping: bool,
    pub(crate) recording_seconds: u32,

    pub(crate) loading_history: bool,
    pub(crate) refreshing_conversation: bool,
    pub(crate) loading_phase: f32,
    loading_origin: Option<Instant>,
    loading_last_frame: Option<Instant>,
    last_conv_refresh_at: Option<Instant>,
    pending_conv_refresh: bool,
    pending_conv_refresh_timer_seq: Option<u64>,
    auto_refresh_timer_seq: u64,
    preserve_scroll_on_turns_load: bool,
    remote_in_progress_convs: HashSet<String>,
    pub(crate) in_progress_pulse_phase: u8,
    conv_load_seq: u64,
    stream_seq: u64,
    pub(crate) is_streaming: bool,
    /// 지금 받는 답의 대화·요청 ID. 임시 대화는 `active_conv_id`를 비워 두므로 멈출 때 이 값을 쓴다.
    streaming_conv_id: String,
    pub(crate) streaming_req_id: String,
    streaming_temporary: bool,
    pub(crate) stream_started_at: Option<Instant>,
    stream_abort_handle: Option<task::Handle>,
    #[cfg(test)]
    pub(crate) last_dispatched_request: Option<ChatStreamRequest>,
    last_stream_reparse: Option<Instant>,
    last_stream_scroll: Option<Instant>,
    stream_markdown_dirty: bool,
    stream_had_attachments: bool,
    stream_temp_files: Vec<PathBuf>,

    // 캔버스 지오메트리 캐시 (테마/모드 변경 시 무효화)
    pub(crate) welcome_glow_cache: canvas::Cache,
    pub(crate) avatar_mask_cache: canvas::Cache,

    // 창 생명주기 · 시스템 트레이
    main_window: Option<window::Id>,
    pub(crate) close_to_tray: bool,
    pub(crate) tray_available: bool,
    tray_tx: Option<tray::TrayUpdateSender>,

    pub(crate) error_banner: Option<String>,
    pub(crate) toast: Option<(String, u8)>,
}

#[derive(Debug, Clone)]
pub(crate) enum Message {
    Tick,
    LoadingFrame(Instant),
    OmarchyThemeChanged(String),
    SystemThemeChanged(iced::theme::Mode),
    RuntimeEvent(Event),
    WindowOpened(window::Id),
    WindowCloseRequested(window::Id),
    WindowClosed(window::Id),
    TrayEventReceived(tray::TrayEvent),
    ToggleCloseToTray,
    ToggleStartInTaskMode,

    // 초기 및 동기화 응답
    HealthLoaded(Result<HealthResponse, String>),
    ProfileLoaded(Result<UserProfile, String>),
    AvatarLoaded(Result<Vec<u8>, String>),
    ModelsLoaded(Result<ModelsResponse, String>),
    BotsLoaded(Result<BotsResponse, String>),
    DevicesLoaded(Result<DevicesResponse, String>),
    RemoteStatusLoaded(Result<RemoteStatusSnapshot, String>),
    RemoteEventReceived(RemoteEvent),
    ComputerUse(computer_use::Msg),
    ConversationsLoaded(Result<ListConversationsResponse, String>),
    LoadMoreConversations,
    MoreConversationsLoaded(u64, Result<ListConversationsResponse, String>),
    NotebooksLoaded(Result<NotebooksResponse, String>),
    SchedulesLoaded(Result<SchedulesResponse, String>),
    LibraryLoaded(Result<LibraryResponse, String>),
    LibraryImageLoaded(String, Result<Vec<u8>, String>),
    PreferencesLoaded(Result<UIPreferences, String>),
    PreferencesSaved(Result<UIPreferences, String>),
    UsageLoaded(Result<UsageInfo, String>),
    QuotaLoaded(Result<GeminiQuotaResult, String>),
    RefreshSkills,
    SkillsLoaded(Result<ListSkillsResponse, String>),
    ToggleSkillEnabled(usize),
    SkillToggled(String, bool, Result<RemoteSkill, String>),
    RefreshAll,

    // 원격 PC 선택 · 제어
    ToggleDeviceMenu,
    CloseDeviceMenu,
    SelectDevice(String),
    ToggleRemoteEnabled,
    SyncRemoteRegistration,
    PickRemoteFolder,
    RemoteFolderPicked(Result<Option<PathBuf>, String>),
    FolderDraftChanged(String),
    AddRemoteFolderManual,
    RemoveRemoteFolder(String),
    RemoteActionDone(String, Result<RemoteStatusSnapshot, String>),

    // 사이드바 · 내비게이션 · 필터 · 팝오버
    ToggleSidebar,
    StartSidebarResize,
    SidebarResizeHover(bool),
    ResetSidebarWidth,
    SidebarResizeEvent(Event),
    SwitchSection(ActiveSection),
    ToggleMoreMenu,
    CloseMoreMenu,
    ToggleFilterMenu,
    CloseFilterMenu,
    SetConvFilter(ConvFilter),
    OpenConvMenu(String),
    CloseConvMenu,
    ToggleConvMenuNotebookSub,
    HoverConv(String),
    LeaveConv(String),
    SidebarScrolled(f32),
    ChatScrolled(ChatViewport),
    ScrollChatToBottom,

    // 검색 모달
    OpenSearchModal,
    CloseSearchModal,
    SearchQueryChanged(String),
    SubmitServerSearch,
    ServerSearchLoaded(u64, Result<SearchResponse, String>),

    // 설정 모달 · 설정 드롭업 메뉴 · 대화방 헤더 메뉴 · 환경설정 · 맞춤설정
    OpenSettingsModal,
    CloseSettingsModal,
    ToggleSettingsMenu,
    CloseSettingsMenu,
    ToggleSettingsThemeSub,
    ToggleSettingsLangSub,
    ToggleHeaderConvMenu,
    CloseHeaderConvMenu,
    OpenGemsFromSettings,
    SetThemeMode(ThemeMode),
    SetLanguagePref(LanguagePref),
    TogglePersonalIntelligence,
    CustomInstructionsChanged(String),
    SaveCustomInstructions,
    SetPersonalizeTab(String),
    PersonalizeSearchChanged(String),

    // 모델 선택기 · 사고 수준 · 도구 팝오버 · @멘션
    ToggleModelMenu,
    CloseModelMenu,
    SelectModel(String),
    ToggleThinkingSubmenu,
    SelectThinkingLevel(i32),
    ToggleToolsMenu,
    CloseToolsMenu,
    SelectFeatureMode(i32),
    ClearFeatureMode,
    InsertMention(String),
    MoveMention(isize),
    HoverMention(usize),
    PickMention,
    CloseMentionMenu,

    // 대화 선택 · 관리 · 공유 · 읽지않음 · 피드백
    SelectConversation(String, String),
    SelectSearchHit(String, String, String),
    TurnsLoaded(u64, String, Result<ListTurnsResponse, String>),
    OpenAgentMonothread,
    AgentMonothreadLoaded(u64, Result<Box<MonothreadConversation>, String>),
    AgentRunsLoaded(Result<Vec<VegaTaskRun>, String>),
    ToggleAgentRunsPanel,
    ApplyAgentTaskAction {
        task_id: String,
        run_id: String,
        revision: i64,
        action: String,
    },
    AgentTaskActionApplied(Result<Box<VegaTaskActionResponse>, String>),
    NewChat,
    StartRename(String, String),
    RenameDraftChanged(String),
    SubmitRename,
    CancelRename,
    ConversationRenamed(Result<(String, String), String>),
    TogglePinConversation(String, bool),
    ConversationPinned(Result<(String, bool), String>),
    ToggleUnreadConversation(String, bool),
    ConversationUnreadUpdated(Result<(String, bool), String>),
    ConversationUnreadSynced(String, Result<(String, bool), String>),
    ShareConversation(String, String),
    ConversationShared(Result<ShareResponse, String>),
    BranchConversation(usize),
    ConversationBranched(Result<ConversationSummary, String>),
    AddConvToNotebook(String, String),
    ConvAddedToNotebook(Result<(), String>),
    DeleteConversation(String),
    ConversationDeleted(Result<String, String>),
    SendFeedback(usize, bool),
    FeedbackSent(u64, usize, Option<bool>, Result<(), String>),
    SendFollowUp(usize),
    AskQuestion(ask_question::Action),
    SubmitActionCardReply(usize, bool),
    ToggleActionCardDetails(usize),
    SendElicitation(usize, usize),

    // 노트북
    NewNotebook,
    OpenNotebook(String),
    CloseNotebookEditor,
    NotebookTitleChanged(String),
    NotebookEmojiChanged(String),
    NotebookDescChanged(String),
    NotebookNotesAction(text_editor::Action),
    NotebookUrlDraftChanged(String),
    AddNotebookUrlSource,
    NotebookTextDraftChanged(String),
    AddNotebookTextSource,
    AddNotebookSource,
    NotebookSourcesPicked(Result<Vec<PathBuf>, String>),
    RemoveNotebookSource(usize),
    SaveNotebook,
    NotebookSaved(Result<Notebook, String>),
    DeleteNotebook(String),
    NotebookDeleted(Result<String, String>),
    ChatWithNotebook,

    // 예약 작업
    SetSchedFilter(String),
    ToggleSchedOptions,
    SchedTitleChanged(String),
    SchedPromptChanged(String),
    SchedTypeChanged(String),
    SchedTimeChanged(String),
    CreateSchedule,
    QuickCreateSchedule,
    AddRecommendedSchedule(String, String, String, String),
    RecommendedScheduleAdded(Result<String, String>),
    ScheduleCreated(Result<ScheduledTask, String>),
    ToggleScheduleEnabled(String, bool),
    SchedulePatched(Result<ScheduledTask, String>),
    DeleteSchedule(String),
    ScheduleDeleted(Result<String, String>),
    RunScheduleNow(String),
    ScheduleRunFinished(String, Result<ScheduleRunResult, String>),

    // 라이브러리 · 이미지 · 동영상 · 학생/Gem
    SetLibraryFilter(String),
    AttachLibraryPath(String),
    ImagePromptChanged(String),
    SetImageAspect(String),
    SetImageStyle(String),
    ToggleImageAspectMenu,
    ToggleImageStyleMenu,
    GenerateImagePrompt,
    VideoPromptChanged(String),
    SetVideoAspect(String),
    SetVideoDuration(String),
    SetVideoFormat(String),
    SetVideoCategory(String),
    SelectVideoTemplate(String, String),
    ClearVideoTemplate,
    GenerateVideoPrompt,
    StartBotPrompt(String, String),
    StartBotChat(String),
    StartFeaturePrompt(i32, String),

    // 입력창 · 화면 공유 · 마이크 · 스트리밍
    SetComposerMode(ComposerMode),
    ToggleTemporary,
    ToggleMessageThoughts(usize),
    ToggleMessageTools(usize),
    ToggleSubagentCard(usize, usize),
    OpenCanvasPreview(usize, usize),
    ShowCanvasInChat,
    ToggleCanvasRaw,
    CloseCanvasPreview,
    OpenDebugInfo(usize),
    CloseDebugInfo,
    CopyDebugInfo(usize),
    AnimateGeneratedImage(usize, usize),
    RefreshImports,
    ImportsLoaded(Result<Vec<ImportEntry>, String>),
    DeleteImport(String),
    ImportDeleted(String, Result<(), String>),
    CopyImportPrompt,
    ImportMemoryDraftChanged(String),
    SubmitImportMemory,
    RunCanvasHtml(usize, usize),
    CanvasHtmlOpened(Result<PathBuf, String>),
    RetryImageLoad(String, String),
    RetryLibraryImage(String),
    OpenFilePicker,
    FilesPicked(Result<Vec<PathBuf>, String>),
    StartScreenCapture,
    ScreenCaptured(Result<PathBuf, String>),
    PasteFromClipboard {
        fallback_to_editor: bool,
    },
    ClipboardImageRead {
        result: Result<Option<PathBuf>, String>,
        fallback_to_editor: bool,
    },
    ClipboardTextPasted(Option<String>),
    ToggleVoiceRecording,
    VoiceRecordStopped(Result<PathBuf, String>),
    EditorAction(text_editor::Action),
    RemoveAttachment(usize),
    SendPrompt,
    RegenerateLast,
    RefreshActiveConversation,
    DeferredConversationRefreshDue(u64, String),
    PulseTick,
    StreamReceived(u64, StreamEvent),
    /// 쓰로틀로 미뤄 둔 스트리밍 마크다운을 그릴 때가 됐다(스트림이 멈춘 경우의 뒤처리).
    StreamReparseDue,
    AbortStream,
    AbortFinished(Result<(), String>),

    CopyText(String),
    CopyChatItem(usize),
    CopyCanvasPreview,
    CopyMarkdownTable(markdown_view::CopyTarget, usize),
    CopyMarkdownCode(markdown_view::CopyTarget, usize, usize),
    LinkClicked(markdown::Uri),
    OpenExternalUrl(String),
    DismissError,
}

impl App {
    fn main_window_settings() -> window::Settings {
        window::Settings {
            size: Size::new(1240.0, 860.0),
            min_size: Some(Size::new(780.0, 560.0)),
            exit_on_close_request: false,
            platform_specific: window::settings::PlatformSpecific {
                application_id: "gemini-ui".into(),
                ..Default::default()
            },
            ..Default::default()
        }
    }

    fn new(start_hidden: bool) -> (Self, Task<Message>) {
        let palette = AppTheme::load_with_mode(ThemeMode::System, false);
        let cached_iced_theme = palette.to_iced_theme();
        let language_pref = LanguagePref::System;
        let locale = language_pref.resolve();
        let (main_window, open_window_task) = if start_hidden {
            (None, Task::none())
        } else {
            let (id, task) = window::open(Self::main_window_settings());
            (Some(id), task.map(Message::WindowOpened))
        };
        let app = Self {
            palette,
            cached_iced_theme,
            theme_mode: ThemeMode::System,
            language_pref,
            locale,
            system_dark_fallback: false,
            daemon_connected: false,
            daemon_connecting: true,
            daemon_label: t(locale, "데몬 연결 중...").into(),
            profile: UserProfile::default(),
            avatar_handle: None,
            devices: Vec::new(),
            remote_status: RemoteStatusSnapshot::default(),
            computer_use: computer_use::UiState::default(),
            cached_remote_devices: Vec::new(),
            selected_device_id: None,
            device_menu_open: false,
            remote_busy: false,
            folder_input_draft: String::new(),
            usage_info: None,
            usage_loading: true,
            quota_info: None,
            skills: Vec::new(),
            skills_loading: false,
            skills_loaded: false,
            toggling_skill_id: None,
            import_entries: Vec::new(),
            imports_loading: false,
            imports_loaded: false,
            import_memory_draft: String::new(),
            deleting_import_id: None,
            branching_msg_idx: None,
            debug_info_msg_idx: None,
            sidebar_open: true,
            sidebar_width: SIDEBAR_DEFAULT_WIDTH,
            sidebar_resizing: false,
            sidebar_resize_hovered: false,
            sidebar_resize_start_width: None,
            window_width: 1240.0,
            window_height: 820.0,
            sidebar_scroll_y: 0.0,
            chat_scrolled_up: false,
            chat_follow_anchor_y: 0.0,
            hovered_conv_id: None,
            active_section: ActiveSection::Chat,
            more_menu_open: false,
            filter_menu_open: false,
            conv_filter: ConvFilter::All,
            conv_menu_target: None,
            conv_menu_notebook_sub: false,
            search_modal_open: false,
            search_query: String::new(),
            search_hits: Vec::new(),
            search_loading: false,
            search_seq: 0,
            settings_modal_open: false,
            settings_menu_open: false,
            settings_theme_sub: false,
            settings_lang_sub: false,
            header_conv_menu_open: false,
            canvas_preview: None,
            local_tz_offset_secs: detect_local_tz_offset_secs(),
            mode_picker_title: String::new(),
            models: Vec::new(),
            models_loading: true,
            selected_model_id: None,
            model_menu_open: false,
            thinking_level: THINKING_MEDIUM,
            thinking_submenu_open: false,
            tools_menu_open: false,
            selected_feature_mode: 0,
            personal_intelligence: false,
            custom_instructions_draft: String::new(),
            personalize_tab: "explore".into(),
            personalize_search: String::new(),
            mention_query: None,
            mention_selected: 0,
            mention_hover_armed: false,
            bots: Vec::new(),
            bots_loading: true,
            active_bot_id: None,
            notebooks: Vec::new(),
            notebooks_loading: true,
            editing_notebook: Notebook::default(),
            notebook_editor_open: false,
            notebook_notes_editor: text_editor::Content::new(),
            notebook_url_draft: String::new(),
            notebook_text_draft: String::new(),
            schedules: Vec::new(),
            recommended_schedules: Vec::new(),
            schedules_loading: true,
            sched_filter: "all".into(),
            sched_options_open: false,
            sched_title_draft: String::new(),
            sched_prompt_draft: String::new(),
            sched_type_draft: "daily".into(),
            sched_time_draft: "09:00".into(),
            running_schedule_id: None,
            library_items: Vec::new(),
            library_loading: false,
            library_filter: "all".into(),
            library_image_cache: HashMap::new(),
            library_image_sizes: HashMap::new(),
            library_image_bytes: 0,
            library_image_order: VecDeque::new(),
            failed_image_keys: HashSet::new(),
            failed_image_order: VecDeque::new(),
            inflight_image_keys: HashSet::new(),
            image_prompt_draft: String::new(),
            image_aspect: "1:1".into(),
            image_style: "도시락".into(),
            image_aspect_open: false,
            image_style_open: false,
            video_prompt_draft: String::new(),
            video_aspect: "16:9".into(),
            video_duration: "8초".into(),
            video_format: "video".into(),
            video_category: "all".into(),
            video_selected_template: None,
            conversations: Vec::new(),
            conversations_loading: true,
            conversations_next_page_token: None,
            loading_more_conversations: false,
            conv_list_seq: 0,
            active_conv_id: None,
            active_conv_is_agent: false,
            active_conv_is_monothread: false,
            monothread_conv_id: None,
            monothread_topic_clusters: Vec::new(),
            agent_runs: Vec::new(),
            agent_runs_open: false,
            active_project_id: None,
            active_title: String::new(),
            parent_request_id: String::new(),
            parent_response_id: String::new(),
            pending_scroll_request_id: None,
            messages: Vec::new(),
            message_feedback: HashMap::new(),
            text_selection: selectable_text::SelectionContext::new(),
            canvas_selection: selectable_text::SelectionContext::new(),
            renaming_conv_id: None,
            rename_draft: String::new(),
            composer: text_editor::Content::new(),
            composer_has_text: false,
            composer_mode: ComposerMode::Chat,
            start_in_task_mode: false,
            start_mode_applied: false,
            attached_files: Vec::new(),
            file_hovering: false,
            temporary_chat: false,
            screen_capturing: false,
            voice_recorder: None,
            voice_stopping: false,
            recording_seconds: 0,
            loading_history: false,
            refreshing_conversation: false,
            loading_phase: loading::STATIC_PHASE,
            loading_origin: None,
            loading_last_frame: None,
            last_conv_refresh_at: None,
            pending_conv_refresh: false,
            pending_conv_refresh_timer_seq: None,
            auto_refresh_timer_seq: 0,
            preserve_scroll_on_turns_load: false,
            remote_in_progress_convs: HashSet::new(),
            in_progress_pulse_phase: 0,
            conv_load_seq: 0,
            stream_seq: 0,
            is_streaming: false,
            streaming_conv_id: String::new(),
            streaming_req_id: String::new(),
            streaming_temporary: false,
            stream_started_at: None,
            stream_abort_handle: None,
            #[cfg(test)]
            last_dispatched_request: None,
            last_stream_reparse: None,
            last_stream_scroll: None,
            stream_markdown_dirty: false,
            stream_had_attachments: false,
            stream_temp_files: Vec::new(),
            welcome_glow_cache: canvas::Cache::new(),
            avatar_mask_cache: canvas::Cache::new(),
            main_window,
            close_to_tray: true,
            tray_available: false,
            tray_tx: None,
            error_banner: None,
            toast: None,
        };

        let init = Task::batch([
            open_window_task,
            system::theme().map(Message::SystemThemeChanged),
            Task::perform(ipc::health(), Message::HealthLoaded),
            Task::perform(ipc::get_profile(), Message::ProfileLoaded),
            Task::perform(ipc::get_avatar_bytes(), Message::AvatarLoaded),
            Task::perform(ipc::get_preferences(), Message::PreferencesLoaded),
            Task::perform(ipc::get_usage(), Message::UsageLoaded),
            Task::perform(ipc::list_models(), Message::ModelsLoaded),
            Task::perform(ipc::list_bots(), Message::BotsLoaded),
            Task::perform(ipc::list_devices(), Message::DevicesLoaded),
            Task::perform(ipc::get_remote_status(), Message::RemoteStatusLoaded),
            Task::perform(ipc::list_conversations(60), Message::ConversationsLoaded),
            Task::perform(ipc::list_notebooks(), Message::NotebooksLoaded),
            Task::perform(ipc::list_schedules(), Message::SchedulesLoaded),
        ]);
        (app, init)
    }

    fn title(&self, _window: window::Id) -> String {
        if self.active_title.is_empty() {
            "Gemini".into()
        } else {
            format!("{} — Gemini", self.active_title)
        }
    }

    fn theme(&self, _window: window::Id) -> Theme {
        self.cached_iced_theme.clone()
    }

    fn sync_tray_state(&self) {
        if let Some(tx) = &self.tray_tx {
            tx.sync(
                self.main_window.is_some(),
                self.locale,
                self.daemon_connected,
                self.remote_status.remote_enabled,
                self.remote_status.punctual_connected,
                &self.remote_status.current_tool,
                self.is_streaming,
            );
        }
    }

    fn open_or_focus_window(&mut self) -> Task<Message> {
        if let Some(id) = self.main_window {
            return window::gain_focus(id);
        }
        let (id, open_task) = window::open(Self::main_window_settings());
        self.main_window = Some(id);
        open_task.map(Message::WindowOpened)
    }

    fn hide_window_to_tray(&mut self) -> Task<Message> {
        if let Some(id) = self.main_window.take() {
            self.release_hidden_window_caches();
            window::close(id)
        } else {
            Task::none()
        }
    }

    /// 창을 트레이로 숨길 때 재생성 가능한 이미지·캔버스 캐시와 토스트 타이머를 비워 백그라운드 RAM·깨어남을 줄인다.
    fn release_hidden_window_caches(&mut self) {
        self.library_image_cache.clear();
        self.library_image_sizes.clear();
        self.library_image_bytes = 0;
        self.library_image_order.clear();
        self.failed_image_keys.clear();
        self.failed_image_order.clear();
        self.clear_canvas_caches();
        self.toast = None;
    }

    fn sync_system_theme_if_needed(&mut self) {
        if self.theme_mode == ThemeMode::System {
            let cur = AppTheme::current_omarchy_generation().unwrap_or_default();
            if cur != self.palette.generation {
                let next = AppTheme::load_with_mode(self.theme_mode, self.system_dark_fallback);
                self.set_palette(next);
            }
        }
    }

    fn preload_active_chat_images(&mut self) -> Task<Message> {
        let mut tasks = Vec::new();
        let mut preload_count = 0usize;
        for msg in &self.messages {
            for att in &msg.attachment_items {
                if preload_count < 24 && is_attachment_image(att) && !att.url.is_empty() {
                    let key = markdown_view::turn_attachment_cache_key(&att.url);
                    if !self.library_image_cache.contains_key(&key)
                        && !self.failed_image_keys.contains(&key)
                        && self.inflight_image_keys.insert(key.clone())
                    {
                        let url = att.url.clone();
                        tasks.push(Task::perform(ipc::fetch_library_image(url), move |r| {
                            Message::LibraryImageLoaded(key, r)
                        }));
                        preload_count += 1;
                    }
                }
            }
            for img in &msg.generated_images {
                if preload_count < 24 && !img.url.is_empty() {
                    let key = markdown_view::generated_image_cache_key(&img.url);
                    if !self.library_image_cache.contains_key(&key)
                        && !self.failed_image_keys.contains(&key)
                        && self.inflight_image_keys.insert(key.clone())
                    {
                        let url = img.url.clone();
                        tasks.push(Task::perform(ipc::fetch_library_image(url), move |r| {
                            Message::LibraryImageLoaded(key, r)
                        }));
                        preload_count += 1;
                    }
                }
            }
            if preload_count >= 24 {
                break;
            }
        }
        if tasks.is_empty() {
            Task::none()
        } else {
            Task::batch(tasks)
        }
    }

    fn preload_visible_images(&mut self) -> Task<Message> {
        match self.active_section {
            ActiveSection::Library | ActiveSection::Images => self.preload_library_images(),
            ActiveSection::Chat => self.preload_active_chat_images(),
            _ => Task::none(),
        }
    }

    fn quit_app(&mut self) -> Task<Message> {
        self.cancel_active_stream();
        for path in std::mem::take(&mut self.attached_files) {
            capture::remove_managed_media_file(&path);
        }
        if let Some(rec) = self.voice_recorder.take() {
            drop(rec);
        }
        iced::exit()
    }

    fn set_palette(&mut self, next: AppTheme) {
        self.cached_iced_theme = next.to_iced_theme();
        self.palette = next;
        self.clear_canvas_caches();
    }

    /// 그림 만들기·기억 가져오기처럼 입력창을 거치지 않는 부탁을 새 채팅으로 보낼 준비를 한다.
    /// 태스크 모드로 두면 고른 PC에 시키는 일이 되므로 늘 채팅으로 보낸다.
    fn reset_for_page_prompt(&mut self, clear_bot: bool) {
        self.reset_chat_state(clear_bot);
        self.composer_mode = ComposerMode::Chat;
    }

    /// 계속 켜 둔 도구를 끈다. 다른 채팅이나 PC 작업으로 넘어갈 때 부른다.
    pub(crate) fn end_lasting_feature_mode(&mut self) {
        if feature_mode_stays_on(self.selected_feature_mode) {
            self.selected_feature_mode = 0;
        }
    }

    fn reset_chat_state(&mut self, clear_bot: bool) {
        self.cancel_active_stream();
        self.end_lasting_feature_mode();
        self.active_section = ActiveSection::Chat;
        if clear_bot {
            self.active_bot_id = None;
        }
        self.active_conv_id = None;
        self.active_conv_is_agent = false;
        self.active_conv_is_monothread = false;
        self.monothread_topic_clusters.clear();
        self.agent_runs_open = false;
        self.active_project_id = None;
        self.active_title.clear();
        self.parent_request_id.clear();
        self.parent_response_id.clear();
        self.pending_scroll_request_id = None;
        self.messages.clear();
        self.message_feedback.clear();
        self.clear_selections();
        self.renaming_conv_id = None;
        self.header_conv_menu_open = false;
        self.canvas_preview = None;
        self.chat_scrolled_up = false;
        self.branching_msg_idx = None;
        self.loading_history = false;
        self.refreshing_conversation = false;
        self.pending_conv_refresh = false;
        self.pending_conv_refresh_timer_seq = None;
        self.preserve_scroll_on_turns_load = false;
        self.error_banner = None;
        self.conv_load_seq = self.conv_load_seq.wrapping_add(1);
    }

    fn clear_selections(&self) {
        self.text_selection.clear();
        self.canvas_selection.clear();
    }

    /// 빈 새 채팅을 설정한 시작 모드로 맞춘다. 설정이 꺼져 있으면 지금 모드를 그대로 둔다.
    fn apply_start_mode(&mut self) {
        let blank = self.active_conv_id.is_none()
            && !self.active_conv_is_monothread
            && self.messages.is_empty();
        if self.start_in_task_mode && blank && self.composer_mode != ComposerMode::Task {
            self.composer_mode = ComposerMode::Task;
            self.welcome_glow_cache.clear();
        }
    }

    fn clear_canvas_caches(&mut self) {
        self.welcome_glow_cache.clear();
        self.avatar_mask_cache.clear();
    }

    fn preload_library_images(&mut self) -> Task<Message> {
        let mut tasks = Vec::new();
        for item in &self.library_items {
            if item.kind == "image"
                && !item.url.is_empty()
                && !self.library_image_cache.contains_key(&item.id)
                && !self.failed_image_keys.contains(&item.id)
                && !self.inflight_image_keys.contains(&item.id)
            {
                let id = item.id.clone();
                let url = item.url.clone();
                self.inflight_image_keys.insert(id.clone());
                tasks.push(Task::perform(ipc::fetch_library_image(url), move |r| {
                    Message::LibraryImageLoaded(id, r)
                }));
                if tasks.len() >= 24 {
                    break;
                }
            }
        }
        if tasks.is_empty() {
            Task::none()
        } else {
            Task::batch(tasks)
        }
    }

    fn subscription(&self) -> Subscription<Message> {
        let mut subs = vec![
            system::theme_changes().map(Message::SystemThemeChanged),
            window::close_requests().map(Message::WindowCloseRequested),
            window::close_events().map(Message::WindowClosed),
            Subscription::run(tray::run_tray_service).map(Message::TrayEventReceived),
            event::listen_with(|ev, status, _id| {
                if status == event::Status::Ignored
                    && let Event::Keyboard(keyboard::Event::KeyPressed {
                        key,
                        physical_key,
                        modifiers,
                        ..
                    }) = &ev
                    && modifiers.command()
                    && !modifiers.alt()
                    && key.to_latin(*physical_key) == Some('v')
                {
                    return Some(Message::PasteFromClipboard {
                        fallback_to_editor: false,
                    });
                }
                let interested = match &ev {
                    Event::Window(
                        window::Event::FileHovered(_)
                        | window::Event::FilesHoveredLeft
                        | window::Event::FileDropped(_)
                        | window::Event::Resized(_),
                    ) => true,
                    Event::Keyboard(keyboard::Event::KeyPressed {
                        key, modifiers, ..
                    }) => {
                        if modifiers.control() {
                            matches!(
                                key,
                                keyboard::Key::Character(ch)
                                    if matches!(ch.as_str(), "n" | "N" | "o" | "O" | "b" | "B" | "k" | "K" | "q" | "Q" | "r" | "R" | ",")
                            )
                        } else {
                            matches!(
                                key,
                                keyboard::Key::Named(
                                    keyboard::key::Named::Escape | keyboard::key::Named::F5
                                )
                            )
                        }
                    }
                    _ => false,
                };
                if interested {
                    Some(Message::RuntimeEvent(ev))
                } else {
                    None
                }
            }),
            Subscription::run(ipc::stream_remote_events).map(Message::RemoteEventReceived),
        ];

        // 사이드바 구분선 드래그 중일 때만 커서 이동/해제 이벤트를 구독해 평소 유휴 리드로우를 0으로 유지한다.
        if self.sidebar_resizing {
            subs.push(event::listen_with(|ev, _status, _id| {
                let interested = matches!(
                    ev,
                    Event::Mouse(
                        mouse::Event::CursorMoved { .. }
                            | mouse::Event::ButtonReleased(mouse::Button::Left)
                    ) | Event::Window(window::Event::Unfocused)
                );
                if interested {
                    Some(Message::SidebarResizeEvent(ev))
                } else {
                    None
                }
            }));
        }

        // 쓰로틀로 미뤄 둔 스트리밍 마크다운이 있을 때만 구동한다. 청크가 계속 오면 다음 청크가 먼저
        // 파싱해 구독이 곧 사라지고, 스트림이 멈췄을 때(도구 실행 대기 등)만 울려 밀린 꼬리를 그린다.
        if self.is_streaming && self.stream_markdown_dirty {
            subs.push(time::every(STREAM_REPARSE_INTERVAL).map(|_| Message::StreamReparseDue));
        }

        // 녹음 중이거나 토스트·작업 시간을 표시하는 중일 때만 1초 타이머를 구동해 유휴 리드로우를 0으로 줄인다.
        if self.voice_recorder.is_some()
            || self.toast.is_some()
            || (self.is_work_clock_visible() && !self.is_loading_visible())
        {
            subs.push(time::every(Duration::from_secs(1)).map(|_| Message::Tick));
        }

        // 진행 중인 대화가 1건 이상이고 창이 표시 중일 때만 저빈도(700ms) 펄스 타이머를 구동한다.
        if self.main_window.is_some() && self.has_any_in_progress_conversation() {
            subs.push(time::every(Duration::from_millis(700)).map(|_| Message::PulseTick));
        }

        // 창이 표시 중이고 System 테마 모드일 때만 3초 간격 Omarchy 테마 변경을 감시한다.
        // 트레이 숨김 중에는 주기 깨어남을 0으로 유지하고, 창을 다시 열 때 즉시 1회 동기화한다.
        if self.main_window.is_some() && self.theme_mode == ThemeMode::System {
            subs.push(Subscription::run(watch_omarchy_theme).map(Message::OmarchyThemeChanged));
        }

        // 화면에 로딩 위젯(스켈레톤·미니 스피너·진행선)이 실제로 떠 있을 때만 프레임 구독을 켠다.
        if !cfg!(test) && self.is_loading_visible() {
            subs.push(window::frames().map(Message::LoadingFrame));
        }

        Subscription::batch(subs)
    }

    fn has_visible_chat_inflight_image(&self) -> bool {
        if self.inflight_image_keys.is_empty() {
            return false;
        }
        self.messages.iter().any(|msg| {
            msg.generated_images.iter().any(|img| {
                let key = markdown_view::generated_image_cache_key(&img.url);
                self.inflight_image_keys.contains(&key)
            })
        })
    }

    fn has_visible_library_inflight_image(&self) -> bool {
        if self.inflight_image_keys.is_empty()
            || !matches!(self.library_filter.as_str(), "all" | "image")
        {
            return false;
        }
        self.library_items.iter().any(|it| {
            matches!(it.kind.as_str(), "image" | "video" | "audio")
                && self.inflight_image_keys.contains(&it.id)
        })
    }

    fn has_visible_images_inflight_image(&self) -> bool {
        if self.inflight_image_keys.is_empty() {
            return false;
        }
        self.library_items
            .iter()
            .filter(|it| it.kind == "image")
            .take(8)
            .any(|it| self.inflight_image_keys.contains(&it.id))
    }

    /// 받고 있는 답. 사용자의 답을 기다리며 멈춘 답은 일하는 중이 아니므로 뺀다.
    fn working_answer(&self) -> Option<&ChatMessage> {
        self.messages
            .last()
            .filter(|m| self.is_streaming && m.role == Role::Model && !m.awaiting_input)
    }

    /// 받고 있는 답에 움직이는 그림(스피너)이 있는지. 글이 나오기 시작하면 멈춘다.
    pub(crate) fn is_streaming_waiting_indicator_visible(&self) -> bool {
        self.working_answer().is_some_and(|m| m.raw_text.is_empty())
    }

    /// 받고 있는 답에 "N초 동안 작업 중"이 보이는지. 1초에 한 번만 다시 그리면 된다.
    pub(crate) fn is_work_clock_visible(&self) -> bool {
        self.main_window.is_some()
            && matches!(self.active_section, ActiveSection::Chat)
            && self.working_answer().is_some_and(|m| {
                m.raw_text.is_empty()
                    || !m.thoughts.trim().is_empty()
                    || !m.status_text.trim().is_empty()
            })
    }

    /// 현재 활성 메인 섹션에서 상단 2px 진행선을 띄울 수준의 로딩이 진행 중인지 판별한다.
    pub(crate) fn is_main_content_loading(&self) -> bool {
        match &self.active_section {
            ActiveSection::Chat => self.loading_history || self.refreshing_conversation,
            ActiveSection::Library => self.library_loading && self.library_items.is_empty(),
            ActiveSection::Schedules => {
                self.schedules_loading
                    && (self.schedules.is_empty() || self.recommended_schedules.is_empty())
            }
            ActiveSection::Notebooks => self.notebooks_loading && self.notebooks.is_empty(),
            ActiveSection::GemsHub => self.bots_loading && self.bots.is_empty(),
            ActiveSection::Gem(bot_id) => self.find_bot(bot_id).is_none() && self.bots_loading,
            ActiveSection::UsageLimits => self.usage_loading && self.usage_info.is_none(),
            ActiveSection::Personalize => {
                self.personalize_tab == "skills" && self.skills_loading
            }
            ActiveSection::Images | ActiveSection::Student | ActiveSection::Videos => false,
        }
    }

    /// 현재 화면에 로딩 UI(스켈레톤·미니 스피너·진행선)가 실제로 표시 중인지 판별한다.
    /// 창이 트레이로 숨겨져 있거나 모든 로딩이 종료·오류 처리되면 즉시 false를 반환한다.
    pub(crate) fn is_loading_visible(&self) -> bool {
        if self.main_window.is_none() {
            return false;
        }
        if self.sidebar_open {
            if self.daemon_connecting {
                return true;
            }
            if self.conversations_loading && self.conversations.is_empty() {
                return true;
            }
            if self.loading_more_conversations
                && self.conversations_next_page_token.is_some()
                && !self.conversations.is_empty()
            {
                return true;
            }
        }
        if self.search_modal_open && self.search_loading {
            return true;
        }
        if self.settings_modal_open
            && ((self.usage_loading && self.usage_info.is_none())
                || self.skills_loading
                || self.remote_busy)
        {
            return true;
        }
        if self.model_menu_open && self.models_loading && self.picker_models().is_empty() {
            return true;
        }
        if self.is_main_content_loading() {
            return true;
        }
        match &self.active_section {
            ActiveSection::Chat => {
                self.screen_capturing
                    || self.branching_msg_idx.is_some()
                    || self.is_streaming_waiting_indicator_visible()
                    || self.has_visible_chat_inflight_image()
            }
            ActiveSection::Library => self.has_visible_library_inflight_image(),
            ActiveSection::Images => self.has_visible_images_inflight_image(),
            ActiveSection::Schedules => self.running_schedule_id.is_some(),
            _ => false,
        }
    }

    fn scroll_to_bottom() -> Task<Message> {
        operation::snap_to(CHAT_SCROLL_ID, operation::RelativeOffset::END)
    }

    /// 스크롤 알림을 받아 "맨 아래에서 벗어났는지"(↓ 버튼 표시, 자동 따라가기 중단)를 판정한다.
    ///
    /// 평소에는 상대 위치로 본다. 스트리밍 중에는 답변이 자라는 것만으로도 상대 위치가 내려가므로,
    /// 스크롤 위치가 실제로 위로 움직였을 때만 벗어난 것으로 보고 맨 아래로 돌아오면 다시 따라간다.
    fn chat_scrolled_up_after(&mut self, vp: ChatViewport) -> bool {
        const FOLLOW_BREAK_PX: f32 = 8.0;
        // 휠·터치패드·드래그는 여러 걸음으로 온다. 따라가던 중에 먼 아래에서 맨 위(0)로 한 번에 뛴 것은
        // 스크롤 상태가 초기화된 것이므로 사용자가 올린 것으로 보지 않고, 다음 청크가 다시 맨 아래로 데려온다.
        const RESET_JUMP_MIN_PX: f32 = 200.0;
        let at_bottom = vp.gap <= FOLLOW_BREAK_PX;
        let reset_jump = !self.chat_scrolled_up
            && vp.abs_y <= 0.5
            && self.chat_follow_anchor_y > RESET_JUMP_MIN_PX;
        let moved_up = !at_bottom
            && !reset_jump
            && vp.abs_y < self.chat_follow_anchor_y - FOLLOW_BREAK_PX;
        if at_bottom || vp.abs_y > self.chat_follow_anchor_y {
            self.chat_follow_anchor_y = vp.abs_y;
        }
        if !self.is_streaming {
            return vp.overflow && vp.rel_y < 0.96;
        }
        !at_bottom && (self.chat_scrolled_up || moved_up)
    }

    fn show_toast(&mut self, msg: impl Into<String>) {
        self.toast = Some((msg.into(), 3));
    }

    pub(crate) fn is_conv_summary_in_progress(&self, c: &ConversationSummary) -> bool {
        c.in_progress
            || (self.is_streaming
                && self.active_conv_id.as_deref() == Some(c.conversation_id.as_str()))
            || self
                .remote_in_progress_convs
                .contains(c.conversation_id.as_str())
    }

    pub(crate) fn has_any_in_progress_conversation(&self) -> bool {
        self.is_streaming
            || !self.remote_in_progress_convs.is_empty()
            || self.conversations.iter().any(|c| c.in_progress)
    }

    fn sync_remote_in_progress_from_status(&mut self, running: &[String]) {
        self.remote_in_progress_convs.clear();
        for id in running {
            let trimmed = id.trim();
            if !trimmed.is_empty() {
                self.remote_in_progress_convs.insert(trimmed.to_string());
            }
        }
        for c in &mut self.conversations {
            if c.in_progress && !self.remote_in_progress_convs.contains(c.conversation_id.as_str())
            {
                c.in_progress = false;
            }
        }
    }

    pub(crate) fn picker_models(&self) -> Vec<&BardModeOption> {
        let in_picker: Vec<&BardModeOption> =
            self.models.iter().filter(|m| m.in_picker).collect();
        if !in_picker.is_empty() {
            in_picker
        } else {
            self.models.iter().collect()
        }
    }

    pub(crate) fn selected_model(&self) -> Option<&BardModeOption> {
        if let Some(id) = &self.selected_model_id
            && let Some(found) = self.models.iter().find(|m| &m.id == id)
        {
            return Some(found);
        }
        self.picker_models().into_iter().next()
    }

    pub(crate) fn find_bot(&self, id: &str) -> Option<&BotSummary> {
        self.bots.iter().find(|b| b.id == id)
    }

    /// 서버에 등록된 기기와 이 PC 데몬 상태를 병합해 캐시된 원격 기기 목록을 재계산한다.
    fn rebuild_cached_remote_devices(&mut self) {
        let mut out: Vec<RegisteredDevice> = self.devices.clone();
        if !self.remote_status.device_id.is_empty() {
            if let Some(local) = out
                .iter_mut()
                .find(|d| d.device_id.eq_ignore_ascii_case(&self.remote_status.device_id))
            {
                local.remote_enabled = self.remote_status.remote_enabled;
                if self.remote_status.tool_count > 0 {
                    local.tool_count = self.remote_status.tool_count;
                }
                local.folders = Some(self.remote_status.connected_folders.clone());
            } else {
                out.insert(
                    0,
                    RegisteredDevice {
                        device_id: self.remote_status.device_id.clone(),
                        device_name: self.remote_status.device_name.clone(),
                        remote_enabled: self.remote_status.remote_enabled,
                        tool_count: self.remote_status.tool_count,
                        folders: Some(self.remote_status.connected_folders.clone()),
                    },
                );
            }
        }
        self.cached_remote_devices = out;
    }

    /// 서버에 등록된 기기와 이 PC 데몬 상태를 병합한 선택 가능 원격 기기 목록을 반환한다.
    pub(crate) fn available_remote_devices(&self) -> &[RegisteredDevice] {
        &self.cached_remote_devices
    }

    /// 현재 태스크 모드에서 대상으로 선택된 원격 기기를 반환한다.
    pub(crate) fn selected_target_device(&self) -> Option<&RegisteredDevice> {
        let all = self.available_remote_devices();
        if let Some(id) = &self.selected_device_id
            && let Some(found) = all.iter().find(|d| d.device_id.eq_ignore_ascii_case(id))
        {
            return Some(found);
        }
        all.iter()
            .find(|d| d.remote_enabled)
            .or_else(|| all.first())
    }

    fn ensure_selected_device(&mut self) {
        self.rebuild_cached_remote_devices();
        let valid = self.selected_device_id.as_ref().is_some_and(|id| {
            self.cached_remote_devices
                .iter()
                .any(|d| d.device_id.eq_ignore_ascii_case(id))
        });
        if !valid {
            self.selected_device_id = self
                .cached_remote_devices
                .iter()
                .find(|d| d.remote_enabled)
                .or_else(|| self.cached_remote_devices.first())
                .map(|d| d.device_id.clone());
        }
    }

    fn reload_conversations(&mut self) -> Task<Message> {
        self.conv_list_seq = self.conv_list_seq.wrapping_add(1);
        self.conversations_loading = true;
        self.loading_more_conversations = false;
        Task::perform(ipc::list_conversations(60), Message::ConversationsLoaded)
    }

    fn refresh_active_conversation(&mut self, include_sidebar: bool) -> Task<Message> {
        if self.is_streaming
            || self.refreshing_conversation
            || self.loading_history
            || self.active_section != ActiveSection::Chat
        {
            return Task::none();
        }
        let Some(conv_id) = self.active_conv_id.clone() else {
            return if include_sidebar {
                self.reload_conversations()
            } else {
                Task::none()
            };
        };
        self.refreshing_conversation = true;
        self.pending_conv_refresh = false;
        self.pending_conv_refresh_timer_seq = None;
        self.last_conv_refresh_at = Some(Instant::now());
        self.preserve_scroll_on_turns_load = true;
        self.conv_load_seq = self.conv_load_seq.wrapping_add(1);
        let seq = self.conv_load_seq;
        if self.active_conv_is_monothread {
            let mono_task = Task::perform(
                ipc::get_agent_monothread(conv_id, 30, String::new()),
                move |res| Message::AgentMonothreadLoaded(seq, res.map(Box::new)),
            );
            let runs_task = Task::perform(ipc::list_agent_runs(true), Message::AgentRunsLoaded);
            return if include_sidebar {
                Task::batch([self.reload_conversations(), mono_task, runs_task])
            } else {
                Task::batch([mono_task, runs_task])
            };
        }
        let id_for_cb = conv_id.clone();
        let turns_task = Task::perform(ipc::list_turns(conv_id, 50), move |res| {
            Message::TurnsLoaded(seq, id_for_cb, res)
        });
        if include_sidebar {
            Task::batch([self.reload_conversations(), turns_task])
        } else {
            turns_task
        }
    }

    fn handle_auto_refresh_hint(&mut self, session_id: &str) -> Task<Message> {
        match decide_auto_refresh_conversation(
            self.active_conv_id.as_deref(),
            session_id,
            self.active_section == ActiveSection::Chat,
            self.is_streaming,
            self.refreshing_conversation || self.loading_history,
            self.last_conv_refresh_at,
            Instant::now(),
            AUTO_REFRESH_COOLDOWN,
        ) {
            AutoRefreshDecision::Ignore => Task::none(),
            AutoRefreshDecision::RefreshNow => self.refresh_active_conversation(false),
            AutoRefreshDecision::DeferUntilIdle => {
                self.pending_conv_refresh = true;
                Task::none()
            }
            AutoRefreshDecision::DeferFor(delay) => {
                self.pending_conv_refresh = true;
                if self.pending_conv_refresh_timer_seq.is_some() {
                    return Task::none();
                }
                self.auto_refresh_timer_seq = self.auto_refresh_timer_seq.wrapping_add(1);
                let timer_seq = self.auto_refresh_timer_seq;
                self.pending_conv_refresh_timer_seq = Some(timer_seq);
                let conv_id = self.active_conv_id.clone().unwrap_or_default();
                Task::perform(
                    async move {
                        tokio::time::sleep(delay).await;
                    },
                    move |_| Message::DeferredConversationRefreshDue(timer_seq, conv_id),
                )
            }
        }
    }

    fn flush_pending_auto_refresh(&mut self) -> Task<Message> {
        if !self.pending_conv_refresh {
            return Task::none();
        }
        let Some(conv_id) = self.active_conv_id.clone() else {
            self.pending_conv_refresh = false;
            self.pending_conv_refresh_timer_seq = None;
            return Task::none();
        };
        self.handle_auto_refresh_hint(&conv_id)
    }

    fn refresh_all_data(&mut self, include_recovery_init: bool) -> Task<Message> {
        self.error_banner = None;
        self.usage_loading = true;
        self.models_loading = true;
        self.bots_loading = true;
        self.notebooks_loading = true;
        self.schedules_loading = true;
        self.library_loading = true;
        let conv_task = self.reload_conversations();
        let mut tasks = vec![
            Task::perform(ipc::health(), Message::HealthLoaded),
            Task::perform(ipc::get_profile(), Message::ProfileLoaded),
            Task::perform(ipc::get_usage(), Message::UsageLoaded),
            Task::perform(ipc::list_models(), Message::ModelsLoaded),
            Task::perform(ipc::list_bots(), Message::BotsLoaded),
            Task::perform(ipc::list_devices(), Message::DevicesLoaded),
            Task::perform(ipc::get_remote_status(), Message::RemoteStatusLoaded),
            conv_task,
            Task::perform(ipc::list_notebooks(), Message::NotebooksLoaded),
            Task::perform(ipc::list_schedules(), Message::SchedulesLoaded),
            Task::perform(ipc::list_library(), Message::LibraryLoaded),
        ];
        if include_recovery_init {
            tasks.push(Task::perform(ipc::get_preferences(), Message::PreferencesLoaded));
            if self.avatar_handle.is_none() {
                tasks.push(Task::perform(ipc::get_avatar_bytes(), Message::AvatarLoaded));
            }
        }
        Task::batch(tasks)
    }

    fn recover_daemon_if_disconnected(&mut self, device_name: &str) -> Task<Message> {
        self.daemon_connecting = false;
        if self.daemon_connected {
            return Task::none();
        }
        self.daemon_connected = true;
        if !device_name.is_empty() {
            self.daemon_label = device_name.to_string();
        }
        self.refresh_all_data(true)
    }

    fn update(&mut self, message: Message) -> Task<Message> {
        let task = self.update_inner(message);
        self.sync_tray_state();
        task
    }

    fn update_inner(&mut self, message: Message) -> Task<Message> {
        match message {
            Message::WindowOpened(id) => {
                self.main_window = Some(id);
                self.sync_system_theme_if_needed();
                let mut tasks = Vec::new();
                if self.theme_mode == ThemeMode::System {
                    tasks.push(system::theme().map(Message::SystemThemeChanged));
                }
                tasks.push(self.preload_visible_images());
                if !self.messages.is_empty() {
                    tasks.push(Self::scroll_to_bottom());
                }
                Task::batch(tasks)
            }
            Message::WindowCloseRequested(id) => {
                if self.close_to_tray && self.tray_available {
                    if self.main_window == Some(id) {
                        self.main_window = None;
                        self.release_hidden_window_caches();
                    }
                    window::close(id)
                } else {
                    self.quit_app()
                }
            }
            Message::WindowClosed(id) => {
                if self.main_window == Some(id) {
                    self.main_window = None;
                    self.release_hidden_window_caches();
                }
                Task::none()
            }
            Message::TrayEventReceived(ev) => match ev {
                tray::TrayEvent::Ready { available, updater } => {
                    self.tray_available = available;
                    self.tray_tx = updater;
                    if !available && self.main_window.is_none() {
                        return self.open_or_focus_window();
                    }
                    Task::none()
                }
                tray::TrayEvent::WatcherAvailabilityChanged(available) => {
                    self.tray_available = available;
                    Task::none()
                }
                tray::TrayEvent::Action(action) => match action {
                    tray::TrayAction::ShowWindow => self.open_or_focus_window(),
                    tray::TrayAction::ToggleWindow => {
                        if self.main_window.is_some() {
                            self.hide_window_to_tray()
                        } else {
                            self.open_or_focus_window()
                        }
                    }
                    tray::TrayAction::NewChat => {
                        let open = self.open_or_focus_window();
                        let chat = self.update_inner(Message::NewChat);
                        Task::batch([open, chat])
                    }
                    tray::TrayAction::ToggleRemote => {
                        self.update_inner(Message::ToggleRemoteEnabled)
                    }
                    tray::TrayAction::OpenSettings => {
                        let open = self.open_or_focus_window();
                        let settings = self.update_inner(Message::OpenSettingsModal);
                        Task::batch([open, settings])
                    }
                    tray::TrayAction::Quit => self.quit_app(),
                },
            },
            Message::ToggleCloseToTray => {
                self.close_to_tray = !self.close_to_tray;
                let enabled = self.close_to_tray;
                self.show_toast(t(
                    self.locale,
                    if enabled {
                        "창 닫기 시 트레이 최소화를 켰습니다"
                    } else {
                        "창 닫기 시 앱을 바로 종료합니다"
                    },
                ));
                Task::perform(
                    ipc::save_preferences(serde_json::json!({ "close_to_tray": enabled })),
                    Message::PreferencesSaved,
                )
            }
            Message::ToggleStartInTaskMode => {
                self.start_in_task_mode = !self.start_in_task_mode;
                self.apply_start_mode();
                let enabled = self.start_in_task_mode;
                self.show_toast(t(
                    self.locale,
                    if enabled {
                        "새 채팅을 태스크 모드로 시작합니다"
                    } else {
                        "새 채팅이 마지막에 쓴 모드를 따릅니다"
                    },
                ));
                Task::perform(
                    ipc::save_preferences(serde_json::json!({ "start_in_task_mode": enabled })),
                    Message::PreferencesSaved,
                )
            }
            Message::Tick => {
                if self.voice_recorder.is_some() {
                    self.recording_seconds = self.recording_seconds.saturating_add(1);
                }
                if let Some((_, ttl)) = &mut self.toast {
                    if *ttl <= 1 {
                        self.toast = None;
                    } else {
                        *ttl -= 1;
                    }
                }
                Task::none()
            }
            Message::OmarchyThemeChanged(generation) => {
                if self.theme_mode == ThemeMode::System && generation != self.palette.generation {
                    let next =
                        AppTheme::load_with_mode(self.theme_mode, self.system_dark_fallback);
                    self.set_palette(next);
                }
                Task::none()
            }
            Message::SystemThemeChanged(mode) => {
                self.system_dark_fallback = matches!(mode, iced::theme::Mode::Dark);
                if self.theme_mode == ThemeMode::System {
                    let next =
                        AppTheme::load_with_mode(self.theme_mode, self.system_dark_fallback);
                    self.set_palette(next);
                }
                Task::none()
            }
            Message::RuntimeEvent(ev) => match ev {
                Event::Window(window::Event::Resized(size)) => {
                    self.window_width = size.width;
                    self.window_height = size.height;
                    self.sidebar_width = clamp_sidebar_width(self.sidebar_width, self.window_width);
                    self.clear_selections();
                    Task::none()
                }
                Event::Window(window::Event::FileHovered(_)) => {
                    self.file_hovering = true;
                    Task::none()
                }
                Event::Window(window::Event::FilesHoveredLeft) => {
                    self.file_hovering = false;
                    Task::none()
                }
                Event::Window(window::Event::FileDropped(path)) => {
                    self.file_hovering = false;
                    if path.is_file() && !self.attached_files.contains(&path) {
                        let name = path
                            .file_name()
                            .map(|s| s.to_string_lossy().to_string())
                            .unwrap_or_else(|| path.display().to_string());
                        self.attached_files.push(path);
                        self.show_toast(format!(
                            "{}: {name}",
                            pick(
                                self.locale,
                                "파일 첨부됨",
                                "Attached file",
                                "ファイルを添付しました",
                                "已附加文件",
                            )
                        ));
                    }
                    Task::none()
                }
                Event::Keyboard(keyboard::Event::KeyPressed {
                    key, modifiers, ..
                }) => {
                    if is_refresh_shortcut(&key, modifiers) {
                        return self.update_inner(Message::RefreshActiveConversation);
                    }
                    if modifiers.control() {
                        if let keyboard::Key::Character(ref ch) = key {
                            match ch.as_str() {
                                "n" | "N" => return self.update_inner(Message::NewChat),
                                "o" | "O" if modifiers.shift() => {
                                    return self.update_inner(Message::NewChat);
                                }
                                "b" | "B" => return self.update_inner(Message::ToggleSidebar),
                                "k" | "K" => return self.update_inner(Message::OpenSearchModal),
                                "q" | "Q" => return self.quit_app(),
                                "," => return self.update_inner(Message::OpenSettingsModal),
                                _ => {}
                            }
                        }
                    } else if matches!(key, keyboard::Key::Named(keyboard::key::Named::Escape)) {
                        if self.computer_use.prompt.take().is_some() {
                            return Task::none();
                        }
                        if self.debug_info_msg_idx.is_some() {
                            self.debug_info_msg_idx = None;
                            return Task::none();
                        }
                        if self.canvas_preview.is_some() {
                            self.canvas_selection.clear();
                            self.canvas_preview = None;
                            return Task::none();
                        }
                        if self.search_modal_open {
                            self.search_modal_open = false;
                            return Task::none();
                        }
                        if self.settings_modal_open {
                            self.settings_modal_open = false;
                            return Task::none();
                        }
                        if self.settings_menu_open {
                            self.settings_menu_open = false;
                            self.settings_theme_sub = false;
                            self.settings_lang_sub = false;
                            return Task::none();
                        }
                        if self.header_conv_menu_open {
                            self.header_conv_menu_open = false;
                            return Task::none();
                        }
                        if self.tools_menu_open {
                            self.tools_menu_open = false;
                            return Task::none();
                        }
                        if self.model_menu_open {
                            self.model_menu_open = false;
                            self.thinking_submenu_open = false;
                            return Task::none();
                        }
                        if self.device_menu_open {
                            self.device_menu_open = false;
                            return Task::none();
                        }
                        if self.more_menu_open {
                            self.more_menu_open = false;
                            return Task::none();
                        }
                        if self.filter_menu_open {
                            self.filter_menu_open = false;
                            return Task::none();
                        }
                        if self.conv_menu_target.is_some() {
                            self.conv_menu_target = None;
                            self.conv_menu_notebook_sub = false;
                            return Task::none();
                        }
                        if self.mention_query.is_some() {
                            self.mention_query = None;
                            return Task::none();
                        }
                        if self.renaming_conv_id.is_some() {
                            return self.update(Message::CancelRename);
                        }
                        if self.is_streaming {
                            return self.update(Message::AbortStream);
                        }
                    }
                    Task::none()
                }
                _ => Task::none(),
            },
            Message::HealthLoaded(Ok(h)) => {
                self.daemon_connecting = false;
                self.daemon_connected = h.ok;
                self.daemon_label = if h.ok {
                    h.device_name.clone()
                } else {
                    t(self.locale, "데몬 비정상").into()
                };
                if h.ok && !h.device_id.is_empty() && self.remote_status.device_id.is_empty() {
                    self.remote_status.device_id = h.device_id;
                    if self.remote_status.device_name.is_empty() {
                        self.remote_status.device_name = h.device_name;
                    }
                    self.ensure_selected_device();
                } else {
                    self.rebuild_cached_remote_devices();
                }
                Task::none()
            }
            Message::HealthLoaded(Err(e)) => {
                self.daemon_connecting = false;
                self.daemon_connected = false;
                self.daemon_label = t(self.locale, "데몬 미연결").into();
                self.error_banner = Some(match self.locale {
                    Locale::Ko => format!(
                        "{e}\n`systemctl --user start gemini-remote.service`로 데몬을 시작하세요."
                    ),
                    Locale::En => format!(
                        "{e}\nStart the daemon with `systemctl --user start gemini-remote.service`."
                    ),
                    Locale::Ja => format!(
                        "{e}\n`systemctl --user start gemini-remote.service` でデーモンを起動してください。"
                    ),
                    Locale::Zh => format!(
                        "{e}\n请运行 `systemctl --user start gemini-remote.service` 启动守护进程。"
                    ),
                });
                Task::none()
            }
            Message::ProfileLoaded(Ok(p)) => {
                self.profile = p;
                Task::none()
            }
            Message::ProfileLoaded(Err(_)) => Task::none(),
            Message::AvatarLoaded(Ok(bytes)) => {
                if !bytes.is_empty() {
                    self.avatar_handle = Some(image::Handle::from_bytes(bytes));
                }
                Task::none()
            }
            Message::AvatarLoaded(Err(_)) => Task::none(),
            Message::ModelsLoaded(Ok(res)) => {
                self.models_loading = false;
                self.mode_picker_title = res.mode_picker_title;
                if self.profile.tier.is_empty() && !res.tier.is_empty() {
                    self.profile.tier = res.tier;
                }
                self.models = res.models;
                let keep_valid = self
                    .selected_model_id
                    .as_ref()
                    .is_some_and(|id| self.models.iter().any(|m| &m.id == id));
                if !keep_valid {
                    self.selected_model_id = self
                        .picker_models()
                        .first()
                        .map(|m| m.id.clone());
                }
                Task::none()
            }
            Message::ModelsLoaded(Err(_)) => {
                self.models_loading = false;
                Task::none()
            }
            Message::BotsLoaded(Ok(res)) => {
                self.bots_loading = false;
                self.bots = res.bots;
                Task::none()
            }
            Message::BotsLoaded(Err(_)) => {
                self.bots_loading = false;
                Task::none()
            }
            Message::DevicesLoaded(Ok(res)) => {
                self.devices = res.devices;
                self.ensure_selected_device();
                Task::none()
            }
            Message::DevicesLoaded(Err(_)) => Task::none(),
            Message::RemoteStatusLoaded(Ok(snap)) => {
                let device_name = snap.device_name.clone();
                self.sync_remote_in_progress_from_status(&snap.running_sessions);
                self.remote_status = snap;
                self.ensure_selected_device();
                self.recover_daemon_if_disconnected(&device_name)
            }
            Message::RemoteStatusLoaded(Err(_)) => Task::none(),
            Message::ComputerUse(msg) => self.update_computer_use(msg),
            Message::RemoteEventReceived(ev) => match ev {
                RemoteEvent::Status(snap) => {
                    let device_name = snap.device_name.clone();
                    self.sync_remote_in_progress_from_status(&snap.running_sessions);
                    self.remote_status = snap;
                    self.ensure_selected_device();
                    self.recover_daemon_if_disconnected(&device_name)
                }
                RemoteEvent::Tool(tool_ev) => {
                    if tool_ev.phase == "status_changed" {
                        if tool_ev.tool_name == "conversations_updated" {
                            let reload_list = self.reload_conversations();
                            let refresh = self.handle_auto_refresh_hint(&tool_ev.session_id);
                            return Task::batch([reload_list, refresh]);
                        }
                        if let Some(task_name) = tool_ev.tool_name.strip_prefix("scheduled_task:") {
                            self.show_toast(format!(
                                "{}: {task_name}",
                                pick(
                                    self.locale,
                                    "예약 작업 완료",
                                    "Scheduled task finished",
                                    "スケジュールタスク完了",
                                    "定时任务已完成",
                                )
                            ));
                            return Task::batch([
                                self.reload_conversations(),
                                Task::perform(ipc::list_schedules(), Message::SchedulesLoaded),
                            ]);
                        }
                        return Task::none();
                    }
                    let is_turn_completed = tool_ev.phase == "turn_completed";
                    let turn_session_id = if is_turn_completed {
                        tool_ev.session_id.clone()
                    } else {
                        String::new()
                    };
                    match tool_ev.phase.as_str() {
                        "started" | "start" => {
                            self.remote_status.current_tool = tool_ev.tool_name.clone();
                            self.remote_status.current_tool_args = tool_ev.args_brief.clone();
                            if !tool_ev.session_id.is_empty()
                                && tool_ev.tool_name != "remote_session"
                            {
                                self.remote_in_progress_convs
                                    .insert(tool_ev.session_id.clone());
                            }
                        }
                        "finished" | "done" | "error" => {
                            self.remote_status.current_tool.clear();
                            self.remote_status.current_tool_args.clear();
                        }
                        "session_ended" | "turn_completed" => {
                            self.remote_status.current_tool.clear();
                            self.remote_status.current_tool_args.clear();
                            if !tool_ev.session_id.is_empty() {
                                self.remote_in_progress_convs.remove(&tool_ev.session_id);
                                for c in &mut self.conversations {
                                    if c.conversation_id == tool_ev.session_id {
                                        c.in_progress = false;
                                    }
                                }
                            }
                        }
                        _ => {}
                    }
                    const MAX_RECENT_TOOL_EVENTS: usize = 20;
                    self.remote_status.recent_events.push(tool_ev);
                    if self.remote_status.recent_events.len() > MAX_RECENT_TOOL_EVENTS {
                        let excess = self.remote_status.recent_events.len() - MAX_RECENT_TOOL_EVENTS;
                        self.remote_status.recent_events.drain(..excess);
                    }
                    if is_turn_completed {
                        let refresh = self.handle_auto_refresh_hint(&turn_session_id);
                        let trimmed = turn_session_id.trim();
                        if !trimmed.is_empty() && self.active_conv_id.as_deref() == Some(trimmed) {
                            return Task::batch([self.reload_conversations(), refresh]);
                        }
                        return refresh;
                    }
                    Task::none()
                }
            },
            Message::ToggleDeviceMenu => {
                self.device_menu_open = !self.device_menu_open;
                if self.device_menu_open {
                    self.model_menu_open = false;
                }
                Task::none()
            }
            Message::CloseDeviceMenu => {
                self.device_menu_open = false;
                Task::none()
            }
            Message::SelectDevice(id) => {
                self.selected_device_id = Some(id);
                self.device_menu_open = false;
                Task::none()
            }
            Message::ToggleRemoteEnabled => {
                if self.remote_busy {
                    return Task::none();
                }
                self.remote_busy = true;
                let next = !self.remote_status.remote_enabled;
                let label = t(
                    self.locale,
                    if next {
                        "원격 제어를 켰습니다"
                    } else {
                        "원격 제어를 껐습니다"
                    },
                )
                .to_string();
                Task::perform(ipc::toggle_remote(next), move |res| {
                    Message::RemoteActionDone(label, res)
                })
            }
            Message::SyncRemoteRegistration => {
                if self.remote_busy {
                    return Task::none();
                }
                self.remote_busy = true;
                let msg = t(self.locale, "기기 등록 상태를 동기화했습니다").to_string();
                Task::perform(ipc::register_remote(), move |res| {
                    Message::RemoteActionDone(msg, res)
                })
            }
            Message::PickRemoteFolder => {
                if self.remote_busy {
                    return Task::none();
                }
                Task::perform(
                    filepicker::pick_folder(self.locale),
                    Message::RemoteFolderPicked,
                )
            }
            Message::RemoteFolderPicked(Ok(Some(path))) => {
                self.remote_busy = true;
                let path_str = path.to_string_lossy().to_string();
                let msg = t(self.locale, "허용 폴더를 추가했습니다").to_string();
                Task::perform(ipc::add_remote_folder(path_str), move |res| {
                    Message::RemoteActionDone(msg, res)
                })
            }
            Message::RemoteFolderPicked(Ok(None)) => Task::none(),
            Message::RemoteFolderPicked(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "폴더 선택 실패",
                        "Failed to select folder",
                        "フォルダの選択に失敗",
                        "选择文件夹失败",
                    )
                ));
                Task::none()
            }
            Message::FolderDraftChanged(val) => {
                self.folder_input_draft = val;
                Task::none()
            }
            Message::AddRemoteFolderManual => {
                let raw = self.folder_input_draft.trim().to_string();
                if raw.is_empty() || self.remote_busy {
                    return Task::none();
                }
                self.remote_busy = true;
                self.folder_input_draft.clear();
                let msg = t(self.locale, "허용 폴더를 추가했습니다").to_string();
                Task::perform(ipc::add_remote_folder(raw), move |res| {
                    Message::RemoteActionDone(msg, res)
                })
            }
            Message::RemoveRemoteFolder(path) => {
                if self.remote_busy {
                    return Task::none();
                }
                self.remote_busy = true;
                let msg = t(self.locale, "허용 폴더를 제거했습니다").to_string();
                Task::perform(ipc::remove_remote_folder(path), move |res| {
                    Message::RemoteActionDone(msg, res)
                })
            }
            Message::RemoteActionDone(toast_msg, Ok(snap)) => {
                self.remote_busy = false;
                self.remote_status = snap;
                self.ensure_selected_device();
                self.show_toast(toast_msg);
                Task::perform(ipc::list_devices(), Message::DevicesLoaded)
            }
            Message::RemoteActionDone(_, Err(e)) => {
                self.remote_busy = false;
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "원격 제어 변경 실패",
                        "Failed to update remote control",
                        "リモート制御の変更に失敗",
                        "更新远程控制失败",
                    )
                ));
                Task::none()
            }
            Message::NotebooksLoaded(Ok(res)) => {
                self.notebooks_loading = false;
                self.notebooks = res.notebooks;
                Task::none()
            }
            Message::NotebooksLoaded(Err(_)) => {
                self.notebooks_loading = false;
                Task::none()
            }
            Message::SchedulesLoaded(Ok(res)) => {
                self.schedules_loading = false;
                self.schedules = res.schedules;
                self.recommended_schedules = res.recommended;
                Task::none()
            }
            Message::SchedulesLoaded(Err(_)) => {
                self.schedules_loading = false;
                Task::none()
            }
            Message::LibraryLoaded(Ok(res)) => {
                self.library_loading = false;
                self.library_items = res.items;
                if self.main_window.is_some()
                    && matches!(
                        self.active_section,
                        ActiveSection::Library | ActiveSection::Images
                    )
                {
                    self.preload_library_images()
                } else {
                    Task::none()
                }
            }
            Message::LibraryLoaded(Err(_)) => {
                self.library_loading = false;
                Task::none()
            }
            Message::LibraryImageLoaded(id, Ok(bytes)) => {
                self.inflight_image_keys.remove(&id);
                if self.main_window.is_none() {
                    return Task::none();
                }
                if bytes.is_empty() {
                    self.record_failed_image_key(id);
                } else {
                    let bytes_len = bytes.len();
                    self.remove_failed_image_key(&id);
                    self.cache_library_image(id, bytes_len, image::Handle::from_bytes(bytes));
                }
                Task::none()
            }
            Message::LibraryImageLoaded(id, Err(_)) => {
                self.inflight_image_keys.remove(&id);
                self.record_failed_image_key(id);
                Task::none()
            }
            Message::RetryImageLoad(key, url) => {
                self.remove_failed_image_key(&key);
                if url.trim().is_empty() || !self.inflight_image_keys.insert(key.clone()) {
                    return Task::none();
                }
                Task::perform(ipc::fetch_library_image(url), move |r| {
                    Message::LibraryImageLoaded(key, r)
                })
            }
            Message::RetryLibraryImage(key) => {
                self.remove_failed_image_key(&key);
                if self.library_image_cache.contains_key(&key) {
                    return Task::none();
                }
                let Some(url) = self.resolve_image_url_for_key(&key) else {
                    return Task::none();
                };
                if url.trim().is_empty() || !self.inflight_image_keys.insert(key.clone()) {
                    return Task::none();
                }
                Task::perform(ipc::fetch_library_image(url), move |r| {
                    Message::LibraryImageLoaded(key, r)
                })
            }
            Message::PreferencesLoaded(Ok(prefs)) => {
                if !prefs.selected_model_id.is_empty() {
                    self.selected_model_id = Some(prefs.selected_model_id);
                }
                if prefs.thinking_level > 0 {
                    self.thinking_level = prefs.thinking_level;
                }
                let next_mode = ThemeMode::from_str(&prefs.theme_mode);
                if next_mode != self.theme_mode {
                    self.theme_mode = next_mode;
                    let next =
                        AppTheme::load_with_mode(self.theme_mode, self.system_dark_fallback);
                    self.set_palette(next);
                }
                let next_lang = LanguagePref::from_str(&prefs.language);
                self.language_pref = next_lang;
                self.locale = next_lang.resolve();
                self.personal_intelligence = prefs.personal_intelligence;
                self.custom_instructions_draft = prefs.custom_instructions;
                self.close_to_tray = prefs.close_to_tray;
                self.start_in_task_mode = prefs.start_in_task_mode;
                if !std::mem::replace(&mut self.start_mode_applied, true) {
                    self.apply_start_mode();
                }
                if prefs.sidebar_width > 0 {
                    self.sidebar_width =
                        clamp_sidebar_width(prefs.sidebar_width as f32, self.window_width);
                }
                Task::none()
            }
            Message::PreferencesLoaded(Err(_)) => Task::none(),
            Message::PreferencesSaved(Ok(_)) => Task::none(),
            Message::PreferencesSaved(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "환경설정 저장 실패",
                        "Failed to save preferences",
                        "環境設定の保存に失敗",
                        "保存偏好设置失败",
                    )
                ));
                Task::none()
            }
            Message::UsageLoaded(Ok(mut u)) => {
                self.usage_loading = false;
                u.buckets.sort_by_key(usage_bucket_sort_key);
                self.usage_info = Some(u);
                Task::none()
            }
            Message::UsageLoaded(Err(_)) => {
                self.usage_loading = false;
                Task::none()
            }
            Message::QuotaLoaded(Ok(q)) => {
                self.quota_info = Some(q);
                Task::none()
            }
            Message::QuotaLoaded(Err(_)) => Task::none(),
            Message::RefreshSkills => {
                self.skills_loading = true;
                Task::perform(ipc::list_skills(true), Message::SkillsLoaded)
            }
            Message::SkillsLoaded(Ok(res)) => {
                self.skills = res.skills;
                self.skills_loading = false;
                self.skills_loaded = true;
                Task::none()
            }
            Message::SkillsLoaded(Err(e)) => {
                self.skills_loading = false;
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "서버 스킬 조회 실패",
                        "Failed to load server skills",
                        "サーバースキルの取得に失敗",
                        "加载云端技能失败",
                    )
                ));
                Task::none()
            }
            Message::ToggleSkillEnabled(idx) => {
                let Some(sk) = self.skills.get_mut(idx) else {
                    return Task::none();
                };
                if self.toggling_skill_id.as_deref() == Some(sk.skill_id.as_str()) {
                    return Task::none();
                }
                let prev = sk.enabled;
                let next = !prev;
                let skill_id = sk.skill_id.clone();
                sk.enabled = next;
                self.toggling_skill_id = Some(skill_id.clone());
                Task::perform(
                    ipc::set_skill_enabled(skill_id.clone(), next),
                    move |res| Message::SkillToggled(skill_id, prev, res),
                )
            }
            Message::SkillToggled(skill_id, prev, Ok(updated)) => {
                if self.toggling_skill_id.as_deref() == Some(skill_id.as_str()) {
                    self.toggling_skill_id = None;
                }
                let final_enabled = if !updated.skill_id.is_empty() {
                    if let Some(sk) = self.skills.iter_mut().find(|s| s.skill_id == skill_id) {
                        *sk = updated.clone();
                    }
                    updated.enabled
                } else {
                    !prev
                };
                self.show_toast(t(
                    self.locale,
                    if final_enabled {
                        "스킬을 켰습니다"
                    } else {
                        "스킬을 껐습니다"
                    },
                ));
                Task::none()
            }
            Message::SkillToggled(skill_id, prev, Err(e)) => {
                if self.toggling_skill_id.as_deref() == Some(skill_id.as_str()) {
                    self.toggling_skill_id = None;
                }
                if let Some(sk) = self.skills.iter_mut().find(|s| s.skill_id == skill_id) {
                    sk.enabled = prev;
                }
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "스킬 상태 변경 실패",
                        "Failed to toggle skill",
                        "スキル状態の変更に失敗",
                        "切换技能状态失败",
                    )
                ));
                Task::none()
            }
            Message::RefreshAll => {
                self.model_menu_open = false;
                self.thinking_submenu_open = false;
                self.device_menu_open = false;
                self.tools_menu_open = false;
                self.more_menu_open = false;
                self.filter_menu_open = false;
                self.conv_menu_target = None;
                let mut tasks = vec![self.refresh_all_data(false)];
                if self.settings_modal_open || self.skills_loaded {
                    tasks.push(Task::perform(ipc::get_quota(), Message::QuotaLoaded));
                    self.skills_loading = true;
                    tasks.push(Task::perform(ipc::list_skills(true), Message::SkillsLoaded));
                }
                Task::batch(tasks)
            }
            Message::ToggleSidebar => {
                self.sidebar_open = !self.sidebar_open;
                self.text_selection.clear();
                if !self.sidebar_open {
                    self.sidebar_resizing = false;
                    self.sidebar_resize_hovered = false;
                    self.sidebar_resize_start_width = None;
                }
                Task::none()
            }
            Message::StartSidebarResize => {
                if self.sidebar_open {
                    self.sidebar_resizing = true;
                    self.sidebar_resize_start_width = Some(self.sidebar_width);
                }
                Task::none()
            }
            Message::SidebarResizeHover(hovered) => {
                self.sidebar_resize_hovered = hovered;
                Task::none()
            }
            Message::ResetSidebarWidth => {
                self.sidebar_resizing = false;
                self.sidebar_resize_start_width = None;
                let next = clamp_sidebar_width(SIDEBAR_DEFAULT_WIDTH, self.window_width);
                if (self.sidebar_width - next).abs() < 0.5 {
                    return Task::none();
                }
                self.sidebar_width = next;
                self.text_selection.clear();
                Task::perform(
                    ipc::save_preferences(serde_json::json!({ "sidebar_width": next.round() as i32 })),
                    Message::PreferencesSaved,
                )
            }
            Message::SidebarResizeEvent(ev) => match ev {
                Event::Mouse(mouse::Event::CursorMoved { position }) => {
                    if self.sidebar_resizing {
                        let next = clamp_sidebar_width(position.x, self.window_width);
                        if (self.sidebar_width - next).abs() >= 1.0 {
                            self.sidebar_width = next;
                            self.text_selection.clear();
                        }
                    }
                    Task::none()
                }
                Event::Mouse(mouse::Event::ButtonReleased(mouse::Button::Left))
                | Event::Window(window::Event::Unfocused) => {
                    if !self.sidebar_resizing {
                        return Task::none();
                    }
                    self.sidebar_resizing = false;
                    let start = self.sidebar_resize_start_width.take();
                    if start.is_some_and(|w| (self.sidebar_width - w).abs() < 1.0) {
                        return Task::none();
                    }
                    let saved_w = self.sidebar_width.round() as i32;
                    Task::perform(
                        ipc::save_preferences(serde_json::json!({ "sidebar_width": saved_w })),
                        Message::PreferencesSaved,
                    )
                }
                _ => Task::none(),
            },
            Message::SwitchSection(sec) => {
                self.model_menu_open = false;
                self.thinking_submenu_open = false;
                self.tools_menu_open = false;
                self.more_menu_open = false;
                self.filter_menu_open = false;
                self.settings_menu_open = false;
                self.settings_theme_sub = false;
                self.settings_lang_sub = false;
                self.header_conv_menu_open = false;
                self.conv_menu_target = None;
                self.image_aspect_open = false;
                self.image_style_open = false;
                if sec == ActiveSection::Notebooks {
                    self.notebook_editor_open = false;
                }
                self.clear_selections();
                self.active_section = sec.clone();
                match sec {
                    ActiveSection::Library | ActiveSection::Images => {
                        self.library_loading = true;
                        Task::batch([
                            Task::perform(ipc::list_library(), Message::LibraryLoaded),
                            self.preload_library_images(),
                        ])
                    }
                    ActiveSection::Schedules => {
                        self.schedules_loading = true;
                        Task::perform(ipc::list_schedules(), Message::SchedulesLoaded)
                    }
                    ActiveSection::Notebooks => {
                        self.notebooks_loading = true;
                        Task::perform(ipc::list_notebooks(), Message::NotebooksLoaded)
                    }
                    ActiveSection::GemsHub => {
                        self.bots_loading = true;
                        Task::perform(ipc::list_bots(), Message::BotsLoaded)
                    }
                    ActiveSection::UsageLimits => {
                        self.usage_loading = true;
                        Task::batch([
                            Task::perform(ipc::get_usage(), Message::UsageLoaded),
                            Task::perform(ipc::get_quota(), Message::QuotaLoaded),
                        ])
                    }
                    ActiveSection::Personalize => {
                        if !self.skills_loaded && !self.skills_loading {
                            self.skills_loading = true;
                            Task::perform(ipc::list_skills(false), Message::SkillsLoaded)
                        } else {
                            Task::none()
                        }
                    }
                    _ => Task::none(),
                }
            }
            Message::ToggleMoreMenu => {
                self.more_menu_open = !self.more_menu_open;
                if self.more_menu_open {
                    self.filter_menu_open = false;
                    self.conv_menu_target = None;
                }
                Task::none()
            }
            Message::CloseMoreMenu => {
                self.more_menu_open = false;
                Task::none()
            }
            Message::ToggleFilterMenu => {
                self.filter_menu_open = !self.filter_menu_open;
                if self.filter_menu_open {
                    self.more_menu_open = false;
                    self.conv_menu_target = None;
                }
                Task::none()
            }
            Message::CloseFilterMenu => {
                self.filter_menu_open = false;
                Task::none()
            }
            Message::SetConvFilter(f) => {
                self.conv_filter = f;
                self.filter_menu_open = false;
                Task::none()
            }
            Message::OpenConvMenu(conv_id) => {
                let same = self.conv_menu_target.as_deref() == Some(conv_id.as_str());
                self.conv_menu_target = if same { None } else { Some(conv_id) };
                self.conv_menu_notebook_sub = false;
                self.more_menu_open = false;
                self.filter_menu_open = false;
                Task::none()
            }
            Message::CloseConvMenu => {
                self.conv_menu_target = None;
                self.conv_menu_notebook_sub = false;
                Task::none()
            }
            Message::ToggleConvMenuNotebookSub => {
                self.conv_menu_notebook_sub = !self.conv_menu_notebook_sub;
                Task::none()
            }
            Message::HoverConv(conv_id) => {
                self.hovered_conv_id = Some(conv_id);
                Task::none()
            }
            Message::LeaveConv(conv_id) => {
                if self.hovered_conv_id.as_deref() == Some(conv_id.as_str()) {
                    self.hovered_conv_id = None;
                }
                Task::none()
            }
            Message::SidebarScrolled(y) => {
                self.sidebar_scroll_y = y;
                Task::none()
            }
            Message::ChatScrolled(viewport) => {
                let next = self.chat_scrolled_up_after(viewport);
                if self.chat_scrolled_up != next {
                    self.chat_scrolled_up = next;
                }
                Task::none()
            }
            Message::ScrollChatToBottom => {
                self.chat_scrolled_up = false;
                Self::scroll_to_bottom()
            }
            Message::OpenSearchModal => {
                self.search_modal_open = true;
                self.canvas_selection.clear();
                self.canvas_preview = None;
                self.model_menu_open = false;
                self.thinking_submenu_open = false;
                self.tools_menu_open = false;
                self.device_menu_open = false;
                self.more_menu_open = false;
                self.filter_menu_open = false;
                self.conv_menu_target = None;
                self.conv_menu_notebook_sub = false;
                self.settings_modal_open = false;
                operation::focus(SEARCH_INPUT_ID)
            }
            Message::CloseSearchModal => {
                self.search_modal_open = false;
                Task::none()
            }
            Message::SearchQueryChanged(q) => {
                self.search_query = q;
                self.search_seq = self.search_seq.wrapping_add(1);
                self.search_loading = false;
                if self.search_query.trim().is_empty() {
                    self.search_hits.clear();
                }
                Task::none()
            }
            Message::SubmitServerSearch => {
                let q = self.search_query.trim().to_string();
                self.search_seq = self.search_seq.wrapping_add(1);
                if q.is_empty() {
                    self.search_hits.clear();
                    self.search_loading = false;
                    return Task::none();
                }
                let seq = self.search_seq;
                self.search_loading = true;
                Task::perform(ipc::search_conversations(q), move |res| {
                    Message::ServerSearchLoaded(seq, res)
                })
            }
            Message::ServerSearchLoaded(seq, Ok(res)) => {
                if seq != self.search_seq {
                    return Task::none();
                }
                self.search_loading = false;
                self.search_hits = res.hits;
                Task::none()
            }
            Message::ServerSearchLoaded(seq, Err(e)) => {
                if seq != self.search_seq {
                    return Task::none();
                }
                self.search_loading = false;
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "대화 검색 실패",
                        "Conversation search failed",
                        "会話の検索に失敗",
                        "对话搜索失败",
                    )
                ));
                Task::none()
            }
            Message::OpenSettingsModal => {
                self.settings_modal_open = true;
                self.settings_menu_open = false;
                self.settings_theme_sub = false;
                self.settings_lang_sub = false;
                self.header_conv_menu_open = false;
                self.search_modal_open = false;
                self.canvas_selection.clear();
                self.canvas_preview = None;
                self.model_menu_open = false;
                self.thinking_submenu_open = false;
                self.tools_menu_open = false;
                self.device_menu_open = false;
                self.more_menu_open = false;
                self.filter_menu_open = false;
                self.conv_menu_target = None;
                self.conv_menu_notebook_sub = false;
                self.usage_loading = true;
                let mut tasks = vec![
                    Task::perform(ipc::list_devices(), Message::DevicesLoaded),
                    Task::perform(ipc::get_remote_status(), Message::RemoteStatusLoaded),
                    Task::perform(ipc::get_usage(), Message::UsageLoaded),
                    Task::perform(ipc::get_quota(), Message::QuotaLoaded),
                ];
                if !self.skills_loaded && !self.skills_loading {
                    self.skills_loading = true;
                    tasks.push(Task::perform(ipc::list_skills(false), Message::SkillsLoaded));
                }
                if !self.imports_loaded && !self.imports_loading {
                    self.imports_loading = true;
                    tasks.push(Task::perform(ipc::list_imports(false), Message::ImportsLoaded));
                }
                Task::batch(tasks)
            }
            Message::CloseSettingsModal => {
                self.settings_modal_open = false;
                Task::none()
            }
            Message::ToggleSettingsMenu => {
                self.settings_menu_open = !self.settings_menu_open;
                self.settings_theme_sub = false;
                self.settings_lang_sub = false;
                if self.settings_menu_open {
                    self.more_menu_open = false;
                    self.filter_menu_open = false;
                    self.conv_menu_target = None;
                    self.header_conv_menu_open = false;
                    self.model_menu_open = false;
                    self.tools_menu_open = false;
                    self.device_menu_open = false;
                }
                Task::none()
            }
            Message::CloseSettingsMenu => {
                self.settings_menu_open = false;
                self.settings_theme_sub = false;
                self.settings_lang_sub = false;
                Task::none()
            }
            Message::ToggleSettingsThemeSub => {
                self.settings_theme_sub = !self.settings_theme_sub;
                if self.settings_theme_sub {
                    self.settings_lang_sub = false;
                }
                Task::none()
            }
            Message::ToggleSettingsLangSub => {
                self.settings_lang_sub = !self.settings_lang_sub;
                if self.settings_lang_sub {
                    self.settings_theme_sub = false;
                }
                Task::none()
            }
            Message::ToggleHeaderConvMenu => {
                self.header_conv_menu_open = !self.header_conv_menu_open;
                if self.header_conv_menu_open {
                    self.settings_menu_open = false;
                    self.more_menu_open = false;
                    self.filter_menu_open = false;
                    self.conv_menu_target = None;
                    self.model_menu_open = false;
                    self.tools_menu_open = false;
                    self.device_menu_open = false;
                }
                Task::none()
            }
            Message::CloseHeaderConvMenu => {
                self.header_conv_menu_open = false;
                Task::none()
            }
            Message::OpenGemsFromSettings => {
                self.settings_modal_open = false;
                self.settings_menu_open = false;
                self.update_inner(Message::SwitchSection(ActiveSection::GemsHub))
            }
            Message::SetPersonalizeTab(tab) => {
                self.personalize_tab = tab;
                if self.personalize_tab == "skills" && !self.skills_loaded && !self.skills_loading {
                    self.skills_loading = true;
                    Task::perform(ipc::list_skills(false), Message::SkillsLoaded)
                } else {
                    Task::none()
                }
            }
            Message::PersonalizeSearchChanged(q) => {
                self.personalize_search = q;
                Task::none()
            }
            Message::SetThemeMode(mode) => {
                self.theme_mode = mode;
                let next = AppTheme::load_with_mode(mode, self.system_dark_fallback);
                self.set_palette(next);
                let lbl = mode.label_for(self.locale);
                self.show_toast(format!("{}: {lbl}", t(self.locale, "테마")));
                Task::perform(
                    ipc::save_preferences(serde_json::json!({ "theme_mode": mode.as_str() })),
                    Message::PreferencesSaved,
                )
            }
            Message::SetLanguagePref(pref) => {
                self.language_pref = pref;
                self.locale = pref.resolve();
                let lbl = pref.label(self.locale);
                self.show_toast(format!("{}: {lbl}", t(self.locale, "언어")));
                Task::perform(
                    ipc::save_preferences(serde_json::json!({ "language": pref.as_str() })),
                    Message::PreferencesSaved,
                )
            }
            Message::TogglePersonalIntelligence => {
                self.personal_intelligence = !self.personal_intelligence;
                let enabled = self.personal_intelligence;
                self.show_toast(t(
                    self.locale,
                    if enabled {
                        "개인 인텔리전스를 켰습니다"
                    } else {
                        "개인 인텔리전스를 껐습니다"
                    },
                ));
                Task::perform(
                    ipc::save_preferences(serde_json::json!({ "personal_intelligence": enabled })),
                    Message::PreferencesSaved,
                )
            }
            Message::CustomInstructionsChanged(val) => {
                self.custom_instructions_draft = val;
                Task::none()
            }
            Message::SaveCustomInstructions => {
                let text = self.custom_instructions_draft.trim().to_string();
                self.show_toast(t(self.locale, "맞춤 지침을 저장했습니다"));
                Task::perform(
                    ipc::save_preferences(serde_json::json!({ "custom_instructions": text })),
                    Message::PreferencesSaved,
                )
            }
            Message::ToggleModelMenu => {
                self.model_menu_open = !self.model_menu_open;
                self.thinking_submenu_open = false;
                if self.model_menu_open {
                    self.device_menu_open = false;
                    self.tools_menu_open = false;
                }
                Task::none()
            }
            Message::CloseModelMenu => {
                self.model_menu_open = false;
                self.thinking_submenu_open = false;
                Task::none()
            }
            Message::SelectModel(id) => {
                self.selected_model_id = Some(id.clone());
                self.model_menu_open = false;
                self.thinking_submenu_open = false;
                Task::perform(
                    ipc::save_preferences(serde_json::json!({ "selected_model_id": id })),
                    Message::PreferencesSaved,
                )
            }
            Message::ToggleThinkingSubmenu => {
                self.thinking_submenu_open = !self.thinking_submenu_open;
                Task::none()
            }
            Message::SelectThinkingLevel(lv) => {
                self.thinking_level = lv;
                self.thinking_submenu_open = false;
                self.model_menu_open = false;
                let label = t(
                    self.locale,
                    match lv {
                        THINKING_LOW => "낮음",
                        THINKING_HIGH => "높음",
                        _ => "보통",
                    },
                );
                self.show_toast(format!("{}: {label}", t(self.locale, "사고 수준")));
                Task::perform(
                    ipc::save_preferences(serde_json::json!({ "thinking_level": lv })),
                    Message::PreferencesSaved,
                )
            }
            Message::ToggleToolsMenu => {
                self.tools_menu_open = !self.tools_menu_open;
                if self.tools_menu_open {
                    self.model_menu_open = false;
                    self.thinking_submenu_open = false;
                    self.device_menu_open = false;
                }
                Task::none()
            }
            Message::CloseToolsMenu => {
                self.tools_menu_open = false;
                Task::none()
            }
            Message::SelectFeatureMode(mode) => {
                self.selected_feature_mode = if self.selected_feature_mode == mode {
                    0
                } else {
                    mode
                };
                self.tools_menu_open = false;
                if let Some(lbl) = feature_mode_label(self.selected_feature_mode) {
                    let loc_lbl = t(self.locale, lbl);
                    self.show_toast(format!(
                        "{}: {loc_lbl}",
                        pick(
                            self.locale,
                            "도구 활성화",
                            "Tool enabled",
                            "ツールを有効化",
                            "已启用工具",
                        )
                    ));
                }
                Task::none()
            }
            Message::ClearFeatureMode => {
                self.selected_feature_mode = 0;
                Task::none()
            }
            Message::InsertMention(name) => {
                let current = self.composer.text();
                let replaced =
                    replace_mention_token(&current, &name, self.mention_query.as_deref());
                self.composer = text_editor::Content::with_text(&replaced);
                // 새로 만든 글은 커서가 맨 앞이라, 이어 쓴 말이 멘션 앞에 붙는다.
                self.composer.perform(text_editor::Action::Move(text_editor::Motion::DocumentEnd));
                self.composer_has_text = !replaced.trim().is_empty();
                self.mention_query = None;
                if name == computer_use::MENTION && !self.remote_status.computer_use.enabled {
                    return self.update_computer_use(computer_use::Msg::Pick);
                }
                Task::none()
            }
            Message::MoveMention(step) => self.move_mention(step),
            Message::HoverMention(idx) => {
                self.hover_mention(idx);
                Task::none()
            }
            Message::PickMention => self.pick_mention(),
            Message::CloseMentionMenu => {
                self.mention_query = None;
                Task::none()
            }
            Message::ConversationsLoaded(Ok(res)) => {
                self.conv_list_seq = self.conv_list_seq.wrapping_add(1);
                self.conversations = res.conversations;
                self.conversations_loading = false;
                self.conversations_next_page_token =
                    (!res.next_page_token.is_empty()).then_some(res.next_page_token);
                self.loading_more_conversations = false;
                if let Some(banner) = &self.error_banner {
                    let conv_prefix = pick(
                        self.locale,
                        "대화 목록 조회 실패:",
                        "Failed to load conversations:",
                        "会話一覧の取得に失敗:",
                        "加载对话列表失败:",
                    );
                    if banner.starts_with(conv_prefix) {
                        self.error_banner = None;
                    }
                }
                Task::none()
            }
            Message::ConversationsLoaded(Err(e)) => {
                self.conversations_loading = false;
                self.loading_more_conversations = false;
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "대화 목록 조회 실패",
                        "Failed to load conversations",
                        "会話一覧の取得に失敗",
                        "加载对话列表失败",
                    )
                ));
                Task::none()
            }
            Message::LoadMoreConversations => {
                if self.loading_more_conversations {
                    return Task::none();
                }
                let Some(token) = self.conversations_next_page_token.clone() else {
                    return Task::none();
                };
                let seq = self.conv_list_seq;
                self.loading_more_conversations = true;
                Task::perform(ipc::list_conversations_page(60, token), move |res| {
                    Message::MoreConversationsLoaded(seq, res)
                })
            }
            Message::MoreConversationsLoaded(seq, Ok(res)) => {
                if seq != self.conv_list_seq {
                    return Task::none();
                }
                self.loading_more_conversations = false;
                let existing: HashSet<String> = self
                    .conversations
                    .iter()
                    .map(|c| c.conversation_id.clone())
                    .collect();
                for c in res.conversations {
                    if !existing.contains(&c.conversation_id) {
                        self.conversations.push(c);
                    }
                }
                self.conversations_next_page_token =
                    (!res.next_page_token.is_empty()).then_some(res.next_page_token);
                Task::none()
            }
            Message::MoreConversationsLoaded(seq, Err(e)) => {
                if seq != self.conv_list_seq {
                    return Task::none();
                }
                self.loading_more_conversations = false;
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "이전 대화 추가 조회 실패",
                        "Failed to load older chats",
                        "以前の会話の読み込みに失敗",
                        "加载更多历史对话失败",
                    )
                ));
                Task::none()
            }
            Message::OpenAgentMonothread => {
                self.model_menu_open = false;
                self.search_modal_open = false;
                self.temporary_chat = false;
                let existing_id = self.monothread_conv_id.clone().unwrap_or_default();
                self.reset_chat_state(true);
                self.active_conv_is_monothread = true;
                self.active_conv_is_agent = true;
                self.active_title = t(self.locale, "에이전트").to_string();
                self.composer_mode = ComposerMode::Chat;
                self.loading_history = true;
                if !existing_id.is_empty() {
                    self.active_conv_id = Some(existing_id.clone());
                }
                let seq = self.conv_load_seq;
                Task::batch([
                    Task::perform(
                        ipc::get_agent_monothread(existing_id, 30, String::new()),
                        move |res| Message::AgentMonothreadLoaded(seq, res.map(Box::new)),
                    ),
                    Task::perform(ipc::list_agent_runs(false), Message::AgentRunsLoaded),
                ])
            }
            Message::AgentMonothreadLoaded(seq, Ok(mono)) => {
                let mono = *mono;
                if seq != self.conv_load_seq || !self.active_conv_is_monothread {
                    if seq == self.conv_load_seq {
                        self.refreshing_conversation = false;
                        self.preserve_scroll_on_turns_load = false;
                    }
                    return Task::none();
                }
                let conv_id = mono.conversation_id.clone();
                if !conv_id.is_empty() {
                    self.active_conv_id = Some(conv_id.clone());
                    self.monothread_conv_id = Some(conv_id.clone());
                }
                self.monothread_topic_clusters = mono.topic_clusters;
                self.update_inner(Message::TurnsLoaded(
                    seq,
                    conv_id,
                    Ok(ListTurnsResponse { turns: mono.turns }),
                ))
            }
            Message::AgentMonothreadLoaded(seq, Err(e)) => {
                if seq == self.conv_load_seq && self.active_conv_is_monothread {
                    self.loading_history = false;
                    self.refreshing_conversation = false;
                    self.preserve_scroll_on_turns_load = false;
                    self.error_banner = Some(format!(
                        "{}: {e}",
                        t(self.locale, "에이전트 대화 불러오기 실패")
                    ));
                    return self.flush_pending_auto_refresh();
                }
                Task::none()
            }
            Message::AgentRunsLoaded(Ok(runs)) => {
                self.agent_runs = runs;
                Task::none()
            }
            Message::AgentRunsLoaded(Err(_)) => {
                // Vega facade 미활성 계정은 조용히 무시하고 Monothread 에이전트 대화를 그대로 사용한다.
                self.agent_runs.clear();
                Task::none()
            }
            Message::ToggleAgentRunsPanel => {
                self.agent_runs_open = !self.agent_runs_open;
                Task::none()
            }
            Message::ApplyAgentTaskAction {
                task_id,
                run_id,
                revision,
                action,
            } => Task::perform(
                ipc::apply_agent_task_action(VegaTaskActionRequest {
                    task_id,
                    run_id,
                    expected_revision: revision,
                    action,
                    ..Default::default()
                }),
                |res| Message::AgentTaskActionApplied(res.map(Box::new)),
            ),
            Message::AgentTaskActionApplied(Ok(_)) => {
                Task::perform(ipc::list_agent_runs(true), Message::AgentRunsLoaded)
            }
            Message::AgentTaskActionApplied(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    t(self.locale, "에이전트 작업 제어 실패")
                ));
                Task::none()
            }
            Message::NewChat => {
                self.model_menu_open = false;
                self.reset_chat_state(true);
                self.apply_start_mode();
                Task::none()
            }
            Message::SelectSearchHit(conv_id, title, request_id) => {
                let task = self.update(Message::SelectConversation(conv_id, title));
                self.pending_scroll_request_id = (!request_id.is_empty()).then_some(request_id);
                task
            }
            Message::SelectConversation(conv_id, title) => {
                self.model_menu_open = false;
                self.search_modal_open = false;
                self.temporary_chat = false;
                self.reset_chat_state(true);
                self.active_conv_id = Some(conv_id.clone());
                self.active_title = title;
                self.loading_history = true;

                let mut is_agent = false;
                let mut was_unread = false;
                for c in &mut self.conversations {
                    if c.conversation_id == conv_id {
                        if c.has_unread {
                            was_unread = true;
                        }
                        c.has_unread = false;
                        is_agent = c.is_agent_chat;
                    }
                }
                // 원앱과 동일하게 기존 대화를 열 때 입력창에 강제 Task 칩을 띄우지 않고,
                // 에이전트 스레드 여부만 내부 플래그로 유지한다.
                self.active_conv_is_agent = is_agent;
                self.composer_mode = ComposerMode::Chat;

                let seq = self.conv_load_seq;
                let id_for_cb = conv_id.clone();
                let load_task = Task::perform(ipc::list_turns(conv_id.clone(), 50), move |res| {
                    Message::TurnsLoaded(seq, id_for_cb, res)
                });
                if was_unread {
                    let sync_cid = conv_id.clone();
                    Task::batch([
                        load_task,
                        Task::perform(
                            ipc::mark_conversation_unread(conv_id, false),
                            move |res| Message::ConversationUnreadSynced(sync_cid, res),
                        ),
                    ])
                } else {
                    load_task
                }
            }
            Message::RefreshActiveConversation => self.refresh_active_conversation(true),
            Message::DeferredConversationRefreshDue(timer_seq, conv_id) => {
                if self.pending_conv_refresh_timer_seq != Some(timer_seq) {
                    return Task::none();
                }
                self.pending_conv_refresh_timer_seq = None;
                if !self.pending_conv_refresh {
                    return Task::none();
                }
                if self.active_conv_id.as_deref() != Some(conv_id.as_str()) {
                    self.pending_conv_refresh = false;
                    return Task::none();
                }
                self.handle_auto_refresh_hint(&conv_id)
            }
            Message::PulseTick => {
                self.in_progress_pulse_phase = (self.in_progress_pulse_phase + 1) % 4;
                Task::none()
            }
            Message::LoadingFrame(now) => {
                if self.loading_last_frame.is_none_or(|prev| {
                    now.saturating_duration_since(prev) > Duration::from_millis(500)
                }) {
                    self.loading_origin = Some(now);
                }
                self.loading_last_frame = Some(now);
                let origin = *self.loading_origin.get_or_insert(now);
                self.loading_phase =
                    (now.saturating_duration_since(origin).as_secs_f32() / loading::CYCLE_SECS)
                        .fract();
                Task::none()
            }
            Message::TurnsLoaded(seq, conv_id, Ok(res)) => {
                if seq != self.conv_load_seq
                    || self.is_streaming
                    || self.active_conv_id.as_deref() != Some(conv_id.as_str())
                {
                    if seq == self.conv_load_seq {
                        self.refreshing_conversation = false;
                        self.preserve_scroll_on_turns_load = false;
                    }
                    return Task::none();
                }
                self.loading_history = false;
                self.refreshing_conversation = false;
                let preserve_scroll = std::mem::take(&mut self.preserve_scroll_on_turns_load);
                let mut turns: Vec<ConversationTurn> = res.turns;
                if turns.len() > 1
                    && turns[0].timestamp_unix > turns[turns.len() - 1].timestamp_unix
                {
                    turns.reverse();
                }
                let prev_expand_states = ExpandedStateSnapshot::capture(&self.messages);
                let ask_draft = self.messages.last_mut().and_then(|m| m.ask.take());
                self.messages.clear();
                self.message_feedback.clear();
                self.text_selection.clear();
                let mut scroll_task = if preserve_scroll && self.chat_scrolled_up {
                    Task::none()
                } else {
                    Self::scroll_to_bottom()
                };

                let mut model_ordinal = 0usize;
                let mut subagents_to_prune: Vec<SubagentActivity> = Vec::new();
                for t in &turns {
                    if !t.user_text.is_empty() || !t.user_attachments.is_empty() {
                        let names: Vec<String> = t
                            .user_attachments
                            .iter()
                            .filter(|a| !a.name.is_empty())
                            .map(|a| a.name.clone())
                            .collect();
                        let mut um = ChatMessage::user(t.user_text.clone(), names);
                        um.timestamp_unix = t.timestamp_unix;
                        um.attachment_items = t.user_attachments.clone();
                        self.messages.push(um);
                    }
                    if !t.model_text.is_empty()
                        || !t.thoughts.is_empty()
                        || !t.tool_activities.is_empty()
                        || !t.subagents.is_empty()
                        || !t.generated_images.is_empty()
                        || !t.artifacts.is_empty()
                        || t.follow_up.is_some()
                        || t.elicitations.is_some()
                        || !t.action_cards.is_empty()
                        || t.awaiting_input
                        || t.aborted
                    {
                        let mut m = ChatMessage::model(
                            t.model_text.clone(),
                            t.thoughts.clone(),
                            t.model_attribution.clone(),
                        );
                        m.model_display_name = t.model_display_name.clone();
                        m.memory_saved = t.memory_saved;
                        m.segment_breaks = t.segment_breaks.clone();
                        m.collapsed_browsers = t.collapsed_browsers.clone();
                        m.request_id = t.request_id.clone();
                        m.response_id = t.response_id.clone();
                        m.status_text = t.status_text.clone();
                        m.tool_activities = t.tool_activities.clone();
                        m.subagents = t.subagents.clone();
                        if !t.subagents.is_empty() {
                            subagents_to_prune.extend(t.subagents.iter().cloned());
                        }
                        m.generated_images = t.generated_images.clone();
                        m.set_artifacts(t.artifacts.clone());
                        m.follow_up = t.follow_up.clone();
                        m.elicitations = t.elicitations.clone();
                        m.action_cards = t.action_cards.clone();
                        m.awaiting_input = t.awaiting_input;
                        m.is_scheduled_run = t.is_scheduled_run;
                        m.scheduled_title = t.scheduled_title.clone();
                        m.aborted = t.aborted;
                        if let Some(question) = &t.ask_question {
                            m.set_ask_question(question);
                        }
                        m.timestamp_unix = t.timestamp_unix;
                        if let Some(prev) = prev_expand_states.restore(
                            &m.response_id,
                            &m.request_id,
                            model_ordinal,
                        ) {
                            prev.apply_to(&mut m);
                        }
                        model_ordinal += 1;
                        self.messages.push(m);
                    }
                }
                ask_question::fill_answers(&mut self.messages);
                ask_question::restore_draft(&mut self.messages, ask_draft);
                if !subagents_to_prune.is_empty() {
                    self.prune_subagent_conversations(&subagents_to_prune);
                }
                if let Some(last) = turns.last() {
                    self.parent_request_id = last.request_id.clone();
                    self.parent_response_id = last.response_id.clone();
                }
                if let Some(target_req) = self.pending_scroll_request_id.take()
                    && let Some(pos) = self
                        .messages
                        .iter()
                        .position(|m| m.request_id == target_req)
                    && !self.messages.is_empty()
                {
                    let denom = self.messages.len().saturating_sub(1).max(1) as f32;
                    let ratio = (pos as f32 / denom).clamp(0.0, 1.0);
                    scroll_task = operation::snap_to(
                        CHAT_SCROLL_ID,
                        operation::RelativeOffset { x: 0.0, y: ratio },
                    );
                }
                let deferred_refresh = self.flush_pending_auto_refresh();
                Task::batch([scroll_task, self.preload_active_chat_images(), deferred_refresh])
            }
            Message::TurnsLoaded(seq, conv_id, Err(e)) => {
                if seq == self.conv_load_seq
                    && self.active_conv_id.as_deref() == Some(conv_id.as_str())
                {
                    self.loading_history = false;
                    self.refreshing_conversation = false;
                    self.preserve_scroll_on_turns_load = false;
                    self.error_banner = Some(format!(
                        "{}: {e}",
                        pick(
                            self.locale,
                            "대화 이력 조회 실패",
                            "Failed to load conversation history",
                            "会話履歴の取得に失敗",
                            "加载对话历史失败",
                        )
                    ));
                    return self.flush_pending_auto_refresh();
                }
                Task::none()
            }
            Message::StartRename(conv_id, current_title) => {
                self.conv_menu_target = None;
                self.conv_menu_notebook_sub = false;
                self.header_conv_menu_open = false;
                self.renaming_conv_id = Some(conv_id);
                self.rename_draft = current_title;
                Task::none()
            }
            Message::RenameDraftChanged(val) => {
                self.rename_draft = val;
                Task::none()
            }
            Message::CancelRename => {
                self.renaming_conv_id = None;
                self.rename_draft.clear();
                Task::none()
            }
            Message::SubmitRename => {
                let Some(conv_id) = self.renaming_conv_id.take() else {
                    return Task::none();
                };
                let title = self.rename_draft.trim().to_string();
                self.rename_draft.clear();
                if title.is_empty() {
                    return Task::none();
                }
                Task::perform(
                    ipc::rename_conversation(conv_id, title),
                    Message::ConversationRenamed,
                )
            }
            Message::ConversationRenamed(Ok((conv_id, new_title))) => {
                for c in &mut self.conversations {
                    if c.conversation_id == conv_id {
                        c.title = new_title.clone();
                    }
                }
                if self.active_conv_id.as_deref() == Some(conv_id.as_str()) {
                    self.active_title = new_title;
                }
                self.show_toast(t(self.locale, "대화 제목이 변경되었습니다"));
                Task::none()
            }
            Message::ConversationRenamed(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "제목 변경 실패",
                        "Failed to rename chat",
                        "タイトルの変更に失敗",
                        "重命名对话失败",
                    )
                ));
                Task::none()
            }
            Message::TogglePinConversation(conv_id, next_pinned) => {
                self.conv_menu_target = None;
                self.header_conv_menu_open = false;
                Task::perform(
                    ipc::pin_conversation(conv_id, next_pinned),
                    Message::ConversationPinned,
                )
            }
            Message::ConversationPinned(Ok((conv_id, pinned))) => {
                for c in &mut self.conversations {
                    if c.conversation_id == conv_id {
                        c.pinned = pinned;
                    }
                }
                self.conversations.sort_by(|a, b| {
                    b.pinned
                        .cmp(&a.pinned)
                        .then_with(|| b.timestamp_unix.cmp(&a.timestamp_unix))
                });
                self.show_toast(t(
                    self.locale,
                    if pinned {
                        "대화를 상단에 고정했습니다"
                    } else {
                        "대화 고정을 해제했습니다"
                    },
                ));
                Task::none()
            }
            Message::ConversationPinned(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "고정 상태 변경 실패",
                        "Failed to update pin status",
                        "固定状態の変更に失敗",
                        "更新置顶状态失败",
                    )
                ));
                Task::none()
            }
            Message::ToggleUnreadConversation(conv_id, unread) => {
                self.conv_menu_target = None;
                self.header_conv_menu_open = false;
                Task::perform(
                    ipc::mark_conversation_unread(conv_id, unread),
                    Message::ConversationUnreadUpdated,
                )
            }
            Message::ConversationUnreadUpdated(Ok((conv_id, unread))) => {
                for c in &mut self.conversations {
                    if c.conversation_id == conv_id {
                        c.has_unread = unread;
                    }
                }
                self.show_toast(t(
                    self.locale,
                    if unread {
                        "읽지 않음으로 표시했습니다"
                    } else {
                        "읽음으로 표시했습니다"
                    },
                ));
                Task::none()
            }
            Message::ConversationUnreadUpdated(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "읽음 상태 변경 실패",
                        "Failed to update read status",
                        "既読状態の変更に失敗",
                        "更新已读状态失败",
                    )
                ));
                Task::none()
            }
            Message::ConversationUnreadSynced(cid, res) => {
                match res {
                    Ok((updated_id, unread)) => {
                        if let Some(c) = self
                            .conversations
                            .iter_mut()
                            .find(|c| c.conversation_id == updated_id)
                        {
                            c.has_unread = unread;
                        }
                    }
                    Err(_) => {
                        if let Some(c) = self
                            .conversations
                            .iter_mut()
                            .find(|c| c.conversation_id == cid)
                        {
                            c.has_unread = true;
                        }
                    }
                }
                Task::none()
            }
            Message::ShareConversation(conv_id, title) => {
                self.conv_menu_target = None;
                self.header_conv_menu_open = false;
                Task::perform(
                    ipc::share_conversation(conv_id, title),
                    Message::ConversationShared,
                )
            }
            Message::ConversationShared(Ok(res)) => {
                let url = res.url;
                self.show_toast(format!(
                    "{}: {url}",
                    pick(
                        self.locale,
                        "공유 링크 복사됨",
                        "Share link copied",
                        "共有リンクをコピーしました",
                        "已复制分享链接",
                    )
                ));
                clipboard::write(url)
            }
            Message::ConversationShared(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "대화 공유 실패",
                        "Failed to share chat",
                        "チャットの共有に失敗",
                        "分享对话失败",
                    )
                ));
                Task::none()
            }
            Message::BranchConversation(idx) => {
                if self.branching_msg_idx.is_some() || self.is_streaming {
                    return Task::none();
                }
                let Some(conv_id) = self.active_conv_id.clone() else {
                    return Task::none();
                };
                let (req_id, resp_id) = self
                    .messages
                    .get(idx)
                    .map(|m| (m.request_id.clone(), m.response_id.clone()))
                    .unwrap_or_default();
                self.branching_msg_idx = Some(idx);
                Task::perform(
                    ipc::branch_conversation(conv_id, req_id, resp_id),
                    Message::ConversationBranched,
                )
            }
            Message::ConversationBranched(Ok(conv)) => {
                self.branching_msg_idx = None;
                if conv.conversation_id.is_empty() {
                    return Task::none();
                }
                let conv_id = conv.conversation_id.clone();
                let title = if conv.title.is_empty() {
                    t(self.locale, "새 채팅").to_string()
                } else {
                    conv.title.clone()
                };
                self.conversations
                    .retain(|c| c.conversation_id != conv_id);
                self.conversations.insert(0, conv);
                self.show_toast(t(self.locale, "새 채팅으로 분기했습니다"));
                self.update_inner(Message::SelectConversation(conv_id, title))
            }
            Message::ConversationBranched(Err(e)) => {
                self.branching_msg_idx = None;
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "새 채팅 분기 실패",
                        "Failed to branch chat",
                        "新しいチャットへの分岐に失敗",
                        "创建对话分支失败",
                    )
                ));
                Task::none()
            }
            Message::AddConvToNotebook(conv_id, nb_id) => {
                self.conv_menu_target = None;
                self.conv_menu_notebook_sub = false;
                Task::perform(
                    ipc::add_conversation_to_notebook(nb_id, conv_id),
                    Message::ConvAddedToNotebook,
                )
            }
            Message::ConvAddedToNotebook(Ok(())) => {
                self.show_toast(t(self.locale, "대화를 노트북에 추가했습니다"));
                Task::perform(ipc::list_notebooks(), Message::NotebooksLoaded)
            }
            Message::ConvAddedToNotebook(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "노트북 추가 실패",
                        "Failed to add to notebook",
                        "ノートブックへの追加に失敗",
                        "添加到笔记本失败",
                    )
                ));
                Task::none()
            }
            Message::DeleteConversation(conv_id) => {
                self.conv_menu_target = None;
                self.header_conv_menu_open = false;
                Task::perform(
                    ipc::delete_conversation(conv_id),
                    Message::ConversationDeleted,
                )
            }
            Message::ConversationDeleted(Ok(deleted_id)) => {
                self.conversations
                    .retain(|c| c.conversation_id != deleted_id);
                let task = if self.active_conv_id.as_deref() == Some(deleted_id.as_str()) {
                    self.update_inner(Message::NewChat)
                } else {
                    Task::none()
                };
                self.show_toast(t(self.locale, "대화가 삭제되었습니다"));
                task
            }
            Message::ConversationDeleted(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "대화 삭제 실패",
                        "Failed to delete chat",
                        "チャットの削除に失敗",
                        "删除对话失败",
                    )
                ));
                Task::none()
            }
            Message::SendFeedback(idx, positive) => {
                let seq = self.conv_load_seq;
                let prev = self.message_feedback.insert(idx, positive);
                let conv_id = self.active_conv_id.clone().unwrap_or_default();
                let (req_id, resp_id) = self
                    .messages
                    .get(idx)
                    .map(|m| (m.request_id.clone(), m.response_id.clone()))
                    .unwrap_or_default();
                self.show_toast(t(
                    self.locale,
                    if positive {
                        "좋은 응답으로 피드백을 보냈습니다"
                    } else {
                        "개선 필요 피드백을 보냈습니다"
                    },
                ));
                Task::perform(
                    ipc::send_feedback(conv_id, req_id, resp_id, positive),
                    move |res| Message::FeedbackSent(seq, idx, prev, res),
                )
            }
            Message::FeedbackSent(_, _, _, Ok(())) => Task::none(),
            Message::FeedbackSent(seq, idx, prev, Err(e)) => {
                if seq != self.conv_load_seq {
                    return Task::none();
                }
                match prev {
                    Some(v) => {
                        self.message_feedback.insert(idx, v);
                    }
                    None => {
                        self.message_feedback.remove(&idx);
                    }
                }
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "피드백 전송 실패",
                        "Failed to send feedback",
                        "フィードバックの送信に失敗",
                        "发送反馈失败",
                    )
                ));
                Task::none()
            }

            // --- 노트북 ---
            Message::NewNotebook => {
                self.active_section = ActiveSection::Notebooks;
                self.notebook_editor_open = true;
                self.editing_notebook = Notebook {
                    title: t(self.locale, "새 노트북").into(),
                    ..Notebook::default()
                };
                self.notebook_notes_editor = text_editor::Content::new();
                Task::none()
            }
            Message::OpenNotebook(id) => {
                self.active_section = ActiveSection::Notebooks;
                self.notebook_editor_open = true;
                if let Some(nb) = self.notebooks.iter().find(|n| n.id == id).cloned() {
                    self.notebook_notes_editor = text_editor::Content::with_text(&nb.notes);
                    self.editing_notebook = nb;
                }
                Task::none()
            }
            Message::CloseNotebookEditor => {
                self.notebook_editor_open = false;
                Task::none()
            }
            Message::NotebookTitleChanged(v) => {
                self.editing_notebook.title = v;
                Task::none()
            }
            Message::NotebookEmojiChanged(v) => {
                self.editing_notebook.emoji = v;
                Task::none()
            }
            Message::NotebookDescChanged(v) => {
                self.editing_notebook.description = v;
                Task::none()
            }
            Message::NotebookNotesAction(action) => {
                self.notebook_notes_editor.perform(action);
                Task::none()
            }
            Message::NotebookUrlDraftChanged(v) => {
                self.notebook_url_draft = v;
                Task::none()
            }
            Message::AddNotebookUrlSource => {
                let raw = self.notebook_url_draft.trim().to_string();
                if raw.starts_with("http://") || raw.starts_with("https://") {
                    if !self.editing_notebook.sources.contains(&raw) {
                        self.editing_notebook.sources.push(raw);
                    }
                    self.notebook_url_draft.clear();
                } else if !raw.is_empty() {
                    self.show_toast(pick(
                        self.locale,
                        "http:// 또는 https:// URL을 입력해 주세요",
                        "Please enter a valid http:// or https:// URL",
                        "有効な http:// または https:// URL を入力してください",
                        "请输入有效的 http:// 或 https:// 链接",
                    ));
                }
                Task::none()
            }
            Message::NotebookTextDraftChanged(v) => {
                self.notebook_text_draft = v;
                Task::none()
            }
            Message::AddNotebookTextSource => {
                let raw = self.notebook_text_draft.trim().to_string();
                if !raw.is_empty() {
                    let existing = self.notebook_notes_editor.text();
                    let next = if existing.trim().is_empty() {
                        raw
                    } else {
                        format!("{existing}\n\n{raw}")
                    };
                    self.notebook_notes_editor = text_editor::Content::with_text(&next);
                    self.notebook_text_draft.clear();
                }
                Task::none()
            }
            Message::AddNotebookSource => {
                Task::perform(
                    filepicker::pick_files(self.locale),
                    Message::NotebookSourcesPicked,
                )
            }
            Message::NotebookSourcesPicked(Ok(paths)) => {
                for p in paths {
                    let s = p.to_string_lossy().to_string();
                    if !self.editing_notebook.sources.contains(&s) {
                        self.editing_notebook.sources.push(s);
                    }
                }
                Task::none()
            }
            Message::NotebookSourcesPicked(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "소스 파일 선택 오류",
                        "Failed to pick source files",
                        "ソースファイルの選択エラー",
                        "选择源文件失败",
                    )
                ));
                Task::none()
            }
            Message::RemoveNotebookSource(idx) => {
                if idx < self.editing_notebook.sources.len() {
                    self.editing_notebook.sources.remove(idx);
                }
                Task::none()
            }
            Message::SaveNotebook => {
                let mut nb = self.editing_notebook.clone();
                nb.notes = self.notebook_notes_editor.text();
                Task::perform(ipc::upsert_notebook(nb), Message::NotebookSaved)
            }
            Message::NotebookSaved(Ok(saved)) => {
                self.editing_notebook = saved.clone();
                self.notebooks.retain(|n| n.id != saved.id);
                self.notebooks.insert(0, saved);
                self.show_toast(t(self.locale, "노트북이 저장되었습니다"));
                Task::none()
            }
            Message::NotebookSaved(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "노트북 저장 실패",
                        "Failed to save notebook",
                        "ノートブックの保存に失敗",
                        "保存笔记本失败",
                    )
                ));
                Task::none()
            }
            Message::DeleteNotebook(id) => {
                Task::perform(ipc::delete_notebook(id), Message::NotebookDeleted)
            }
            Message::NotebookDeleted(Ok(id)) => {
                self.notebooks.retain(|n| n.id != id);
                if self.editing_notebook.id == id {
                    self.editing_notebook = Notebook::default();
                    self.notebook_notes_editor = text_editor::Content::new();
                }
                self.show_toast(t(self.locale, "노트북이 삭제되었습니다"));
                Task::none()
            }
            Message::NotebookDeleted(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "노트북 삭제 실패",
                        "Failed to delete notebook",
                        "ノートブックの削除に失敗",
                        "删除笔记本失败",
                    )
                ));
                Task::none()
            }
            Message::ChatWithNotebook => {
                let nb = self.editing_notebook.clone();
                let notes = self.notebook_notes_editor.text().trim().to_string();
                let mut files = Vec::new();
                for src in &nb.sources {
                    let p = PathBuf::from(src);
                    if p.is_file() {
                        files.push(p);
                    }
                }
                self.reset_chat_state(true);
                if nb.is_remote && !nb.id.is_empty() {
                    self.active_project_id = Some(nb.id.clone());
                }
                for old in std::mem::take(&mut self.attached_files) {
                    capture::remove_managed_media_file(&old);
                }
                self.attached_files = files;
                let nb_title = t(self.locale, &nb.title);
                let prompt = if notes.is_empty() {
                    match self.locale {
                        Locale::Ko => format!(
                            "[노트북: {}] 첨부된 소스 자료를 분석하고 핵심 내용을 요약해 주세요.",
                            nb_title
                        ),
                        Locale::En => format!(
                            "[Notebook: {}] Analyze the attached source materials and summarize the key points.",
                            nb_title
                        ),
                        Locale::Ja => format!(
                            "[ノートブック: {}] 添付されたソース資料を分析し、要点をまとめてください。",
                            nb_title
                        ),
                        Locale::Zh => format!(
                            "[笔记本: {}] 请分析附带的来源资料并总结要点。",
                            nb_title
                        ),
                    }
                } else {
                    match self.locale {
                        Locale::Ko => format!(
                            "[노트북: {}]\n메모 컨텍스트:\n{}\n\n위 메모와 첨부 소스를 바탕으로 핵심을 정리하고 질문할 준비를 해 주세요.",
                            nb_title, notes
                        ),
                        Locale::En => format!(
                            "[Notebook: {}]\nNotes context:\n{}\n\nSummarize the key points from these notes and attached sources and get ready for questions.",
                            nb_title, notes
                        ),
                        Locale::Ja => format!(
                            "[ノートブック: {}]\nメモコンテキスト:\n{}\n\n上記のメモと添付ソースをもとに要点を整理し、質問に答えられるよう準備してください。",
                            nb_title, notes
                        ),
                        Locale::Zh => format!(
                            "[笔记本: {}]\n笔记上下文:\n{}\n\n请根据以上笔记和附带来源整理要点，并准备好回答后续问题。",
                            nb_title, notes
                        ),
                    }
                };
                self.composer = text_editor::Content::with_text(&prompt);
                self.composer_has_text = !prompt.trim().is_empty();
                self.show_toast(match self.locale {
                    Locale::Ko => format!("노트북 '{}' 소스가 채팅에 연결되었습니다", nb_title),
                    Locale::En => format!("Connected sources from notebook '{}' to chat", nb_title),
                    Locale::Ja => format!("ノートブック「{}」のソースをチャットに接続しました", nb_title),
                    Locale::Zh => format!("已将笔记本“{}”的来源连接到对话", nb_title),
                });
                Task::none()
            }

            // --- 예약 작업 ---
            Message::SetSchedFilter(f) => {
                self.sched_filter = f;
                Task::none()
            }
            Message::ToggleSchedOptions => {
                self.sched_options_open = !self.sched_options_open;
                Task::none()
            }
            Message::SchedTitleChanged(v) => {
                self.sched_title_draft = v;
                Task::none()
            }
            Message::SchedPromptChanged(v) => {
                self.sched_prompt_draft = v;
                Task::none()
            }
            Message::SchedTypeChanged(v) => {
                self.sched_type_draft = v;
                Task::none()
            }
            Message::SchedTimeChanged(v) => {
                self.sched_time_draft = v;
                Task::none()
            }
            Message::QuickCreateSchedule => {
                if !self.sched_prompt_draft.trim().is_empty() {
                    return self.update(Message::CreateSchedule);
                }
                self.sched_title_draft = t(self.locale, "매일 아침 브리핑").into();
                self.sched_prompt_draft = t(
                    self.locale,
                    "오늘 주요 기술 뉴스와 주목할 AI 업데이트 5가지를 한국어로 요약해 주세요.",
                )
                .into();
                self.sched_type_draft = "daily".into();
                self.sched_time_draft = "09:00".into();
                self.show_toast(t(self.locale, "예약 작업 입력란에 기본 템플릿을 채웠습니다"));
                Task::none()
            }
            Message::AddRecommendedSchedule(id, title, description, prompt) => Task::perform(
                ipc::add_recommended_schedule(id, title, description, prompt),
                Message::RecommendedScheduleAdded,
            ),
            Message::RecommendedScheduleAdded(Ok(title)) => {
                self.show_toast(format!(
                    "{}: {title}",
                    pick(
                        self.locale,
                        "추천 예약 추가됨",
                        "Added recommended schedule",
                        "おすすめスケジュールを追加しました",
                        "已添加推荐定时任务",
                    )
                ));
                Task::perform(ipc::list_schedules(), Message::SchedulesLoaded)
            }
            Message::RecommendedScheduleAdded(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "추천 예약 추가 실패",
                        "Failed to add recommended schedule",
                        "おすすめスケジュールの追加に失敗",
                        "添加推荐定时任务失败",
                    )
                ));
                Task::none()
            }
            Message::CreateSchedule => {
                if self.sched_prompt_draft.trim().is_empty() {
                    self.show_toast(t(self.locale, "예약 실행할 프롬프트를 입력해 주세요"));
                    return Task::none();
                }
                let task = ScheduledTask {
                    title: if self.sched_title_draft.trim().is_empty() {
                        t(self.locale, "예약 브리핑").into()
                    } else {
                        self.sched_title_draft.trim().to_string()
                    },
                    prompt: self.sched_prompt_draft.trim().to_string(),
                    schedule_type: self.sched_type_draft.clone(),
                    time_of_day: if self.sched_time_draft.trim().is_empty() {
                        "09:00".into()
                    } else {
                        self.sched_time_draft.trim().to_string()
                    },
                    enabled: true,
                    ..ScheduledTask::default()
                };
                Task::perform(ipc::create_schedule(task), Message::ScheduleCreated)
            }
            Message::ScheduleCreated(Ok(created)) => {
                self.sched_title_draft.clear();
                self.sched_prompt_draft.clear();
                self.schedules.insert(0, created);
                self.show_toast(t(self.locale, "예약 작업이 등록되었습니다"));
                Task::none()
            }
            Message::ScheduleCreated(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "예약 생성 실패",
                        "Failed to create schedule",
                        "スケジュールの作成に失敗",
                        "创建定时任务失败",
                    )
                ));
                Task::none()
            }
            Message::ToggleScheduleEnabled(id, enabled) => {
                Task::perform(ipc::patch_schedule(id, enabled), Message::SchedulePatched)
            }
            Message::SchedulePatched(Ok(updated)) => {
                for s in &mut self.schedules {
                    if s.id == updated.id {
                        *s = updated.clone();
                    }
                }
                Task::none()
            }
            Message::SchedulePatched(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "예약 변경 실패",
                        "Failed to update schedule",
                        "スケジュールの変更に失敗",
                        "更新定时任务失败",
                    )
                ));
                Task::none()
            }
            Message::DeleteSchedule(id) => {
                Task::perform(ipc::delete_schedule(id), Message::ScheduleDeleted)
            }
            Message::ScheduleDeleted(Ok(id)) => {
                self.schedules.retain(|s| s.id != id);
                self.show_toast(t(self.locale, "예약 작업이 삭제되었습니다"));
                Task::none()
            }
            Message::ScheduleDeleted(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "예약 삭제 실패",
                        "Failed to delete schedule",
                        "スケジュールの削除に失敗",
                        "删除定时任务失败",
                    )
                ));
                Task::none()
            }
            Message::RunScheduleNow(id) => {
                self.running_schedule_id = Some(id.clone());
                let id_cb = id.clone();
                Task::perform(ipc::run_schedule_now(id), move |res| {
                    Message::ScheduleRunFinished(id_cb, res)
                })
            }
            Message::ScheduleRunFinished(_id, Ok(res)) => {
                self.running_schedule_id = None;
                let title_str = if res.title.is_empty() {
                    t(self.locale, "대화 저장됨")
                } else {
                    res.title.as_str()
                };
                self.show_toast(format!(
                    "{}: {title_str}",
                    pick(
                        self.locale,
                        "예약 실행 완료",
                        "Schedule run complete",
                        "スケジュール実行完了",
                        "定时任务执行完成",
                    )
                ));
                Task::batch([
                    Task::perform(ipc::list_schedules(), Message::SchedulesLoaded),
                    self.reload_conversations(),
                ])
            }
            Message::ScheduleRunFinished(_id, Err(e)) => {
                self.running_schedule_id = None;
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "예약 즉시 실행 실패",
                        "Failed to run schedule",
                        "スケジュールの即時実行に失敗",
                        "立即运行定时任务失败",
                    )
                ));
                Task::none()
            }

            // --- 라이브러리 · 이미지 · 학생/Gem ---
            Message::SetLibraryFilter(f) => {
                self.library_filter = f;
                Task::none()
            }
            Message::AttachLibraryPath(path_str) => {
                let p = PathBuf::from(&path_str);
                if p.is_file() {
                    if !self.attached_files.contains(&p) {
                        self.attached_files.push(p);
                    }
                    self.active_section = ActiveSection::Chat;
                    self.show_toast(t(self.locale, "라이브러리 파일이 입력창에 첨부되었습니다"));
                } else {
                    self.show_toast(t(self.locale, "원본 로컬 파일을 찾을 수 없습니다"));
                }
                Task::none()
            }
            Message::ImagePromptChanged(v) => {
                self.image_prompt_draft = v;
                Task::none()
            }
            Message::SetImageAspect(v) => {
                self.image_aspect = v;
                self.image_aspect_open = false;
                Task::none()
            }
            Message::SetImageStyle(v) => {
                self.image_style = v;
                self.image_style_open = false;
                Task::none()
            }
            Message::ToggleImageAspectMenu => {
                self.image_aspect_open = !self.image_aspect_open;
                if self.image_aspect_open {
                    self.image_style_open = false;
                }
                Task::none()
            }
            Message::ToggleImageStyleMenu => {
                self.image_style_open = !self.image_style_open;
                if self.image_style_open {
                    self.image_aspect_open = false;
                }
                Task::none()
            }
            Message::GenerateImagePrompt => {
                let raw = self.image_prompt_draft.trim().to_string();
                if raw.is_empty() {
                    self.show_toast(t(self.locale, "생성할 이미지 설명을 입력해 주세요"));
                    return Task::none();
                }
                self.image_prompt_draft.clear();
                self.image_aspect_open = false;
                self.image_style_open = false;
                self.reset_for_page_prompt(true);
                self.selected_feature_mode = FEATURE_MODE_IMAGE;
                let style_label = t(self.locale, &self.image_style);
                let full_prompt = match self.locale {
                    Locale::Ko => format!(
                        "다음 설명으로 고품질 이미지를 생성해 주세요.\n- 스타일: {}\n- 화면 비율: {}\n- 설명: {}",
                        style_label, self.image_aspect, raw
                    ),
                    Locale::En => format!(
                        "Generate a high-quality image based on the following description.\n- Style: {}\n- Aspect ratio: {}\n- Description: {}",
                        style_label, self.image_aspect, raw
                    ),
                    Locale::Ja => format!(
                        "以下の説明をもとに高画質な画像を生成してください。\n- スタイル: {}\n- アスペクト比: {}\n- 説明: {}",
                        style_label, self.image_aspect, raw
                    ),
                    Locale::Zh => format!(
                        "请根据以下描述生成高质量图片。\n- 风格: {}\n- 宽高比: {}\n- 描述: {}",
                        style_label, self.image_aspect, raw
                    ),
                };
                self.dispatch_prompt(full_prompt, Vec::new())
            }
            Message::VideoPromptChanged(v) => {
                self.video_prompt_draft = v;
                Task::none()
            }
            Message::SetVideoAspect(v) => {
                self.video_aspect = v;
                Task::none()
            }
            Message::SetVideoDuration(v) => {
                self.video_duration = v;
                Task::none()
            }
            Message::SetVideoFormat(v) => {
                self.video_format = v;
                Task::none()
            }
            Message::SetVideoCategory(cat) => {
                self.video_category = cat;
                Task::none()
            }
            Message::SelectVideoTemplate(name, prompt) => {
                self.video_selected_template = Some(name);
                if self.video_prompt_draft.trim().is_empty() {
                    self.video_prompt_draft = prompt;
                }
                Task::none()
            }
            Message::ClearVideoTemplate => {
                self.video_selected_template = None;
                Task::none()
            }
            Message::GenerateVideoPrompt => {
                let raw = self.video_prompt_draft.trim().to_string();
                if raw.is_empty() {
                    self.show_toast(t(self.locale, "생성할 동영상 장면을 입력해 주세요"));
                    return Task::none();
                }
                self.video_prompt_draft.clear();
                self.reset_for_page_prompt(true);
                self.selected_feature_mode = FEATURE_MODE_VIDEO;
                let dur_label = t(self.locale, &self.video_duration);
                let is_gif = self.video_format == "gif";
                let full_prompt = match self.locale {
                    Locale::Ko => {
                        if is_gif {
                            format!(
                                "다음 장면으로 GIF 애니메이션을 생성해 주세요.\n- 형식: GIF\n- 화면 비율: {}\n- 길이: {}\n- 장면 설명: {}",
                                self.video_aspect, dur_label, raw
                            )
                        } else {
                            format!(
                                "다음 장면으로 동영상을 생성해 주세요.\n- 화면 비율: {}\n- 길이: {}\n- 장면 설명: {}",
                                self.video_aspect, dur_label, raw
                            )
                        }
                    }
                    Locale::En => {
                        if is_gif {
                            format!(
                                "Generate a GIF animation for the following scene.\n- Format: GIF\n- Aspect ratio: {}\n- Duration: {}\n- Scene: {}",
                                self.video_aspect, dur_label, raw
                            )
                        } else {
                            format!(
                                "Generate a video for the following scene.\n- Aspect ratio: {}\n- Duration: {}\n- Scene: {}",
                                self.video_aspect, dur_label, raw
                            )
                        }
                    }
                    Locale::Ja => {
                        if is_gif {
                            format!(
                                "以下のシーンでGIFアニメーションを生成してください。\n- 形式: GIF\n- アスペクト比: {}\n- 長さ: {}\n- シーン説明: {}",
                                self.video_aspect, dur_label, raw
                            )
                        } else {
                            format!(
                                "以下のシーンで動画を生成してください。\n- アスペクト比: {}\n- 長さ: {}\n- シーン説明: {}",
                                self.video_aspect, dur_label, raw
                            )
                        }
                    }
                    Locale::Zh => {
                        if is_gif {
                            format!(
                                "请根据以下场景生成 GIF 动图。\n- 格式: GIF\n- 宽高比: {}\n- 时长: {}\n- 场景描述: {}",
                                self.video_aspect, dur_label, raw
                            )
                        } else {
                            format!(
                                "请根据以下场景生成视频。\n- 宽高比: {}\n- 时长: {}\n- 场景描述: {}",
                                self.video_aspect, dur_label, raw
                            )
                        }
                    }
                };
                self.dispatch_prompt(full_prompt, Vec::new())
            }
            Message::StartBotPrompt(bot_id, prompt) => {
                self.reset_for_page_prompt(false);
                self.active_bot_id = Some(bot_id);
                self.dispatch_prompt(prompt, Vec::new())
            }
            Message::StartBotChat(bot_id) => {
                self.reset_chat_state(false);
                self.active_bot_id = Some(bot_id);
                Task::none()
            }
            Message::StartFeaturePrompt(fmode, prompt) => {
                self.reset_for_page_prompt(true);
                self.selected_feature_mode = fmode;
                self.dispatch_prompt(prompt, Vec::new())
            }

            // --- 입력창 · 화면 공유 · 마이크 · 스트리밍 ---
            Message::SetComposerMode(mode) => {
                if self.composer_mode != mode {
                    if mode == ComposerMode::Task {
                        self.end_lasting_feature_mode();
                    }
                    self.composer_mode = mode;
                    self.welcome_glow_cache.clear();
                }
                Task::none()
            }
            Message::ToggleTemporary => {
                let next = !self.temporary_chat;
                self.model_menu_open = false;
                if next && self.active_conv_id.is_some() {
                    self.reset_chat_state(true);
                }
                self.active_section = ActiveSection::Chat;
                self.temporary_chat = next;
                Task::none()
            }
            Message::ToggleMessageThoughts(idx) => {
                if let Some(msg) = self.messages.get_mut(idx) {
                    let cur = msg.thoughts_expanded.unwrap_or(false);
                    msg.thoughts_expanded = Some(!cur);
                    self.text_selection.clear();
                }
                Task::none()
            }
            Message::ToggleMessageTools(idx) => {
                let is_last = idx + 1 == self.messages.len();
                let live_tool_running = is_last
                    && self.is_streaming
                    && !self.remote_status.current_tool.is_empty();
                if let Some(msg) = self.messages.get_mut(idx) {
                    let currently_expanded = msg.tools_expanded.unwrap_or(live_tool_running);
                    msg.tools_expanded = Some(!currently_expanded);
                    self.text_selection.clear();
                }
                Task::none()
            }
            Message::ToggleSubagentCard(msg_idx, sub_idx) => {
                if let Some(msg) = self.messages.get_mut(msg_idx)
                    && sub_idx < msg.subagents.len()
                {
                    if !msg.expanded_subagents.remove(&sub_idx) {
                        msg.expanded_subagents.insert(sub_idx);
                    }
                    self.text_selection.clear();
                }
                Task::none()
            }
            Message::OpenCanvasPreview(msg_idx, art_idx) => {
                if let Some(art) = self
                    .messages
                    .get(msg_idx)
                    .and_then(|m| m.artifacts.get(art_idx))
                {
                    let parsed_markdown = if markdown_view::is_markdown_artifact(art) {
                        Some(markdown_view::ParsedMarkdown::parse(&art.content))
                    } else {
                        None
                    };
                    self.clear_selections();
                    self.canvas_preview = Some(CanvasPreviewState {
                        msg_idx,
                        art_idx,
                        artifact: art.clone(),
                        parsed_markdown,
                        show_raw: false,
                    });
                }
                Task::none()
            }
            Message::ToggleCanvasRaw => {
                if let Some(preview) = &mut self.canvas_preview {
                    preview.show_raw = !preview.show_raw;
                    self.canvas_selection.clear();
                }
                Task::none()
            }
            Message::CloseCanvasPreview => {
                self.clear_selections();
                self.canvas_preview = None;
                Task::none()
            }
            Message::ShowCanvasInChat => {
                self.clear_selections();
                let target_idx = self.canvas_preview.as_ref().map(|p| p.msg_idx);
                self.canvas_preview = None;
                self.active_section = ActiveSection::Chat;
                if let Some(pos) = target_idx
                    && !self.messages.is_empty()
                {
                    let denom = self.messages.len().saturating_sub(1).max(1) as f32;
                    let ratio = (pos as f32 / denom).clamp(0.0, 1.0);
                    return operation::snap_to(
                        CHAT_SCROLL_ID,
                        operation::RelativeOffset { x: 0.0, y: ratio },
                    );
                }
                Task::none()
            }
            Message::OpenDebugInfo(idx) => {
                if idx < self.messages.len() {
                    self.debug_info_msg_idx = Some(idx);
                    self.canvas_selection.clear();
                    self.canvas_preview = None;
                    self.settings_modal_open = false;
                    self.search_modal_open = false;
                }
                Task::none()
            }
            Message::CloseDebugInfo => {
                self.debug_info_msg_idx = None;
                Task::none()
            }
            Message::CopyDebugInfo(idx) => {
                if let Some(msg) = self.messages.get(idx) {
                    let conv_id = self.active_conv_id.as_deref().unwrap_or("-");
                    let dump = format!(
                        "conversation_id: {}\nrequest_id: {}\nresponse_id: {}\nmodel_display_name: {}\nmodel_attribution: {}\nmemory_saved: {}\ntool_activities: {}\nartifacts: {}\nsegment_breaks: {}\ncollapsed_browsers: {}",
                        conv_id,
                        msg.request_id,
                        msg.response_id,
                        msg.model_display_name,
                        msg.model_name,
                        msg.memory_saved,
                        msg.tool_activities.len(),
                        msg.artifacts.len(),
                        msg.segment_breaks.len(),
                        msg.collapsed_browsers.len(),
                    );
                    self.show_toast(t(self.locale, "클립보드에 복사되었습니다"));
                    clipboard::write(dump)
                } else {
                    Task::none()
                }
            }
            Message::AnimateGeneratedImage(msg_idx, img_idx) => {
                if self.is_streaming {
                    return Task::none();
                }
                let title_hint = self
                    .messages
                    .get(msg_idx)
                    .and_then(|m| m.generated_images.get(img_idx))
                    .map(|g| g.title.trim())
                    .filter(|s| !s.is_empty())
                    .map(|s| format!(" ({s})"))
                    .unwrap_or_default();
                let prompt = format!("animate this image into a GIF{title_hint}");
                self.dispatch_prompt(prompt, Vec::new())
            }
            Message::RefreshImports => {
                if self.imports_loading {
                    return Task::none();
                }
                self.imports_loading = true;
                Task::perform(ipc::list_imports(true), Message::ImportsLoaded)
            }
            Message::ImportsLoaded(Ok(entries)) => {
                self.imports_loading = false;
                self.imports_loaded = true;
                self.import_entries = entries;
                Task::none()
            }
            Message::ImportsLoaded(Err(_)) => {
                self.imports_loading = false;
                Task::none()
            }
            Message::DeleteImport(id) => {
                if id.is_empty() || self.deleting_import_id.is_some() {
                    return Task::none();
                }
                self.deleting_import_id = Some(id.clone());
                let id_cb = id.clone();
                Task::perform(ipc::delete_import(id), move |res| {
                    Message::ImportDeleted(id_cb, res)
                })
            }
            Message::ImportDeleted(id, Ok(())) => {
                self.deleting_import_id = None;
                self.import_entries.retain(|e| e.id != id);
                self.show_toast(t(self.locale, "가져오기 기록을 삭제했습니다"));
                Task::none()
            }
            Message::ImportDeleted(_, Err(e)) => {
                self.deleting_import_id = None;
                self.error_banner = Some(e);
                Task::none()
            }
            Message::CopyImportPrompt => {
                self.show_toast(t(self.locale, "클립보드에 복사되었습니다"));
                clipboard::write(IMPORT_EXTERNAL_AI_EXPORT_PROMPT.to_string())
            }
            Message::ImportMemoryDraftChanged(v) => {
                self.import_memory_draft = v;
                Task::none()
            }
            Message::SubmitImportMemory => {
                let raw = self.import_memory_draft.trim().to_string();
                if raw.is_empty() || self.is_streaming {
                    return Task::none();
                }
                self.import_memory_draft.clear();
                self.settings_modal_open = false;
                self.reset_for_page_prompt(true);
                let prompt = format!("Remember the following about me:\n\n{raw}");
                self.dispatch_prompt(prompt, Vec::new())
            }
            Message::RunCanvasHtml(msg_idx, art_idx) => {
                if let Some(art) = self
                    .messages
                    .get(msg_idx)
                    .and_then(|m| m.artifacts.get(art_idx))
                {
                    let title = art.title.clone();
                    let content = art.content.clone();
                    return Task::perform(
                        async move {
                            tokio::task::spawn_blocking(move || {
                                write_and_open_canvas_html(&title, &content)
                            })
                            .await
                            .map_err(|e| format!("백그라운드 작업 오류: {e}"))?
                        },
                        Message::CanvasHtmlOpened,
                    );
                }
                Task::none()
            }
            Message::CanvasHtmlOpened(Ok(_)) => {
                self.show_toast(t(self.locale, "브라우저에서 Canvas HTML을 열었습니다"));
                Task::none()
            }
            Message::CanvasHtmlOpened(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "Canvas HTML 실행 실패",
                        "Failed to launch Canvas HTML",
                        "Canvas HTML の起動に失敗",
                        "打开 Canvas HTML 失败",
                    )
                ));
                Task::none()
            }
            Message::OpenFilePicker => {
                self.model_menu_open = false;
                Task::perform(filepicker::pick_files(self.locale), Message::FilesPicked)
            }
            Message::FilesPicked(Ok(paths)) => {
                let mut added = 0usize;
                for p in paths {
                    if !self.attached_files.contains(&p) {
                        self.attached_files.push(p);
                        added += 1;
                    }
                }
                if added == 1 {
                    if let Some(last) = self.attached_files.last() {
                        let name = last
                            .file_name()
                            .map(|s| s.to_string_lossy().to_string())
                            .unwrap_or_else(|| last.display().to_string());
                        self.show_toast(format!(
                            "{}: {name}",
                            pick(
                                self.locale,
                                "파일 첨부됨",
                                "Attached file",
                                "ファイルを添付しました",
                                "已附加文件",
                            )
                        ));
                    }
                } else if added > 1 {
                    self.show_toast(match self.locale {
                        Locale::Ko => format!("파일 {added}개 첨부됨"),
                        Locale::En => format!("Attached {added} files"),
                        Locale::Ja => format!("ファイルを {added}件 添付しました"),
                        Locale::Zh => format!("已附加 {added} 个文件"),
                    });
                }
                Task::none()
            }
            Message::FilesPicked(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "파일 선택기 오류",
                        "File picker error",
                        "ファイル選択エラー",
                        "文件选择器错误",
                    )
                ));
                Task::none()
            }
            Message::StartScreenCapture => {
                if self.screen_capturing {
                    return Task::none();
                }
                self.screen_capturing = true;
                self.model_menu_open = false;
                Task::perform(capture::capture_screen(), Message::ScreenCaptured)
            }
            Message::ScreenCaptured(Ok(path)) => {
                self.screen_capturing = false;
                if !self.attached_files.contains(&path) {
                    self.attached_files.push(path);
                }
                self.show_toast(t(self.locale, "화면 캡처가 첨부되었습니다"));
                Task::none()
            }
            Message::ScreenCaptured(Err(e)) => {
                self.screen_capturing = false;
                if !e.contains("취소") && !e.to_ascii_lowercase().contains("cancel") {
                    self.error_banner = Some(e);
                }
                Task::none()
            }
            Message::PasteFromClipboard { fallback_to_editor } => {
                if !fallback_to_editor && !self.can_paste_clipboard_image_globally() {
                    return Task::none();
                }
                Task::perform(capture::read_clipboard_image(), move |result| {
                    Message::ClipboardImageRead {
                        result,
                        fallback_to_editor,
                    }
                })
            }
            Message::ClipboardImageRead {
                result,
                fallback_to_editor,
            } => match result {
                Ok(Some(path)) => {
                    if !self.attached_files.contains(&path) {
                        self.attached_files.push(path);
                    }
                    self.show_toast(t(self.locale, "클립보드 이미지가 첨부되었습니다"));
                    Task::none()
                }
                Ok(None) => {
                    if fallback_to_editor {
                        clipboard::read().map(Message::ClipboardTextPasted)
                    } else {
                        Task::none()
                    }
                }
                Err(e) => {
                    self.error_banner = Some(e);
                    Task::none()
                }
            },
            Message::ClipboardTextPasted(Some(text)) => {
                if !text.is_empty() {
                    self.composer.perform(text_editor::Action::Edit(
                        text_editor::Edit::Paste(std::sync::Arc::new(text)),
                    ));
                    let current = self.composer.text();
                    self.composer_has_text = !current.trim().is_empty();
                    return self.refresh_mention(&current);
                }
                Task::none()
            }
            Message::ClipboardTextPasted(None) => Task::none(),
            Message::ToggleVoiceRecording => {
                if self.voice_stopping {
                    return Task::none();
                }
                if let Some(recorder) = self.voice_recorder.take() {
                    self.recording_seconds = 0;
                    self.voice_stopping = true;
                    return Task::perform(
                        async move {
                            tokio::task::spawn_blocking(move || recorder.stop())
                                .await
                                .map_err(|e| format!("음성 녹음 종료 작업 오류: {e}"))?
                        },
                        Message::VoiceRecordStopped,
                    );
                } else {
                    match VoiceRecorder::start() {
                        Ok(rec) => {
                            self.voice_recorder = Some(rec);
                            self.recording_seconds = 0;
                            self.show_toast(t(self.locale, "음성 녹음을 시작했습니다 (다시 누르면 종료)"));
                        }
                        Err(e) => {
                            self.error_banner = Some(e);
                        }
                    }
                }
                Task::none()
            }
            Message::VoiceRecordStopped(Ok(wav_path)) => {
                self.voice_stopping = false;
                self.attached_files.push(wav_path);
                self.show_toast(t(self.locale, "음성 녹음이 첨부되었습니다 (전송 시 분석)"));
                Task::none()
            }
            Message::VoiceRecordStopped(Err(e)) => {
                self.voice_stopping = false;
                self.show_toast(e);
                Task::none()
            }
            Message::EditorAction(action) => {
                let is_edit = action.is_edit();
                self.composer.perform(action);
                if is_edit {
                    let current = self.composer.text();
                    self.composer_has_text = !current.trim().is_empty();
                    return self.refresh_mention(&current);
                }
                Task::none()
            }
            Message::RemoveAttachment(idx) => {
                if idx < self.attached_files.len() {
                    let removed = self.attached_files.remove(idx);
                    capture::remove_managed_media_file(&removed);
                }
                Task::none()
            }
            Message::SendPrompt => {
                if self.is_streaming {
                    return Task::none();
                }
                let prompt = self.composer.text().trim().to_string();
                if prompt.is_empty() && self.attached_files.is_empty() {
                    return Task::none();
                }
                let Some(prompt) = self.prepare_computer_use_prompt(prompt) else {
                    return Task::none();
                };
                self.composer = text_editor::Content::new();
                self.composer_has_text = false;
                let files = std::mem::take(&mut self.attached_files);
                self.active_section = ActiveSection::Chat;
                self.dispatch_prompt(prompt, files)
            }
            Message::RegenerateLast => {
                if self.is_streaming {
                    return Task::none();
                }
                if self.messages.last().is_some_and(|m| m.role == Role::Model) {
                    let removed_idx = self.messages.len() - 1;
                    self.messages.pop();
                    self.message_feedback.remove(&removed_idx);
                }
                let last_user = if self.messages.last().is_some_and(|m| m.role == Role::User) {
                    self.messages
                        .pop()
                        .map(|m| (m.raw_text, m.attachment_paths))
                } else {
                    self.messages
                        .iter()
                        .rev()
                        .find(|m| m.role == Role::User)
                        .map(|m| (m.raw_text.clone(), m.attachment_paths.clone()))
                };
                if let Some(prev_model) = self.messages.iter().rev().find(|m| m.role == Role::Model) {
                    self.parent_request_id = prev_model.request_id.clone();
                    self.parent_response_id = prev_model.response_id.clone();
                } else {
                    self.parent_request_id.clear();
                    self.parent_response_id.clear();
                }
                if let Some((prompt, attachment_paths)) = last_user {
                    let existing_files: Vec<PathBuf> = attachment_paths
                        .into_iter()
                        .filter(|p| p.is_file())
                        .collect();
                    return self.dispatch_prompt(prompt, existing_files);
                }
                Task::none()
            }
            Message::StreamReparseDue => {
                if !(self.is_streaming && self.stream_markdown_dirty) {
                    return Task::none();
                }
                self.flush_dirty_stream_markdown();
                self.last_stream_reparse = Some(Instant::now());
                if self.chat_scrolled_up {
                    Task::none()
                } else {
                    self.last_stream_scroll = Some(Instant::now());
                    Self::scroll_to_bottom()
                }
            }
            Message::StreamReceived(seq, ev) => {
                if seq != self.stream_seq {
                    return Task::none();
                }
                match ev {
                    StreamEvent::Chunk(ch) => {
                        self.apply_chunk(&ch, false);
                        const STREAM_SCROLL_INTERVAL: Duration = Duration::from_millis(60);
                        let now = Instant::now();
                        // 사용자가 위로 올려 읽는 중이면 끌어내리지 않는다(↓ 버튼이나 맨 아래 복귀로 재개).
                        if !self.chat_scrolled_up
                            && self
                                .last_stream_scroll
                                .is_none_or(|prev| now.duration_since(prev) >= STREAM_SCROLL_INTERVAL)
                        {
                            self.last_stream_scroll = Some(now);
                            Self::scroll_to_bottom()
                        } else {
                            Task::none()
                        }
                    }
                    StreamEvent::Done(ch) => {
                        self.apply_chunk(&ch, true);
                        self.finish_stream_timer();
                        self.is_streaming = false;
                        self.pending_conv_refresh = false;
                        self.pending_conv_refresh_timer_seq = None;
                        self.chat_scrolled_up = false;
                        self.stream_abort_handle = None;
                        self.cleanup_stream_temp_files();
                        let had_attachments = std::mem::take(&mut self.stream_had_attachments);
                        if !self.temporary_chat {
                            let mut tasks =
                                vec![self.reload_conversations(), Self::scroll_to_bottom()];
                            let (needs_turn_refresh, has_generated_or_artifact) = self
                                .messages
                                .last()
                                .filter(|m| m.role == Role::Model)
                                .map(|m| {
                                    let has_img_ref = m
                                        .raw_text
                                        .contains("googleusercontent.com/image_generation_content/");
                                    let has_canvas_ref = m
                                        .raw_text
                                        .contains("googleusercontent.com/immersive_entry_chip/");
                                    let is_empty_response = m.raw_text.trim().is_empty()
                                        && m.thoughts.trim().is_empty()
                                        && m.generated_images.is_empty()
                                        && m.artifacts.is_empty();
                                    let needs_refresh = (has_img_ref && m.generated_images.is_empty())
                                        || (has_canvas_ref && m.artifacts.is_empty())
                                        || is_empty_response;
                                    let has_media = has_img_ref
                                        || has_canvas_ref
                                        || !m.generated_images.is_empty()
                                        || !m.artifacts.is_empty();
                                    (needs_refresh, has_media)
                                })
                                .unwrap_or((false, false));

                            if needs_turn_refresh
                                || had_attachments
                                || has_generated_or_artifact
                                || matches!(
                                    self.active_section,
                                    ActiveSection::Library | ActiveSection::Images
                                )
                            {
                                tasks.push(Task::perform(ipc::list_library(), Message::LibraryLoaded));
                            }
                            if needs_turn_refresh
                                && let Some(conv_id) = self.active_conv_id.clone()
                            {
                                self.conv_load_seq = self.conv_load_seq.wrapping_add(1);
                                let load_seq = self.conv_load_seq;
                                let id_cb = conv_id.clone();
                                tasks.push(Task::perform(
                                    ipc::list_turns(conv_id, 50),
                                    move |res| Message::TurnsLoaded(load_seq, id_cb, res),
                                ));
                            }
                            Task::batch(tasks)
                        } else {
                            Self::scroll_to_bottom()
                        }
                    }
                    StreamEvent::Error(err) => {
                        self.flush_dirty_stream_markdown();
                        self.finish_stream_timer();
                        if let Some(last) = self.messages.last_mut()
                            && last.role == Role::Model
                        {
                            last.awaiting_input = false;
                        }
                        self.is_streaming = false;
                        self.stream_abort_handle = None;
                        self.stream_had_attachments = false;
                        self.cleanup_stream_temp_files();
                        // 카드로 보낸 답이 전해지지 않았을 수 있으니 보통 메시지처럼 보여 다시 보낼 수 있게 한다.
                        if let Some(sent) = self.messages.iter_mut().rev().find(|m| m.role == Role::User) {
                            sent.shown_in_ask_card = false;
                        }
                        self.error_banner = Some(format!(
                            "{}: {err}",
                            pick(
                                self.locale,
                                "스트리밍 오류",
                                "Streaming error",
                                "ストリーミングエラー",
                                "流式传输错误",
                            )
                        ));
                        self.flush_pending_auto_refresh()
                    }
                }
            }
            Message::AbortStream => {
                self.cancel_active_stream();
                self.flush_dirty_stream_markdown();
                if let Some(last) = self.messages.last_mut()
                    && last.role == Role::Model
                {
                    last.aborted = true;
                    for sub in &mut last.subagents {
                        sub.stop_with_parent();
                    }
                    last.awaiting_input = false;
                }
                let Some((conv_id, req_id, temporary)) = self.take_streaming_target() else {
                    return Task::none();
                };
                Task::perform(
                    ipc::abort_generation(conv_id, req_id, temporary),
                    Message::AbortFinished,
                )
            }
            Message::AbortFinished(Err(e)) => {
                self.error_banner = Some(format!(
                    "{}: {e}",
                    pick(
                        self.locale,
                        "중단 요청 경고",
                        "Stop request warning",
                        "停止リクエストの警告",
                        "停止请求警告",
                    )
                ));
                Task::none()
            }
            Message::AbortFinished(Ok(())) => {
                self.show_toast(t(self.locale, "응답 생성을 중단했습니다"));
                Task::none()
            }
            Message::CopyText(content) => {
                self.show_toast(t(self.locale, "클립보드에 복사되었습니다"));
                clipboard::write(content)
            }
            Message::CopyChatItem(idx) => {
                if let Some(msg) = self.messages.get(idx) {
                    let content = msg.raw_text.clone();
                    self.show_toast(t(self.locale, "클립보드에 복사되었습니다"));
                    clipboard::write(content)
                } else {
                    Task::none()
                }
            }
            Message::CopyCanvasPreview => {
                if let Some(preview) = &self.canvas_preview {
                    let content = preview.artifact.content.clone();
                    self.show_toast(t(self.locale, "클립보드에 복사되었습니다"));
                    clipboard::write(content)
                } else {
                    Task::none()
                }
            }
            Message::CopyMarkdownTable(target, block_idx) => {
                let parsed = match target {
                    markdown_view::CopyTarget::Message(msg_idx) => {
                        self.messages.get(msg_idx).map(|m| &m.markdown)
                    }
                    markdown_view::CopyTarget::CanvasPreview => self
                        .canvas_preview
                        .as_ref()
                        .and_then(|p| p.parsed_markdown.as_ref()),
                };
                if let Some(raw) = parsed.and_then(|p| p.table_raw_markdown(block_idx)) {
                    let content = raw.to_string();
                    self.show_toast(t(self.locale, "클립보드에 복사되었습니다"));
                    clipboard::write(content)
                } else {
                    Task::none()
                }
            }
            Message::CopyMarkdownCode(target, block_idx, code_idx) => {
                let parsed = match target {
                    markdown_view::CopyTarget::Message(msg_idx) => {
                        self.messages.get(msg_idx).map(|m| &m.markdown)
                    }
                    markdown_view::CopyTarget::CanvasPreview => self
                        .canvas_preview
                        .as_ref()
                        .and_then(|p| p.parsed_markdown.as_ref()),
                };
                if let Some(code) = parsed.and_then(|p| p.code_block_text(block_idx, code_idx)) {
                    let content = code.to_string();
                    self.show_toast(t(self.locale, "클립보드에 복사되었습니다"));
                    clipboard::write(content)
                } else {
                    Task::none()
                }
            }
            Message::LinkClicked(url) => {
                if !open_safe_external_url(&url) {
                    self.show_toast(t(self.locale, "안전하지 않은 링크 형식은 열 수 없습니다"));
                }
                Task::none()
            }
            Message::OpenExternalUrl(url) => {
                if !open_safe_external_url(&url) {
                    self.show_toast(t(self.locale, "안전하지 않은 링크 형식은 열 수 없습니다"));
                }
                Task::none()
            }
            Message::AskQuestion(action) => self.update_ask_question(action),
            Message::SubmitActionCardReply(idx, allow) => {
                if self.is_streaming
                    || idx + 1 != self.messages.len()
                    || self.reply_target().0.is_empty()
                {
                    return Task::none();
                }
                let Some(reply) = self.messages[idx].action_card_reply(allow) else {
                    return Task::none();
                };
                let task = self.dispatch_prompt(reply, Vec::new());
                self.messages[idx].awaiting_input = false;
                task
            }
            Message::ToggleActionCardDetails(idx) => {
                if let Some(msg) = self.messages.get_mut(idx) {
                    msg.action_card_details_expanded = !msg.action_card_details_expanded;
                    self.text_selection.clear();
                }
                Task::none()
            }
            Message::SendFollowUp(idx) => {
                if self.is_streaming {
                    return Task::none();
                }
                let query = self
                    .messages
                    .get(idx)
                    .and_then(|m| m.follow_up.as_ref())
                    .map(|fu| {
                        if fu.query.trim().is_empty() {
                            fu.label.clone()
                        } else {
                            fu.query.clone()
                        }
                    })
                    .unwrap_or_default();
                if query.trim().is_empty() {
                    return Task::none();
                }
                self.dispatch_prompt(query, Vec::new())
            }
            Message::SendElicitation(msg_idx, item_idx) => {
                if self.is_streaming {
                    return Task::none();
                }
                let query = self
                    .messages
                    .get(msg_idx)
                    .and_then(|m| m.elicitations.as_ref())
                    .and_then(|g| g.items.get(item_idx))
                    .map(|it| {
                        if it.query.trim().is_empty() {
                            it.label.clone()
                        } else {
                            it.query.clone()
                        }
                    })
                    .unwrap_or_default();
                if query.trim().is_empty() {
                    return Task::none();
                }
                self.dispatch_prompt(query, Vec::new())
            }
            Message::DismissError => {
                self.error_banner = None;
                Task::none()
            }
        }
    }

    /// 다음 메시지를 이어 붙일 대화와 바로 앞 턴의 번호. 이어 붙일 대화가 없으면 모두 비운다.
    fn reply_target(&self) -> (String, String, String) {
        let conv_id = if !self.temporary_chat {
            self.active_conv_id.clone().unwrap_or_default()
        } else if self.messages.last().is_some_and(|m| m.awaiting_input) {
            // 임시 대화는 메시지마다 새로 시작하지만, 물음에 대한 답은 물어본 대화로 가야 뜻이 통한다.
            // streaming_conv_id는 다음 메시지를 보내거나 중지할 때까지 마지막으로 답한 대화의 번호다.
            self.streaming_conv_id.clone()
        } else {
            String::new()
        };
        if conv_id.is_empty() {
            return Default::default();
        }
        (conv_id, self.parent_request_id.clone(), self.parent_response_id.clone())
    }

    fn dispatch_prompt(&mut self, prompt: String, files: Vec<PathBuf>) -> Task<Message> {
        if let Some(handle) = self.stream_abort_handle.take() {
            handle.abort();
        }
        self.cleanup_stream_temp_files();
        self.stream_seq = self.stream_seq.wrapping_add(1);
        let stream_seq = self.stream_seq;
        self.error_banner = None;
        self.model_menu_open = false;
        self.thinking_submenu_open = false;
        self.tools_menu_open = false;
        self.device_menu_open = false;
        self.mention_query = None;
        self.chat_scrolled_up = false;
        self.refreshing_conversation = false;
        // 앞선 턴의 밀린 알림이다. 남겨 두면 이번 전송이 실패했을 때 화면의 질문을 서버 기록으로 덮는다.
        self.pending_conv_refresh = false;
        self.pending_conv_refresh_timer_seq = None;
        self.preserve_scroll_on_turns_load = false;
        let (conversation_id, parent_request_id, parent_response_id) = self.reply_target();
        self.is_streaming = true;
        self.streaming_conv_id.clear();
        self.stream_started_at = Some(Instant::now());
        self.streaming_req_id.clear();
        self.streaming_temporary = self.temporary_chat;
        self.last_stream_reparse = None;
        self.last_stream_scroll = None;
        self.stream_markdown_dirty = false;
        self.stream_had_attachments = !files.is_empty();
        self.stream_temp_files = files
            .iter()
            .filter(|p| capture::is_managed_media_file(p))
            .cloned()
            .collect();

        let file_names: Vec<String> = files
            .iter()
            .map(|p| {
                p.file_name()
                    .map(|s| s.to_string_lossy().to_string())
                    .unwrap_or_else(|| p.display().to_string())
            })
            .collect();
        let file_paths: Vec<String> = files
            .iter()
            .map(|p| p.to_string_lossy().to_string())
            .collect();

        let display_text = if prompt.is_empty() && !file_names.is_empty() {
            let is_audio = file_names.iter().any(|n| n.ends_with(".wav"));
            t(
                self.locale,
                if is_audio {
                    "첨부한 음성 녹음을 듣고 답변해 주세요."
                } else {
                    "첨부한 화면/파일을 확인하고 설명해 주세요."
                },
            )
            .to_string()
        } else {
            prompt
        };

        let fast_computer_use = file_paths.is_empty() && self.runs_fast(&display_text);
        let is_task = self.composer_mode == ComposerMode::Task;
        let use_remote_device =
            is_task || self.active_conv_is_monothread || self.active_conv_is_agent;
        let target_dev = if use_remote_device {
            self.selected_target_device()
        } else {
            None
        };
        let target_device_id = target_dev.map(|d| d.device_id.clone()).unwrap_or_default();
        let target_device_name = target_dev.map(|d| d.device_name.clone()).unwrap_or_default();

        let mut user_msg = ChatMessage::user(display_text.clone(), file_names);
        user_msg.attachment_paths = files;
        self.messages.push(user_msg);
        let mut model_msg = ChatMessage::model(String::new(), String::new(), String::new());
        if is_task && !target_device_name.is_empty() {
            model_msg.target_device_name = target_device_name.clone();
            model_msg.status_text = match self.locale {
                Locale::Ko => format!("{target_device_name}에 원격 태스크를 전달하는 중..."),
                Locale::En => format!("Sending remote task to {target_device_name}..."),
                Locale::Ja => format!("{target_device_name} にリモートタスクを送信中..."),
                Locale::Zh => format!("正在向 {target_device_name} 发送远程任务..."),
            };
        }
        self.messages.push(model_msg);

        let (mode_category, mode_variant_id, supports_thinking) = match self.selected_model() {
            Some(m) => (m.mode_category, m.id.clone(), m.supports_thinking),
            None => (0, String::new(), false),
        };
        let feature_mode = self.selected_feature_mode;
        // PC 작업에서는 이 값이 PC 도구 모드를 대신해 버리므로 남기지 않는다.
        if !feature_mode_stays_on(feature_mode) || use_remote_device {
            self.selected_feature_mode = 0;
        }
        let thinking_level = if supports_thinking {
            self.thinking_level
        } else {
            0
        };

        let req = ChatStreamRequest {
            text: display_text,
            conversation_id,
            parent_request_id,
            parent_response_id,
            temporary: self.temporary_chat,
            bot_id: self.active_bot_id.clone().unwrap_or_default(),
            project_id: self.active_project_id.clone().unwrap_or_default(),
            mode_category,
            mode_variant_id,
            skip_thinking: false,
            thinking_level,
            feature_mode,
            personal_intelligence: self.personal_intelligence,
            agent_task: use_remote_device,
            agent_direct_message: self.active_conv_is_monothread,
            target_device_id,
            target_device_name,
            file_paths,
            fast_computer_use,
        };

        #[cfg(test)]
        {
            self.last_dispatched_request = Some(req.clone());
        }

        let (stream_task, handle) = Task::run(ipc::stream_chat(req), move |ev| {
            Message::StreamReceived(stream_seq, ev)
        })
        .abortable();
        self.stream_abort_handle = Some(handle);

        Task::batch([stream_task, Self::scroll_to_bottom()])
    }

    fn cleanup_stream_temp_files(&mut self) {
        for path in std::mem::take(&mut self.stream_temp_files) {
            capture::remove_managed_media_file(&path);
        }
    }

    /// 멈춰 달라고 할 답의 (대화 ID, 요청 ID, 임시 대화 여부)를 꺼낸다. 아직 ID를 받지 못했으면 `None`이다.
    fn take_streaming_target(&mut self) -> Option<(String, String, bool)> {
        let conv_id = std::mem::take(&mut self.streaming_conv_id);
        let req_id = std::mem::take(&mut self.streaming_req_id);
        (!conv_id.is_empty() && !req_id.is_empty())
            .then_some((conv_id, req_id, self.streaming_temporary))
    }

    fn cancel_active_stream(&mut self) {
        self.stream_seq = self.stream_seq.wrapping_add(1);
        if let Some(handle) = self.stream_abort_handle.take() {
            handle.abort();
        }
        self.finish_stream_timer();
        self.is_streaming = false;
        self.cleanup_stream_temp_files();
    }

    fn finish_stream_timer(&mut self) {
        if let Some(started) = self.stream_started_at.take() {
            let secs = started.elapsed().as_secs();
            if let Some(last) = self.messages.last_mut()
                && last.role == Role::Model
            {
                last.worked_secs = Some(secs);
            }
        }
    }

    /// 현재 활성 대화 메시지에 포함된 이미지 캐시 키 집합을 반환한다.
    fn active_chat_image_keys(&self) -> HashSet<String> {
        let mut keys = HashSet::new();
        for msg in &self.messages {
            for att in &msg.attachment_items {
                if is_attachment_image(att) && !att.url.is_empty() {
                    keys.insert(markdown_view::turn_attachment_cache_key(&att.url));
                }
            }
            for img in &msg.generated_images {
                if !img.url.is_empty() {
                    keys.insert(markdown_view::generated_image_cache_key(&img.url));
                }
            }
        }
        keys
    }

    /// 이미지 캐시 키에 대응하는 원본 이미지 URL을 활성 대화·라이브러리·접두사에서 복원한다.
    fn resolve_image_url_for_key(&self, key: &str) -> Option<String> {
        for msg in &self.messages {
            for img in &msg.generated_images {
                if !img.url.is_empty() && markdown_view::generated_image_cache_key(&img.url) == key
                {
                    return Some(img.url.clone());
                }
            }
            for att in &msg.attachment_items {
                if !att.url.is_empty() && markdown_view::turn_attachment_cache_key(&att.url) == key
                {
                    return Some(att.url.clone());
                }
            }
        }
        if let Some(item) = self
            .library_items
            .iter()
            .find(|it| it.id == key && !it.url.is_empty())
        {
            return Some(item.url.clone());
        }
        if let Some(url) = key
            .strip_prefix("gen_img:")
            .or_else(|| key.strip_prefix("turn_att:"))
            && !url.trim().is_empty()
        {
            return Some(url.to_string());
        }
        None
    }

    fn record_failed_image_key(&mut self, key: String) {
        if self.failed_image_keys.contains(&key) {
            if let Some(pos) = self.failed_image_order.iter().position(|k| k == &key) {
                self.failed_image_order.remove(pos);
            }
            self.failed_image_order.push_back(key);
            return;
        }
        self.failed_image_keys.insert(key.clone());
        self.failed_image_order.push_back(key);
        while self.failed_image_order.len() > MAX_FAILED_IMAGE_KEYS {
            if let Some(oldest) = self.failed_image_order.pop_front() {
                self.failed_image_keys.remove(&oldest);
            }
        }
    }

    fn remove_failed_image_key(&mut self, key: &str) {
        if self.failed_image_keys.remove(key)
            && let Some(pos) = self.failed_image_order.iter().position(|k| k == key)
        {
            self.failed_image_order.remove(pos);
        }
    }

    /// 이미지 캐시 크기(최대 96개 · 96MiB)를 LRU로 제한하되 활성 대화 이미지 키를 우선 보존한다.
    fn cache_library_image(&mut self, key: String, bytes_len: usize, handle: image::Handle) {
        self.cache_library_image_with_limits(
            key,
            bytes_len,
            handle,
            MAX_IMAGE_CACHE_ENTRIES,
            MAX_IMAGE_CACHE_BYTES,
        );
    }

    fn cache_library_image_with_limits(
        &mut self,
        key: String,
        bytes_len: usize,
        handle: image::Handle,
        max_entries: usize,
        max_bytes: usize,
    ) {
        if let Some(pos) = self.library_image_order.iter().position(|k| k == &key) {
            self.library_image_order.remove(pos);
        }
        if let Some(old_size) = self.library_image_sizes.remove(&key) {
            self.library_image_bytes = self.library_image_bytes.saturating_sub(old_size);
        }
        self.library_image_cache.insert(key.clone(), handle);
        self.library_image_sizes.insert(key.clone(), bytes_len);
        self.library_image_bytes = self.library_image_bytes.saturating_add(bytes_len);
        self.library_image_order.push_back(key);

        let needs_eviction = self.library_image_order.len() > max_entries
            || (self.library_image_bytes > max_bytes && self.library_image_order.len() > 1);
        if !needs_eviction {
            return;
        }

        let protected = self.active_chat_image_keys();
        while self.library_image_order.len() > max_entries
            || (self.library_image_bytes > max_bytes && self.library_image_order.len() > 1)
        {
            let searchable = self.library_image_order.len().saturating_sub(1);
            let evict_pos = self
                .library_image_order
                .iter()
                .enumerate()
                .take(searchable)
                .find(|(_, k)| !protected.contains(*k))
                .map(|(i, _)| i)
                .unwrap_or(0);
            if let Some(evicted) = self.library_image_order.remove(evict_pos) {
                self.library_image_cache.remove(&evicted);
                if let Some(sz) = self.library_image_sizes.remove(&evicted) {
                    self.library_image_bytes = self.library_image_bytes.saturating_sub(sz);
                }
            } else {
                break;
            }
        }
    }

    fn flush_dirty_stream_markdown(&mut self) {
        if self.stream_markdown_dirty {
            if let Some(last) = self.messages.last_mut()
                && last.role == Role::Model
            {
                last.markdown = markdown_view::ParsedMarkdown::parse(&last.raw_text);
            }
            self.stream_markdown_dirty = false;
        }
    }

    fn apply_chunk(&mut self, ch: &ChatStreamChunk, is_done: bool) {
        if !ch.conversation_id.is_empty() {
            self.streaming_conv_id = ch.conversation_id.clone();
            if !self.temporary_chat {
                self.active_conv_id = Some(ch.conversation_id.clone());
            }
        }
        if !ch.request_id.is_empty() {
            self.streaming_req_id = ch.request_id.clone();
            if is_done {
                self.parent_request_id = ch.request_id.clone();
            }
        }
        if !ch.response_id.is_empty() && is_done {
            self.parent_response_id = ch.response_id.clone();
        }
        if !ch.title.is_empty() {
            self.active_title = ch.title.clone();
        }

        if let Some(last) = self.messages.last_mut()
            && last.role == Role::Model
        {
            let now = Instant::now();
            let can_reparse = is_done
                || self
                    .last_stream_reparse
                    .is_none_or(|prev| now.duration_since(prev) >= STREAM_REPARSE_INTERVAL);

            if self.stream_markdown_dirty && can_reparse {
                last.append_raw_text(&ch.delta, &ch.text);
                last.markdown = markdown_view::ParsedMarkdown::parse(&last.raw_text);
                self.stream_markdown_dirty = false;
                self.last_stream_reparse = Some(Instant::now());
            } else if self.stream_markdown_dirty {
                last.append_raw_text(&ch.delta, &ch.text);
            } else {
                let deferred = last.push_delta(&ch.delta, &ch.text, !can_reparse);
                if deferred {
                    self.stream_markdown_dirty = true;
                } else if can_reparse && (!ch.delta.is_empty() || !ch.text.is_empty()) {
                    self.last_stream_reparse = Some(Instant::now());
                }
            }
            if !ch.thoughts.is_empty() {
                last.thoughts = ch.thoughts.clone();
            } else if !ch.thoughts_delta.is_empty() {
                last.thoughts.push_str(&ch.thoughts_delta);
            }
            if !ch.model.is_empty() {
                last.model_name = ch.model.clone();
            }
            if !ch.model_display_name.is_empty() {
                last.model_display_name = ch.model_display_name.clone();
            }
            if ch.memory_saved {
                last.memory_saved = true;
            }
            if !ch.segment_breaks.is_empty() {
                last.segment_breaks = ch.segment_breaks.clone();
            }
            if !ch.collapsed_browsers.is_empty() {
                last.collapsed_browsers = ch.collapsed_browsers.clone();
            }
            if !ch.request_id.is_empty() {
                last.request_id = ch.request_id.clone();
            }
            if !ch.response_id.is_empty() {
                last.response_id = ch.response_id.clone();
            }
            if !ch.target_device_name.is_empty() {
                last.target_device_name = ch.target_device_name.clone();
            }
            if !ch.status_text.is_empty() {
                last.status_text = ch.status_text.clone();
            }
            if !ch.artifacts.is_empty() {
                last.set_artifacts(ch.artifacts.clone());
            }
            if ch.follow_up.is_some() {
                last.follow_up = ch.follow_up.clone();
            }
            if ch.elicitations.is_some() {
                last.elicitations = ch.elicitations.clone();
            }
            if is_done || !ch.action_cards.is_empty() {
                let mut next_cards = ch.action_cards.clone();
                for card in &mut next_cards {
                    if card.id.is_empty() {
                        continue;
                    }
                    if let Some(prev) = last.action_cards.iter().find(|c| c.id == card.id) {
                        if card.url.is_empty() && !prev.url.is_empty() {
                            card.url = prev.url.clone();
                        }
                        if card.title.is_empty() && !prev.title.is_empty() {
                            card.title = prev.title.clone();
                        }
                        if card.description.is_empty() && !prev.description.is_empty() {
                            card.description = prev.description.clone();
                        }
                        if card.details_label.is_empty() && !prev.details_label.is_empty() {
                            card.details_label = prev.details_label.clone();
                        }
                        if card.details_body.is_empty() && !prev.details_body.is_empty() {
                            card.details_body = prev.details_body.clone();
                        }
                        if card.allow_label.is_empty() && !prev.allow_label.is_empty() {
                            card.allow_label = prev.allow_label.clone();
                        }
                        if card.allow_reply.is_empty() && !prev.allow_reply.is_empty() {
                            card.allow_reply = prev.allow_reply.clone();
                        }
                        if card.cancel_label.is_empty() && !prev.cancel_label.is_empty() {
                            card.cancel_label = prev.cancel_label.clone();
                        }
                        if card.cancel_reply.is_empty() && !prev.cancel_reply.is_empty() {
                            card.cancel_reply = prev.cancel_reply.clone();
                        }
                    }
                }
                last.action_cards = next_cards;
            }
            if is_done || ch.has_task_state {
                last.awaiting_input = ch.awaiting_input;
            }
            if is_done && ch.aborted {
                last.aborted = true;
                for sub in &mut last.subagents {
                    sub.stop_with_parent();
                }
            }
            for act in &ch.tool_activities {
                let exists = last.tool_activities.iter_mut().find(|existing| {
                    (!act.id.is_empty() && existing.id == act.id)
                        || (act.id.is_empty()
                            && existing.name == act.name
                            && existing.explanation == act.explanation)
                });
                if let Some(existing) = exists {
                    *existing = act.clone();
                } else {
                    last.tool_activities.push(act.clone());
                }
            }
            if !ch.subagents.is_empty() {
                merge_subagents(&mut last.subagents, &ch.subagents);
            }
            if is_done && let Some(question) = &ch.ask_question {
                last.set_ask_question(question);
            }
        }
        if !ch.subagents.is_empty() {
            self.prune_subagent_conversations(&ch.subagents);
        }
    }

    fn prune_subagent_conversations(&mut self, subagents: &[SubagentActivity]) {
        if subagents.is_empty() || self.conversations.is_empty() {
            return;
        }
        let active_id = self.active_conv_id.as_deref();
        self.conversations.retain(|conv| {
            if active_id == Some(conv.conversation_id.as_str()) {
                return true;
            }
            !subagents.iter().any(|sub| {
                !sub.conversation_id.is_empty() && sub.conversation_id == conv.conversation_id
            })
        });
    }

    fn view(&self, _window: window::Id) -> Element<'_, Message> {
        // sidebar_slot(child 0)과 view_main(child 1), 그리고 최상위 Stack의 base(child 0) 위치를
        // 항상 고정해 사이드바 토글·모달/메뉴 열닫기 시 CHAT_SCROLL_ID 오프셋이 초기화되지 않게 한다.
        let sidebar_slot: Element<'_, Message> = if self.sidebar_open {
            let border_subtle = self.palette.border_subtle;
            let accent = self.palette.accent;
            let bg_sidebar = self.palette.bg_sidebar;
            let bg_canvas = self.palette.bg_canvas;
            let active_line = self.sidebar_resizing || self.sidebar_resize_hovered;
            let line_color = if active_line { accent } else { border_subtle };
            let line_width = if active_line { 2.0 } else { 1.0 };
            let right_pad = if active_line { 2.0 } else { 3.0 };

            // 평소에는 1px 구분선으로 보이되 6px 히트 영역을 확보해 드래그로 사이드바 폭을 조절할 수 있게 한다.
            let handle_visual = row![
                container(space::vertical().height(Fill))
                    .width(Length::Fixed(2.0))
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_sidebar)),
                        ..container::Style::default()
                    }),
                container(space::vertical().height(Fill))
                    .width(Length::Fixed(line_width))
                    .style(move |_| container::Style {
                        background: Some(Background::Color(line_color)),
                        ..container::Style::default()
                    }),
                container(space::vertical().height(Fill))
                    .width(Length::Fixed(right_pad))
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_canvas)),
                        ..container::Style::default()
                    }),
            ]
            .width(Length::Fixed(6.0))
            .height(Fill);

            let resize_handle = mouse_area(handle_visual)
                .on_press(Message::StartSidebarResize)
                .on_double_click(Message::ResetSidebarWidth)
                .on_enter(Message::SidebarResizeHover(true))
                .on_exit(Message::SidebarResizeHover(false))
                .interaction(mouse::Interaction::ResizingHorizontally);

            row![self.view_sidebar(), resize_handle]
                .height(Fill)
                .into()
        } else {
            space::horizontal()
                .width(Length::Fixed(0.0))
                .height(Length::Fixed(0.0))
                .into()
        };
        let root_row = row![sidebar_slot, self.view_main()].width(Fill).height(Fill);

        let bg_canvas = self.palette.bg_canvas;
        let base: Element<'_, Message> = container(root_row)
            .width(Fill)
            .height(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_canvas)),
                ..container::Style::default()
            })
            .into();

        let mut root_stack = stack![base].width(Fill).height(Fill);
        if let Some(debug_idx) = self.debug_info_msg_idx {
            root_stack = root_stack.push(self.view_debug_info_modal(debug_idx));
        } else if let Some(preview) = &self.canvas_preview {
            root_stack = root_stack.push(self.view_canvas_preview_modal(preview));
        } else if self.search_modal_open {
            root_stack = root_stack.push(self.view_search_modal());
        } else if self.settings_modal_open {
            root_stack = root_stack.push(self.view_settings_modal());
        } else if self.settings_menu_open {
            root_stack = root_stack.push(self.view_settings_popover_overlay());
        } else if self.header_conv_menu_open {
            root_stack = root_stack.push(self.view_header_conv_menu_overlay());
        } else if self.more_menu_open {
            root_stack = root_stack.push(self.view_more_popover_overlay());
        } else if self.filter_menu_open {
            root_stack = root_stack.push(self.view_filter_popover_overlay());
        } else if self.conv_menu_target.is_some() {
            root_stack = root_stack.push(self.view_conv_menu_popover_overlay());
        }
        if let Some(prompt) = self.computer_use.prompt {
            root_stack = root_stack.push(self.view_computer_use_prompt(prompt));
        }
        root_stack.into()
    }
}

pub(crate) fn card_style(bg: Color, border_col: Color) -> container::Style {
    container::Style {
        background: Some(Background::Color(bg)),
        border: Border {
            radius: 16.0.into(),
            width: 1.0,
            color: border_subtle_or(border_col),
        },
        ..container::Style::default()
    }
}

pub(crate) fn border_subtle_or(c: Color) -> Color {
    c
}

/// 사이드바 폭을 최소·최대 한계 및 현재 창 폭의 본문 확보 여백에 맞춰 클램프한다.
fn clamp_sidebar_width(desired: f32, window_width: f32) -> f32 {
    let max_w = if window_width > 0.0 {
        (window_width - SIDEBAR_MAIN_MIN_RESERVE).clamp(SIDEBAR_MIN_WIDTH, SIDEBAR_MAX_WIDTH)
    } else {
        SIDEBAR_MAX_WIDTH
    };
    desired.round().clamp(SIDEBAR_MIN_WIDTH, max_w)
}

/// 현재 사이드바 폭에 비례해 단일 줄 말줄임 허용 단위(ASCII=1, 비ASCII=2)를 계산한다.
pub(crate) fn sidebar_text_units(sidebar_width: f32, base_units: usize) -> usize {
    let delta_px = sidebar_width - SIDEBAR_DEFAULT_WIDTH;
    ((base_units as f32) + delta_px / 7.5)
        .round()
        .clamp(12.0, 96.0) as usize
}

/// 사이드바 대화 제목을 단일 줄 표시 폭에 맞게 말줄임(`…`) 처리한다.
pub(crate) fn truncate_single_line(s: &str, max_units: usize) -> String {
    let single = s.replace(['\n', '\r'], " ");
    let mut units = 0usize;
    let mut out = String::new();
    for ch in single.chars() {
        let w = if ch.is_ascii() { 1 } else { 2 };
        if units + w > max_units {
            out.push('…');
            return out;
        }
        out.push(ch);
        units += w;
    }
    out
}

pub(crate) fn ghost_btn_style(
    status: button::Status,
    hover_bg: Color,
    fg: Color,
    radius: f32,
) -> button::Style {
    button::Style {
        background: if matches!(status, button::Status::Hovered) {
            Some(Background::Color(hover_bg))
        } else {
            None
        },
        text_color: fg,
        border: Border {
            radius: radius.into(),
            ..Border::default()
        },
        ..button::Style::default()
    }
}

/// 입력창 끝부분에 `@검색어`가 입력 중이면 해당 검색어를 추출한다.
fn extract_mention_query(text: &str) -> Option<String> {
    let trimmed = text.trim_end_matches('\n');
    let last_token = trimmed.rsplit([' ', '\n', '\t']).next()?;
    let rest = last_token.strip_prefix('@')?;
    if rest.chars().count() <= 24 {
        Some(rest.to_string())
    } else {
        None
    }
}

/// 입력창에서 `@query` 토큰만 `@{name}`으로 치환하고 뒤쪽 기존 텍스트는 그대로 보존한다.
fn replace_mention_token(current: &str, name: &str, query: Option<&str>) -> String {
    let at_idx = query
        .and_then(|q| {
            let needle = format!("@{q}");
            current.rfind(&needle)
        })
        .or_else(|| current.rfind('@'));

    if let Some(idx) = at_idx {
        let prefix = &current[..idx];
        let after_at = &current[idx + 1..];
        let token_len = after_at
            .find([' ', '\n', '\t'])
            .unwrap_or(after_at.len());
        let tail = &after_at[token_len..];
        if tail.trim_end_matches('\n').is_empty() {
            format!("{prefix}@{name} ")
        } else {
            format!("{prefix}@{name}{tail}")
        }
    } else {
        let base = current.trim_end_matches('\n');
        format!("{base}@{name} ")
    }
}

/// 허용된 외부 링크 스킴(`http://`, `https://`)인지 검증한다.
fn is_safe_external_url(url: &str) -> bool {
    let trimmed = url.trim();
    let lower = trimmed.to_ascii_lowercase();
    (lower.starts_with("https://") || lower.starts_with("http://"))
        && !trimmed.chars().any(|c| c.is_control() || c.is_whitespace())
}

/// `xdg-open`을 stdio 분리 상태로 실행하고 백그라운드 스레드에서 회수해 `<defunct>` 좀비 프로세스를 방지한다.
fn spawn_xdg_open(target: impl AsRef<std::ffi::OsStr>) -> Result<(), String> {
    let mut child = std::process::Command::new("xdg-open")
        .arg(target)
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::null())
        .stderr(std::process::Stdio::null())
        .spawn()
        .map_err(|e| e.to_string())?;
    let _ = std::thread::Builder::new()
        .name("xdg-open-reaper".into())
        .spawn(move || {
            let _ = child.wait();
        });
    Ok(())
}

/// 마크다운·버튼에서 호출하는 외부 URL을 스킴 검증 후 `xdg-open`으로 연다.
fn open_safe_external_url(url: &str) -> bool {
    let trimmed = url.trim();
    if !is_safe_external_url(trimmed) {
        return false;
    }
    spawn_xdg_open(trimmed).is_ok()
}

/// 유닉스 초 단위 초기화 시각을 현재 UI 로케일에 맞게 사람이 읽기 쉬운 문구로 변환한다.
pub(crate) fn format_reset_time(reset_unix: i64, loc: Locale) -> String {
    if reset_unix <= 0 {
        return t(loc, "주기적 자동 초기화").to_string();
    }
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0);
    let diff = reset_unix - now;
    if diff <= 0 {
        return t(loc, "곧 초기화됨").to_string();
    }
    let hours = diff / 3600;
    let mins = (diff % 3600) / 60;
    match loc {
        Locale::Ko => {
            if hours >= 24 {
                let days = hours / 24;
                let rem_h = hours % 24;
                format!("약 {days}일 {rem_h}시간 후 초기화")
            } else if hours > 0 {
                format!("약 {hours}시간 {mins}분 후 초기화")
            } else {
                format!("약 {}분 후 초기화", mins.max(1))
            }
        }
        Locale::En => {
            if hours >= 24 {
                let days = hours / 24;
                let rem_h = hours % 24;
                format!("Resets in about {days}d {rem_h}h")
            } else if hours > 0 {
                format!("Resets in about {hours}h {mins}m")
            } else {
                format!("Resets in about {}m", mins.max(1))
            }
        }
        Locale::Ja => {
            if hours >= 24 {
                let days = hours / 24;
                let rem_h = hours % 24;
                format!("約 {days}日 {rem_h}時間後にリセット")
            } else if hours > 0 {
                format!("約 {hours}時間 {mins}分後にリセット")
            } else {
                format!("約 {}分後にリセット", mins.max(1))
            }
        }
        Locale::Zh => {
            if hours >= 24 {
                let days = hours / 24;
                let rem_h = hours % 24;
                format!("约 {days} 天 {rem_h} 小时后重置")
            } else if hours > 0 {
                format!("约 {hours} 小时 {mins} 分钟后重置")
            } else {
                format!("约 {} 分钟后重置", mins.max(1))
            }
        }
    }
}

/// 첨부 메타데이터가 이미지 형식인지 판별한다.
pub(crate) fn is_attachment_image(att: &TurnAttachment) -> bool {
    if att.mime_type.to_ascii_lowercase().starts_with("image/") {
        return true;
    }
    if att.width > 0 && att.height > 0 {
        return true;
    }
    let lower_name = att.name.to_ascii_lowercase();
    lower_name.ends_with(".png")
        || lower_name.ends_with(".jpg")
        || lower_name.ends_with(".jpeg")
        || lower_name.ends_with(".webp")
        || lower_name.ends_with(".gif")
        || att.url.contains("lh3.googleusercontent.com/")
}

/// Canvas 아티팩트가 브라우저에서 바로 실행 가능한 HTML 문서인지 판별한다.
pub(crate) fn is_html_artifact(art: &TurnArtifact) -> bool {
    let lang = art.language.trim();
    if lang.eq_ignore_ascii_case("html") || lang.eq_ignore_ascii_case("htm") {
        return true;
    }
    let trimmed = art.content.trim_start().as_bytes();
    trimmed
        .get(..14)
        .is_some_and(|h| h.eq_ignore_ascii_case(b"<!doctype html"))
        || trimmed
            .get(..5)
            .is_some_and(|h| h.eq_ignore_ascii_case(b"<html"))
}

/// UI 요소 벡터를 지정한 최대 개수의 행 묶음으로 분할한다.
pub(crate) fn chunk_elements<'a>(items: Vec<Element<'a, Message>>, per_row: usize) -> Vec<Vec<Element<'a, Message>>> {
    let per_row = per_row.max(1);
    let mut rows = Vec::new();
    let mut cur = Vec::with_capacity(per_row);
    for item in items {
        cur.push(item);
        if cur.len() == per_row {
            rows.push(std::mem::replace(&mut cur, Vec::with_capacity(per_row)));
        }
    }
    if !cur.is_empty() {
        rows.push(cur);
    }
    rows
}

fn resolve_canvas_temp_dir_from(
    runtime_dir: Option<&str>,
    cache_home: Option<&str>,
    temp_dir: &std::path::Path,
    uid: u32,
) -> PathBuf {
    if let Some(dir) = runtime_dir.filter(|s| !s.is_empty()) {
        return PathBuf::from(dir).join("gemini-ui-canvas");
    }
    if let Some(dir) = cache_home.filter(|s| !s.is_empty()) {
        return PathBuf::from(dir).join("gemini-ui-canvas");
    }
    temp_dir
        .join(format!("gemini-ui-{uid}"))
        .join("gemini-ui-canvas")
}

fn ensure_private_canvas_dir(dir: &std::path::Path) -> Result<(), String> {
    use std::fs;
    #[cfg(unix)]
    use std::os::unix::fs::{MetadataExt, PermissionsExt};

    if let Some(parent) = dir.parent()
        && parent
            .file_name()
            .and_then(|n| n.to_str())
            .is_some_and(|n| n.starts_with("gemini-ui-"))
    {
        fs::create_dir_all(parent).map_err(|e| e.to_string())?;
        #[cfg(unix)]
        {
            let pmeta = fs::symlink_metadata(parent).map_err(|e| e.to_string())?;
            if pmeta.file_type().is_symlink() || !pmeta.is_dir() {
                return Err("Canvas 임시 상위 경로가 안전한 디렉터리가 아닙니다".into());
            }
            if pmeta.uid() != capture::current_uid() {
                return Err("Canvas 임시 상위 디렉터리 소유자가 현재 사용자와 다릅니다".into());
            }
            fs::set_permissions(parent, fs::Permissions::from_mode(0o700))
                .map_err(|e| e.to_string())?;
        }
    }

    fs::create_dir_all(dir).map_err(|e| e.to_string())?;
    let meta = fs::symlink_metadata(dir).map_err(|e| e.to_string())?;
    if meta.file_type().is_symlink() || !meta.is_dir() {
        return Err("Canvas 임시 경로가 안전한 디렉터리가 아닙니다".into());
    }
    #[cfg(unix)]
    {
        if meta.uid() != capture::current_uid() {
            return Err("Canvas 임시 디렉터리 소유자가 현재 사용자와 다릅니다".into());
        }
        fs::set_permissions(dir, fs::Permissions::from_mode(0o700))
            .map_err(|e| e.to_string())?;
    }
    Ok(())
}

fn write_canvas_html_file(
    dir: &std::path::Path,
    title: &str,
    content: &str,
) -> Result<PathBuf, String> {
    use std::fs;
    use std::io::Write;
    #[cfg(unix)]
    use std::os::unix::fs::{OpenOptionsExt, PermissionsExt};

    ensure_private_canvas_dir(dir)?;

    // 24시간 이상 지난 이전 임시 HTML 파일 자동 정리
    if let Ok(entries) = fs::read_dir(dir) {
        let now = std::time::SystemTime::now();
        for entry in entries.flatten() {
            let p = entry.path();
            if p.extension().and_then(|e| e.to_str()) == Some("html")
                && let Ok(meta) = entry.metadata()
                && let Ok(modified) = meta.modified()
                && now
                    .duration_since(modified)
                    .map(|d| d.as_secs() > 86_400)
                    .unwrap_or(false)
            {
                let _ = fs::remove_file(p);
            }
        }
    }

    let slug: String = title
        .chars()
        .map(|c| if c.is_ascii_alphanumeric() { c } else { '_' })
        .take(36)
        .collect();
    let safe_slug = if slug.trim_matches('_').is_empty() {
        "canvas".to_string()
    } else {
        slug
    };
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let path = dir.join(format!("{safe_slug}_{}_{nanos}.html", std::process::id()));

    let mut opts = fs::OpenOptions::new();
    opts.create(true).write(true).truncate(true);
    #[cfg(unix)]
    opts.mode(0o600);
    let mut file = opts.open(&path).map_err(|e| e.to_string())?;
    file.write_all(content.as_bytes())
        .map_err(|e| e.to_string())?;
    #[cfg(unix)]
    let _ = fs::set_permissions(&path, fs::Permissions::from_mode(0o600));
    Ok(path)
}

/// Canvas HTML 아티팩트를 사용자 전용 임시 디렉터리에 저장하고 기본 브라우저로 연다.
fn write_and_open_canvas_html(title: &str, content: &str) -> Result<PathBuf, String> {
    let runtime_dir = std::env::var("XDG_RUNTIME_DIR").ok();
    let cache_home = std::env::var("XDG_CACHE_HOME").ok();
    let dir = resolve_canvas_temp_dir_from(
        runtime_dir.as_deref(),
        cache_home.as_deref(),
        &std::env::temp_dir(),
        capture::current_uid(),
    );
    let path = write_canvas_html_file(&dir, title, content)?;
    spawn_xdg_open(&path)?;
    Ok(path)
}

/// 시스템 로컬 타임존 UTC 오프셋(초)을 부팅 시 1회 조회한다.
fn detect_local_tz_offset_secs() -> i64 {
    std::process::Command::new("date")
        .arg("+%z")
        .output()
        .ok()
        .and_then(|out| String::from_utf8(out.stdout).ok())
        .and_then(|s| parse_tz_offset_hhmm(s.trim()))
        .unwrap_or(0)
}

fn parse_tz_offset_hhmm(s: &str) -> Option<i64> {
    if !s.is_ascii() || s.len() != 5 {
        return None;
    }
    let sign = match s.as_bytes()[0] {
        b'+' => 1i64,
        b'-' => -1i64,
        _ => return None,
    };
    let hours: i64 = s[1..3].parse().ok()?;
    let mins: i64 = s[3..5].parse().ok()?;
    if hours > 14 || mins >= 60 {
        return None;
    }
    Some(sign * (hours * 3600 + mins * 60))
}

pub(crate) fn local_day_number(unix_secs: i64, tz_offset_secs: i64) -> i64 {
    (unix_secs + tz_offset_secs).div_euclid(86_400)
}

/// 유닉스 일수(1970-01-01 = 0)를 그레고리력 `(년, 월, 일)`로 변환한다 (Howard Hinnant 알고리즘).
fn civil_from_days(days: i64) -> (i64, u32, u32) {
    let z = days + 719_468;
    let era = z.div_euclid(146_097);
    let doe = (z - era * 146_097) as u64;
    let yoe = (doe - doe / 1_460 + doe / 36_524 - doe / 146_096) / 365;
    let y = yoe as i64 + era * 400;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let d = (doy - (153 * mp + 2) / 5 + 1) as u32;
    let m = (if mp < 10 { mp + 3 } else { mp - 9 }) as u32;
    let year = y + i64::from(m <= 2);
    (year, m, d)
}

/// 대화 턴 타임스탬프를 현재 로케일·로컬 시간대 기준의 날짜/시각 라벨로 변환한다.
pub(crate) fn format_turn_timestamp(unix_secs: i64, tz_offset_secs: i64, loc: Locale) -> String {
    let local = unix_secs + tz_offset_secs;
    let day = local.div_euclid(86_400);
    let sec_of_day = local.rem_euclid(86_400);
    let hour24 = (sec_of_day / 3600) as u32;
    let minute = ((sec_of_day % 3600) / 60) as u32;
    let (year, month, dom) = civil_from_days(day);

    let now_unix = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(unix_secs);
    let today_day = local_day_number(now_unix, tz_offset_secs);
    let (now_year, _, _) = civil_from_days(today_day);

    match loc {
        Locale::En => {
            const MONTHS: [&str; 12] = [
                "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec",
            ];
            let (ampm, h12) = if hour24 == 0 {
                ("AM", 12)
            } else if hour24 < 12 {
                ("AM", hour24)
            } else if hour24 == 12 {
                ("PM", 12)
            } else {
                ("PM", hour24 - 12)
            };
            let date_part = if day == today_day {
                "Today".to_string()
            } else if day + 1 == today_day {
                "Yesterday".to_string()
            } else {
                let mon = MONTHS[(month.saturating_sub(1) as usize).min(11)];
                if year == now_year {
                    format!("{mon} {dom}")
                } else {
                    format!("{mon} {dom}, {year}")
                }
            };
            format!("{date_part} · {h12}:{minute:02} {ampm}")
        }
        Locale::Ko => {
            let (ampm, h12) = if hour24 == 0 {
                ("오전", 12)
            } else if hour24 < 12 {
                ("오전", hour24)
            } else if hour24 == 12 {
                ("오후", 12)
            } else {
                ("오후", hour24 - 12)
            };
            let date_part = if day == today_day {
                "오늘".to_string()
            } else if day + 1 == today_day {
                "어제".to_string()
            } else if year == now_year {
                format!("{month}월 {dom}일")
            } else {
                format!("{year}년 {month}월 {dom}일")
            };
            format!("{date_part} · {ampm} {h12}:{minute:02}")
        }
        Locale::Ja => {
            let (ampm, h12) = if hour24 == 0 {
                ("午前", 12)
            } else if hour24 < 12 {
                ("午前", hour24)
            } else if hour24 == 12 {
                ("午後", 12)
            } else {
                ("午後", hour24 - 12)
            };
            let date_part = if day == today_day {
                "今日".to_string()
            } else if day + 1 == today_day {
                "昨日".to_string()
            } else if year == now_year {
                format!("{month}月{dom}日")
            } else {
                format!("{year}年{month}月{dom}日")
            };
            format!("{date_part} · {ampm} {h12}:{minute:02}")
        }
        Locale::Zh => {
            let (ampm, h12) = if hour24 == 0 {
                ("上午", 12)
            } else if hour24 < 12 {
                ("上午", hour24)
            } else if hour24 == 12 {
                ("下午", 12)
            } else {
                ("下午", hour24 - 12)
            };
            let date_part = if day == today_day {
                "今天".to_string()
            } else if day + 1 == today_day {
                "昨天".to_string()
            } else if year == now_year {
                format!("{month}月{dom}日")
            } else {
                format!("{year}年{month}月{dom}日")
            };
            format!("{date_part} · {ampm} {h12}:{minute:02}")
        }
    }
}

/// Omarchy 테마 변경 파일(generation)을 3초 간격으로 감시해 실제 변경 시에만 이벤트를 방출한다.
fn watch_omarchy_theme() -> impl iced::futures::Stream<Item = String> {
    iced::stream::channel(
        4,
        |mut tx: iced::futures::channel::mpsc::Sender<String>| async move {
            let mut last = AppTheme::current_omarchy_generation();
            loop {
                tokio::time::sleep(Duration::from_secs(3)).await;
                let cur = AppTheme::current_omarchy_generation();
                if cur != last {
                    last = cur.clone();
                    if let Some(generation) = cur
                        && let Err(err) = tx.try_send(generation)
                        && err.is_disconnected()
                    {
                        break;
                    }
                }
            }
        },
    )
}

const AUTO_REFRESH_COOLDOWN: Duration = Duration::from_millis(800);

impl App {
    fn can_paste_clipboard_image_globally(&self) -> bool {
        matches!(
            self.active_section,
            ActiveSection::Chat | ActiveSection::Gem(_)
        ) && !self.search_modal_open
            && !self.settings_modal_open
            && !self.notebook_editor_open
            && self.canvas_preview.is_none()
            && self.debug_info_msg_idx.is_none()
            && self.renaming_conv_id.is_none()
    }
}

fn is_refresh_shortcut(key: &keyboard::Key, modifiers: keyboard::Modifiers) -> bool {
    if modifiers.control() {
        matches!(key, keyboard::Key::Character(ch) if matches!(ch.as_str(), "r" | "R"))
    } else {
        matches!(key, keyboard::Key::Named(keyboard::key::Named::F5))
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum AutoRefreshDecision {
    Ignore,
    RefreshNow,
    DeferUntilIdle,
    DeferFor(Duration),
}

#[allow(clippy::too_many_arguments)]
fn decide_auto_refresh_conversation(
    active_conv_id: Option<&str>,
    event_session_id: &str,
    in_chat_section: bool,
    is_streaming: bool,
    refreshing_in_flight: bool,
    last_refresh: Option<Instant>,
    now: Instant,
    cooldown: Duration,
) -> AutoRefreshDecision {
    if !in_chat_section {
        return AutoRefreshDecision::Ignore;
    }
    let session_id = event_session_id.trim();
    if session_id.is_empty() || active_conv_id != Some(session_id) {
        return AutoRefreshDecision::Ignore;
    }
    if is_streaming || refreshing_in_flight {
        return AutoRefreshDecision::DeferUntilIdle;
    }
    if let Some(prev) = last_refresh {
        let elapsed = now.saturating_duration_since(prev);
        if elapsed < cooldown {
            return AutoRefreshDecision::DeferFor(cooldown.saturating_sub(elapsed));
        }
    }
    AutoRefreshDecision::RefreshNow
}

#[cfg(test)]
#[allow(clippy::too_many_arguments)]
fn should_auto_refresh_conversation(
    active_conv_id: Option<&str>,
    event_session_id: &str,
    in_chat_section: bool,
    is_streaming: bool,
    refreshing_in_flight: bool,
    last_refresh: Option<Instant>,
    now: Instant,
    cooldown: Duration,
) -> bool {
    matches!(
        decide_auto_refresh_conversation(
            active_conv_id,
            event_session_id,
            in_chat_section,
            is_streaming,
            refreshing_in_flight,
            last_refresh,
            now,
            cooldown,
        ),
        AutoRefreshDecision::RefreshNow
    )
}

fn usage_bucket_sort_key(b: &ipc::UsageBucket) -> i32 {
    if b.bucket_type > 0 {
        return b.bucket_type;
    }
    match b.label.trim() {
        "현재 사용량" | "Current usage" => 1,
        "주간 한도" | "Weekly limit" => 2,
        _ => i32::MAX,
    }
}

#[cfg(test)]
mod url_safety_tests {
    use super::{
        App, ChatMessage, ChatStreamChunk, ChatViewport, ComposerMode, FEATURE_MODE_CANVAS, FEATURE_MODE_DEEP_RESEARCH,
        FEATURE_MODE_FLASHCARDS, FEATURE_MODE_GUIDED_LEARNING, FEATURE_MODE_IMAGE, FEATURE_MODE_MUSIC,
        FEATURE_MODE_QUIZ, FEATURE_MODE_VIDEO, Locale,
        Message, RemoteEvent, SIDEBAR_DEFAULT_WIDTH,
        SIDEBAR_MAX_WIDTH, SIDEBAR_MIN_WIDTH, StreamEvent, UIPreferences, capture, civil_from_days,
        clamp_sidebar_width, format_turn_timestamp, ipc::ToolExecEvent, is_safe_external_url,
        parse_tz_offset_hhmm, sidebar_text_units,
    };

    fn dummy_chunk(delta: &str, text: &str) -> ChatStreamChunk {
        ChatStreamChunk {
            kind: String::new(),
            conversation_id: String::new(),
            request_id: String::new(),
            response_id: String::new(),
            text: text.to_string(),
            delta: delta.to_string(),
            thoughts: String::new(),
            thoughts_delta: String::new(),
            status_text: String::new(),
            tool_activities: Vec::new(),
            subagents: Vec::new(),
            artifacts: Vec::new(),
            follow_up: None,
            elicitations: None,
            action_cards: Vec::new(),
            awaiting_input: false,
            has_task_state: false,
            aborted: false,
            target_device_name: String::new(),
            title: String::new(),
            model: String::new(),
            model_display_name: String::new(),
            memory_saved: false,
            segment_breaks: Vec::new(),
            collapsed_browsers: Vec::new(),
            done: false,
            ask_question: None,
        }
    }

    #[test]
    fn 태스크_모드로_시작_설정은_켤_때와_새_채팅에만_적용된다() {
        let prefs = |on: bool| {
            Message::PreferencesLoaded(Ok(UIPreferences {
                start_in_task_mode: on,
                ..Default::default()
            }))
        };

        // 꺼져 있으면 예전 그대로: 채팅으로 켜지고, 새 채팅은 쓰던 모드를 따른다.
        let (mut app, _) = App::new(true);
        let _ = app.update(prefs(false));
        assert!(app.composer_mode == ComposerMode::Chat);
        let _ = app.update(Message::SetComposerMode(ComposerMode::Task));
        let _ = app.update(Message::NewChat);
        assert!(app.composer_mode == ComposerMode::Task);

        // 켜져 있으면 태스크로 켜진다. 기존 대화는 채팅으로 열고, 새 채팅은 다시 태스크다.
        let (mut app, _) = App::new(true);
        let _ = app.update(prefs(true));
        assert!(app.composer_mode == ComposerMode::Task);
        let _ = app.update(Message::SelectConversation("c_1".into(), "대화".into()));
        assert!(app.composer_mode == ComposerMode::Chat);
        let _ = app.update(Message::NewChat);
        assert!(app.composer_mode == ComposerMode::Task);

        // 직접 채팅으로 바꾼 뒤 데몬에 다시 붙어 설정을 또 읽어도 모드를 바꾸지 않는다.
        let _ = app.update(Message::SetComposerMode(ComposerMode::Chat));
        let _ = app.update(prefs(true));
        assert!(app.composer_mode == ComposerMode::Chat);

        // 설정이 늦게 도착했을 때 이미 연 대화는 건드리지 않는다.
        let (mut app, _) = App::new(true);
        let _ = app.update(Message::SelectConversation("c_1".into(), "대화".into()));
        let _ = app.update(prefs(true));
        assert!(app.composer_mode == ComposerMode::Chat);

        // 설정 화면에서 켜면 비어 있는 새 채팅에는 바로 적용된다.
        let (mut app, _) = App::new(true);
        let _ = app.update(Message::ToggleStartInTaskMode);
        assert!(app.start_in_task_mode && app.composer_mode == ComposerMode::Task);
    }

    #[test]
    fn 다른_화면에서_보내는_부탁은_태스크로_나가지_않는다() {
        let sends: [fn(&mut App) -> Message; 5] = [
            |app| {
                app.image_prompt_draft = "고양이".into();
                Message::GenerateImagePrompt
            },
            |app| {
                app.video_prompt_draft = "바다".into();
                Message::GenerateVideoPrompt
            },
            |app| {
                app.import_memory_draft = "커피를 좋아함".into();
                Message::SubmitImportMemory
            },
            |_| Message::StartFeaturePrompt(FEATURE_MODE_CANVAS, "표 만들기".into()),
            |_| Message::StartBotPrompt("bot".into(), "안녕".into()),
        ];
        for (i, send) in sends.into_iter().enumerate() {
            let (mut app, _) = App::new(true);
            app.composer_mode = ComposerMode::Task;
            let msg = send(&mut app);
            let _ = app.update(msg);
            assert!(!app.messages.is_empty(), "{i}: 보내지 않았다");
            assert!(app.composer_mode == ComposerMode::Chat, "{i}: 태스크로 보냈다");
        }
    }

    #[test]
    fn v153_디버그모달_비디오포맷_노트북소스_모델표시명_동작() {
        let (mut app, _) = App::new(true);
        let mut m = ChatMessage::model("응답".into(), String::new(), "Gemini 3".into());
        m.model_display_name = "Gemini 3 Pro".into();
        m.memory_saved = true;
        assert_eq!(m.display_model_label(), "Gemini 3 Pro");
        app.messages.push(m);

        let _ = app.update(Message::OpenDebugInfo(0));
        assert_eq!(app.debug_info_msg_idx, Some(0));
        let _ = app.update(Message::CloseDebugInfo);
        assert!(app.debug_info_msg_idx.is_none());

        let _ = app.update(Message::SetVideoFormat("gif".into()));
        assert_eq!(app.video_format, "gif");

        let _ = app.update(Message::NotebookEmojiChanged("📚".into()));
        assert_eq!(app.editing_notebook.emoji, "📚");
        let _ = app.update(Message::NotebookUrlDraftChanged("https://example.com".into()));
        let _ = app.update(Message::AddNotebookUrlSource);
        assert!(app.editing_notebook.sources.contains(&"https://example.com".to_string()));
        assert!(app.notebook_url_draft.is_empty());
    }

    #[test]
    fn 가이드_학습과_캔버스만_같은_채팅에서_계속_켜져_있다() {
        for mode in [FEATURE_MODE_GUIDED_LEARNING, FEATURE_MODE_CANVAS] {
            let sent = || {
                let (mut app, _) = App::new(true);
                let _ = app.update(Message::SelectFeatureMode(mode));
                let _ = app.dispatch_prompt("첫 질문".into(), Vec::new());
                app
            };
            let mut app = sent();
            let _ = app.dispatch_prompt("둘째 질문".into(), Vec::new());
            assert_eq!(app.selected_feature_mode, mode);

            for leave in [
                Message::ClearFeatureMode,
                Message::NewChat,
                Message::SelectConversation("c_2".into(), "다른 대화".into()),
                Message::SetComposerMode(ComposerMode::Task),
            ] {
                let mut app = sent();
                let name = format!("{mode}: {leave:?}");
                let _ = app.update(leave);
                assert_eq!(app.selected_feature_mode, 0, "{name}");
            }

            // PC 작업에서 고르면 한 번만 쓴다.
            let (mut app, _) = App::new(true);
            app.composer_mode = ComposerMode::Task;
            let _ = app.update(Message::SelectFeatureMode(mode));
            let _ = app.dispatch_prompt("PC 작업".into(), Vec::new());
            assert_eq!(app.selected_feature_mode, 0, "{mode}: PC 작업");
        }

        for mode in [
            FEATURE_MODE_DEEP_RESEARCH,
            FEATURE_MODE_IMAGE,
            FEATURE_MODE_VIDEO,
            FEATURE_MODE_MUSIC,
            FEATURE_MODE_QUIZ,
            FEATURE_MODE_FLASHCARDS,
        ] {
            let (mut app, _) = App::new(true);
            let _ = app.update(Message::SelectFeatureMode(mode));
            let _ = app.dispatch_prompt("만들어 줘".into(), Vec::new());
            assert_eq!(app.selected_feature_mode, 0, "{mode}: 한 번만");
        }
    }

    #[test]
    fn 스트림_세대_번호_구_이벤트_차단() {
        let (mut app, _) = App::new(true);
        let _ = app.dispatch_prompt("첫 질문".into(), Vec::new());
        let first_seq = app.stream_seq;
        assert!(app.is_streaming);

        // 새 스트림으로 전환하거나 취소하면 세대 번호가 증가하고 이전 세대 이벤트는 무시된다.
        app.cancel_active_stream();
        assert_ne!(app.stream_seq, first_seq);
        assert!(!app.is_streaming);

        let _ = app.update(Message::StreamReceived(
            first_seq,
            StreamEvent::Chunk(Box::new(dummy_chunk("구 청크", ""))),
        ));
        let _ = app.update(Message::StreamReceived(
            first_seq,
            StreamEvent::Error("구 오류".into()),
        ));
        assert!(app.messages.last().unwrap().raw_text.is_empty());
        assert!(app.error_banner.is_none());

        // 새 스트림 시작 후에도 구 세대 이벤트는 차단되고 현재 세대 이벤트만 반영된다.
        let _ = app.dispatch_prompt("둘째 질문".into(), Vec::new());
        let second_seq = app.stream_seq;
        let _ = app.update(Message::StreamReceived(
            first_seq,
            StreamEvent::Done(Box::new(dummy_chunk("", "오염"))),
        ));
        assert!(app.is_streaming);
        assert!(app.messages.last().unwrap().raw_text.is_empty());

        let _ = app.update(Message::StreamReceived(
            second_seq,
            StreamEvent::Chunk(Box::new(dummy_chunk("정상 응답", ""))),
        ));
        assert_eq!(app.messages.last().unwrap().raw_text, "정상 응답");
    }

    #[test]
    fn 중지는_임시_대화에서도_받던_답을_서버에서_멈춘다() {
        for temporary in [false, true] {
            let (mut app, _) = App::new(true);
            app.temporary_chat = temporary;
            let receive = |app: &mut App| {
                let _ = app.dispatch_prompt("긴 작업".into(), Vec::new());
                // 새 질문의 번호를 받기 전에는 앞 답의 번호가 남아 있으면 안 된다.
                assert!(app.streaming_conv_id.is_empty() && app.streaming_req_id.is_empty());
                let mut ch = dummy_chunk("하는 중", "");
                ch.conversation_id = "c_live".into();
                ch.request_id = "r_live".into();
                let seq = app.stream_seq;
                let _ = app.update(Message::StreamReceived(seq, StreamEvent::Chunk(Box::new(ch))));
            };

            receive(&mut app);
            // 임시 대화는 이어 쓰거나 다시 불러오지 않도록 활성 대화로 삼지 않는다.
            assert_eq!(app.active_conv_id.is_none(), temporary);
            // 받는 동안 임시 대화 단추를 눌러도, 멈출 답이 임시 대화였는지는 바뀌지 않는다.
            app.temporary_chat = !temporary;
            assert_eq!(
                app.take_streaming_target(),
                Some(("c_live".into(), "r_live".into(), temporary))
            );
            app.temporary_chat = temporary;

            receive(&mut app);
            assert_eq!(app.update(Message::AbortStream).units(), 1, "멈춤 요청을 보낸다");
            assert!(!app.is_streaming && app.messages.last().unwrap().aborted);
            assert_eq!(app.update(Message::AbortStream).units(), 0, "두 번 보내지 않는다");
        }
    }

    #[test]
    fn 마크다운_dirty_쓰로틀_중_일반_델타_구_ast_미오염() {
        let (mut app, _) = App::new(true);
        app.messages
            .push(ChatMessage::model(String::new(), String::new(), String::new()));

        // 1) 미완성 코드 펜스 파싱 (last_stream_reparse 갱신)
        let ch1 = dummy_chunk("```rust\nlet a = 1;", "");
        app.apply_chunk(&ch1, false);
        assert!(!app.stream_markdown_dirty);
        assert_eq!(
            app.messages.last().unwrap().markdown.code_block_text(0, 0),
            Some("let a = 1;")
        );

        // 2) 80ms 이내 구조 변경 델타(코드 펜스 닫기) -> dirty 전환, 재파싱 지연
        app.last_stream_reparse = Some(std::time::Instant::now());
        let ch2 = dummy_chunk("\n```\n", "");
        app.apply_chunk(&ch2, false);
        assert!(app.stream_markdown_dirty);
        assert_eq!(
            app.messages.last().unwrap().markdown.code_block_text(0, 0),
            Some("let a = 1;")
        );

        // 3) 여전히 80ms 이내 일반 텍스트 델타 -> raw_text에만 누적되고 구 코드블록 AST는 오염되지 않아야 한다.
        app.last_stream_reparse = Some(std::time::Instant::now());
        let ch3 = dummy_chunk("펜스 바깥 문장", "");
        app.apply_chunk(&ch3, false);
        assert!(app.stream_markdown_dirty);
        assert_eq!(
            app.messages.last().unwrap().raw_text,
            "```rust\nlet a = 1;\n```\n펜스 바깥 문장"
        );
        assert_eq!(
            app.messages.last().unwrap().markdown.code_block_text(0, 0),
            Some("let a = 1;")
        );

        // 4) 완료 청크에서 dirty가 해소되며 전체가 정상 재파싱된다.
        let ch4 = dummy_chunk("", "");
        app.apply_chunk(&ch4, true);
        assert!(!app.stream_markdown_dirty);
        assert_eq!(
            app.messages.last().unwrap().markdown.code_block_text(0, 0),
            Some("let a = 1;\n")
        );
    }

    #[test]
    fn 원격_도구_로그_시간순_보존_및_현재_도구_인자_상태_정합성() {
        let (mut app, _) = App::new(true);
        for i in 1..=25 {
            let ev = ToolExecEvent {
                tool_name: format!("tool_{i}"),
                args_brief: format!("arg_{i}"),
                phase: "started".into(),
                ..ToolExecEvent::default()
            };
            let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(ev)));
        }
        assert_eq!(app.remote_status.recent_events.len(), 20);
        assert_eq!(app.remote_status.recent_events.first().unwrap().tool_name, "tool_6");
        assert_eq!(app.remote_status.recent_events.last().unwrap().tool_name, "tool_25");
        assert_eq!(app.remote_status.current_tool, "tool_25");
        assert_eq!(app.remote_status.current_tool_args, "arg_25");

        let done_ev = ToolExecEvent {
            tool_name: "tool_25".into(),
            phase: "turn_completed".into(),
            ..ToolExecEvent::default()
        };
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(done_ev)));
        assert!(app.remote_status.current_tool.is_empty());
        assert!(app.remote_status.current_tool_args.is_empty());
        assert_eq!(app.remote_status.recent_events.len(), 20);
        assert_eq!(app.remote_status.recent_events.first().unwrap().tool_name, "tool_7");
        assert_eq!(app.remote_status.recent_events.last().unwrap().phase, "turn_completed");
    }

    #[test]
    fn 첨부_삭제_및_스트림_종료시_임시_미디어만_안전_삭제() {
        let (mut app, _) = App::new(true);
        let media_dir = capture::media_temp_dir();
        std::fs::create_dir_all(&media_dir).expect("임시 미디어 디렉터리 준비");

        let pid = std::process::id();
        let temp_remove = media_dir.join(format!("gemini-screen-uitest-rm-{pid}.png"));
        let temp_done = media_dir.join(format!("gemini-voice-uitest-done-{pid}.wav"));
        let user_keep = std::env::temp_dir().join(format!("gemini-user-keep-{pid}.png"));

        std::fs::write(&temp_remove, b"tmp1").unwrap();
        std::fs::write(&temp_done, b"tmp2").unwrap();
        std::fs::write(&user_keep, b"user").unwrap();

        // 1) RemoveAttachment: 관리 대상 임시 파일만 삭제, 일반 사용자 파일은 유지
        app.attached_files = vec![temp_remove.clone(), user_keep.clone()];
        let _ = app.update(Message::RemoveAttachment(0));
        assert!(!temp_remove.exists());
        let _ = app.update(Message::RemoveAttachment(0));
        assert!(user_keep.exists());

        // 2) 스트림 전송 후 Done 수신 시 관리 대상 임시 파일만 삭제, 일반 사용자 파일은 유지
        let _ = app.dispatch_prompt("확인".into(), vec![temp_done.clone(), user_keep.clone()]);
        assert!(temp_done.exists());
        let seq = app.stream_seq;
        let _ = app.update(Message::StreamReceived(
            seq,
            StreamEvent::Done(Box::new(dummy_chunk("", "완료"))),
        ));
        assert!(!temp_done.exists());
        assert!(user_keep.exists());

        let _ = std::fs::remove_file(&user_keep);
    }

    #[test]
    fn 사이드바_폭_클램프와_동적_말줄임_계산() {
        assert_eq!(clamp_sidebar_width(120.0, 1240.0), SIDEBAR_MIN_WIDTH);
        assert_eq!(clamp_sidebar_width(600.0, 1240.0), SIDEBAR_MAX_WIDTH);
        assert_eq!(clamp_sidebar_width(340.4, 1240.0), 340.0);
        // 좁은 창(660px)에서는 본문 최소폭(360px)을 보장하기 위해 300px까지만 허용된다.
        assert_eq!(clamp_sidebar_width(420.0, 660.0), 300.0);

        assert_eq!(sidebar_text_units(SIDEBAR_DEFAULT_WIDTH, 28), 28);
        assert!(sidebar_text_units(420.0, 28) > 40);
        assert!(sidebar_text_units(SIDEBAR_MIN_WIDTH, 28) < 28);
    }

    #[test]
    fn 경량_sse_빈_full_text_증분_누적() {
        let mut msg = ChatMessage::model(String::new(), String::new(), String::new());
        assert!(!msg.push_delta("안녕", "", true));
        assert!(!msg.push_delta("하세요", "", true));
        assert_eq!(msg.raw_text, "안녕하세요");
        // 전체 교체 패킷이 오면 덮어쓴다
        assert!(!msg.push_delta("", "최종 문장", false));
        assert_eq!(msg.raw_text, "최종 문장");
    }

    #[test]
    fn allows_only_http_and_https_schemes() {
        assert!(is_safe_external_url("https://gemini.google.com/app"));
        assert!(is_safe_external_url("http://localhost:8080/test"));
        assert!(!is_safe_external_url("file:///etc/passwd"));
        assert!(!is_safe_external_url("javascript:alert(1)"));
        assert!(!is_safe_external_url("ssh://user@host"));
        assert!(!is_safe_external_url("https://example.com\nmalicious"));
        assert!(!is_safe_external_url(""));
    }

    #[test]
    fn 타임존_오프셋과_그레고리력_타임스탬프_포맷() {
        assert_eq!(parse_tz_offset_hhmm("+0900"), Some(32_400));
        assert_eq!(parse_tz_offset_hhmm("-0530"), Some(-19_800));
        assert_eq!(parse_tz_offset_hhmm("invalid"), None);
        // 5바이트 비ASCII 입력에서 UTF-8 슬라이싱 패닉이 발생하지 않아야 한다.
        assert_eq!(parse_tz_offset_hhmm("+가0"), None);
        assert_eq!(civil_from_days(0), (1970, 1, 1));
        assert_eq!(civil_from_days(20_555), (2026, 4, 12));

        // 2024-03-15 05:30:00 UTC == KST(+0900) 2024-03-15 14:30 (오후 2:30)
        let ts = 1_710_480_600i64;
        let ko = format_turn_timestamp(ts, 32_400, Locale::Ko);
        let en = format_turn_timestamp(ts, 32_400, Locale::En);
        let ja = format_turn_timestamp(ts, 32_400, Locale::Ja);
        let zh = format_turn_timestamp(ts, 32_400, Locale::Zh);
        assert!(ko.contains("2024년 3월 15일") && ko.contains("오후 2:30"), "ko={ko}");
        assert!(en.contains("Mar 15, 2024") && en.contains("2:30 PM"), "en={en}");
        assert!(ja.contains("2024年3月15日") && ja.contains("午後 2:30"), "ja={ja}");
        assert!(zh.contains("2024年3月15日") && zh.contains("下午 2:30"), "zh={zh}");
    }

    #[test]
    fn 데몬_지연_기동_복구_및_중복_재조회_방지() {
        use super::RemoteStatusSnapshot;

        // 1) RemoteEvent::Status로 미연결 -> 연결 복구 시 초기 데이터 재조회 트리거
        let (mut app, _) = App::new(true);
        let _ = app.update(Message::HealthLoaded(Err("socket missing".into())));
        assert!(!app.daemon_connected);
        assert!(app.error_banner.is_some());
        let seq_before = app.conv_list_seq;

        let snap = RemoteStatusSnapshot {
            device_name: "workstation-1".into(),
            remote_enabled: true,
            ..RemoteStatusSnapshot::default()
        };
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Status(snap)));
        assert!(app.daemon_connected);
        assert_eq!(app.daemon_label, "workstation-1");
        assert!(app.error_banner.is_none());
        assert_ne!(app.conv_list_seq, seq_before);

        // 이미 연결된 상태에서 후속 Status 이벤트는 불필요한 재조회를 트리거하지 않는다.
        let seq_connected = app.conv_list_seq;
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Status(
            RemoteStatusSnapshot::default(),
        )));
        assert_eq!(app.conv_list_seq, seq_connected);

        // 2) RemoteStatusLoaded(Ok)로도 동일하게 복구된다.
        let _ = app.update(Message::HealthLoaded(Err("daemon restarted".into())));
        assert!(!app.daemon_connected);
        let seq_down = app.conv_list_seq;
        let _ = app.update(Message::RemoteStatusLoaded(Ok(RemoteStatusSnapshot {
            device_name: "workstation-2".into(),
            ..RemoteStatusSnapshot::default()
        })));
        assert!(app.daemon_connected);
        assert_eq!(app.daemon_label, "workstation-2");
        assert!(app.error_banner.is_none());
        assert_ne!(app.conv_list_seq, seq_down);
    }

    #[test]
    fn 검색_및_대화목록_및_피드백_비동기_시퀀스_경합_차단() {
        use super::{ConversationSummary, ListConversationsResponse, SearchHit, SearchResponse};

        let (mut app, _) = App::new(true);

        // 1) ServerSearchLoaded: 검색어 변경/삭제 후 도착한 구 검색 결과 폐기
        let _ = app.update(Message::SearchQueryChanged("첫검색".into()));
        let _ = app.update(Message::SubmitServerSearch);
        let old_search_seq = app.search_seq;
        assert!(app.search_loading);

        let _ = app.update(Message::SearchQueryChanged(String::new()));
        assert!(!app.search_loading);
        let _ = app.update(Message::ServerSearchLoaded(
            old_search_seq,
            Ok(SearchResponse {
                hits: vec![SearchHit {
                    conversation_id: "c_old".into(),
                    title: "구 결과".into(),
                    snippet: String::new(),
                    request_id: String::new(),
                }],
            }),
        ));
        assert!(app.search_hits.is_empty());

        let _ = app.update(Message::SearchQueryChanged("새검색".into()));
        let _ = app.update(Message::SubmitServerSearch);
        let cur_search_seq = app.search_seq;
        let _ = app.update(Message::ServerSearchLoaded(
            old_search_seq,
            Err("구 오류".into()),
        ));
        assert!(app.search_loading);
        assert!(app.error_banner.is_none());
        let _ = app.update(Message::ServerSearchLoaded(
            cur_search_seq,
            Ok(SearchResponse {
                hits: vec![SearchHit {
                    conversation_id: "c_new".into(),
                    title: "새 결과".into(),
                    snippet: String::new(),
                    request_id: String::new(),
                }],
            }),
        ));
        assert!(!app.search_loading);
        assert_eq!(app.search_hits.len(), 1);
        assert_eq!(app.search_hits[0].conversation_id, "c_new");

        // 2) MoreConversationsLoaded: RefreshAll/ConversationsLoaded 이후 구 페이지 토큰 덮어쓰기 차단
        let make_conv = |id: &str| ConversationSummary {
            conversation_id: id.into(),
            title: id.into(),
            timestamp_unix: 100,
            ..Default::default()
        };
        let _ = app.update(Message::ConversationsLoaded(Ok(ListConversationsResponse {
            conversations: vec![make_conv("c1")],
            next_page_token: "tok_page_2".into(),
        })));
        let stale_list_seq = app.conv_list_seq;
        let _ = app.update(Message::LoadMoreConversations);
        assert!(app.loading_more_conversations);

        // RefreshAll 또는 새 ConversationsLoaded가 끼어들면 구 페이지 응답은 무시된다.
        let _ = app.update(Message::RefreshAll);
        let _ = app.update(Message::ConversationsLoaded(Ok(ListConversationsResponse {
            conversations: vec![make_conv("c_fresh")],
            next_page_token: "tok_fresh_2".into(),
        })));
        let _ = app.update(Message::MoreConversationsLoaded(
            stale_list_seq,
            Ok(ListConversationsResponse {
                conversations: vec![make_conv("c_stale_page2")],
                next_page_token: "tok_stale_3".into(),
            }),
        ));
        assert_eq!(app.conversations.len(), 1);
        assert_eq!(app.conversations[0].conversation_id, "c_fresh");
        assert_eq!(
            app.conversations_next_page_token.as_deref(),
            Some("tok_fresh_2")
        );

        // 현재 세대와 일치하는 MoreConversationsLoaded만 정상 반영된다.
        let valid_list_seq = app.conv_list_seq;
        let _ = app.update(Message::MoreConversationsLoaded(
            valid_list_seq,
            Ok(ListConversationsResponse {
                conversations: vec![make_conv("c_fresh_page2")],
                next_page_token: "tok_fresh_3".into(),
            }),
        ));
        assert_eq!(app.conversations.len(), 2);
        assert_eq!(
            app.conversations_next_page_token.as_deref(),
            Some("tok_fresh_3")
        );

        // 3) FeedbackSent: 대화 전환 후 도착한 실패 롤백이 새 대화 피드백을 오염시키지 않음
        app.messages
            .push(ChatMessage::model("응답 A".into(), String::new(), String::new()));
        let old_conv_seq = app.conv_load_seq;
        let _ = app.update(Message::SendFeedback(0, true));
        assert_eq!(app.message_feedback.get(&0), Some(&true));

        // 새 대화로 전환 후 새 대화의 0번 메시지에 false 피드백 부여
        let _ = app.update(Message::NewChat);
        app.messages
            .push(ChatMessage::model("응답 B".into(), String::new(), String::new()));
        app.message_feedback.insert(0, false);

        // 이전 대화의 피드백 실패가 뒤늦게 도착해도 새 대화 피드백(false)과 error_banner를 건드리지 않는다.
        let _ = app.update(Message::FeedbackSent(
            old_conv_seq,
            0,
            None,
            Err("stale network error".into()),
        ));
        assert_eq!(app.message_feedback.get(&0), Some(&false));
        assert!(app.error_banner.is_none());

        // 현재 대화 세대의 실패는 정상 롤백된다.
        let cur_conv_seq = app.conv_load_seq;
        let _ = app.update(Message::FeedbackSent(
            cur_conv_seq,
            0,
            Some(true),
            Err("current error".into()),
        ));
        assert_eq!(app.message_feedback.get(&0), Some(&true));
        assert!(app.error_banner.is_some());
    }

    #[test]
    fn 트레이_미지원_폴백_및_활성대화삭제_토스트_및_재생성_첨부_유지() {
        use super::{resolve_canvas_temp_dir_from, tray, write_canvas_html_file};
        use std::path::{Path, PathBuf};

        // 1) --tray 모드(창 없음)에서 트레이 미지원 시 메인 창을 자동 오픈한다.
        let (mut app, _) = App::new(true);
        assert!(app.main_window.is_none());
        let _ = app.update(Message::TrayEventReceived(tray::TrayEvent::Ready {
            available: false,
            updater: None,
        }));
        assert!(app.main_window.is_some());

        // 2) 활성 대화 삭제 시 NewChat 이후에도 삭제 토스트가 유지된다.
        app.active_conv_id = Some("conv_active".into());
        let _ = app.update(Message::ConversationDeleted(Ok("conv_active".into())));
        assert!(app.active_conv_id.is_none());
        assert!(
            app.toast
                .as_ref()
                .is_some_and(|(msg, _)| msg.contains("삭제") || msg.contains("deleted")),
            "toast={:?}",
            app.toast
        );

        // 3) RegenerateLast 시 실제 존재하는 첨부 파일 경로는 유지하고 삭제된 파일은 안전 제외한다.
        let existing = std::env::temp_dir().join(format!(
            "gemini-regen-keep-{}.txt",
            std::process::id()
        ));
        let missing = std::env::temp_dir().join(format!(
            "gemini-regen-missing-{}.txt",
            std::process::id()
        ));
        std::fs::write(&existing, b"hello").unwrap();
        let _ = std::fs::remove_file(&missing);

        let _ = app.dispatch_prompt(
            "첨부 확인".into(),
            vec![existing.clone(), missing.clone()],
        );
        let seq = app.stream_seq;
        let _ = app.update(Message::StreamReceived(
            seq,
            StreamEvent::Done(Box::new(dummy_chunk("", "첫 답변"))),
        ));
        assert!(!app.is_streaming);

        let _ = app.update(Message::RegenerateLast);
        assert!(app.is_streaming);
        let user_msg = app
            .messages
            .iter()
            .rev()
            .find(|m| m.role == super::Role::User)
            .expect("재전송 사용자 메시지 존재");
        assert_eq!(user_msg.attachment_paths, vec![existing.clone()]);
        assert_eq!(user_msg.attachments.len(), 1);
        app.cancel_active_stream();
        let _ = std::fs::remove_file(&existing);

        // 4) Canvas HTML /tmp 폴백 경로 UID 분리 및 0600 파일 권한 확인
        assert_eq!(
            resolve_canvas_temp_dir_from(None, None, Path::new("/tmp"), 1000),
            PathBuf::from("/tmp/gemini-ui-1000/gemini-ui-canvas")
        );
        let test_dir = std::env::temp_dir()
            .join(format!("gemini-ui-canvas-test-{}", std::process::id()))
            .join("gemini-ui-canvas");
        let _ = std::fs::remove_dir_all(test_dir.parent().unwrap());
        let html_path = write_canvas_html_file(&test_dir, "demo", "<html></html>")
            .expect("Canvas HTML 저장 성공");
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let file_mode = std::fs::metadata(&html_path).unwrap().permissions().mode() & 0o777;
            let dir_mode = std::fs::metadata(&test_dir).unwrap().permissions().mode() & 0o777;
            assert_eq!(file_mode, 0o600);
            assert_eq!(dir_mode, 0o700);
        }
        let _ = std::fs::remove_dir_all(test_dir.parent().unwrap());
    }

    #[test]
    fn 이미지_캐시_바이트_상한_활성대화키_우선보존_및_실패키_상한() {
        use super::{GeneratedImage, MAX_FAILED_IMAGE_KEYS, image, markdown_view};

        let (mut app, _) = App::new(true);

        // 활성 대화에 포함된 생성 이미지 키 등록
        let active_url = "https://example.com/active.png";
        let active_key = markdown_view::generated_image_cache_key(active_url);
        let mut msg = ChatMessage::model("이미지".into(), String::new(), String::new());
        msg.generated_images.push(GeneratedImage {
            placeholder_id: "img_active".into(),
            url: active_url.into(),
            title: "active".into(),
        });
        app.messages.push(msg);

        // 한도: 최대 10개, 최대 100바이트
        app.cache_library_image_with_limits(
            active_key.clone(),
            40,
            image::Handle::from_bytes(vec![1u8; 40]),
            10,
            100,
        );
        app.cache_library_image_with_limits(
            "lib_old_1".into(),
            40,
            image::Handle::from_bytes(vec![2u8; 40]),
            10,
            100,
        );
        // 3번째(40B) 추가 시 총 120B > 100B -> 활성 대화 키(active_key) 대신 비활성 키(lib_old_1)가 먼저 퇴거되어야 한다.
        app.cache_library_image_with_limits(
            "lib_new_2".into(),
            40,
            image::Handle::from_bytes(vec![3u8; 40]),
            10,
            100,
        );
        assert!(app.library_image_cache.contains_key(&active_key));
        assert!(!app.library_image_cache.contains_key("lib_old_1"));
        assert!(app.library_image_cache.contains_key("lib_new_2"));
        assert_eq!(app.library_image_bytes, 80);

        // failed_image_keys 상한(256) 및 RetryLibraryImage 실패 목록 제거 + 재요청(inflight 등록) 검증
        for i in 0..(MAX_FAILED_IMAGE_KEYS + 20) {
            app.record_failed_image_key(format!("fail_{i}"));
        }
        assert_eq!(app.failed_image_keys.len(), MAX_FAILED_IMAGE_KEYS);
        assert!(!app.failed_image_keys.contains("fail_0"));
        assert!(app.failed_image_keys.contains(&format!("fail_{}", MAX_FAILED_IMAGE_KEYS + 19)));

        // active_key가 캐시에서 비워지고 실패 상태일 때 RetryLibraryImage가 실패 목록 제거 + inflight 등록
        app.library_image_cache.remove(&active_key);
        app.record_failed_image_key(active_key.clone());
        let _ = app.update(Message::RetryLibraryImage(active_key.clone()));
        assert!(!app.failed_image_keys.contains(&active_key));
        assert!(app.inflight_image_keys.contains(&active_key));
    }

    #[test]
    fn 원격기기_캐시_동기화_및_참조_반환() {
        use super::{DevicesResponse, HealthResponse, RegisteredDevice, RemoteStatusSnapshot};

        let (mut app, _) = App::new(true);
        assert!(app.available_remote_devices().is_empty());

        // 1) DevicesLoaded 시 cached_remote_devices 동기화
        let _ = app.update(Message::DevicesLoaded(Ok(DevicesResponse {
            devices: vec![
                RegisteredDevice {
                    device_id: "dev-remote".into(),
                    device_name: "MacBook".into(),
                    remote_enabled: true,
                    tool_count: 5,
                    folders: None,
                },
                RegisteredDevice {
                    device_id: "dev-local".into(),
                    device_name: "ArchPC".into(),
                    remote_enabled: false,
                    tool_count: 0,
                    folders: None,
                },
            ],
        })));
        assert_eq!(app.available_remote_devices().len(), 2);
        assert_eq!(
            app.selected_target_device().map(|d| d.device_id.as_str()),
            Some("dev-remote")
        );

        // 2) RemoteStatusLoaded 시 로컬 기기 상태 병합 및 캐시 갱신
        let _ = app.update(Message::RemoteStatusLoaded(Ok(RemoteStatusSnapshot {
            device_id: "dev-local".into(),
            device_name: "ArchPC".into(),
            remote_enabled: true,
            tool_count: 12,
            connected_folders: vec!["/home/sam/work".into()],
            ..RemoteStatusSnapshot::default()
        })));
        let local = app
            .available_remote_devices()
            .iter()
            .find(|d| d.device_id == "dev-local")
            .expect("로컬 기기 캐시 존재");
        assert!(local.remote_enabled);
        assert_eq!(local.tool_count, 12);
        assert_eq!(local.folders.as_deref(), Some(&["/home/sam/work".to_string()][..]));

        // 3) 새 기기 상태에서 HealthLoaded(Ok)로 로컬 기기 캐시 동기화
        let (mut app2, _) = App::new(true);
        let _ = app2.update(Message::HealthLoaded(Ok(HealthResponse {
            ok: true,
            device_name: "LinuxBox".into(),
            device_id: "dev-health".into(),
        })));
        assert_eq!(app2.available_remote_devices().len(), 1);
        assert_eq!(app2.available_remote_devices()[0].device_id, "dev-health");
    }

    #[test]
    fn 멘션_삽입시_뒤쪽_기존_텍스트_보존() {
        use super::{replace_mention_token, text_editor};

        assert_eq!(
            replace_mention_token("안녕 @cod 요약해줘", "Coding", Some("cod")),
            "안녕 @Coding 요약해줘"
        );
        assert_eq!(
            replace_mention_token("앞문장 @gem\n다음줄 내용", "Gemini", Some("gem")),
            "앞문장 @Gemini\n다음줄 내용"
        );
        assert_eq!(
            replace_mention_token("안녕 @cod\n", "Coding", Some("cod")),
            "안녕 @Coding "
        );

        let (mut app, _) = App::new(true);
        app.composer = text_editor::Content::with_text("검토 부탁 @cod 나머지 문장");
        app.mention_query = Some("cod".into());
        let _ = app.update(Message::InsertMention("Coding".into()));
        assert_eq!(app.composer.text().trim_end_matches('\n'), "검토 부탁 @Coding 나머지 문장");
        assert!(app.mention_query.is_none());

        app.composer = text_editor::Content::with_text("@comp");
        app.mention_query = Some("comp".into());
        let _ = app.update(Message::InsertMention("Gmail".into()));
        app.composer.perform(text_editor::Action::Edit(text_editor::Edit::Insert('가')));
        assert_eq!(app.composer.text().trim_end_matches('\n'), "@Gmail 가", "고른 뒤에는 멘션 뒤에 이어 써야 함");
    }

    #[test]
    fn 검색_및_설정_모달_열기시_canvas_preview_닫힘() {
        use super::{CanvasPreviewState, TurnArtifact};

        let make_preview = || CanvasPreviewState {
            msg_idx: 0,
            art_idx: 0,
            artifact: TurnArtifact {
                id: "art1".into(),
                title: "코드".into(),
                language: "rust".into(),
                content: "fn main() {}".into(),
                url: String::new(),
            },
            parsed_markdown: None,
            show_raw: false,
        };

        let (mut app, _) = App::new(true);
        app.canvas_preview = Some(make_preview());
        let _ = app.update(Message::OpenSearchModal);
        assert!(app.search_modal_open);
        assert!(app.canvas_preview.is_none());

        app.canvas_preview = Some(make_preview());
        let _ = app.update(Message::OpenSettingsModal);
        assert!(app.settings_modal_open);
        assert!(!app.search_modal_open);
        assert!(app.canvas_preview.is_none());
    }

    #[test]
    fn 대화_분기_스킬_토글_및_실시간_쿼터_상태_전이() {
        use super::{
            ConversationSummary, GeminiQuotaResult, ListSkillsResponse, RemoteSkill,
        };

        let (mut app, _) = App::new(true);

        // 1) 서버 스킬 로드 → 낙관적 토글 → 실패 시 원복 확인
        let _ = app.update(Message::SkillsLoaded(Ok(ListSkillsResponse {
            skills: vec![RemoteSkill {
                skill_id: "sk-1".into(),
                display_name: "테스트 스킬".into(),
                description: "설명".into(),
                enabled: true,
                is_draft: false,
                is_shared: false,
                updated_at_unix: 0,
            }],
            next_page_token: String::new(),
        })));
        assert!(app.skills_loaded);
        assert!(app.skills[0].enabled);

        let _ = app.update(Message::ToggleSkillEnabled(0));
        assert!(!app.skills[0].enabled);
        assert_eq!(app.toggling_skill_id.as_deref(), Some("sk-1"));

        let _ = app.update(Message::SkillToggled(
            "sk-1".into(),
            true,
            Err("network error".into()),
        ));
        assert!(app.skills[0].enabled, "실패 시 이전 상태로 롤백되어야 함");
        assert!(app.toggling_skill_id.is_none());

        // 2) 실시간 쿼터 반영 확인
        let _ = app.update(Message::QuotaLoaded(Ok(GeminiQuotaResult {
            quotas: vec![],
            best_bard_mode_for_next_turn: "gemini_4_neon".into(),
        })));
        assert_eq!(
            app.quota_info
                .as_ref()
                .map(|q| q.best_bard_mode_for_next_turn.as_str()),
            Some("gemini_4_neon")
        );

        // 3) 대화 분기 성공 시 목록 최상단 삽입 및 활성 대화 전환
        app.conversations.push(ConversationSummary {
            conversation_id: "c_old".into(),
            title: "기존 대화".into(),
            ..ConversationSummary::default()
        });
        app.branching_msg_idx = Some(1);
        let _ = app.update(Message::ConversationBranched(Ok(ConversationSummary {
            conversation_id: "c_branched".into(),
            title: "분기 대화".into(),
            ..ConversationSummary::default()
        })));
        assert!(app.branching_msg_idx.is_none());
        assert_eq!(app.conversations[0].conversation_id, "c_branched");
        assert_eq!(app.active_conv_id.as_deref(), Some("c_branched"));
    }

    #[test]
    fn 스트림이_멈추면_밀린_마크다운을_뒤늦게라도_그린다() {
        let (mut app, _) = App::new(true);
        let _ = app.dispatch_prompt("질문".into(), vec![]);
        assert!(app.is_streaming);
        let seq = app.stream_seq;
        let chunk = |delta: &str| {
            Message::StreamReceived(seq, StreamEvent::Chunk(Box::new(dummy_chunk(delta, ""))))
        };

        let _ = app.update(chunk("```rust\nlet a = 1;"));
        assert!(!app.stream_markdown_dirty);

        // 직전 재파싱 직후(80ms 이내)에 구조가 바뀌는 델타가 오면 파싱을 미룬다.
        app.last_stream_reparse = Some(std::time::Instant::now());
        let _ = app.update(chunk("\nlet b = 2;\n```\n"));
        assert!(app.stream_markdown_dirty);
        assert_eq!(
            app.messages.last().unwrap().markdown.code_block_text(0, 0),
            Some("let a = 1;")
        );

        // 그 뒤로 청크가 오지 않아도(도구 실행 대기 등) 타이머가 밀린 내용을 그린다.
        let _ = app.update(Message::StreamReparseDue);
        assert!(!app.stream_markdown_dirty);
        assert_eq!(
            app.messages.last().unwrap().markdown.code_block_text(0, 0),
            Some("let a = 1;\nlet b = 2;\n")
        );

        // 미뤄 둔 것이 없거나 스트리밍이 끝난 뒤에는 아무것도 하지 않는다.
        let before = app.last_stream_reparse;
        let _ = app.update(Message::StreamReparseDue);
        assert_eq!(app.last_stream_reparse, before);
    }

    #[test]
    fn 스트리밍_중_위로_올리면_따라가기를_멈춘다() {
        let (mut app, _) = App::new(true);
        let _ = app.dispatch_prompt("질문".into(), vec![]);
        assert!(app.is_streaming);
        let seq = app.stream_seq;
        let at = |abs_y: f32, max_y: f32| {
            Message::ChatScrolled(ChatViewport {
                rel_y: abs_y / max_y,
                abs_y,
                gap: max_y - abs_y,
                overflow: true,
            })
        };
        // 청크 하나를 받은 뒤 맨 아래로 따라갔는지(스냅 시각이 찍혔는지) 본다.
        let followed = |app: &mut App| {
            app.last_stream_scroll = None;
            let _ = app.update(Message::StreamReceived(
                seq,
                StreamEvent::Chunk(Box::new(dummy_chunk("가", ""))),
            ));
            app.last_stream_scroll.is_some()
        };

        // 1) 맨 아래에 있을 때 답변이 자라면 상대 위치가 0.96 아래로 떨어져도 벗어난 것이 아니다.
        let _ = app.update(at(1000.0, 1000.0));
        let _ = app.update(at(1000.0, 1200.0));
        assert!(!app.chat_scrolled_up);
        assert!(followed(&mut app));

        // 2) 긴 대화에서 휠 한 칸만 올려도(상대 위치는 여전히 0.96 이상) 따라가기를 멈춘다.
        let _ = app.update(at(5000.0, 5000.0));
        let _ = app.update(at(4940.0, 5000.0));
        assert!(app.chat_scrolled_up);
        assert!(!followed(&mut app));

        // 3) 그동안 답변이 더 자라도 읽던 자리에 그대로 둔다.
        let _ = app.update(at(4940.0, 5300.0));
        assert!(app.chat_scrolled_up);
        assert!(!followed(&mut app));

        // 4) 맨 아래로 돌아오면 다시 따라간다.
        let _ = app.update(at(5300.0, 5300.0));
        assert!(!app.chat_scrolled_up);
        assert!(followed(&mut app));

        // 5) 재파싱으로 내용이 줄어 위치가 당겨진 것은 사용자가 올린 것이 아니다.
        let _ = app.update(at(5200.0, 5200.0));
        assert!(!app.chat_scrolled_up);
        assert!(followed(&mut app));

        // 6) 터치패드로 조금씩 올려도 누적되면 멈춘다.
        for step in 1..=6 {
            let _ = app.update(at(5200.0 - 3.0 * step as f32, 5200.0));
        }
        assert!(app.chat_scrolled_up);

        // 7) ↓ 버튼을 누르면 다시 따라간다.
        let _ = app.update(Message::ScrollChatToBottom);
        assert!(!app.chat_scrolled_up);
        assert!(followed(&mut app));

        // 8) 따라가던 중 스크롤 상태가 초기화돼 맨 위로 한 번에 뛴 것은 사용자가 올린 것이 아니다.
        //    다음 청크가 곧바로 맨 아래로 데려와야 한다(응답 중 화면이 맨 위에 붙는 회귀 방지).
        let _ = app.update(at(5000.0, 5000.0));
        let _ = app.update(at(0.0, 5000.0));
        assert!(!app.chat_scrolled_up);
        assert!(followed(&mut app));

        // 9) 사용자가 여러 걸음으로 끝까지 올린 경우는 맨 위에 그대로 둔다.
        let _ = app.update(at(5000.0, 5000.0));
        let _ = app.update(at(3000.0, 5000.0));
        let _ = app.update(at(0.0, 5000.0));
        assert!(app.chat_scrolled_up);
        assert!(!followed(&mut app));
    }

    #[test]
    fn 채팅_스크롤_플로팅_버튼_및_설정_gems_이동() {
        use super::ActiveSection;

        let (mut app, _) = App::new(true);
        assert!(!app.chat_scrolled_up);

        // 오버플로 있고 위로 올라갔을 때만 플로팅 ↓ 버튼 활성화
        let scrolled = |rel_y: f32, overflow: bool| {
            Message::ChatScrolled(ChatViewport {
                rel_y,
                abs_y: rel_y * 1000.0,
                gap: (1.0 - rel_y) * 1000.0,
                overflow,
            })
        };
        let _ = app.update(scrolled(0.5, false));
        assert!(!app.chat_scrolled_up);
        let _ = app.update(scrolled(0.5, true));
        assert!(app.chat_scrolled_up);
        let _ = app.update(scrolled(0.98, true));
        assert!(!app.chat_scrolled_up);

        // 버튼 클릭 시 즉시 해제
        let _ = app.update(scrolled(0.4, true));
        assert!(app.chat_scrolled_up);
        let _ = app.update(Message::ScrollChatToBottom);
        assert!(!app.chat_scrolled_up);

        // 설정 모달에서 Gems 진입 시 설정 모달 닫히고 GemsHub로 전환
        let _ = app.update(Message::OpenSettingsModal);
        assert!(app.settings_modal_open);
        let _ = app.update(Message::OpenGemsFromSettings);
        assert!(!app.settings_modal_open);
        assert_eq!(app.active_section, ActiveSection::GemsHub);
    }

    #[test]
    fn 공식_일대일_정합화_메뉴_탭_노트북편집_토글() {
        use super::{ActiveSection, Notebook};

        let (mut app, _) = App::new(true);

        // 1) 설정 드롭업 팝오버 토글 및 서브메뉴 배타 전환
        assert!(!app.settings_menu_open);
        let _ = app.update(Message::ToggleSettingsMenu);
        assert!(app.settings_menu_open);
        let _ = app.update(Message::ToggleSettingsThemeSub);
        assert!(app.settings_theme_sub);
        assert!(!app.settings_lang_sub);
        let _ = app.update(Message::ToggleSettingsLangSub);
        assert!(!app.settings_theme_sub);
        assert!(app.settings_lang_sub);

        // 2) 사용량 한도 페이지 전환 시 설정 드롭업 자동 닫힘
        let _ = app.update(Message::SwitchSection(ActiveSection::UsageLimits));
        assert!(!app.settings_menu_open);
        assert_eq!(app.active_section, ActiveSection::UsageLimits);

        // 3) 노트북 기본은 그리드 전용(편집기 닫힘) → 새 노트북/열기 시에만 편집기 열림
        app.notebooks.push(Notebook {
            id: "nb-1".into(),
            title: "테스트 노트북".into(),
            ..Notebook::default()
        });
        let _ = app.update(Message::SwitchSection(ActiveSection::Notebooks));
        assert!(!app.notebook_editor_open);
        let _ = app.update(Message::OpenNotebook("nb-1".into()));
        assert!(app.notebook_editor_open);
        let _ = app.update(Message::CloseNotebookEditor);
        assert!(!app.notebook_editor_open);

        // 4) 맞춤설정 탭/검색 및 동영상 카테고리·템플릿 선택/해제
        let _ = app.update(Message::SetPersonalizeTab("skills".into()));
        assert_eq!(app.personalize_tab, "skills");
        let _ = app.update(Message::PersonalizeSearchChanged("drive".into()));
        assert_eq!(app.personalize_search, "drive");

        let _ = app.update(Message::SetVideoCategory("style".into()));
        assert_eq!(app.video_category, "style");
        let _ = app.update(Message::SelectVideoTemplate(
            "인디 파스텔".into(),
            "프롬프트".into(),
        ));
        assert_eq!(app.video_selected_template.as_deref(), Some("인디 파스텔"));
        assert_eq!(app.video_prompt_draft, "프롬프트");
        let _ = app.update(Message::ClearVideoTemplate);
        assert!(app.video_selected_template.is_none());

        // 5) 이미지 비율/형식 드롭다운 배타 전환 및 선택 시 자동 닫힘
        let _ = app.update(Message::ToggleImageAspectMenu);
        assert!(app.image_aspect_open && !app.image_style_open);
        let _ = app.update(Message::ToggleImageStyleMenu);
        assert!(!app.image_aspect_open && app.image_style_open);
        let _ = app.update(Message::SetImageStyle("파스텔".into()));
        assert!(!app.image_style_open);
        assert_eq!(app.image_style, "파스텔");
    }

    #[test]
    fn remote_tool_activity_deserializes_policy_blocked_and_legacy_json() {
        let legacy: crate::ipc::RemoteToolActivity =
            serde_json::from_str(r#"{"id":"t1","name":"view_file","summary":"a.go"}"#).unwrap();
        assert_eq!(legacy.id, "t1");
        assert!(!legacy.policy_blocked);
        assert!(legacy.namespace.is_empty());
        assert!(legacy.tool_name.is_empty());

        let blocked: crate::ipc::RemoteToolActivity = serde_json::from_str(
            r#"{"id":"t2","name":"파일 쓰기","namespace":"client","tool_name":"write_to_file","policy_blocked":true}"#,
        )
        .unwrap();
        assert_eq!(blocked.namespace, "client");
        assert_eq!(blocked.tool_name, "write_to_file");
        assert!(blocked.policy_blocked);
    }

    #[test]
    fn action_card_and_awaiting_input_deserialize_and_apply_to_messages() {
        let turn: crate::ipc::ConversationTurn = serde_json::from_str(
            r#"{
                "conversation_id": "c_1",
                "request_id": "r_2",
                "response_id": "rc_2",
                "user_text": "swarm it",
                "model_text": "",
                "awaiting_input": true,
                "action_cards": [{"id": "1699684628081590327", "url": "http://googleusercontent.com/action_card_content/1699684628081590327"}]
            }"#,
        )
        .unwrap();
        assert!(turn.awaiting_input);
        assert_eq!(turn.action_cards.len(), 1);
        assert_eq!(turn.action_cards[0].id, "1699684628081590327");

        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_1".into());
        app.conv_load_seq = 1;
        let _ = app.update(Message::TurnsLoaded(
            1,
            "c_1".into(),
            Ok(crate::ipc::ListTurnsResponse { turns: vec![turn] }),
        ));
        assert_eq!(app.messages.len(), 2);
        let model_msg = &app.messages[1];
        assert!(model_msg.awaiting_input);
        assert_eq!(model_msg.action_cards.len(), 1);

        let mut ch = dummy_chunk("", "");
        ch.has_task_state = true;
        ch.awaiting_input = true;
        ch.action_cards.push(crate::ipc::ActionCard {
            id: "card_2".into(),
            url: "https://googleusercontent.com/action_card_content/card_2".into(),
            title: "Run delegate_task?".into(),
            allow_reply: "Allow".into(),
            ..Default::default()
        });
        app.apply_chunk(&ch, false);
        assert_eq!(app.messages[1].action_cards[0].id, "card_2");
        assert_eq!(app.messages[1].action_cards[0].title, "Run delegate_task?");
        assert!(app.messages[1].awaiting_input);

        let mut bare_ch = dummy_chunk("", "");
        bare_ch.action_cards.push(crate::ipc::ActionCard {
            id: "card_2".into(),
            url: "https://googleusercontent.com/action_card_content/card_2".into(),
            ..Default::default()
        });
        app.apply_chunk(&bare_ch, false);
        assert_eq!(app.messages[1].action_cards[0].title, "Run delegate_task?");
        assert_eq!(app.messages[1].action_cards[0].allow_reply, "Allow");

        // 상태를 싣지 않은 조각은 그대로 두고, 다시 일한다는 조각은 바로 반영한다.
        app.apply_chunk(&dummy_chunk("Which one?", ""), false);
        assert!(app.messages[1].awaiting_input);
        let mut resumed = dummy_chunk("", "");
        resumed.has_task_state = true;
        app.apply_chunk(&resumed, false);
        assert!(!app.messages[1].awaiting_input);

        let done_ch = dummy_chunk("", "completed");
        app.apply_chunk(&done_ch, true);
        assert!(!app.messages[1].awaiting_input);

        app.messages[1].awaiting_input = true;
        app.messages[1].action_cards.push(crate::ipc::ActionCard {
            id: "card_2".into(),
            allow_reply: "Allow".into(),
            ..Default::default()
        });
        app.is_streaming = true;
        let msg_count_before = app.messages.len();
        let _ = app.update(Message::SubmitActionCardReply(1, true));
        assert!(app.messages[1].awaiting_input);
        assert_eq!(app.messages.len(), msg_count_before);

        app.is_streaming = false;
        let _ = app.update(Message::SubmitActionCardReply(1, true));
        assert!(!app.messages[1].awaiting_input);
        let req = app.last_dispatched_request.as_ref().unwrap();
        assert_eq!(req.conversation_id, "c_1");
        assert_eq!(req.text, "Allow");

        app.is_streaming = true;
        app.stream_started_at = Some(std::time::Instant::now());
        app.cancel_active_stream();
        assert!(!app.is_streaming);
        assert!(app.stream_started_at.is_none());
        assert!(app.messages.last().unwrap().worked_secs.is_some());
    }

    #[test]
    fn action_card_reply_in_temporary_chat_targets_active_conversation_and_guards_empty_target() {
        let setup_temp_card = |allow_reply: &str, cancel_reply: &str| {
            let (mut app, _) = App::new(true);
            app.temporary_chat = true;
            let _ = app.dispatch_prompt("run tool".into(), Vec::new());
            let mut done = dummy_chunk("", "Ready to run.");
            done.conversation_id = "c_temp_1".into();
            done.request_id = "r_temp_1".into();
            done.response_id = "rc_temp_1".into();
            done.has_task_state = true;
            done.awaiting_input = true;
            done.action_cards.push(crate::ipc::ActionCard {
                id: "card_temp".into(),
                title: "Run command?".into(),
                allow_reply: allow_reply.into(),
                cancel_reply: cancel_reply.into(),
                ..Default::default()
            });
            let _ = app.update(Message::StreamReceived(
                app.stream_seq,
                StreamEvent::Done(Box::new(done)),
            ));
            app.last_dispatched_request = None;
            app
        };

        let mut allow_app = setup_temp_card("  Approve now  ", "");
        assert!(allow_app.active_conv_id.is_none());
        let assistant_idx = allow_app.messages.len() - 1;
        let _ = allow_app.update(Message::SubmitActionCardReply(assistant_idx, true));
        assert!(!allow_app.messages[assistant_idx].awaiting_input);
        assert!(allow_app.is_streaming);
        let req = allow_app.last_dispatched_request.as_ref().unwrap();
        assert_eq!(req.conversation_id, "c_temp_1");
        assert_eq!(req.parent_request_id, "r_temp_1");
        assert_eq!(req.parent_response_id, "rc_temp_1");
        assert_eq!(req.text, "Approve now");
        assert!(req.temporary);

        let mut cancel_app = setup_temp_card("", "");
        let assistant_idx = cancel_app.messages.len() - 1;
        let _ = cancel_app.update(Message::SubmitActionCardReply(assistant_idx, false));
        assert!(!cancel_app.messages[assistant_idx].awaiting_input);
        let req = cancel_app.last_dispatched_request.as_ref().unwrap();
        assert_eq!(req.conversation_id, "c_temp_1");
        assert_eq!(req.text, "Cancel");

        let mut toggled_off = setup_temp_card("", "");
        let assistant_idx = toggled_off.messages.len() - 1;
        let count_before = toggled_off.messages.len();
        let _ = toggled_off.update(Message::ToggleTemporary);
        assert!(!toggled_off.temporary_chat);
        assert!(toggled_off.reply_target().0.is_empty());
        let _ = toggled_off.update(Message::SubmitActionCardReply(assistant_idx, true));
        assert!(toggled_off.messages[assistant_idx].awaiting_input);
        assert!(!toggled_off.is_streaming);
        assert_eq!(toggled_off.messages.len(), count_before);
        assert!(toggled_off.last_dispatched_request.is_none());

        let mut no_target = setup_temp_card("", "");
        let assistant_idx = no_target.messages.len() - 1;
        no_target.streaming_conv_id.clear();
        let count_before = no_target.messages.len();
        let _ = no_target.update(Message::SubmitActionCardReply(assistant_idx, true));
        assert!(no_target.messages[assistant_idx].awaiting_input);
        assert!(!no_target.is_streaming);
        assert_eq!(no_target.messages.len(), count_before);
        assert!(no_target.last_dispatched_request.is_none());

        let mut question_only = setup_temp_card("", "");
        let assistant_idx = question_only.messages.len() - 1;
        question_only.messages[assistant_idx].action_cards.clear();
        let count_before = question_only.messages.len();
        let _ = question_only.update(Message::SubmitActionCardReply(assistant_idx, true));
        assert!(question_only.messages[assistant_idx].awaiting_input);
        assert_eq!(question_only.messages.len(), count_before);
        assert!(question_only.last_dispatched_request.is_none());
    }

    #[test]
    fn apply_chunk_does_not_merge_empty_id_action_cards() {
        let (mut app, _) = App::new(true);
        app.messages.push(ChatMessage::user("go".into(), Vec::new()));
        app.messages
            .push(ChatMessage::model(String::new(), String::new(), String::new()));

        let mut first = dummy_chunk("", "");
        first.action_cards.push(crate::ipc::ActionCard {
            id: String::new(),
            title: "First card".into(),
            description: "First desc".into(),
            details_body: "first secret details".into(),
            allow_reply: "Allow first".into(),
            ..Default::default()
        });
        app.apply_chunk(&first, false);

        let mut second = dummy_chunk("", "");
        second.action_cards.push(crate::ipc::ActionCard {
            id: String::new(),
            description: "Second desc".into(),
            ..Default::default()
        });
        app.apply_chunk(&second, false);

        let card = &app.messages[1].action_cards[0];
        assert!(card.id.is_empty());
        assert_eq!(card.description, "Second desc");
        assert!(card.title.is_empty());
        assert!(card.details_body.is_empty());
        assert!(card.allow_reply.is_empty());
    }

    #[test]
    fn action_card_without_154_lists_every_tool_and_picks_none() {
        let mut msg = ChatMessage::model(String::new(), String::new(), String::new());
        msg.awaiting_input = true;
        msg.action_cards.push(crate::ipc::ActionCard {
            id: "c1".into(),
            ..Default::default()
        });
        // 실제 서버 순서: 허락을 기다리는 도구가 먼저, 허락이 필요 없는 도구가 나중에 온다.
        msg.status_text = "Preparing your note deletion".into();
        msg.tool_activities = vec![
            crate::ipc::RemoteToolActivity {
                id: "t1".into(),
                name: "Running MCP tool".into(),
                tool_name: "execute_mcp".into(),
                ..Default::default()
            },
            crate::ipc::RemoteToolActivity {
                id: "t2".into(),
                name: "Running command".into(),
                tool_name: "run_command".into(),
                explanation: "Reading hello.txt".into(),
                ..Default::default()
            },
        ];
        let d = crate::chat_view::resolve_action_card_display(&msg, true, Locale::En);
        assert_eq!(d.title, "Waiting for your reply");
        assert!(d.description.contains("did not say exactly"));
        assert!(
            d.details_body.contains("execute_mcp") && d.details_body.contains("Reading hello.txt")
        );

        msg.action_cards[0].title = "Delete note?".into();
        let d = crate::chat_view::resolve_action_card_display(&msg, true, Locale::En);
        assert_eq!(d.title, "Delete note?");
        assert!(d.details_body.is_empty() && !d.description.contains("hello.txt"));
        msg.action_cards[0].title.clear();
        let d = crate::chat_view::resolve_action_card_display(&msg, false, Locale::En);
        assert_eq!(d.title, "Action card");
        assert!(d.details_body.is_empty());
    }

    #[test]
    fn refresh_shortcut_and_auto_refresh_guards() {
        use iced::keyboard;
        use std::time::{Duration, Instant};

        assert!(super::is_refresh_shortcut(
            &keyboard::Key::Character("r".into()),
            keyboard::Modifiers::CTRL,
        ));
        assert!(super::is_refresh_shortcut(
            &keyboard::Key::Character("R".into()),
            keyboard::Modifiers::CTRL,
        ));
        assert!(super::is_refresh_shortcut(
            &keyboard::Key::Named(keyboard::key::Named::F5),
            keyboard::Modifiers::empty(),
        ));
        assert!(!super::is_refresh_shortcut(
            &keyboard::Key::Character("r".into()),
            keyboard::Modifiers::empty(),
        ));

        let now = Instant::now();
        let cooldown = Duration::from_millis(800);
        // 일치 세션 + 비스트리밍 + 유휴 -> 자동 갱신 허용
        assert!(super::should_auto_refresh_conversation(
            Some("c_1"),
            "c_1",
            true,
            false,
            false,
            None,
            now,
            cooldown,
        ));
        // 다른 대화방 -> 차단
        assert!(!super::should_auto_refresh_conversation(
            Some("c_1"),
            "c_2",
            true,
            false,
            false,
            None,
            now,
            cooldown,
        ));
        // 빈 session_id -> 차단
        assert!(!super::should_auto_refresh_conversation(
            Some("c_1"),
            "",
            true,
            false,
            false,
            None,
            now,
            cooldown,
        ));
        // 스트리밍 중 -> 차단
        assert!(!super::should_auto_refresh_conversation(
            Some("c_1"),
            "c_1",
            true,
            true,
            false,
            None,
            now,
            cooldown,
        ));
        // 이미 새로고침 진행 중(in-flight) -> 차단
        assert!(!super::should_auto_refresh_conversation(
            Some("c_1"),
            "c_1",
            true,
            false,
            true,
            None,
            now,
            cooldown,
        ));
        // 쿨다운 이내 연속 이벤트 -> 차단
        assert!(!super::should_auto_refresh_conversation(
            Some("c_1"),
            "c_1",
            true,
            false,
            false,
            Some(now - Duration::from_millis(200)),
            now,
            cooldown,
        ));
        // 쿨다운 경과 후 -> 허용
        assert!(super::should_auto_refresh_conversation(
            Some("c_1"),
            "c_1",
            true,
            false,
            false,
            Some(now - Duration::from_secs(2)),
            now,
            cooldown,
        ));
    }

    #[test]
    fn manual_and_sse_refresh_state_transitions_respect_streaming_guard() {
        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_live".into());
        app.is_streaming = true;

        // 스트리밍 중에는 수동 새로고침이 무시되어야 한다.
        let _ = app.update(Message::RefreshActiveConversation);
        assert!(!app.refreshing_conversation);

        // 스트리밍 중에는 SSE conversations_updated / turn_completed도 무시되어야 한다.
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_live".into(),
                tool_name: "conversations_updated".into(),
                phase: "status_changed".into(),
                ..ToolExecEvent::default()
            },
        )));
        assert!(!app.refreshing_conversation);

        // 스트리밍 종료 후 일치하는 turn_completed 수신 시 자동 새로고침 시작
        app.is_streaming = false;
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_live".into(),
                tool_name: "remote_session".into(),
                phase: "turn_completed".into(),
                ..ToolExecEvent::default()
            },
        )));
        assert!(app.refreshing_conversation);
        assert!(app.preserve_scroll_on_turns_load);

        // 번역 키 검증 (한/영)
        assert_eq!(
            crate::i18n::t(Locale::Ko, "서버 정책으로 차단됨 · PC 미도착"),
            "서버 정책으로 차단됨 · PC 미도착"
        );
        assert_eq!(
            crate::i18n::t(Locale::En, "서버 정책으로 차단됨 · PC 미도착"),
            "Blocked by server policy · Not received on PC"
        );
        assert_eq!(
            crate::i18n::t(Locale::En, "대화 새로고침 (Ctrl+R)"),
            "Refresh conversation (Ctrl+R)"
        );
    }

    #[test]
    fn trailing_auto_refresh_coalesces_inflight_and_cooldown_bursts() {
        use std::time::{Duration, Instant};
        let now = Instant::now();
        let cooldown = Duration::from_millis(800);
        assert_eq!(
            super::decide_auto_refresh_conversation(
                Some("c_1"),
                "c_1",
                true,
                false,
                true,
                None,
                now,
                cooldown,
            ),
            super::AutoRefreshDecision::DeferUntilIdle
        );
        assert_eq!(
            super::decide_auto_refresh_conversation(
                Some("c_1"),
                "c_1",
                true,
                true,
                false,
                None,
                now,
                cooldown,
            ),
            super::AutoRefreshDecision::DeferUntilIdle
        );
        assert_eq!(
            super::decide_auto_refresh_conversation(
                Some("c_1"),
                "c_1",
                true,
                false,
                false,
                Some(now - Duration::from_millis(200)),
                now,
                cooldown,
            ),
            super::AutoRefreshDecision::DeferFor(Duration::from_millis(600))
        );

        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_burst".into());

        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_burst".into(),
                tool_name: "remote_session".into(),
                phase: "turn_completed".into(),
                ..ToolExecEvent::default()
            },
        )));
        assert!(app.refreshing_conversation);
        let first_seq = app.conv_load_seq;

        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_burst".into(),
                tool_name: "conversations_updated".into(),
                phase: "status_changed".into(),
                ..ToolExecEvent::default()
            },
        )));
        assert!(app.pending_conv_refresh);
        assert_eq!(app.conv_load_seq, first_seq);

        let user_only_turns = crate::ipc::ListTurnsResponse {
            turns: vec![crate::ipc::ConversationTurn {
                request_id: "r_1".into(),
                user_text: "Build me a personal finance tracker app.".into(),
                ..Default::default()
            }],
        };
        let _ = app.update(Message::TurnsLoaded(
            first_seq,
            "c_burst".into(),
            Ok(user_only_turns),
        ));
        assert!(!app.refreshing_conversation);
        assert!(app.pending_conv_refresh);
        let timer_seq = app
            .pending_conv_refresh_timer_seq
            .expect("cooldown trailing refresh timer must be scheduled");

        for _ in 0..4 {
            let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
                ToolExecEvent {
                    session_id: "c_burst".into(),
                    tool_name: "conversations_updated".into(),
                    phase: "status_changed".into(),
                    ..ToolExecEvent::default()
                },
            )));
        }
        assert_eq!(app.pending_conv_refresh_timer_seq, Some(timer_seq));

        app.last_conv_refresh_at = Some(Instant::now() - Duration::from_secs(2));
        let _ = app.update(Message::DeferredConversationRefreshDue(
            timer_seq,
            "c_burst".into(),
        ));
        assert!(app.refreshing_conversation);
        assert!(!app.pending_conv_refresh);
        assert_eq!(app.pending_conv_refresh_timer_seq, None);
        assert_eq!(app.conv_load_seq, first_seq + 1);
    }

    #[test]
    fn switching_conversation_cancels_stale_deferred_refresh() {
        use std::time::Instant;
        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_old".into());
        app.last_conv_refresh_at = Some(Instant::now());

        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_old".into(),
                tool_name: "conversations_updated".into(),
                phase: "status_changed".into(),
                ..ToolExecEvent::default()
            },
        )));
        let stale_timer = app
            .pending_conv_refresh_timer_seq
            .expect("timer must be scheduled");

        let _ = app.update(Message::SelectConversation(
            "c_new".into(),
            "New chat".into(),
        ));
        assert!(!app.pending_conv_refresh);
        assert_eq!(app.pending_conv_refresh_timer_seq, None);
        app.loading_history = false;
        let seq_before = app.conv_load_seq;

        let _ = app.update(Message::DeferredConversationRefreshDue(
            stale_timer,
            "c_old".into(),
        ));
        assert!(!app.refreshing_conversation);
        assert_eq!(app.conv_load_seq, seq_before);
    }

    #[test]
    fn stream_error_flushes_pending_refresh_and_done_clears_or_refreshes_empty() {
        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_stream".into());
        app.is_streaming = true;
        app.stream_seq = 1;

        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_stream".into(),
                tool_name: "remote_session".into(),
                phase: "turn_completed".into(),
                ..ToolExecEvent::default()
            },
        )));
        assert!(!app.refreshing_conversation);
        assert!(app.pending_conv_refresh);

        let _ = app.update(Message::StreamReceived(
            1,
            StreamEvent::Error("context canceled".into()),
        ));
        assert!(!app.is_streaming);
        assert!(app.refreshing_conversation);
        assert!(!app.pending_conv_refresh);

        app.refreshing_conversation = false;
        app.is_streaming = true;
        app.stream_seq = 2;
        app.messages.push(ChatMessage::model(
            String::new(),
            String::new(),
            String::new(),
        ));
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_stream".into(),
                tool_name: "conversations_updated".into(),
                phase: "status_changed".into(),
                ..ToolExecEvent::default()
            },
        )));
        assert!(app.pending_conv_refresh);
        let seq_before_done = app.conv_load_seq;
        let _ = app.update(Message::StreamReceived(
            2,
            StreamEvent::Done(Box::new(dummy_chunk("", "final answer"))),
        ));
        assert!(!app.pending_conv_refresh);
        assert_eq!(app.conv_load_seq, seq_before_done);

        app.is_streaming = true;
        app.stream_seq = 3;
        app.messages.push(ChatMessage::model(
            String::new(),
            String::new(),
            String::new(),
        ));
        let _ = app.update(Message::StreamReceived(
            3,
            StreamEvent::Done(Box::new(dummy_chunk("", ""))),
        ));
        assert_eq!(app.conv_load_seq, seq_before_done + 1);
    }

    #[test]
    fn a_turn_stopped_on_another_device_ends_as_stopped() {
        for aborted in [false, true] {
            let (mut app, _) = App::new(true);
            app.is_streaming = true;
            app.stream_seq = 1;
            app.messages.push(ChatMessage::model(String::new(), String::new(), String::new()));
            let progress = ChatStreamChunk { status_text: "명령을 기다리는 중".into(), ..dummy_chunk("", "") };
            let _ = app.update(Message::StreamReceived(1, StreamEvent::Chunk(Box::new(progress))));
            assert!(app.is_streaming && !app.messages[0].aborted);

            let done = ChatStreamChunk { aborted, ..dummy_chunk("", "여기까지 했어요") };
            let _ = app.update(Message::StreamReceived(1, StreamEvent::Done(Box::new(done))));
            assert!(!app.is_streaming);
            assert_eq!(app.messages[0].aborted, aborted);
        }
    }

    #[test]
    fn failed_send_is_not_wiped_by_a_refresh_left_over_from_a_stopped_turn() {
        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_stop".into());
        app.is_streaming = true;
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_stop".into(),
                tool_name: "conversations_updated".into(),
                phase: "status_changed".into(),
                ..ToolExecEvent::default()
            },
        )));
        let _ = app.update(Message::AbortStream);

        app.composer = iced::widget::text_editor::Content::with_text("summarize this file");
        let _ = app.update(Message::SendPrompt);
        assert!(app.is_streaming);
        let seq = app.conv_load_seq;
        let _ = app.update(Message::StreamReceived(
            app.stream_seq,
            StreamEvent::Error("attachment is over 20MB".into()),
        ));
        assert!(!app.refreshing_conversation, "서버에 없는 질문이라 다시 읽으면 화면에서 사라진다");
        assert_eq!(app.conv_load_seq, seq);
        assert!(app.messages.iter().any(|m| m.raw_text == "summarize this file"));
    }

    #[test]
    fn sidebar_in_progress_transitions_and_pulse_timer_guard() {
        let (mut app, _) = App::new(true);
        app.conversations = vec![
            crate::ipc::ConversationSummary {
                conversation_id: "c_dummy_1".into(),
                title: "Sample chat 1".into(),
                has_unread: true,
                ..Default::default()
            },
            crate::ipc::ConversationSummary {
                conversation_id: "c_dummy_2".into(),
                title: "Sample chat 2".into(),
                ..Default::default()
            },
        ];

        // 1) 초기 유휴 상태: 진행 중 대화 0건 -> 펄스 타이머 비활성 조건
        assert!(!app.has_any_in_progress_conversation());
        assert!(!app.is_conv_summary_in_progress(&app.conversations[0]));
        assert!(!app.is_conv_summary_in_progress(&app.conversations[1]));

        // 2) 유휴 세션(active_sessions에만 있고 running_sessions에는 없음)은 오탐 금지
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Status(
            crate::ipc::RemoteStatusSnapshot {
                active_sessions: vec!["c_dummy_1".into()],
                running_sessions: vec![],
                ..Default::default()
            },
        )));
        assert!(!app.has_any_in_progress_conversation());
        assert!(!app.is_conv_summary_in_progress(&app.conversations[0]));

        // 3) 원격 도구 started 이벤트 수신 시 진행 중으로 전이 + 펄스 타이머 활성 조건 충족
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_dummy_1".into(),
                tool_name: "view_file".into(),
                phase: "started".into(),
                ..ToolExecEvent::default()
            },
        )));
        assert!(app.has_any_in_progress_conversation());
        assert!(app.is_conv_summary_in_progress(&app.conversations[0]));
        assert!(!app.is_conv_summary_in_progress(&app.conversations[1]));

        // ConvFilter::InProgress에 원격 실행 중인 대화방도 포함되어야 함
        app.conv_filter = crate::ConvFilter::InProgress;
        let filtered = app.filtered_conversations();
        assert_eq!(filtered.len(), 1);
        assert_eq!(filtered[0].conversation_id, "c_dummy_1");

        // 4) PulseTick이 4단계(0->1->2->3->0)로 순환
        assert_eq!(app.in_progress_pulse_phase, 0);
        let _ = app.update(Message::PulseTick);
        assert_eq!(app.in_progress_pulse_phase, 1);
        let _ = app.update(Message::PulseTick);
        assert_eq!(app.in_progress_pulse_phase, 2);
        let _ = app.update(Message::PulseTick);
        assert_eq!(app.in_progress_pulse_phase, 3);
        let _ = app.update(Message::PulseTick);
        assert_eq!(app.in_progress_pulse_phase, 0);

        // 5) 단일 도구 finished만으로는 턴이 아직 끝나지 않았으므로 진행 중 유지
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_dummy_1".into(),
                tool_name: "view_file".into(),
                phase: "finished".into(),
                ..ToolExecEvent::default()
            },
        )));
        assert!(app.is_conv_summary_in_progress(&app.conversations[0]));

        // 6) turn_completed 수신 시 즉시 해제 + 펄스 타이머 비활성 조건 복귀
        let _ = app.update(Message::RemoteEventReceived(RemoteEvent::Tool(
            ToolExecEvent {
                session_id: "c_dummy_1".into(),
                tool_name: "remote_session".into(),
                phase: "turn_completed".into(),
                ..ToolExecEvent::default()
            },
        )));
        assert!(!app.is_conv_summary_in_progress(&app.conversations[0]));
        assert!(!app.has_any_in_progress_conversation());

        // 7) 로컬 UI 스트리밍 중인 대화방도 진행 중으로 표시
        app.active_conv_id = Some("c_dummy_2".into());
        app.is_streaming = true;
        assert!(app.has_any_in_progress_conversation());
        assert!(app.is_conv_summary_in_progress(&app.conversations[1]));
        app.is_streaming = false;
        assert!(!app.has_any_in_progress_conversation());
    }

    #[test]
    fn 로딩_가시성_판별_및_완료_오류시_즉시_해제() {
        use super::{
            ActiveSection, BotsResponse, ChatMessage, GeneratedImage, HealthResponse, LibraryEntry,
            LibraryResponse, ListConversationsResponse, ListSkillsResponse, ModelsResponse,
            NotebooksResponse, Role, SchedulesResponse, UsageInfo, markdown_view,
        };
        use iced::window;

        let (mut app, _) = App::new(true);
        // 창이 트레이로 숨겨져 있으면 어떤 로딩 플래그가 켜져 있어도 프레임 구독 금지
        assert!(app.daemon_connecting);
        assert!(app.conversations_loading);
        assert!(!app.is_loading_visible());

        // 창을 열면 초기 데몬 연결·대화 목록 로딩 때문에 활성
        let win_id = window::Id::unique();
        app.main_window = Some(win_id);
        assert!(app.is_loading_visible());

        // 오류 응답이 와도 로딩 플래그는 즉시 해제되어 유휴 리소스 0으로 복귀
        let _ = app.update(Message::HealthLoaded(Err("down".into())));
        let _ = app.update(Message::ConversationsLoaded(Err("fail".into())));
        assert!(!app.daemon_connecting);
        assert!(!app.conversations_loading);
        assert!(
            !app.is_loading_visible(),
            "초기 연결·목록 로딩 오류 후에는 애니메이션 구독이 즉시 꺼져야 함"
        );

        // 비활성 섹션의 로딩 플래그(bots/notebooks/schedules/usage/models)는 현재 Chat 화면에서 구독을 켜지 않음
        assert!(app.bots_loading);
        assert!(app.notebooks_loading);
        assert!(app.schedules_loading);
        assert!(app.usage_loading);
        assert!(app.models_loading);
        assert!(!app.is_loading_visible());

        // 1) Chat 이력 로딩 + 새로고침
        app.loading_history = true;
        assert!(app.is_main_content_loading());
        assert!(app.is_loading_visible());
        app.loading_history = false;
        app.refreshing_conversation = true;
        assert!(app.is_main_content_loading());
        assert!(app.is_loading_visible());
        app.refreshing_conversation = false;
        assert!(!app.is_loading_visible());

        // 2) 스트리밍 본문 대기 중 -> 본문 도착 시 즉시 해제
        app.is_streaming = true;
        app.messages
            .push(ChatMessage::model(String::new(), String::new(), String::new()));
        assert!(app.is_loading_visible());
        app.messages[0].raw_text = "첫 토큰".into();
        assert!(!app.is_loading_visible());
        app.is_streaming = false;

        // 3) 채팅 내 생성 이미지 inflight -> 완료/오류 시 해제
        let img_url = "https://example.com/gen.png".to_string();
        let img_key = markdown_view::generated_image_cache_key(&img_url);
        app.messages[0].generated_images.push(GeneratedImage {
            url: img_url,
            title: "t".into(),
            placeholder_id: String::new(),
        });
        app.inflight_image_keys.insert(img_key.clone());
        assert!(app.is_loading_visible());
        let _ = app.update(Message::LibraryImageLoaded(img_key, Err("404".into())));
        assert!(!app.is_loading_visible());

        // 4) 섹션별 로딩 켜짐 및 응답(Ok/Err) 해제
        let _ = app.update(Message::SwitchSection(ActiveSection::Library));
        assert!(app.is_main_content_loading());
        assert!(app.is_loading_visible());
        let lib_img: LibraryEntry = serde_json::from_str(
            r#"{"id":"img_1","kind":"image","title":"Img","url":"https://example.com/1.png"}"#,
        )
        .unwrap();
        let _ = app.update(Message::LibraryLoaded(Ok(LibraryResponse {
            items: vec![lib_img],
        })));
        // preload_library_images가 img_1을 inflight에 등록 -> 로딩 완료 시 해제
        assert!(app.is_loading_visible());
        let _ = app.update(Message::LibraryImageLoaded("img_1".into(), Err("err".into())));
        assert!(!app.is_loading_visible());

        let _ = app.update(Message::SwitchSection(ActiveSection::Schedules));
        assert!(app.is_loading_visible());
        let _ = app.update(Message::SchedulesLoaded(Ok(SchedulesResponse {
            schedules: Vec::new(),
            recommended: Vec::new(),
        })));
        assert!(!app.is_loading_visible());
        app.running_schedule_id = Some("s1".into());
        assert!(app.is_loading_visible());
        app.running_schedule_id = None;
        assert!(!app.is_loading_visible());

        let _ = app.update(Message::SwitchSection(ActiveSection::Notebooks));
        assert!(app.is_loading_visible());
        let _ = app.update(Message::NotebooksLoaded(Ok(NotebooksResponse {
            notebooks: Vec::new(),
        })));
        assert!(!app.is_loading_visible());

        let _ = app.update(Message::SwitchSection(ActiveSection::GemsHub));
        assert!(app.is_loading_visible());
        let _ = app.update(Message::BotsLoaded(Ok(BotsResponse {
            bots: Vec::new(),
        })));
        assert!(!app.is_loading_visible());

        let _ = app.update(Message::SwitchSection(ActiveSection::UsageLimits));
        assert!(app.is_loading_visible());
        let _ = app.update(Message::UsageLoaded(Ok(UsageInfo {
            buckets: vec![
                crate::ipc::UsageBucket {
                    bucket_type: 2,
                    label: "주간 한도".into(),
                    used_ratio: 0.05,
                    ..crate::ipc::UsageBucket::default()
                },
                crate::ipc::UsageBucket {
                    bucket_type: 1,
                    label: "현재 사용량".into(),
                    used_ratio: 0.02,
                    ..crate::ipc::UsageBucket::default()
                },
            ],
            ..UsageInfo::default()
        })));
        assert!(!app.is_loading_visible());
        let bucket_types: Vec<i32> = app
            .usage_info
            .as_ref()
            .unwrap()
            .buckets
            .iter()
            .map(|b| b.bucket_type)
            .collect();
        assert_eq!(bucket_types, vec![1, 2]);

        let _ = app.update(Message::SwitchSection(ActiveSection::Personalize));
        let _ = app.update(Message::SetPersonalizeTab("skills".into()));
        assert!(app.is_loading_visible());
        let _ = app.update(Message::SkillsLoaded(Ok(ListSkillsResponse::default())));
        assert!(!app.is_loading_visible());

        // 5) 모델 팝오버·검색 모달·설정 모달
        let _ = app.update(Message::SwitchSection(ActiveSection::Chat));
        app.model_menu_open = true;
        assert!(app.is_loading_visible());
        let _ = app.update(Message::ModelsLoaded(Ok(ModelsResponse {
            mode_picker_title: String::new(),
            tier: String::new(),
            models: Vec::new(),
        })));
        assert!(!app.is_loading_visible());
        app.model_menu_open = false;

        app.search_modal_open = true;
        app.search_loading = true;
        assert!(app.is_loading_visible());
        app.search_modal_open = false;
        assert!(!app.is_loading_visible());
        app.search_loading = false;

        app.settings_modal_open = true;
        app.remote_busy = true;
        assert!(app.is_loading_visible());
        app.remote_busy = false;
        assert!(!app.is_loading_visible());

        // HealthLoaded(Ok) 정상 연결 확인
        app.daemon_connecting = true;
        assert!(app.is_loading_visible());
        let _ = app.update(Message::HealthLoaded(Ok(HealthResponse {
            ok: true,
            device_name: "host".into(),
            device_id: String::new(),
        })));
        assert!(!app.daemon_connecting);
        assert!(!app.is_loading_visible());
        let _ = app.update(Message::ConversationsLoaded(Ok(ListConversationsResponse {
            conversations: Vec::new(),
            next_page_token: String::new(),
        })));
        assert!(!app.is_loading_visible());
        assert_eq!(app.messages[0].role, Role::Model);
    }

    #[test]
    fn 로딩_프레임_위상_진행_및_중단후_재시작() {
        use std::time::{Duration, Instant};

        let (mut app, _) = App::new(true);
        let t0 = Instant::now();

        let _ = app.update(Message::LoadingFrame(t0));
        assert!((app.loading_phase - 0.0).abs() < 1e-4);

        let _ = app.update(Message::LoadingFrame(t0 + Duration::from_millis(400)));
        assert!(
            app.loading_phase > 0.25 && app.loading_phase < 0.30,
            "400ms 경과 위상={}",
            app.loading_phase
        );

        // 500ms 이상 멈췄다 재개되면 주기를 0부터 새로 시작
        let _ = app.update(Message::LoadingFrame(t0 + Duration::from_millis(1200)));
        assert!(
            (app.loading_phase - 0.0).abs() < 1e-4,
            "500ms 이상 공백 후 재개 시 위상이 0으로 초기화되어야 함"
        );
    }

    #[test]
    fn 로딩_상태별_전체_뷰_라이트_다크_렌더_검증() {
        use super::{ActiveSection, AppTheme, ChatMessage, ThemeMode};
        use iced::window;

        let win_id = window::Id::unique();
        for mode in [ThemeMode::Light, ThemeMode::Dark] {
            let (mut app, _) = App::new(true);
            app.main_window = Some(win_id);
            app.set_palette(AppTheme::load_with_mode(mode, mode == ThemeMode::Dark));
            app.loading_phase = 0.42;

            // 초기 연결 중 + 사이드바 목록 로딩 + 채팅 이력 스켈레톤
            app.loading_history = true;
            let _ = app.view(win_id);

            // 스트리밍 대기 미니 스피너
            app.loading_history = false;
            app.is_streaming = true;
            app.messages
                .push(ChatMessage::model(String::new(), String::new(), String::new()));
            let _ = app.view(win_id);
            app.is_streaming = false;

            // 각 대형 섹션 스켈레톤
            for sec in [
                ActiveSection::Library,
                ActiveSection::Schedules,
                ActiveSection::Notebooks,
                ActiveSection::GemsHub,
                ActiveSection::Gem("missing_bot".into()),
                ActiveSection::UsageLimits,
                ActiveSection::Personalize,
            ] {
                app.active_section = sec;
                app.library_loading = true;
                app.schedules_loading = true;
                app.notebooks_loading = true;
                app.bots_loading = true;
                app.usage_loading = true;
                app.personalize_tab = "skills".into();
                app.skills_loading = true;
                let _ = app.view(win_id);
            }

            // 검색 모달 · 설정 모달 · 모델 팝오버 로딩 렌더
            app.active_section = ActiveSection::Chat;
            app.search_modal_open = true;
            app.search_loading = true;
            let _ = app.view(win_id);
            app.search_modal_open = false;

            app.settings_modal_open = true;
            app.remote_busy = true;
            let _ = app.view(win_id);
            app.settings_modal_open = false;

            app.model_menu_open = true;
            app.models_loading = true;
            let _ = app.view(win_id);
        }
    }

    #[test]
    fn 클립보드_이미지_첨부_및_텍스트_폴백_동작() {
        use super::ActiveSection;
        let (mut app, _) = App::new(true);
        assert!(app.can_paste_clipboard_image_globally());
        app.search_modal_open = true;
        assert!(!app.can_paste_clipboard_image_globally());
        app.search_modal_open = false;
        app.active_section = ActiveSection::Library;
        assert!(!app.can_paste_clipboard_image_globally());
        app.active_section = ActiveSection::Chat;
        assert!(app.can_paste_clipboard_image_globally());

        let img_path = std::path::PathBuf::from("/tmp/gemini-clipboard-test.png");
        let _ = app.update(Message::ClipboardImageRead {
            result: Ok(Some(img_path.clone())),
            fallback_to_editor: true,
        });
        assert_eq!(app.attached_files, vec![img_path]);
        assert!(app.toast.is_some());

        let _ = app.update(Message::ClipboardTextPasted(Some("hello @skill".into())));
        assert_eq!(app.composer.text().trim(), "hello @skill");
        assert!(app.composer_has_text);
        assert_eq!(app.mention_query.as_deref(), Some("skill"));
    }

    #[test]
    fn 대화_갱신_시_도구활동_및_사고과정_접기펴기_상태_유지() {
        use crate::ipc::{ConversationTurn, ListTurnsResponse, RemoteToolActivity};

        let make_turn = |req_id: &str, resp_id: &str, tool_count: usize| ConversationTurn {
            request_id: req_id.into(),
            response_id: resp_id.into(),
            user_text: format!("질문 {req_id}"),
            model_text: String::new(),
            thoughts: "생각 중".into(),
            tool_activities: (0..tool_count)
                .map(|i| RemoteToolActivity {
                    id: format!("t_{i}"),
                    name: format!("tool_{i}"),
                    ..Default::default()
                })
                .collect(),
            timestamp_unix: 100,
            ..Default::default()
        };

        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_tools".into());
        app.conv_load_seq = 1;

        // 1) 초기 로드: 3개 모델 턴 (req+resp 있음, req만 있음, ID 없음)
        let _ = app.update(Message::TurnsLoaded(
            1,
            "c_tools".into(),
            Ok(ListTurnsResponse {
                turns: vec![
                    make_turn("r_1", "rc_1", 2),
                    make_turn("r_2", "rc_2_old", 3),
                    make_turn("", "", 1),
                ],
            }),
        ));
        // 사용자/모델 번갈아 6개 메시지: 모델 인덱스는 1, 3, 5
        assert_eq!(app.messages.len(), 6);
        assert_eq!(app.messages[1].tools_expanded, None);
        assert_eq!(app.messages[1].thoughts_expanded, None);

        let _ = app.update(Message::ToggleMessageTools(1));
        let _ = app.update(Message::ToggleMessageThoughts(1));
        let _ = app.update(Message::ToggleMessageTools(3));
        let _ = app.update(Message::ToggleMessageTools(5));
        assert_eq!(app.messages[1].tools_expanded, Some(true));
        assert_eq!(app.messages[1].thoughts_expanded, Some(true));
        assert_eq!(app.messages[3].tools_expanded, Some(true));
        assert_eq!(app.messages[5].tools_expanded, Some(true));

        // 3) 대화 갱신(TurnsLoaded): 도구 개수가 늘고 2번 턴 response_id 변경, 3번 턴에 ID가 새로 부여됨
        let _ = app.update(Message::TurnsLoaded(
            1,
            "c_tools".into(),
            Ok(ListTurnsResponse {
                turns: vec![
                    make_turn("r_1", "rc_1", 5),
                    make_turn("r_2", "rc_2_new", 10),
                    make_turn("r_3", "rc_3", 53),
                ],
            }),
        ));
        assert_eq!(app.messages[1].tools_expanded, Some(true));
        assert_eq!(app.messages[1].thoughts_expanded, Some(true));
        assert_eq!(app.messages[3].tools_expanded, Some(true));
        assert_eq!(app.messages[5].tools_expanded, Some(true));

        // 4) 사용자가 5번 모델 도구 활동을 다시 접음(Some(false)) -> 재갱신 시 접힘 상태도 유지
        let _ = app.update(Message::ToggleMessageTools(5));
        assert_eq!(app.messages[5].tools_expanded, Some(false));
        let _ = app.update(Message::TurnsLoaded(
            1,
            "c_tools".into(),
            Ok(ListTurnsResponse {
                turns: vec![
                    make_turn("r_1", "rc_1", 5),
                    make_turn("r_2", "rc_2_new", 10),
                    make_turn("r_3", "rc_3", 54),
                ],
            }),
        ));
        assert_eq!(app.messages[5].tools_expanded, Some(false));

        // 5) 다른 대화로 전환(SelectConversation) 후 로드 시에는 기본 상태로 초기화
        let _ = app.update(Message::SelectConversation("c_other".into(), "Other".into()));
        let next_seq = app.conv_load_seq;
        let _ = app.update(Message::TurnsLoaded(
            next_seq,
            "c_other".into(),
            Ok(ListTurnsResponse {
                turns: vec![make_turn("r_other", "rc_other", 2)],
            }),
        ));
        assert_eq!(app.messages[1].tools_expanded, None);
        assert_eq!(app.messages[1].thoughts_expanded, None);
    }

    #[test]
    fn 사고과정은_기본으로_접히고_펼침_상태는_대화갱신_후에도_유지된다() {
        use crate::ipc::{ConversationTurn, ListTurnsResponse};

        let make_turn = |req_id: &str, resp_id: &str| ConversationTurn {
            request_id: req_id.into(),
            response_id: resp_id.into(),
            user_text: format!("질문 {req_id}"),
            model_text: "본문".into(),
            thoughts: "생각".into(),
            timestamp_unix: 100,
            ..Default::default()
        };

        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_thoughts".into());
        app.conv_load_seq = 1;
        let _ = app.update(Message::TurnsLoaded(
            1,
            "c_thoughts".into(),
            Ok(ListTurnsResponse {
                turns: vec![make_turn("r_1", "rc_1")],
            }),
        ));

        assert_eq!(app.messages[1].thoughts_expanded, None);
        assert!(!app.messages[1].thoughts_expanded.unwrap_or(false));

        // 작업 시간은 이 앱만 안다. 끝난 답을 다시 읽어도 "N초 동안 작업함"이 남아야 한다.
        app.messages[1].worked_secs = Some(56);
        let _ = app.update(Message::TurnsLoaded(
            1,
            "c_thoughts".into(),
            Ok(ListTurnsResponse {
                turns: vec![make_turn("r_1", "rc_1"), make_turn("r_2", "rc_2")],
            }),
        ));
        assert_eq!(app.messages[1].worked_secs, Some(56));
        assert_eq!(app.messages[3].worked_secs, None);

        let _ = app.update(Message::ToggleMessageThoughts(1));
        assert_eq!(app.messages[1].thoughts_expanded, Some(true));

        let _ = app.update(Message::TurnsLoaded(
            1,
            "c_thoughts".into(),
            Ok(ListTurnsResponse {
                turns: vec![make_turn("r_1", "rc_1")],
            }),
        ));
        assert_eq!(app.messages[1].thoughts_expanded, Some(true));
    }

    #[test]
    fn 스트리밍_도구_실행_중에도_사용자_접기_펴기_토글_반영() {
        let (mut app, _) = App::new(true);
        app.is_streaming = true;
        app.remote_status.current_tool = "run_command".into();
        app.messages.push(ChatMessage::user("hi".into(), vec![]));
        app.messages.push(ChatMessage::model(String::new(), String::new(), "gemini".into()));

        // 기본값 None: live_tool_running 중이므로 화면엔 펼쳐진 상태 -> 토글하면 Some(false)로 접혀야 한다
        assert_eq!(app.messages[1].tools_expanded, None);
        let _ = app.update(Message::ToggleMessageTools(1));
        assert_eq!(app.messages[1].tools_expanded, Some(false));

        // 다시 토글하면 Some(true)로 펼쳐짐
        let _ = app.update(Message::ToggleMessageTools(1));
        assert_eq!(app.messages[1].tools_expanded, Some(true));
    }

    #[test]
    fn 새로고침_배너_모달_사이드바_토글시_채팅_스크롤_상태_및_뷰_일관성() {
        let (mut app, _) = App::new(true);
        let win_id = iced::window::Id::unique();
        app.main_window = Some(win_id);
        app.active_conv_id = Some("c_scroll".into());
        app.messages.push(ChatMessage::user("질문".into(), vec![]));
        app.messages.push(ChatMessage::model(
            "충분히 긴 응답 본문".into(),
            String::new(),
            "gemini".into(),
        ));

        // 1) 상단 진행선·배너·팝오버·모달·사이드바 토글 전후 view()가 고정 슬롯 구조로 정상 빌드됨
        let _ = app.view(win_id);
        app.refreshing_conversation = true;
        let _ = app.view(win_id);
        app.refreshing_conversation = false;
        app.file_hovering = true;
        app.error_banner = Some("일시 오류".into());
        app.temporary_chat = true;
        let _ = app.view(win_id);
        app.file_hovering = false;
        app.error_banner = None;
        app.temporary_chat = false;
        app.chat_scrolled_up = true;
        app.model_menu_open = true;
        let _ = app.view(win_id);
        app.model_menu_open = false;
        app.search_modal_open = true;
        let _ = app.view(win_id);
        app.search_modal_open = false;
        app.sidebar_open = false;
        let _ = app.view(win_id);
        app.sidebar_open = true;
        let _ = app.view(win_id);

        // 2) 새 프롬프트 전송 시 이전 스크롤·새로고침 잔여 플래그가 초기화되어야 한다
        app.chat_scrolled_up = true;
        app.refreshing_conversation = true;
        app.preserve_scroll_on_turns_load = true;
        let _ = app.dispatch_prompt("새 질문".into(), vec![]);
        assert!(!app.chat_scrolled_up);
        assert!(!app.refreshing_conversation);
        assert!(!app.preserve_scroll_on_turns_load);

        // 3) 스트림 완료 시 chat_scrolled_up이 false로 정리되어 후속 SSE 새로고침에서도 맨 아래 유지
        app.chat_scrolled_up = true;
        let seq = app.stream_seq;
        let done_chunk: ChatStreamChunk = serde_json::from_str(
            r#"{"type":"done","conversation_id":"c_scroll","text":"응답 완료","done":true}"#,
        )
        .unwrap();
        let _ = app.update(Message::StreamReceived(
            seq,
            StreamEvent::Done(Box::new(done_chunk)),
        ));
        assert!(!app.is_streaming);
        assert!(!app.chat_scrolled_up);
    }

    #[test]
    fn 긴_에러_배너_정규화_및_대화목록_재조회_성공시_배너_해제() {
        use super::ListConversationsResponse;
        use std::borrow::Cow;

        let short = "대화 목록 조회 실패: 일시적 오류";
        assert!(matches!(
            crate::chat_view::format_error_banner_text(short),
            Cow::Borrowed(s) if s == short
        ));

        let long_raw = format!("line1\n\tline2 {}", "x".repeat(300));
        let formatted = crate::chat_view::format_error_banner_text(&long_raw);
        assert!(!formatted.contains('\n'));
        assert!(formatted.ends_with('…'));
        assert!(formatted.chars().count() <= 241);

        let (mut app, _) = App::new(true);
        let _ = app.update(Message::ConversationsLoaded(Err("일시적 타임아웃".into())));
        assert!(app.error_banner.is_some());

        let _ = app.update(Message::ConversationsLoaded(Ok(ListConversationsResponse {
            conversations: vec![],
            next_page_token: String::new(),
        })));
        assert!(app.error_banner.is_none());

        // 다른 종류의 에러 배너는 대화 목록 성공으로 덮어 지우지 않는다.
        app.error_banner = Some("스트리밍 오류: 연결 끊김".into());
        let _ = app.update(Message::ConversationsLoaded(Ok(ListConversationsResponse {
            conversations: vec![],
            next_page_token: String::new(),
        })));
        assert_eq!(app.error_banner.as_deref(), Some("스트리밍 오류: 연결 끊김"));
    }

    fn ctrl_c_event() -> iced::Event {
        iced::Event::Keyboard(iced::keyboard::Event::KeyPressed {
            key: iced::keyboard::Key::Character("c".into()),
            modified_key: iced::keyboard::Key::Character("c".into()),
            physical_key: iced::keyboard::key::Physical::Code(iced::keyboard::key::Code::KeyC),
            location: iced::keyboard::Location::Standard,
            modifiers: iced::keyboard::Modifiers::CTRL,
            text: None,
            repeat: false,
        })
    }

    fn drag_and_copy(app: &App, start: iced::Point, end: iced::Point) -> Vec<String> {
        let settings = iced_test::core::Settings {
            default_font: crate::theme::font_regular(),
            ..iced_test::core::Settings::default()
        };
        let mut sim = iced_test::Simulator::with_size(
            settings,
            iced::Size::new(app.window_width, app.window_height),
            app.view(iced::window::Id::unique()),
        );
        sim.point_at(start);
        sim.simulate([iced::Event::Mouse(iced::mouse::Event::ButtonPressed(
            iced::mouse::Button::Left,
        ))]);
        sim.point_at(end);
        sim.simulate([
            iced::Event::Mouse(iced::mouse::Event::CursorMoved { position: end }),
            iced::Event::Mouse(iced::mouse::Event::ButtonReleased(
                iced::mouse::Button::Left,
            )),
            ctrl_c_event(),
        ]);
        sim.into_messages()
            .filter_map(|m| match m {
                Message::CopyText(s) => Some(s),
                _ => None,
            })
            .collect()
    }

    fn press_ctrl_c(app: &App) -> Vec<String> {
        let settings = iced_test::core::Settings {
            default_font: crate::theme::font_regular(),
            ..iced_test::core::Settings::default()
        };
        let mut sim = iced_test::Simulator::with_size(
            settings,
            iced::Size::new(app.window_width, app.window_height),
            app.view(iced::window::Id::unique()),
        );
        sim.simulate([ctrl_c_event()]);
        sim.into_messages()
            .filter_map(|m| match m {
                Message::CopyText(s) => Some(s),
                _ => None,
            })
            .collect()
    }

    #[test]
    fn canvas_selection_works_with_chat_behind_raw_and_markdown() {
        use super::TurnArtifact;

        let (mut app, _) = App::new(true);
        app.daemon_connected = true;
        app.daemon_connecting = false;
        app.window_width = 1230.0;
        app.window_height = 900.0;
        app.active_conv_id = Some("c_canvas_bg".into());
        app.messages.push(ChatMessage::user(
            "Background chat message that remains mounted under the canvas modal.".into(),
            Vec::new(),
        ));
        let mut model_msg = ChatMessage::model(
            "Background model reply with enough lines to stay behind the modal.\n\nSecond line."
                .into(),
            String::new(),
            "Gemini".into(),
        );
        model_msg.set_artifacts(vec![
            TurnArtifact {
                id: "art_code".into(),
                title: "fib.rs".into(),
                language: "rust".into(),
                content: "pub fn canvas_alpha(n: u32) -> u64 {\n    let beta = n as u64;\n    beta + 1\n}"
                    .into(),
                url: String::new(),
            },
            TurnArtifact {
                id: "art_md".into(),
                title: "notes.md".into(),
                language: "markdown".into(),
                content: "# Canvas Title\n\nFirst paragraph with selectable canvas text.\n\nSecond paragraph line."
                    .into(),
                url: String::new(),
            },
        ]);
        app.messages.push(model_msg);

        let _ = app.update(Message::OpenCanvasPreview(1, 0));
        let copied_raw = drag_and_copy(
            &app,
            iced::Point::new(220.0, 235.0),
            iced::Point::new(520.0, 290.0),
        );
        assert!(
            copied_raw.iter().any(|s| s.contains("let beta = n as u64")),
            "expected raw canvas drag copy to succeed with chat behind, got: {copied_raw:?}"
        );

        let _ = app.update(Message::OpenCanvasPreview(1, 1));
        let copied_md = drag_and_copy(
            &app,
            iced::Point::new(225.0, 235.0),
            iced::Point::new(560.0, 310.0),
        );
        assert!(
            copied_md
                .iter()
                .any(|s| s.contains("Canvas") || s.contains("First paragraph")),
            "expected markdown canvas drag copy to succeed with chat behind, got: {copied_md:?}"
        );
        assert!(app.canvas_selection.has_selection());
        let _ = app.update(Message::ToggleCanvasRaw);
        assert!(
            !app.canvas_selection.has_selection(),
            "toggling canvas raw mode must clear canvas selection"
        );
    }

    /// 한 점을 눌렀다 뗐을 때 나오는 메시지. 시뮬레이터는 메시지를 모으기만 하고 앱에 적용하지 않는다.
    fn click_messages(app: &App, at: iced::Point) -> Vec<Message> {
        let settings = iced_test::core::Settings {
            default_font: crate::theme::font_regular(),
            ..iced_test::core::Settings::default()
        };
        let mut sim = iced_test::Simulator::with_size(
            settings,
            iced::Size::new(app.window_width, app.window_height),
            app.view(iced::window::Id::unique()),
        );
        sim.point_at(at);
        sim.simulate([
            iced::Event::Mouse(iced::mouse::Event::ButtonPressed(iced::mouse::Button::Left)),
            iced::Event::Mouse(iced::mouse::Event::ButtonReleased(iced::mouse::Button::Left)),
        ]);
        sim.into_messages().collect()
    }

    #[test]
    fn canvas_closes_only_from_outside_the_card_or_its_close_button() {
        use super::TurnArtifact;

        let (mut app, _) = App::new(true);
        app.daemon_connected = true;
        app.daemon_connecting = false;
        app.window_width = 1230.0;
        app.window_height = 900.0;
        app.active_conv_id = Some("c_canvas_blank".into());
        app.messages.push(ChatMessage::user("Show me the files".into(), Vec::new()));
        let mut answer = ChatMessage::model("Here they are.".into(), String::new(), "Gemini".into());
        let artifact = |id: &str, title: &str, language: &str, content: &str| TurnArtifact {
            id: id.into(),
            title: title.into(),
            language: language.into(),
            content: content.into(),
            url: String::new(),
        };
        answer.set_artifacts(vec![
            artifact("a", "fib.rs", "rust", "fn alpha() {\n    let beta = 1;\n    beta + 1;\n}"),
            artifact("b", "notes.md", "markdown", "# Title\n\nFirst paragraph.\n\nSecond paragraph."),
        ]);
        app.messages.push(answer);

        let closes = |app: &App, x: f32, y: f32| {
            click_messages(app, iced::Point::new(x, y))
                .iter()
                .any(|m| matches!(m, Message::CloseCanvasPreview))
        };
        // 카드는 가로 175..1055, 세로 130..770 에 놓인다.
        for art_idx in [0, 1] {
            let _ = app.update(Message::OpenCanvasPreview(1, art_idx));
            for (x, y, place) in [
                (183.0, 450.0, "카드 테두리 안쪽 여백"),
                (199.0, 235.0, "글자 왼쪽 여백"),
                (260.0, 235.0, "글자 근처"),
                (900.0, 235.0, "글자 오른쪽 빈 곳"),
                (600.0, 730.0, "글자 아래 빈 곳"),
                (500.0, 163.0, "제목 줄의 빈 곳"),
            ] {
                assert!(!closes(&app, x, y), "{place}({x}, {y})를 눌렀는데 캔버스가 닫힘: {art_idx}");
            }
            assert!(closes(&app, 60.0, 450.0), "카드 바깥을 누르면 닫혀야 함: {art_idx}");
            assert!(closes(&app, 1025.0, 163.0), "X 단추를 누르면 닫혀야 함: {art_idx}");
        }

        let _ = app.update(Message::OpenCanvasPreview(1, 0));
        let copied =
            drag_and_copy(&app, iced::Point::new(199.0, 235.0), iced::Point::new(520.0, 262.0));
        assert!(
            copied.iter().any(|s| s.contains("let beta = 1;")),
            "글자 왼쪽 여백에서 끌어도 글이 골라져야 함: {copied:?}"
        );
    }

    #[test]
    fn search_settings_and_debug_close_only_from_outside_the_card() {
        let (mut app, _) = App::new(true);
        app.daemon_connected = true;
        app.daemon_connecting = false;
        app.window_width = 1230.0;
        app.window_height = 900.0;
        app.messages.push(ChatMessage::user("hi".into(), Vec::new()));
        app.messages.push(ChatMessage::model("Here.".into(), String::new(), "Gemini".into()));

        // 카드는 가운데에 놓이므로 왼쪽·오른쪽 끝은 카드 너비로 정해진다.
        for (name, card_width) in [("search", 560.0), ("settings", 580.0), ("debug", 520.0)] {
            app.search_modal_open = name == "search";
            app.settings_modal_open = name == "settings";
            app.debug_info_msg_idx = (name == "debug").then_some(1);
            let closes = |x: f32| {
                click_messages(&app, iced::Point::new(x, 450.0)).iter().any(|m| {
                    matches!(
                        m,
                        Message::CloseSearchModal
                            | Message::CloseSettingsModal
                            | Message::CloseDebugInfo
                    )
                })
            };
            let (left, right) = (615.0 - card_width / 2.0, 615.0 + card_width / 2.0);
            for x in [left + 6.0, left + 40.0, 615.0, right - 40.0, right - 6.0] {
                assert!(!closes(x), "{name}: 카드 안({x}, 450)을 눌렀는데 닫힘");
            }
            for x in [60.0, left - 6.0, right + 6.0] {
                assert!(closes(x), "{name}: 카드 바깥({x}, 450)을 누르면 닫혀야 함");
            }
        }
    }

    #[test]
    fn chat_selection_clears_when_layout_changes() {
        use super::{ConversationTurn, ListTurnsResponse};

        let (mut app, _) = App::new(true);
        app.daemon_connected = true;
        app.daemon_connecting = false;
        app.window_width = 1230.0;
        app.window_height = 900.0;
        app.active_conv_id = Some("c_layout".into());
        app.messages.push(ChatMessage::user("Show fibonacci".into(), Vec::new()));
        let mut answer = ChatMessage::model(
            "```rust\n/// fib comment\npub fn fib(n: u32) -> u64 {\n    let mut a = 0;\n    a + n as u64\n}\n```"
                .into(),
            "Thinking line 1\nThinking line 2\nThinking line 3\nThinking line 4".into(),
            "Gemini".into(),
        );
        answer.thoughts_expanded = Some(true);
        answer.tool_activities = serde_json::from_value(serde_json::json!([
            {"id": "t1", "name": "run_command", "action": "run", "summary": "cargo test", "tool_name": "run_command"}
        ]))
        .unwrap();
        app.messages.push(answer);

        let copied = drag_and_copy(
            &app,
            iced::Point::new(360.0, 100.0),
            iced::Point::new(1050.0, 650.0),
        );
        assert!(
            !copied.is_empty(),
            "expected initial chat drag selection to copy text (has_selection={})",
            app.text_selection.has_selection()
        );
        assert!(app.text_selection.has_selection());

        let _ = app.update(Message::ToggleMessageThoughts(1));
        assert!(
            !app.text_selection.has_selection(),
            "toggling thoughts must clear chat selection"
        );
        assert!(
            press_ctrl_c(&app).is_empty(),
            "Ctrl+C after collapsing thoughts must not copy shifted text"
        );

        let _ = drag_and_copy(
            &app,
            iced::Point::new(320.0, 260.0),
            iced::Point::new(900.0, 620.0),
        );
        assert!(app.text_selection.has_selection());
        let _ = app.update(Message::ToggleMessageTools(1));
        assert!(
            !app.text_selection.has_selection(),
            "toggling tool cards must clear chat selection"
        );

        let _ = drag_and_copy(
            &app,
            iced::Point::new(320.0, 260.0),
            iced::Point::new(900.0, 620.0),
        );
        assert!(app.text_selection.has_selection());
        let _ = app.update(Message::RuntimeEvent(iced::Event::Window(
            iced::window::Event::Resized(iced::Size::new(1000.0, 800.0)),
        )));
        assert!(
            !app.text_selection.has_selection(),
            "resizing window must clear chat selection"
        );

        let _ = drag_and_copy(
            &app,
            iced::Point::new(320.0, 260.0),
            iced::Point::new(900.0, 620.0),
        );
        assert!(app.text_selection.has_selection());
        let _ = app.update(Message::ToggleSidebar);
        assert!(
            !app.text_selection.has_selection(),
            "toggling sidebar must clear chat selection"
        );

        let _ = drag_and_copy(
            &app,
            iced::Point::new(320.0, 260.0),
            iced::Point::new(900.0, 620.0),
        );
        assert!(app.text_selection.has_selection());
        let seq = app.conv_load_seq;
        let _ = app.update(Message::TurnsLoaded(
            seq,
            "c_layout".into(),
            Ok(ListTurnsResponse {
                turns: vec![ConversationTurn {
                    conversation_id: "c_layout".into(),
                    request_id: "r1".into(),
                    response_id: "resp1".into(),
                    user_text: "Show fibonacci".into(),
                    model_text: "Reloaded response".into(),
                    thoughts: String::new(),
                    model_attribution: "Gemini".into(),
                    model_display_name: String::new(),
                    memory_saved: false,
                    segment_breaks: Vec::new(),
                    collapsed_browsers: Vec::new(),
                    status_text: String::new(),
                    user_attachments: Vec::new(),
                    tool_activities: Vec::new(),
                    generated_images: Vec::new(),
                    subagents: Vec::new(),
                    artifacts: Vec::new(),
                    follow_up: None,
                    elicitations: None,
                    action_cards: Vec::new(),
                    awaiting_input: false,
                    is_scheduled_run: false,
                    scheduled_title: String::new(),
                    aborted: false,
                    timestamp_unix: 1,
                    ask_question: None,
                }],
            }),
        ));
        assert!(
            !app.text_selection.has_selection(),
            "reloading turns must clear chat selection"
        );
    }

    #[test]
    fn subagent_stream_merges_in_place_and_prunes_sidebar_conversations() {
        use crate::ipc::{ConversationSummary, RemoteToolActivity, SubagentActivity};

        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("parent_conv".into());
        app.conversations = vec![
            ConversationSummary {
                conversation_id: "parent_conv".into(),
                title: "Parent".into(),
                ..Default::default()
            },
            ConversationSummary {
                conversation_id: "sub_conv_1".into(),
                title: "Spawned Subagent".into(),
                ..Default::default()
            },
            ConversationSummary {
                conversation_id: "other_conv".into(),
                title: "Other".into(),
                ..Default::default()
            },
        ];
        app.messages.push(ChatMessage::user("hi".into(), Vec::new()));
        app.messages
            .push(ChatMessage::model(String::new(), String::new(), String::new()));

        let mut ch1 = dummy_chunk("", "");
        ch1.subagents = vec![SubagentActivity {
            conversation_id: "sub_conv_1".into(),
            title: "Researcher".into(),
            status_text: "Searching".into(),
            tool_activities: vec![RemoteToolActivity {
                id: "t1".into(),
                name: "search".into(),
                explanation: "query 1".into(),
                ..Default::default()
            }],
            ..Default::default()
        }];
        let _ = app.update(Message::StreamReceived(0, StreamEvent::Chunk(Box::new(ch1))));

        assert_eq!(app.messages[1].subagents.len(), 1);
        assert_eq!(app.messages[1].subagents[0].status_text, "Searching");
        assert!(!app.messages[1].subagents[0].completed);
        assert_eq!(
            app.conversations
                .iter()
                .map(|c| c.conversation_id.as_str())
                .collect::<Vec<_>>(),
            vec!["parent_conv", "other_conv"]
        );

        let mut ch2 = dummy_chunk("", "");
        ch2.subagents = vec![SubagentActivity {
            conversation_id: "sub_conv_1".into(),
            summary: "Done reading 3 files".into(),
            completed: true,
            state: 2,
            tool_activities: vec![
                RemoteToolActivity {
                    id: "t1".into(),
                    name: "search".into(),
                    explanation: "query 1 updated".into(),
                    ..Default::default()
                },
                RemoteToolActivity {
                    id: "t2".into(),
                    name: "read".into(),
                    explanation: "file A".into(),
                    ..Default::default()
                },
            ],
            ..Default::default()
        }];
        let _ = app.update(Message::StreamReceived(0, StreamEvent::Done(Box::new(ch2))));

        let sub = &app.messages[1].subagents[0];
        assert_eq!(app.messages[1].subagents.len(), 1);
        assert_eq!(sub.title, "Researcher");
        assert_eq!(sub.status_text, "Searching");
        assert_eq!(sub.summary, "Done reading 3 files");
        assert!(sub.completed);
        assert_eq!(sub.state, 2);
        assert_eq!(sub.tool_activities.len(), 2);
        assert_eq!(sub.tool_activities[0].explanation, "query 1 updated");
    }

    #[test]
    fn toggle_subagent_card_toggles_expansion_state() {
        use crate::ipc::SubagentActivity;

        let (mut app, _) = App::new(true);
        let mut msg = ChatMessage::model("ok".into(), String::new(), String::new());
        msg.subagents.push(SubagentActivity {
            conversation_id: "sub_1".into(),
            title: "Worker".into(),
            ..Default::default()
        });
        app.messages.push(msg);

        assert!(!app.messages[0].expanded_subagents.contains(&0));
        let _ = app.update(Message::ToggleSubagentCard(0, 0));
        assert!(app.messages[0].expanded_subagents.contains(&0));
        let _ = app.update(Message::ToggleSubagentCard(0, 0));
        assert!(!app.messages[0].expanded_subagents.contains(&0));

        let _ = app.update(Message::ToggleSubagentCard(0, 5));
        assert!(!app.messages[0].expanded_subagents.contains(&5));
    }

    fn subagent(value: serde_json::Value) -> crate::ipc::SubagentActivity {
        serde_json::from_value(value).expect("도우미 카드")
    }

    #[test]
    fn 끝난_도우미에게_새_일을_시키면_카드가_다시_돈다() {
        use crate::ipc::SubagentLook;
        use crate::merge_subagents;
        use serde_json::json;

        let mut cards = Vec::new();
        merge_subagents(&mut cards, &[subagent(json!({"conversation_id": "h", "title": "정리", "state": 1}))]);
        assert_eq!(cards[0].look(), SubagentLook::Running);
        merge_subagents(&mut cards, &[subagent(json!({
            "conversation_id": "h", "state": 2, "completed": true, "outcome": "failed", "status_text": "거절됨"
        }))]);
        assert_eq!(cards[0].look(), SubagentLook::Failed);

        merge_subagents(&mut cards, &[subagent(json!({"conversation_id": "h", "state": 1}))]);
        assert_eq!(cards[0].look(), SubagentLook::Running);
        assert!(cards[0].status_text.is_empty(), "지난 일의 오류가 남으면 안 됨");
        merge_subagents(&mut cards, &[subagent(json!({
            "conversation_id": "h", "state": 2, "completed": true, "summary": "끝"
        }))]);
        assert_eq!(cards[0].look(), SubagentLook::Done);
        assert_eq!((cards.len(), cards[0].title.as_str(), cards[0].summary.as_str()), (1, "정리", "끝"));

        // 끝난 뒤에 늦게 온 소식은 카드를 다시 돌리지 않는다.
        merge_subagents(&mut cards, &[subagent(json!({"conversation_id": "h", "status_text": "읽는 중"}))]);
        assert_eq!(cards[0].look(), SubagentLook::Done);
    }

    #[test]
    fn 답을_멈추면_이_pc에서_돌던_도우미만_멈춘_모습이_된다() {
        use crate::ipc::SubagentLook::{Done, Failed, Running, Stopped};
        use serde_json::json;

        let (mut app, _) = App::new(true);
        let running = json!({"conversation_id": "r", "state": 1, "local": true, "status_text": "읽는 중"});
        let mut old = ChatMessage::model(String::new(), String::new(), String::new());
        old.subagents.push(subagent(running.clone()));
        let mut last = ChatMessage::model(String::new(), String::new(), String::new());
        last.subagents = vec![
            subagent(json!({"conversation_id": "d", "local": true, "completed": true, "summary": "끝"})),
            subagent(running),
            subagent(json!({"conversation_id": "f", "local": true, "completed": true, "outcome": "failed"})),
            subagent(json!({"conversation_id": "cloud"})),
        ];
        app.messages = vec![old, last];
        app.is_streaming = true;
        let _ = app.update(Message::AbortStream);
        let looks: Vec<_> = app.messages[1].subagents.iter().map(|s| s.look()).collect();
        assert_eq!(looks, [Done, Stopped, Failed, Running]);
        assert!(!app.messages[0].subagents[0].completed, "지난 답의 도우미는 건드리지 않는다");
    }

    #[test]
    fn 대화를_다시_읽어도_펼친_도우미_카드는_펼쳐져_있다() {
        use serde_json::json;

        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c".into());
        let load = |app: &mut App, subagents: serde_json::Value| {
            let turns = serde_json::from_value(json!({"turns": [
                {"request_id": "r1", "user_text": "하나", "model_text": "네", "timestamp_unix": 1},
                {"request_id": "r2", "user_text": "둘", "model_text": "", "timestamp_unix": 2, "subagents": subagents},
            ]}))
            .expect("턴 목록");
            let seq = app.conv_load_seq;
            let _ = app.update(Message::TurnsLoaded(seq, "c".into(), Ok(turns)));
        };
        load(&mut app, json!([{"conversation_id": "a"}, {"conversation_id": "b"}]));
        assert_eq!(app.messages.len(), 4);
        let _ = app.update(Message::ToggleSubagentCard(3, 1));
        load(&mut app, json!([{"conversation_id": "b"}, {"conversation_id": "new"}, {"conversation_id": "a"}]));
        assert_eq!(app.messages[3].expanded_subagents, [0].into(), "순서가 바뀌어도 같은 카드가 펼쳐져야 한다");
        assert!(app.messages[1].expanded_subagents.is_empty());
        let _ = app.update(Message::ToggleSubagentCard(3, 0));
        load(&mut app, json!([{"conversation_id": "b"}]));
        assert!(app.messages[3].expanded_subagents.is_empty(), "접은 카드는 접혀 있어야 한다");
    }

    #[test]
    fn thought_steps_are_selectable_and_copyable() {
        let (mut app, _) = App::new(true);
        app.window_width = 1230.0;
        app.window_height = 900.0;
        app.active_conv_id = Some("c_thoughts_sel".into());
        app.messages
            .push(ChatMessage::user("Check thoughts".into(), Vec::new()));
        let mut answer = ChatMessage::model(
            "Final answer body".into(),
            "UniqueThoughtStepAlpha\n\nUniqueThoughtStepBeta".into(),
            "Gemini".into(),
        );
        answer.thoughts_expanded = Some(true);
        app.messages.push(answer);

        let copied = drag_and_copy(
            &app,
            iced::Point::new(300.0, 80.0),
            iced::Point::new(1100.0, 500.0),
        );
        let joined = copied.join("\n");
        assert!(
            joined.contains("UniqueThoughtStepAlpha") && joined.contains("UniqueThoughtStepBeta"),
            "thought steps must be selectable and copied, got: {copied:?}"
        );
    }

    #[test]
    fn streaming_timer_ticks_with_text_and_thoughts_or_tool() {
        let (mut app, _) = App::new(true);
        app.main_window = Some(iced::window::Id::unique());
        app.daemon_connecting = false;
        app.conversations_loading = false;
        app.is_streaming = true;
        app.stream_started_at = Some(std::time::Instant::now());
        app.messages.push(ChatMessage::model(
            "I'm starting...".into(),
            "Planning command".into(),
            "Gemini".into(),
        ));
        assert!(
            app.is_work_clock_visible(),
            "Working for Ns must keep ticking when thoughts timeline is visible alongside text"
        );
        app.remote_status.current_tool = "run_command".into();
        assert!(app.is_work_clock_visible(), "a running tool must not stop the clock");
        assert!(
            !app.is_loading_visible(),
            "once text streams, one redraw a second is enough"
        );

        app.messages[0].awaiting_input = true;
        assert!(!app.is_work_clock_visible(), "nothing moves while Gemini waits for the user");
        app.messages[0].awaiting_input = false;
        app.is_streaming = false;
        assert!(!app.is_work_clock_visible(), "a finished answer needs no timer");

        app.is_streaming = true;
        app.messages[0].raw_text.clear();
        assert!(app.is_loading_visible(), "the spinner moves until text arrives");
        app.main_window = None;
        assert!(!app.is_work_clock_visible() && !app.is_loading_visible());
    }

    #[test]
    fn thoughts_default_to_collapsed_until_toggled() {
        let (mut app, _) = App::new(true);
        app.messages.push(ChatMessage::model(
            "Done".into(),
            "Step one".into(),
            "Gemini".into(),
        ));
        assert_eq!(app.messages[0].thoughts_expanded, None);
        let _ = app.update(Message::ToggleMessageThoughts(0));
        assert_eq!(
            app.messages[0].thoughts_expanded,
            Some(true),
            "first toggle from default collapsed state should expand thoughts"
        );
    }
}
