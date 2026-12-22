use crate::glow::WelcomeGlow;
use crate::i18n::{Locale, t};
use crate::icons::{Icon, sparkle_color};
use crate::ipc::{SubagentActivity, SubagentLook};
use crate::markdown_view;
use crate::selectable_text::{SelectableArea, selectable_text};
use crate::theme::{AppTheme, font_medium, font_regular, font_semibold, mix};
use crate::{
    ActiveSection, App, CHAT_SCROLL_ID, CONTENT_MAX_WIDTH, ChatMessage, ChatViewport, ComposerMode,
    Message, Role, THINKING_HIGH, THINKING_LOW, WELCOME_MAX_WIDTH, chunk_elements,
    feature_mode_label, format_ask_question_submission, format_turn_timestamp, ghost_btn_style,
    is_attachment_image, local_day_number, truncate_single_line,
};
use iced::widget::{
    button, canvas, column, container, image, row, scrollable, space, stack, text, text_editor,
    text_input, tooltip,
};
use iced::{
    Alignment, Background, Border, Color, ContentFit, Element, Fill, Length, Padding, Shadow,
    Vector, keyboard,
};
use std::borrow::Cow;

const MAX_ERROR_BANNER_CHARS: usize = 240;

pub(crate) fn format_error_banner_text(err: &str) -> Cow<'_, str> {
    let needs_normalize = err.contains(['\n', '\r', '\t']);
    if !needs_normalize && err.chars().count() <= MAX_ERROR_BANNER_CHARS {
        return Cow::Borrowed(err);
    }
    let mut out = String::with_capacity(err.len().min(MAX_ERROR_BANNER_CHARS + 4));
    let mut count = 0usize;
    let mut prev_space = true;
    let mut truncated = false;
    for ch in err.chars() {
        let normalized = if ch.is_whitespace() { ' ' } else { ch };
        if normalized == ' ' && prev_space {
            continue;
        }
        if count >= MAX_ERROR_BANNER_CHARS {
            truncated = true;
            break;
        }
        out.push(normalized);
        count += 1;
        prev_space = normalized == ' ';
    }
    let trimmed = out.trim_end();
    if truncated {
        Cow::Owned(format!("{trimmed}…"))
    } else {
        Cow::Owned(trimmed.to_string())
    }
}

/// 도우미 묶음 전체의 모습. 하나라도 돌고 있으면 도는 중이다.
fn subagents_look(subagents: &[SubagentActivity]) -> SubagentLook {
    let any = |look| subagents.iter().any(|sub| sub.look() == look);
    [
        SubagentLook::Running,
        SubagentLook::Failed,
        SubagentLook::Stopped,
    ]
    .into_iter()
    .find(|&look| any(look))
    .unwrap_or(SubagentLook::Done)
}

fn subagent_status_icon(look: SubagentLook, pal: &AppTheme) -> Element<'static, Message> {
    let accent = pal.accent;
    match look {
        // 다른 아이콘과 폭이 같아야 끝나는 순간 제목이 옆으로 밀리지 않는다.
        SubagentLook::Running => container(
            container(space::horizontal())
                .width(Length::Fixed(8.0))
                .height(Length::Fixed(8.0))
                .style(move |_| container::Style {
                    background: Some(Background::Color(accent)),
                    border: Border {
                        radius: 4.0.into(),
                        ..Border::default()
                    },
                    ..container::Style::default()
                }),
        )
        .center_x(Length::Fixed(12.0))
        .into(),
        SubagentLook::Done => Icon::Check.view(12.0, pal.success).into(),
        SubagentLook::Stopped => Icon::Stop.view(12.0, pal.text_muted).into(),
        SubagentLook::Failed => Icon::Close.view(12.0, pal.danger).into(),
    }
}

/// 카드 제목 아래 한 줄. 멈추거나 실패한 카드에 하던 일이 그대로 적혀 있으면 아직 도는 것처럼 보인다.
fn subagent_subtitle(sub: &SubagentActivity, look: SubagentLook, loc: Locale) -> Cow<'_, str> {
    let status = sub.status_text.as_str();
    match look {
        SubagentLook::Stopped => t(loc, "중지됨").into(),
        SubagentLook::Failed if !status.is_empty() => {
            format!("{}: {status}", t(loc, "실패")).into()
        }
        SubagentLook::Failed => t(loc, "실패").into(),
        SubagentLook::Done if !sub.summary.is_empty() => sub.summary.as_str().into(),
        SubagentLook::Running if status.is_empty() => t(loc, "작업 중").into(),
        SubagentLook::Running | SubagentLook::Done => status.into(),
    }
}

fn subagent_body_text(sub: &SubagentActivity, look: SubagentLook) -> &str {
    if !sub.summary.is_empty() {
        sub.summary.as_str()
    } else if look == SubagentLook::Failed {
        sub.status_text.trim()
    } else {
        ""
    }
}

impl App {
    pub(crate) fn view_main(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_hover = pal.bg_hover;
        let bg_composer = pal.bg_composer;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let warning = pal.warning;
        let danger = pal.danger;

        // 원본과 동일한 극도로 미니멀한 메인 상단 바:
        // 사이드바가 열려 있을 때는 우측 상단에 임시 채팅 아이콘 버튼만 배치한다.
        let mut header_row = row![].spacing(8).align_y(Alignment::Center);

        if !self.sidebar_open {
            header_row = header_row
                .push(
                    button(container(Icon::SidebarToggle.view(17.0, text_secondary)).center(Fill))
                        .on_press(Message::ToggleSidebar)
                        .width(Length::Fixed(32.0))
                        .height(Length::Fixed(32.0))
                        .style(move |_, status| {
                            ghost_btn_style(status, bg_hover, text_secondary, 16.0)
                        }),
                )
                .push(sparkle_color(18.0))
                .push(
                    text("Gemini")
                        .size(17)
                        .font(font_semibold())
                        .color(text_strong),
                );
        }

        if self.active_section == ActiveSection::Chat && self.active_conv_is_monothread {
            header_row = header_row.push(
                container(
                    row![
                        Icon::Sparkle.view(14.0, accent),
                        text(t(loc, "에이전트"))
                            .size(12.5)
                            .font(font_medium())
                            .color(accent),
                    ]
                    .spacing(5)
                    .align_y(Alignment::Center),
                )
                .padding([4, 10])
                .style(move |_| container::Style {
                    background: Some(Background::Color(accent_soft)),
                    border: Border {
                        radius: 14.0.into(),
                        width: 1.0,
                        color: accent,
                    },
                    ..container::Style::default()
                }),
            );
            if !self.agent_runs.is_empty() {
                let runs_label = format!("{} ({})", t(loc, "에이전트 작업"), self.agent_runs.len());
                let runs_open = self.agent_runs_open;
                header_row = header_row.push(
                    button(
                        text(runs_label)
                            .size(12.0)
                            .font(font_medium())
                            .color(if runs_open { accent } else { text_secondary }),
                    )
                    .on_press(Message::ToggleAgentRunsPanel)
                    .padding([4, 10])
                    .style(move |_, status| {
                        let hovered = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if runs_open {
                                accent_soft
                            } else if hovered {
                                bg_hover
                            } else {
                                bg_composer
                            })),
                            text_color: if runs_open { accent } else { text_secondary },
                            border: Border {
                                radius: 14.0.into(),
                                width: 1.0,
                                color: if runs_open { accent } else { border_subtle },
                            },
                            ..button::Style::default()
                        }
                    }),
                );
            }
        }

        // 기존 대화방에서는 우측 상단에 새로고침 아이콘 + `⋮` 대화 옵션 메뉴를,
        // 홈·섹션에서는 임시 채팅 아이콘을 배치한다.
        let in_active_conv = self.active_section == ActiveSection::Chat
            && self.active_conv_id.is_some()
            && (!self.messages.is_empty() || self.loading_history);

        let right_top_btn: Element<'_, Message> = if in_active_conv {
            let can_refresh =
                !self.is_streaming && !self.refreshing_conversation && !self.loading_history;
            let refresh_fg = if can_refresh {
                text_secondary
            } else {
                text_muted
            };
            let refresh_tip = if self.refreshing_conversation {
                t(loc, "새로고침 중...")
            } else {
                t(loc, "대화 새로고침 (Ctrl+R)")
            };
            let refresh_inner: Element<'_, Message> = if self.refreshing_conversation {
                crate::loading::spinner(pal, self.loading_phase, 4.0)
            } else {
                Icon::Refresh.view(17.5, refresh_fg).into()
            };
            let refresh_btn = tooltip(
                button(container(refresh_inner).center(Fill))
                    .on_press_maybe(can_refresh.then_some(Message::RefreshActiveConversation))
                    .width(Length::Fixed(36.0))
                    .height(Length::Fixed(36.0))
                    .style(move |_, status| ghost_btn_style(status, bg_hover, refresh_fg, 18.0)),
                container(text(refresh_tip).size(11.5).color(text_primary))
                    .padding([5, 9])
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_composer)),
                        border: Border {
                            radius: 8.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..container::Style::default()
                    }),
                tooltip::Position::Bottom,
            );

            let menu_open = self.header_conv_menu_open;
            let more_btn = button(container(Icon::MoreVert.view(19.0, text_primary)).center(Fill))
                .on_press(Message::ToggleHeaderConvMenu)
                .width(Length::Fixed(36.0))
                .height(Length::Fixed(36.0))
                .style(move |_, status| {
                    if menu_open {
                        button::Style {
                            background: Some(Background::Color(bg_hover)),
                            text_color: text_primary,
                            border: Border {
                                radius: 18.0.into(),
                                ..Border::default()
                            },
                            ..button::Style::default()
                        }
                    } else {
                        ghost_btn_style(status, bg_hover, text_primary, 18.0)
                    }
                });

            row![refresh_btn, more_btn]
                .spacing(4)
                .align_y(Alignment::Center)
                .into()
        } else {
            let temp_active = self.temporary_chat;
            let temp_fg = if temp_active { accent } else { text_secondary };
            if temp_active {
                button(
                    row![
                        Icon::TempChat.view(16.0, temp_fg),
                        text(t(loc, "임시 채팅"))
                            .size(12)
                            .font(font_medium())
                            .color(temp_fg),
                    ]
                    .spacing(6)
                    .align_y(Alignment::Center),
                )
                .on_press(Message::ToggleTemporary)
                .padding([5, 11])
                .style(move |_, _| button::Style {
                    background: Some(Background::Color(accent_soft)),
                    text_color: temp_fg,
                    border: Border {
                        radius: 16.0.into(),
                        width: 1.0,
                        color: accent,
                    },
                    ..button::Style::default()
                })
                .into()
            } else {
                button(container(Icon::TempChat.view(19.0, text_primary)).center(Fill))
                    .on_press(Message::ToggleTemporary)
                    .width(Length::Fixed(36.0))
                    .height(Length::Fixed(36.0))
                    .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 18.0))
                    .into()
            }
        };

        header_row = header_row.push(space::horizontal()).push(right_top_btn);
        let top_bar = container(header_row).padding([10, 18]).width(Fill);

        let is_welcome_view = self.active_section == ActiveSection::Chat
            && !self.loading_history
            && self.messages.is_empty();

        // 본문 영역 조립:
        // 상단 진행선·드래그 배너·오류 배너·임시 채팅 배너를 단일 고정 슬롯(top_banners, child 1)에
        // 모아 두어, 새로고침(refreshing_conversation)이나 배너 토글 시 main_content(child 2)의
        // iced 위젯 트리 인덱스가 밀리며 CHAT_SCROLL_ID 스크롤 오프셋이 맨 위(0)로 초기화되지 않게 한다.
        let mut top_banners = column![].width(Fill);
        if self.is_main_content_loading() {
            top_banners = top_banners.push(crate::loading::top_bar(pal, self.loading_phase));
        }

        if self.active_section == ActiveSection::Chat
            && self.active_conv_is_monothread
            && self.agent_runs_open
            && !self.agent_runs.is_empty()
        {
            let mut runs_col = column![].spacing(6).width(Fill);
            for run in self.agent_runs.iter().take(6) {
                let state_badge = match run.state_label.as_str() {
                    "running" | "queued" => t(loc, "진행 중"),
                    "needs_input" => t(loc, "확인 필요"),
                    "completed" => t(loc, "완료"),
                    "stopped" => t(loc, "중지"),
                    "failed" => t(loc, "실패"),
                    other => other,
                };
                let subtitle = if !run.activity_text.is_empty() {
                    run.activity_text.as_str()
                } else {
                    run.summary.as_str()
                };
                let mut r = row![
                    text(format!("[{state_badge}]"))
                        .size(11.5)
                        .font(font_medium())
                        .color(if run.state_label == "needs_input" {
                            warning
                        } else if run.state_label == "running" {
                            accent
                        } else {
                            text_muted
                        }),
                    text(truncate_single_line(&run.title, 44))
                        .size(12.5)
                        .font(font_medium())
                        .color(text_primary),
                ]
                .spacing(8)
                .align_y(Alignment::Center);
                if !subtitle.is_empty() {
                    r = r.push(
                        text(truncate_single_line(subtitle, 50))
                            .size(11.5)
                            .color(text_secondary),
                    );
                }
                r = r.push(space::horizontal());
                if matches!(run.state_label.as_str(), "running" | "queued" | "needs_input") {
                    r = r.push(
                        button(text(t(loc, "중지")).size(11.5).color(danger))
                            .on_press(Message::ApplyAgentTaskAction {
                                task_id: run.task_id.clone(),
                                run_id: run.run_id.clone(),
                                revision: run.revision,
                                action: "stop_run".into(),
                            })
                            .padding([3, 8])
                            .style(move |_, status| ghost_btn_style(status, bg_hover, danger, 8.0)),
                    );
                } else if run.can_retry {
                    r = r.push(
                        button(text(t(loc, "다시 시도")).size(11.5).color(accent))
                            .on_press(Message::ApplyAgentTaskAction {
                                task_id: run.task_id.clone(),
                                run_id: run.run_id.clone(),
                                revision: run.revision,
                                action: "retry_run".into(),
                            })
                            .padding([3, 8])
                            .style(move |_, status| ghost_btn_style(status, bg_hover, accent, 8.0)),
                    );
                }
                runs_col = runs_col.push(r);
            }
            top_banners = top_banners.push(
                container(runs_col)
                    .padding([10, 18])
                    .width(Fill)
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_composer)),
                        border: Border {
                            width: 1.0,
                            color: border_subtle,
                            ..Border::default()
                        },
                        ..container::Style::default()
                    }),
            );
        }

        if self.file_hovering {
            top_banners = top_banners.push(
                container(
                    row![
                        Icon::AttachFile.view(15.0, accent),
                        text(t(loc, "여기에 파일을 놓으면 질문에 첨부됩니다 (이미지·PDF·문서·코드)"))
                            .size(13)
                            .font(font_medium())
                            .color(accent),
                    ]
                    .spacing(8)
                    .align_y(Alignment::Center),
                )
                .padding([9, 18])
                .width(Fill)
                .center_x(Fill)
                .style(move |_| container::Style {
                    background: Some(Background::Color(accent_soft)),
                    border: Border {
                        width: 1.0,
                        color: accent,
                        ..Border::default()
                    },
                    ..container::Style::default()
                }),
            );
        }

        if let Some(bar) = self.view_computer_use_bar() {
            top_banners = top_banners.push(bar);
        }

        if let Some(err) = &self.error_banner {
            let err_bg = Color::from_rgba(danger.r, danger.g, danger.b, 0.12);
            let display_err = format_error_banner_text(err);
            top_banners = top_banners.push(
                container(
                    row![
                        text(display_err)
                            .size(12.5)
                            .color(danger)
                            .width(Fill)
                            .wrapping(text::Wrapping::WordOrGlyph),
                        button(text(t(loc, "닫기")).size(12))
                            .on_press(Message::DismissError)
                            .padding([4, 10])
                            .style(move |_, status| ghost_btn_style(status, bg_hover, danger, 8.0)),
                    ]
                    .align_y(Alignment::Center)
                    .spacing(12)
                    .width(Fill),
                )
                .padding([8, 18])
                .width(Fill)
                .style(move |_| container::Style {
                    background: Some(Background::Color(err_bg)),
                    ..container::Style::default()
                }),
            );
        }

        if self.temporary_chat && !self.messages.is_empty() {
            let warn_bg = Color::from_rgba(warning.r, warning.g, warning.b, 0.10);
            top_banners = top_banners.push(
                container(
                    text(t(
                        loc,
                        "임시 채팅 · 이 대화는 최근 항목에 표시되지 않으며 저장되지 않습니다.",
                    ))
                        .size(12)
                        .color(text_secondary),
                )
                .padding([6, 18])
                .width(Fill)
                .center_x(Fill)
                .style(move |_| container::Style {
                    background: Some(Background::Color(warn_bg)),
                    ..container::Style::default()
                }),
            );
        }

        let main_content: Element<'_, Message> = match &self.active_section {
            ActiveSection::Library => self.view_library(),
            ActiveSection::Images => self.view_images(),
            ActiveSection::Schedules => self.view_schedules(),
            ActiveSection::Student => self.view_student(),
            ActiveSection::Notebooks => self.view_notebooks(),
            ActiveSection::GemsHub => self.view_gems_hub(),
            ActiveSection::Videos => self.view_videos(),
            ActiveSection::Personalize => self.view_personalize(),
            ActiveSection::UsageLimits => self.view_usage_limits(),
            ActiveSection::Gem(bot_id) => self.view_gem_landing(bot_id),
            ActiveSection::Chat => {
                if self.loading_history {
                    let loading_area = crate::loading::centered_spinner(
                        pal,
                        self.loading_phase,
                        t(loc, "대화 이력을 불러오는 중..."),
                    );
                    column![loading_area, self.view_chat_composer_dock()]
                        .width(Fill)
                        .height(Fill)
                        .into()
                } else if self.messages.is_empty() {
                    self.view_welcome()
                } else {
                    self.view_chat_messages()
                }
            }
        };

        let mut body = column![top_bar, top_banners, main_content]
            .width(Fill)
            .height(Fill);

        if let Some((toast_msg, _)) = &self.toast {
            let toast_bar = container(
                container(text(toast_msg).size(12).color(text_primary))
                    .padding([7, 14])
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_composer)),
                        border: Border {
                            radius: 16.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        shadow: Shadow {
                            color: Color::from_rgba(0.0, 0.0, 0.0, 0.14),
                            offset: Vector::new(0.0, 2.0),
                            blur_radius: 10.0,
                        },
                        ..container::Style::default()
                    }),
            )
            .padding(Padding {
                top: 0.0,
                right: 0.0,
                bottom: 10.0,
                left: 0.0,
            })
            .center_x(Fill)
            .width(Fill);
            body = body.push(toast_bar);
        }

        // 환영 화면 및 이미지 스튜디오에서는 부드러운 라디얼 글로우 적용
        // body의 트리 위치(Stack child 1)와 팝오버 스택(child 0 = layered)을 항상 고정해
        // 팝오버 열기/닫기·화면 전환 시 내부 Scrollable 오프셋이 초기화되지 않게 한다.
        let show_glow = is_welcome_view || self.active_section == ActiveSection::Images;
        let bg_layer: Element<'_, Message> = if show_glow {
            let glow_color = if is_welcome_view && self.composer_mode == ComposerMode::Task {
                pal.glow_task_color
            } else {
                pal.glow_color
            };
            canvas(WelcomeGlow {
                cache: &self.welcome_glow_cache,
                bg: pal.bg_canvas,
                color: glow_color,
                is_dark: pal.is_dark,
            })
            .width(Fill)
            .height(Fill)
            .into()
        } else {
            space::horizontal()
                .width(Length::Fixed(0.0))
                .height(Length::Fixed(0.0))
                .into()
        };
        let layered: Element<'_, Message> = stack![bg_layer, body].width(Fill).height(Fill).into();

        let mut overlay_stack = stack![layered].width(Fill).height(Fill);
        if self.tools_menu_open {
            overlay_stack = overlay_stack.push(self.view_tools_popover_overlay(is_welcome_view));
        } else if self.model_menu_open {
            overlay_stack = overlay_stack.push(self.view_model_popover_overlay(is_welcome_view));
        } else if self.device_menu_open {
            overlay_stack = overlay_stack.push(self.view_device_popover_overlay(is_welcome_view));
        } else if self.mention_query.is_some() {
            overlay_stack = overlay_stack.push(self.view_mention_popover_overlay(is_welcome_view));
        }
        overlay_stack.into()
    }

    /// 원본과 1:1 동일한 환영 화면: 중앙 제목 + 컴팩트 화이트 입력창 + [채팅 | 태스크] 토글.
    fn view_welcome(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let bg_segment = pal.bg_segment;
        let bg_composer = pal.bg_composer;
        let accent = pal.accent;

        let heading: Element<'_, Message> = if self.temporary_chat {
            column![
                row![
                    Icon::TempChat.view(24.0, accent),
                    text(t(loc, "임시 채팅"))
                        .size(26)
                        .font(font_semibold())
                        .color(text_strong),
                ]
                .spacing(9)
                .align_y(Alignment::Center),
                text(t(loc, "이 대화는 최근 항목에 표시되지 않으며 저장되지 않습니다."))
                    .size(13.5)
                    .color(text_secondary),
            ]
            .spacing(8)
            .align_x(Alignment::Center)
            .into()
        } else if let Some(bot_id) = &self.active_bot_id
            && let Some(bot) = self.find_bot(bot_id)
        {
            column![
                row![
                    Icon::Gem.view(22.0, accent),
                    text(&bot.name)
                        .size(26)
                        .font(font_semibold())
                        .color(text_strong),
                ]
                .spacing(8)
                .align_y(Alignment::Center),
                text(&bot.description)
                    .size(13.5)
                    .color(text_secondary),
            ]
            .spacing(8)
            .align_x(Alignment::Center)
            .into()
        } else if self.composer_mode == ComposerMode::Task {
            text(t(loc, "목록에서 어떤 일을 처리해 드릴까요?"))
                .size(28)
                .font(font_regular())
                .color(text_strong)
                .into()
        } else {
            text(t(loc, "무엇을 도와드릴까요?"))
                .size(30)
                .font(font_regular())
                .color(text_strong)
                .into()
        };

        // 입력창 바로 아래 [ 채팅 | 태스크 ] 세그먼트 토글 (원본 앱 핵심 UI)
        let is_chat = self.composer_mode == ComposerMode::Chat;
        let seg_btn = |label: &'static str, active: bool, mode: ComposerMode| {
            button(
                text(label)
                    .size(13)
                    .font(if active { font_medium() } else { font_regular() })
                    .color(if active { text_strong } else { text_secondary }),
            )
            .on_press(Message::SetComposerMode(mode))
            .padding([6, 16])
            .style(move |_, status| {
                let hovered = matches!(status, button::Status::Hovered);
                button::Style {
                    background: if active {
                        Some(Background::Color(bg_composer))
                    } else if hovered {
                        Some(Background::Color(Color::from_rgba(1.0, 1.0, 1.0, 0.28)))
                    } else {
                        None
                    },
                    text_color: if active { text_strong } else { text_secondary },
                    border: Border {
                        radius: 16.0.into(),
                        ..Border::default()
                    },
                    shadow: if active {
                        Shadow {
                            color: Color::from_rgba(0.0, 0.0, 0.0, 0.08),
                            offset: Vector::new(0.0, 1.0),
                            blur_radius: 4.0,
                        }
                    } else {
                        Shadow::default()
                    },
                    ..button::Style::default()
                }
            })
        };

        let mode_toggle = container(
            row![
                seg_btn(t(loc, "채팅"), is_chat, ComposerMode::Chat),
                seg_btn(t(loc, "태스크"), !is_chat, ComposerMode::Task),
            ]
            .spacing(2)
            .align_y(Alignment::Center),
        )
        .padding(3)
        .style(move |_| container::Style {
            background: Some(Background::Color(if pal.is_dark {
                bg_segment
            } else {
                Color::from_rgba(0.0, 0.0, 0.0, 0.03)
            })),
            border: Border {
                radius: 20.0.into(),
                ..Border::default()
            },
            ..container::Style::default()
        });

        container(
            column![
                space::vertical().height(Length::FillPortion(4)),
                column![
                    heading,
                    column![self.view_composer(true), mode_toggle]
                        .spacing(14)
                        .align_x(Alignment::Center)
                        .width(Fill),
                ]
                .spacing(24)
                .align_x(Alignment::Center)
                .max_width(WELCOME_MAX_WIDTH)
                .width(Fill),
                space::vertical().height(Length::FillPortion(5)),
            ]
            .padding([0, 28])
            .align_x(Alignment::Center)
            .width(Fill)
            .height(Fill),
        )
        .center_x(Fill)
        .width(Fill)
        .height(Fill)
        .into()
    }

    fn view_chat_messages(&self) -> Element<'_, Message> {
        let pal = &self.palette;
        let text_muted = pal.text_muted;
        let border_subtle = pal.border_subtle;
        let mut items: Vec<Element<'_, Message>> = Vec::with_capacity(self.messages.len() + 4);
        let mut last_header_ts: i64 = 0;

        for (idx, msg) in self.messages.iter().enumerate() {
            if crate::is_redundant_ask_question_reply(&self.messages, idx) {
                continue;
            }
            let ts = msg.timestamp_unix;
            if ts > 0 {
                let show_header = last_header_ts == 0
                    || (ts != last_header_ts
                        && (msg.is_scheduled_run
                            || (ts - last_header_ts).abs() >= 3600
                            || local_day_number(ts, self.local_tz_offset_secs)
                                != local_day_number(last_header_ts, self.local_tz_offset_secs)));
                if show_header {
                    let label = format_turn_timestamp(ts, self.local_tz_offset_secs, self.locale);
                    let line_left = container(space::horizontal())
                        .width(Fill)
                        .height(Length::Fixed(1.0))
                        .style(move |_| container::Style {
                            background: Some(Background::Color(border_subtle)),
                            ..container::Style::default()
                        });
                    let line_right = container(space::horizontal())
                        .width(Fill)
                        .height(Length::Fixed(1.0))
                        .style(move |_| container::Style {
                            background: Some(Background::Color(border_subtle)),
                            ..container::Style::default()
                        });
                    items.push(
                        row![
                            line_left,
                            text(label).size(11.5).color(text_muted),
                            line_right,
                        ]
                        .spacing(12)
                        .align_y(Alignment::Center)
                        .width(Fill)
                        .into(),
                    );
                    last_header_ts = ts;
                }
            }
            let is_last = idx + 1 == self.messages.len();
            items.push(self.view_message(idx, msg, is_last));
        }

        items.push(space::vertical().height(Length::Fixed(16.0)).into());

        let scroll_fg = self.palette.text_primary;
        let bg_popover = pal.bg_popover;
        let bg_hover = pal.bg_hover;
        let is_dark = pal.is_dark;
        let chat_scroll = scrollable(
            SelectableArea::new(
                container(
                    column(items)
                        .spacing(22)
                        .padding(Padding {
                            top: 10.0,
                            right: 28.0,
                            bottom: 12.0,
                            left: 24.0,
                        })
                        .max_width(CONTENT_MAX_WIDTH)
                        .width(Fill),
                )
                .center_x(Fill)
                .width(Fill),
                self.text_selection.clone(),
                Message::CopyText,
            ),
        )
        .id(CHAT_SCROLL_ID)
        .on_scroll(|vp| {
            let (content_h, view_h) = (vp.content_bounds().height, vp.bounds().height);
            let abs_y = vp.absolute_offset().y;
            Message::ChatScrolled(ChatViewport {
                rel_y: vp.relative_offset().y,
                abs_y,
                gap: (content_h - view_h - abs_y).max(0.0),
                overflow: content_h > view_h + 80.0,
            })
        })
        .height(Fill)
        .width(Fill)
        .direction(scrollable::Direction::Vertical(
            scrollable::Scrollbar::default().width(5).scroller_width(5),
        ))
        .style(move |_, status| AppTheme::subtle_scrollable_style_with_fg(scroll_fg, status));

        // chat_scroll의 트리 위치(Stack child 0)를 항상 고정해 chat_scrolled_up 전환 시
        // iced가 Scrollable 내부 오프셋 상태를 초기화(맨 위로 점프)하지 않도록 유지한다.
        let mut chat_stack = stack![chat_scroll].width(Fill).height(Fill);
        if self.chat_scrolled_up {
            let shadow_alpha = if is_dark { 0.45 } else { 0.16 };
            let down_btn = button(
                container(Icon::ArrowDown.view(17.0, scroll_fg)).center(Fill),
            )
            .on_press(Message::ScrollChatToBottom)
            .padding(0)
            .width(Length::Fixed(36.0))
            .height(Length::Fixed(36.0))
            .style(move |_, status| {
                let hovered = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if hovered {
                        bg_hover
                    } else {
                        bg_popover
                    })),
                    text_color: scroll_fg,
                    border: Border {
                        radius: 18.0.into(),
                        width: 1.0,
                        color: border_subtle,
                    },
                    shadow: Shadow {
                        color: Color::from_rgba(0.0, 0.0, 0.0, shadow_alpha),
                        offset: Vector::new(0.0, 3.0),
                        blur_radius: 12.0,
                    },
                    ..button::Style::default()
                }
            });
            let floating_down = container(down_btn)
                .width(Fill)
                .height(Fill)
                .align_x(Alignment::Center)
                .align_y(Alignment::End)
                .padding(Padding {
                    top: 0.0,
                    right: 0.0,
                    bottom: 10.0,
                    left: 0.0,
                });
            chat_stack = chat_stack.push(floating_down);
        }
        let chat_area: Element<'_, Message> = chat_stack.into();

        column![chat_area, self.view_chat_composer_dock()]
            .width(Fill)
            .height(Fill)
            .into()
    }

    fn view_active_ask_question_dock(&self) -> Option<Element<'_, Message>> {
        let idx = self.messages.len().checked_sub(1)?;
        let msg = &self.messages[idx];
        if self.is_streaming || msg.role != Role::Model {
            return None;
        }
        let loc = self.locale;
        let pal = &self.palette;
        let bg_composer = pal.bg_composer;
        let bg_chip = pal.bg_chip;
        let bg_hover = pal.bg_hover;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let shadow_alpha = if pal.is_dark { 0.34 } else { 0.065 };
        let card_bg = bg_composer;
        let card_border = border_subtle;

        if let Some(prompt) = &msg.ask_question
            && !prompt.questions.is_empty()
            && !msg.ask_question_state.submitted
        {
            let total_q = prompt.questions.len();
            let title = prompt
                .title
                .as_deref()
                .map(str::trim)
                .filter(|s| !s.is_empty());
            let mut card_col = column![].spacing(8).width(Fill);
            let q_idx = msg
                .ask_question_state
                .active_question
                .min(total_q.saturating_sub(1));
            let q = &prompt.questions[q_idx];
            let selected_list = msg
                .ask_question_state
                .answers
                .get(q_idx)
                .map(|a| a.selected_options.as_slice())
                .unwrap_or(&[]);
            let custom_val = msg
                .ask_question_state
                .answers
                .get(q_idx)
                .map(|a| a.custom_text.as_str())
                .unwrap_or("");
            let custom_has_text = !custom_val.trim().is_empty();

            let mut header = row![
                text(title.unwrap_or_else(|| t(loc, "질문")))
                    .size(12.5)
                    .font(font_semibold())
                    .color(text_secondary)
                    .wrapping(text::Wrapping::WordOrGlyph),
            ]
            .spacing(8)
            .align_y(Alignment::Center)
            .width(Fill);
            if total_q > 1 {
                header = header.push(space::horizontal()).push(
                    container(
                        text(format!("{} / {}", q_idx + 1, total_q))
                            .size(11.5)
                            .font(font_medium())
                            .color(text_muted),
                    )
                    .padding([2, 8])
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_chip)),
                        border: Border {
                            radius: 10.0.into(),
                            width: 1.0,
                            color: card_border,
                        },
                        ..container::Style::default()
                    }),
                );
            }
            card_col = card_col.push(header);

            let mut q_col = column![
                text(&q.prompt)
                    .size(14.5)
                    .font(font_semibold())
                    .color(text_primary)
                    .wrapping(text::Wrapping::WordOrGlyph),
            ]
            .spacing(4)
            .width(Fill);
            if q.multi_select {
                q_col = q_col.push(
                    text(t(loc, "복수 선택 가능"))
                        .size(12.0)
                        .color(text_muted),
                );
            }

            let mut options_col = column![].spacing(6).width(Fill);
            for (opt_idx, opt) in q.options.iter().enumerate() {
                let is_selected = selected_list.contains(&opt_idx);
                let badge_content: Element<'_, Message> = if is_selected {
                    Icon::Check.view(12.0, accent).into()
                } else {
                    text((opt_idx + 1).to_string())
                        .size(11.5)
                        .font(font_medium())
                        .color(text_muted)
                        .into()
                };
                let badge = container(badge_content)
                    .width(Length::Fixed(20.0))
                    .height(Length::Fixed(20.0))
                    .center_x(Length::Fixed(20.0))
                    .center_y(Length::Fixed(20.0))
                    .style(move |_| container::Style {
                        background: is_selected
                            .then_some(Background::Color(accent_soft)),
                        border: Border {
                            radius: if q.multi_select { 5.0 } else { 10.0 }
                                .into(),
                            width: 1.0,
                            color: if is_selected { accent } else { card_border },
                        },
                        ..container::Style::default()
                    });
                let mut opt_text_col = column![
                    text(&opt.label)
                        .size(13.5)
                        .font(font_medium())
                        .color(if is_selected { accent } else { text_primary })
                        .wrapping(text::Wrapping::WordOrGlyph),
                ]
                .spacing(1)
                .width(Fill);
                if let Some(desc) = opt.description.as_deref()
                    && !desc.trim().is_empty()
                {
                    opt_text_col = opt_text_col.push(
                        text(desc)
                            .size(12.0)
                            .color(text_secondary)
                            .wrapping(text::Wrapping::WordOrGlyph),
                    );
                }
                let opt_btn = button(
                    row![badge, opt_text_col]
                        .spacing(10)
                        .align_y(Alignment::Center)
                        .width(Fill),
                )
                .padding([8, 10])
                .width(Fill)
                .style(move |_, status| {
                    let hovered = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if is_selected {
                            accent_soft
                        } else if hovered {
                            bg_hover
                        } else {
                            bg_chip
                        })),
                        text_color: text_primary,
                        border: Border {
                            radius: 10.0.into(),
                            width: 1.0,
                            color: if is_selected { accent } else { card_border },
                        },
                        ..button::Style::default()
                    }
                })
                .on_press(Message::AskQuestionSelectOption(idx, q_idx, opt_idx));
                options_col = options_col.push(opt_btn);
            }

            if q.allow_custom_text {
                let custom_badge_content: Element<'_, Message> = if custom_has_text {
                    Icon::Check.view(12.0, accent).into()
                } else {
                    text((q.options.len() + 1).to_string())
                        .size(11.5)
                        .font(font_medium())
                        .color(text_muted)
                        .into()
                };
                let custom_badge = container(custom_badge_content)
                    .width(Length::Fixed(20.0))
                    .height(Length::Fixed(20.0))
                    .center_x(Length::Fixed(20.0))
                    .center_y(Length::Fixed(20.0))
                    .style(move |_| container::Style {
                        background: custom_has_text
                            .then_some(Background::Color(accent_soft)),
                        border: Border {
                            radius: if q.multi_select { 5.0 } else { 10.0 }
                                .into(),
                            width: 1.0,
                            color: if custom_has_text { accent } else { card_border },
                        },
                        ..container::Style::default()
                    });
                let custom_submit = if q_idx + 1 < total_q {
                    Message::AskQuestionNext(idx)
                } else {
                    Message::AskQuestionSubmit(idx)
                };
                let input = text_input(t(loc, "직접 입력..."), custom_val)
                    .on_input(move |v| {
                        Message::AskQuestionCustomInput(idx, q_idx, v)
                    })
                    .on_submit(custom_submit)
                    .size(13.0)
                    .padding([4, 0])
                    .width(Fill)
                    .style(move |_, _| text_input::Style {
                        background: Background::Color(Color::TRANSPARENT),
                        border: Border {
                            radius: 0.0.into(),
                            width: 0.0,
                            color: Color::TRANSPARENT,
                        },
                        icon: text_secondary,
                        placeholder: text_muted,
                        value: text_primary,
                        selection: accent_soft,
                    });
                let custom_row = container(
                    row![custom_badge, input]
                        .spacing(10)
                        .align_y(Alignment::Center)
                        .width(Fill),
                )
                .padding([6, 10])
                .width(Fill)
                .style(move |_| container::Style {
                    background: Some(Background::Color(if custom_has_text {
                        accent_soft
                    } else {
                        bg_chip
                    })),
                    border: Border {
                        radius: 10.0.into(),
                        width: 1.0,
                        color: if custom_has_text { accent } else { card_border },
                    },
                    ..container::Style::default()
                });
                options_col = options_col.push(custom_row);
            }

            q_col = q_col.push(options_col);
            card_col = card_col.push(q_col);

            if total_q > 1 || q.multi_select || q.allow_custom_text {
                let mut footer = row![]
                    .spacing(8)
                    .align_y(Alignment::Center)
                    .width(Fill);
                if total_q > 1 && q_idx > 0 {
                    footer = footer.push(
                        button(
                            text(t(loc, "이전"))
                                .size(12.5)
                                .font(font_medium())
                                .color(text_secondary),
                        )
                        .padding([6, 12])
                        .style(move |_, status| {
                            let hovered =
                                matches!(status, button::Status::Hovered);
                            button::Style {
                                background: Some(Background::Color(if hovered {
                                    bg_hover
                                } else {
                                    bg_chip
                                })),
                                text_color: text_secondary,
                                border: Border {
                                    radius: 14.0.into(),
                                    width: 1.0,
                                    color: card_border,
                                },
                                ..button::Style::default()
                            }
                        })
                        .on_press(Message::AskQuestionPrev(idx)),
                    );
                }
                footer = footer.push(space::horizontal());
                if q_idx + 1 < total_q {
                    footer = footer.push(
                        button(
                            text(t(loc, "다음"))
                                .size(12.5)
                                .font(font_medium())
                                .color(accent),
                        )
                        .padding([6, 14])
                        .style(move |_, status| {
                            let hovered =
                                matches!(status, button::Status::Hovered);
                            button::Style {
                                background: Some(Background::Color(if hovered {
                                    mix(accent, Color::BLACK, 0.08)
                                } else {
                                    accent_soft
                                })),
                                text_color: accent,
                                border: Border {
                                    radius: 14.0.into(),
                                    width: 1.0,
                                    color: accent,
                                },
                                ..button::Style::default()
                            }
                        })
                        .on_press(Message::AskQuestionNext(idx)),
                    );
                } else {
                    let accent_fg = pal.accent_fg;
                    let can_submit = format_ask_question_submission(
                        prompt,
                        &msg.ask_question_state,
                    )
                    .is_some();
                    let submit_btn = button(
                        text(t(loc, "답변 보내기"))
                            .size(12.5)
                            .font(font_medium())
                            .color(if can_submit {
                                accent_fg
                            } else {
                                text_muted
                            }),
                    )
                    .padding([6, 14])
                    .style(move |_, status| {
                        let hovered = can_submit
                            && matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if can_submit {
                                if hovered {
                                    mix(accent, Color::BLACK, 0.08)
                                } else {
                                    accent
                                }
                            } else {
                                bg_chip
                            })),
                            text_color: if can_submit {
                                accent_fg
                            } else {
                                text_muted
                            },
                            border: Border {
                                radius: 14.0.into(),
                                width: if can_submit { 0.0 } else { 1.0 },
                                color: card_border,
                            },
                            ..button::Style::default()
                        }
                    });
                    let submit_btn = if can_submit {
                        submit_btn.on_press(Message::AskQuestionSubmit(idx))
                    } else {
                        submit_btn
                    };
                    footer = footer.push(submit_btn);
                }
                card_col = card_col.push(footer);
            }
            return Some(
                container(card_col)
                    .padding([12, 14])
                    .width(Fill)
                    .style(move |_| container::Style {
                        background: Some(Background::Color(card_bg)),
                        border: Border {
                            radius: 16.0.into(),
                            width: 1.0,
                            color: card_border,
                        },
                        shadow: Shadow {
                            color: Color::from_rgba(0.0, 0.0, 0.0, shadow_alpha),
                            offset: Vector::new(0.0, 4.0),
                            blur_radius: 16.0,
                        },
                        ..container::Style::default()
                    })
                    .into(),
            );
        }

        if msg.awaiting_input
            && msg.raw_text.trim().is_empty()
            && msg.ask_question.is_none()
        {
            let explanation = msg
                .tool_activities
                .iter()
                .rev()
                .find(|act| act.name == "ask_question" || act.tool_name == "ask_question")
                .map(|act| act.explanation.trim())
                .filter(|s| !s.is_empty());
            let mut banner_col = column![
                row![
                    Icon::Sparkle.view(14.0, accent),
                    text(t(loc, "Gemini가 답변을 기다리고 있습니다"))
                        .size(13.5)
                        .font(font_semibold())
                        .color(text_primary),
                ]
                .spacing(8)
                .align_y(Alignment::Center),
            ]
            .spacing(6)
            .width(Fill);
            if let Some(exp) = explanation {
                banner_col = banner_col.push(
                    text(exp)
                        .size(13.5)
                        .line_height(text::LineHeight::Relative(1.5))
                        .color(text_primary)
                        .wrapping(text::Wrapping::WordOrGlyph),
                );
            }
            banner_col = banner_col.push(
                text(t(loc, "아래 입력창에 답장해 계속하세요."))
                    .size(12.5)
                    .color(text_secondary)
                    .wrapping(text::Wrapping::WordOrGlyph),
            );
            return Some(
                container(banner_col)
                    .padding([12, 14])
                    .width(Fill)
                    .style(move |_| container::Style {
                        background: Some(Background::Color(accent_soft)),
                        border: Border {
                            radius: 16.0.into(),
                            width: 1.0,
                            color: accent,
                        },
                        shadow: Shadow {
                            color: Color::from_rgba(0.0, 0.0, 0.0, shadow_alpha),
                            offset: Vector::new(0.0, 4.0),
                            blur_radius: 16.0,
                        },
                        ..container::Style::default()
                    })
                    .into(),
            );
        }

        None
    }

    fn view_chat_composer_dock(&self) -> Element<'_, Message> {
        let pal = &self.palette;
        let mut dock = column![]
            .spacing(8)
            .align_x(Alignment::Center)
            .max_width(CONTENT_MAX_WIDTH)
            .width(Fill);
        if let Some(card) = self.view_active_ask_question_dock() {
            dock = dock.push(card);
        }
        dock = dock.push(self.view_composer(false));
        dock = dock.push(
            text(t(
                self.locale,
                "Gemini는 실수를 할 수 있으므로 다시 한번 확인하세요.",
            ))
            .size(11)
            .color(pal.text_muted),
        );
        container(dock)
            .padding(Padding {
                top: 8.0,
                right: 24.0,
                bottom: 12.0,
                left: 24.0,
            })
            .center_x(Fill)
            .width(Fill)
            .into()
    }

    pub(crate) fn view_composer(&self, is_welcome: bool) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let is_dark = pal.is_dark;
        let bg_composer = pal.bg_composer;
        let bg_chip = pal.bg_chip;
        let bg_hover = pal.bg_hover;
        let bg_active = pal.bg_active;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let success = pal.success;
        let danger = pal.danger;

        let line_count = self.composer.line_count().clamp(1, 6) as f32;
        let min_h = if is_welcome { 52.0 } else { 42.0 };
        let editor_height = (line_count * 24.0 + 12.0).clamp(min_h, 160.0);

        let placeholder: String = if self.composer_mode == ComposerMode::Task {
            t(loc, "태스크를 설명하세요").to_string()
        } else if !is_welcome {
            t(loc, "커넥터, 스킬 등을 보려면 @ 입력하세요").to_string()
        } else {
            t(loc, "Gemini에게 물어보기").to_string()
        };

        let editor = text_editor(&self.composer)
            .placeholder(placeholder)
            .on_action(Message::EditorAction)
            .key_binding(|key_press| {
                if matches!(
                    key_press.key.as_ref(),
                    keyboard::Key::Named(keyboard::key::Named::Enter)
                ) && !key_press.modifiers.shift()
                {
                    Some(text_editor::Binding::Custom(Message::SendPrompt))
                } else if matches!(key_press.status, text_editor::Status::Focused { .. })
                    && key_press.modifiers.command()
                    && !key_press.modifiers.alt()
                    && key_press.key.to_latin(key_press.physical_key) == Some('v')
                {
                    Some(text_editor::Binding::Custom(Message::PasteFromClipboard {
                        fallback_to_editor: true,
                    }))
                } else {
                    text_editor::Binding::from_key_press(key_press)
                }
            })
            .size(14.5)
            .padding(Padding {
                top: 4.0,
                right: 6.0,
                bottom: 2.0,
                left: 6.0,
            })
            .height(Length::Fixed(editor_height))
            .style(move |_, _| text_editor::Style {
                background: Background::Color(Color::TRANSPARENT),
                border: Border::default(),
                placeholder: text_muted,
                value: text_primary,
                selection: bg_active,
            });

        let mut card_col = column![].spacing(6).width(Fill);

        // 첨부 파일 칩 표시
        if !self.attached_files.is_empty() {
            let chips: Vec<Element<'_, Message>> = self
                .attached_files
                .iter()
                .enumerate()
                .map(|(i, p)| {
                    let name = p
                        .file_name()
                        .map(|s| s.to_string_lossy().to_string())
                        .unwrap_or_else(|| p.display().to_string());
                    container(
                        row![
                            Icon::AttachFile.view(12.5, text_secondary),
                            text(truncate_single_line(&name, 22))
                                .size(12)
                                .color(text_primary),
                            button(container(Icon::Close.view(11.5, text_secondary)).center(Fill))
                                .on_press(Message::RemoveAttachment(i))
                                .padding(0)
                                .width(Length::Fixed(18.0))
                                .height(Length::Fixed(18.0))
                                .style(move |_, status| {
                                    ghost_btn_style(status, bg_hover, text_secondary, 9.0)
                                }),
                        ]
                        .spacing(5)
                        .align_y(Alignment::Center),
                    )
                    .padding([4, 9])
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_chip)),
                        border: Border {
                            radius: 12.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..container::Style::default()
                    })
                    .into()
                })
                .collect();
            let mut chip_rows = column![].spacing(6);
            for chunk in chunk_elements(chips, 3) {
                chip_rows = chip_rows.push(row(chunk).spacing(6).align_y(Alignment::Center));
            }
            card_col = card_col.push(chip_rows);
        }

        card_col = card_col.push(editor);

        // 좌측 하단: + 도구/첨부 팝오버 토글 + [화면 공유] 필 버튼
        let plus_icon = if self.tools_menu_open {
            Icon::Close.view(17.5, text_primary)
        } else {
            Icon::Plus.view(19.0, text_primary)
        };
        let attach_btn = button(container(plus_icon).center(Fill))
            .on_press(Message::ToggleToolsMenu)
            .padding(0)
            .width(Length::Fixed(34.0))
            .height(Length::Fixed(34.0))
            .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 17.0));

        let screen_btn_content: Element<'_, Message> = if self.screen_capturing {
            crate::loading::inline_button(
                pal,
                self.loading_phase,
                t(loc, "캡처 중..."),
                13.0,
                text_primary,
            )
        } else {
            row![
                Icon::ScreenShare.view(16.0, text_primary),
                text(t(loc, "화면 공유"))
                    .size(13)
                    .font(font_medium())
                    .color(text_primary),
            ]
            .spacing(6)
            .align_y(Alignment::Center)
            .into()
        };
        let screen_btn = button(screen_btn_content)
        .on_press(Message::StartScreenCapture)
        .padding([6, 13])
        .style(move |_, status| {
            let hovered = matches!(status, button::Status::Hovered);
            button::Style {
                background: Some(Background::Color(if hovered {
                    bg_hover
                } else {
                    bg_chip
                })),
                text_color: text_primary,
                border: Border {
                    radius: 16.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                ..button::Style::default()
            }
        });

        // 우측 하단: 모델·Effort 선택기 + 마이크 / 전송(입력 시 마이크 옆에 표시) / 중단(스트리밍 시)
        let selected_model = self.selected_model();
        let model_label = selected_model
            .map(|m| m.pill_label().to_string())
            .unwrap_or_else(|| t(loc, "자동 모드").into());
        let effort_label = selected_model
            .filter(|m| m.supports_thinking)
            .map(|_| match self.thinking_level {
                THINKING_LOW => t(loc, "낮음"),
                THINKING_HIGH => t(loc, "높음"),
                _ => t(loc, "보통"),
            });
        let chevron = if self.model_menu_open {
            Icon::ChevronUp.view(14.5, text_primary)
        } else {
            Icon::ChevronDown.view(14.5, text_primary)
        };
        let menu_open = self.model_menu_open;
        let mut model_row = row![
            text(model_label)
                .size(13)
                .font(font_medium())
                .color(text_primary),
        ]
        .spacing(5)
        .align_y(Alignment::Center);
        if let Some(effort) = effort_label {
            model_row = model_row.push(
                text(effort)
                    .size(13)
                    .font(font_regular())
                    .color(text_secondary),
            );
        }
        model_row = model_row.push(chevron);
        let model_btn = button(model_row)
            .on_press(Message::ToggleModelMenu)
            .padding([6, 10])
            .style(move |_, status| {
                let hovered = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if menu_open || hovered {
                        bg_hover
                    } else {
                        Color::TRANSPARENT
                    })),
                    text_color: text_primary,
                    border: Border {
                        radius: 16.0.into(),
                        ..Border::default()
                    },
                    ..button::Style::default()
                }
            });

        let can_send = self.composer_has_text || !self.attached_files.is_empty();
        let is_recording = self.voice_recorder.is_some();

        let stop_bg = mix(bg_composer, text_primary, if is_dark { 0.12 } else { 0.08 });
        let stop_bg_hover = mix(bg_composer, text_primary, if is_dark { 0.20 } else { 0.14 });
        let send_bg = mix(bg_composer, accent, if is_dark { 0.28 } else { 0.20 });
        let send_bg_hover = mix(bg_composer, accent, if is_dark { 0.38 } else { 0.30 });

        let mut right_actions = row![].spacing(6).align_y(Alignment::Center);
        if self.is_streaming {
            // 원본 Gemini 앱과 동일하게 중립 표면 원형 + 진한 사각형 중지 버튼 사용
            let stop_btn = button(container(Icon::Stop.view(14.5, text_strong)).center(Fill))
                .on_press(Message::AbortStream)
                .padding(0)
                .width(Length::Fixed(34.0))
                .height(Length::Fixed(34.0))
                .style(move |_, status| {
                    let hovered = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if hovered {
                            stop_bg_hover
                        } else {
                            stop_bg
                        })),
                        text_color: text_strong,
                        border: Border {
                            radius: 17.0.into(),
                            ..Border::default()
                        },
                        ..button::Style::default()
                    }
                });
            right_actions = right_actions.push(stop_btn);
        } else if is_recording {
            let rec_btn = button(
                row![
                    Icon::MicOff.view(13.0, Color::WHITE),
                    text(match loc {
                        crate::i18n::Locale::Ko => format!("{}초", self.recording_seconds),
                        crate::i18n::Locale::En => format!("{}s", self.recording_seconds),
                        crate::i18n::Locale::Ja | crate::i18n::Locale::Zh => {
                            format!("{}秒", self.recording_seconds)
                        }
                    })
                    .size(12)
                    .font(font_medium())
                    .color(Color::WHITE),
                ]
                .spacing(5)
                .align_y(Alignment::Center),
            )
            .on_press(Message::ToggleVoiceRecording)
            .padding([6, 11])
            .style(move |_, _| button::Style {
                background: Some(Background::Color(danger)),
                text_color: Color::WHITE,
                border: Border {
                    radius: 16.0.into(),
                    ..Border::default()
                },
                ..button::Style::default()
            });
            right_actions = right_actions.push(rec_btn);
        } else {
            // 입력 중에도 마이크 버튼을 유지하고, 전송 가능할 때 우측에 연한 파스텔 전송 버튼을 함께 배치
            let mic_btn = button(container(Icon::Mic.view(18.5, text_primary)).center(Fill))
                .on_press(Message::ToggleVoiceRecording)
                .padding(0)
                .width(Length::Fixed(34.0))
                .height(Length::Fixed(34.0))
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 17.0));
            right_actions = right_actions.push(mic_btn);

            if can_send {
                let send_btn =
                    button(container(Icon::ArrowUp.view(16.5, text_strong)).center(Fill))
                        .on_press(Message::SendPrompt)
                        .padding(0)
                        .width(Length::Fixed(34.0))
                        .height(Length::Fixed(34.0))
                        .style(move |_, status| {
                            let hovered = matches!(status, button::Status::Hovered);
                            button::Style {
                                background: Some(Background::Color(if hovered {
                                    send_bg_hover
                                } else {
                                    send_bg
                                })),
                                text_color: text_strong,
                                border: Border {
                                    radius: 17.0.into(),
                                    ..Border::default()
                                },
                                ..button::Style::default()
                            }
                        });
                right_actions = right_actions.push(container(send_btn).id("composer-send"));
            }
        }

        let mut toolbar = row![attach_btn, screen_btn]
            .spacing(6)
            .align_y(Alignment::Center);

        if let Some(f_label) = feature_mode_label(self.selected_feature_mode) {
            let feature_chip = container(
                row![
                    Icon::Sparkle.view(13.0, accent),
                    text(t(loc, f_label))
                        .size(12.5)
                        .font(font_medium())
                        .color(accent),
                    button(container(Icon::Close.view(11.0, accent)).center(Fill))
                        .on_press(Message::ClearFeatureMode)
                        .padding(0)
                        .width(Length::Fixed(18.0))
                        .height(Length::Fixed(18.0))
                        .style(move |_, status| ghost_btn_style(status, bg_hover, accent, 9.0)),
                ]
                .spacing(5)
                .align_y(Alignment::Center),
            )
            .padding([4, 9])
            .style(move |_| container::Style {
                background: Some(Background::Color(accent_soft)),
                border: Border {
                    radius: 14.0.into(),
                    width: 1.0,
                    color: accent,
                },
                ..container::Style::default()
            });
            toolbar = toolbar.push(feature_chip);
        }

        if self.computer_use.attached {
            toolbar = toolbar.push(self.view_computer_use_chip());
        }

        // 태스크 모드이거나 에이전트(Monothread) 탭일 때 대상 기기 칩을 표시해 PC 연동을 확인·전환할 수 있게 한다.
        if self.composer_mode == ComposerMode::Task || self.active_conv_is_monothread {
            let selected_dev = self.selected_target_device();
            let (dev_label, dev_online) = if let Some(dev) = selected_dev {
                let is_local = !self.remote_status.device_id.is_empty()
                    && dev
                        .device_id
                        .eq_ignore_ascii_case(&self.remote_status.device_id);
                let online = if is_local {
                    self.remote_status.remote_enabled && self.remote_status.punctual_connected
                } else {
                    dev.remote_enabled
                };
                (truncate_single_line(&dev.device_name, 16), online)
            } else {
                (t(loc, "원격 PC 선택").to_string(), false)
            };
            let dot_color = if dev_online { success } else { text_muted };
            let dev_dot = container(space::horizontal())
                .width(Length::Fixed(7.0))
                .height(Length::Fixed(7.0))
                .style(move |_| container::Style {
                    background: Some(Background::Color(dot_color)),
                    border: Border {
                        radius: 4.0.into(),
                        ..Border::default()
                    },
                    ..container::Style::default()
                });
            let dev_chevron = if self.device_menu_open {
                Icon::ChevronUp.view(13.5, text_primary)
            } else {
                Icon::ChevronDown.view(13.5, text_primary)
            };
            let dev_open = self.device_menu_open;
            let device_btn = button(
                row![
                    dev_dot,
                    Icon::Laptop.view(14.5, text_primary),
                    text(dev_label)
                        .size(12.5)
                        .font(font_medium())
                        .color(text_primary),
                    dev_chevron,
                ]
                .spacing(6)
                .align_y(Alignment::Center),
            )
            .on_press(Message::ToggleDeviceMenu)
            .padding([6, 11])
            .style(move |_, status| {
                let hovered = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if dev_open || hovered {
                        bg_hover
                    } else {
                        bg_chip
                    })),
                    text_color: text_primary,
                    border: Border {
                        radius: 16.0.into(),
                        width: 1.0,
                        color: if dev_open { accent } else { border_subtle },
                    },
                    ..button::Style::default()
                }
            });
            toolbar = toolbar.push(device_btn);
        }

        // 폭이 모자라면 왼쪽 칩이 다음 줄로 내려간다. 한 줄에 두면 맨 끝의 보내기 버튼이 눌려 납작해진다.
        let toolbar = row![
            container(toolbar.wrap().vertical_spacing(6)).width(Fill),
            row![model_btn, right_actions]
                .spacing(6)
                .align_y(Alignment::Center),
        ]
        .spacing(6)
        .align_y(Alignment::End);

        card_col = card_col.push(toolbar);

        let shadow_alpha = if pal.is_dark { 0.34 } else { 0.065 };
        container(card_col)
            .padding(Padding {
                top: 15.0,
                right: 16.0,
                bottom: 12.0,
                left: 18.0,
            })
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_composer)),
                border: Border {
                    radius: 26.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                shadow: Shadow {
                    color: Color::from_rgba(0.0, 0.0, 0.0, shadow_alpha),
                    offset: Vector::new(0.0, 4.0),
                    blur_radius: 20.0,
                },
                ..container::Style::default()
            })
            .into()
    }

    pub(crate) fn wrap_section_page<'a>(
        &'a self,
        content: iced::widget::Column<'a, Message>,
    ) -> Element<'a, Message> {
        let scroll_fg = self.palette.text_primary;
        scrollable(
            container(
                content
                    .padding(Padding {
                        top: 8.0,
                        right: 28.0,
                        bottom: 28.0,
                        left: 28.0,
                    })
                    .max_width(CONTENT_MAX_WIDTH)
                    .width(Fill),
            )
            .center_x(Fill)
            .width(Fill),
        )
        .height(Fill)
        .width(Fill)
        .direction(scrollable::Direction::Vertical(
            scrollable::Scrollbar::default().width(5).scroller_width(5),
        ))
        .style(move |_, status| AppTheme::subtle_scrollable_style_with_fg(scroll_fg, status))
        .into()
    }

    fn view_message<'a>(
        &'a self,
        idx: usize,
        msg: &'a ChatMessage,
        is_last: bool,
    ) -> Element<'a, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_user = pal.bg_user_bubble;
        let bg_hover = pal.bg_hover;
        let bg_thought = pal.bg_thought;
        let bg_chip = pal.bg_chip;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;

        match msg.role {
            Role::User => {
                let mut col = column![].spacing(6).align_x(Alignment::End);

                if !msg.attachment_items.is_empty() {
                    let mut thumb_items: Vec<Element<'_, Message>> = Vec::new();
                    let mut chip_items: Vec<Element<'_, Message>> = Vec::new();
                    for att in &msg.attachment_items {
                        let key = markdown_view::turn_attachment_cache_key(&att.url);
                        if is_attachment_image(att)
                            && let Some(handle) = self.library_image_cache.get(&key)
                        {
                            let thumb_img = image(handle.clone())
                                .content_fit(ContentFit::Cover)
                                .width(Length::Fixed(88.0))
                                .height(Length::Fixed(88.0));
                            let thumb_card = container(thumb_img)
                                .clip(true)
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(bg_chip)),
                                    border: Border {
                                        radius: 12.0.into(),
                                        width: 1.0,
                                        color: border_subtle,
                                    },
                                    ..container::Style::default()
                                });
                            if !att.url.is_empty() {
                                thumb_items.push(
                                    button(thumb_card)
                                        .on_press(Message::OpenExternalUrl(att.url.clone()))
                                        .padding(0)
                                        .style(move |_, status| {
                                            ghost_btn_style(status, bg_hover, text_primary, 12.0)
                                        })
                                        .into(),
                                );
                            } else {
                                thumb_items.push(thumb_card.into());
                            }
                        } else {
                            let label = if !att.name.is_empty() {
                                att.name.as_str()
                            } else if is_attachment_image(att) {
                                t(loc, "이미지")
                            } else {
                                t(loc, "첨부 파일")
                            };
                            let icon = if is_attachment_image(att) {
                                Icon::Image.view(12.0, text_secondary)
                            } else {
                                Icon::AttachFile.view(12.0, text_secondary)
                            };
                            let chip = container(
                                row![icon, text(label).size(12).color(text_secondary)]
                                    .spacing(5)
                                    .align_y(Alignment::Center),
                            )
                            .padding([4, 10])
                            .style(move |_| container::Style {
                                background: Some(Background::Color(bg_chip)),
                                border: Border {
                                    radius: 12.0.into(),
                                    width: 1.0,
                                    color: border_subtle,
                                },
                                ..container::Style::default()
                            });
                            if !att.url.is_empty() {
                                chip_items.push(
                                    button(chip)
                                        .on_press(Message::OpenExternalUrl(att.url.clone()))
                                        .padding(0)
                                        .style(move |_, status| {
                                            ghost_btn_style(status, bg_hover, text_secondary, 12.0)
                                        })
                                        .into(),
                                );
                            } else {
                                chip_items.push(chip.into());
                            }
                        }
                    }
                    if !thumb_items.is_empty() {
                        for chunk in chunk_elements(thumb_items, 3) {
                            col = col.push(row(chunk).spacing(8));
                        }
                    }
                    if !chip_items.is_empty() {
                        for chunk in chunk_elements(chip_items, 3) {
                            col = col.push(row(chunk).spacing(6));
                        }
                    }
                } else if !msg.attachments.is_empty() {
                    let chips: Vec<Element<'_, Message>> = msg
                        .attachments
                        .iter()
                        .map(|name| {
                            container(
                                row![
                                    Icon::AttachFile.view(12.0, text_secondary),
                                    text(name).size(12).color(text_secondary),
                                ]
                                .spacing(5)
                                .align_y(Alignment::Center),
                            )
                            .padding([4, 10])
                            .style(move |_| container::Style {
                                background: Some(Background::Color(bg_chip)),
                                border: Border {
                                    radius: 12.0.into(),
                                    width: 1.0,
                                    color: border_subtle,
                                },
                                ..container::Style::default()
                            })
                            .into()
                        })
                        .collect();
                    for chunk in chunk_elements(chips, 3) {
                        col = col.push(row(chunk).spacing(6));
                    }
                }

                if !msg.raw_text.is_empty() {
                    let sel_color = Color::from_rgba(
                        pal.accent.r,
                        pal.accent.g,
                        pal.accent.b,
                        if pal.is_dark { 0.34 } else { 0.24 },
                    );
                    let bubble = container(
                        selectable_text(&msg.raw_text, self.text_selection.clone(), sel_color)
                            .size(15)
                            .line_height(text::LineHeight::Relative(1.58))
                            .color(text_primary)
                            .wrapping(text::Wrapping::WordOrGlyph),
                    )
                    .padding([12, 20])
                    .max_width(580.0)
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_user)),
                        border: Border {
                            radius: 22.0.into(),
                            ..Border::default()
                        },
                        ..container::Style::default()
                    });

                    col = col.push(bubble);
                }
                row![space::horizontal(), col].width(Fill).into()
            }
            Role::Model => {
                let is_streaming_here = self.is_streaming && is_last;
                let accent = pal.accent;
                let accent_soft = pal.accent_soft;
                let success = pal.success;
                let warning = pal.warning;
                let mut content = column![].spacing(10).width(Fill);

                if msg.is_scheduled_run {
                    let sched_text = if msg.scheduled_title.trim().is_empty() {
                        t(loc, "예약 실행됨").to_string()
                    } else {
                        format!(
                            "{} · {}",
                            t(loc, "예약 실행됨"),
                            msg.scheduled_title.trim()
                        )
                    };
                    let sched_banner = container(
                        row![
                            Icon::Clock.view(13.0, accent),
                            text(sched_text)
                                .size(12)
                                .font(font_medium())
                                .color(accent),
                        ]
                        .spacing(6)
                        .align_y(Alignment::Center),
                    )
                    .padding([5, 11])
                    .style(move |_| container::Style {
                        background: Some(Background::Color(accent_soft)),
                        border: Border {
                            radius: 12.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..container::Style::default()
                    });
                    content = content.push(sched_banner);
                }

                // 일반 완료 응답은 원본 앱처럼 군더더기 헤더 없이 본문부터 바로 시작하고,
                // 스트리밍 중·원격 기기 실행·사고 과정 토글이 있을 때만 상단 헤더를 표시한다.
                let show_header = is_streaming_here
                    || !msg.target_device_name.is_empty()
                    || !msg.thoughts.is_empty();
                if show_header {
                    let mut header = row![sparkle_color(17.0)]
                        .spacing(8)
                        .align_y(Alignment::Center);

                    if !msg.target_device_name.is_empty() {
                        header = header.push(
                            container(
                                row![
                                    Icon::Laptop.view(12.0, accent),
                                    text(&msg.target_device_name)
                                        .size(11.5)
                                        .font(font_medium())
                                        .color(accent),
                                ]
                                .spacing(4)
                                .align_y(Alignment::Center),
                            )
                            .padding([2, 8])
                            .style(move |_| container::Style {
                                background: Some(Background::Color(accent_soft)),
                                border: Border {
                                    radius: 10.0.into(),
                                    ..Border::default()
                                },
                                ..container::Style::default()
                            }),
                        );
                    }

                    if !msg.thoughts.is_empty() {
                        let is_thinking_live =
                            !msg.thoughts_expanded && is_streaming_here && msg.raw_text.is_empty();
                        let toggle_label = if msg.thoughts_expanded {
                            t(loc, "사고 과정 숨기기")
                        } else if is_thinking_live {
                            t(loc, "생각하는 중...")
                        } else {
                            t(loc, "사고 과정 표시")
                        };
                        let toggle_icon: Element<'_, Message> = if is_thinking_live {
                            crate::loading::spinner(pal, self.loading_phase, 4.0)
                        } else if msg.thoughts_expanded {
                            Icon::ChevronUp.view(14.0, text_secondary).into()
                        } else {
                            Icon::ChevronDown.view(14.0, text_secondary).into()
                        };
                        header = header.push(
                            button(
                                row![
                                    toggle_icon,
                                    text(toggle_label).size(12).color(text_secondary),
                                ]
                                .spacing(4)
                                .align_y(Alignment::Center),
                            )
                            .on_press(Message::ToggleMessageThoughts(idx))
                            .padding([4, 10])
                            .style(move |_, status| {
                                let hovered = matches!(status, button::Status::Hovered);
                                button::Style {
                                    background: Some(Background::Color(if hovered {
                                        bg_hover
                                    } else {
                                        bg_thought
                                    })),
                                    text_color: text_secondary,
                                    border: Border {
                                        radius: 12.0.into(),
                                        width: 1.0,
                                        color: border_subtle,
                                    },
                                    ..button::Style::default()
                                }
                            }),
                        );
                    }
                    content = content.push(header);
                }

                // 원격 PC·에이전트 도구 실행 및 진행 상태 카드
                // 완료된 일반 웹 검색(Google Search)은 원본 앱과 동일하게 도구 배지를 숨긴다.
                let live_tool_running =
                    is_streaming_here && !self.remote_status.current_tool.is_empty();
                let visible_tools: Vec<&crate::ipc::RemoteToolActivity> = if is_streaming_here {
                    msg.tool_activities.iter().collect()
                } else {
                    msg.tool_activities
                        .iter()
                        .filter(|act| !is_passive_web_search_activity(act))
                        .collect()
                };
                let show_status_text = !msg.status_text.is_empty()
                    && (is_streaming_here || !is_passive_web_search_status(&msg.status_text));
                let has_tools = live_tool_running || !visible_tools.is_empty() || show_status_text;
                if has_tools {
                    let blocked_count = visible_tools.iter().filter(|a| a.policy_blocked).count();
                    let has_policy_blocked = blocked_count > 0;
                    let warn_bg = Color::from_rgba(warning.r, warning.g, warning.b, 0.14);
                    let warn_border = Color::from_rgba(warning.r, warning.g, warning.b, 0.42);
                    let show_tools_expanded = msg.tools_expanded.unwrap_or(live_tool_running);
                    let summary_label: String = if !visible_tools.is_empty() {
                        let n = visible_tools.len();
                        match loc {
                            crate::i18n::Locale::Ko => {
                                if has_policy_blocked {
                                    format!("도구 {n}건 · 정책 차단 {blocked_count}건")
                                } else {
                                    format!("도구 {n}건 사용")
                                }
                            }
                            crate::i18n::Locale::En => {
                                if has_policy_blocked {
                                    format!(
                                        "Used {n} {} · {blocked_count} policy blocked",
                                        if n == 1 { "tool" } else { "tools" }
                                    )
                                } else if n == 1 {
                                    "Used 1 tool".into()
                                } else {
                                    format!("Used {n} tools")
                                }
                            }
                            crate::i18n::Locale::Ja => {
                                if has_policy_blocked {
                                    format!("ツール {n}件 · ポリシーブロック {blocked_count}件")
                                } else {
                                    format!("ツール {n}件を使用")
                                }
                            }
                            crate::i18n::Locale::Zh => {
                                if has_policy_blocked {
                                    format!("使用 {n} 个工具 · 策略拦截 {blocked_count} 个")
                                } else {
                                    format!("已使用 {n} 个工具")
                                }
                            }
                        }
                    } else if show_status_text {
                        truncate_single_line(msg.status_text.trim(), 52)
                    } else if live_tool_running {
                        truncate_single_line(self.remote_status.current_tool.trim(), 52)
                    } else {
                        t(loc, "도구 활동 표시").to_string()
                    };

                    if !show_tools_expanded {
                        let status_icon: Element<'_, Message> = if has_policy_blocked {
                            Icon::Flag.view(13.0, warning).into()
                        } else if live_tool_running {
                            container(space::horizontal())
                                .width(Length::Fixed(7.0))
                                .height(Length::Fixed(7.0))
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(accent)),
                                    border: Border {
                                        radius: 4.0.into(),
                                        ..Border::default()
                                    },
                                    ..container::Style::default()
                                })
                                .into()
                        } else {
                            Icon::Check.view(13.0, success).into()
                        };
                        let mut toggle_inner = row![
                            status_icon,
                            text(summary_label)
                                .size(12.0)
                                .font(font_medium())
                                .color(if has_policy_blocked {
                                    warning
                                } else {
                                    text_secondary
                                }),
                        ]
                        .spacing(6)
                        .align_y(Alignment::Center);
                        if has_policy_blocked {
                            toggle_inner = toggle_inner.push(
                                container(
                                    text(t(loc, "서버 정책으로 차단됨 · PC 미도착"))
                                        .size(11.0)
                                        .font(font_medium())
                                        .color(warning),
                                )
                                .padding([2, 7])
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(warn_bg)),
                                    border: Border {
                                        radius: 8.0.into(),
                                        width: 1.0,
                                        color: warn_border,
                                    },
                                    ..container::Style::default()
                                }),
                            );
                        }
                        toggle_inner = toggle_inner.push(Icon::ChevronDown.view(13.5, text_muted));
                        let toggle_row = button(toggle_inner)
                            .on_press(Message::ToggleMessageTools(idx))
                            .padding([5, 11])
                            .style(move |_, status| {
                                let hovered = matches!(status, button::Status::Hovered);
                                button::Style {
                                    background: Some(Background::Color(if hovered {
                                        bg_hover
                                    } else {
                                        bg_thought
                                    })),
                                    text_color: text_secondary,
                                    border: Border {
                                        radius: 11.0.into(),
                                        width: 1.0,
                                        color: if has_policy_blocked {
                                            warn_border
                                        } else {
                                            border_subtle
                                        },
                                    },
                                    ..button::Style::default()
                                }
                            });
                        content = content.push(toggle_row);
                        if has_policy_blocked {
                            content = content.push(
                                text(t(
                                    loc,
                                    "스크린샷 원문을 제외하거나 대상 파일 경로·내용을 명시해 다시 시도해 보세요.",
                                ))
                                .size(11.5)
                                .color(text_secondary)
                                .wrapping(text::Wrapping::WordOrGlyph),
                            );
                        }
                    } else {
                        let mut activity_col = column![].spacing(6).width(Fill);
                        let status_icon: Element<'_, Message> = if has_policy_blocked {
                            Icon::Flag.view(13.0, warning).into()
                        } else if live_tool_running {
                            container(space::horizontal())
                                .width(Length::Fixed(7.0))
                                .height(Length::Fixed(7.0))
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(accent)),
                                    border: Border {
                                        radius: 4.0.into(),
                                        ..Border::default()
                                    },
                                    ..container::Style::default()
                                })
                                .into()
                        } else {
                            Icon::Check.view(13.0, success).into()
                        };
                        let collapse_btn = button(
                            row![
                                status_icon,
                                text(summary_label)
                                    .size(12.0)
                                    .font(font_medium())
                                    .color(if has_policy_blocked {
                                        warning
                                    } else {
                                        text_secondary
                                    }),
                                space::horizontal(),
                                text(t(loc, "도구 활동 숨기기")).size(11.5).color(text_muted),
                                Icon::ChevronUp.view(13.5, text_muted),
                            ]
                            .spacing(6)
                            .align_y(Alignment::Center)
                            .width(Fill),
                        )
                        .on_press(Message::ToggleMessageTools(idx))
                        .padding([2, 4])
                        .width(Fill)
                        .style(move |_, status| {
                            ghost_btn_style(status, bg_hover, text_secondary, 8.0)
                        });
                        activity_col = activity_col.push(collapse_btn);
                        if live_tool_running {
                            let args_part = if !self.remote_status.current_tool_args.is_empty() {
                                format!(
                                    " ({})",
                                    truncate_single_line(&self.remote_status.current_tool_args, 46)
                                )
                            } else {
                                String::new()
                            };
                            activity_col = activity_col.push(
                                row![
                                    container(space::horizontal())
                                        .width(Length::Fixed(7.0))
                                        .height(Length::Fixed(7.0))
                                        .style(move |_| container::Style {
                                            background: Some(Background::Color(accent)),
                                            border: Border {
                                                radius: 4.0.into(),
                                                ..Border::default()
                                            },
                                            ..container::Style::default()
                                        }),
                                    text(match loc {
                                        crate::i18n::Locale::Ko => format!(
                                            "실행 중: {}{}",
                                            self.remote_status.current_tool, args_part
                                        ),
                                        crate::i18n::Locale::En => format!(
                                            "Running: {}{}",
                                            self.remote_status.current_tool, args_part
                                        ),
                                        crate::i18n::Locale::Ja => format!(
                                            "実行中: {}{}",
                                            self.remote_status.current_tool, args_part
                                        ),
                                        crate::i18n::Locale::Zh => format!(
                                            "运行中: {}{}",
                                            self.remote_status.current_tool, args_part
                                        ),
                                    })
                                    .size(12.5)
                                    .font(font_medium())
                                    .color(accent),
                                ]
                                .spacing(7)
                                .align_y(Alignment::Center),
                            );
                        }
                        for act in &visible_tools {
                            let title = if !act.name.is_empty() {
                                act.name.as_str()
                            } else if !act.tool_name.is_empty() {
                                act.tool_name.as_str()
                            } else {
                                t(loc, "원격 도구 실행")
                            };
                            let detail = if !act.explanation.is_empty() {
                                act.explanation.as_str()
                            } else if !act.summary.is_empty() {
                                act.summary.as_str()
                            } else {
                                act.action.as_str()
                            };
                            let mut act_row = row![
                                if act.policy_blocked {
                                    Icon::Flag.view(13.0, warning)
                                } else {
                                    Icon::Check.view(13.0, success)
                                },
                                text(title)
                                    .size(12.5)
                                    .font(font_medium())
                                    .color(if act.policy_blocked {
                                        warning
                                    } else {
                                        text_primary
                                    }),
                            ]
                            .spacing(6)
                            .align_y(Alignment::Center);
                            if act.policy_blocked {
                                act_row = act_row.push(
                                    container(
                                        text(t(loc, "서버 정책으로 차단됨 · PC 미도착"))
                                            .size(11.0)
                                            .font(font_medium())
                                            .color(warning),
                                    )
                                    .padding([2, 7])
                                    .style(move |_| container::Style {
                                        background: Some(Background::Color(warn_bg)),
                                        border: Border {
                                            radius: 8.0.into(),
                                            width: 1.0,
                                            color: warn_border,
                                        },
                                        ..container::Style::default()
                                    }),
                                );
                            }
                            if !detail.is_empty() {
                                act_row = act_row.push(
                                    text(truncate_single_line(detail, 58))
                                        .size(12.0)
                                        .color(text_secondary),
                                );
                            }
                            activity_col = activity_col.push(act_row);
                        }
                        if has_policy_blocked {
                            activity_col = activity_col.push(
                                text(t(
                                    loc,
                                    "스크린샷 원문을 제외하거나 대상 파일 경로·내용을 명시해 다시 시도해 보세요.",
                                ))
                                .size(11.5)
                                .color(text_secondary)
                                .wrapping(text::Wrapping::WordOrGlyph),
                            );
                        }
                        if show_status_text {
                            activity_col = activity_col.push(
                                text(msg.status_text.trim())
                                    .size(12.5)
                                    .color(text_secondary)
                                    .wrapping(text::Wrapping::WordOrGlyph),
                            );
                        }
                        let activity_card = container(activity_col)
                            .padding([10, 14])
                            .width(Fill)
                            .style(move |_| container::Style {
                                background: Some(Background::Color(bg_thought)),
                                border: Border {
                                    radius: 12.0.into(),
                                    width: 1.0,
                                    color: if has_policy_blocked {
                                        warn_border
                                    } else {
                                        border_subtle
                                    },
                                },
                                ..container::Style::default()
                            });
                        content = content.push(activity_card);
                    }
                }

                if !msg.subagents.is_empty() {
                    let bg_composer = pal.bg_composer;
                    let sub_count = msg.subagents.len();
                    let header_label = match loc {
                        crate::i18n::Locale::Ko => format!("서브에이전트 {sub_count}개"),
                        crate::i18n::Locale::En => format!("Subagents ({sub_count})"),
                        crate::i18n::Locale::Ja => format!("サブエージェント {sub_count}件"),
                        crate::i18n::Locale::Zh => format!("子智能体 ({sub_count})"),
                    };
                    let mut sub_section = column![
                        row![
                            subagent_status_icon(subagents_look(&msg.subagents), pal),
                            text(header_label)
                                .size(12.0)
                                .font(font_medium())
                                .color(text_secondary),
                        ]
                        .spacing(6)
                        .align_y(Alignment::Center),
                    ]
                    .spacing(6)
                    .width(Fill);

                    for (sub_idx, sub) in msg.subagents.iter().enumerate() {
                        let expanded = msg.expanded_subagents.contains(&sub_idx);
                        let sub_title = if !sub.title.is_empty() {
                            sub.title.as_str()
                        } else {
                            t(loc, "서브에이전트")
                        };
                        let look = sub.look();
                        let subtitle = subagent_subtitle(sub, look, loc);
                        let chevron = if expanded {
                            Icon::ChevronUp.view(14.0, text_muted)
                        } else {
                            Icon::ChevronDown.view(14.0, text_muted)
                        };
                        let mut title_col = column![
                            text(sub_title)
                                .size(12.5)
                                .font(font_medium())
                                .color(text_primary),
                        ]
                        .spacing(2)
                        .width(Fill);
                        if !subtitle.is_empty() {
                            title_col = title_col.push(
                                text(truncate_single_line(&subtitle, 72))
                                    .size(12.0)
                                    .color(text_secondary),
                            );
                        }
                        let card_header = button(
                            row![subagent_status_icon(look, pal), title_col, chevron]
                                .spacing(8)
                                .align_y(Alignment::Center)
                                .width(Fill),
                        )
                        .on_press(Message::ToggleSubagentCard(idx, sub_idx))
                        .padding([8, 12])
                        .width(Fill)
                        .style(move |_, status| {
                            ghost_btn_style(status, bg_hover, text_primary, 10.0)
                        });

                        let mut card_col = column![card_header].spacing(6).width(Fill);
                        if expanded {
                            let mut body = column![].spacing(6).width(Fill);
                            if !sub.thought_summary.is_empty() {
                                body = body.push(
                                    text(&sub.thought_summary)
                                        .size(12.0)
                                        .color(text_secondary)
                                        .wrapping(text::Wrapping::WordOrGlyph),
                                );
                            }
                            if !sub.tool_activities.is_empty() {
                                for act in &sub.tool_activities {
                                    let act_name = if !act.name.is_empty() {
                                        act.name.as_str()
                                    } else if !act.tool_name.is_empty() {
                                        act.tool_name.as_str()
                                    } else {
                                        t(loc, "원격 도구 실행")
                                    };
                                    let act_detail = if !act.explanation.is_empty() {
                                        act.explanation.as_str()
                                    } else if !act.summary.is_empty() {
                                        act.summary.as_str()
                                    } else {
                                        act.action.as_str()
                                    };
                                    let mut act_row = row![
                                        Icon::Check.view(12.0, success),
                                        text(act_name)
                                            .size(12.0)
                                            .font(font_medium())
                                            .color(text_primary),
                                    ]
                                    .spacing(6)
                                    .align_y(Alignment::Center);
                                    if !act_detail.is_empty() {
                                        act_row = act_row.push(
                                            text(truncate_single_line(act_detail, 58))
                                                .size(12.0)
                                                .color(text_secondary),
                                        );
                                    }
                                    body = body.push(act_row);
                                }
                            }
                            let body_text = subagent_body_text(sub, look);
                            if !body_text.is_empty() {
                                let body_color = if look == SubagentLook::Failed && sub.summary.is_empty() {
                                    pal.danger
                                } else {
                                    text_primary
                                };
                                body = body.push(
                                    text(body_text)
                                        .size(12.0)
                                        .color(body_color)
                                        .wrapping(text::Wrapping::WordOrGlyph),
                                );
                            }
                            card_col = card_col.push(
                                container(body)
                                    .padding(Padding {
                                        top: 0.0,
                                        right: 12.0,
                                        bottom: 10.0,
                                        left: 12.0,
                                    })
                                    .width(Fill),
                            );
                        }

                        let card = container(card_col).width(Fill).style(move |_| container::Style {
                            background: Some(Background::Color(bg_composer)),
                            border: Border {
                                radius: 12.0.into(),
                                width: 1.0,
                                color: border_subtle,
                            },
                            ..container::Style::default()
                        });
                        sub_section = sub_section.push(card);
                    }
                    content = content.push(sub_section);
                }

                if msg.thoughts_expanded && !msg.thoughts.is_empty() {
                    let sel_color = Color::from_rgba(
                        pal.accent.r,
                        pal.accent.g,
                        pal.accent.b,
                        if pal.is_dark { 0.34 } else { 0.24 },
                    );
                    let thought_box = container(
                        selectable_text(&msg.thoughts, self.text_selection.clone(), sel_color)
                            .size(13)
                            .line_height(text::LineHeight::Relative(1.58))
                            .color(text_secondary)
                            .wrapping(text::Wrapping::WordOrGlyph),
                    )
                    .padding([12, 16])
                    .width(Fill)
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_thought)),
                        border: Border {
                            radius: 12.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..container::Style::default()
                    });
                    content = content.push(thought_box);
                }

                let is_last_message = idx == self.messages.len().saturating_sub(1);
                let dock_ask_question = is_last_message
                    && !self.is_streaming
                    && msg.ask_question.as_ref().is_some_and(|prompt| {
                        !prompt.questions.is_empty() && !msg.ask_question_state.submitted
                    });
                let dock_awaiting_banner = is_last_message
                    && !self.is_streaming
                    && msg.awaiting_input
                    && msg.raw_text.trim().is_empty()
                    && msg.ask_question.is_none();
                let only_docked_prompt = (dock_ask_question || dock_awaiting_banner)
                    && msg.raw_text.is_empty()
                    && msg.generated_images.is_empty()
                    && msg.artifacts.is_empty()
                    && msg.follow_up.is_none()
                    && msg.elicitations.is_none()
                    && msg.thoughts.is_empty()
                    && !has_tools
                    && msg.collapsed_browsers.is_empty()
                    && msg.segment_breaks.is_empty()
                    && !msg.memory_saved
                    && !msg.aborted
                    && !msg.is_scheduled_run;

                let has_body = !msg.raw_text.is_empty()
                    || !msg.generated_images.is_empty()
                    || !msg.artifacts.is_empty()
                    || msg.follow_up.is_some()
                    || msg.elicitations.is_some()
                    || msg.ask_question.is_some()
                    || msg.awaiting_input;

                if !has_body && is_streaming_here {
                    let waiting_msg = if live_tool_running || !visible_tools.is_empty() {
                        t(loc, "원격 PC 실행 결과를 정리하는 중...")
                    } else {
                        t(loc, "생각하는 중...")
                    };
                    content = content.push(crate::loading::inline(
                        pal,
                        self.loading_phase,
                        waiting_msg,
                        14.0,
                        text_secondary,
                    ));
                } else if has_body {
                    let suppress_duplicate_markdown = msg.ask_question.is_some()
                        && msg.generated_images.is_empty()
                        && msg.artifacts.is_empty();
                    if !suppress_duplicate_markdown
                        && (!msg.raw_text.is_empty()
                            || !msg.generated_images.is_empty()
                            || !msg.artifacts.is_empty())
                    {
                        let md_view = markdown_view::view(
                            &msg.markdown,
                            self.palette.markdown_settings(),
                            &self.palette,
                            loc,
                            markdown_view::RenderContext {
                                message_idx: idx,
                                copy_target: markdown_view::CopyTarget::Message(idx),
                                generated_images: &msg.generated_images,
                                artifacts: &msg.artifacts,
                                artifact_metas: &msg.artifact_metas,
                                image_cache: &self.library_image_cache,
                                failed_images: &self.failed_image_keys,
                                inflight_images: &self.inflight_image_keys,
                                loading_phase: self.loading_phase,
                                text_selection: &self.text_selection,
                            },
                        );
                        content = content.push(md_view);
                    }

                    if let Some(fu) = &msg.follow_up {
                        let sel_color = Color::from_rgba(
                            pal.accent.r,
                            pal.accent.g,
                            pal.accent.b,
                            if pal.is_dark { 0.34 } else { 0.24 },
                        );
                        content = content.push(
                            container(
                                selectable_text(&fu.label, self.text_selection.clone(), sel_color)
                                    .size(15.0)
                                    .line_height(text::LineHeight::Relative(1.62))
                                    .color(text_primary)
                                    .wrapping(text::Wrapping::WordOrGlyph),
                            )
                            .padding(Padding {
                                top: 6.0,
                                right: 0.0,
                                bottom: 0.0,
                                left: 0.0,
                            }),
                        );
                        if !is_streaming_here {
                            let yes_btn = button(
                                row![
                                    Icon::CornerDownRight.view(14.0, text_secondary),
                                    text(t(loc, "예"))
                                        .size(13.5)
                                        .font(font_medium())
                                        .color(text_primary),
                                ]
                                .spacing(6)
                                .align_y(Alignment::Center),
                            )
                            .on_press(Message::SendFollowUp(idx))
                            .padding([8, 16])
                            .style(move |_, status| {
                                let hovered = matches!(status, button::Status::Hovered);
                                button::Style {
                                    background: Some(Background::Color(if hovered {
                                        bg_hover
                                    } else {
                                        bg_chip
                                    })),
                                    text_color: text_primary,
                                    border: Border {
                                        radius: 18.0.into(),
                                        ..Border::default()
                                    },
                                    ..button::Style::default()
                                }
                            });
                            content = content.push(
                                row![space::horizontal(), yes_btn]
                                    .width(Fill)
                                    .align_y(Alignment::Center),
                            );
                        }
                    }

                    // 후속 탐색 제안 카드 그룹 (<ElicitationsGroup>) — 원본 앱과 동일하게 본문/FollowUp 바로 아래에 배치
                    if !is_streaming_here
                        && let Some(group) = &msg.elicitations
                        && !group.items.is_empty()
                    {
                        let mut el_col = column![].spacing(12).width(Fill);
                        if !group.message.is_empty() {
                            el_col = el_col.push(
                                text(&group.message)
                                    .size(15.0)
                                    .line_height(text::LineHeight::Relative(1.5))
                                    .color(text_primary)
                                    .wrapping(text::Wrapping::WordOrGlyph),
                            );
                        }
                        for (chunk_idx, chunk) in group.items.chunks(3).enumerate() {
                            let base_idx = chunk_idx * 3;
                            let mut card_row = row![].spacing(12).width(Fill);
                            for (offset, item) in chunk.iter().enumerate() {
                                let item_idx = base_idx + offset;
                                let card_btn = button(
                                    column![
                                        text(&item.label)
                                            .size(13.5)
                                            .line_height(text::LineHeight::Relative(1.45))
                                            .font(font_medium())
                                            .color(text_primary)
                                            .wrapping(text::Wrapping::WordOrGlyph),
                                        space::vertical(),
                                        Icon::CornerDownRight.view(14.5, text_secondary),
                                    ]
                                    .width(Fill)
                                    .height(Fill),
                                )
                                .on_press(Message::SendElicitation(idx, item_idx))
                                .padding([14, 15])
                                .width(Length::FillPortion(1))
                                .height(Length::Fixed(104.0))
                                .style(move |_, status| {
                                    let hovered = matches!(status, button::Status::Hovered);
                                    button::Style {
                                        background: Some(Background::Color(if hovered {
                                            bg_hover
                                        } else {
                                            bg_chip
                                        })),
                                        text_color: text_primary,
                                        border: Border {
                                            radius: 16.0.into(),
                                            ..Border::default()
                                        },
                                        ..button::Style::default()
                                    }
                                });
                                card_row = card_row.push(card_btn);
                            }
                            if chunk.len() < 3 {
                                for _ in chunk.len()..3 {
                                    card_row = card_row.push(
                                        space::horizontal().width(Length::FillPortion(1)),
                                    );
                                }
                            }
                            el_col = el_col.push(card_row);
                        }
                        content = content.push(
                            container(el_col).padding(Padding {
                                top: 12.0,
                                right: 0.0,
                                bottom: 0.0,
                                left: 0.0,
                            }),
                        );
                    }

                    if !is_streaming_here
                        && let Some(prompt) = &msg.ask_question
                        && !prompt.questions.is_empty()
                        && (msg.ask_question_state.submitted
                            || idx != self.messages.len().saturating_sub(1))
                    {
                        let title = prompt
                            .title
                            .as_deref()
                            .map(str::trim)
                            .filter(|s| !s.is_empty());
                        let card_bg = bg_thought;
                        let card_border = border_subtle;
                        let mut card_col = column![].spacing(8).width(Fill);
                        let mut header = row![].spacing(8).align_y(Alignment::Center).width(Fill);
                        let mut has_header = false;
                        if let Some(title) = title {
                            header = header.push(
                                text(title)
                                    .size(12.5)
                                    .font(font_semibold())
                                    .color(text_secondary)
                                    .wrapping(text::Wrapping::WordOrGlyph),
                            );
                            has_header = true;
                        }
                        if msg.ask_question_state.submitted {
                            header = header.push(space::horizontal()).push(
                                container(
                                    row![
                                        Icon::Check.view(12.0, accent),
                                        text(t(loc, "답변 완료"))
                                            .size(11.5)
                                            .font(font_medium())
                                            .color(text_muted),
                                    ]
                                    .spacing(4)
                                    .align_y(Alignment::Center),
                                )
                                .padding([2, 8])
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(bg_chip)),
                                    border: Border {
                                        radius: 10.0.into(),
                                        width: 1.0,
                                        color: card_border,
                                    },
                                    ..container::Style::default()
                                }),
                            );
                            has_header = true;
                        }
                        if has_header {
                            card_col = card_col.push(header);
                        }

                        for (q_idx, q) in prompt.questions.iter().enumerate() {
                            let answer_text = msg
                                .ask_question_state
                                .answers
                                .get(q_idx)
                                .map(|answer| {
                                    let mut parts: Vec<String> = answer
                                        .selected_options
                                        .iter()
                                        .filter_map(|opt_idx| q.options.get(*opt_idx))
                                        .map(|opt| {
                                            if opt.value.is_empty() {
                                                opt.label.clone()
                                            } else {
                                                opt.value.clone()
                                            }
                                        })
                                        .collect();
                                    let custom = answer.custom_text.trim();
                                    if !custom.is_empty() {
                                        parts.push(custom.to_string());
                                    }
                                    parts.join(", ")
                                })
                                .unwrap_or_default();
                            let mut q_col = column![
                                text(&q.prompt)
                                    .size(13.0)
                                    .font(font_medium())
                                    .color(text_primary)
                                    .wrapping(text::Wrapping::WordOrGlyph),
                            ]
                            .spacing(3)
                            .width(Fill);
                            if answer_text.is_empty() {
                                let options_line = q
                                    .options
                                    .iter()
                                    .map(|opt| opt.label.as_str())
                                    .collect::<Vec<_>>()
                                    .join(" · ");
                                if !options_line.is_empty() {
                                    q_col = q_col.push(
                                        text(options_line)
                                            .size(12.0)
                                            .color(text_muted)
                                            .wrapping(text::Wrapping::WordOrGlyph),
                                    );
                                }
                            } else {
                                q_col = q_col.push(
                                    text(answer_text)
                                        .size(12.5)
                                        .color(text_secondary)
                                        .wrapping(text::Wrapping::WordOrGlyph),
                                );
                            }
                            card_col = card_col.push(q_col);
                        }

                        content = content.push(
                            container(card_col)
                                .padding([12, 14])
                                .width(Fill)
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(card_bg)),
                                    border: Border {
                                        radius: 14.0.into(),
                                        width: 1.0,
                                        color: card_border,
                                    },
                                    ..container::Style::default()
                                }),
                        );
                    }
                }

                if !msg.segment_breaks.is_empty() && !is_streaming_here {
                    content = content.push(
                        row![
                            container(space::horizontal())
                                .width(Fill)
                                .height(Length::Fixed(1.0))
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(border_subtle)),
                                    ..container::Style::default()
                                }),
                            text(t(loc, "응답 세그먼트 구분"))
                                .size(11.0)
                                .color(text_muted),
                            container(space::horizontal())
                                .width(Fill)
                                .height(Length::Fixed(1.0))
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(border_subtle)),
                                    ..container::Style::default()
                                }),
                        ]
                        .spacing(8)
                        .align_y(Alignment::Center)
                        .width(Fill),
                    );
                }

                if !msg.collapsed_browsers.is_empty() {
                    let browser_count = msg.collapsed_browsers.len();
                    let label = if browser_count == 1 {
                        t(loc, "브라우저 작업 요약").to_string()
                    } else {
                        format!("{} ({browser_count})", t(loc, "브라우저 작업 요약"))
                    };
                    content = content.push(
                        container(
                            row![
                                Icon::Research.view(13.0, accent),
                                text(label).size(12.0).font(font_medium()).color(text_secondary),
                            ]
                            .spacing(6)
                            .align_y(Alignment::Center),
                        )
                        .padding([5, 11])
                        .style(move |_| container::Style {
                            background: Some(Background::Color(bg_thought)),
                            border: Border {
                                radius: 10.0.into(),
                                width: 1.0,
                                color: border_subtle,
                            },
                            ..container::Style::default()
                        }),
                    );
                }

                if msg.memory_saved && !is_streaming_here {
                    content = content.push(
                        container(
                            row![
                                Icon::Sparkle.view(12.5, accent),
                                text(t(loc, "메모리에 저장됨"))
                                    .size(11.5)
                                    .font(font_medium())
                                    .color(accent),
                            ]
                            .spacing(5)
                            .align_y(Alignment::Center),
                        )
                        .padding([4, 10])
                        .style(move |_| container::Style {
                            background: Some(Background::Color(accent_soft)),
                            border: Border {
                                radius: 10.0.into(),
                                ..Border::default()
                            },
                            ..container::Style::default()
                        }),
                    );
                }

                if msg.aborted && !is_streaming_here {
                    let aborted_badge = container(
                        row![
                            Icon::Stop.view(12.5, warning),
                            text(t(loc, "응답 생성이 중단되었습니다"))
                                .size(12.0)
                                .font(font_medium())
                                .color(warning),
                        ]
                        .spacing(6)
                        .align_y(Alignment::Center),
                    )
                    .padding([5, 11])
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_thought)),
                        border: Border {
                            radius: 10.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..container::Style::default()
                    });
                    content = content.push(aborted_badge);
                }

                if !is_streaming_here && (has_body || msg.aborted) && !only_docked_prompt {
                    let fb = self.message_feedback.get(&idx).copied();
                    let up_active = fb == Some(true);
                    let down_active = fb == Some(false);
                    let mut actions = row![
                        button(
                            container(
                                Icon::ThumbsUp
                                    .view(14.5, if up_active { accent } else { text_secondary })
                            )
                            .center(Fill),
                        )
                        .on_press(Message::SendFeedback(idx, true))
                        .width(Length::Fixed(28.0))
                        .height(Length::Fixed(28.0))
                        .style(move |_, status| {
                            ghost_btn_style(
                                status,
                                bg_hover,
                                if up_active { accent } else { text_secondary },
                                14.0,
                            )
                        }),
                        button(
                            container(
                                Icon::ThumbsDown
                                    .view(14.5, if down_active { accent } else { text_secondary })
                            )
                            .center(Fill),
                        )
                        .on_press(Message::SendFeedback(idx, false))
                        .width(Length::Fixed(28.0))
                        .height(Length::Fixed(28.0))
                        .style(move |_, status| {
                            ghost_btn_style(
                                status,
                                bg_hover,
                                if down_active { accent } else { text_secondary },
                                14.0,
                            )
                        }),
                    ]
                    .spacing(4)
                    .align_y(Alignment::Center)
                    .width(Fill);

                    if !msg.raw_text.is_empty() {
                        actions = actions.push(
                            button(
                                row![
                                    Icon::Copy.view(13.0, text_secondary),
                                    text(t(loc, "복사")).size(12).color(text_secondary),
                                ]
                                .spacing(5)
                                .align_y(Alignment::Center),
                            )
                            .on_press(Message::CopyChatItem(idx))
                            .padding([4, 10])
                            .style(move |_, status| {
                                ghost_btn_style(status, bg_hover, text_secondary, 8.0)
                            }),
                        );
                    }

                    if let Some(cid) = &self.active_conv_id {
                        actions = actions.push(
                            button(
                                row![
                                    Icon::Share.view(13.0, text_secondary),
                                    text(t(loc, "공유")).size(12).color(text_secondary),
                                ]
                                .spacing(5)
                                .align_y(Alignment::Center),
                            )
                            .on_press(Message::ShareConversation(
                                cid.clone(),
                                self.active_title.clone(),
                            ))
                            .padding([4, 10])
                            .style(move |_, status| {
                                ghost_btn_style(status, bg_hover, text_secondary, 8.0)
                            }),
                        );
                        if !self.temporary_chat {
                            let is_branching = self.branching_msg_idx == Some(idx);
                            let branch_content: Element<'_, Message> = if is_branching {
                                crate::loading::inline_button(
                                    pal,
                                    self.loading_phase,
                                    t(loc, "분기 중..."),
                                    12.0,
                                    accent,
                                )
                            } else {
                                row![
                                    Icon::Branch.view(13.0, text_secondary),
                                    text(t(loc, "분기")).size(12).color(text_secondary),
                                ]
                                .spacing(5)
                                .align_y(Alignment::Center)
                                .into()
                            };
                            let mut branch_btn = button(branch_content)
                            .padding([4, 10])
                            .style(move |_, status| {
                                ghost_btn_style(
                                    status,
                                    bg_hover,
                                    if is_branching { accent } else { text_secondary },
                                    8.0,
                                )
                            });
                            if self.branching_msg_idx.is_none() {
                                branch_btn = branch_btn.on_press(Message::BranchConversation(idx));
                            }
                            actions = actions.push(branch_btn);
                        }
                    }

                    if is_last {
                        actions = actions.push(
                            button(
                                row![
                                    Icon::Refresh.view(13.0, text_secondary),
                                    text(t(loc, "다시 생성")).size(12).color(text_secondary),
                                ]
                                .spacing(5)
                                .align_y(Alignment::Center),
                            )
                            .on_press(Message::RegenerateLast)
                            .padding([4, 10])
                            .style(move |_, status| {
                                ghost_btn_style(status, bg_hover, text_secondary, 8.0)
                            }),
                        );
                    }

                    actions = actions.push(
                        button(
                            row![
                                Icon::MoreVert.view(13.0, text_secondary),
                                text(t(loc, "디버그 정보")).size(12).color(text_secondary),
                            ]
                            .spacing(4)
                            .align_y(Alignment::Center),
                        )
                        .on_press(Message::OpenDebugInfo(idx))
                        .padding([4, 9])
                        .style(move |_, status| {
                            ghost_btn_style(status, bg_hover, text_secondary, 8.0)
                        }),
                    );

                    let model_label = msg.display_model_label();
                    if !model_label.is_empty() {
                        actions = actions.push(space::horizontal()).push(
                            text(model_label)
                                .size(11.5)
                                .color(text_muted),
                        );
                    }
                    content = content.push(actions);
                }

                container(content).padding(4).width(Fill).into()
            }
        }
    }
}

/// 일반 백그라운드 웹 검색(Google Search) 완료 활동 여부 판별.
fn is_passive_web_search_activity(act: &crate::ipc::RemoteToolActivity) -> bool {
    !act.policy_blocked
        && act.action.is_empty()
        && (act.id.eq_ignore_ascii_case("google")
            || act.name.eq_ignore_ascii_case("google search"))
}

/// 일반 백그라운드 웹 검색 상태 문구 여부 판별.
fn is_passive_web_search_status(status: &str) -> bool {
    let s = status.trim();
    s.eq_ignore_ascii_case("searching the web")
        || s.eq_ignore_ascii_case("google search")
        || s == "웹 검색 중"
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn 도우미_카드는_어떻게_끝났는지_알려_준다() {
        use serde_json::json;
        let card = |v: serde_json::Value| -> SubagentActivity { serde_json::from_value(v).unwrap() };
        let running = card(json!({"conversation_id": "1"}));
        let done = card(json!({"conversation_id": "2", "completed": true, "summary": "끝", "status_text": "읽는 중"}));
        let stopped = card(json!({"conversation_id": "3", "completed": true, "outcome": "stopped", "status_text": "읽는 중"}));
        let failed = card(json!({"conversation_id": "4", "completed": true, "outcome": "failed", "status_text": "거절됨"}));
        let line = |sub: &SubagentActivity| subagent_subtitle(sub, sub.look(), Locale::Ko).into_owned();
        assert_eq!([&running, &done, &stopped, &failed].map(line), ["작업 중", "끝", "중지됨", "실패: 거절됨"]);

        assert_eq!(subagents_look(std::slice::from_ref(&done)), SubagentLook::Done);
        assert_eq!(subagents_look(&[done.clone(), stopped.clone()]), SubagentLook::Stopped);
        assert_eq!(subagents_look(&[stopped.clone(), failed.clone(), done.clone()]), SubagentLook::Failed);
        assert_eq!(subagents_look(&[failed, stopped, running, done]), SubagentLook::Running);
    }

    #[test]
    fn 도우미_카드_본문은_실패한_도구의_전체_사유를_보여_준다() {
        use serde_json::json;
        let card = |v: serde_json::Value| -> SubagentActivity { serde_json::from_value(v).unwrap() };
        let long = "가".repeat(90);
        let failed = card(json!({
            "conversation_id": "1",
            "completed": true,
            "outcome": "failed",
            "status_text": format!("  {long}  ")
        }));
        let done = card(json!({
            "conversation_id": "2",
            "completed": true,
            "summary": "끝",
            "status_text": "읽는 중"
        }));
        let stopped = card(json!({
            "conversation_id": "3",
            "completed": true,
            "outcome": "stopped",
            "status_text": "읽는 중"
        }));
        let running = card(json!({"conversation_id": "4", "status_text": "읽는 중"}));
        assert_eq!(subagent_body_text(&failed, failed.look()), long);
        assert_eq!(subagent_body_text(&done, done.look()), "끝");
        assert_eq!(subagent_body_text(&stopped, stopped.look()), "");
        assert_eq!(subagent_body_text(&running, running.look()), "");
    }
}
