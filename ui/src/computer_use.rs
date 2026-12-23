//! "컴퓨터 사용" 화면: 켜기 확인, 앱 허락 카드, 제어 막대, 설정 카드.
//!
//! 실제로 막고 멈추는 일은 데몬의 문지기(`internal/computeruse`)가 한다. 여기서는 보여 주고 답만 전한다.

use iced::widget::{button, column, container, mouse_area, row, scrollable, space, stack, text, text_input};
use iced::{Alignment, Background, Border, Color, Element, Fill, Length, Shadow, Task, Vector};

use crate::i18n::{Locale, t};
use crate::icons::Icon;
use crate::ipc::{self, ComputerUseApp, ComputerUseState, RemoteStatusSnapshot};
use crate::theme::{font_medium, font_semibold};
use crate::{App, ComposerMode, Message, ghost_btn_style};

/// 공식 앱이 질문 글 안에서 알아보는 멘션 이름.
pub(crate) const MENTION: &str = "Computer Use";

/// 사용자가 답하기 전에는 아무 일도 하지 않는 확인 창.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Prompt {
    /// 컴퓨터 사용 켜기. `send`면 켠 뒤 쓰던 글을 바로 보낸다.
    Enable { send: bool },
    /// 앱마다 묻지 않고 모두 허용.
    AllowAll,
    /// 실시간 API로 빠르게 처리하기.
    FastMode,
    /// 빠른 모드에서 계획을 먼저 세우고 이름으로 누르기.
    FastPlan,
    /// 크롬 확장으로 웹 페이지를 읽고 누르기.
    Chrome,
}

impl Prompt {
    /// 제목, 설명, 예, 아니요.
    pub(crate) fn texts(self) -> [&'static str; 4] {
        match self {
            Self::Enable { .. } => [
                "컴퓨터 사용을 켤까요?",
                "켜면 Gemini가 이 컴퓨터의 화면을 보고 마우스와 키보드를 사용하여 작업할 수 있습니다. 앱마다 먼저 물어봅니다. 언제든지 설정에서 끌 수 있습니다.",
                "사용 설정",
                "아니요",
            ],
            Self::AllowAll => [
                "모든 앱을 묻지 않고 허용할까요?",
                "켜면 Gemini가 앱마다 물어보지 않고 바로 사용합니다. 비밀번호 앱, 터미널, 이 앱, 차단한 앱은 켜도 쓰지 못합니다. 단, Hyprland가 아닌 데스크톱에서는 창을 구분할 수 없어 이 앱들도 막지 못합니다.",
                "허용",
                "거부",
            ],
            Self::FastMode => [
                "빠른 모드(실험)를 켤까요?",
                "Gemini 대화 대신 Google의 실시간 API로 처리해서 훨씬 빠릅니다. 내 API 키의 크레딧이나 돈을 씁니다. 부탁 하나만 처리하고 앞의 대화는 모르며, Gemini 대화 목록에 남지 않습니다. 무료 키로 쓰면 보낸 화면을 Google이 제품 개선에 씁니다. 앱마다 묻는 것은 그대로입니다.",
                "사용 설정",
                "아니요",
            ],
            Self::FastPlan => [
                "계획 모드(실험)를 켤까요?",
                "Gemini가 계획을 먼저 세우고 단추를 이름으로 찾아 한 번에 눌러서 더 빠릅니다. 크롬처럼 단추 이름을 알려 주지 않는 앱에서는 보통 빠른 모드로 바꿔서 이어 합니다. PC 설정은 바꾸지 않습니다.",
                "사용 설정",
                "아니요",
            ],
            Self::Chrome => [
                "크롬 조종(실험)을 켤까요?",
                "Gemini가 내 크롬에 새 탭을 열고 웹 페이지를 읽고 누릅니다. 로그인된 사이트도 허락 없이 쓸 수 있고, 페이지 내용이 Google로 전송됩니다. 이미 열어 둔 탭은 만지지 않고, 비밀번호와 카드 번호는 넣지 않습니다. 언제든지 멈출 수 있습니다.",
                "사용 설정",
                "아니요",
            ],
        }
    }

    /// 예를 눌렀을 때 바꿀 설정.
    pub(crate) fn patch(self) -> serde_json::Value {
        match self {
            Self::Enable { .. } => serde_json::json!({"enabled": true}),
            Self::AllowAll => serde_json::json!({"allow_all_apps": true}),
            Self::FastMode => serde_json::json!({"fast_mode": true}),
            Self::FastPlan => serde_json::json!({"fast_plan": true}),
            Self::Chrome => serde_json::json!({"chrome": true}),
        }
    }
}

impl ComputerUseState {
    /// Google이 열지 않아서 못 쓰는 이유.
    fn closed_reason(&self) -> Option<&'static str> {
        match self.eligibility.as_str() {
            "no" => Some("Google이 아직 이 계정에 컴퓨터 사용을 열지 않았습니다"),
            "language" => Some(
                "Google이 지금은 영어에서만 컴퓨터 사용을 엽니다. ~/.config/gemini-remote/config.json 의 locale 을 en-US 로 바꾸고 데몬을 다시 시작해 주세요.",
            ),
            _ => None,
        }
    }

    /// 빠른 모드로 보낼 수 있는지. 키가 없으면 보통 방식으로 보낸다.
    pub(crate) fn fast_ready(&self) -> bool {
        self.enabled && self.fast_mode && self.live.has_key
    }

    /// 계획 모드 스위치 밑에 붙는 설명.
    pub(crate) fn plan_note(&self) -> &'static str {
        if self.fast_plan && self.plan_unready {
            "이 PC에서는 단추 이름을 읽을 수 없어 보통 빠른 모드로 작업합니다"
        } else {
            "계획을 먼저 세우고 단추를 이름으로 한 번에 눌러 더 빠릅니다"
        }
    }

    /// 누군가 PC의 접근성 기능을 켜 두면 크롬이 느려지는데 까닭을 알기 어렵다. 이 앱은 켜지 않고 알리기만 한다.
    pub(crate) fn slow_pc_warning(&self) -> Option<&'static str> {
        (self.enabled && self.a11y_on).then_some(
            "PC의 접근성 기능이 켜져 있어 크롬 같은 앱이 느려질 수 있습니다. 이 앱이 켠 것이 아닙니다. 화면 읽기 프로그램을 쓰지 않으면 PC 설정에서 꺼 주세요",
        )
    }

    /// 이번 달 빠른 모드 사용량.
    pub(crate) fn live_usage(&self, loc: Locale) -> String {
        t(loc, "이번 달 약 ${usd} · {runs}번 (유료 키일 때)")
            .replace("{usd}", &format!("{:.2}", self.live.usd))
            .replace("{runs}", &self.live.runs.to_string())
    }
}

impl RemoteStatusSnapshot {
    /// 보통 방식의 컴퓨터 사용을 쓸 수 없는 이유. 없으면 바로 쓸 수 있다.
    pub(crate) fn computer_use_blocker(&self) -> Option<&'static str> {
        self.computer_use
            .closed_reason()
            .or_else(|| (!self.remote_enabled).then_some("먼저 설정에서 이 PC의 원격 제어를 켜 주세요"))
    }
}

/// 로그에 찍혀도 내용이 보이지 않는 글(API 키).
#[derive(Clone, Default)]
pub(crate) struct Secret(String);

impl std::fmt::Debug for Secret {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("***")
    }
}

/// 설정에서 넣는 키 두 가지.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Key {
    /// 빠른 모드의 Gemini API 키.
    Live,
    /// 크롬 확장이 묻지 않고 받아 주는 열쇠.
    Chrome,
}

impl Key {
    fn path(self) -> &'static str {
        match self {
            Self::Live => "/v1/computer-use/live-key",
            Self::Chrome => "/v1/computer-use/chrome-key",
        }
    }
}

/// 키를 넣는 칸 하나.
#[derive(Debug, Default)]
pub(crate) struct KeyField {
    pub(crate) input: Secret,
    pub(crate) error: Option<String>,
}

const EXTENSION_URL: &str = "https://chromewebstore.google.com/detail/playwright-extension/mmlmfjhmonkocbjadbfplnigmagldckm";
const NODE_URL: &str = "https://nodejs.org/";
const KEY_URL: &str = "https://aistudio.google.com/apikey";
const CREDIT_URL: &str = "https://aistudio.google.com/billing";

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum AppList {
    Allowed,
    Blocked,
}

#[derive(Debug, Default)]
pub(crate) struct UiState {
    /// 입력창에 붙인 "컴퓨터 사용" 칩.
    pub(crate) attached: bool,
    pub(crate) prompt: Option<Prompt>,
    pub(crate) risks_open: bool,
    pub(crate) picker: Option<AppList>,
    pub(crate) picker_query: String,
    pub(crate) apps: Vec<ComputerUseApp>,
    pub(crate) busy: bool,
    pub(crate) live_key: KeyField,
    pub(crate) chrome_key: KeyField,
}

impl UiState {
    fn key_field(&mut self, key: Key) -> &mut KeyField {
        match key {
            Key::Live => &mut self.live_key,
            Key::Chrome => &mut self.chrome_key,
        }
    }
}

#[derive(Debug, Clone)]
pub(crate) enum Msg {
    /// + 메뉴나 @ 목록에서 고름.
    Pick,
    Detach,
    ConfirmPrompt,
    ClosePrompt,
    ToggleEnabled,
    ToggleAllowAll,
    ToggleFastMode,
    ToggleFastPlan,
    ToggleChrome,
    KeyInput(Key, Secret),
    SaveKey(Key),
    ClearKey(Key),
    KeyDone(Key, Result<Box<ComputerUseState>, String>),
    OpenUrl(&'static str),
    /// 어디서나 부르는 작은 창을 설정이 열린 채로 띄운다.
    OpenQuick,
    ToggleRisks,
    OpenPicker(AppList),
    AppsLoaded(Result<Vec<ComputerUseApp>, String>),
    PickerQuery(String),
    /// 앱 목록에서의 순서로 가리켜, 그릴 때마다 이름을 복사하지 않는다.
    AddApp(AppList, usize),
    RemoveApp(AppList, usize),
    Answer(&'static str),
    Control(&'static str),
    Done { then_send: bool, result: Result<Box<ComputerUseState>, String> },
}

/// 글 안에 컴퓨터 사용 멘션이 있는지 본다(공식 앱과 같은 이름들).
pub(crate) fn mentions_computer_use(prompt: &str) -> bool {
    let lower = prompt.to_lowercase();
    ["@computer use", "@computer control", "@cua_computer_control", "@컴퓨터 사용"]
        .iter()
        .any(|m| lower.contains(m))
}

/// 지금 하는 동작을 짧은 말로 바꾼다.
pub(crate) fn action_label(tool: &str) -> Option<&'static str> {
    Some(match tool {
        "click" | "click_element" => "클릭 중…",
        "double_click" | "triple_click" => "더블클릭 중…",
        "right_click" => "마우스 오른쪽 버튼 클릭 중…",
        "drag_and_drop" => "드래그 중…",
        "move" => "커서 이동 중…",
        "scroll" => "스크롤 중…",
        "type" | "press_key" | "hotkey" => "입력 중…",
        "open_app" => "앱 여는 중…",
        "take_screenshot" | "read_screen" | "read_som" => "화면 확인 중…",
        "wait" => "대기 중…",
        "computer_actions" => "여러 동작 하는 중…",
        "web_actions" => "크롬에서 작업 중…",
        _ => return None,
    })
}

pub(crate) fn request_text(kind: &str) -> &'static str {
    match kind {
        "password_field" | "sign_in" => "비밀번호를 입력해야 합니다. 직접 입력하려면 '직접 제어'를 누르세요.",
        "two_factor" => "인증 번호가 필요합니다. '직접 제어'를 누르고 입력해 주세요.",
        "captcha" => "사람인지 확인하는 단계입니다. '직접 제어'를 누르고 풀어 주세요.",
        "payment_or_legal" => "결제나 동의 단계입니다. '직접 제어'를 누르고 직접 확인해 주세요.",
        _ => "직접 해야 하는 단계입니다. '직접 제어'를 눌러 주세요.",
    }
}

pub(crate) const RISKS: [&str; 4] = [
    "Gemini는 민감한 작업을 하기 전에 물어보도록 만들어졌지만, 실수할 수 있습니다.",
    "작업을 하려고 이름, 파일, 위치처럼 민감한 정보를 앱에 입력할 수 있습니다.",
    "작업하는 동안 화면 전체의 사진이 Google에 전송됩니다.",
    "앱 안에서 파일을 바꾸거나 지운 일은 되돌릴 수 없을 수 있습니다.",
];

impl App {
    fn cu(&self) -> &ComputerUseState {
        &self.remote_status.computer_use
    }

    /// 이 글을 빠른 모드로 보낼지. 키가 없으면 보통 방식으로 보낸다.
    pub(crate) fn runs_fast(&self, prompt: &str) -> bool {
        self.cu().fast_ready() && mentions_computer_use(prompt)
    }

    fn save_key(&mut self, key: Key, value: String) -> Task<Message> {
        if self.computer_use.busy {
            return Task::none();
        }
        self.computer_use.busy = true;
        self.computer_use.key_field(key).error = None;
        Task::perform(ipc::set_computer_use_key(key.path(), value), move |r| {
            Message::ComputerUse(Msg::KeyDone(key, r))
        })
    }

    fn patch_computer_use(&mut self, patch: serde_json::Value, then_send: bool) -> Task<Message> {
        if self.computer_use.busy {
            return Task::none();
        }
        self.computer_use.busy = true;
        Task::perform(ipc::patch_computer_use(patch), move |result| {
            Message::ComputerUse(Msg::Done { then_send, result })
        })
    }

    fn attach_computer_use(&mut self) {
        if let Some(reason) = self.remote_status.computer_use_blocker() {
            self.computer_use.attached = false;
            let msg = t(self.locale, reason).to_string();
            self.show_toast(msg);
            return;
        }
        self.computer_use.attached = true;
        self.end_lasting_feature_mode();
        self.composer_mode = ComposerMode::Task;
        if !self.remote_status.device_id.is_empty() {
            self.selected_device_id = Some(self.remote_status.device_id.clone());
        }
    }

    /// 보내기 직전에 부른다. 컴퓨터 사용이 필요한데 준비가 안 됐으면 `None`을 돌려주고 글을 그대로 둔다.
    pub(crate) fn prepare_computer_use_prompt(&mut self, prompt: String) -> Option<String> {
        let mentioned = mentions_computer_use(&prompt);
        if !mentioned && !self.computer_use.attached {
            return Some(prompt);
        }
        if !self.cu().enabled {
            self.computer_use.prompt = Some(Prompt::Enable { send: true });
            return None;
        }
        self.attach_computer_use();
        if !self.computer_use.attached {
            return None;
        }
        self.computer_use.attached = false;
        Some(if mentioned { prompt } else { format!("@{MENTION} {prompt}") })
    }

    pub(crate) fn update_computer_use(&mut self, msg: Msg) -> Task<Message> {
        match msg {
            Msg::Pick => {
                self.tools_menu_open = false;
                if self.cu().enabled {
                    self.attach_computer_use();
                } else {
                    self.computer_use.prompt = Some(Prompt::Enable { send: false });
                }
            }
            Msg::Detach => {
                self.tools_menu_open = false;
                self.computer_use.attached = false;
            }
            Msg::ClosePrompt => self.computer_use.prompt = None,
            Msg::ConfirmPrompt => {
                let Some(prompt) = self.computer_use.prompt.take() else {
                    return Task::none();
                };
                let then_send = matches!(prompt, Prompt::Enable { send: true });
                if matches!(prompt, Prompt::Enable { .. }) {
                    // 설정 창에서 켠 것이 아니라면 켠 뒤 바로 쓸 수 있게 붙인다.
                    self.computer_use.attached = !self.settings_modal_open;
                }
                return self.patch_computer_use(prompt.patch(), then_send);
            }
            Msg::ToggleEnabled => {
                if !self.cu().enabled {
                    self.computer_use.prompt = Some(Prompt::Enable { send: false });
                    return Task::none();
                }
                self.computer_use.attached = false;
                return self.patch_computer_use(serde_json::json!({"enabled": false}), false);
            }
            Msg::ToggleAllowAll => {
                if !self.cu().allow_all_apps {
                    self.computer_use.prompt = Some(Prompt::AllowAll);
                    return Task::none();
                }
                return self.patch_computer_use(serde_json::json!({"allow_all_apps": false}), false);
            }
            Msg::ToggleFastMode => {
                if !self.cu().fast_mode {
                    self.computer_use.prompt = Some(Prompt::FastMode);
                    return Task::none();
                }
                return self.patch_computer_use(serde_json::json!({"fast_mode": false}), false);
            }
            Msg::ToggleFastPlan => {
                // 실험 기능이라 켤 때마다 알리고 묻는다.
                if !self.cu().fast_plan {
                    self.computer_use.prompt = Some(Prompt::FastPlan);
                    return Task::none();
                }
                return self.patch_computer_use(serde_json::json!({"fast_plan": false}), false);
            }
            Msg::ToggleChrome => {
                // 로그인된 사이트까지 쓰는 실험 기능이라 켤 때마다 알리고 묻는다.
                if !self.cu().chrome {
                    self.computer_use.prompt = Some(Prompt::Chrome);
                    return Task::none();
                }
                return self.patch_computer_use(serde_json::json!({"chrome": false}), false);
            }
            Msg::KeyInput(key, value) => self.computer_use.key_field(key).input = value,
            Msg::SaveKey(key) => {
                let value = self.computer_use.key_field(key).input.0.trim().to_string();
                if value.is_empty() {
                    return Task::none();
                }
                return self.save_key(key, value);
            }
            Msg::ClearKey(key) => return self.save_key(key, String::new()),
            Msg::KeyDone(key, result) => {
                self.computer_use.busy = false;
                match result {
                    Ok(state) => {
                        self.computer_use.key_field(key).input = Secret::default();
                        self.remote_status.computer_use = state;
                    }
                    Err(e) => self.computer_use.key_field(key).error = Some(e),
                }
            }
            Msg::OpenUrl(url) => {
                crate::open_safe_external_url(url);
            }
            Msg::OpenQuick => crate::quick::open_app("--ask-settings"),
            Msg::ToggleRisks => self.computer_use.risks_open = !self.computer_use.risks_open,
            Msg::OpenPicker(list) => {
                self.computer_use.picker_query.clear();
                if self.computer_use.picker == Some(list) {
                    self.computer_use.picker = None;
                    return Task::none();
                }
                self.computer_use.picker = Some(list);
                return Task::perform(ipc::list_computer_use_apps(), |r| {
                    Message::ComputerUse(Msg::AppsLoaded(r))
                });
            }
            Msg::AppsLoaded(Ok(apps)) => self.computer_use.apps = apps,
            Msg::AppsLoaded(Err(e)) => {
                self.computer_use.picker = None;
                self.error_banner = Some(format!("{}: {e}", t(self.locale, "앱 목록을 불러오지 못했습니다")));
            }
            Msg::PickerQuery(q) => self.computer_use.picker_query = q,
            Msg::AddApp(list, idx) => {
                self.computer_use.picker = None;
                let Some(app) = self.computer_use.apps.get(idx).cloned() else {
                    return Task::none();
                };
                let mut apps = self.app_list(list).to_vec();
                apps.push(app);
                return self.save_app_list(list, &apps);
            }
            Msg::RemoveApp(list, idx) => {
                let mut apps = self.app_list(list).to_vec();
                if idx < apps.len() {
                    apps.remove(idx);
                }
                return self.save_app_list(list, &apps);
            }
            Msg::Answer(decision) => {
                let Some(pending) = &self.cu().pending else {
                    return Task::none();
                };
                let id = pending.id.clone();
                self.computer_use.risks_open = false;
                return Task::perform(ipc::answer_computer_use(id, decision), |result| {
                    Message::ComputerUse(Msg::Done { then_send: false, result })
                });
            }
            Msg::Control(action) => {
                let send = Task::perform(ipc::control_computer_use(action), |result| {
                    Message::ComputerUse(Msg::Done { then_send: false, result })
                });
                // 멈춤은 조작뿐 아니라 이 대화의 답변 생성도 함께 멈춘다.
                let st = self.cu();
                let owner = st.pending.as_ref().map_or(&st.session_id, |p| &p.session_id);
                // 빠른 모드는 대화가 없어 데몬이 만든 "fast-" 번호를 쓴다.
                let mine = self.active_conv_id.as_ref() == Some(owner) || owner.starts_with("fast-");
                if action == "stop" && self.is_streaming && mine {
                    return Task::batch([send, self.update(Message::AbortStream)]);
                }
                return send;
            }
            Msg::Done { then_send, result } => {
                self.computer_use.busy = false;
                match result {
                    Ok(state) => {
                        self.remote_status.computer_use = state;
                        if self.computer_use.attached {
                            self.attach_computer_use();
                            if then_send && self.computer_use.attached {
                                return self.update(Message::SendPrompt);
                            }
                        }
                    }
                    Err(e) => {
                        self.computer_use.attached = false;
                        self.error_banner = Some(format!("{}: {e}", t(self.locale, "컴퓨터 사용 변경 실패")));
                    }
                }
            }
        }
        Task::none()
    }

    fn app_list(&self, list: AppList) -> &[ComputerUseApp] {
        match list {
            AppList::Allowed => &self.cu().allowed_apps,
            AppList::Blocked => &self.cu().blocked_apps,
        }
    }

    fn save_app_list(&mut self, list: AppList, apps: &[ComputerUseApp]) -> Task<Message> {
        let key = match list {
            AppList::Allowed => "allowed_apps",
            AppList::Blocked => "blocked_apps",
        };
        self.patch_computer_use(serde_json::json!({ key: apps }), false)
    }

    /// 테두리가 있는 작은 버튼. `primary`면 강조색으로 채운다.
    fn cu_button<'a>(&self, label: &'a str, primary: bool, msg: Option<Message>) -> Element<'a, Message> {
        let pal = &self.palette;
        let (accent, accent_fg, bg, hover, border, fg) =
            (pal.accent, pal.accent_fg, pal.bg_composer, pal.bg_hover, pal.border_subtle, pal.text_primary);
        button(text(label).size(12.5).font(font_medium()))
            .on_press_maybe(msg)
            .padding([6, 12])
            .style(move |_, status| {
                let hovered = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(match (primary, hovered) {
                        (true, true) => Color { a: 0.88, ..accent },
                        (true, false) => accent,
                        (false, true) => hover,
                        (false, false) => bg,
                    })),
                    text_color: if primary { accent_fg } else { fg },
                    border: Border {
                        radius: 10.0.into(),
                        width: if primary { 0.0 } else { 1.0 },
                        color: border,
                    },
                    ..button::Style::default()
                }
            })
            .into()
    }

    fn cu_risk_list(&self) -> Element<'_, Message> {
        let pal = &self.palette;
        let mut col = column![].spacing(5);
        for line in RISKS {
            col = col.push(
                row![
                    text("•").size(12).color(pal.text_muted),
                    text(t(self.locale, line))
                        .size(12)
                        .color(pal.text_secondary)
                        .width(Fill)
                        .wrapping(text::Wrapping::WordOrGlyph),
                ]
                .spacing(6),
            );
        }
        col.into()
    }

    /// 화면 위쪽에 붙는 컴퓨터 사용 안내. 앱 허락 > 제어 상태 > 멈춘 이유 순으로 하나만 보인다.
    pub(crate) fn view_computer_use_bar(&self) -> Option<Element<'_, Message>> {
        let st = self.cu();
        let loc = self.locale;
        let pal = &self.palette;
        let cu = |m: Msg| Some(Message::ComputerUse(m));
        let label = |s: String| {
            text(s)
                .size(13)
                .font(font_medium())
                .color(pal.text_strong)
                .width(Fill)
                .wrapping(text::Wrapping::WordOrGlyph)
        };

        let (tint, body): (Color, Element<'_, Message>) = if let Some(p) = &st.pending {
            let question = t(loc, "Gemini가 {app} 앱을 사용하도록 허용할까요?").replace("{app}", &p.app.name);
            let hover = pal.bg_hover;
            let link = |label: &'static str, msg: Msg, color: Color| {
                button(text(t(loc, label)).size(12).color(color))
                    .on_press(Message::ComputerUse(msg))
                    .padding([4, 8])
                    .style(move |_, s| ghost_btn_style(s, hover, color, 8.0))
            };
            let mut col = column![
                row![Icon::Cursor.view(16.0, pal.accent), label(question)]
                    .spacing(8)
                    .align_y(Alignment::Center),
                row![
                    self.cu_button(t(loc, "한 번 허용"), true, cu(Msg::Answer("once"))),
                    self.cu_button(t(loc, "이 채팅에 허용"), false, cu(Msg::Answer("chat"))),
                    self.cu_button(t(loc, "항상 허용"), false, cu(Msg::Answer("always"))),
                    self.cu_button(t(loc, "허용 안함"), false, cu(Msg::Answer("deny"))),
                ]
                .spacing(8)
                .wrap(),
                row![
                    link("위험 검토", Msg::ToggleRisks, pal.text_secondary),
                    link("묻지 않고 모든 앱 허용…", Msg::ToggleAllowAll, pal.accent),
                    space::horizontal(),
                    link("태스크 중지", Msg::Control("stop"), pal.danger),
                ]
                .spacing(4)
                .align_y(Alignment::Center),
            ]
            .spacing(9);
            if self.computer_use.risks_open {
                col = col.push(self.cu_risk_list());
            }
            (pal.accent, col.into())
        } else if st.active {
            let stop = self.cu_button(t(loc, "태스크 중지"), false, cu(Msg::Control("stop")));
            let (title, main) = match st.control.as_str() {
                "user" => (
                    t(loc, "사용자가 제어 중입니다 · 태스크가 일시중지됨").to_string(),
                    self.cu_button(t(loc, "Gemini에게 다시 맡기기"), true, cu(Msg::Control("hand_back"))),
                ),
                "requested" => (
                    t(loc, request_text(&st.request_kind)).to_string(),
                    self.cu_button(t(loc, "직접 제어"), true, cu(Msg::Control("take"))),
                ),
                _ => (
                    match action_label(&self.remote_status.current_tool) {
                        Some(now) => format!("{} · {}", t(loc, "Gemini가 제어 중입니다"), t(loc, now)),
                        None => t(loc, "Gemini가 제어 중입니다").to_string(),
                    },
                    self.cu_button(t(loc, "직접 제어"), true, cu(Msg::Control("take"))),
                ),
            };
            let tint = if st.control == "gemini" { pal.accent } else { pal.warning };
            let content = row![Icon::Cursor.view(16.0, tint), label(title), main, stop]
                .spacing(8)
                .align_y(Alignment::Center);
            (tint, content.into())
        } else {
            let reason = match st.stopped_reason.as_str() {
                "locked" => "화면이 잠겨 컴퓨터 사용이 중지되었습니다. 잠금을 푼 뒤 다시 시도해 주세요.",
                "no_display" => "켜진 화면이 없어 컴퓨터 사용이 중지되었습니다. 화면을 켠 뒤 다시 시도해 주세요.",
                _ => return None,
            };
            let content = row![
                Icon::Cursor.view(16.0, pal.warning),
                label(t(loc, reason).to_string()),
                self.cu_button(t(loc, "닫기"), false, cu(Msg::Control("dismiss"))),
            ]
            .spacing(8)
            .align_y(Alignment::Center);
            (pal.warning, content.into())
        };
        Some(
            container(body)
                .padding([10, 18])
                .width(Fill)
                .style(move |_| container::Style {
                    background: Some(Background::Color(Color { a: 0.10, ..tint })),
                    ..container::Style::default()
                })
                .into(),
        )
    }

    /// 켜기·모두 허용 확인 창.
    pub(crate) fn view_computer_use_prompt(&self, prompt: Prompt) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let (bg, border) = (pal.bg_popover, pal.border_subtle);
        let [title, body, yes, no] = prompt.texts();
        let mut col = column![
            row![
                Icon::Cursor.view(20.0, pal.accent),
                text(t(loc, title)).size(17).font(font_semibold()).color(pal.text_strong),
            ]
            .spacing(9)
            .align_y(Alignment::Center),
            text(t(loc, body))
                .size(13)
                .color(pal.text_primary)
                .wrapping(text::Wrapping::WordOrGlyph),
            self.cu_risk_list(),
        ]
        .spacing(13);
        if matches!(prompt, Prompt::Enable { .. })
            && let Some(reason) = self.remote_status.computer_use_blocker()
        {
            col = col.push(
                text(t(loc, reason))
                    .size(12.5)
                    .font(font_medium())
                    .color(pal.warning)
                    .wrapping(text::Wrapping::WordOrGlyph),
            );
        }
        col = col.push(
            row![
                space::horizontal(),
                self.cu_button(t(loc, no), false, Some(Message::ComputerUse(Msg::ClosePrompt))),
                self.cu_button(t(loc, yes), true, Some(Message::ComputerUse(Msg::ConfirmPrompt))),
            ]
            .spacing(8),
        );
        let backdrop = mouse_area(container(space::horizontal()).width(Fill).height(Fill).style(|_| {
            container::Style {
                background: Some(Background::Color(Color::from_rgba(0.0, 0.0, 0.0, 0.28))),
                ..container::Style::default()
            }
        }))
        .on_press(Message::ComputerUse(Msg::ClosePrompt));
        let card = container(col).width(Length::Fixed(460.0)).padding(20).style(move |_| container::Style {
            background: Some(Background::Color(bg)),
            border: Border { radius: 20.0.into(), width: 1.0, color: border },
            shadow: Shadow {
                color: Color::from_rgba(0.0, 0.0, 0.0, 0.24),
                offset: Vector::new(0.0, 12.0),
                blur_radius: 36.0,
            },
            ..container::Style::default()
        });
        // 카드 안을 눌렀을 때 뒤 배경이 눌려 닫히지 않게 한다.
        stack![backdrop, container(iced::widget::opaque(card)).center(Fill)]
            .width(Fill)
            .height(Fill)
            .into()
    }

    /// 설정 창의 "컴퓨터 사용" 카드.
    pub(crate) fn view_computer_use_settings(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let st = self.cu();
        let bg_chip = pal.bg_chip;
        let idle = !self.computer_use.busy;
        let switch_row = |title: &'static str, desc: &'static str, on: bool, msg: Msg| {
            row![
                column![
                    text(t(loc, title)).size(12.5).font(font_medium()).color(pal.text_primary),
                    text(t(loc, desc))
                        .size(11.5)
                        .color(pal.text_muted)
                        .wrapping(text::Wrapping::WordOrGlyph),
                ]
                .spacing(3)
                .width(Fill),
                self.cu_button(
                    t(loc, if on { "켜짐" } else { "꺼짐" }),
                    on,
                    idle.then_some(Message::ComputerUse(msg)),
                ),
            ]
            .spacing(12)
            .align_y(Alignment::Center)
        };
        let mut col = column![
            row![
                Icon::Cursor.view(16.0, pal.text_strong),
                text(t(loc, "컴퓨터 사용")).size(14.5).font(font_semibold()).color(pal.text_strong),
            ]
            .spacing(8)
            .align_y(Alignment::Center),
            switch_row(
                "Gemini가 이 컴퓨터의 앱을 사용하도록 허용",
                "화면을 보고 마우스와 키보드로 작업합니다",
                st.enabled,
                Msg::ToggleEnabled,
            ),
        ]
        .spacing(12);
        if let Some(reason) = self.cu().closed_reason() {
            col = col.push(
                text(t(loc, reason))
                    .size(12)
                    .color(pal.warning)
                    .wrapping(text::Wrapping::WordOrGlyph),
            );
        }
        if st.enabled {
            col = col.push(switch_row(
                "모든 앱 허용",
                "앱마다 묻지 않고 바로 사용합니다",
                st.allow_all_apps,
                Msg::ToggleAllowAll,
            ));
            if !st.allow_all_apps {
                col = col.push(self.view_cu_app_list(AppList::Allowed, "허용된 앱", "묻지 않고 사용할 수 있는 앱입니다"));
            }
            col = col.push(self.view_cu_app_list(AppList::Blocked, "차단된 앱", "절대 사용할 수 없는 앱입니다"));
            col = col.push(switch_row(
                "빠른 모드(실험)",
                "실시간 API로 더 빠르게 작업합니다. API 키가 필요합니다",
                st.fast_mode,
                Msg::ToggleFastMode,
            ));
            if st.fast_mode {
                col = col.push(switch_row(
                    "계획 모드(실험)",
                    st.plan_note(),
                    st.fast_plan,
                    Msg::ToggleFastPlan,
                ));
            }
            if st.fast_mode || st.live.has_key {
                col = col.push(self.view_live_key());
            }
            col = col.push(switch_row(
                "크롬 조종(실험)",
                "크롬에 새 탭을 열어 웹 페이지에서 작업합니다. 쓰던 탭은 만지지 않습니다",
                st.chrome,
                Msg::ToggleChrome,
            ));
            if st.chrome || st.chrome_has_key {
                col = col.push(self.view_chrome_key());
            }
            if let Some(warning) = st.slow_pc_warning() {
                col = col.push(
                    text(t(loc, warning))
                        .size(12)
                        .color(pal.warning)
                        .wrapping(text::Wrapping::WordOrGlyph),
                );
            }
            col = col.push(
                row![
                    column![
                        text(t(loc, "어디서나 부르기")).size(12.5).font(font_medium()).color(pal.text_primary),
                        text(t(loc, "단축키를 누르면 작은 입력칸이 떠서 바로 시킬 수 있습니다"))
                            .size(11.5)
                            .color(pal.text_muted)
                            .wrapping(text::Wrapping::WordOrGlyph),
                    ]
                    .spacing(3)
                    .width(Fill),
                    self.cu_button(t(loc, "단축키 정하기"), false, Some(Message::ComputerUse(Msg::OpenQuick))),
                ]
                .spacing(12)
                .align_y(Alignment::Center),
            );
        }
        container(col)
            .padding(14)
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_chip)),
                border: Border { radius: 14.0.into(), ..Border::default() },
                ..container::Style::default()
            })
            .into()
    }

    /// 빠른 모드의 API 키와 이번 달 사용량.
    fn view_live_key(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let idle = !self.computer_use.busy;
        let live = &self.cu().live;
        let note = |s: String, color: Color| {
            text(s).size(11.5).color(color).wrapping(text::Wrapping::WordOrGlyph).width(Fill)
        };
        let mut col = column![].spacing(8);
        if live.has_key {
            col = col
                .push(
                    row![
                        note(t(loc, "API 키가 저장되어 있습니다").to_string(), pal.text_primary),
                        self.cu_button(t(loc, "키 지우기"), false, idle.then_some(Message::ComputerUse(Msg::ClearKey(Key::Live)))),
                    ]
                    .spacing(8)
                    .align_y(Alignment::Center),
                )
                .push(
                    row![
                        note(self.cu().live_usage(loc), pal.text_primary),
                        self.cu_button(
                            t(loc, "남은 크레딧 보기"),
                            false,
                            Some(Message::ComputerUse(Msg::OpenUrl(CREDIT_URL))),
                        ),
                    ]
                    .spacing(8)
                    .align_y(Alignment::Center),
                )
                .push(note(
                    t(loc, "이 앱이 쓴 만큼만 어림한 금액입니다. 남은 크레딧은 Google 결제 화면에서만 볼 수 있습니다.").to_string(),
                    pal.text_muted,
                ));
        } else {
            col = col.push(self.key_input_row(Key::Live, "Gemini API 키", Some(("키 만들기", KEY_URL)))).push(note(
                t(loc, "키를 넣기 전에는 보통 방식으로 작동합니다. 키는 이 컴퓨터에만 저장됩니다.").to_string(),
                pal.text_muted,
            ));
        }
        if let Some(e) = &self.computer_use.live_key.error {
            col = col.push(note(e.clone(), pal.warning));
        }
        col.into()
    }

    /// 키를 넣는 칸과 저장 단추. `get`은 키를 얻는 곳을 여는 단추다.
    fn key_input_row(&self, key: Key, hint: &'static str, get: Option<(&'static str, &'static str)>) -> Element<'_, Message> {
        let loc = self.locale;
        let idle = !self.computer_use.busy;
        let value = match key {
            Key::Live => &self.computer_use.live_key.input.0,
            Key::Chrome => &self.computer_use.chrome_key.input.0,
        };
        let save = (idle && !value.trim().is_empty()).then_some(Message::ComputerUse(Msg::SaveKey(key)));
        let mut line = row![
            text_input(t(loc, hint), value)
                .secure(true)
                .on_input(move |k| Message::ComputerUse(Msg::KeyInput(key, Secret(k))))
                .on_submit_maybe(save.clone())
                .size(12.5)
                .padding(8),
            self.cu_button(t(loc, if idle { "저장" } else { "확인 중…" }), true, save),
        ]
        .spacing(8)
        .align_y(Alignment::Center);
        if let Some((label, url)) = get {
            line = line.push(self.cu_button(t(loc, label), false, Some(Message::ComputerUse(Msg::OpenUrl(url)))));
        }
        line.into()
    }

    /// 크롬 조종의 열쇠와 준비물.
    fn view_chrome_key(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let st = self.cu();
        let idle = !self.computer_use.busy;
        let note = |s: &'static str, color: Color| {
            text(t(loc, s)).size(11.5).color(color).wrapping(text::Wrapping::WordOrGlyph).width(Fill)
        };
        let mut col = column![].spacing(8);
        let missing = match st.chrome_need.as_str() {
            "extension" => Some(("크롬에 Playwright Extension이 없습니다. 먼저 설치해 주세요", "확장 설치 화면 열기", EXTENSION_URL)),
            "node" => Some(("Node.js가 없습니다. 설치한 뒤 데몬을 다시 시작해 주세요", "Node.js 화면 열기", NODE_URL)),
            _ => None,
        };
        if let Some((what, label, url)) = missing {
            col = col.push(
                row![
                    note(what, pal.warning),
                    self.cu_button(t(loc, label), false, Some(Message::ComputerUse(Msg::OpenUrl(url)))),
                ]
                .spacing(8)
                .align_y(Alignment::Center),
            );
        }
        if st.chrome_has_key {
            col = col.push(
                row![
                    note("크롬 열쇠가 저장되어 있습니다", pal.text_primary),
                    self.cu_button(
                        t(loc, "열쇠 지우기"),
                        false,
                        idle.then_some(Message::ComputerUse(Msg::ClearKey(Key::Chrome))),
                    ),
                ]
                .spacing(8)
                .align_y(Alignment::Center),
            );
        } else if missing.is_none() {
            col = col
                .push(self.key_input_row(Key::Chrome, "크롬 열쇠", None))
                .push(note(
                    "크롬 도구 막대에서 Playwright Extension을 누르면 열쇠가 나옵니다. 그대로 복사해 넣어 주세요. 열쇠는 이 컴퓨터에만 저장됩니다.",
                    pal.text_muted,
                ));
        }
        if let Some(e) = &self.computer_use.chrome_key.error {
            col = col.push(text(e).size(11.5).color(pal.warning).wrapping(text::Wrapping::WordOrGlyph));
        }
        col.into()
    }

    fn view_cu_app_list(&self, list: AppList, title: &'static str, desc: &'static str) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let (hover, fg) = (pal.bg_hover, pal.text_primary);
        let idle = !self.computer_use.busy;
        let open = self.computer_use.picker == Some(list);
        let mut col = column![
            row![
                column![
                    text(t(loc, title)).size(12.5).font(font_medium()).color(pal.text_primary),
                    text(t(loc, desc)).size(11.5).color(pal.text_muted),
                ]
                .spacing(3)
                .width(Fill),
                self.cu_button(
                    t(loc, if open { "닫기" } else { "앱 추가" }),
                    false,
                    idle.then_some(Message::ComputerUse(Msg::OpenPicker(list))),
                ),
            ]
            .align_y(Alignment::Center),
        ]
        .spacing(6);
        for (idx, app) in self.app_list(list).iter().enumerate() {
            col = col.push(
                row![
                    text(&app.name).size(12.5).color(pal.text_secondary).width(Fill),
                    button(Icon::Close.view(12.0, pal.text_secondary))
                        .on_press_maybe(
                            idle.then_some(Message::ComputerUse(Msg::RemoveApp(list, idx))),
                        )
                        .padding(6)
                        .style(move |_, s| ghost_btn_style(s, hover, fg, 12.0)),
                ]
                .align_y(Alignment::Center),
            );
        }
        if open {
            let q = self.computer_use.picker_query.to_lowercase();
            let mut found = column![].spacing(2);
            let taken = self.app_list(list);
            for (idx, app) in self
                .computer_use
                .apps
                .iter()
                .enumerate()
                .filter(|(_, a)| a.name.to_lowercase().contains(&q) && !taken.iter().any(|x| x.id == a.id))
            {
                found = found.push(
                    button(text(&app.name).size(12.5).color(pal.text_primary))
                        .on_press_maybe(idle.then_some(Message::ComputerUse(Msg::AddApp(list, idx))))
                        .width(Fill)
                        .padding([5, 8])
                        .style(move |_, s| ghost_btn_style(s, hover, fg, 8.0)),
                );
            }
            col = col
                .push(
                    text_input(t(loc, "앱 이름 검색"), &self.computer_use.picker_query)
                        .on_input(|q| Message::ComputerUse(Msg::PickerQuery(q)))
                        .size(12.5)
                        .padding(8),
                )
                .push(scrollable(found).height(Length::Fixed(180.0)).width(Fill));
        }
        col.into()
    }

    /// 입력창에 붙는 "컴퓨터 사용" 칩.
    pub(crate) fn view_computer_use_chip(&self) -> Element<'_, Message> {
        let pal = &self.palette;
        let (accent, soft, hover) = (pal.accent, pal.accent_soft, pal.bg_hover);
        container(
            row![
                Icon::Cursor.view(14.0, accent),
                text(t(self.locale, "컴퓨터 사용")).size(12.5).font(font_medium()).color(accent),
                button(container(Icon::Close.view(12.0, accent)).center(Fill))
                    .on_press(Message::ComputerUse(Msg::Detach))
                    .padding(0)
                    .width(Length::Fixed(18.0))
                    .height(Length::Fixed(18.0))
                    .style(move |_, s| ghost_btn_style(s, hover, accent, 9.0)),
            ]
            .spacing(5)
            .align_y(Alignment::Center),
        )
        .padding([4, 9])
        .style(move |_| container::Style {
            background: Some(Background::Color(soft)),
            border: Border { radius: 14.0.into(), width: 1.0, color: accent },
            ..container::Style::default()
        })
        .into()
    }
}

/// @ 목록에 보일 이름과 설명.
pub(crate) fn mention_entry(loc: Locale) -> (String, String, String) {
    (
        MENTION.into(),
        t(loc, "Gemini가 이 컴퓨터를 사용해 작업하게 합니다").into(),
        t(loc, "도구").into(),
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    use iced::widget::text_editor;
    use serde_json::json;

    fn app(state: serde_json::Value) -> App {
        let (mut app, _) = App::new(true);
        app.remote_status = serde_json::from_value(json!({
            "device_id": "dev-a", "device_name": "pc", "remote_enabled": true, "computer_use": state
        }))
        .expect("상태");
        app
    }

    fn send(app: &mut App, body: &str) {
        app.composer = text_editor::Content::with_text(body);
        let _ = app.update(Message::SendPrompt);
    }

    #[test]
    fn 꺼져_있으면_보내기_전에_묻고_글을_남긴다() {
        let mut app = app(json!({"enabled": false}));
        send(&mut app, "@Computer Use 계산기 열어줘");
        assert_eq!(app.computer_use.prompt, Some(Prompt::Enable { send: true }));
        assert!(app.messages.is_empty());
        assert!(app.composer.text().contains("계산기 열어줘"));

        // 아니요: 아무것도 바뀌지 않는다.
        let _ = app.update(Message::ComputerUse(Msg::ClosePrompt));
        assert!(app.messages.is_empty() && !app.remote_status.computer_use.enabled);

        // 사용 설정: 켜진 뒤 쓰던 글을 보낸다.
        send(&mut app, "@Computer Use 계산기 열어줘");
        let _ = app.update(Message::ComputerUse(Msg::ConfirmPrompt));
        assert!(app.messages.is_empty(), "데몬이 켜졌다고 답하기 전에 보내면 안 됨");
        let state = serde_json::from_value(json!({"enabled": true, "eligibility": "yes"})).expect("상태");
        let _ = app.update(Message::ComputerUse(Msg::Done { then_send: true, result: Ok(state) }));
        assert_eq!(app.messages[0].raw_text, "@Computer Use 계산기 열어줘");
        assert!(app.composer_mode == ComposerMode::Task);
    }

    #[test]
    fn 칩을_붙이면_멘션을_넣어_이_컴퓨터로_보낸다() {
        let mut app = app(json!({"enabled": true, "eligibility": "yes"}));
        app.selected_device_id = Some("dev-b".into());
        let _ = app.update(Message::ComputerUse(Msg::Pick));
        assert!(app.computer_use.attached);
        send(&mut app, "계산기 열어줘");
        assert_eq!(app.messages[0].raw_text, "@Computer Use 계산기 열어줘");
        assert_eq!(app.selected_device_id.as_deref(), Some("dev-a"));
        assert!(!app.computer_use.attached, "칩은 한 번 보내면 떨어진다");
    }

    #[test]
    fn 컴퓨터_사용을_부르면_가이드_학습이_꺼진다() {
        let mut app = app(json!({"enabled": true, "eligibility": "yes"}));
        app.selected_feature_mode = crate::FEATURE_MODE_GUIDED_LEARNING;
        let _ = app.update(Message::ComputerUse(Msg::Pick));
        assert!(app.computer_use.attached);
        assert_eq!(app.selected_feature_mode, 0);
    }

    #[test]
    fn 계정에_열리지_않았으면_보내지_않고_알린다() {
        for reason in ["language", "no"] {
            let mut app = app(json!({"enabled": true, "eligibility": reason}));
            send(&mut app, "@computer use 계산기");
            assert!(app.messages.is_empty() && app.toast.is_some(), "{reason}");
        }
        let mut app = app(json!({"enabled": true, "eligibility": "no"}));
        app.toast = None;
        let _ = app.update(Message::ComputerUse(Msg::Pick));
        assert!(!app.computer_use.attached && app.toast.is_some());
    }

    #[test]
    fn 평범한_글은_그대로_보낸다() {
        let mut app = app(json!({"enabled": false}));
        send(&mut app, "computer use 가 뭐야?");
        assert_eq!(app.messages[0].raw_text, "computer use 가 뭐야?");
        assert!(app.computer_use.prompt.is_none());
    }

    #[test]
    fn 모두_허용은_확인을_거친다() {
        let mut app = app(json!({"enabled": true}));
        let _ = app.update(Message::ComputerUse(Msg::ToggleAllowAll));
        assert_eq!(app.computer_use.prompt, Some(Prompt::AllowAll));
        assert!(!app.computer_use.busy, "확인 전에는 데몬에 보내면 안 됨");
        let _ = app.update(Message::ComputerUse(Msg::ConfirmPrompt));
        assert!(app.computer_use.busy);
    }

    #[test]
    fn 화면_글은_모두_번역되어_있다() {
        let source = include_str!("computer_use.rs");
        let source = &source[..source.find("#[cfg(test)]").expect("시험 앞부분")];
        let hangul = |s: &str| s.chars().any(|c| ('가'..='힣').contains(&c));
        let mut seen = 0;
        for line in source.lines().filter(|l| !l.trim_start().starts_with("//")) {
            for lit in line.split('"').skip(1).step_by(2).filter(|s| hangul(s) && !s.starts_with('@')) {
                seen += 1;
                for loc in [Locale::En, Locale::Ja, Locale::Zh] {
                    assert_ne!(t(loc, lit), lit, "번역 없음({loc:?}): {lit}");
                }
            }
        }
        assert!(seen > 40);
    }

    #[test]
    fn 빠른_모드는_켜고_키를_넣은_컴퓨터_사용에만_쓴다() {
        let state = |on: bool, key: bool| json!({"enabled": true, "fast_mode": on, "live": {"has_key": key}});
        let ask = "@Computer Use 계산기 열어줘";
        assert!(app(state(true, true)).runs_fast(ask));
        assert!(!app(state(true, true)).runs_fast("계산기 열어줘"));
        assert!(!app(state(true, false)).runs_fast(ask));
        assert!(!app(state(false, true)).runs_fast(ask));
        assert!(!app(json!({"enabled": false, "fast_mode": true, "live": {"has_key": true}})).runs_fast(ask));
    }

    #[test]
    fn 계획_모드는_켤_때마다_묻고_느려질_수_있으면_알린다() {
        let mut app = app(json!({"enabled": true, "fast_mode": true}));
        let _ = app.update(Message::ComputerUse(Msg::ToggleFastPlan));
        assert_eq!(app.computer_use.prompt, Some(Prompt::FastPlan), "실험 기능이라 먼저 묻는다");
        assert!(!app.computer_use.busy, "확인 전에는 데몬에 보내면 안 됨");
        assert_eq!(Prompt::FastPlan.patch(), json!({"fast_plan": true}));

        let state = |v: serde_json::Value| -> ComputerUseState { serde_json::from_value(v).expect("상태") };
        let on = state(json!({"enabled": true, "a11y_on": true}));
        assert!(on.slow_pc_warning().is_some_and(|w| w.contains("느려질")), "빠른 모드가 꺼져 있어도 알린다");
        let plan = state(json!({"enabled": true, "fast_mode": true, "fast_plan": true}));
        assert_eq!(plan.slow_pc_warning(), None);
        assert!(plan.plan_note().contains("한 번에"));
        assert!(state(json!({"fast_plan": true, "plan_unready": true})).plan_note().contains("보통 빠른 모드"));
    }

    #[test]
    fn 키는_로그에_보이지_않고_저장하면_칸이_빈다() {
        let mut app = app(json!({"enabled": true, "fast_mode": true}));
        let msg = Msg::KeyInput(Key::Live, Secret("AQ.secret".into()));
        assert!(!format!("{msg:?}").contains("secret"));
        let _ = app.update(Message::ComputerUse(msg));
        assert!(!format!("{:?}", app.computer_use).contains("secret"));

        // 틀린 키면 이유를 보이고 쓰던 글은 남긴다.
        let _ = app.update(Message::ComputerUse(Msg::KeyDone(Key::Live, Err("틀림".into()))));
        assert_eq!(app.computer_use.live_key.input.0, "AQ.secret");
        assert_eq!(app.computer_use.live_key.error.as_deref(), Some("틀림"));

        let saved = serde_json::from_value(json!({"enabled": true, "live": {"has_key": true}})).unwrap();
        let _ = app.update(Message::ComputerUse(Msg::SaveKey(Key::Live)));
        assert!(app.computer_use.busy && app.computer_use.live_key.error.is_none());
        let _ = app.update(Message::ComputerUse(Msg::KeyDone(Key::Live, Ok(Box::new(saved)))));
        assert!(app.computer_use.live_key.input.0.is_empty() && app.cu().live.has_key);
    }

    #[test]
    fn 크롬_조종은_묻고_켜고_열쇠는_따로_둔다() {
        let mut app = app(json!({"enabled": true, "fast_mode": true}));
        let _ = app.update(Message::ComputerUse(Msg::ToggleChrome));
        assert_eq!(app.computer_use.prompt, Some(Prompt::Chrome), "로그인된 사이트를 쓰므로 먼저 묻는다");
        assert!(!app.computer_use.busy, "확인 전에는 데몬에 보내면 안 됨");
        assert_eq!(Prompt::Chrome.patch(), json!({"chrome": true}));

        let msg = Msg::KeyInput(Key::Chrome, Secret("chrome-secret".into()));
        assert!(!format!("{msg:?}").contains("secret"));
        let _ = app.update(Message::ComputerUse(msg));
        assert!(app.computer_use.live_key.input.0.is_empty(), "API 키 칸과 섞이면 안 됨");
        assert!(!format!("{:?}", app.computer_use).contains("chrome-secret"));
        let _ = app.update(Message::ComputerUse(Msg::KeyDone(Key::Chrome, Err("틀림".into()))));
        assert_eq!(app.computer_use.chrome_key.error.as_deref(), Some("틀림"));
        assert_eq!(app.computer_use.live_key.error, None);
        assert_ne!(Key::Chrome.path(), Key::Live.path());

        // 켜져 있으면 묻지 않고 바로 끈다.
        app.remote_status.computer_use = serde_json::from_value(json!({"enabled": true, "chrome": true})).unwrap();
        app.computer_use.prompt = None;
        let _ = app.update(Message::ComputerUse(Msg::ToggleChrome));
        assert!(app.computer_use.prompt.is_none() && app.computer_use.busy);
    }

    #[test]
    fn 빠른_모드는_먼저_묻고_켠다() {
        let mut app = app(json!({"enabled": true}));
        let _ = app.update(Message::ComputerUse(Msg::ToggleFastMode));
        assert_eq!(app.computer_use.prompt, Some(Prompt::FastMode));
        assert!(!app.computer_use.busy);
    }

    #[test]
    fn 띠의_중지는_빠른_모드_답변도_멈춘다() {
        for (owner, stops) in [("fast-1a2b", true), ("다른_대화", false)] {
            let mut app = app(json!({"enabled": true, "active": true, "session_id": owner, "control": "gemini"}));
            app.is_streaming = true;
            let _ = app.update(Message::ComputerUse(Msg::Control("stop")));
            assert_eq!(app.is_streaming, !stops, "{owner}");
        }
    }
}
