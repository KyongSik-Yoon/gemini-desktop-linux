use std::borrow::Cow;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use iced::advanced::clipboard::Kind as ClipboardKind;
use iced::advanced::graphics::text::{Paragraph as GraphicsParagraph, cosmic_text};
use iced::advanced::layout;
use iced::advanced::mouse;
use iced::advanced::overlay;
use iced::advanced::renderer;
use iced::advanced::text::{self, Paragraph, Span};
use iced::advanced::widget::text::{Alignment, Catalog, LineHeight, Shaping, Style, StyleFn, Wrapping};
use iced::advanced::widget::tree::{self, Tree};
use iced::advanced::widget::Operation;
use iced::advanced::{Clipboard, Layout, Renderer as _, Shell, Widget};
use iced::keyboard;
use iced::{Color, Element, Event, Length, Pixels, Point, Rectangle, Size, Theme, Vector};

const DOUBLE_CLICK_TIMEOUT: Duration = Duration::from_millis(400);
const DOUBLE_CLICK_DISTANCE: f32 = 6.0;
const DRAG_THRESHOLD: f32 = 3.0;
const LINK_DRAG_THRESHOLD: f32 = 4.0;
const SAME_ROW_EPSILON: f32 = 4.0;

#[derive(Default)]
struct SelectionStore {
    anchor: Option<Point>,
    focus: Option<Point>,
    dragging: bool,
    copy_pending: bool,
    collected: Vec<(f32, f32, String)>,
    area_cursor_x: Option<f32>,
    last_click_time: Option<Instant>,
    last_click_pos: Option<Point>,
    click_count: u8,
}

#[derive(Clone, Default)]
pub(crate) struct SelectionContext {
    inner: Arc<Mutex<SelectionStore>>,
}

impl SelectionContext {
    pub(crate) fn new() -> Self {
        Self::default()
    }

    pub(crate) fn clear(&self) {
        if let Ok(mut store) = self.inner.lock() {
            store.anchor = None;
            store.focus = None;
            store.dragging = false;
            store.copy_pending = false;
            store.collected.clear();
        }
    }

    pub(crate) fn has_selection(&self) -> bool {
        self.inner
            .lock()
            .map(|store| store.anchor.is_some() && store.focus.is_some())
            .unwrap_or(false)
    }

    fn bounds_points(&self) -> Option<(Point, Point)> {
        let store = self.inner.lock().ok()?;
        match (store.anchor, store.focus) {
            (Some(a), Some(f)) => Some((a, f)),
            _ => None,
        }
    }

    fn is_copy_pending(&self) -> bool {
        self.inner
            .lock()
            .map(|store| store.copy_pending)
            .unwrap_or(false)
    }

    fn push_collected(&self, y: f32, x: f32, text: String) {
        if text.is_empty() {
            return;
        }
        if let Ok(mut store) = self.inner.lock() {
            store.collected.push((y, x, text));
        }
    }

    fn area_cursor_x(&self) -> Option<f32> {
        self.inner.lock().ok().and_then(|store| store.area_cursor_x)
    }

    fn register_click(&self, pos: Point, now: Instant) -> u8 {
        let Ok(mut store) = self.inner.lock() else {
            return 1;
        };
        let is_chain = match (store.last_click_time, store.last_click_pos) {
            (Some(prev_time), Some(prev_pos)) => {
                now.duration_since(prev_time) <= DOUBLE_CLICK_TIMEOUT
                    && prev_pos.distance(pos) <= DOUBLE_CLICK_DISTANCE
            }
            _ => false,
        };
        let count = if is_chain {
            (store.click_count % 3) + 1
        } else {
            1
        };
        store.last_click_time = Some(now);
        store.last_click_pos = Some(pos);
        store.click_count = count;
        count
    }

    fn set_selection(&self, anchor: Point, focus: Point) {
        if let Ok(mut store) = self.inner.lock() {
            store.anchor = Some(anchor);
            store.focus = Some(focus);
            store.dragging = false;
        }
    }
}

fn join_collected(collected: &mut [(f32, f32, String)]) -> String {
    if collected.is_empty() {
        return String::new();
    }
    collected.sort_by(|a, b| a.0.total_cmp(&b.0).then_with(|| a.1.total_cmp(&b.1)));
    let mut out = String::new();
    let mut row_start = 0usize;
    let mut first_row = true;
    while row_start < collected.len() {
        let base_y = collected[row_start].0;
        let mut row_end = row_start + 1;
        while row_end < collected.len() && (collected[row_end].0 - base_y).abs() < SAME_ROW_EPSILON
        {
            row_end += 1;
        }
        collected[row_start..row_end].sort_by(|a, b| a.1.total_cmp(&b.1));
        let mut first_col = true;
        for (_, _, text) in &collected[row_start..row_end] {
            if text.is_empty() {
                continue;
            }
            if first_col {
                if !first_row {
                    out.push('\n');
                }
                first_col = false;
            } else {
                out.push('\t');
            }
            out.push_str(text);
        }
        if !first_col {
            first_row = false;
        }
        row_start = row_end;
    }
    out
}

pub(crate) struct SelectableArea<'a, Message> {
    content: Element<'a, Message>,
    selection: SelectionContext,
    on_copy: Box<dyn Fn(String) -> Message + 'a>,
}

impl<'a, Message> SelectableArea<'a, Message> {
    pub(crate) fn new(
        content: impl Into<Element<'a, Message>>,
        selection: SelectionContext,
        on_copy: impl Fn(String) -> Message + 'a,
    ) -> Self {
        Self {
            content: content.into(),
            selection,
            on_copy: Box::new(on_copy),
        }
    }

    #[allow(clippy::too_many_arguments)]
    fn collect_selection(
        &mut self,
        tree: &mut Tree,
        layout: Layout<'_>,
        cursor: mouse::Cursor,
        renderer: &iced::Renderer,
        clipboard: &mut dyn Clipboard,
        shell: &mut Shell<'_, Message>,
        viewport: &Rectangle,
    ) -> String {
        if let Ok(mut store) = self.selection.inner.lock() {
            store.copy_pending = true;
            store.collected.clear();
        }
        let collect_event = Event::Keyboard(keyboard::Event::ModifiersChanged(
            keyboard::Modifiers::empty(),
        ));
        self.content.as_widget_mut().update(
            &mut tree.children[0],
            &collect_event,
            layout,
            cursor,
            renderer,
            clipboard,
            shell,
            viewport,
        );
        let mut collected = if let Ok(mut store) = self.selection.inner.lock() {
            store.copy_pending = false;
            std::mem::take(&mut store.collected)
        } else {
            Vec::new()
        };
        join_collected(&mut collected)
    }
}

impl<Message> Widget<Message, Theme, iced::Renderer> for SelectableArea<'_, Message> {
    fn tag(&self) -> tree::Tag {
        tree::Tag::stateless()
    }

    fn state(&self) -> tree::State {
        tree::State::None
    }

    fn children(&self) -> Vec<Tree> {
        vec![Tree::new(&self.content)]
    }

    fn diff(&self, tree: &mut Tree) {
        tree.diff_children(std::slice::from_ref(&self.content));
    }

    fn size(&self) -> Size<Length> {
        self.content.as_widget().size()
    }

    fn layout(
        &mut self,
        tree: &mut Tree,
        renderer: &iced::Renderer,
        limits: &layout::Limits,
    ) -> layout::Node {
        self.content
            .as_widget_mut()
            .layout(&mut tree.children[0], renderer, limits)
    }

    fn operate(
        &mut self,
        tree: &mut Tree,
        layout: Layout<'_>,
        renderer: &iced::Renderer,
        operation: &mut dyn Operation,
    ) {
        self.content
            .as_widget_mut()
            .operate(&mut tree.children[0], layout, renderer, operation);
    }

    fn update(
        &mut self,
        tree: &mut Tree,
        event: &Event,
        layout: Layout<'_>,
        cursor: mouse::Cursor,
        renderer: &iced::Renderer,
        clipboard: &mut dyn Clipboard,
        shell: &mut Shell<'_, Message>,
        viewport: &Rectangle,
    ) {
        if let Ok(mut store) = self.selection.inner.lock() {
            store.area_cursor_x = cursor.position().map(|p| p.x);
        }

        match event {
            Event::Keyboard(keyboard::Event::KeyPressed {
                key,
                physical_key,
                modifiers,
                ..
            }) => {
                if modifiers.command()
                    && !modifiers.alt()
                    && key.to_latin(*physical_key) == Some('c')
                    && self.selection.has_selection()
                {
                    let joined = self.collect_selection(
                        tree, layout, cursor, renderer, clipboard, shell, viewport,
                    );
                    if !joined.is_empty() {
                        clipboard.write(ClipboardKind::Standard, joined.clone());
                        shell.publish((self.on_copy)(joined));
                        shell.capture_event();
                        return;
                    }
                }
                if matches!(key, keyboard::Key::Named(keyboard::key::Named::Escape))
                    && self.selection.has_selection()
                {
                    self.selection.clear();
                    shell.request_redraw();
                    shell.capture_event();
                    return;
                }
                self.content.as_widget_mut().update(
                    &mut tree.children[0],
                    event,
                    layout,
                    cursor,
                    renderer,
                    clipboard,
                    shell,
                    viewport,
                );
            }
            Event::Mouse(mouse::Event::ButtonPressed(mouse::Button::Left)) => {
                if cursor.position_over(*viewport).is_none() {
                    let should_clear = self
                        .selection
                        .inner
                        .lock()
                        .map(|store| {
                            (store.anchor.is_some() && store.focus.is_some()) || store.dragging
                        })
                        .unwrap_or(false);
                    if should_clear {
                        self.selection.clear();
                        shell.request_redraw();
                    }
                    self.content.as_widget_mut().update(
                        &mut tree.children[0],
                        event,
                        layout,
                        cursor,
                        renderer,
                        clipboard,
                        shell,
                        viewport,
                    );
                    return;
                }

                self.content.as_widget_mut().update(
                    &mut tree.children[0],
                    event,
                    layout,
                    cursor,
                    renderer,
                    clipboard,
                    shell,
                    viewport,
                );
                if shell.is_event_captured() {
                    return;
                }
                if let Some(pos) = cursor.position() {
                    if let Ok(mut store) = self.selection.inner.lock() {
                        store.anchor = Some(pos);
                        store.focus = Some(pos);
                        store.dragging = true;
                    }
                    shell.request_redraw();
                }
            }
            Event::Mouse(mouse::Event::CursorMoved { .. }) => {
                self.content.as_widget_mut().update(
                    &mut tree.children[0],
                    event,
                    layout,
                    cursor,
                    renderer,
                    clipboard,
                    shell,
                    viewport,
                );
                let mut changed = false;
                if let Some(pos) = cursor.position()
                    && let Ok(mut store) = self.selection.inner.lock()
                    && store.dragging
                {
                    store.focus = Some(pos);
                    changed = true;
                }
                if changed {
                    shell.request_redraw();
                }
            }
            Event::Mouse(mouse::Event::ButtonReleased(mouse::Button::Left)) => {
                self.content.as_widget_mut().update(
                    &mut tree.children[0],
                    event,
                    layout,
                    cursor,
                    renderer,
                    clipboard,
                    shell,
                    viewport,
                );
                let release_state = self.selection.inner.lock().ok().and_then(|mut store| {
                    if !store.dragging {
                        return None;
                    }
                    store.dragging = false;
                    let is_tiny = match (store.anchor, store.focus) {
                        (Some(a), Some(f)) => a.distance(f) < DRAG_THRESHOLD,
                        _ => true,
                    };
                    if is_tiny {
                        store.anchor = None;
                        store.focus = None;
                        return Some(false);
                    }
                    Some(store.anchor.is_some() && store.focus.is_some())
                });
                if let Some(has_sel) = release_state {
                    if has_sel {
                        let joined = self.collect_selection(
                            tree, layout, cursor, renderer, clipboard, shell, viewport,
                        );
                        if !joined.is_empty() {
                            clipboard.write(ClipboardKind::Primary, joined);
                        }
                    }
                    shell.request_redraw();
                }
            }
            _ => {
                self.content.as_widget_mut().update(
                    &mut tree.children[0],
                    event,
                    layout,
                    cursor,
                    renderer,
                    clipboard,
                    shell,
                    viewport,
                );
            }
        }
    }

    fn draw(
        &self,
        tree: &Tree,
        renderer: &mut iced::Renderer,
        theme: &Theme,
        defaults: &renderer::Style,
        layout: Layout<'_>,
        cursor: mouse::Cursor,
        viewport: &Rectangle,
    ) {
        self.content.as_widget().draw(
            &tree.children[0],
            renderer,
            theme,
            defaults,
            layout,
            cursor,
            viewport,
        );
    }

    fn mouse_interaction(
        &self,
        tree: &Tree,
        layout: Layout<'_>,
        cursor: mouse::Cursor,
        viewport: &Rectangle,
        renderer: &iced::Renderer,
    ) -> mouse::Interaction {
        self.content.as_widget().mouse_interaction(
            &tree.children[0],
            layout,
            cursor,
            viewport,
            renderer,
        )
    }

    fn overlay<'b>(
        &'b mut self,
        tree: &'b mut Tree,
        layout: Layout<'b>,
        renderer: &iced::Renderer,
        viewport: &Rectangle,
        translation: Vector,
    ) -> Option<overlay::Element<'b, Message, Theme, iced::Renderer>> {
        self.content.as_widget_mut().overlay(
            &mut tree.children[0],
            layout,
            renderer,
            viewport,
            translation,
        )
    }
}

impl<'a, Message: 'a> From<SelectableArea<'a, Message>> for Element<'a, Message> {
    fn from(area: SelectableArea<'a, Message>) -> Self {
        Element::new(area)
    }
}

pub(crate) struct SelectableRich<'a, Link, Message>
where
    Link: Clone + 'static,
{
    spans: Box<dyn AsRef<[Span<'a, Link, iced::Font>]> + 'a>,
    size: Option<Pixels>,
    line_height: LineHeight,
    width: Length,
    height: Length,
    font: Option<iced::Font>,
    align_x: Alignment,
    align_y: iced::alignment::Vertical,
    wrapping: Wrapping,
    class: <Theme as Catalog>::Class<'a>,
    hovered_link: Option<usize>,
    on_link_click: Option<Box<dyn Fn(Link) -> Message + 'a>>,
    selection: Option<SelectionContext>,
    selection_color: Color,
}

impl<'a, Link, Message> SelectableRich<'a, Link, Message>
where
    Link: Clone + 'static,
{
    pub(crate) fn with_spans(spans: impl AsRef<[Span<'a, Link, iced::Font>]> + 'a) -> Self {
        Self {
            spans: Box::new(spans),
            size: None,
            line_height: LineHeight::default(),
            width: Length::Shrink,
            height: Length::Shrink,
            font: None,
            align_x: Alignment::Default,
            align_y: iced::alignment::Vertical::Top,
            wrapping: Wrapping::default(),
            class: <Theme as Catalog>::default(),
            hovered_link: None,
            on_link_click: None,
            selection: None,
            selection_color: Color::from_rgba(0.26, 0.52, 0.96, 0.30),
        }
    }

    pub(crate) fn size(mut self, size: impl Into<Pixels>) -> Self {
        self.size = Some(size.into());
        self
    }

    pub(crate) fn line_height(mut self, line_height: impl Into<LineHeight>) -> Self {
        self.line_height = line_height.into();
        self
    }

    pub(crate) fn font(mut self, font: impl Into<iced::Font>) -> Self {
        self.font = Some(font.into());
        self
    }

    pub(crate) fn width(mut self, width: impl Into<Length>) -> Self {
        self.width = width.into();
        self
    }

    #[allow(dead_code)]
    pub(crate) fn height(mut self, height: impl Into<Length>) -> Self {
        self.height = height.into();
        self
    }

    pub(crate) fn align_x(mut self, alignment: impl Into<Alignment>) -> Self {
        self.align_x = alignment.into();
        self
    }

    #[allow(dead_code)]
    pub(crate) fn align_y(mut self, alignment: impl Into<iced::alignment::Vertical>) -> Self {
        self.align_y = alignment.into();
        self
    }

    pub(crate) fn wrapping(mut self, wrapping: Wrapping) -> Self {
        self.wrapping = wrapping;
        self
    }

    pub(crate) fn color(self, color: impl Into<Color>) -> Self {
        let color = color.into();
        self.style(move |_theme| Style { color: Some(color) })
    }

    pub(crate) fn style(mut self, style: impl Fn(&Theme) -> Style + 'a) -> Self {
        self.class = Box::new(style) as StyleFn<'a, Theme>;
        self
    }

    pub(crate) fn on_link_click(mut self, on_link_click: impl Fn(Link) -> Message + 'a) -> Self {
        self.on_link_click = Some(Box::new(on_link_click));
        self
    }

    pub(crate) fn selection(mut self, selection: SelectionContext, color: Color) -> Self {
        self.selection = Some(selection);
        self.selection_color = color;
        self
    }
}

pub(crate) fn selectable_text<'a, Message>(
    content: impl Into<Cow<'a, str>>,
    selection: SelectionContext,
    selection_color: Color,
) -> SelectableRich<'a, (), Message> {
    SelectableRich::with_spans([Span::new(content.into())]).selection(selection, selection_color)
}

struct RichState<Link> {
    spans: Vec<Span<'static, Link, iced::Font>>,
    span_pressed: Option<usize>,
    press_pos: Option<Point>,
    last_scroll_dx: f32,
    paragraph: GraphicsParagraph,
}

impl<Link, Message> Widget<Message, Theme, iced::Renderer> for SelectableRich<'_, Link, Message>
where
    Link: Clone + 'static,
{
    fn tag(&self) -> tree::Tag {
        tree::Tag::of::<RichState<Link>>()
    }

    fn state(&self) -> tree::State {
        tree::State::new(RichState::<Link> {
            spans: Vec::new(),
            span_pressed: None,
            press_pos: None,
            last_scroll_dx: 0.0,
            paragraph: GraphicsParagraph::default(),
        })
    }

    fn size(&self) -> Size<Length> {
        Size {
            width: self.width,
            height: self.height,
        }
    }

    fn layout(
        &mut self,
        tree: &mut Tree,
        renderer: &iced::Renderer,
        limits: &layout::Limits,
    ) -> layout::Node {
        let state = tree.state.downcast_mut::<RichState<Link>>();
        layout_rich(
            state,
            renderer,
            limits,
            self.width,
            self.height,
            self.spans.as_ref().as_ref(),
            self.line_height,
            self.size,
            self.font,
            self.align_x,
            self.align_y,
            self.wrapping,
        )
    }

    fn draw(
        &self,
        tree: &Tree,
        renderer: &mut iced::Renderer,
        theme: &Theme,
        defaults: &renderer::Style,
        layout: Layout<'_>,
        _cursor: mouse::Cursor,
        viewport: &Rectangle,
    ) {
        let bounds = layout.bounds();
        if !bounds.intersects(viewport) {
            return;
        }

        let state = tree.state.downcast_ref::<RichState<Link>>();
        let style = theme.style(&self.class);
        let translation = layout.position() - Point::ORIGIN;
        let spans = self.spans.as_ref().as_ref();

        for (index, span) in spans.iter().enumerate() {
            if let Some(highlight) = span.highlight {
                let regions = state.paragraph.span_bounds(index);
                for region in &regions {
                    let rect = Rectangle::new(
                        region.position() - Vector::new(span.padding.left, span.padding.top),
                        region.size() + Size::new(span.padding.x(), span.padding.y()),
                    );
                    renderer.fill_quad(
                        renderer::Quad {
                            bounds: rect + translation,
                            border: highlight.border,
                            ..Default::default()
                        },
                        highlight.background,
                    );
                }
            }
        }

        if let Some(selection) = &self.selection
            && let Some((anchor, focus)) = selection.bounds_points()
            && let Some((start, end)) = selection_range(
                state.paragraph.buffer(),
                bounds,
                anchor,
                focus,
                state.last_scroll_dx,
            )
        {
            draw_selection_quads(
                renderer,
                state.paragraph.buffer(),
                bounds,
                start,
                end,
                self.selection_color,
            );
        }

        for (index, span) in spans.iter().enumerate() {
            let is_hovered_link =
                self.on_link_click.is_some() && Some(index) == self.hovered_link;

            if span.underline || span.strikethrough || is_hovered_link {
                let regions = state.paragraph.span_bounds(index);
                let size = span.size.or(self.size).unwrap_or(iced::advanced::text::Renderer::default_size(renderer));
                let line_height = span
                    .line_height
                    .unwrap_or(self.line_height)
                    .to_absolute(size);
                let color = span
                    .color
                    .or(style.color)
                    .unwrap_or(defaults.text_color);
                let baseline = translation + Vector::new(0.0, size.0 + (line_height.0 - size.0) / 2.0);

                if span.underline || is_hovered_link {
                    for region in &regions {
                        renderer.fill_quad(
                            renderer::Quad {
                                bounds: Rectangle::new(
                                    region.position() + baseline - Vector::new(0.0, size.0 * 0.08),
                                    Size::new(region.width, 1.0),
                                ),
                                ..Default::default()
                            },
                            color,
                        );
                    }
                }

                if span.strikethrough {
                    for region in &regions {
                        renderer.fill_quad(
                            renderer::Quad {
                                bounds: Rectangle::new(
                                    region.position() + baseline - Vector::new(0.0, size.0 / 2.0),
                                    Size::new(region.width, 1.0),
                                ),
                                ..Default::default()
                            },
                            color,
                        );
                    }
                }
            }
        }

        iced::advanced::widget::text::draw(
            renderer,
            defaults,
            bounds,
            &state.paragraph,
            style,
            viewport,
        );
    }

    fn update(
        &mut self,
        tree: &mut Tree,
        event: &Event,
        layout: Layout<'_>,
        cursor: mouse::Cursor,
        _renderer: &iced::Renderer,
        _clipboard: &mut dyn Clipboard,
        shell: &mut Shell<'_, Message>,
        _viewport: &Rectangle,
    ) {
        let bounds = layout.bounds();

        if let Some(selection) = &self.selection
            && selection.is_copy_pending()
        {
            let state = tree.state.downcast_ref::<RichState<Link>>();
            if let Some((anchor, focus)) = selection.bounds_points()
                && let Some((start, end)) = selection_range(
                    state.paragraph.buffer(),
                    bounds,
                    anchor,
                    focus,
                    state.last_scroll_dx,
                )
            {
                let extracted = extract_selected_text(state.paragraph.buffer(), start, end);
                if !extracted.is_empty() {
                    selection.push_collected(bounds.y, bounds.x, extracted);
                }
            }
            return;
        }

        if let Some(selection) = &self.selection
            && let Some(pos) = cursor.position_over(bounds)
            && let Some(area_x) = selection.area_cursor_x()
        {
            let state = tree.state.downcast_mut::<RichState<Link>>();
            state.last_scroll_dx = pos.x - area_x;
        }

        if let Some(on_link_clicked) = &self.on_link_click {
            let was_hovered = self.hovered_link.is_some();
            if let Some(position) = cursor.position_in(bounds) {
                let state = tree.state.downcast_ref::<RichState<Link>>();
                self.hovered_link = state.paragraph.hit_span(position).filter(|&span| {
                    self.spans
                        .as_ref()
                        .as_ref()
                        .get(span)
                        .is_some_and(|s| s.link.is_some())
                });
            } else {
                self.hovered_link = None;
            }
            if was_hovered != self.hovered_link.is_some() {
                shell.request_redraw();
            }

            match event {
                Event::Mouse(mouse::Event::ButtonPressed(mouse::Button::Left)) => {
                    if self.hovered_link.is_some() {
                        let state = tree.state.downcast_mut::<RichState<Link>>();
                        state.span_pressed = self.hovered_link;
                        state.press_pos = cursor.position();
                    }
                }
                Event::Mouse(mouse::Event::ButtonReleased(mouse::Button::Left)) => {
                    let state = tree.state.downcast_mut::<RichState<Link>>();
                    let pressed_span = state.span_pressed.take();
                    let press_pos = state.press_pos.take();
                    let is_click = match (press_pos, cursor.position()) {
                        (Some(a), Some(b)) => a.distance(b) < LINK_DRAG_THRESHOLD,
                        _ => false,
                    };
                    if is_click
                        && let Some(span) = pressed_span
                        && Some(span) == self.hovered_link
                        && let Some(link) = self
                            .spans
                            .as_ref()
                            .as_ref()
                            .get(span)
                            .and_then(|s| s.link.clone())
                    {
                        shell.publish(on_link_clicked(link));
                    }
                }
                _ => {}
            }
        }

        if let Some(selection) = &self.selection
            && matches!(
                event,
                Event::Mouse(mouse::Event::ButtonPressed(mouse::Button::Left))
            )
            && let Some(local) = cursor.position_in(bounds)
            && let Some(pos) = cursor.position()
        {
            let count = selection.register_click(pos, Instant::now());
            if count == 2 {
                let state = tree.state.downcast_ref::<RichState<Link>>();
                if let Some((anchor, focus)) =
                    word_selection_points(state.paragraph.buffer(), bounds, local, state.last_scroll_dx)
                {
                    selection.set_selection(anchor, focus);
                    shell.request_redraw();
                    shell.capture_event();
                }
            } else if count >= 3 {
                let state = tree.state.downcast_ref::<RichState<Link>>();
                if let Some((anchor, focus)) =
                    block_selection_points(state.paragraph.buffer(), bounds, state.last_scroll_dx)
                {
                    selection.set_selection(anchor, focus);
                    shell.request_redraw();
                    shell.capture_event();
                }
            }
        }
    }

    fn mouse_interaction(
        &self,
        _tree: &Tree,
        layout: Layout<'_>,
        cursor: mouse::Cursor,
        _viewport: &Rectangle,
        _renderer: &iced::Renderer,
    ) -> mouse::Interaction {
        if self.hovered_link.is_some() {
            mouse::Interaction::Pointer
        } else if cursor.is_over(layout.bounds()) {
            mouse::Interaction::Text
        } else {
            mouse::Interaction::None
        }
    }
}

impl<'a, Link, Message> From<SelectableRich<'a, Link, Message>> for Element<'a, Message>
where
    Message: 'a,
    Link: Clone + 'static,
{
    fn from(rich: SelectableRich<'a, Link, Message>) -> Self {
        Element::new(rich)
    }
}

#[allow(clippy::too_many_arguments)]
fn layout_rich<Link>(
    state: &mut RichState<Link>,
    renderer: &iced::Renderer,
    limits: &layout::Limits,
    width: Length,
    height: Length,
    spans: &[Span<'_, Link, iced::Font>],
    line_height: LineHeight,
    size: Option<Pixels>,
    font: Option<iced::Font>,
    align_x: Alignment,
    align_y: iced::alignment::Vertical,
    wrapping: Wrapping,
) -> layout::Node
where
    Link: Clone,
{
    layout::sized(limits, width, height, |limits| {
        let bounds = limits.max();
        let size = size.unwrap_or_else(|| text::Renderer::default_size(renderer));
        let font = font.unwrap_or_else(|| text::Renderer::default_font(renderer));

        let text_with_spans = || iced::advanced::Text {
            content: spans,
            bounds,
            size,
            line_height,
            font,
            align_x,
            align_y,
            shaping: Shaping::Advanced,
            wrapping,
        };

        if state.spans != spans {
            state.paragraph = GraphicsParagraph::with_spans(text_with_spans());
            state.spans = spans.iter().cloned().map(Span::to_static).collect();
        } else {
            match state.paragraph.compare(iced::advanced::Text {
                content: (),
                bounds,
                size,
                line_height,
                font,
                align_x,
                align_y,
                shaping: Shaping::Advanced,
                wrapping,
            }) {
                text::Difference::None => {}
                text::Difference::Bounds => {
                    state.paragraph.resize(bounds);
                }
                text::Difference::Shape => {
                    state.paragraph = GraphicsParagraph::with_spans(text_with_spans());
                }
            }
        }

        state.paragraph.min_bounds()
    })
}

fn selection_range(
    buffer: &cosmic_text::Buffer,
    bounds: Rectangle,
    anchor: Point,
    focus: Point,
    scroll_dx: f32,
) -> Option<((usize, usize), (usize, usize))> {
    if buffer.lines.is_empty() {
        return None;
    }

    let a = Point::new(anchor.x + scroll_dx, anchor.y);
    let f = Point::new(focus.x + scroll_dx, focus.y);

    if (a.y < bounds.y && f.y < bounds.y)
        || (a.y > bounds.y + bounds.height && f.y > bounds.y + bounds.height)
    {
        return None;
    }

    let both_y_inside = a.y >= bounds.y
        && a.y <= bounds.y + bounds.height
        && f.y >= bounds.y
        && f.y <= bounds.y + bounds.height;
    if both_y_inside
        && ((a.x < bounds.x && f.x < bounds.x)
            || (a.x > bounds.x + bounds.width && f.x > bounds.x + bounds.width))
    {
        return None;
    }

    let map_point = |p: Point| -> (usize, usize) {
        if p.y < bounds.y {
            (0, 0)
        } else if p.y > bounds.y + bounds.height {
            let last_i = buffer.lines.len() - 1;
            (last_i, buffer.lines[last_i].text().len())
        } else {
            hit_point(buffer, Point::new(p.x - bounds.x, p.y - bounds.y))
        }
    };

    let c1 = map_point(a);
    let c2 = map_point(f);
    let (start, end) = if c1 <= c2 { (c1, c2) } else { (c2, c1) };
    if start == end {
        return None;
    }
    Some((start, end))
}

fn hit_point(buffer: &cosmic_text::Buffer, local: Point) -> (usize, usize) {
    let mut best_run = None;
    let mut best_dist = f32::INFINITY;

    for run in buffer.layout_runs() {
        let top = run.line_top;
        let bottom = run.line_top + run.line_height;
        if local.y >= top && local.y < bottom {
            best_run = Some(run);
            break;
        }
        let dist = if local.y < top {
            top - local.y
        } else {
            local.y - bottom
        };
        if dist < best_dist {
            best_dist = dist;
            best_run = Some(run);
        }
    }

    let Some(run) = best_run else {
        return (0, 0);
    };

    let line_len = buffer
        .lines
        .get(run.line_i)
        .map(|l| l.text().len())
        .unwrap_or(0);

    if run.glyphs.is_empty() {
        return (run.line_i, 0);
    }

    for glyph in run.glyphs {
        if local.x <= glyph.x + glyph.w * 0.5 {
            return (run.line_i, glyph.start.min(line_len));
        }
    }

    let last = &run.glyphs[run.glyphs.len() - 1];
    (run.line_i, last.end.min(line_len))
}

fn snap_char_boundary(s: &str, mut idx: usize) -> usize {
    idx = idx.min(s.len());
    while idx > 0 && !s.is_char_boundary(idx) {
        idx -= 1;
    }
    idx
}

fn extract_selected_text(
    buffer: &cosmic_text::Buffer,
    start: (usize, usize),
    end: (usize, usize),
) -> String {
    let (sl, sb) = start;
    let (el, eb) = end;
    let mut out = String::new();
    for line_i in sl..=el {
        let Some(line) = buffer.lines.get(line_i) else {
            break;
        };
        let text = line.text();
        let from = if line_i == sl {
            snap_char_boundary(text, sb)
        } else {
            0
        };
        let to = if line_i == el {
            snap_char_boundary(text, eb)
        } else {
            text.len()
        };
        if from <= to {
            out.push_str(&text[from..to]);
        }
        if line_i < el {
            out.push('\n');
        }
    }
    out.replace('\u{200B}', "")
}

fn draw_selection_quads(
    renderer: &mut iced::Renderer,
    buffer: &cosmic_text::Buffer,
    bounds: Rectangle,
    start: (usize, usize),
    end: (usize, usize),
    color: Color,
) {
    let (sl, sb) = start;
    let (el, eb) = end;
    for run in buffer.layout_runs() {
        if run.line_i < sl || run.line_i > el {
            continue;
        }
        if run.glyphs.is_empty() {
            if run.line_i > sl && run.line_i < el {
                renderer.fill_quad(
                    renderer::Quad {
                        bounds: Rectangle::new(
                            Point::new(bounds.x, bounds.y + run.line_top),
                            Size::new(6.0, run.line_height),
                        ),
                        ..Default::default()
                    },
                    color,
                );
            }
            continue;
        }
        let mut min_x = f32::INFINITY;
        let mut max_x = f32::NEG_INFINITY;
        for glyph in run.glyphs {
            let after_start = run.line_i > sl || glyph.end > sb;
            let before_end = run.line_i < el || glyph.start < eb;
            if after_start && before_end {
                min_x = min_x.min(glyph.x);
                max_x = max_x.max(glyph.x + glyph.w);
            }
        }
        if min_x.is_finite() && max_x > min_x {
            renderer.fill_quad(
                renderer::Quad {
                    bounds: Rectangle::new(
                        Point::new(bounds.x + min_x, bounds.y + run.line_top),
                        Size::new(max_x - min_x, run.line_height),
                    ),
                    ..Default::default()
                },
                color,
            );
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum CharClass {
    Word,
    Whitespace,
    Punct,
}

fn char_class(ch: char) -> CharClass {
    if ch.is_alphanumeric() || ch == '_' {
        CharClass::Word
    } else if ch.is_whitespace() {
        CharClass::Whitespace
    } else {
        CharClass::Punct
    }
}

fn word_bounds_at(text: &str, byte_idx: usize) -> (usize, usize) {
    if text.is_empty() {
        return (0, 0);
    }
    let idx = snap_char_boundary(text, byte_idx);
    let (target_start, target_char) = if let Some(ch) = text[idx..].chars().next() {
        (idx, ch)
    } else if let Some((off, ch)) = text[..idx].char_indices().next_back() {
        (off, ch)
    } else {
        return (0, 0);
    };

    let cls = char_class(target_char);
    let mut start = target_start;
    for (off, ch) in text[..target_start].char_indices().rev() {
        if char_class(ch) == cls {
            start = off;
        } else {
            break;
        }
    }
    let mut end = target_start + target_char.len_utf8();
    for (off, ch) in text[end..].char_indices() {
        if char_class(ch) == cls {
            end = target_start + target_char.len_utf8() + off + ch.len_utf8();
        } else {
            break;
        }
    }
    (start, end)
}

fn word_selection_points(
    buffer: &cosmic_text::Buffer,
    bounds: Rectangle,
    local: Point,
    scroll_dx: f32,
) -> Option<(Point, Point)> {
    let (line_i, byte_idx) = hit_point(buffer, local);
    let line_text = buffer.lines.get(line_i)?.text();
    let (ws, we) = word_bounds_at(line_text, byte_idx);
    if ws == we {
        return None;
    }

    let mut start_pt: Option<Point> = None;
    let mut end_pt: Option<Point> = None;
    for run in buffer.layout_runs() {
        if run.line_i != line_i {
            continue;
        }
        let mid_y = bounds.y + run.line_top + run.line_height * 0.5;
        for glyph in run.glyphs {
            if start_pt.is_none() && glyph.end > ws {
                start_pt = Some(Point::new(bounds.x + glyph.x - scroll_dx, mid_y));
            }
            if glyph.start < we {
                end_pt = Some(Point::new(bounds.x + glyph.x + glyph.w - scroll_dx, mid_y));
            }
        }
    }

    Some((start_pt?, end_pt?))
}

fn block_selection_points(
    buffer: &cosmic_text::Buffer,
    bounds: Rectangle,
    scroll_dx: f32,
) -> Option<(Point, Point)> {
    let mut runs = buffer.layout_runs();
    let first = runs.next()?;
    let first_mid_y = bounds.y + first.line_top + first.line_height * 0.5;
    let last = runs.last().unwrap_or(first);
    let last_mid_y = bounds.y + last.line_top + last.line_height * 0.5;
    let start = Point::new(bounds.x - scroll_dx - 1.0, first_mid_y);
    let end = Point::new(bounds.x + bounds.width - scroll_dx + 1.0, last_mid_y);
    Some((start, end))
}

#[cfg(test)]
mod tests {
    use super::*;
    use iced::advanced::text::{LineHeight, Shaping, Text, Wrapping};
    use iced::Font;

    fn make_buffer(content: &str, width: f32) -> cosmic_text::Buffer {
        let paragraph = GraphicsParagraph::with_text(Text {
            content,
            bounds: Size::new(width, 2000.0),
            size: Pixels(14.0),
            line_height: LineHeight::Relative(1.5),
            font: Font::DEFAULT,
            align_x: Alignment::Default,
            align_y: iced::alignment::Vertical::Top,
            shaping: Shaping::Advanced,
            wrapping: Wrapping::WordOrGlyph,
        });
        paragraph.buffer().clone()
    }

    #[test]
    fn single_and_multiline_extraction_with_utf8_and_zwsp() {
        let content = "안녕\u{200B}하세요 Rust\n둘째 줄 테스트";
        let buf = make_buffer(content, 400.0);
        let bounds = Rectangle::new(Point::new(10.0, 20.0), Size::new(400.0, 200.0));

        let full = extract_selected_text(
            &buf,
            (0, 0),
            (1, buf.lines[1].text().len()),
        );
        assert_eq!(full, "안녕하세요 Rust\n둘째 줄 테스트");

        let range = selection_range(
            &buf,
            bounds,
            Point::new(5.0, 10.0),
            Point::new(450.0, 250.0),
            0.0,
        )
        .unwrap();
        assert_eq!(extract_selected_text(&buf, range.0, range.1), full);
    }

    #[test]
    fn cross_block_ordering_and_joining() {
        let mut items = vec![
            (40.0, 10.0, "row2".to_string()),
            (10.0, 120.0, "col2".to_string()),
            (12.0, 10.0, "col1".to_string()),
        ];
        assert_eq!(join_collected(&mut items), "col1\tcol2\nrow2");
    }

    #[test]
    fn side_by_side_table_cell_isolation() {
        let buf = make_buffer("cell text", 120.0);
        let left_cell = Rectangle::new(Point::new(0.0, 100.0), Size::new(120.0, 40.0));
        let right_cell = Rectangle::new(Point::new(140.0, 100.0), Size::new(120.0, 40.0));

        let anchor = Point::new(10.0, 115.0);
        let focus = Point::new(100.0, 120.0);

        assert!(selection_range(&buf, left_cell, anchor, focus, 0.0).is_some());
        assert!(selection_range(&buf, right_cell, anchor, focus, 0.0).is_none());
    }

    #[test]
    fn double_click_word_boundaries() {
        assert_eq!(word_bounds_at("hello world_123!", 1), (0, 5));
        assert_eq!(word_bounds_at("hello world_123!", 8), (6, 15));
        assert_eq!(word_bounds_at("한글 테스트입니다", 1), (0, "한글".len()));
        assert_eq!(word_bounds_at("hello   world", 6), (5, 8));
        assert_eq!(word_bounds_at("foo()bar", 3), (3, 5));
    }
}
