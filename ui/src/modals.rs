use crate::i18n::{LanguagePref, Locale, pick, t};
use crate::icons::Icon;
use crate::ipc::{ConversationSummary, RegisteredDevice};
use crate::markdown_view;
use crate::selectable_text::{SelectableArea, selectable_text};
use crate::theme::{AppTheme, ThemeMode, font_medium, font_regular, font_semibold};
use crate::{
    App, CanvasPreviewState, Message, SEARCH_INPUT_ID, chunk_elements, format_reset_time,
    ghost_btn_style, is_html_artifact, truncate_single_line,
};
use iced::widget::{
    button, column, container, mouse_area, row, scrollable, space, stack, text, text_input,
};
use iced::{
    Alignment, Background, Border, Color, Element, Fill, Length, Padding, Shadow, Vector,
};

impl App {
    /// 검색 모달 (`Ctrl+K` / 사이드바 돋보기): 로컬 실시간 필터 + 서버 전문 검색(`SearchConversationHistory`).
    pub(crate) fn view_search_modal(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_popover = pal.bg_popover;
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

        let backdrop = mouse_area(
            container(space::horizontal())
                .width(Fill)
                .height(Fill)
                .style(|_| container::Style {
                    background: Some(Background::Color(Color::from_rgba(0.0, 0.0, 0.0, 0.28))),
                    ..container::Style::default()
                }),
        )
        .on_press(Message::CloseSearchModal);

        let search_in = text_input(
            t(loc, "대화 제목이나 본문 키워드 입력 후 Enter..."),
            &self.search_query,
        )
            .id(SEARCH_INPUT_ID)
            .on_input(Message::SearchQueryChanged)
            .on_submit(Message::SubmitServerSearch)
            .size(14.5)
            .padding([9, 10])
            .style(move |_, _| text_input::Style {
                background: Background::Color(Color::TRANSPARENT),
                border: Border::default(),
                icon: text_secondary,
                placeholder: text_muted,
                value: text_primary,
                selection: bg_active,
            });

        let search_btn_content: Element<'_, Message> = if self.search_loading {
            crate::loading::inline_button(
                pal,
                self.loading_phase,
                t(loc, "검색 중..."),
                12.5,
                accent,
            )
        } else {
            text(t(loc, "본문 검색"))
                .size(12.5)
                .font(font_medium())
                .color(accent)
                .into()
        };

        let top_bar = container(
            row![
                Icon::Search.view(17.0, text_secondary),
                search_in,
                button(search_btn_content)
                    .on_press(Message::SubmitServerSearch)
                    .padding([6, 11])
                    .style(move |_, status| ghost_btn_style(status, accent_soft, accent, 12.0)),
                button(container(Icon::Close.view(15.0, text_secondary)).center(Fill))
                    .on_press(Message::CloseSearchModal)
                    .padding(0)
                    .width(Length::Fixed(28.0))
                    .height(Length::Fixed(28.0))
                    .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 14.0)),
            ]
            .spacing(8)
            .align_y(Alignment::Center),
        )
        .padding([8, 12])
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_chip)),
            border: Border {
                radius: 14.0.into(),
                ..Border::default()
            },
            ..container::Style::default()
        });

        let mut results = column![].spacing(4);

        if self.search_loading && self.search_hits.is_empty() {
            results = results
                .push(
                    container(
                        text(t(loc, "서버 전체 본문 검색 결과"))
                            .size(11.5)
                            .font(font_semibold())
                            .color(accent),
                    )
                    .padding([6, 8]),
                )
                .push(crate::loading::search_hits(pal, self.loading_phase));
        } else if !self.search_hits.is_empty() {
            results = results.push(
                container(
                    text(t(loc, "서버 전체 본문 검색 결과"))
                        .size(11.5)
                        .font(font_semibold())
                        .color(accent),
                )
                .padding([6, 8]),
            );
            for hit in self.search_hits.iter().take(15) {
                let mut col = column![
                    text(if hit.title.is_empty() {
                        hit.conversation_id.as_str()
                    } else {
                        hit.title.as_str()
                    })
                    .size(13.5)
                    .font(font_medium())
                    .color(text_strong),
                ]
                .spacing(2);
                if !hit.snippet.is_empty() {
                    col = col.push(
                        text(truncate_single_line(&hit.snippet, 72))
                            .size(12)
                            .color(text_secondary),
                    );
                }
                results = results.push(
                    button(col)
                        .on_press(Message::SelectSearchHit(
                            hit.conversation_id.clone(),
                            hit.title.clone(),
                            hit.request_id.clone(),
                        ))
                        .width(Fill)
                        .padding([9, 12])
                        .style(move |_, status| {
                            ghost_btn_style(status, bg_hover, text_primary, 12.0)
                        }),
                );
            }
        }

        let q_lower = self.search_query.trim().to_lowercase();
        let local_matches: Vec<&ConversationSummary> = self
            .conversations
            .iter()
            .filter(|c| {
                q_lower.is_empty()
                    || c.title.to_lowercase().contains(&q_lower)
                    || c.conversation_id.to_lowercase().contains(&q_lower)
            })
            .take(15)
            .collect();

        results = results.push(
            container(
                text(if q_lower.is_empty() {
                    t(loc, "최근 대화")
                } else {
                    t(loc, "로컬 목록 일치 항목")
                })
                .size(11.5)
                .font(font_semibold())
                .color(text_muted),
            )
            .padding([6, 8]),
        );

        for c in local_matches {
            results = results.push(
                button(
                    row![
                        text(truncate_single_line(&c.title, 54))
                            .size(13.5)
                            .color(text_primary),
                        space::horizontal(),
                        if c.pinned {
                            Element::from(Icon::Pin.view(12.0, text_muted))
                        } else if c.is_agent_chat {
                            Element::from(text(t(loc, "태스크")).size(11).color(accent))
                        } else {
                            Element::from(space::horizontal().width(Length::Fixed(1.0)))
                        },
                    ]
                    .align_y(Alignment::Center),
                )
                .on_press(Message::SelectConversation(
                    c.conversation_id.clone(),
                    c.title.clone(),
                ))
                .width(Fill)
                .padding([8, 12])
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 12.0)),
            );
        }

        let scroll = scrollable(results)
            .height(Length::Fixed(380.0))
            .width(Fill)
            .direction(scrollable::Direction::Vertical(
                scrollable::Scrollbar::default().width(4).scroller_width(4),
            ))
            .style(move |_, status| AppTheme::subtle_scrollable_style_with_fg(text_primary, status));

        // 진행선은 입력창과 결과 사이 10px 틈의 가운데에 놓는다.
        let progress_line =
            crate::loading::top_bar_slot(pal, self.loading_phase, self.search_loading);
        let card_col = column![
            top_bar,
            container(progress_line).center_y(Length::Fixed(10.0)),
            scroll
        ];

        let card = container(card_col)
            .width(Length::Fixed(560.0))
            .padding(14)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_popover)),
                border: Border {
                    radius: 20.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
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

    /// Canvas 아티팩트 프리뷰 모달 (마크다운 문서는 리치 렌더링, 코드는 고정폭 프리뷰).
    pub(crate) fn view_canvas_preview_modal<'a>(
        &'a self,
        preview: &'a CanvasPreviewState,
    ) -> Element<'a, Message> {
        let msg_idx = preview.msg_idx;
        let art_idx = preview.art_idx;
        let art = &preview.artifact;
        let is_md_doc = preview.parsed_markdown.is_some();
        let loc = self.locale;
        let pal = &self.palette;
        let bg_popover = pal.bg_popover;
        let bg_canvas = pal.bg_canvas;
        let bg_code = pal.bg_code;
        let bg_chip = pal.bg_chip;
        let bg_hover = pal.bg_hover;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;

        let backdrop = mouse_area(
            container(space::horizontal())
                .width(Fill)
                .height(Fill)
                .style(|_| container::Style {
                    background: Some(Background::Color(Color::from_rgba(0.0, 0.0, 0.0, 0.35))),
                    ..container::Style::default()
                }),
        )
        .on_press(Message::CloseCanvasPreview);

        let title_str = if art.title.trim().is_empty() {
            t(loc, "Canvas 문서")
        } else {
            art.title.trim()
        };

        let mut header = row![
            Icon::Canvas.view(18.0, accent),
            text(title_str)
                .size(16)
                .font(font_semibold())
                .color(text_strong),
        ]
        .spacing(8)
        .align_y(Alignment::Center);

        let badge_label = if !art.language.is_empty() {
            art.language.to_uppercase()
        } else if is_md_doc {
            "MARKDOWN".to_string()
        } else {
            String::new()
        };
        if !badge_label.is_empty() {
            header = header.push(
                container(
                    text(badge_label)
                        .size(11)
                        .font(font_medium())
                        .color(text_secondary),
                )
                .padding([2, 8])
                .style(move |_| container::Style {
                    background: Some(Background::Color(bg_chip)),
                    border: Border {
                        radius: 8.0.into(),
                        ..Border::default()
                    },
                    ..container::Style::default()
                }),
            );
        }

        header = header.push(space::horizontal());

        header = header.push(
            button(text(t(loc, "채팅에서 보기")).size(12).color(text_secondary))
                .on_press(Message::ShowCanvasInChat)
                .padding([5, 10])
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 8.0)),
        );

        if is_md_doc {
            let toggle_label = if preview.show_raw {
                t(loc, "문서 보기")
            } else {
                t(loc, "원문 보기")
            };
            header = header.push(
                button(text(toggle_label).size(12).color(text_secondary))
                    .on_press(Message::ToggleCanvasRaw)
                    .padding([5, 10])
                    .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 8.0)),
            );
        }

        if !art.content.is_empty() {
            let copy_label = if is_md_doc {
                t(loc, "내용 복사")
            } else {
                t(loc, "코드 복사")
            };
            header = header.push(
                button(
                    row![
                        Icon::Copy.view(13.0, text_secondary),
                        text(copy_label).size(12).color(text_secondary),
                    ]
                    .spacing(5)
                    .align_y(Alignment::Center),
                )
                .on_press(Message::CopyCanvasPreview)
                .padding([5, 10])
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 8.0)),
            );
        }

        if is_html_artifact(art) && !art.content.is_empty() {
            header = header.push(
                button(
                    row![
                        Icon::Play.view(13.0, accent),
                        text(t(loc, "브라우저에서 실행"))
                            .size(12)
                            .font(font_medium())
                            .color(accent),
                    ]
                    .spacing(5)
                    .align_y(Alignment::Center),
                )
                .on_press(Message::RunCanvasHtml(msg_idx, art_idx))
                .padding([5, 10])
                .style(move |_, status| {
                    let hovered = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if hovered {
                            bg_hover
                        } else {
                            accent_soft
                        })),
                        text_color: accent,
                        border: Border {
                            radius: 8.0.into(),
                            ..Border::default()
                        },
                        ..button::Style::default()
                    }
                }),
            );
        } else if !art.url.is_empty() {
            header = header.push(
                button(
                    row![
                        Icon::Share.view(13.0, accent),
                        text(t(loc, "웹에서 열기"))
                            .size(12)
                            .font(font_medium())
                            .color(accent),
                    ]
                    .spacing(5)
                    .align_y(Alignment::Center),
                )
                .on_press(Message::OpenExternalUrl(art.url.clone()))
                .padding([5, 10])
                .style(move |_, status| ghost_btn_style(status, bg_hover, accent, 8.0)),
            );
        }

        header = header.push(
            button(container(Icon::Close.view(15.0, text_secondary)).center(Fill))
                .on_press(Message::CloseCanvasPreview)
                .padding(0)
                .width(Length::Fixed(30.0))
                .height(Length::Fixed(30.0))
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 15.0)),
        );

        let body: Element<'a, Message> = if let (false, Some(parsed)) =
            (preview.show_raw, preview.parsed_markdown.as_ref())
        {
            let rendered = markdown_view::view(
                parsed,
                self.palette.markdown_settings(),
                &self.palette,
                loc,
                markdown_view::RenderContext {
                    message_idx: msg_idx,
                    copy_target: markdown_view::CopyTarget::CanvasPreview,
                    generated_images: &[],
                    artifacts: &[],
                    artifact_metas: &[],
                    image_cache: &self.library_image_cache,
                    failed_images: &self.failed_image_keys,
                    inflight_images: &self.inflight_image_keys,
                    loading_phase: self.loading_phase,
                    text_selection: &self.canvas_selection,
                },
            );
            let scroll_fg = self.palette.text_primary;
            container(
                scrollable(SelectableArea::new(
                    container(rendered).padding([18, 22]).width(Fill),
                    self.canvas_selection.clone(),
                    Message::CopyText,
                ))
                    .width(Fill)
                    .height(Fill)
                    .direction(scrollable::Direction::Vertical(
                        scrollable::Scrollbar::default().width(6).scroller_width(6),
                    ))
                    .style(move |_, status| AppTheme::subtle_scrollable_style_with_fg(scroll_fg, status)),
            )
            .width(Fill)
            .height(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_canvas)),
                border: Border {
                    radius: 12.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                ..container::Style::default()
            })
            .into()
        } else {
            let text_code = self.palette.text_code;
            let sel_color = Color::from_rgba(
                accent.r,
                accent.g,
                accent.b,
                if pal.is_dark { 0.34 } else { 0.24 },
            );
            container(
                scrollable(SelectableArea::new(
                    container(
                        selectable_text(&art.content, self.canvas_selection.clone(), sel_color)
                            .size(12.5)
                            .font(iced::Font::MONOSPACE)
                            .line_height(text::LineHeight::Relative(1.52))
                            .color(text_code),
                    )
                    .padding([14, 16]),
                    self.canvas_selection.clone(),
                    Message::CopyText,
                ))
                .width(Fill)
                .height(Fill)
                .direction(scrollable::Direction::Both {
                    vertical: scrollable::Scrollbar::default().width(6).scroller_width(6),
                    horizontal: scrollable::Scrollbar::default().width(6).scroller_width(6),
                })
                .style(move |_, status| AppTheme::subtle_scrollable_style_with_fg(text_code, status)),
            )
            .width(Fill)
            .height(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_code)),
                border: Border {
                    radius: 12.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                ..container::Style::default()
            })
            .into()
        };

        let canvas_modal_height = (self.window_height - 170.0).clamp(240.0, 640.0);
        let modal_card = container(column![header, body].spacing(12).width(Fill).height(Fill))
            .padding(18)
            .max_width(880.0)
            .width(Fill)
            .height(Length::Fixed(canvas_modal_height))
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_popover)),
                border: Border {
                    radius: 18.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                shadow: Shadow {
                    color: Color::from_rgba(0.0, 0.0, 0.0, 0.25),
                    offset: Vector::new(0.0, 12.0),
                    blur_radius: 32.0,
                },
                ..container::Style::default()
            });

        // 카드의 빈 곳을 누르거나 거기서 끌기 시작해도 뒤 배경이 눌려 닫히지 않게 한다.
        let centered = container(iced::widget::opaque(modal_card))
            .padding(24)
            .center_x(Fill)
            .center_y(Fill)
            .width(Fill)
            .height(Fill);

        stack![backdrop, centered].width(Fill).height(Fill).into()
    }

    /// 설정 모달 (`⚙`): 계정 프로필 · 이 PC 원격 제어(ON/OFF·허용 폴더·MCP·실행 로그) · 등록 기기 · 단축키.
    pub(crate) fn view_settings_modal(&self) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_popover = pal.bg_popover;
        let bg_composer = pal.bg_composer;
        let bg_chip = pal.bg_chip;
        let bg_hover = pal.bg_hover;
        let bg_thought = pal.bg_thought;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let accent_fg = pal.accent_fg;
        let success = pal.success;
        let danger = pal.danger;

        let backdrop = mouse_area(
            container(space::horizontal())
                .width(Fill)
                .height(Fill)
                .style(|_| container::Style {
                    background: Some(Background::Color(Color::from_rgba(0.0, 0.0, 0.0, 0.28))),
                    ..container::Style::default()
                }),
        )
        .on_press(Message::CloseSettingsModal);

        let header = row![
            text(t(loc, "설정"))
                .size(18)
                .font(font_semibold())
                .color(text_strong),
            space::horizontal(),
            button(
                row![
                    Icon::Refresh.view(13.5, text_secondary),
                    text(t(loc, "동기화")).size(12).color(text_secondary),
                ]
                .spacing(5)
                .align_y(Alignment::Center),
            )
            .on_press(Message::RefreshAll)
            .padding([5, 10])
            .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 10.0)),
            button(container(Icon::Close.view(15.0, text_secondary)).center(Fill))
                .on_press(Message::CloseSettingsModal)
                .padding(0)
                .width(Length::Fixed(30.0))
                .height(Length::Fixed(30.0))
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 15.0)),
        ]
        .spacing(8)
        .align_y(Alignment::Center);

        let profile_card = container(
            row![
                column![
                    row![
                        text(if self.profile.name.is_empty() {
                            t(loc, "Google 계정")
                        } else {
                            self.profile.name.as_str()
                        })
                        .size(15)
                        .font(font_semibold())
                        .color(text_strong),
                        if !self.profile.tier.is_empty() {
                            Element::from(
                                container(
                                    text(&self.profile.tier)
                                        .size(11)
                                        .font(font_medium())
                                        .color(accent),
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
                            )
                        } else {
                            Element::from(space::horizontal().width(Length::Fixed(1.0)))
                        },
                    ]
                    .spacing(8)
                    .align_y(Alignment::Center),
                    text(&self.profile.email).size(12.5).color(text_secondary),
                    // 수동 모드의 테마 이름("다크 (수동)")은 이미 모드를 담고 있어 모드를 덧붙이지 않는다.
                    text(if self.theme_mode == ThemeMode::System {
                        format!(
                            "{}: {} ({})",
                            t(loc, "테마"),
                            self.palette.display_name(loc),
                            self.theme_mode.label_for(loc)
                        )
                    } else {
                        format!("{}: {}", t(loc, "테마"), self.palette.display_name(loc))
                    })
                    .size(12)
                    .color(text_muted),
                ]
                .spacing(4),
            ]
            .align_y(Alignment::Center),
        )
        .padding(14)
        .width(Fill)
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_chip)),
            border: Border {
                radius: 14.0.into(),
                ..Border::default()
            },
            ..container::Style::default()
        });

        // 환경설정 카드 (테마 수동/자동 전환 + 언어 + 개인 인텔리전스)
        let theme_seg = |m: ThemeMode| {
            let active = self.theme_mode == m;
            button(
                text(m.label_for(loc))
                    .size(12)
                    .font(if active { font_medium() } else { font_regular() })
                    .color(if active { accent } else { text_primary }),
            )
            .on_press(Message::SetThemeMode(m))
            .padding([5, 11])
            .style(move |_, status| {
                let hovered = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if active {
                        accent_soft
                    } else if hovered {
                        bg_hover
                    } else {
                        bg_composer
                    })),
                    text_color: if active { accent } else { text_primary },
                    border: Border {
                        radius: 10.0.into(),
                        width: 1.0,
                        color: if active { accent } else { border_subtle },
                    },
                    ..button::Style::default()
                }
            })
        };

        let lang_seg = |pref: LanguagePref| {
            let active = self.language_pref == pref;
            button(
                text(pref.label(loc))
                    .size(12)
                    .font(if active { font_medium() } else { font_regular() })
                    .color(if active { accent } else { text_primary }),
            )
            .on_press(Message::SetLanguagePref(pref))
            .padding([5, 9])
            .style(move |_, status| {
                let hovered = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if active {
                        accent_soft
                    } else if hovered {
                        bg_hover
                    } else {
                        bg_composer
                    })),
                    text_color: if active { accent } else { text_primary },
                    border: Border {
                        radius: 10.0.into(),
                        width: 1.0,
                        color: if active { accent } else { border_subtle },
                    },
                    ..button::Style::default()
                }
            })
        };

        let on_off_btn = |on: bool, msg: Message| {
            button(
                text(if on { t(loc, "켜짐") } else { t(loc, "꺼짐") })
                    .size(12)
                    .font(font_medium())
                    .color(if on { accent } else { text_secondary }),
            )
            .on_press(msg)
            .padding([4, 12])
            .style(move |_, status| {
                let hovered = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if on {
                        accent_soft
                    } else if hovered {
                        bg_hover
                    } else {
                        bg_composer
                    })),
                    text_color: if on { accent } else { text_secondary },
                    border: Border {
                        radius: 10.0.into(),
                        width: 1.0,
                        color: if on { accent } else { border_subtle },
                    },
                    ..button::Style::default()
                }
            })
        };
        let pi_btn = on_off_btn(
            self.personal_intelligence,
            Message::TogglePersonalIntelligence,
        );
        let tray_btn = on_off_btn(self.close_to_tray, Message::ToggleCloseToTray);
        let task_btn = on_off_btn(self.start_in_task_mode, Message::ToggleStartInTaskMode);

        let prefs_card = container(
            column![
                row![
                    text(t(loc, "화면 테마"))
                        .size(13)
                        .font(font_medium())
                        .color(text_strong),
                    space::horizontal(),
                    row![
                        theme_seg(ThemeMode::System),
                        theme_seg(ThemeMode::Light),
                        theme_seg(ThemeMode::Dark),
                    ]
                    .spacing(5),
                ]
                .align_y(Alignment::Center),
                row![
                    text(t(loc, "언어"))
                        .size(13)
                        .font(font_medium())
                        .color(text_strong),
                    space::horizontal(),
                    LanguagePref::ALL
                        .into_iter()
                        .fold(row![].spacing(4), |r, pref| r.push(lang_seg(pref))),
                ]
                .align_y(Alignment::Center),
                row![
                    column![
                        text(t(loc, "창 닫기 시 트레이로 최소화"))
                            .size(13)
                            .font(font_medium())
                            .color(text_strong),
                        text(t(
                            loc,
                            "창을 닫아도 시스템 트레이에서 백그라운드로 유지합니다.",
                        ))
                            .size(11.5)
                            .color(text_muted),
                    ]
                    .spacing(2),
                    space::horizontal(),
                    tray_btn,
                ]
                .align_y(Alignment::Center),
                row![
                    column![
                        text(t(loc, "태스크 모드로 시작"))
                            .size(13)
                            .font(font_medium())
                            .color(text_strong),
                        text(t(
                            loc,
                            "앱을 켜거나 새 채팅을 열 때 태스크 모드로 시작합니다.",
                        ))
                            .size(11.5)
                            .color(text_muted),
                    ]
                    .spacing(2),
                    space::horizontal(),
                    task_btn,
                ]
                .align_y(Alignment::Center),
                row![
                    column![
                        text(t(loc, "개인 인텔리전스 (Labs)"))
                            .size(13)
                            .font(font_medium())
                            .color(text_strong),
                        text(t(
                            loc,
                            "내 활동과 워크스페이스 컨텍스트를 답변에 자동 반영합니다.",
                        ))
                            .size(11.5)
                            .color(text_muted),
                    ]
                    .spacing(2),
                    space::horizontal(),
                    pi_btn,
                ]
                .align_y(Alignment::Center),
                row![
                    row![
                        Icon::Gem.view(15.0, accent),
                        column![
                            text("Gems")
                                .size(13)
                                .font(font_medium())
                                .color(text_strong),
                            text(t(
                                loc,
                                "Gems가 스킬로 전환되는 동안 여기에서 Gems를 확인할 수 있습니다.",
                            ))
                            .size(11.5)
                            .color(text_muted),
                        ]
                        .spacing(2),
                    ]
                    .spacing(8)
                    .align_y(Alignment::Center)
                    .width(Fill),
                    button(
                        text(pick(loc, "열기", "Open", "開く", "打开"))
                            .size(12)
                            .font(font_medium())
                            .color(accent),
                    )
                    .on_press(Message::OpenGemsFromSettings)
                    .padding([4, 12])
                    .style(move |_, status| {
                        let hovered = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if hovered {
                                bg_hover
                            } else {
                                accent_soft
                            })),
                            text_color: accent,
                            border: Border {
                                radius: 10.0.into(),
                                width: 1.0,
                                color: accent,
                            },
                            ..button::Style::default()
                        }
                    }),
                ]
                .spacing(10)
                .align_y(Alignment::Center),
            ]
            .spacing(10),
        )
        .padding(14)
        .width(Fill)
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_chip)),
            border: Border {
                radius: 14.0.into(),
                ..Border::default()
            },
            ..container::Style::default()
        });

        // 사용량 한도 카드 (원본 설정 화면 핵심 섹션)
        let mut usage_col = column![
            row![
                text(t(loc, "사용량 한도"))
                    .size(13)
                    .font(font_semibold())
                    .color(text_strong),
                space::horizontal(),
                text(if self.profile.tier.is_empty() {
                    "Gemini"
                } else {
                    self.profile.tier.as_str()
                })
                .size(11.5)
                .color(accent),
            ]
            .align_y(Alignment::Center),
        ]
        .spacing(8);

        if let Some(u) = &self.usage_info {
            if u.buckets.is_empty() {
                usage_col = usage_col.push(
                    text(t(loc, "현재 표시할 사용량 한도 버킷이 없습니다."))
                        .size(12)
                        .color(text_muted),
                );
            } else {
                for b in &u.buckets {
                    let ratio = b.used_ratio.clamp(0.0, 1.0);
                    let pct = (ratio * 100.0).round() as i32;
                    let fill_portion = ((ratio * 100.0).round() as u16).max(if ratio > 0.0 { 2 } else { 0 });
                    let empty_portion = 100u16.saturating_sub(fill_portion);
                    let reset_label = format_reset_time(b.reset_at_unix, loc);
                    let bar_color = if ratio >= 0.85 { danger } else { accent };
                    let mut bar_row = row![].width(Fill).height(Length::Fixed(6.0));
                    if fill_portion > 0 {
                        bar_row = bar_row.push(
                            container(space::horizontal())
                                .width(Length::FillPortion(fill_portion))
                                .height(Fill)
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(bar_color)),
                                    border: Border {
                                        radius: 3.0.into(),
                                        ..Border::default()
                                    },
                                    ..container::Style::default()
                                }),
                        );
                    }
                    if empty_portion > 0 {
                        bar_row = bar_row.push(
                            container(space::horizontal())
                                .width(Length::FillPortion(empty_portion))
                                .height(Fill),
                        );
                    }
                    let bar_track = container(bar_row)
                        .width(Fill)
                        .height(Length::Fixed(6.0))
                        .style(move |_| container::Style {
                            background: Some(Background::Color(bg_composer)),
                            border: Border {
                                radius: 3.0.into(),
                                ..Border::default()
                            },
                            ..container::Style::default()
                        });
                    let bucket_label: &str = match loc {
                        Locale::Ko => b.label.as_str(),
                        Locale::En => match b.label.trim() {
                            "주간 한도" => "Weekly limit",
                            "현재 사용량" => "Current usage",
                            "사용량 한도" => "Usage limit",
                            other => other,
                        },
                        Locale::Ja => match b.label.trim() {
                            "주간 한도" => "週間上限",
                            "현재 사용량" => "現在の使用量",
                            "사용량 한도" => "使用量上限",
                            other => other,
                        },
                        Locale::Zh => match b.label.trim() {
                            "주간 한도" => "每周限额",
                            "현재 사용량" => "当前使用量",
                            "사용량 한도" => "使用限额",
                            other => other,
                        },
                    };
                    usage_col = usage_col.push(
                        column![
                            row![
                                text(bucket_label)
                                    .size(12.5)
                                    .font(font_medium())
                                    .color(text_primary),
                                space::horizontal(),
                                text(match loc {
                                    Locale::Ko => format!("{pct}% 사용"),
                                    Locale::En => format!("{pct}% used"),
                                    Locale::Ja => format!("{pct}% 使用"),
                                    Locale::Zh => format!("已使用 {pct}%"),
                                })
                                    .size(11.5)
                                    .color(text_secondary),
                            ]
                            .align_y(Alignment::Center),
                            bar_track,
                            text(reset_label).size(11).color(text_muted),
                        ]
                        .spacing(4),
                    );
                }
            }
            if !u.notice_text.is_empty() {
                usage_col = usage_col.push(
                    text(&u.notice_text)
                        .size(11.5)
                        .color(text_muted)
                        .wrapping(text::Wrapping::WordOrGlyph),
                );
            }
        } else if self.usage_loading {
            usage_col = usage_col.push(crate::loading::usage_card_compact(pal, self.loading_phase));
        } else {
            usage_col = usage_col.push(
                text(t(loc, "사용량 한도 정보를 불러올 수 없습니다."))
                    .size(12)
                    .color(text_muted),
            );
        }

        if let Some(q) = &self.quota_info {
            let has_items = !q.quotas.is_empty() || !q.best_bard_mode_for_next_turn.is_empty();
            if has_items {
                let mut q_header = row![
                    text(t(loc, "실시간 쿼터"))
                        .size(12)
                        .font(font_semibold())
                        .color(text_strong),
                    space::horizontal(),
                ]
                .spacing(8)
                .align_y(Alignment::Center);
                if !q.best_bard_mode_for_next_turn.is_empty() {
                    q_header = q_header.push(
                        container(
                            text(format!(
                                "{}: {}",
                                t(loc, "다음 턴 권장 모드"),
                                q.best_bard_mode_for_next_turn
                            ))
                            .size(10.5)
                            .font(font_medium())
                            .color(accent),
                        )
                        .padding([2, 8])
                        .style(move |_| container::Style {
                            background: Some(Background::Color(accent_soft)),
                            border: Border {
                                radius: 8.0.into(),
                                ..Border::default()
                            },
                            ..container::Style::default()
                        }),
                    );
                }
                usage_col = usage_col.push(
                    container(space::horizontal())
                        .width(Fill)
                        .height(Length::Fixed(1.0))
                        .style(move |_| container::Style {
                            background: Some(Background::Color(border_subtle)),
                            ..container::Style::default()
                        }),
                );
                usage_col = usage_col.push(q_header);

                for (qi_idx, item) in q.quotas.iter().enumerate() {
                    let rem_ratio = if item.max_quota > 0.0 {
                        (item.available_quota / item.max_quota).clamp(0.0, 1.0)
                    } else {
                        (1.0 - (item.percentage.clamp(0, 100) as f32 / 100.0)).clamp(0.0, 1.0)
                    };
                    let rem_pct = (rem_ratio * 100.0).round() as i32;
                    let fill_portion = ((rem_ratio * 100.0).round() as u16)
                        .max(if rem_ratio > 0.0 { 2 } else { 0 });
                    let empty_portion = 100u16.saturating_sub(fill_portion);
                    let bar_color = if rem_ratio <= 0.15 { danger } else { success };

                    let mut bar_row = row![].width(Fill).height(Length::Fixed(6.0));
                    if fill_portion > 0 {
                        bar_row = bar_row.push(
                            container(space::horizontal())
                                .width(Length::FillPortion(fill_portion))
                                .height(Fill)
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(bar_color)),
                                    border: Border {
                                        radius: 3.0.into(),
                                        ..Border::default()
                                    },
                                    ..container::Style::default()
                                }),
                        );
                    }
                    if empty_portion > 0 {
                        bar_row = bar_row.push(
                            container(space::horizontal())
                                .width(Length::FillPortion(empty_portion))
                                .height(Fill),
                        );
                    }
                    let bar_track = container(bar_row)
                        .width(Fill)
                        .height(Length::Fixed(6.0))
                        .style(move |_| container::Style {
                            background: Some(Background::Color(bg_composer)),
                            border: Border {
                                radius: 3.0.into(),
                                ..Border::default()
                            },
                            ..container::Style::default()
                        });

                    let title_label = if !item.subtitle_text.is_empty() {
                        item.subtitle_text.clone()
                    } else if q.quotas.len() == 1 {
                        t(loc, "잔여").to_string()
                    } else {
                        format!("{} #{}", t(loc, "잔여"), qi_idx + 1)
                    };
                    let value_label = if item.max_quota > 0.0 {
                        format!(
                            "{:.0} / {:.0} ({rem_pct}%)",
                            item.available_quota.max(0.0),
                            item.max_quota
                        )
                    } else {
                        format!("{rem_pct}%")
                    };
                    let mut item_col = column![
                        row![
                            text(title_label)
                                .size(12)
                                .font(font_medium())
                                .color(text_primary),
                            space::horizontal(),
                            text(value_label).size(11.5).color(text_secondary),
                        ]
                        .align_y(Alignment::Center),
                        bar_track,
                    ]
                    .spacing(4);
                    if item.next_refill_at_unix > 0 {
                        item_col = item_col.push(
                            text(format_reset_time(item.next_refill_at_unix, loc))
                                .size(11)
                                .color(text_muted),
                        );
                    }
                    if !item.banner_text.is_empty() {
                        item_col = item_col.push(
                            text(&item.banner_text)
                                .size(11)
                                .color(text_secondary)
                                .wrapping(text::Wrapping::WordOrGlyph),
                        );
                    }
                    usage_col = usage_col.push(item_col);
                }
            }
        }

        let usage_card = container(usage_col)
            .padding(14)
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_chip)),
                border: Border {
                    radius: 14.0.into(),
                    ..Border::default()
                },
                ..container::Style::default()
            });

        // 이 PC 원격 제어 카드
        let rs = &self.remote_status;
        let local_name = if !rs.device_name.is_empty() {
            rs.device_name.as_str()
        } else {
            self.daemon_label.as_str()
        };
        let (badge_dot, badge_text) = if !rs.current_tool.is_empty() {
            (
                accent,
                match loc {
                    Locale::Ko => format!("실행 중: {}", rs.current_tool),
                    Locale::En => format!("Running: {}", rs.current_tool),
                    Locale::Ja => format!("実行中: {}", rs.current_tool),
                    Locale::Zh => format!("运行中: {}", rs.current_tool),
                },
            )
        } else if rs.remote_enabled && rs.punctual_connected {
            (success, t(loc, "원격 연결됨").to_string())
        } else if rs.remote_enabled {
            (text_muted, t(loc, "원격 대기").to_string())
        } else {
            (text_muted, t(loc, "원격 꺼짐").to_string())
        };

        let status_badge = container(
            row![
                container(space::horizontal())
                    .width(Length::Fixed(7.0))
                    .height(Length::Fixed(7.0))
                    .style(move |_| container::Style {
                        background: Some(Background::Color(badge_dot)),
                        border: Border {
                            radius: 4.0.into(),
                            ..Border::default()
                        },
                        ..container::Style::default()
                    }),
                text(badge_text)
                    .size(11.5)
                    .font(font_medium())
                    .color(badge_dot),
            ]
            .spacing(5)
            .align_y(Alignment::Center),
        )
        .padding([3, 9])
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_composer)),
            border: Border {
                radius: 10.0.into(),
                width: 1.0,
                color: border_subtle,
            },
            ..container::Style::default()
        });

        let is_enabled = rs.remote_enabled;
        let toggle_fg = if is_enabled { text_primary } else { accent_fg };
        let toggle_content: Element<'_, Message> = if self.remote_busy {
            crate::loading::inline_button(
                pal,
                self.loading_phase,
                t(loc, "처리 중..."),
                12.5,
                toggle_fg,
            )
        } else {
            let toggle_label = if is_enabled {
                t(loc, "원격 제어 끄기")
            } else {
                t(loc, "원격 제어 켜기")
            };
            text(toggle_label)
                .size(12.5)
                .font(font_medium())
                .color(toggle_fg)
                .into()
        };
        let toggle_btn = button(toggle_content)
        .on_press_maybe((!self.remote_busy).then_some(Message::ToggleRemoteEnabled))
        .padding([6, 12])
        .style(move |_, status| {
            let hovered = matches!(status, button::Status::Hovered);
            button::Style {
                background: Some(Background::Color(if is_enabled {
                    if hovered { bg_hover } else { bg_composer }
                } else if hovered {
                    Color::from_rgba(accent.r, accent.g, accent.b, 0.88)
                } else {
                    accent
                })),
                text_color: if is_enabled { text_primary } else { accent_fg },
                border: Border {
                    radius: 10.0.into(),
                    width: if is_enabled { 1.0 } else { 0.0 },
                    color: border_subtle,
                },
                ..button::Style::default()
            }
        });

        let sync_btn = button(
            row![
                Icon::Refresh.view(13.0, text_primary),
                text(t(loc, "지금 재등록")).size(12.5).color(text_primary),
            ]
            .spacing(5)
            .align_y(Alignment::Center),
        )
        .on_press_maybe((!self.remote_busy).then_some(Message::SyncRemoteRegistration))
        .padding([6, 12])
        .style(move |_, status| {
            let hovered = matches!(status, button::Status::Hovered);
            button::Style {
                background: Some(Background::Color(if hovered {
                    bg_hover
                } else {
                    bg_composer
                })),
                text_color: text_primary,
                border: Border {
                    radius: 10.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                ..button::Style::default()
            }
        });

        let remote_summary = match loc {
            Locale::Ko => format!(
                "등록 도구 {}개 · 활성 세션 {}개 · Punctual {}",
                rs.tool_count,
                rs.active_sessions.len(),
                if rs.punctual_connected {
                    "연결됨"
                } else {
                    "미연결"
                }
            ),
            Locale::En => format!(
                "{} tools · {} active sessions · Punctual {}",
                rs.tool_count,
                rs.active_sessions.len(),
                if rs.punctual_connected {
                    "connected"
                } else {
                    "disconnected"
                }
            ),
            Locale::Ja => format!(
                "登録ツール {}件 · アクティブセッション {}件 · Punctual {}",
                rs.tool_count,
                rs.active_sessions.len(),
                if rs.punctual_connected {
                    "接続済み"
                } else {
                    "未接続"
                }
            ),
            Locale::Zh => format!(
                "已注册工具 {} 个 · 活跃会话 {} 个 · Punctual {}",
                rs.tool_count,
                rs.active_sessions.len(),
                if rs.punctual_connected {
                    "已连接"
                } else {
                    "未连接"
                }
            ),
        };

        let mut local_col = column![
            row![
                Icon::Laptop.view(16.0, text_strong),
                text(local_name)
                    .size(14.5)
                    .font(font_semibold())
                    .color(text_strong),
                space::horizontal(),
                status_badge,
            ]
            .spacing(8)
            .align_y(Alignment::Center),
            text(remote_summary).size(12).color(text_secondary),
            row![toggle_btn, sync_btn]
                .spacing(8)
                .align_y(Alignment::Center),
        ]
        .spacing(8);

        // 허용 폴더 관리
        let mut folders_col = column![
            row![
                text(t(loc, "허용 폴더"))
                    .size(12.5)
                    .font(font_semibold())
                    .color(text_strong),
                space::horizontal(),
                button(
                    row![
                        Icon::Plus.view(13.0, accent),
                        text(t(loc, "폴더 선택"))
                            .size(12)
                            .font(font_medium())
                            .color(accent),
                    ]
                    .spacing(4)
                    .align_y(Alignment::Center),
                )
                .on_press_maybe((!self.remote_busy).then_some(Message::PickRemoteFolder))
                .padding([4, 9])
                .style(move |_, status| {
                    let hovered = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if hovered {
                            bg_hover
                        } else {
                            accent_soft
                        })),
                        text_color: accent,
                        border: Border {
                            radius: 9.0.into(),
                            ..Border::default()
                        },
                        ..button::Style::default()
                    }
                }),
            ]
            .align_y(Alignment::Center),
        ]
        .spacing(6);

        if rs.connected_folders.is_empty() {
            folders_col = folders_col.push(
                text(t(
                    loc,
                    "등록된 허용 폴더가 없습니다. (도구는 기본 작업 경로 기준으로 동작)",
                ))
                    .size(11.5)
                    .color(text_muted),
            );
        } else {
            for folder in &rs.connected_folders {
                let folder_clone = folder.clone();
                folders_col = folders_col.push(
                    container(
                        row![
                            text(folder)
                                .size(12)
                                .color(text_primary)
                                .width(Fill)
                                .wrapping(text::Wrapping::WordOrGlyph),
                            button(container(Icon::Close.view(12.5, text_primary)).center(Fill))
                                .on_press_maybe(
                                    (!self.remote_busy)
                                        .then_some(Message::RemoveRemoteFolder(folder_clone)),
                                )
                                .padding(0)
                                .width(Length::Fixed(24.0))
                                .height(Length::Fixed(24.0))
                                .style(move |_, status| {
                                    let hovered = matches!(status, button::Status::Hovered);
                                    button::Style {
                                        background: Some(Background::Color(if hovered {
                                            Color::from_rgba(danger.r, danger.g, danger.b, 0.16)
                                        } else {
                                            bg_chip
                                        })),
                                        text_color: if hovered { danger } else { text_primary },
                                        border: Border {
                                            radius: 12.0.into(),
                                            width: 1.0,
                                            color: if hovered { danger } else { border_subtle },
                                        },
                                        ..button::Style::default()
                                    }
                                }),
                        ]
                        .spacing(8)
                        .align_y(Alignment::Center),
                    )
                    .padding([6, 10])
                    .width(Fill)
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_composer)),
                        border: Border {
                            radius: 9.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..container::Style::default()
                    }),
                );
            }
        }

        let folder_input = text_input(
            t(loc, "폴더 경로 직접 입력 (예: ~/dev)"),
            &self.folder_input_draft,
        )
            .on_input(Message::FolderDraftChanged)
            .on_submit(Message::AddRemoteFolderManual)
            .size(12.5)
            .padding([6, 10])
            .style(move |_, _| text_input::Style {
                background: Background::Color(bg_composer),
                border: Border {
                    radius: 9.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                icon: text_muted,
                placeholder: text_muted,
                value: text_primary,
                selection: accent_soft,
            });
        let add_folder_btn = button(
            text(t(loc, "추가"))
                .size(12)
                .font(font_medium())
                .color(text_primary),
        )
            .on_press_maybe(
                (!self.remote_busy && !self.folder_input_draft.trim().is_empty())
                    .then_some(Message::AddRemoteFolderManual),
            )
            .padding([6, 12])
            .style(move |_, status| {
                let hovered = matches!(status, button::Status::Hovered);
                button::Style {
                    background: Some(Background::Color(if hovered {
                        bg_hover
                    } else {
                        bg_composer
                    })),
                    text_color: text_primary,
                    border: Border {
                        radius: 9.0.into(),
                        width: 1.0,
                        color: border_subtle,
                    },
                    ..button::Style::default()
                }
            });
        folders_col = folders_col.push(
            row![folder_input, add_folder_btn]
                .spacing(6)
                .align_y(Alignment::Center),
        );
        local_col = local_col.push(folders_col);

        // MCP 서버 칩
        if !rs.mcp_servers.is_empty() {
            let mcp_chips: Vec<Element<'_, Message>> = rs
                .mcp_servers
                .iter()
                .map(|srv| {
                    let name = if !srv.display_name.is_empty() {
                        srv.display_name.as_str()
                    } else {
                        srv.server_id.as_str()
                    };
                    let dot_c = if srv.enabled { success } else { text_muted };
                    container(
                        row![
                            container(space::horizontal())
                                .width(Length::Fixed(6.0))
                                .height(Length::Fixed(6.0))
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(dot_c)),
                                    border: Border {
                                        radius: 3.0.into(),
                                        ..Border::default()
                                    },
                                    ..container::Style::default()
                                }),
                            text(name).size(11.5).color(text_primary),
                        ]
                        .spacing(5)
                        .align_y(Alignment::Center),
                    )
                    .padding([3, 9])
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_composer)),
                        border: Border {
                            radius: 10.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..container::Style::default()
                    })
                    .into()
                })
                .collect();
            let mut mcp_rows = column![].spacing(6);
            for chunk in chunk_elements(mcp_chips, 3) {
                mcp_rows = mcp_rows.push(row(chunk).spacing(6).align_y(Alignment::Center));
            }
            local_col = local_col.push(
                column![
                    text(t(loc, "연동 MCP 서버"))
                        .size(12.5)
                        .font(font_semibold())
                        .color(text_strong),
                    mcp_rows,
                ]
                .spacing(5),
            );
        }

        // 최근 원격 도구 실행 로그 (내부 상태 변경 이벤트 제외, 최신 6건)
        let tool_events: Vec<_> = rs
            .recent_events
            .iter()
            .rev()
            .filter(|ev| ev.tool_name != "remote_session" && ev.phase != "status_changed")
            .take(6)
            .collect();
        if !tool_events.is_empty() {
            let mut log_col = column![
                text(t(loc, "최근 원격 도구 실행 기록"))
                    .size(12.5)
                    .font(font_semibold())
                    .color(text_strong),
            ]
            .spacing(4);
            for ev in tool_events {
                let ev_dot = if !ev.error.is_empty() {
                    danger
                } else if ev.phase == "started" {
                    accent
                } else {
                    success
                };
                let mut detail = String::new();
                if !ev.args_brief.is_empty() {
                    detail.push_str(&truncate_single_line(&ev.args_brief, 34));
                }
                if !ev.error.is_empty() {
                    if !detail.is_empty() {
                        detail.push_str(" · ");
                    }
                    detail.push_str(&truncate_single_line(&ev.error, 28));
                } else if ev.duration_ms > 0 {
                    if !detail.is_empty() {
                        detail.push_str(" · ");
                    }
                    detail.push_str(&format!("{}ms", ev.duration_ms));
                }
                log_col = log_col.push(
                    container(
                        row![
                            container(space::horizontal())
                                .width(Length::Fixed(6.0))
                                .height(Length::Fixed(6.0))
                                .style(move |_| container::Style {
                                    background: Some(Background::Color(ev_dot)),
                                    border: Border {
                                        radius: 3.0.into(),
                                        ..Border::default()
                                    },
                                    ..container::Style::default()
                                }),
                            text(&ev.tool_name)
                                .size(12)
                                .font(font_medium())
                                .color(text_strong),
                            text(detail).size(11.5).color(text_secondary),
                        ]
                        .spacing(6)
                        .align_y(Alignment::Center),
                    )
                    .padding([5, 9])
                    .width(Fill)
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_thought)),
                        border: Border {
                            radius: 8.0.into(),
                            ..Border::default()
                        },
                        ..container::Style::default()
                    }),
                );
            }
            local_col = local_col.push(log_col);
        }

        let local_remote_card = container(local_col)
            .padding(14)
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_chip)),
                border: Border {
                    radius: 14.0.into(),
                    ..Border::default()
                },
                ..container::Style::default()
            });

        let mut dev_col = column![
            text(t(loc, "이 PC 원격 제어"))
                .size(13)
                .font(font_semibold())
                .color(text_strong),
            local_remote_card,
        ]
        .spacing(8);

        let other_devices: Vec<&RegisteredDevice> = self
            .devices
            .iter()
            .filter(|d| {
                rs.device_id.is_empty() || !d.device_id.eq_ignore_ascii_case(&rs.device_id)
            })
            .collect();
        if !other_devices.is_empty() {
            dev_col = dev_col.push(
                text(t(loc, "다른 등록 기기"))
                    .size(13)
                    .font(font_semibold())
                    .color(text_strong),
            );
            for d in other_devices {
                let status_col = if d.remote_enabled { success } else { text_muted };
                let folders = d
                    .folders
                    .as_ref()
                    .map(|f| f.join(", "))
                    .unwrap_or_default();
                let mut info = column![
                    row![
                        Icon::Laptop.view(14.5, text_secondary),
                        text(&d.device_name)
                            .size(13)
                            .font(font_medium())
                            .color(text_strong),
                        text(if d.remote_enabled {
                            match loc {
                                Locale::Ko => format!("원격 활성 · 도구 {}개", d.tool_count),
                                Locale::En => format!("Remote active · {} tools", d.tool_count),
                                Locale::Ja => format!("リモート有効 · ツール {}件", d.tool_count),
                                Locale::Zh => format!("远程已启用 · {} 个工具", d.tool_count),
                            }
                        } else {
                            t(loc, "대기").into()
                        })
                        .size(11.5)
                        .color(status_col),
                    ]
                    .spacing(8)
                    .align_y(Alignment::Center),
                ]
                .spacing(2);
                if !folders.is_empty() {
                    info = info.push(
                        text(format!("{}: {folders}", t(loc, "허용 폴더")))
                            .size(11.5)
                            .color(text_muted),
                    );
                }
                dev_col = dev_col.push(
                    container(info)
                        .padding([10, 12])
                        .width(Fill)
                        .style(move |_| container::Style {
                            background: Some(Background::Color(bg_chip)),
                            border: Border {
                                radius: 12.0.into(),
                                ..Border::default()
                            },
                            ..container::Style::default()
                        }),
                );
            }
        }

        let shortcuts = container(
            column![
                text(t(loc, "단축키"))
                    .size(13)
                    .font(font_semibold())
                    .color(text_strong),
                text(t(
                    loc,
                    "Ctrl+N 새 채팅   ·   Ctrl+K 대화 검색   ·   Ctrl+B 사이드바   ·   Esc 닫기/중단",
                ))
                    .size(12)
                    .color(text_secondary),
            ]
            .spacing(5),
        )
        .padding([10, 12])
        .width(Fill)
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_chip)),
            border: Border {
                radius: 12.0.into(),
                ..Border::default()
            },
            ..container::Style::default()
        });

        let skills_card = self.view_server_skills_card(bg_chip);
        let import_card = self.view_import_memory_card(bg_chip);
        let settings_scroll_height = (self.window_height - 180.0).clamp(240.0, 740.0);
        let modal_scroll = scrollable(
            column![
                profile_card,
                usage_card,
                prefs_card,
                self.view_computer_use_settings(),
                skills_card,
                import_card,
                dev_col,
                shortcuts
            ]
                .spacing(14)
                .padding(Padding {
                    top: 0.0,
                    right: 6.0,
                    bottom: 0.0,
                    left: 0.0,
                }),
        )
        .height(Length::Fixed(settings_scroll_height))
        .width(Fill)
        .direction(scrollable::Direction::Vertical(
            scrollable::Scrollbar::default().width(4).scroller_width(4),
        ))
        .style(move |_, status| AppTheme::subtle_scrollable_style_with_fg(text_primary, status));

        let card = container(column![header, modal_scroll].spacing(14))
            .width(Length::Fixed(580.0))
            .padding(18)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_popover)),
                border: Border {
                    radius: 20.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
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

    /// 서버 스킬 목록 및 활성/비활성 토글 카드 (설정 모달과 맞춤설정 페이지 공용).
    pub(crate) fn view_server_skills_card(&self, card_bg: Color) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;

        let mut header = row![
            text(t(loc, "서버 스킬"))
                .size(13.5)
                .font(font_semibold())
                .color(text_strong),
        ]
        .spacing(8)
        .align_y(Alignment::Center);

        if self.skills_loaded {
            header = header.push(
                container(
                    text(format!("{}", self.skills.len()))
                        .size(11)
                        .font(font_medium())
                        .color(accent),
                )
                .padding([2, 7])
                .style(move |_| container::Style {
                    background: Some(Background::Color(accent_soft)),
                    border: Border {
                        radius: 9.0.into(),
                        ..Border::default()
                    },
                    ..container::Style::default()
                }),
            );
        }

        let sync_btn_content: Element<'_, Message> = if self.skills_loading {
            crate::loading::inline_button(
                pal,
                self.loading_phase,
                t(loc, "동기화"),
                11.5,
                text_secondary,
            )
        } else {
            row![
                Icon::Refresh.view(12.5, text_secondary),
                text(t(loc, "동기화")).size(11.5).color(text_secondary),
            ]
            .spacing(4)
            .align_y(Alignment::Center)
            .into()
        };
        header = header.push(space::horizontal()).push(
            button(sync_btn_content)
                .on_press_maybe((!self.skills_loading).then_some(Message::RefreshSkills))
                .padding([4, 9])
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 8.0)),
        );

        let mut col = column![header].spacing(8);

        if self.skills_loading && self.skills.is_empty() {
            col = col.push(crate::loading::skills_list(pal, self.loading_phase));
        } else if self.skills.is_empty() {
            col = col.push(
                text(t(loc, "등록된 서버 스킬이 없습니다."))
                    .size(12)
                    .color(text_muted),
            );
        } else {
            for (idx, sk) in self.skills.iter().enumerate() {
                let on = sk.enabled;
                let busy = self.toggling_skill_id.as_deref() == Some(sk.skill_id.as_str());
                let title = if sk.display_name.trim().is_empty() {
                    sk.skill_id.as_str()
                } else {
                    sk.display_name.as_str()
                };

                let mut title_row = row![
                    text(truncate_single_line(title, 34))
                        .size(13)
                        .font(font_medium())
                        .color(text_strong),
                ]
                .spacing(6)
                .align_y(Alignment::Center);

                if sk.is_shared {
                    title_row = title_row.push(
                        container(text(t(loc, "공유됨")).size(10).color(accent))
                            .padding([1, 6])
                            .style(move |_| container::Style {
                                background: Some(Background::Color(accent_soft)),
                                border: Border {
                                    radius: 6.0.into(),
                                    ..Border::default()
                                },
                                ..container::Style::default()
                            }),
                    );
                }
                if sk.is_draft {
                    title_row = title_row.push(
                        container(text(t(loc, "초안")).size(10).color(text_muted))
                            .padding([1, 6])
                            .style(move |_| container::Style {
                                background: Some(Background::Color(bg_composer)),
                                border: Border {
                                    radius: 6.0.into(),
                                    ..Border::default()
                                },
                                ..container::Style::default()
                            }),
                    );
                }

                let mut info = column![title_row].spacing(2).width(Fill);
                if !sk.description.trim().is_empty() {
                    info = info.push(
                        text(truncate_single_line(&sk.description, 88))
                            .size(11.5)
                            .color(text_muted),
                    );
                }

                let mut toggle_btn = button(
                    text(if on { t(loc, "켜짐") } else { t(loc, "꺼짐") })
                        .size(11.5)
                        .font(font_medium())
                        .color(if on { accent } else { text_secondary }),
                )
                .padding([4, 11])
                .style(move |_, status| {
                    let hovered = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(if on {
                            accent_soft
                        } else if hovered {
                            bg_hover
                        } else {
                            bg_composer
                        })),
                        text_color: if on { accent } else { text_secondary },
                        border: Border {
                            radius: 10.0.into(),
                            width: 1.0,
                            color: if on { accent } else { border_subtle },
                        },
                        ..button::Style::default()
                    }
                });
                if !busy {
                    toggle_btn = toggle_btn.on_press(Message::ToggleSkillEnabled(idx));
                }

                col = col.push(
                    container(
                        row![info, toggle_btn]
                            .spacing(10)
                            .align_y(Alignment::Center),
                    )
                    .padding([8, 10])
                    .width(Fill)
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_composer)),
                        border: Border {
                            radius: 10.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..container::Style::default()
                    }),
                );
            }
        }

        container(col)
            .padding(14)
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(card_bg)),
                border: Border {
                    radius: 14.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                ..container::Style::default()
            })
            .into()
    }

    /// 외부 AI 메모리 가져오기 및 가져오기 대화 이력 카드 (Gemini 1.153 ImportExternalAI).
    pub(crate) fn view_import_memory_card(&self, card_bg: Color) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_composer = pal.bg_composer;
        let bg_hover = pal.bg_hover;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;
        let accent = pal.accent;
        let accent_soft = pal.accent_soft;
        let accent_fg = pal.accent_fg;
        let danger = pal.danger;

        let header = row![
            text(t(loc, "메모리 가져오기"))
                .size(13)
                .font(font_semibold())
                .color(text_strong),
            space::horizontal(),
            button(
                row![
                    Icon::Copy.view(12.5, accent),
                    text(t(loc, "타 AI 내보내기 프롬프트 복사"))
                        .size(11.5)
                        .font(font_medium())
                        .color(accent),
                ]
                .spacing(5)
                .align_y(Alignment::Center),
            )
            .on_press(Message::CopyImportPrompt)
            .padding([4, 10])
            .style(move |_, status| ghost_btn_style(status, accent_soft, accent, 8.0)),
            button(
                row![
                    Icon::Refresh.view(12.0, text_secondary),
                    text(t(loc, "새로고침")).size(11.5).color(text_secondary),
                ]
                .spacing(4)
                .align_y(Alignment::Center),
            )
            .on_press(Message::RefreshImports)
            .padding([4, 8])
            .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 8.0)),
        ]
        .spacing(6)
        .align_y(Alignment::Center);

        let paste_in = text_input(
            t(loc, "외부 AI 응답을 여기에 붙여넣으세요..."),
            &self.import_memory_draft,
        )
        .on_input(Message::ImportMemoryDraftChanged)
        .on_submit(Message::SubmitImportMemory)
        .size(12.5)
        .padding([7, 10])
        .width(Fill)
        .style(move |_, _| text_input::Style {
            background: Background::Color(bg_composer),
            border: Border {
                radius: 10.0.into(),
                width: 1.0,
                color: border_subtle,
            },
            icon: text_muted,
            placeholder: text_muted,
            value: text_primary,
            selection: accent_soft,
        });

        let paste_row = row![
            paste_in,
            button(
                text(t(loc, "메모리로 전송"))
                    .size(12)
                    .font(font_medium())
                    .color(accent_fg),
            )
            .on_press(Message::SubmitImportMemory)
            .padding([7, 12])
            .style(move |_, _| button::Style {
                background: Some(Background::Color(accent)),
                text_color: accent_fg,
                border: Border {
                    radius: 10.0.into(),
                    ..Border::default()
                },
                ..button::Style::default()
            }),
        ]
        .spacing(8)
        .align_y(Alignment::Center);

        let mut col = column![header, paste_row].spacing(10);

        col = col.push(
            text(t(loc, "가져온 대화 이력"))
                .size(12)
                .font(font_medium())
                .color(text_secondary),
        );

        if self.imports_loading {
            col = col.push(
                text(t(loc, "불러오는 중..."))
                    .size(11.5)
                    .color(text_muted),
            );
        } else if self.import_entries.is_empty() {
            col = col.push(
                text(t(loc, "가져온 대화 이력이 없습니다."))
                    .size(11.5)
                    .color(text_muted),
            );
        } else {
            for entry in &self.import_entries {
                let busy = self.deleting_import_id.as_deref() == Some(entry.id.as_str());
                let meta = format!(
                    "{} · {} chats",
                    entry.status_label, entry.conversation_count
                );
                let mut del_btn = button(
                    text(t(loc, "삭제"))
                        .size(11.5)
                        .color(if busy { text_muted } else { danger }),
                )
                .padding([3, 8])
                .style(move |_, status| ghost_btn_style(status, bg_hover, danger, 8.0));
                if !busy {
                    del_btn = del_btn.on_press(Message::DeleteImport(entry.id.clone()));
                }
                col = col.push(
                    container(
                        row![
                            column![
                                text(truncate_single_line(&entry.id, 34))
                                    .size(12)
                                    .font(font_medium())
                                    .color(text_strong),
                                text(meta).size(11).color(text_muted),
                            ]
                            .spacing(2)
                            .width(Fill),
                            del_btn,
                        ]
                        .spacing(8)
                        .align_y(Alignment::Center),
                    )
                    .padding([7, 10])
                    .width(Fill)
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_composer)),
                        border: Border {
                            radius: 10.0.into(),
                            width: 1.0,
                            color: border_subtle,
                        },
                        ..container::Style::default()
                    }),
                );
            }
        }

        container(col)
            .padding(14)
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(card_bg)),
                border: Border {
                    radius: 14.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                ..container::Style::default()
            })
            .into()
    }

    /// 응답 디버그 정보 모달 (Gemini 1.153 DebugInfoSheetView).
    pub(crate) fn view_debug_info_modal(&self, idx: usize) -> Element<'_, Message> {
        let loc = self.locale;
        let pal = &self.palette;
        let bg_popover = pal.bg_popover;
        let bg_chip = pal.bg_chip;
        let bg_hover = pal.bg_hover;
        let border_subtle = pal.border_subtle;
        let text_primary = pal.text_primary;
        let text_strong = pal.text_strong;
        let text_secondary = pal.text_secondary;
        let text_muted = pal.text_muted;
        let accent = pal.accent;

        let backdrop = mouse_area(
            container(space::horizontal())
                .width(Fill)
                .height(Fill)
                .style(|_| container::Style {
                    background: Some(Background::Color(Color::from_rgba(0.0, 0.0, 0.0, 0.30))),
                    ..container::Style::default()
                }),
        )
        .on_press(Message::CloseDebugInfo);

        let header = row![
            text(t(loc, "디버그 정보"))
                .size(16)
                .font(font_semibold())
                .color(text_strong),
            space::horizontal(),
            button(
                row![
                    Icon::Copy.view(13.0, accent),
                    text(t(loc, "디버그 정보 복사"))
                        .size(12)
                        .font(font_medium())
                        .color(accent),
                ]
                .spacing(5)
                .align_y(Alignment::Center),
            )
            .on_press(Message::CopyDebugInfo(idx))
            .padding([5, 10])
            .style(move |_, status| ghost_btn_style(status, bg_hover, accent, 8.0)),
            button(container(Icon::Close.view(15.0, text_secondary)).center(Fill))
                .on_press(Message::CloseDebugInfo)
                .padding(0)
                .width(Length::Fixed(28.0))
                .height(Length::Fixed(28.0))
                .style(move |_, status| ghost_btn_style(status, bg_hover, text_primary, 14.0)),
        ]
        .spacing(8)
        .align_y(Alignment::Center);

        let body: Element<'_, Message> = if let Some(msg) = self.messages.get(idx) {
            let conv_id = self.active_conv_id.as_deref().unwrap_or("-");
            let rows: Vec<(&str, String)> = vec![
                ("Conversation ID", conv_id.to_string()),
                (
                    "Request ID",
                    if msg.request_id.is_empty() {
                        "-".into()
                    } else {
                        msg.request_id.clone()
                    },
                ),
                (
                    "Response ID",
                    if msg.response_id.is_empty() {
                        "-".into()
                    } else {
                        msg.response_id.clone()
                    },
                ),
                (
                    "Model Display Name",
                    if msg.model_display_name.is_empty() {
                        "-".into()
                    } else {
                        msg.model_display_name.clone()
                    },
                ),
                (
                    "Model Attribution",
                    if msg.model_name.is_empty() {
                        "-".into()
                    } else {
                        msg.model_name.clone()
                    },
                ),
                ("Memory Saved", msg.memory_saved.to_string()),
                ("Tool Activities", msg.tool_activities.len().to_string()),
                ("Artifacts", msg.artifacts.len().to_string()),
                ("Segment Breaks", msg.segment_breaks.len().to_string()),
                ("Collapsed Browsers", msg.collapsed_browsers.len().to_string()),
                ("Body Chars", msg.raw_text.chars().count().to_string()),
            ];
            let mut list = column![].spacing(6);
            for (k, v) in rows {
                list = list.push(
                    container(
                        row![
                            text(k)
                                .size(12)
                                .font(font_medium())
                                .color(text_secondary)
                                .width(Length::Fixed(150.0)),
                            text(v).size(12).color(text_primary).width(Fill),
                        ]
                        .spacing(8)
                        .align_y(Alignment::Center),
                    )
                    .padding([6, 10])
                    .width(Fill)
                    .style(move |_| container::Style {
                        background: Some(Background::Color(bg_chip)),
                        border: Border {
                            radius: 8.0.into(),
                            ..Border::default()
                        },
                        ..container::Style::default()
                    }),
                );
            }
            list.into()
        } else {
            text(t(loc, "디버그 정보가 없습니다."))
                .size(13)
                .color(text_muted)
                .into()
        };

        let card = container(column![header, body].spacing(12))
            .width(Length::Fixed(520.0))
            .padding(18)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_popover)),
                border: Border {
                    radius: 18.0.into(),
                    width: 1.0,
                    color: border_subtle,
                },
                shadow: Shadow {
                    color: Color::from_rgba(0.0, 0.0, 0.0, 0.24),
                    offset: Vector::new(0.0, 10.0),
                    blur_radius: 30.0,
                },
                ..container::Style::default()
            });

        // 카드 안을 눌렀을 때 뒤 배경이 눌려 닫히지 않게 한다.
        stack![backdrop, container(iced::widget::opaque(card)).center(Fill)]
            .width(Fill)
            .height(Fill)
            .into()
    }
}
