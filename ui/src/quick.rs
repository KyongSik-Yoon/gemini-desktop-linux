//! 어디서나 부르는 작은 창. 단축키를 누르면 화면 위쪽에 입력칸이 뜨고, 적은 일을 Gemini가 이 컴퓨터로 한다.
//!
//! 앱 창과 따로 도는 프로그램이다(`gemini-ui --ask`). 쉴 때는 화면에 아무것도 없다.
//! 막고 멈추는 일은 데몬의 문지기(`internal/computeruse`)가 한다. 여기서는 보여 주고 답만 전한다.

mod measure;
mod view;

use std::fs::File;
use std::io::{Read, Write};
use std::os::unix::net::{UnixListener, UnixStream};
use std::os::unix::process::CommandExt;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::Duration;

use iced::futures::{SinkExt, Stream};
use iced::keyboard::{self, Key, Modifiers, key};
use iced::widget::Space;
use iced::window::Id;
use iced::{Color, Element, Subscription, Task, event, mouse, task};
use iced_exwlshell::daemon;
use iced_exwlshell::reexport::{Anchor, KeyboardInteractivity, Layer, LayerSize, Margin, NewLayerShellSettings};
use iced_exwlshell::settings::{ExWlSettings, LayerShellSettings, StartMode};
use iced_exwlshell::to_exwlshell_message;

use crate::computer_use::{MENTION, Prompt, action_label, mentions_computer_use};
use crate::hotkey::{self, Combo, Keys};
use crate::i18n::{LanguagePref, Locale, t};
use crate::ipc::{
    self, BardModeOption, ChatStreamChunk, ChatStreamRequest, ComputerUseState, ModelsResponse, RemoteEvent,
    RemoteStatusSnapshot, StreamEvent, UIPreferences,
};
use crate::theme::{AppTheme, ThemeMode, font_regular};

/// 창의 이름. 데몬이 이 이름으로 우리 창을 알아보고 Gemini가 못 누르게 막는다
/// (`internal/cua/windows.go`의 `QuickBarNamespace`와 같아야 한다).
const NAMESPACE: &str = "gemini-quick";
const INPUT: &str = "quick-ask";
/// 물음이 뜨고 이만큼은 허락을 받지 않는다. 뜨기 전에 누르던 것이 허락이 되면 안 된다.
const SETTLE: Duration = Duration::from_millis(400);
/// 데몬이 띄운 것은 보일 것이 없어지고 이만큼 뒤에 끝난다.
const LINGER: Duration = Duration::from_secs(30);

/// 작은 창을 켜는 까닭.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Ask {
    /// 단축키. 부르거나, 넣거나, 하던 일을 멈춘다.
    Toggle,
    /// 설정을 연 채로 부른다.
    Settings,
    /// 멈추기 단축키. 하던 일을 멈추고 창을 거둔다. 아무것도 띄우지 않는다.
    Stop,
    /// 데몬이 부른다. 물음과 진행 상황만 보여 준다.
    Watch,
}

/// 지금 화면에 있는 것.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Shape {
    /// 입력칸과 그 아래 판.
    Bar,
    /// 일하는 동안의 가는 띠.
    Strip,
    /// 앱 허락 물음.
    Card,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Page {
    Main,
    Model,
    Shortcut,
}

#[to_exwlshell_message]
#[derive(Debug, Clone)]
pub(crate) enum Msg {
    Call(Ask),
    Typed(String),
    Submit,
    /// 마우스가 창 위에 있는지. 설정 단추는 이때만 보인다.
    Over(bool),
    Clicked(Id),
    Escape(Id),
    Key(key::Physical, Modifiers),
    Focus,
    /// 입력칸을 잡은 뒤 한 번 더 그리게 하는 빈 메시지. 그래야 한글 입력기가 켜진다.
    Focused,
    Remote(RemoteEvent),
    Prefs(Result<UIPreferences, String>),
    /// `ask`가 있으면 모델을 알아낸 뒤 보내려던 글이다.
    Models { ask: Option<String>, result: Result<ModelsResponse, String> },
    Stream(u64, StreamEvent),
    State(Result<Box<ComputerUseState>, String>),
    /// 켜고 나서 쓰던 글을 보낸다.
    EnabledThenSend(Result<Box<ComputerUseState>, String>),
    Settled(String),
    Quit(u64),
    Open(Option<Page>),
    Back,
    Fast(bool),
    Plan(bool),
    AllowAll(bool),
    Confirm(bool),
    Model(String),
    Level(i32),
    Modifier(u32),
    StopKey(bool),
    Keys(Keys),
    SaveKeys,
    KeysSaved(Result<Keys, String>),
    Answer(&'static str),
    Control(&'static str),
    Stop,
    Copy,
    CopyCommand,
    Dismiss,
    OpenApp,
}

/// 이 창에서 시킨 일.
struct Run {
    handle: task::Handle,
    request: String,
    text: String,
    fast: bool,
}

struct Answer {
    text: String,
    failed: bool,
    copied: bool,
}

/// 이어서 시킬 때 쓰는 대화 번호. 빠른 모드에는 없다.
#[derive(Default)]
struct Talk {
    conversation: String,
    request: String,
    response: String,
}

struct Surface {
    id: Id,
    shape: Shape,
    size: (u32, u32),
    held: bool,
}

struct Quick {
    loc: Locale,
    palette: AppTheme,
    prefs: UIPreferences,
    models: Vec<BardModeOption>,
    status: RemoteStatusSnapshot,
    connected: bool,
    /// 마지막으로 본 동작. 동작 사이에 글이 깜빡이지 않게 남겨 둔다.
    doing: Option<&'static str>,

    surface: Option<Surface>,
    /// 사용자가 부른 입력칸이 떠 있다.
    open: bool,
    /// 입력칸이 키보드를 쥐고 있다.
    held: bool,
    over: bool,
    /// 사용자가 한 번이라도 불렀다. 다음에 바로 뜨도록 남아 있는다.
    resident: bool,
    quiet: u64,

    input: String,
    page: Option<Page>,
    confirm: Option<Prompt>,
    /// 누를 수 있게 된 물음의 번호.
    settled: Option<String>,
    /// 설정을 바꾸지 못했을 때의 까닭.
    trouble: Option<String>,

    seq: u64,
    run: Option<Run>,
    /// 답을 이미 받은 조작. 데몬이 끝났다고 알리기 전이라도 띠를 거둔다.
    finished: Option<String>,
    answer: Option<Answer>,
    talk: Talk,

    keys: Keys,
    draft: Combo,
    /// 멈추기 단축키도 걸지 사용자가 고른 것. 안 골랐으면 `stop_key`가 정한다.
    stop_choice: Option<bool>,
    /// 빠른 모드 연결을 미리 열라고 데몬에 알렸다. 부탁을 보내거나 창을 닫으면 끝난다.
    warmed: bool,
}

fn later(after: Duration, message: Msg) -> Task<Msg> {
    // 타이머는 돌기 시작할 때 만든다.
    Task::perform(async move { tokio::time::sleep(after).await }, move |()| message.clone())
}

impl Quick {
    fn boot(ask: Ask) -> (Self, Task<Msg>) {
        let mut quick = Self {
            loc: LanguagePref::System.resolve(),
            palette: AppTheme::load_with_mode(ThemeMode::System, false),
            prefs: UIPreferences::default(),
            models: Vec::new(),
            status: RemoteStatusSnapshot::default(),
            connected: false,
            doing: None,
            surface: None,
            open: false,
            held: false,
            over: false,
            resident: false,
            quiet: 0,
            input: String::new(),
            page: None,
            confirm: None,
            settled: None,
            trouble: None,
            seq: 0,
            run: None,
            finished: None,
            answer: None,
            talk: Talk::default(),
            keys: Keys::default(),
            draft: Combo::default(),
            stop_choice: None,
            warmed: false,
        };
        let first = if ask == Ask::Watch {
            Task::batch([load_prefs(), later(LINGER, Msg::Quit(0))])
        } else {
            quick.update(Msg::Call(ask))
        };
        (quick, first)
    }

    fn cu(&self) -> &ComputerUseState {
        &self.status.computer_use
    }

    /// 조작 중이거나 답을 기다린다.
    fn working(&self) -> bool {
        let cu = self.cu();
        self.run.is_some()
            || cu.pending.is_some()
            || (cu.active && self.finished.as_deref() != Some(cu.session_id.as_str()))
    }

    fn shape(&self) -> Option<Shape> {
        if self.cu().pending.is_some() {
            Some(Shape::Card)
        } else if self.working() {
            Some(Shape::Strip)
        } else {
            self.open.then_some(Shape::Bar)
        }
    }

    fn subscription(&self) -> Subscription<Msg> {
        let input = event::listen_with(|event, status, id| match event {
            iced::Event::Mouse(mouse::Event::ButtonReleased(mouse::Button::Left)) => Some(Msg::Clicked(id)),
            iced::Event::Keyboard(keyboard::Event::KeyPressed { key, physical_key, modifiers, .. }) => {
                if key == Key::Named(key::Named::Escape) {
                    Some(Msg::Escape(id))
                } else {
                    // 입력칸이 받은 글자는 여기로 오지 않는다.
                    (status == event::Status::Ignored).then_some(Msg::Key(physical_key, modifiers))
                }
            }
            _ => None,
        });
        Subscription::batch([
            input,
            Subscription::run(ipc::stream_remote_events).map(Msg::Remote),
            Subscription::run(listen),
        ])
    }

    fn view(&self, id: Id) -> Element<'_, Msg> {
        match &self.surface {
            Some(s) if s.id == id => self.draw(s.shape).1,
            _ => Space::new().into(),
        }
    }

    fn update(&mut self, message: Msg) -> Task<Msg> {
        let task = self.react(message);
        Task::batch([task, self.sync()])
    }

    /// 보여야 할 것에 맞춰 표면을 띄우고, 거두고, 크기를 맞춘다.
    fn sync(&mut self) -> Task<Msg> {
        let Some(shape) = self.shape() else {
            self.over = false;
            let Some(old) = self.surface.take() else {
                return Task::none();
            };
            self.quiet += 1;
            let close = Task::done(Msg::RemoveWindow(old.id));
            return if self.resident {
                close
            } else {
                Task::batch([close, later(LINGER, Msg::Quit(self.quiet))])
            };
        };
        let (wide, high) = self.draw(shape).0;
        let size = (wide.ceil() as u32, high.ceil() as u32);
        let held = shape == Shape::Bar && self.held;
        let keyboard = if held { KeyboardInteractivity::Exclusive } else { KeyboardInteractivity::None };

        if let Some(now) = self.surface.as_mut().filter(|s| s.shape == shape) {
            let mut tasks = Vec::new();
            if now.size != size {
                now.size = size;
                tasks.push(Task::done(Msg::LayoutChange {
                    id: now.id,
                    anchor: Anchor::Top,
                    size: LayerSize::px(size.0, size.1),
                }));
            }
            if now.held != held {
                now.held = held;
                tasks.push(Task::done(Msg::KeyboardInteractivityChange {
                    id: now.id,
                    keyboard_interactivity: keyboard,
                }));
                if held {
                    tasks.push(focus());
                }
            }
            return Task::batch(tasks);
        }

        let close = self.surface.take().map_or_else(Task::none, |old| Task::done(Msg::RemoveWindow(old.id)));
        self.over = false;
        let mode = ThemeMode::from_str(&self.prefs.theme_mode);
        self.palette = AppTheme::load_with_mode(mode, false);
        let (top, zone) = match shape {
            // 띠는 위쪽 막대 자리에 겹쳐, 일하는 앱의 창을 가리지 않는다.
            Shape::Strip => (1, Some(-1)),
            Shape::Bar | Shape::Card => (8, None),
        };
        let (id, show) = Msg::layershell_open(NewLayerShellSettings {
            size: LayerSize::px(size.0, size.1),
            anchor: Anchor::Top,
            layer: Layer::Overlay, // 전체 화면 앱 위에도 보여야 한다
            margin: Some(Margin { top, right: 0, bottom: 0, left: 0 }),
            exclusive_zone: zone,
            keyboard_interactivity: keyboard,
            namespace: Some(NAMESPACE.into()),
            ..Default::default()
        });
        self.surface = Some(Surface { id, shape, size, held });
        Task::batch([close, show, if held { focus() } else { Task::none() }])
    }

    fn summon(&mut self, page: Option<Page>) -> Task<Msg> {
        self.open = true;
        self.held = true;
        let open = page.map_or_else(Task::none, |p| self.go(Some(p)));
        // 앱에서 바꾼 설정과 모델을 따라간다.
        Task::batch([open, load_prefs(), load_models(None), self.keep_warm()])
    }

    fn dismiss(&mut self) -> Task<Msg> {
        self.open = false;
        self.held = false;
        self.page = None;
        self.confirm = None;
        self.trouble = None;
        self.answer = None;
        self.input.clear();
        self.talk = Talk::default();
        self.keep_warm()
    }

    /// 글을 치는 동안 빠른 모드 연결을 미리 열어 둔다. 보낼 때 연결 시간이 빠진다.
    /// 열어 두기만 하면 요금이 들지 않는다. 데몬은 90초 안에 안 쓰면 스스로 닫는다.
    fn keep_warm(&mut self) -> Task<Msg> {
        let typing = self.open && self.held && self.run.is_none() && self.cu().fast_ready();
        if typing == self.warmed {
            return Task::none();
        }
        self.warmed = typing;
        // 옛 데몬은 이 말을 몰라 오류를 내지만, 미리 못 열 뿐이니 알리지 않는다.
        Task::perform(ipc::control_computer_use(if typing { "warm" } else { "cool" }), |_| Msg::Focused)
    }

    fn go(&mut self, page: Option<Page>) -> Task<Msg> {
        self.page = page;
        self.trouble = None;
        match page {
            Some(Page::Main | Page::Shortcut) => {
                self.draft = self.keys.ours.clone().unwrap_or_default();
                self.stop_choice = None;
                Task::batch([Task::perform(hotkey::read(), Msg::Keys), focus()])
            }
            Some(Page::Model) => Task::none(),
            None => focus(),
        }
    }

    fn patch(&self, patch: serde_json::Value) -> Task<Msg> {
        Task::perform(ipc::patch_computer_use(patch), Msg::State)
    }

    fn fail(&mut self, reason: &str) -> Task<Msg> {
        self.answer = Some(Answer { text: reason.to_string(), failed: true, copied: false });
        self.open = true;
        Task::none()
    }

    fn submit(&mut self) -> Task<Msg> {
        let request = self.input.trim().to_string();
        if request.is_empty() || self.working() {
            return Task::none();
        }
        self.page = None;
        if !self.connected {
            return self.fail(t(
                self.loc,
                "gemini-remote 데몬에 연결할 수 없습니다. 터미널에서 이 명령을 실행해 주세요: systemctl --user start gemini-remote",
            ));
        }
        if !self.cu().enabled {
            self.confirm = Some(Prompt::Enable { send: true });
            return Task::none();
        }
        if self.cu().fast_ready() {
            return self.start(request);
        }
        if let Some(reason) = self.status.computer_use_blocker() {
            return self.fail(t(self.loc, reason));
        }
        if self.models.is_empty() {
            return load_models(Some(request));
        }
        self.start(request)
    }

    /// 멈추기 단축키와, 그것을 걸지. 남이 쓰는 것은 사용자가 켜야만 바꾼다.
    fn stop_key(&self) -> Option<(Combo, bool)> {
        let combo = self.draft.stop()?;
        let free = self.keys.taken_by(&combo).is_none();
        let on = self.stop_choice.unwrap_or(free && (self.keys.stop.is_some() || self.keys.ours.is_none()));
        Some((combo, on))
    }

    /// 새로 저장할 단축키들. 바뀐 것이 없거나 쓸 수 없으면 없다.
    fn new_keys(&self) -> Option<(Combo, Option<Combo>)> {
        let stop = self.stop_key().and_then(|(combo, on)| on.then_some(combo));
        let same = self.keys.ours.as_ref() == Some(&self.draft) && self.keys.stop == stop;
        (self.draft.usable() && !same).then(|| (self.draft.clone(), stop))
    }

    /// 보통 모드에서 쓸 모델. 따로 고르지 않았으면 앱에서 고른 것이다.
    fn model(&self) -> Option<&BardModeOption> {
        let by_id = |id: &str| self.models.iter().find(|m| !id.is_empty() && m.id == id);
        by_id(&self.prefs.quick_model_id)
            .or_else(|| by_id(&self.prefs.selected_model_id))
            .or_else(|| self.picker().next())
    }

    fn picker(&self) -> impl Iterator<Item = &BardModeOption> {
        let any = self.models.iter().any(|m| m.in_picker);
        self.models.iter().filter(move |m| m.in_picker || !any)
    }

    fn level(&self) -> i32 {
        self.prefs
            .quick_thinking_level
            .or(Some(self.prefs.thinking_level))
            .filter(|l| *l > 0)
            .unwrap_or(crate::THINKING_MEDIUM)
    }

    fn request(&self, request: &str, fast: bool) -> ChatStreamRequest {
        let model = self.model().filter(|_| !fast);
        let text = if mentions_computer_use(request) {
            request.to_string()
        } else {
            format!("@{MENTION} {request}")
        };
        ChatStreamRequest {
            text,
            conversation_id: self.talk.conversation.clone(),
            parent_request_id: self.talk.request.clone(),
            parent_response_id: self.talk.response.clone(),
            temporary: false,
            bot_id: String::new(),
            project_id: String::new(),
            mode_category: model.map_or(0, |m| m.mode_category),
            mode_variant_id: model.map_or_else(String::new, |m| m.id.clone()),
            skip_thinking: false,
            thinking_level: if model.is_some_and(|m| m.supports_thinking) { self.level() } else { 0 },
            feature_mode: 0,
            personal_intelligence: self.prefs.personal_intelligence,
            agent_task: true,
            agent_direct_message: false,
            target_device_id: self.status.device_id.clone(),
            target_device_name: self.status.device_name.clone(),
            file_paths: Vec::new(),
            fast_computer_use: fast,
        }
    }

    fn start(&mut self, request: String) -> Task<Msg> {
        let fast = self.cu().fast_ready();
        if fast {
            self.talk = Talk::default();
        }
        let body = self.request(&request, fast);
        self.seq += 1;
        let seq = self.seq;
        let (work, handle) = Task::run(ipc::stream_chat(body), move |ev| Msg::Stream(seq, ev)).abortable();
        self.run = Some(Run { handle, request, text: String::new(), fast });
        self.warmed = false; // 미리 연 연결은 이 부탁이 가져간다
        self.finished = None;
        self.doing = None;
        self.answer = None;
        self.confirm = None;
        self.page = None;
        self.input.clear();
        // 키보드를 놓는다. 일할 앱이 글자를 받아야 한다.
        self.open = false;
        self.held = false;
        work
    }

    fn finish(&mut self) -> Option<Run> {
        self.finished = self.cu().active.then(|| self.cu().session_id.clone());
        self.run.take()
    }

    fn stop(&mut self) -> Task<Msg> {
        let mut tasks = Vec::new();
        if self.cu().active || self.cu().pending.is_some() {
            tasks.push(Task::perform(ipc::control_computer_use("stop"), Msg::State));
        }
        self.status.computer_use.pending = None;
        if let Some(run) = self.finish() {
            run.handle.abort();
            self.seq += 1;
            if !run.fast && !self.talk.request.is_empty() {
                let abort = ipc::abort_generation(self.talk.conversation.clone(), self.talk.request.clone());
                tasks.push(Task::perform(abort, |_| Msg::Focused));
            }
        }
        tasks.push(self.dismiss());
        Task::batch(tasks)
    }

    fn heard(&mut self, chunk: &ChatStreamChunk) {
        for (mine, new) in [
            (&mut self.talk.conversation, &chunk.conversation_id),
            (&mut self.talk.request, &chunk.request_id),
            (&mut self.talk.response, &chunk.response_id),
        ] {
            if !new.is_empty() {
                mine.clone_from(new);
            }
        }
        if let Some(run) = &mut self.run {
            if chunk.text.is_empty() {
                run.text.push_str(&chunk.delta);
            } else {
                run.text.clone_from(&chunk.text);
            }
        }
    }

    fn streamed(&mut self, event: StreamEvent) -> Task<Msg> {
        match event {
            StreamEvent::Chunk(chunk) => self.heard(&chunk),
            StreamEvent::Done(chunk) => {
                self.heard(&chunk);
                let Some(run) = self.finish() else {
                    return Task::none();
                };
                let text = plain(&run.text);
                let text = if text.is_empty() { t(self.loc, "끝났습니다").to_string() } else { text };
                self.answer = Some(Answer { text, failed: false, copied: false });
                self.open = true;
            }
            StreamEvent::Error(error) => {
                let Some(run) = self.finish() else {
                    return Task::none();
                };
                self.input = run.request; // 고쳐서 다시 시킬 수 있게 돌려준다
                return self.fail(&error);
            }
        }
        Task::none()
    }

    fn new_state(&mut self, state: Box<ComputerUseState>) -> Task<Msg> {
        self.status.computer_use = state;
        if !self.cu().active {
            self.finished = None;
        }
        let Some(pending) = &self.cu().pending else {
            self.settled = None;
            return Task::none();
        };
        if self.settled.as_ref() == Some(&pending.id) {
            return Task::none();
        }
        later(SETTLE, Msg::Settled(pending.id.clone()))
    }

    fn remote(&mut self, event: RemoteEvent) -> Task<Msg> {
        match event {
            RemoteEvent::Status(snapshot) => {
                self.connected = true;
                self.status = snapshot;
                self.doing = action_label(&self.status.current_tool).or(self.doing);
                let state = std::mem::take(&mut self.status.computer_use);
                let seen = self.new_state(state);
                // 처음 뜰 때는 상태를 받은 뒤에야 빠른 모드인지 안다.
                Task::batch([seen, self.keep_warm()])
            }
            RemoteEvent::Tool(tool) => {
                if matches!(tool.phase.as_str(), "started" | "start") {
                    self.doing = action_label(&tool.tool_name).or(self.doing);
                }
                Task::none()
            }
        }
    }

    fn react(&mut self, message: Msg) -> Task<Msg> {
        match message {
            Msg::Call(ask) => {
                match ask {
                    Ask::Watch => return Task::none(),
                    Ask::Stop => return if self.working() { self.stop() } else { self.dismiss() },
                    Ask::Toggle | Ask::Settings => {}
                }
                self.resident = true;
                if self.working() {
                    return self.stop();
                }
                if let Some(exe) = replaced() {
                    // 앱이 새 판으로 바뀌었다. 새 판으로 다시 뜬다.
                    let arg = if ask == Ask::Settings { "--ask-settings" } else { "--ask" };
                    let _ = Command::new(exe).arg(arg).exec();
                }
                match ask {
                    Ask::Settings => self.summon(Some(Page::Main)),
                    _ if self.open && self.held => self.dismiss(),
                    _ => self.summon(None),
                }
            }
            Msg::Typed(text) => {
                self.input = text;
                Task::none()
            }
            Msg::Submit => self.submit(),
            Msg::Over(over) => {
                self.over = over;
                Task::none()
            }
            Msg::Clicked(id) => {
                let on_bar = self.surface.as_ref().is_some_and(|s| s.id == id && s.shape == Shape::Bar);
                self.held |= on_bar && self.open;
                self.keep_warm()
            }
            Msg::Escape(id) => {
                if !self.surface.as_ref().is_some_and(|s| s.id == id && s.shape == Shape::Bar) {
                    Task::none()
                } else if self.confirm.is_some() {
                    self.confirm = None;
                    focus()
                } else if self.page.is_some() {
                    self.react(Msg::Back)
                } else {
                    self.dismiss()
                }
            }
            Msg::Key(physical, modifiers) => {
                if self.page != Some(Page::Shortcut) || self.confirm.is_some() || !self.keys.settable {
                    return Task::none();
                }
                if physical == key::Physical::Code(key::Code::Enter) {
                    return self.react(Msg::SaveKeys);
                }
                if let Some(name) = hotkey::key_name(physical) {
                    self.trouble = None;
                    self.draft.key = name;
                    let held = hotkey::held(modifiers);
                    if held != 0 {
                        self.draft.mods = held;
                    }
                }
                Task::none()
            }
            Msg::Focus => {
                if self.held && self.page.is_none_or(|p| p == Page::Main) && self.confirm.is_none() {
                    iced::widget::operation::focus(INPUT).chain(Task::done(Msg::Focused))
                } else {
                    Task::none()
                }
            }
            Msg::Remote(event) => self.remote(event),
            Msg::Prefs(Ok(prefs)) => {
                self.loc = LanguagePref::from_str(&prefs.language).resolve();
                let mode = ThemeMode::from_str(&prefs.theme_mode);
                if mode != ThemeMode::from_str(&self.prefs.theme_mode) {
                    self.palette = AppTheme::load_with_mode(mode, false);
                }
                self.prefs = prefs;
                Task::none()
            }
            Msg::Prefs(Err(error)) => {
                self.trouble = Some(error);
                Task::none()
            }
            Msg::Models { ask, result } => {
                if let Ok(found) = result {
                    self.models = found.models;
                }
                // 모델을 몰라도 보낼 수는 있다. 서버가 기본 모델을 쓴다.
                match ask {
                    Some(request) if !self.working() => self.start(request),
                    _ => Task::none(),
                }
            }
            Msg::Stream(seq, event) => {
                if seq == self.seq { self.streamed(event) } else { Task::none() }
            }
            Msg::State(Ok(state)) => self.new_state(state),
            Msg::State(Err(error)) => {
                self.trouble = Some(error);
                Task::none()
            }
            Msg::EnabledThenSend(Ok(state)) => {
                let seen = self.new_state(state);
                Task::batch([seen, if self.cu().enabled { self.submit() } else { Task::none() }])
            }
            Msg::EnabledThenSend(Err(error)) => self.fail(&error),
            Msg::Settled(id) => {
                if self.cu().pending.as_ref().is_some_and(|p| p.id == id) {
                    self.settled = Some(id);
                }
                Task::none()
            }
            Msg::Quit(quiet) => {
                if quiet == self.quiet && self.surface.is_none() && !self.resident {
                    iced::exit()
                } else {
                    Task::none()
                }
            }
            Msg::Open(page) => self.go(page),
            Msg::Back => self.go(match self.page {
                Some(Page::Model | Page::Shortcut) => Some(Page::Main),
                _ => None,
            }),
            Msg::Fast(on) => {
                // 이번 달에 이미 써 봤으면 같은 설명을 또 하지 않는다.
                if on && self.cu().live.runs == 0 {
                    self.confirm = Some(Prompt::FastMode);
                    return Task::none();
                }
                self.patch(serde_json::json!({ "fast_mode": on }))
            }
            Msg::Plan(on) => {
                // PC 설정(접근성 기능)을 바꾸므로 켤 때마다 묻는다.
                if on {
                    self.confirm = Some(Prompt::FastPlan);
                    return Task::none();
                }
                self.patch(serde_json::json!({ "fast_plan": false }))
            }
            Msg::AllowAll(on) => {
                if on {
                    self.confirm = Some(Prompt::AllowAll);
                    return Task::none();
                }
                self.patch(serde_json::json!({ "allow_all_apps": false }))
            }
            Msg::Confirm(yes) => match self.confirm.take() {
                Some(prompt) if yes => {
                    let send = matches!(prompt, Prompt::Enable { send: true });
                    let done = if send { Msg::EnabledThenSend } else { Msg::State };
                    Task::batch([Task::perform(ipc::patch_computer_use(prompt.patch()), done), focus()])
                }
                _ => focus(),
            },
            Msg::Model(id) => {
                self.prefs.quick_model_id.clone_from(&id);
                save_prefs(serde_json::json!({ "quick_model_id": id }))
            }
            Msg::Level(level) => {
                self.prefs.quick_thinking_level = Some(level);
                save_prefs(serde_json::json!({ "quick_thinking_level": level }))
            }
            Msg::Modifier(bit) => {
                self.trouble = None;
                self.draft.mods ^= bit;
                Task::none()
            }
            Msg::StopKey(on) => {
                self.trouble = None;
                self.stop_choice = Some(on);
                Task::none()
            }
            Msg::Keys(keys) => {
                if let Some(ours) = &keys.ours {
                    self.draft.clone_from(ours);
                }
                self.keys = keys;
                Task::none()
            }
            Msg::SaveKeys => {
                let (Some((open, stop)), Some((exe, _))) = (self.new_keys(), exe()) else {
                    return Task::none();
                };
                Task::perform(hotkey::save(open, stop, exe), Msg::KeysSaved)
            }
            Msg::KeysSaved(Ok(keys)) => {
                self.keys = keys;
                self.react(Msg::Back)
            }
            Msg::KeysSaved(Err(error)) => {
                self.trouble = Some(format!("{} ({error})", t(self.loc, "단축키를 저장하지 못했습니다")));
                Task::none()
            }
            Msg::Answer(decision) => {
                let Some(pending) = &self.cu().pending else {
                    return Task::none();
                };
                let (id, settled) = (pending.id.clone(), self.settled.as_ref() == Some(&pending.id));
                if decision != "deny" && !settled {
                    return Task::none();
                }
                Task::perform(ipc::answer_computer_use(id, decision), Msg::State)
            }
            Msg::Control(action) => Task::perform(ipc::control_computer_use(action), Msg::State),
            Msg::Stop => self.stop(),
            Msg::Copy => match &mut self.answer {
                Some(answer) => {
                    answer.copied = true;
                    iced::clipboard::write(answer.text.clone())
                }
                None => Task::none(),
            },
            Msg::CopyCommand => iced::clipboard::write(command_line()),
            Msg::Dismiss => self.dismiss(),
            Msg::OpenApp => {
                open_app("--settings");
                self.dismiss()
            }
            // `Focused`와, 매크로가 더한 메시지(런타임이 가로챈다).
            _ => Task::none(),
        }
    }
}

fn focus() -> Task<Msg> {
    // 표면이 그려진 뒤에 잡아야 한다. 느린 첫 그림에 대비해 한 번 더 잡는다.
    Task::batch([later(Duration::from_millis(60), Msg::Focus), later(Duration::from_millis(300), Msg::Focus)])
}

fn load_prefs() -> Task<Msg> {
    Task::perform(ipc::get_preferences(), Msg::Prefs)
}

fn save_prefs(patch: serde_json::Value) -> Task<Msg> {
    Task::perform(ipc::save_preferences(patch), Msg::Prefs)
}

fn load_models(ask: Option<String>) -> Task<Msg> {
    Task::perform(ipc::list_models(), move |result| Msg::Models { ask: ask.clone(), result })
}

/// 답에서 굵은 글씨 같은 꾸밈 표시를 뺀다. 작은 창은 글만 보여 준다.
fn plain(markdown: &str) -> String {
    let lines: Vec<_> = markdown
        .trim()
        .lines()
        .map(|line| {
            let line = line.trim_end();
            let bare = line.trim_start_matches('#');
            let line = if bare.len() < line.len() && bare.starts_with(' ') { &bare[1..] } else { line };
            line.replace("**", "").replace('`', "")
        })
        .collect();
    lines.join("\n")
}

/// 지금 도는 프로그램의 자리. 새 판을 깔면 옛 파일은 지워진 것으로 나온다.
fn exe() -> Option<(PathBuf, bool)> {
    let path = std::fs::read_link("/proc/self/exe").ok()?;
    match path.to_str().and_then(|p| p.strip_suffix(" (deleted)")) {
        Some(old) => Some((PathBuf::from(old), true)),
        None => Some((path, false)),
    }
}

fn replaced() -> Option<PathBuf> {
    exe().filter(|(path, gone)| *gone && path.is_file()).map(|(path, _)| path)
}

/// 다른 데스크톱에서 사용자가 직접 걸 명령.
fn command_line() -> String {
    exe().map_or_else(|| "gemini-ui --ask".into(), |(path, _)| format!("{} --ask", path.display()))
}

/// 이 프로그램을 따로 하나 더 띄운다.
pub(crate) fn open_app(arg: &str) {
    let Some((path, _)) = exe() else { return };
    if let Ok(mut child) = Command::new(path).arg(arg).process_group(0).spawn() {
        // 끝난 프로그램이 찌꺼기로 남지 않게 거둔다.
        std::thread::spawn(move || child.wait());
    }
}

fn runtime_file(name: &str) -> Option<PathBuf> {
    std::env::var_os("XDG_RUNTIME_DIR").filter(|v| !v.is_empty()).map(|dir| Path::new(&dir).join(name))
}

/// 이미 떠 있는 작은 창에 한마디 전한다. 막 뜨는 중일 수 있어 잠깐 기다려 준다.
fn tell(socket: &Path, word: &str) -> bool {
    for _ in 0..20 {
        if let Ok(mut stream) = UnixStream::connect(socket) {
            return stream.write_all(word.as_bytes()).is_ok();
        }
        std::thread::sleep(Duration::from_millis(50));
    }
    false
}

const TOGGLE: &str = "toggle";
const SETTINGS: &str = "settings";
const STOP: &str = "stop";

/// 단축키가 보낸 한마디를 듣는다. 이 길로는 부르고 멈추는 것만 되고, 아무것도 허락할 수 없다.
fn listen() -> impl Stream<Item = Msg> {
    iced::stream::channel(4, async |mut out: iced::futures::channel::mpsc::Sender<Msg>| {
        let Some(path) = runtime_file("gemini-quick.sock") else { return };
        // 옛 프로그램이 남긴 것이다. 살아 있는 것이 있는지는 켜질 때 자물쇠로 봤다.
        let _ = std::fs::remove_file(&path);
        let Ok(listener) = UnixListener::bind(&path) else { return };
        let (tx, mut rx) = tokio::sync::mpsc::unbounded_channel();
        std::thread::spawn(move || {
            for stream in listener.incoming().flatten() {
                let _ = stream.set_read_timeout(Some(Duration::from_secs(1)));
                let mut word = String::new();
                let _ = stream.take(16).read_to_string(&mut word);
                let ask = match word.as_str() {
                    TOGGLE => Ask::Toggle,
                    SETTINGS => Ask::Settings,
                    STOP => Ask::Stop,
                    _ => continue,
                };
                if tx.send(ask).is_err() {
                    return;
                }
            }
        });
        while let Some(ask) = rx.recv().await {
            let _ = out.send(Msg::Call(ask)).await;
        }
    })
}

/// 창 위에 띄우는 기능(layer-shell)이 있는 데스크톱인지. GNOME과 X11에는 없다.
fn supported() -> bool {
    let var = |name| std::env::var(name).unwrap_or_default();
    !var("WAYLAND_DISPLAY").is_empty() && !var("XDG_CURRENT_DESKTOP").to_uppercase().contains("GNOME")
}

/// 하던 일을 멈춘다. 작은 창이 떠 있지 않거나 대답이 없어도 되도록 데몬에 바로 말한다.
fn stop_now() {
    let running = runtime_file("gemini-quick.lock")
        .and_then(|lock| File::open(lock).ok())
        .is_some_and(|lock| lock.try_lock().is_err());
    if let Ok(rt) = tokio::runtime::Builder::new_current_thread().enable_all().build() {
        let stop = async { tokio::time::timeout(Duration::from_secs(3), ipc::control_computer_use("stop")).await };
        let _ = rt.block_on(stop); // 하던 일이 없으면 멈출 것도 없다
    }
    // 작은 창은 기다리던 답을 버리고 들어간다.
    if let Some(socket) = runtime_file("gemini-quick.sock").filter(|_| running) {
        tell(&socket, STOP);
    }
}

/// 작은 창을 띄우거나 이미 있는 것을 부른다. 띄울 수 없는 데스크톱이면 `false`.
pub(crate) fn launch(ask: Ask) -> bool {
    if ask == Ask::Stop {
        stop_now();
        return true;
    }
    if !supported() {
        return false;
    }
    let (Some(lock), Some(socket)) = (runtime_file("gemini-quick.lock"), runtime_file("gemini-quick.sock")) else {
        return false;
    };
    let Ok(lock) = File::create(lock) else {
        return false;
    };
    // 자물쇠는 이 프로그램이 끝날 때 저절로 풀린다.
    if lock.try_lock().is_err() {
        return match ask {
            Ask::Watch | Ask::Stop => true,
            Ask::Toggle => tell(&socket, TOGGLE),
            Ask::Settings => tell(&socket, SETTINGS),
        };
    }
    daemon(move || Quick::boot(ask), || String::from("gemini-quick"), Quick::update, Quick::view)
        .subscription(Quick::subscription)
        // 창 바탕은 비운다. 보이는 것은 판이 직접 그린다.
        .style(|quick: &Quick, _| iced::theme::Style {
            background_color: Color::TRANSPARENT,
            text_color: quick.palette.text_primary,
        })
        .default_font(font_regular())
        .wl_settings(ExWlSettings {
            layer_settings: LayerShellSettings { start_mode: StartMode::Background, ..Default::default() },
            ..Default::default()
        })
        .run()
        .is_ok()
}

#[cfg(test)]
pub(crate) mod tests;
