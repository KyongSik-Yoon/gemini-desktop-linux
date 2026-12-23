//! 입력창에서 `@` 를 치면 뜨는 멘션 창. 목록, 키보드·마우스 고르기, 화면을 맡는다.

use iced::widget::{button, column, container, mouse_area, operation, row, scrollable, space, stack, text, text_editor};
use iced::{Alignment, Background, Element, Fill, Length, Padding, Task, keyboard};

use crate::i18n::t;
use crate::icons::Icon;
use crate::popovers::popover_card;
use crate::theme::{AppTheme, font_medium, mix};
use crate::{App, CONTENT_MAX_WIDTH, Message, WELCOME_MAX_WIDTH, extract_mention_query, ghost_btn_style};

const LIST_SCROLL_ID: &str = "mention-list";
const CARD_WIDTH: f32 = 340.0;

struct Candidate {
    icon: Icon,
    name: String,
    desc: String,
    badge: String,
}

/// 멘션 창이 열려 있을 때 입력창 대신 멘션 창이 받는 키.
pub(crate) fn key_message(key_press: &text_editor::KeyPress) -> Option<Message> {
    use keyboard::key::Named;
    if !key_press.modifiers.is_empty() || !matches!(key_press.status, text_editor::Status::Focused { .. }) {
        return None;
    }
    match key_press.key.as_ref() {
        keyboard::Key::Named(Named::ArrowUp) => Some(Message::MoveMention(-1)),
        keyboard::Key::Named(Named::ArrowDown) => Some(Message::MoveMention(1)),
        keyboard::Key::Named(Named::Enter | Named::Tab) => Some(Message::PickMention),
        _ => None,
    }
}

impl App {
    fn mention_candidates(&self) -> Vec<Candidate> {
        let Some(query) = &self.mention_query else {
            return Vec::new();
        };
        let loc = self.locale;
        let fixed = |icon, name: &str, desc, badge| Candidate {
            icon,
            name: name.into(),
            desc: t(loc, desc).into(),
            badge: t(loc, badge).into(),
        };
        let (name, desc, badge) = crate::computer_use::mention_entry(loc);
        let mut all = vec![
            Candidate { icon: Icon::Cursor, name, desc, badge },
            fixed(Icon::Drive, "Google Drive", "드라이브 파일 검색·요약", "커넥터"),
            fixed(Icon::Mail, "Gmail", "이메일 검색 및 초안 작성", "커넥터"),
            fixed(Icon::Calendar, "Google Calendar", "일정 조회 및 생성", "커넥터"),
            fixed(Icon::Video, "YouTube", "동영상 검색 및 내용 요약", "커넥터"),
            fixed(Icon::Tune, "user-instructions", "내 맞춤 지침 적용", "스킬"),
        ];
        for srv in &self.remote_status.mcp_servers {
            let name = if srv.display_name.is_empty() { &srv.server_id } else { &srv.display_name };
            if !name.is_empty() {
                all.push(fixed(Icon::Laptop, name, "로컬 연동 MCP 서버", "MCP"));
            }
        }
        let query = query.to_lowercase();
        all.retain(|c| c.name.to_lowercase().contains(&query) || c.desc.to_lowercase().contains(&query));
        all
    }

    /// 고를 것이 있는 멘션 창이 열려 있는가. 없으면 Enter 는 평소처럼 글을 보낸다.
    pub(crate) fn mention_has_choices(&self) -> bool {
        !self.mention_candidates().is_empty()
    }

    /// 입력창 글이 바뀐 뒤 부른다. 찾는 말이 달라졌으면 맨 위 항목부터 다시 고른다.
    pub(crate) fn refresh_mention(&mut self, text: &str) -> Task<Message> {
        let query = extract_mention_query(text);
        if query == self.mention_query {
            return Task::none();
        }
        self.mention_query = query;
        self.mention_selected = 0;
        self.mention_hover_armed = false;
        if self.mention_query.is_none() {
            return Task::none();
        }
        operation::snap_to(LIST_SCROLL_ID, operation::RelativeOffset::START)
    }

    pub(crate) fn move_mention(&mut self, step: isize) -> Task<Message> {
        let len = self.mention_candidates().len();
        if len == 0 {
            return Task::none();
        }
        let current = self.mention_selected.min(len - 1) as isize;
        self.mention_selected = (current + step).rem_euclid(len as isize) as usize;
        // 목록이 밀리면 가만히 있는 마우스 밑의 항목이 바뀐다. 그것을 고른 것으로 보지 않는다.
        self.mention_hover_armed = false;
        // 줄 높이가 비슷해서, 순서의 비율만큼 밀면 고른 줄이 늘 보인다.
        let y = if len > 1 { self.mention_selected as f32 / (len - 1) as f32 } else { 0.0 };
        operation::snap_to(LIST_SCROLL_ID, operation::RelativeOffset { x: 0.0, y })
    }

    /// 창이 마우스 밑에 뜨기만 해도 첫 신호가 온다. 마우스가 정말 움직인 다음 신호부터 고른다.
    pub(crate) fn hover_mention(&mut self, idx: usize) {
        if std::mem::replace(&mut self.mention_hover_armed, true) {
            self.mention_selected = idx;
        }
    }

    pub(crate) fn pick_mention(&mut self) -> Task<Message> {
        let mut candidates = self.mention_candidates();
        if candidates.is_empty() {
            return Task::none();
        }
        let idx = self.mention_selected.min(candidates.len() - 1);
        self.update(Message::InsertMention(candidates.swap_remove(idx).name))
    }

    /// 입력창에서 `@` 입력 시 표시되는 커넥터/스킬/MCP 멘션 팝오버.
    pub(crate) fn view_mention_popover_overlay(&self, is_welcome_view: bool) -> Element<'_, Message> {
        let pal = &self.palette;
        let loc = self.locale;
        // `bg_hover` 는 어두운 테마에서 창 바탕과 거의 같아, 고른 줄이 보이지 않는다.
        let bg_selected = mix(pal.bg_popover, pal.text_primary, 0.10);
        let text_primary = pal.text_primary;
        let text_secondary = pal.text_secondary;
        let candidates = self.mention_candidates();

        let mut list = column![].spacing(2);
        if candidates.is_empty() {
            list = list.push(
                container(
                    text(t(loc, "일치하는 커넥터나 MCP 서버가 없습니다"))
                        .size(12.5)
                        .color(text_secondary),
                )
                .padding([8, 10]),
            );
        }
        let selected = self.mention_selected.min(candidates.len().saturating_sub(1));
        for (idx, Candidate { icon, name, desc, badge }) in candidates.into_iter().enumerate() {
            let is_selected = idx == selected;
            let content = row![
                icon.view(16.0, pal.accent),
                column![
                    text(format!("@{name}")).size(13).font(font_medium()).color(text_primary),
                    text(desc).size(11.5).color(text_secondary),
                ]
                .spacing(1)
                .width(Fill),
                text(badge)
                    .size(11)
                    .color(text_secondary)
                    .wrapping(text::Wrapping::None),
            ]
            .spacing(10)
            .align_y(Alignment::Center);
            let item = button(content)
                .on_press(Message::InsertMention(name))
                .width(Fill)
                .padding([7, 10])
                .style(move |_, _| button::Style {
                    background: is_selected.then_some(Background::Color(bg_selected)),
                    ..ghost_btn_style(button::Status::Active, bg_selected, text_primary, 10.0)
                });
            // 이미 고른 줄에서는 마우스가 움직여도 화면을 다시 그리지 않는다.
            let mut area = mouse_area(item);
            if !is_selected {
                area = area.on_move(move |_| Message::HoverMention(idx));
            }
            list = list.push(area);
        }

        // 창이 낮아도 목록이 화면 밖으로 나가지 않게 한다.
        let room = if is_welcome_view {
            self.window_height * 0.46 - 60.0
        } else {
            self.window_height - 230.0
        };
        let list = scrollable(list)
            .id(LIST_SCROLL_ID)
            .direction(scrollable::Direction::Vertical(
                scrollable::Scrollbar::default().width(4).scroller_width(4).spacing(2),
            ))
            .style(move |_, status| AppTheme::overflow_scrollable_style_with_fg(text_primary, status));
        let card = popover_card(
            column![
                container(
                    text(t(loc, "@ 멘션 — 커넥터 및 MCP"))
                        .size(11.5)
                        .font(font_medium())
                        .color(text_secondary),
                )
                .padding([5, 10]),
                container(list).max_height(room.clamp(120.0, 400.0)),
            ]
            .spacing(2),
            CARD_WIDTH,
            pal.bg_popover,
            pal.border_subtle,
            pal.is_dark,
        );
        let backdrop = mouse_area(container(space::horizontal()).width(Fill).height(Fill))
            .on_press(Message::CloseMentionMenu);

        let max_w = if is_welcome_view {
            WELCOME_MAX_WIDTH
        } else {
            CONTENT_MAX_WIDTH
        };
        let aligned_row = container(
            container(row![card, space::horizontal()].width(Fill))
                .max_width(max_w)
                .width(Fill),
        )
        .padding(Padding {
            top: 0.0,
            right: 24.0,
            bottom: 0.0,
            left: 28.0,
        })
        .center_x(Fill)
        .width(Fill);

        let positioned: Element<'_, Message> = if is_welcome_view {
            column![
                space::vertical().height(Length::FillPortion(54)),
                container(aligned_row)
                    .width(Fill)
                    .height(Length::FillPortion(46)),
            ]
            .width(Fill)
            .height(Fill)
            .into()
        } else {
            column![
                space::vertical().height(Fill),
                aligned_row,
                space::vertical().height(Length::Fixed(104.0)),
            ]
            .width(Fill)
            .height(Fill)
            .into()
        };

        stack![backdrop, positioned].width(Fill).height(Fill).into()
    }
}
