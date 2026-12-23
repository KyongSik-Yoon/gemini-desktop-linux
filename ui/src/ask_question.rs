//! Gemini가 `ask_question` 도구로 물은 것을 카드로 보여 주고 답을 보낸다.
//!
//! 답하기 전에는 입력창 위에 붙어 있고, 답한 뒤에는 대화 안에 질문과 답으로 남는다.
//! 여러 개를 골라도 되는 질문인지는 서버가 알려 주지 않으므로 모든 질문에서 여러 개를 고를 수 있게 하고,
//! 고르자마자 보내지 않고 단추를 눌러야 보낸다.

use crate::i18n::t;
use crate::icons::Icon;
use crate::ipc::{AskQuestionItem, AskQuestionPrompt};
use crate::markdown_view::ParsedMarkdown;
use crate::theme::{AppTheme, font_medium, font_semibold, mix};
use crate::{App, ChatMessage, Message, Role};
use iced::widget::{
    Column, button, column, container, operation, row, scrollable, space, text, text_input,
};
use iced::{
    Alignment, Background, Border, Color, Element, Fill, Length, Shadow, Task, Vector,
};

const OPTIONS_SCROLL_ID: &str = "ask_question_options";

#[derive(Debug, Clone)]
pub(crate) enum Action {
    Toggle(usize, usize),
    Custom(usize, String),
    Prev,
    Next,
    Submit,
}

#[derive(Debug, Clone, Default, PartialEq, Eq)]
struct Answer {
    /// 고른 선택지. 항상 번호 순서다.
    picked: Vec<usize>,
    custom: String,
}

#[derive(Debug, Clone)]
pub(crate) struct AskCard {
    prompt: AskQuestionPrompt,
    answers: Vec<Answer>,
    current: usize,
    submitted: bool,
}

impl AskCard {
    fn new(prompt: AskQuestionPrompt) -> Self {
        let answers = vec![Answer::default(); prompt.questions.len()];
        Self { prompt, answers, current: 0, submitted: false }
    }

    /// 보낼 글. 질문이 여럿이면 줄마다 번호를 붙이고, 답하지 않은 질문은 뺀다.
    fn reply(&self) -> Option<String> {
        let answers = || {
            self.prompt.questions.iter().zip(&self.answers).map(|(q, a)| a.text(q)).enumerate()
        };
        let reply = if self.answers.len() == 1 {
            answers().map(|(_, a)| a).collect()
        } else {
            answers()
                .filter(|(_, a)| !a.is_empty())
                .map(|(i, a)| format!("{}. {a}", i + 1))
                .collect::<Vec<_>>()
                .join("\n")
        };
        (!reply.is_empty()).then_some(reply)
    }

    /// 보낸 글을 카드의 답으로 되읽는다. 카드가 만든 글과 똑같을 때만 읽는다.
    /// 질문 하나에 직접 쓴 글만 있으면 입력창에서 보낸 글과 가릴 수 없어 읽지 않는다.
    fn read_reply(&mut self, reply: &str) -> bool {
        let questions = &self.prompt.questions;
        let mut answers = vec![Answer::default(); questions.len()];
        if let [question] = questions.as_slice() {
            answers[0] = Answer::read(question, reply);
            if answers[0].picked.is_empty() {
                return false;
            }
        } else {
            for line in reply.lines() {
                let Some((number, rest)) = line.split_once(". ") else { return false };
                let Some(i) = number.parse::<usize>().ok().and_then(|n| n.checked_sub(1)) else {
                    return false;
                };
                let Some(question) = questions.get(i) else { return false };
                answers[i] = Answer::read(question, rest);
            }
        }
        let read = Self { answers, submitted: true, ..self.clone() };
        if read.reply().as_deref() != Some(reply) {
            return false;
        }
        *self = read;
        true
    }
}

impl Answer {
    fn text(&self, question: &AskQuestionItem) -> String {
        let picked = self.picked.iter().filter_map(|i| question.options.get(*i)).map(String::as_str);
        let custom = Some(self.custom.trim()).filter(|c| !c.is_empty());
        picked.chain(custom).collect::<Vec<_>>().join(", ")
    }

    fn read(question: &AskQuestionItem, text: &str) -> Self {
        let mut answer = Self::default();
        let mut rest = text;
        // 선택지 글에 쉼표가 있을 수 있어 쉼표로 자르지 않고 선택지를 차례로 맞춰 본다.
        for (i, option) in question.options.iter().enumerate() {
            let Some(after) = rest.strip_prefix(option.as_str()) else { continue };
            if after.is_empty() {
                rest = after;
            } else if let Some(after) = after.strip_prefix(", ") {
                rest = after;
            } else {
                continue;
            }
            answer.picked.push(i);
        }
        answer.custom = rest.to_string();
        answer
    }
}

impl ChatMessage {
    /// 답 끝에 붙은 질문을 카드로 바꾸고, 앞의 글은 그대로 둔다.
    pub(crate) fn set_ask_question(&mut self, prompt: &AskQuestionPrompt) {
        if self.aborted || prompt.questions.is_empty() {
            return;
        }
        if let Some(before) = self.raw_text.strip_suffix(prompt.text.trim_start_matches('\n')) {
            self.markdown = ParsedMarkdown::parse(before.trim_end());
            self.ask_shows_all_text = before.trim().is_empty();
        }
        self.ask = Some(AskCard::new(prompt.clone()));
    }
}

/// 저장된 대화를 열었을 때, 질문 다음에 온 답을 카드에 채우고 같은 내용의 말풍선은 숨긴다.
pub(crate) fn fill_answers(messages: &mut [ChatMessage]) {
    for i in 1..messages.len() {
        let (before, rest) = messages.split_at_mut(i);
        let reply = &mut rest[0];
        if reply.role == Role::User
            && reply.attachments.is_empty()
            && reply.attachment_items.is_empty()
            && let Some(card) = &mut before[i - 1].ask
        {
            reply.shown_in_ask_card = card.read_reply(reply.raw_text.trim());
        }
    }
}

/// 새로고침 뒤에도 고르던 답을 이어 간다. 질문 호출 번호까지 같을 때만 옮긴다.
pub(crate) fn restore_draft(messages: &mut [ChatMessage], draft: Option<AskCard>) {
    if let Some(draft) = draft
        && let Some(card) = messages.last_mut().and_then(|m| m.ask.as_mut())
        && card.prompt == draft.prompt
    {
        *card = draft;
    }
}

impl App {
    /// 지금 답할 수 있는 카드. 마지막 답에 붙은 질문만 답할 수 있다.
    fn open_ask_card(&self) -> Option<&AskCard> {
        let last = self.messages.last().filter(|_| !self.is_streaming)?;
        if self.reply_target().0.is_empty() {
            return None; // 임시 대화를 껐을 때처럼 물어본 대화로 답할 길이 없다
        }
        last.ask.as_ref().filter(|card| !card.submitted && !last.aborted)
    }

    pub(crate) fn update_ask_question(&mut self, action: Action) -> Task<Message> {
        if self.open_ask_card().is_none() {
            return Task::none();
        }
        let last = self.messages.len() - 1;
        let Some(card) = self.messages[last].ask.as_mut() else { return Task::none() };
        match action {
            Action::Toggle(question, option) => {
                if let Some(answer) = card.answers.get_mut(question) {
                    match answer.picked.binary_search(&option) {
                        Ok(at) => _ = answer.picked.remove(at),
                        Err(at) => answer.picked.insert(at, option),
                    }
                }
                return Task::none();
            }
            Action::Custom(question, value) => {
                if let Some(answer) = card.answers.get_mut(question) {
                    answer.custom = value;
                }
                return Task::none();
            }
            Action::Prev => card.current = card.current.saturating_sub(1),
            Action::Next => card.current = (card.current + 1).min(card.answers.len() - 1),
            Action::Submit => {
                let Some(reply) = card.reply() else { return Task::none() };
                card.submitted = true;
                let shown_in_card = card.clone().read_reply(&reply);
                let task = self.dispatch_prompt(reply, Vec::new());
                if let Some(sent) = self.messages.get_mut(last + 1) {
                    sent.shown_in_ask_card = shown_in_card;
                }
                return task;
            }
        }
        operation::snap_to(OPTIONS_SCROLL_ID, operation::RelativeOffset::START)
    }

    /// 입력창 위에 붙는 질문 카드. 선택지를 모르는 질문은 대화 안의 "답변 대기 중" 알림이 대신한다.
    pub(crate) fn view_ask_dock(&self) -> Option<Element<'_, Message>> {
        self.open_ask_card().map(|card| self.view_open_card(card))
    }

    fn view_open_card<'a>(&'a self, card: &'a AskCard) -> Element<'a, Message> {
        let (loc, pal) = (self.locale, &self.palette);
        let total = card.answers.len();
        let current = card.current.min(total - 1);
        let (question, answer) = (&card.prompt.questions[current], &card.answers[current]);
        let is_last = current + 1 == total;

        let title = Some(card.prompt.title.trim()).filter(|s| !s.is_empty());
        let mut header = row![
            text(title.unwrap_or_else(|| t(loc, "질문")))
                .size(12.5)
                .font(font_semibold())
                .color(pal.text_secondary)
                .width(Fill)
                .wrapping(text::Wrapping::WordOrGlyph),
        ]
        .spacing(8)
        .align_y(Alignment::Center);
        if total > 1 {
            header = header.push(pill_label(
                text(format!("{} / {total}", current + 1)).size(11.5).color(pal.text_muted).into(),
                pal,
            ));
        }

        let mut options = column![
            text(&question.prompt)
                .size(14.5)
                .font(font_semibold())
                .color(pal.text_primary)
                .wrapping(text::Wrapping::WordOrGlyph),
            text(t(loc, "여러 개를 고를 수 있습니다.")).size(12.0).color(pal.text_muted),
        ]
        .spacing(6)
        .width(Fill);
        for (i, option) in question.options.iter().enumerate() {
            let picked = answer.picked.contains(&i);
            let (accent_soft, bg_hover, bg_chip) = (pal.accent_soft, pal.bg_hover, pal.bg_chip);
            let border = option_border(picked, pal);
            options = options.push(
                button(
                    row![
                        check_box(picked, pal),
                        text(option)
                            .size(13.5)
                            .font(font_medium())
                            .color(if picked { pal.accent } else { pal.text_primary })
                            .wrapping(text::Wrapping::WordOrGlyph)
                            .width(Fill),
                    ]
                    .spacing(10)
                    .align_y(Alignment::Center),
                )
                .padding([8, 10])
                .width(Fill)
                .style(move |_, status| button::Style {
                    background: Some(Background::Color(if picked {
                        accent_soft
                    } else if status == button::Status::Hovered {
                        bg_hover
                    } else {
                        bg_chip
                    })),
                    border,
                    ..button::Style::default()
                })
                .on_press(Message::AskQuestion(Action::Toggle(current, i))),
            );
        }

        let typed = !answer.custom.trim().is_empty();
        let (muted, primary, soft) = (pal.text_muted, pal.text_primary, pal.accent_soft);
        let custom_bg = if typed { pal.accent_soft } else { pal.bg_chip };
        let custom_border = option_border(typed, pal);
        let custom = container(
            row![
                check_box(typed, pal),
                text_input(t(loc, "직접 입력..."), &answer.custom)
                    .on_input(move |v| Message::AskQuestion(Action::Custom(current, v)))
                    .on_submit(Message::AskQuestion(if is_last { Action::Submit } else { Action::Next }))
                    .size(13.0)
                    .padding([4, 0])
                    .width(Fill)
                    .style(move |_, _| text_input::Style {
                        background: Background::Color(Color::TRANSPARENT),
                        border: Border::default(),
                        icon: muted,
                        placeholder: muted,
                        value: primary,
                        selection: soft,
                    }),
            ]
            .spacing(10)
            .align_y(Alignment::Center),
        )
        .padding([6, 10])
        .width(Fill)
        .style(move |_| container::Style {
            background: Some(Background::Color(custom_bg)),
            border: custom_border,
            ..container::Style::default()
        });

        let mut footer = row![].spacing(8).align_y(Alignment::Center);
        if current > 0 {
            footer = footer.push(pill_button(t(loc, "이전"), Some(Action::Prev), false, pal));
        }
        footer = footer.push(space::horizontal());
        footer = footer.push(if is_last {
            pill_button(t(loc, "답변 보내기"), card.reply().map(|_| Action::Submit), true, pal)
        } else {
            pill_button(t(loc, "다음"), Some(Action::Next), true, pal)
        });

        // 질문이 길거나 창이 낮아도 입력창과 보내기 단추가 화면 밖으로 밀려나지 않게 한다.
        let list_height = (self.window_height * 0.36).max(120.0);
        let options = scrollable(options)
            .id(OPTIONS_SCROLL_ID)
            .direction(scrollable::Direction::Vertical(
                scrollable::Scrollbar::default().width(6).scroller_width(6).spacing(4),
            ))
            .style(move |_, status| AppTheme::overflow_scrollable_style_with_fg(primary, status));
        docked(
            column![
                header,
                container(options).max_height(list_height),
                custom,
                footer,
            ],
            pal.bg_composer,
            pal.border_subtle,
            pal,
        )
    }

    /// 대화 안에 남는 질문과 답. 아직 입력창 위에 떠 있는 질문은 여기 그리지 않는다.
    pub(crate) fn view_past_ask_card<'a>(&'a self, idx: usize) -> Option<Element<'a, Message>> {
        let card = self.messages[idx].ask.as_ref()?;
        if idx + 1 == self.messages.len() && self.open_ask_card().is_some() {
            return None;
        }
        let (loc, pal) = (self.locale, &self.palette);
        let line = |s: String, size: f32, color| {
            text(s).size(size).color(color).wrapping(text::Wrapping::WordOrGlyph)
        };
        let title = text(card.prompt.title.trim())
            .size(12.5)
            .font(font_semibold())
            .color(pal.text_secondary)
            .width(Fill)
            .wrapping(text::Wrapping::WordOrGlyph);
        let done = card.submitted.then(|| {
            pill_label(
                row![
                    Icon::Check.view(12.0, pal.accent),
                    text(t(loc, "답변 완료")).size(11.5).color(pal.text_muted),
                ]
                .spacing(4)
                .align_y(Alignment::Center)
                .into(),
                pal,
            )
        });
        let mut body = column![row![title].push(done).spacing(8).align_y(Alignment::Center)]
            .spacing(8)
            .width(Fill);
        for (question, answer) in card.prompt.questions.iter().zip(&card.answers) {
            let answered = Some(answer.text(question)).filter(|a| card.submitted && !a.is_empty());
            body = body.push(
                column![
                    text(&question.prompt)
                        .size(13.0)
                        .font(font_medium())
                        .color(pal.text_primary)
                        .wrapping(text::Wrapping::WordOrGlyph),
                    match answered {
                        Some(answer) => line(answer, 12.5, pal.text_secondary),
                        None => line(question.options.join(" · "), 12.0, pal.text_muted),
                    },
                ]
                .spacing(3),
            );
        }
        let (bg, border) = (pal.bg_thought, rounded(14.0, 1.0, pal.border_subtle));
        Some(
            container(body)
                .padding([12, 14])
                .width(Fill)
                .style(move |_| container::Style {
                    background: Some(Background::Color(bg)),
                    border,
                    ..container::Style::default()
                })
                .into(),
        )
    }
}

fn rounded(radius: f32, width: f32, color: Color) -> Border {
    Border { radius: radius.into(), width, color }
}

fn option_border(on: bool, pal: &AppTheme) -> Border {
    rounded(10.0, 1.0, if on { pal.accent } else { pal.border_subtle })
}

fn docked<'a>(
    content: Column<'a, Message>,
    bg: Color,
    border: Color,
    pal: &AppTheme,
) -> Element<'a, Message> {
    let shadow_alpha = if pal.is_dark { 0.34 } else { 0.065 };
    container(content.spacing(8).width(Fill))
        .padding([12, 14])
        .width(Fill)
        .style(move |_| container::Style {
            background: Some(Background::Color(bg)),
            border: rounded(16.0, 1.0, border),
            shadow: Shadow {
                color: Color::from_rgba(0.0, 0.0, 0.0, shadow_alpha),
                offset: Vector::new(0.0, 4.0),
                blur_radius: 16.0,
            },
            ..container::Style::default()
        })
        .into()
}

fn check_box<'a>(on: bool, pal: &AppTheme) -> Element<'a, Message> {
    let bg = on.then_some(Background::Color(pal.accent_soft));
    let border = rounded(5.0, 1.0, if on { pal.accent } else { pal.text_muted });
    container(on.then(|| Icon::Check.view(12.0, pal.accent)))
        .center(Length::Fixed(18.0))
        .style(move |_| container::Style { background: bg, border, ..container::Style::default() })
        .into()
}

fn pill_label<'a>(content: Element<'a, Message>, pal: &AppTheme) -> Element<'a, Message> {
    let (bg, border) = (pal.bg_chip, rounded(10.0, 1.0, pal.border_subtle));
    container(content)
        .padding([2, 8])
        .style(move |_| container::Style {
            background: Some(Background::Color(bg)),
            border,
            ..container::Style::default()
        })
        .into()
}

/// 동그란 단추. 할 일이 없으면(`None`) 눌리지 않고 흐리게 보인다.
fn pill_button<'a>(
    label: &'a str,
    action: Option<Action>,
    main: bool,
    pal: &AppTheme,
) -> Element<'a, Message> {
    let filled = main && action.is_some();
    let (bg, fg) = match (filled, action.is_some()) {
        (true, _) => (pal.accent, pal.accent_fg),
        (false, true) => (pal.bg_chip, pal.text_secondary),
        (false, false) => (pal.bg_chip, pal.text_muted),
    };
    let hover = if filled { mix(pal.accent, Color::BLACK, 0.08) } else { pal.bg_hover };
    let border = rounded(14.0, if filled { 0.0 } else { 1.0 }, pal.border_subtle);
    button(text(label).size(12.5).font(font_medium()).color(fg))
        .padding([6, 14])
        .style(move |_, status| button::Style {
            background: Some(Background::Color(if status == button::Status::Hovered { hover } else { bg })),
            text_color: fg,
            border,
            ..button::Style::default()
        })
        .on_press_maybe(action.map(Message::AskQuestion))
        .into()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::ipc::{ListTurnsResponse, StreamEvent};
    use serde_json::{Value, json};

    const INTRO: &str = "교토 소개\n\n1. **수도였다**\n   - 794년부터";
    const QUESTION: &str = "\n\n1. 언제 가나요?\n- 봄\n- 가을\n\n2. 무엇을 좋아하나요?\n- 절, 신사\n- 음식";

    fn two(call_id: &str) -> Value {
        json!({"call_id": call_id, "title": "여행 취향", "text": QUESTION, "questions": [
            {"prompt": "언제 가나요?", "options": ["봄", "가을"]},
            {"prompt": "무엇을 좋아하나요?", "options": ["절, 신사", "음식"]},
        ]})
    }

    fn card(prompt: Value) -> AskCard {
        AskCard::new(serde_json::from_value(prompt).unwrap())
    }

    /// 질문으로 끝난 답을 막 받은 화면.
    fn asked() -> App {
        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_1".into());
        app.messages.push(ChatMessage::user("교토에 가고 싶어".into(), Vec::new()));
        app.messages.push(ChatMessage::model(String::new(), String::new(), String::new()));
        app.is_streaming = true;
        let done = json!({"text": format!("{INTRO}{QUESTION}"), "awaiting_input": true, "ask_question": two("call_1")});
        let done = StreamEvent::Done(Box::new(serde_json::from_value(done).unwrap()));
        let _ = app.update(Message::StreamReceived(app.stream_seq, done));
        app
    }

    fn act(app: &mut App, action: Action) {
        let _ = app.update(Message::AskQuestion(action));
    }

    fn load(app: &mut App, turns: Value) {
        let turns: ListTurnsResponse = serde_json::from_value(json!({ "turns": turns })).unwrap();
        let _ = app.update(Message::TurnsLoaded(app.conv_load_seq, "c_1".into(), Ok(turns)));
    }

    fn asked_turn(call_id: &str) -> Value {
        json!({"request_id": "r_1", "user_text": "교토에 가고 싶어", "model_text": format!("{INTRO}{QUESTION}"),
            "awaiting_input": true, "ask_question": two(call_id), "timestamp_unix": 100})
    }

    fn answers(card: &AskCard) -> Vec<(Vec<usize>, &str)> {
        card.answers.iter().map(|a| (a.picked.clone(), a.custom.as_str())).collect()
    }

    #[test]
    fn 보낸_글을_카드의_답으로_되읽는다() {
        let mut c = card(two("call_1"));
        for (reply, want) in [
            ("1. 봄\n2. 절, 신사, 음식, 별 보기", vec![(vec![0], ""), (vec![0, 1], "별 보기")]),
            ("1. 봄, 가을", vec![(vec![0, 1], ""), (vec![], "")]),
            ("2. 봄", vec![(vec![], ""), (vec![], "봄")]),
        ] {
            assert!(c.read_reply(reply), "{reply}");
            assert_eq!(answers(&c), want);
            assert_eq!(c.reply().as_deref(), Some(reply));
        }
        for other in ["그건 됐고 숙소부터 찾아 줘", "2. 음식\n1. 봄", "1. 봄\n3. 음식", "0. 봄", "1. "] {
            assert!(!card(two("call_1")).read_reply(other), "{other}");
        }

        let one = || card(json!({"questions": [{"prompt": "언제?", "options": ["봄", "봄가을"]}]}));
        let mut c = one();
        assert!(c.read_reply("봄가을, 겨울"));
        assert_eq!(answers(&c), vec![(vec![1], "겨울")]);
        assert!(!one().read_reply("겨울"), "직접 쓴 글만 있으면 말풍선으로 남긴다");
    }

    #[test]
    fn 질문만_카드로_바꾸고_앞의_글은_남긴다() {
        let app = asked();
        let last = app.messages.last().unwrap();
        assert!(app.open_ask_card().is_some());
        assert!(!last.ask_shows_all_text, "앞의 글이 보여야 한다");
        assert_eq!(last.raw_text, format!("{INTRO}{QUESTION}"), "복사하면 질문까지 나와야 한다");

        let mut only = ChatMessage::model("언제?\n1. 봄\n2. 가을".into(), String::new(), String::new());
        only.set_ask_question(&AskQuestionPrompt {
            text: only.raw_text.clone(),
            questions: vec![AskQuestionItem::default()],
            ..Default::default()
        });
        assert!(only.ask_shows_all_text);
    }

    #[test]
    fn 여러_개를_고르고_단추를_눌러야_보낸다() {
        let mut app = asked();
        for action in [
            Action::Prev,
            Action::Toggle(0, 1),
            Action::Toggle(0, 0),
            Action::Toggle(0, 1),
            Action::Next,
            Action::Toggle(1, 1),
            Action::Toggle(1, 0),
            Action::Custom(1, " 별 보기 ".into()),
            Action::Next,
        ] {
            act(&mut app, action);
        }
        assert_eq!(app.messages.len(), 2, "고르기만 해서는 보내지 않는다");
        assert_eq!(app.open_ask_card().unwrap().current, 1);
        act(&mut app, Action::Submit);

        assert!(app.is_streaming && app.open_ask_card().is_none());
        assert_eq!(app.messages.len(), 4);
        assert_eq!(app.messages[2].raw_text, "1. 봄\n2. 절, 신사, 음식, 별 보기");
        assert!(app.messages[2].shown_in_ask_card, "카드에 보이는 답은 말풍선으로 또 그리지 않는다");
        act(&mut app, Action::Submit);
        assert_eq!(app.messages.len(), 4, "두 번 보내지 않는다");

        let _ = app.update(Message::StreamReceived(app.stream_seq, StreamEvent::Error("끊김".into())));
        assert!(!app.messages[2].shown_in_ask_card, "전해지지 않은 답은 말풍선으로 되돌린다");
    }

    #[test]
    fn 빈_답은_보내지_않고_다른_말을_하면_카드를_거둔다() {
        let mut app = asked();
        act(&mut app, Action::Custom(0, "  ".into()));
        act(&mut app, Action::Submit);
        assert_eq!(app.messages.len(), 2);

        let _ = app.dispatch_prompt("그건 됐고 숙소부터".into(), Vec::new());
        assert!(!app.messages[2].shown_in_ask_card);
        let _ = app.update(Message::AbortStream);
        assert!(app.open_ask_card().is_none(), "이미 지나간 질문에는 답할 수 없다");
        act(&mut app, Action::Submit);
        assert_eq!(app.messages.len(), 4);
    }

    #[test]
    fn 새로고침해도_고르던_답이_남고_다른_질문에는_옮기지_않는다() {
        let mut app = asked();
        act(&mut app, Action::Toggle(0, 1));
        act(&mut app, Action::Next);
        act(&mut app, Action::Custom(1, "별".into()));
        load(&mut app, json!([asked_turn("call_1")]));
        let open = app.open_ask_card().unwrap();
        assert_eq!((answers(open), open.current), (vec![(vec![1], ""), (vec![], "별")], 1));

        load(&mut app, json!([asked_turn("call_2")]));
        let open = app.open_ask_card().unwrap();
        assert_eq!((answers(open), open.current), (vec![(vec![], ""), (vec![], "")], 0));

        // 휴대폰에서 답한 뒤
        let answered = json!({"request_id": "r_2", "user_text": "1. 가을\n2. 음식", "model_text": "좋아요", "timestamp_unix": 200});
        load(&mut app, json!([asked_turn("call_2"), answered]));
        assert!(app.open_ask_card().is_none());
        assert!(app.messages[1].ask.as_ref().unwrap().submitted && app.messages[2].shown_in_ask_card);
    }

    #[test]
    fn 멈춘_답의_질문은_카드가_되지_않는다() {
        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_1".into());
        let mut turn = asked_turn("call_1");
        turn["aborted"] = json!(true);
        load(&mut app, json!([turn]));
        assert!(app.messages[1].ask.is_none() && app.view_ask_dock().is_none());
    }

    #[test]
    fn 임시_대화의_물음에는_물어본_대화로만_답한다() {
        fn finish(app: &mut App, conv: &str, ask: Option<&str>) {
            let _ = app.dispatch_prompt("안녕".into(), Vec::new());
            assert_eq!(app.reply_target(), Default::default(), "받는 동안에는 앞 대화의 번호가 남지 않는다");
            let mut done = json!({"conversation_id": conv, "request_id": format!("r_{conv}"), "response_id": "rc", "text": "네?"});
            if let Some(call) = ask {
                done["awaiting_input"] = json!(true);
                done["ask_question"] = two(call);
            }
            let done = StreamEvent::Done(Box::new(serde_json::from_value(done).unwrap()));
            let _ = app.update(Message::StreamReceived(app.stream_seq, done));
        }
        let target = |conv: &str| (conv.to_string(), format!("r_{conv}"), "rc".to_string());
        let (mut app, _) = App::new(true);
        app.temporary_chat = true;
        finish(&mut app, "c_a", Some("call_a"));
        assert!(app.active_conv_id.is_none());
        assert_eq!(app.reply_target(), target("c_a"));

        // 새로고침 알림은 임시 대화를 다시 읽지 않는다
        let _ = app.handle_auto_refresh_hint("c_a");
        let _ = app.handle_auto_refresh_hint("c_other");
        assert!(app.open_ask_card().is_some());
        assert_eq!(app.reply_target(), target("c_a"));

        // 임시 대화를 끄면 보통 대화다. 번호 없이 앞 턴의 번호만 보내면 안 되고, 답할 수 없는 카드도 거둔다.
        let _ = app.update(Message::ToggleTemporary);
        assert!(app.open_ask_card().is_none());
        assert_eq!(app.reply_target(), Default::default());
        let _ = app.update(Message::ToggleTemporary);
        assert_eq!(app.reply_target(), target("c_a"));

        // 새 임시 대화
        let _ = app.update(Message::NewChat);
        app.temporary_chat = true;
        assert_eq!(app.reply_target(), Default::default());
        finish(&mut app, "c_b", Some("call_b"));
        assert_eq!(app.reply_target(), target("c_b"));
        finish(&mut app, "c_c", None);
        assert_eq!(app.reply_target(), Default::default(), "물음이 아니면 전처럼 새로 시작한다");

        // 보내지 못했거나 멈춘 뒤
        for event in [None, Some(StreamEvent::Error("끊김".into()))] {
            finish(&mut app, "c_d", Some("call_d"));
            let _ = app.dispatch_prompt("답".into(), Vec::new());
            let _ = match event {
                Some(event) => app.update(Message::StreamReceived(app.stream_seq, event)),
                None => app.update(Message::AbortStream),
            };
            assert_eq!(app.reply_target(), Default::default());
        }
    }

    #[test]
    fn 스트림이_끝난_뒤의_다시_읽기에도_카드와_고른_것이_남는다() {
        let mut app = asked();
        assert_eq!(app.open_ask_card().unwrap().answers.len(), 2);
        act(&mut app, Action::Toggle(0, 1));
        app.refreshing_conversation = false;
        app.last_conv_refresh_at = None;
        for (at, option) in [(1, 0), (1, 1)] {
            // 밀려 있던 새로고침 알림 → 서버에서 다시 읽음
            let _ = app.handle_auto_refresh_hint("c_1");
            assert!(app.refreshing_conversation, "실제로 다시 읽어야 이 시험이 뜻이 있다");
            act(&mut app, Action::Toggle(at, option)); // 읽는 동안 고른 것
            load(&mut app, json!([asked_turn("call_1")]));
            app.last_conv_refresh_at = None;
        }
        assert_eq!(answers(app.open_ask_card().unwrap()), vec![(vec![1], ""), (vec![0, 1], "")]);

        // 답 없이 끝난 스트림(#30): 다시 읽은 턴에서 질문이 온다
        let (mut app, _) = App::new(true);
        app.active_conv_id = Some("c_1".into());
        let _ = app.dispatch_prompt("물어봐 줘".into(), Vec::new());
        let seq = app.conv_load_seq;
        let done: crate::ipc::ChatStreamChunk = serde_json::from_value(json!({"conversation_id": "c_1", "request_id": "r_1", "awaiting_input": true})).unwrap();
        let _ = app.update(Message::StreamReceived(app.stream_seq, StreamEvent::Done(Box::new(done))));
        assert_ne!(app.conv_load_seq, seq, "빈 답은 다시 읽는다");
        assert!(app.open_ask_card().is_none());
        load(&mut app, json!([asked_turn("call_1")]));
        act(&mut app, Action::Toggle(0, 0));
        load(&mut app, json!([asked_turn("call_1")]));
        assert_eq!(answers(app.open_ask_card().unwrap())[0], (vec![0], ""));
    }
}
