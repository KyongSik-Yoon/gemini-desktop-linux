use std::collections::{HashMap, HashSet};

use crate::Message;
use crate::i18n::{Locale, t};
use crate::icons::Icon;
use crate::ipc::{GeneratedImage, TurnArtifact};
use crate::selectable_text::{SelectableRich, SelectionContext};
use crate::theme::{AppTheme, font_bold, font_medium, font_semibold};
use iced::alignment;
use iced::font::Weight;
use iced::widget::{
    button, checkbox, column, container, image, markdown, row, scrollable, space, text,
};
use iced::{Alignment, Background, Border, Color, Element, Fill, Length, Padding, Pixels};

const BODY_LINE_HEIGHT: f32 = 1.68;
const HEADING_LINE_HEIGHT: f32 = 1.38;
const CODE_LINE_HEIGHT: f32 = 1.52;

/// 다크 전용 구문 강조(Base16 Ocean) 토큰 색을 밝은 코드 표면용 색으로 바꾼다.
///
/// 알려진 토큰은 공식 Gemini 코드 블록과 같은 Google 팔레트(700 계열)로 옮기고,
/// 그 밖의 밝은 색은 색상(Hue)을 지킨 채 읽을 수 있는 명도로 낮춘다.
fn light_code_token_color(c: Color, text_code: Color) -> Color {
    let rgb = |v: u32| {
        Color::from_rgb8((v >> 16) as u8, (v >> 8) as u8, v as u8)
    };
    let key = ((c.r * 255.0).round() as u32) << 16
        | ((c.g * 255.0).round() as u32) << 8
        | (c.b * 255.0).round() as u32;
    match key {
        0xbf616a => return rgb(0xc5221f), // 변수·태그·삭제 줄
        0xd08770 => return rgb(0xb55908), // 숫자·상수
        0xebcb8b => return rgb(0x9a5b00), // 타입·클래스
        0xa3be8c => return rgb(0x188038), // 문자열·추가 줄
        0x96b5b4 => return rgb(0x007b83), // 내장·이스케이프
        0x8fa1b3 => return rgb(0x1967d2), // 함수
        0xb48ead => return rgb(0x8430ce), // 키워드
        0xab7967 => return rgb(0x795548),
        0x65737e => return rgb(0x5f6368), // 주석
        0xc0c5ce | 0xa7adba | 0xdfe1e8 | 0xeff1f5 => return text_code,
        _ => {}
    }

    let lum = 0.2126 * c.r + 0.7152 * c.g + 0.0722 * c.b;
    if lum <= 0.40 {
        return c;
    }
    let chroma = c.r.max(c.g).max(c.b) - c.r.min(c.g).min(c.b);
    if chroma < 0.09 {
        return text_code;
    }
    // 채도를 올린 뒤 명도를 0.30 근처로 내려 밝은 표면에서도 또렷하게 만든다.
    let boost = |ch: f32| (lum + (ch - lum) * 1.55).clamp(0.0, 1.0);
    let (r, g, b) = (boost(c.r), boost(c.g), boost(c.b));
    let scale = 0.30 / (0.2126 * r + 0.7152 * g + 0.0722 * b).max(0.30);
    Color::from_rgba(r * scale, g * scale, b * scale, c.a)
}
const TABLE_CELL_LINE_HEIGHT: f32 = 1.55;

/// 복사 버튼이 프레임마다 본문·코드·표 원문을 클론하지 않고 클릭 시점에만 참조할 대상 식별자.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum CopyTarget {
    Message(usize),
    CanvasPreview,
}

/// Canvas 아티팩트 카드 렌더링 시 매 프레임 줄 수·형식 재스캔을 피하기 위한 사전 계산 메타데이터.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) struct ArtifactRenderMeta {
    pub(crate) line_count: usize,
    pub(crate) is_markdown: bool,
    pub(crate) is_html: bool,
}

impl ArtifactRenderMeta {
    pub(crate) fn from_artifact(art: &TurnArtifact) -> Self {
        let trimmed_head = art.content.trim_start();
        let is_html = art.language.eq_ignore_ascii_case("html")
            || art.language.eq_ignore_ascii_case("htm")
            || starts_with_ignore_ascii_case(trimmed_head, "<!doctype html")
            || starts_with_ignore_ascii_case(trimmed_head, "<html");
        Self {
            line_count: art.content.lines().count(),
            is_markdown: is_markdown_artifact(art),
            is_html,
        }
    }
}

/// 마크다운 렌더링 시 인라인 생성 이미지·Canvas 아티팩트 매칭에 사용하는 컨텍스트.
pub(crate) struct RenderContext<'a> {
    pub(crate) message_idx: usize,
    pub(crate) copy_target: CopyTarget,
    pub(crate) generated_images: &'a [GeneratedImage],
    pub(crate) artifacts: &'a [TurnArtifact],
    pub(crate) artifact_metas: &'a [ArtifactRenderMeta],
    pub(crate) image_cache: &'a HashMap<String, image::Handle>,
    pub(crate) failed_images: &'a HashSet<String>,
    pub(crate) inflight_images: &'a HashSet<String>,
    pub(crate) loading_phase: f32,
    pub(crate) text_selection: &'a SelectionContext,
}

/// 마크다운 원문을 일반 마크다운·커스텀 GFM 표·생성 이미지·Canvas 플레이스홀더 블록으로 분할 보관한다.
pub(crate) struct ParsedMarkdown {
    blocks: Vec<MarkdownBlock>,
    image_ref_count: usize,
    canvas_ref_count: usize,
    action_card_ref_count: usize,
}

enum MarkdownBlock {
    Rich(Box<markdown::Content>),
    Table(ParsedTable),
    GeneratedImageRef(usize),
    CanvasRef(usize),
    ActionCardRef,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum TableAlign {
    Left,
    Center,
    Right,
}

struct ParsedTable {
    raw_markdown: String,
    alignments: Vec<TableAlign>,
    /// 각 헤더 셀은 `<br>` 기준으로 분할된 마크다운 줄 목록을 가진다.
    headers: Vec<Vec<markdown::Content>>,
    /// 각 데이터 행의 각 셀도 `<br>` 기준으로 분할된 마크다운 줄 목록을 가진다.
    rows: Vec<Vec<Vec<markdown::Content>>>,
    /// 열별 권장 너비(px).
    col_widths: Vec<f32>,
    /// 가용 폭 안에 들어가는 표에서 `Length::FillPortion`에 사용할 열 비율.
    col_portions: Vec<u16>,
    /// 열 수가 많거나 매우 넓어 가로 스크롤이 실제로 필요한지 여부.
    needs_hscroll: bool,
}

impl ParsedMarkdown {
    pub(crate) fn empty() -> Self {
        Self {
            blocks: Vec::new(),
            image_ref_count: 0,
            canvas_ref_count: 0,
            action_card_ref_count: 0,
        }
    }

    pub(crate) fn has_action_card_ref(&self) -> bool {
        self.action_card_ref_count > 0
    }

    pub(crate) fn parse(raw: &str) -> Self {
        if raw.is_empty() {
            return Self::empty();
        }

        let lines: Vec<&str> = raw.split_inclusive('\n').collect();
        let mut blocks: Vec<MarkdownBlock> = Vec::new();
        let mut rich_buf = String::with_capacity(raw.len());
        let mut in_fenced_code = false;
        let mut fence_char = '`';
        let mut fence_len = 0usize;
        let mut image_ref_count = 0usize;
        let mut canvas_ref_count = 0usize;
        let mut action_card_ref_count = 0usize;

        let flush_rich = |buf: &mut String, out: &mut Vec<MarkdownBlock>| {
            if !buf.trim().is_empty() {
                let processed = preprocess_markdown(buf);
                out.push(MarkdownBlock::Rich(Box::new(markdown::Content::parse(
                    &processed,
                ))));
            }
            buf.clear();
        };

        let mut i = 0usize;
        while i < lines.len() {
            let line = lines[i];
            let trimmed = line.trim_start();

            if let Some((ch, count)) = leading_fence(trimmed) {
                if !in_fenced_code {
                    in_fenced_code = true;
                    fence_char = ch;
                    fence_len = count;
                } else if ch == fence_char
                    && count >= fence_len
                    && trimmed[count..].trim().is_empty()
                {
                    in_fenced_code = false;
                }
                rich_buf.push_str(line);
                i += 1;
                continue;
            }

            if in_fenced_code {
                rich_buf.push_str(line);
                i += 1;
                continue;
            }

            // 1. GFM 표 블록 감지 (헤더 행 + 구분선 행)
            if i + 1 < lines.len()
                && looks_like_table_row(lines[i])
                && parse_table_separator(lines[i + 1]).is_some()
            {
                let mut end = i + 2;
                while end < lines.len() && looks_like_table_row(lines[end]) {
                    end += 1;
                }
                if let Some(tbl) = parse_gfm_table(&lines[i..end]) {
                    flush_rich(&mut rich_buf, &mut blocks);
                    blocks.push(MarkdownBlock::Table(tbl));
                    i = end;
                    continue;
                }
            }

            if contains_special_placeholder(line) {
                split_line_placeholders(
                    line,
                    &mut rich_buf,
                    &mut blocks,
                    &mut image_ref_count,
                    &mut canvas_ref_count,
                    &mut action_card_ref_count,
                );
                i += 1;
                continue;
            }

            rich_buf.push_str(line);
            i += 1;
        }

        flush_rich(&mut rich_buf, &mut blocks);

        Self {
            blocks,
            image_ref_count,
            canvas_ref_count,
            action_card_ref_count,
        }
    }

    /// 스트리밍 중 일반 텍스트 델타를 끝 `Rich` 블록에 O(delta)로 증분 반영한다.
    /// 표·코드펜스·볼드 경계·특수 플레이스홀더가 등장하면 전체 재파싱이 필요하며,
    /// `defer_reparse == true`일 때는 재파싱을 지연하고 `true`(dirty)를 반환해 쓰로틀링을 지원한다.
    pub(crate) fn push_delta(
        &mut self,
        prev_ended_star: bool,
        delta: &str,
        full_text: &str,
        defer_reparse: bool,
    ) -> bool {
        let tail_start = full_text.len().saturating_sub(96);
        let mut tail_idx = tail_start;
        while tail_idx < full_text.len() && !full_text.is_char_boundary(tail_idx) {
            tail_idx += 1;
        }
        let tail = &full_text[tail_idx..];

        let has_structural = prev_ended_star
            || delta.contains('*')
            || delta.contains('|')
            || delta.contains('<')
            || delta.contains('`')
            || delta.contains('~')
            || tail.contains("googleusercontent.com/")
            || contains_br_tag_ci(tail);

        if !has_structural && !delta.is_empty() {
            if let Some(MarkdownBlock::Rich(content)) = self.blocks.last_mut() {
                content.push_str(delta);
                return false;
            }
            if self.blocks.is_empty() {
                self.blocks
                    .push(MarkdownBlock::Rich(Box::new(markdown::Content::parse(delta))));
                return false;
            }
        }
        if defer_reparse {
            return true;
        }
        *self = Self::parse(full_text);
        false
    }

    /// 지정한 블록 인덱스의 커스텀 GFM 표 원문을 반환한다(클릭 시점 지연 복사).
    pub(crate) fn table_raw_markdown(&self, block_idx: usize) -> Option<&str> {
        match self.blocks.get(block_idx)? {
            MarkdownBlock::Table(tbl) => Some(&tbl.raw_markdown),
            _ => None,
        }
    }

    /// 지정한 Rich 블록 내 `code_idx`번째 코드 블록 원문을 DFS 순회로 찾아 반환한다(클릭 시점 지연 복사).
    pub(crate) fn code_block_text(&self, block_idx: usize, code_idx: usize) -> Option<&str> {
        let MarkdownBlock::Rich(content) = self.blocks.get(block_idx)? else {
            return None;
        };
        let mut cursor = 0usize;
        find_code_block_in_items(content.items(), code_idx, &mut cursor)
    }
}

fn find_code_block_in_items<'a>(
    items: &'a [markdown::Item],
    target: usize,
    cursor: &mut usize,
) -> Option<&'a str> {
    for item in items {
        match item {
            markdown::Item::CodeBlock { code, .. } => {
                if *cursor == target {
                    return Some(code.as_str());
                }
                *cursor += 1;
            }
            markdown::Item::List { bullets, .. } => {
                for bullet in bullets {
                    let sub = match bullet {
                        markdown::Bullet::Point { items }
                        | markdown::Bullet::Task { items, .. } => items.as_slice(),
                    };
                    if let Some(found) = find_code_block_in_items(sub, target, cursor) {
                        return Some(found);
                    }
                }
            }
            markdown::Item::Quote(contents) => {
                if let Some(found) = find_code_block_in_items(contents, target, cursor) {
                    return Some(found);
                }
            }
            _ => {}
        }
    }
    None
}

fn contains_special_placeholder(line: &str) -> bool {
    line.contains("googleusercontent.com/image_generation_content/")
        || line.contains("googleusercontent.com/immersive_entry_chip/")
        || line.contains("googleusercontent.com/action_card_content/")
}

#[derive(Clone, Copy)]
enum PlaceholderKind {
    Image,
    Canvas,
    ActionCard,
}

fn split_line_placeholders(
    line: &str,
    rich_buf: &mut String,
    blocks: &mut Vec<MarkdownBlock>,
    image_ref_count: &mut usize,
    canvas_ref_count: &mut usize,
    action_card_ref_count: &mut usize,
) {
    let mut rest = line;
    while !rest.is_empty() {
        let candidates = [
            find_placeholder_span(rest, "image_generation_content/")
                .map(|(s, e)| (s, e, PlaceholderKind::Image)),
            find_placeholder_span(rest, "immersive_entry_chip/")
                .map(|(s, e)| (s, e, PlaceholderKind::Canvas)),
            find_placeholder_span(rest, "action_card_content/")
                .map(|(s, e)| (s, e, PlaceholderKind::ActionCard)),
        ];

        let chosen = candidates
            .into_iter()
            .flatten()
            .min_by_key(|(start, _, _)| *start);

        let Some((start, end, kind)) = chosen else {
            rich_buf.push_str(rest);
            break;
        };

        let before = &rest[..start];
        if !before.trim().is_empty() {
            rich_buf.push_str(before);
        }
        if !rich_buf.trim().is_empty() {
            let processed = preprocess_markdown(rich_buf);
            blocks.push(MarkdownBlock::Rich(Box::new(markdown::Content::parse(
                &processed,
            ))));
        }
        rich_buf.clear();

        match kind {
            PlaceholderKind::Image => {
                blocks.push(MarkdownBlock::GeneratedImageRef(*image_ref_count));
                *image_ref_count += 1;
            }
            PlaceholderKind::Canvas => {
                blocks.push(MarkdownBlock::CanvasRef(*canvas_ref_count));
                *canvas_ref_count += 1;
            }
            PlaceholderKind::ActionCard => {
                blocks.push(MarkdownBlock::ActionCardRef);
                *action_card_ref_count += 1;
            }
        }
        rest = &rest[end..];
    }
}

/// 마크다운 이미지 구문(`![alt](http://googleusercontent.com/...)`)이나 맨 URL 형태의
/// 특수 플레이스홀더 바이트 범위 `(start, end)`를 찾는다.
fn find_placeholder_span(s: &str, kind_path: &str) -> Option<(usize, usize)> {
    let needle = format!("googleusercontent.com/{kind_path}");
    let pos = s.find(&needle)?;

    // 앞쪽 http:// 또는 https:// 시작 위치 탐색
    let prefix = &s[..pos];
    let url_start = if prefix.ends_with("https://") {
        pos - "https://".len()
    } else if prefix.ends_with("http://") {
        pos - "http://".len()
    } else {
        return None;
    };

    // URL 끝 위치 탐색 (공백·닫는 괄호·꺾쇠·줄바꿈 전까지)
    let tail_start = pos + needle.len();
    let mut url_end = tail_start;
    for (off, ch) in s[tail_start..].char_indices() {
        if ch.is_whitespace() || matches!(ch, ')' | ']' | '>' | '"' | '\'') {
            url_end = tail_start + off;
            break;
        }
        url_end = tail_start + off + ch.len_utf8();
    }

    // `![...](url)` 또는 `[...](url)`로 감싸져 있으면 전체 마크다운 토큰을 대체
    let mut span_start = url_start;
    let mut span_end = url_end;
    if url_start > 0
        && s.as_bytes()[url_start - 1] == b'('
        && let Some(open_bracket) = s[..url_start - 1].rfind('[')
        && s[open_bracket..url_start - 1].ends_with(']')
    {
        span_start = if open_bracket > 0 && s.as_bytes()[open_bracket - 1] == b'!' {
            open_bracket - 1
        } else {
            open_bracket
        };
        if span_end < s.len() && s.as_bytes()[span_end] == b')' {
            span_end += 1;
        }
    }

    Some((span_start, span_end))
}

fn looks_like_table_row(line: &str) -> bool {
    let t = line.trim();
    if t.is_empty() || !t.contains('|') {
        return false;
    }
    // 인용구·리스트·코드블록으로 시작하는 일반 문장은 제외하되 파이프 표만 허용
    if t.starts_with('>') || t.starts_with("```") || t.starts_with("~~~") {
        return false;
    }
    split_table_cells(t).len() >= 2
}

fn parse_table_separator(line: &str) -> Option<Vec<TableAlign>> {
    let t = line.trim();
    if !t.contains('|') || !t.contains('-') {
        return None;
    }
    let cells = split_table_cells(t);
    if cells.len() < 2 {
        return None;
    }
    let mut aligns = Vec::with_capacity(cells.len());
    for raw_cell in cells {
        let c = raw_cell.trim();
        if c.is_empty() {
            return None;
        }
        let left = c.starts_with(':');
        let right = c.ends_with(':');
        let core = c.trim_matches(':');
        if core.is_empty() || !core.chars().all(|ch| ch == '-') {
            return None;
        }
        let align = match (left, right) {
            (true, true) => TableAlign::Center,
            (false, true) => TableAlign::Right,
            _ => TableAlign::Left,
        };
        aligns.push(align);
    }
    Some(aligns)
}

/// 이스케이프 파이프(`\|`)와 인라인 코드(`` `...` ``) 내부의 `|`를 보존하며 표 행을 셀 문자열로 분할한다.
fn split_table_cells(line: &str) -> Vec<String> {
    let mut t = line.trim();
    if let Some(stripped) = t.strip_prefix('|') {
        t = stripped;
    }
    if let Some(stripped) = t.strip_suffix('|') {
        // 끝 파이프가 `\|`로 이스케이프되지 않은 경우만 제거
        if !stripped.ends_with('\\') {
            t = stripped;
        }
    }

    let chars: Vec<char> = t.chars().collect();
    let mut cells = Vec::new();
    let mut cur = String::new();
    let mut in_code = false;
    let mut i = 0usize;

    while i < chars.len() {
        let ch = chars[i];
        if ch == '`' {
            in_code = !in_code;
            cur.push(ch);
            i += 1;
            continue;
        }
        if ch == '\\' && i + 1 < chars.len() && chars[i + 1] == '|' {
            cur.push('|');
            i += 2;
            continue;
        }
        if ch == '|' && !in_code {
            cells.push(cur.trim().to_string());
            cur.clear();
            i += 1;
            continue;
        }
        cur.push(ch);
        i += 1;
    }
    cells.push(cur.trim().to_string());
    cells
}

/// 셀 텍스트 내부의 `<br>`, `<br/>`, `<br />` 태그를 실제 줄 배열로 분할한다 (인라인 코드 내부 제외).
fn split_cell_br_lines(cell: &str) -> Vec<String> {
    let mut lines = Vec::new();
    let mut cur = String::with_capacity(cell.len());
    let bytes = cell.as_bytes();
    let mut in_code = false;
    let mut i = 0usize;

    while i < bytes.len() {
        if bytes[i] == b'`' {
            in_code = !in_code;
            cur.push('`');
            i += 1;
            continue;
        }
        if !in_code
            && bytes[i] == b'<'
            && let Some(tag_len) = match_br_tag(&cell[i..])
        {
            lines.push(cur.trim().to_string());
            cur.clear();
            i += tag_len;
            continue;
        }
        let ch = cell[i..].chars().next().unwrap();
        cur.push(ch);
        i += ch.len_utf8();
    }
    lines.push(cur.trim().to_string());
    if lines.is_empty() {
        lines.push(String::new());
    }
    lines
}

fn match_br_tag(s: &str) -> Option<usize> {
    if !s.starts_with('<') {
        return None;
    }
    let close = s.find('>')?;
    if close > 8 {
        return None;
    }
    let inner = s[1..close].trim().to_ascii_lowercase();
    if inner == "br" || inner == "br/" || inner == "br /" {
        Some(close + 1)
    } else {
        None
    }
}

fn parse_cell_contents(raw_cell: &str) -> Vec<markdown::Content> {
    split_cell_br_lines(raw_cell)
        .into_iter()
        .map(|subline| {
            let processed = preprocess_markdown(&subline);
            markdown::Content::parse(&processed)
        })
        .collect()
}

/// 셀 텍스트의 대략적 시각 폭(한글=2, 영문=1)을 계산해 열 너비 균형을 잡는다.
fn visual_cell_units(raw_cell: &str) -> usize {
    split_cell_br_lines(raw_cell)
        .into_iter()
        .map(|line| {
            // 마크다운 링크 URL과 강조 기호는 시각 폭에서 제외
            let cleaned = strip_markdown_syntax_for_width(&line);
            cleaned
                .chars()
                .map(|c| if c.is_ascii() { 1 } else { 2 })
                .sum::<usize>()
        })
        .max()
        .unwrap_or(4)
}

fn strip_markdown_syntax_for_width(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    let chars: Vec<char> = s.chars().collect();
    let mut i = 0usize;
    while i < chars.len() {
        if chars[i] == '[' {
            // [label](url) 형태면 label만 폭 계산에 포함
            if let Some(close_b) = chars[i + 1..].iter().position(|&c| c == ']') {
                let close_idx = i + 1 + close_b;
                if close_idx + 1 < chars.len()
                    && chars[close_idx + 1] == '('
                    && let Some(close_p) = chars[close_idx + 2..].iter().position(|&c| c == ')')
                {
                    for &c in &chars[i + 1..close_idx] {
                        out.push(c);
                    }
                    i = close_idx + 2 + close_p + 1;
                    continue;
                }
            }
        }
        if chars[i] != '*' && chars[i] != '`' {
            out.push(chars[i]);
        }
        i += 1;
    }
    out
}

fn parse_gfm_table(table_lines: &[&str]) -> Option<ParsedTable> {
    if table_lines.len() < 2 {
        return None;
    }
    let alignments = parse_table_separator(table_lines[1])?;
    let header_raw = split_table_cells(table_lines[0]);
    if header_raw.is_empty() {
        return None;
    }

    let col_count = alignments.len().max(header_raw.len());
    let mut norm_aligns = alignments;
    while norm_aligns.len() < col_count {
        norm_aligns.push(TableAlign::Left);
    }

    let mut max_units = vec![6usize; col_count];
    let mut headers = Vec::with_capacity(col_count);
    for (col, max_u) in max_units.iter_mut().enumerate().take(col_count) {
        let raw = header_raw.get(col).map(|s| s.as_str()).unwrap_or("");
        *max_u = (*max_u).max(visual_cell_units(raw));
        headers.push(parse_cell_contents(raw));
    }

    let mut rows = Vec::with_capacity(table_lines.len().saturating_sub(2));
    for line in &table_lines[2..] {
        let raw_cells = split_table_cells(line);
        let mut parsed_row = Vec::with_capacity(col_count);
        for (col, max_u) in max_units.iter_mut().enumerate().take(col_count) {
            let raw = raw_cells.get(col).map(|s| s.as_str()).unwrap_or("");
            *max_u = (*max_u).max(visual_cell_units(raw));
            parsed_row.push(parse_cell_contents(raw));
        }
        rows.push(parsed_row);
    }

    // 열 너비 계산: 최소 96px ~ 최대 290px 범위로 균형 배분
    let natural_widths: Vec<f32> = max_units
        .iter()
        .map(|&u| ((u as f32) * 7.8 + 28.0).clamp(96.0, 290.0))
        .collect();
    let natural_total_w: f32 = natural_widths.iter().sum();
    let needs_hscroll = col_count > 5 || natural_total_w > 820.0;
    let col_portions: Vec<u16> = natural_widths
        .iter()
        .map(|&w| (w.round() as u16).max(1))
        .collect();

    let mut col_widths = natural_widths;
    let target_min_w = 680.0;
    if natural_total_w > 0.0 && natural_total_w < target_min_w {
        let scale = target_min_w / natural_total_w;
        for w in &mut col_widths {
            *w = (*w * scale).min(360.0);
        }
    }

    let raw_markdown: String = table_lines.iter().copied().collect();
    Some(ParsedTable {
        raw_markdown: raw_markdown.trim_end().to_string(),
        alignments: norm_aligns,
        headers,
        rows,
        col_widths,
        col_portions,
        needs_hscroll,
    })
}

fn contains_br_tag(s: &str) -> bool {
    let bytes = s.as_bytes();
    if bytes.len() < 4 {
        return false;
    }
    for i in 0..=bytes.len() - 3 {
        if bytes[i] == b'<'
            && bytes[i + 1].eq_ignore_ascii_case(&b'b')
            && bytes[i + 2].eq_ignore_ascii_case(&b'r')
        {
            return true;
        }
    }
    false
}

/// 문자 슬라이스의 `start` 위치가 `<br>`, `<br/>`, `<br />` (대소문자 무관) 태그라면 소비할 문자 길이를 반환한다.
fn match_br_tag_chars(chars: &[char], start: usize) -> Option<usize> {
    let len = chars.len();
    if start + 3 >= len || chars[start] != '<' {
        return None;
    }
    if !chars[start + 1].eq_ignore_ascii_case(&'b') || !chars[start + 2].eq_ignore_ascii_case(&'r')
    {
        return None;
    }
    let mut j = start + 3;
    while j < len && chars[j].is_ascii_whitespace() {
        j += 1;
    }
    if j < len && chars[j] == '/' {
        j += 1;
        while j < len && chars[j].is_ascii_whitespace() {
            j += 1;
        }
    }
    if j < len && chars[j] == '>' {
        Some(j - start + 1)
    } else {
        None
    }
}

/// CommonMark(`pulldown_cmark`)가 한국어(CJK) 텍스트에서 구두점으로 끝나는 볼드 강조(`**텍스트(괄호)**입니다`)를
/// 파싱하지 못하는 엣지 케이스와 일반 본문의 `<br>` HTML 줄바꿈 태그를 보정한다.
/// 코드 펜스와 인라인 코드는 원문 그대로 보존한다.
pub(crate) fn preprocess_markdown(raw: &str) -> String {
    if !raw.contains("**") && !contains_br_tag(raw) {
        return raw.to_string();
    }

    let mut out = String::with_capacity(raw.len() + 32);
    let mut in_fenced_code = false;
    let mut fence_char = '`';
    let mut fence_len = 0usize;

    let lines: Vec<&str> = raw.split_inclusive('\n').collect();
    for line in lines {
        let trimmed = line.trim_start();
        if let Some((ch, count)) = leading_fence(trimmed) {
            if !in_fenced_code {
                in_fenced_code = true;
                fence_char = ch;
                fence_len = count;
            } else if ch == fence_char
                && count >= fence_len
                && trimmed[count..].trim().is_empty()
            {
                in_fenced_code = false;
            }
            out.push_str(line);
            continue;
        }

        if in_fenced_code {
            out.push_str(line);
            continue;
        }

        preprocess_inline_line(line, &mut out);
    }

    out
}

fn leading_fence(trimmed: &str) -> Option<(char, usize)> {
    let first = trimmed.chars().next()?;
    if first != '`' && first != '~' {
        return None;
    }
    let count = trimmed.chars().take_while(|&c| c == first).count();
    if count >= 3 {
        Some((first, count))
    } else {
        None
    }
}

fn preprocess_inline_line(line: &str, out: &mut String) {
    let chars: Vec<char> = line.chars().collect();
    let len = chars.len();
    let mut i = 0usize;
    let mut in_code_ticks = 0usize;
    let mut bold_open = false;

    while i < len {
        // 인라인 코드 스팬(백틱 구간)은 그대로 통과
        if chars[i] == '`' {
            let mut count = 0usize;
            while i + count < len && chars[i + count] == '`' {
                out.push('`');
                count += 1;
            }
            if in_code_ticks == 0 {
                in_code_ticks = count;
            } else if in_code_ticks == count {
                in_code_ticks = 0;
            }
            i += count;
            continue;
        }

        if in_code_ticks > 0 {
            out.push(chars[i]);
            i += 1;
            continue;
        }

        // 이스케이프 문자는 그대로 통과
        if chars[i] == '\\' && i + 1 < len {
            out.push(chars[i]);
            out.push(chars[i + 1]);
            i += 2;
            continue;
        }

        // 인라인 코드 외부의 `<br>`, `<br/>`, `<br />` 태그를 마크다운 하드 줄바꿈으로 변환
        if chars[i] == '<'
            && let Some(tag_len) = match_br_tag_chars(&chars, i)
        {
            let next_idx = i + tag_len;
            let followed_by_newline = next_idx < len
                && (chars[next_idx] == '\n'
                    || (chars[next_idx] == '\r'
                        && next_idx + 1 < len
                        && chars[next_idx + 1] == '\n'));
            if followed_by_newline {
                out.push_str("  ");
            } else {
                out.push_str("  \n");
            }
            i += tag_len;
            continue;
        }

        // 정확히 두 개의 별표(`**`)만 볼드 경계로 판별 (`***` 이상은 그대로 유지)
        if chars[i] == '*' && i + 1 < len && chars[i + 1] == '*' {
            let prev_is_star = i > 0 && chars[i - 1] == '*';
            let next_is_star = i + 2 < len && chars[i + 2] == '*';
            if !prev_is_star && !next_is_star {
                let prev_char = if i > 0 { Some(chars[i - 1]) } else { None };
                let next_char = if i + 2 < len {
                    Some(chars[i + 2])
                } else {
                    None
                };

                if !bold_open {
                    let can_open = next_char.is_some_and(|c| !c.is_whitespace());
                    out.push_str("**");
                    if can_open {
                        bold_open = true;
                        if prev_char.is_some_and(is_word_char)
                            && next_char.is_some_and(is_cjk_edge_punct)
                        {
                            out.push('\u{200B}');
                        }
                    }
                    i += 2;
                    continue;
                } else {
                    let can_close = prev_char.is_some_and(|c| !c.is_whitespace());
                    if can_close {
                        bold_open = false;
                        if prev_char.is_some_and(is_cjk_edge_punct)
                            && next_char.is_some_and(is_word_char)
                        {
                            out.push('\u{200B}');
                        }
                    }
                    out.push_str("**");
                    i += 2;
                    continue;
                }
            }
        }

        out.push(chars[i]);
        i += 1;
    }
}

fn is_word_char(c: char) -> bool {
    c.is_alphanumeric()
}

fn is_cjk_edge_punct(c: char) -> bool {
    matches!(
        c,
        ')' | '('
            | ']'
            | '['
            | '}'
            | '{'
            | '"'
            | '\''
            | '”'
            | '“'
            | '’'
            | '‘'
            | '>'
            | '<'
            | '»'
            | '«'
            | '」'
            | '「'
            | '』'
            | '『'
            | '》'
            | '《'
            | '〉'
            | '〈'
            | '】'
            | '【'
            | '%'
            | '.'
            | ','
            | '!'
            | '?'
            | ':'
            | ';'
            | '…'
            | '·'
            | '~'
            | '°'
            | '₩'
            | '$'
            | '€'
            | '£'
            | '¥'
    )
}

fn mix_color(a: Color, b: Color, t: f32) -> Color {
    let k = t.clamp(0.0, 1.0);
    Color::from_rgba(
        a.r + (b.r - a.r) * k,
        a.g + (b.g - a.g) * k,
        a.b + (b.b - a.b) * k,
        a.a + (b.a - a.a) * k,
    )
}

/// 괄호 안 출처 인용 패턴(`([와우테일](url))`, `([출처1](url1), [출처2](url2))`)의 링크 스팬인지 판별한다.
fn is_parenthesized_citation_span(
    spans: &[iced::widget::text::Span<'static, markdown::Uri>],
    idx: usize,
) -> bool {
    let Some(span) = spans.get(idx) else {
        return false;
    };
    if span.link.is_none() {
        return false;
    }
    // 괄호 안에 전체 URL을 그대로 표기한 링크(`(https://...)`)는 출처 배지가 아닌 일반 링크로 유지한다.
    let trimmed = span.text.trim();
    if trimmed.starts_with("http://") || trimmed.starts_with("https://") {
        return false;
    }
    // 앞쪽 스팬들에서 닫는 괄호 없이 여는 `(`를 만나는지 확인
    let mut found_open = false;
    for prev in spans[..idx].iter().rev() {
        if prev.link.is_some() {
            continue;
        }
        let mut hit_boundary = false;
        for ch in prev.text.chars().rev() {
            if ch == '(' {
                found_open = true;
                hit_boundary = true;
                break;
            }
            if ch == ')' || ch == '\n' {
                hit_boundary = true;
                break;
            }
            if !ch.is_whitespace() && !matches!(ch, ',' | ';' | '·' | '/') {
                hit_boundary = true;
                break;
            }
        }
        if hit_boundary {
            break;
        }
    }
    if !found_open {
        return false;
    }

    // 뒤쪽 스팬들에서 여는 괄호 없이 닫는 `)`를 만나는지 확인
    for next in &spans[idx + 1..] {
        if next.link.is_some() {
            continue;
        }
        for ch in next.text.chars() {
            if ch == ')' {
                return true;
            }
            if ch == '(' || ch == '\n' {
                return false;
            }
            if !ch.is_whitespace() && !matches!(ch, ',' | ';' | '·' | '/') {
                return false;
            }
        }
    }
    false
}

/// `iced::widget::text::Span::padding`은 텍스트 레이아웃 폭을 늘리지 않고 배경 하이라이트 사각형만 확장한다.
/// 인접 스팬에 공백 없이 글자(조사·괄호·구두점 등)가 붙은 방향은 패딩을 0으로 제한해 음영이 주변 글자를 침범하지 않도록 한다.
fn inline_code_padding_for_span(
    spans: &[iced::widget::text::Span<'_, markdown::Uri>],
    idx: usize,
) -> Padding {
    let prev_char = spans[..idx]
        .iter()
        .rev()
        .find_map(|s| s.text.chars().next_back());
    let next_char = spans[idx + 1..]
        .iter()
        .find_map(|s| s.text.chars().next());

    let left = match prev_char {
        None => 1.5,
        Some(c) if c.is_whitespace() => 2.0,
        Some(_) => 0.0,
    };
    let right = match next_char {
        None => 1.5,
        Some(c) if c.is_whitespace() => 2.0,
        Some(_) => 0.0,
    };

    Padding {
        top: 0.0,
        right,
        bottom: 0.0,
        left,
    }
}

/// 분할된 `ParsedMarkdown`을 Gemini 데스크톱 스타일로 렌더링한다.
pub(crate) fn view<'a>(
    parsed: &'a ParsedMarkdown,
    settings: markdown::Settings,
    palette: &'a AppTheme,
    locale: Locale,
    ctx: RenderContext<'a>,
) -> Element<'a, Message> {
    let mut children: Vec<Element<'a, Message>> = Vec::with_capacity(parsed.blocks.len() + 2);
    for (block_idx, block) in parsed.blocks.iter().enumerate() {
        let viewer = GeminiMarkdownViewer {
            palette,
            locale,
            in_table: false,
            table_align: None,
            copy_target: ctx.copy_target,
            block_idx,
            text_selection: ctx.text_selection,
        };
        match block {
            MarkdownBlock::Rich(content) => {
                let mut code_cursor = 0usize;
                children.push(viewer.render_items(settings, content.items(), 0, &mut code_cursor));
            }
            MarkdownBlock::Table(tbl) => {
                children.push(viewer.render_custom_table(settings, tbl));
            }
            MarkdownBlock::GeneratedImageRef(img_idx) => {
                children.push(viewer.render_generated_image_slot(*img_idx, &ctx));
            }
            MarkdownBlock::CanvasRef(canvas_idx) => {
                children.push(viewer.render_canvas_card(*canvas_idx, &ctx));
            }
            MarkdownBlock::ActionCardRef => {}
        }
    }

    let slot_viewer = GeminiMarkdownViewer {
        palette,
        locale,
        in_table: false,
        table_align: None,
        copy_target: ctx.copy_target,
        block_idx: 0,
        text_selection: ctx.text_selection,
    };

    // 본문 플레이스홀더보다 생성 이미지가 더 많거나 플레이스홀더가 누락된 경우 하단에 표시
    if ctx.generated_images.len() > parsed.image_ref_count {
        for idx in parsed.image_ref_count..ctx.generated_images.len() {
            children.push(slot_viewer.render_generated_image_slot(idx, &ctx));
        }
    }
    // Canvas 아티팩트도 플레이스홀더에 매핑되지 않은 남은 항목이 있으면 하단에 카드로 표시
    if ctx.artifacts.len() > parsed.canvas_ref_count {
        for idx in parsed.canvas_ref_count..ctx.artifacts.len() {
            children.push(slot_viewer.render_canvas_card(idx, &ctx));
        }
    }

    column(children).spacing(settings.spacing).width(Fill).into()
}

pub(crate) fn generated_image_cache_key(url: &str) -> String {
    format!("gen_img:{url}")
}

pub(crate) fn turn_attachment_cache_key(url: &str) -> String {
    format!("turn_att:{url}")
}

fn starts_with_ignore_ascii_case(s: &str, prefix: &str) -> bool {
    s.as_bytes()
        .get(..prefix.len())
        .is_some_and(|head| head.eq_ignore_ascii_case(prefix.as_bytes()))
}

fn contains_br_tag_ci(s: &str) -> bool {
    let bytes = s.as_bytes();
    if bytes.len() < 4 {
        return false;
    }
    for i in 0..=bytes.len() - 4 {
        if bytes[i] == b'<'
            && bytes[i + 1].eq_ignore_ascii_case(&b'b')
            && bytes[i + 2].eq_ignore_ascii_case(&b'r')
            && matches!(bytes[i + 3], b'>' | b'/' | b' ')
        {
            return true;
        }
    }
    false
}

/// Canvas 아티팩트가 Deep Research 보고서 등 마크다운 문서인지 판별한다.
pub(crate) fn is_markdown_artifact(art: &TurnArtifact) -> bool {
    let lang = art.language.trim();
    if lang.eq_ignore_ascii_case("markdown") || lang.eq_ignore_ascii_case("md") {
        return true;
    }
    if !lang.is_empty() {
        return false;
    }
    let trimmed = art.content.trim_start();
    if trimmed.is_empty() {
        return false;
    }
    if starts_with_ignore_ascii_case(trimmed, "<!doctype html")
        || starts_with_ignore_ascii_case(trimmed, "<html")
        || starts_with_ignore_ascii_case(trimmed, "<?xml")
        || trimmed.starts_with('{')
        || trimmed.starts_with('[')
        || trimmed.starts_with("import ")
        || trimmed.starts_with("package ")
        || trimmed.starts_with("function ")
        || trimmed.starts_with("def ")
        || trimmed.starts_with("class ")
        || trimmed.starts_with("fn ")
    {
        return false;
    }
    trimmed.starts_with("# ")
        || trimmed.starts_with("## ")
        || trimmed.starts_with("### ")
        || trimmed.contains("\n## ")
        || trimmed.contains("\n### ")
        || (trimmed.contains("**") && trimmed.contains('\n'))
}

#[derive(Clone, Copy)]
struct GeminiMarkdownViewer<'p> {
    palette: &'p AppTheme,
    locale: Locale,
    in_table: bool,
    table_align: Option<alignment::Horizontal>,
    copy_target: CopyTarget,
    block_idx: usize,
    text_selection: &'p SelectionContext,
}

impl<'p> GeminiMarkdownViewer<'p> {
    fn selection_color(&self) -> Color {
        Color::from_rgba(
            self.palette.accent.r,
            self.palette.accent.g,
            self.palette.accent.b,
            if self.palette.is_dark { 0.34 } else { 0.24 },
        )
    }
    fn render_items<'a>(
        &self,
        settings: markdown::Settings,
        items: &'a [markdown::Item],
        depth: usize,
        code_cursor: &mut usize,
    ) -> Element<'a, Message>
    where
        'p: 'a,
    {
        let blocks: Vec<Element<'a, Message>> = items
            .iter()
            .enumerate()
            .map(|(idx, item)| self.render_item(settings, item, idx, depth, code_cursor))
            .collect();

        let col = column(blocks).spacing(settings.spacing);
        if self.in_table {
            col.into()
        } else {
            col.width(Fill).into()
        }
    }

    fn render_item<'a>(
        &self,
        settings: markdown::Settings,
        item: &'a markdown::Item,
        index: usize,
        depth: usize,
        code_cursor: &mut usize,
    ) -> Element<'a, Message>
    where
        'p: 'a,
    {
        match item {
            markdown::Item::Image { url, title, alt } => {
                self.render_image(settings, url, title, alt)
            }
            markdown::Item::Heading(level, text_item) => {
                self.render_heading(settings, level, text_item, index)
            }
            markdown::Item::Paragraph(text_item) => self.render_paragraph(settings, text_item),
            markdown::Item::CodeBlock {
                language,
                code,
                lines,
            } => {
                let code_idx = *code_cursor;
                *code_cursor += 1;
                self.render_code_block(settings, language.as_deref(), code, lines, code_idx)
            }
            markdown::Item::List {
                start: None,
                bullets,
            } => self.render_unordered_list(settings, bullets, depth, code_cursor),
            markdown::Item::List {
                start: Some(start),
                bullets,
            } => self.render_ordered_list(settings, *start, bullets, depth, code_cursor),
            markdown::Item::Quote(contents) => self.render_quote(settings, contents, depth, code_cursor),
            markdown::Item::Rule => self.render_rule(),
            markdown::Item::Table { columns, rows } => self.render_table(settings, columns, rows),
        }
    }

    /// `iced::widget::markdown::Text::spans` 결과를 후처리해 인라인 코드 크기·음영 패딩·강조 색상·괄호 출처 링크 톤을 정돈한다.
    fn styled_spans(
        &self,
        text_item: &markdown::Text,
        style: markdown::Style,
        base_size: f32,
        is_heading: bool,
    ) -> Vec<iced::widget::text::Span<'static, markdown::Uri>> {
        let strong_color = self.palette.text_strong;
        let inline_code_size = Pixels((base_size - 1.0).max(12.0));
        let citation_color = mix_color(self.palette.text_secondary, self.palette.accent, 0.28);
        let citation_size = Pixels((base_size - 0.8).max(12.0));

        let mut spans: Vec<_> = text_item.spans(style).to_vec();
        for i in 0..spans.len() {
            if spans[i].highlight.is_some() {
                spans[i].size = Some(inline_code_size);
                spans[i].padding = inline_code_padding_for_span(&spans, i);
            } else if spans[i].link.is_some()
                && !is_heading
                && is_parenthesized_citation_span(&spans, i)
            {
                spans[i].color = Some(citation_color);
                spans[i].size = Some(citation_size);
            } else if spans[i].link.is_some() {
                // 원앱과 동일하게 일반 하이퍼링크는 파란색+밑줄로 명확히 구분한다.
                spans[i].underline = true;
            } else if !is_heading
                && spans[i].link.is_none()
                && spans[i].color.is_none()
                && spans[i].font.is_some_and(|f| f.weight == Weight::Bold)
            {
                spans[i].color = Some(strong_color);
            }
        }
        spans
    }

    fn render_paragraph<'a>(
        &self,
        settings: markdown::Settings,
        text_item: &markdown::Text,
    ) -> Element<'a, Message> {
        let spans = self.styled_spans(text_item, settings.style, settings.text_size.0, false);
        let line_h = if self.in_table {
            TABLE_CELL_LINE_HEIGHT
        } else {
            BODY_LINE_HEIGHT
        };
        let mut rt = SelectableRich::with_spans(spans)
            .size(settings.text_size)
            .line_height(text::LineHeight::Relative(line_h))
            .color(self.palette.text_primary)
            .wrapping(text::Wrapping::WordOrGlyph)
            .on_link_click(Message::LinkClicked)
            .selection(self.text_selection.clone(), self.selection_color())
            .width(Fill);
        if let Some(ax) = self.table_align {
            rt = rt.align_x(ax);
        }
        rt.into()
    }

    fn render_heading<'a>(
        &self,
        settings: markdown::Settings,
        level: &'a markdown::HeadingLevel,
        text_item: &'a markdown::Text,
        index: usize,
    ) -> Element<'a, Message> {
        let (size, heading_font, top_pad, bottom_pad) = match level {
            markdown::HeadingLevel::H1 => (settings.h1_size, font_bold(), 18.0, 4.0),
            markdown::HeadingLevel::H2 => (settings.h2_size, font_bold(), 16.0, 2.0),
            markdown::HeadingLevel::H3 => (settings.h3_size, font_semibold(), 14.0, 2.0),
            markdown::HeadingLevel::H4 => (settings.h4_size, font_semibold(), 10.0, 0.0),
            markdown::HeadingLevel::H5 => (settings.h5_size, font_semibold(), 8.0, 0.0),
            markdown::HeadingLevel::H6 => (settings.h6_size, font_semibold(), 8.0, 0.0),
        };

        let heading_style = markdown::Style {
            font: heading_font,
            ..settings.style
        };
        let spans = self.styled_spans(text_item, heading_style, size.0, true);

        let rt = SelectableRich::with_spans(spans)
            .size(size)
            .line_height(text::LineHeight::Relative(HEADING_LINE_HEIGHT))
            .color(self.palette.text_strong)
            .wrapping(text::Wrapping::WordOrGlyph)
            .on_link_click(Message::LinkClicked)
            .selection(self.text_selection.clone(), self.selection_color());

        let top = if index > 0 { top_pad } else { 0.0 };
        let content: Element<'a, Message> = if self.in_table {
            rt.into()
        } else {
            rt.width(Fill).into()
        };

        let wrap = container(content).padding(Padding {
            top,
            right: 0.0,
            bottom: bottom_pad,
            left: 0.0,
        });
        if self.in_table {
            wrap.into()
        } else {
            wrap.width(Fill).into()
        }
    }

    fn render_unordered_list<'a>(
        &self,
        settings: markdown::Settings,
        bullets: &'a [markdown::Bullet],
        depth: usize,
        code_cursor: &mut usize,
    ) -> Element<'a, Message>
    where
        'p: 'a,
    {
        let first_line_h = settings.text_size.0 * BODY_LINE_HEIGHT;
        let marker_color = if depth == 0 {
            self.palette.text_primary
        } else {
            self.palette.text_secondary
        };

        let item_spacing = match depth {
            0 => 14.0,
            1 => 10.0,
            _ => 8.0,
        };
        let inner_spacing = if depth == 0 { 10.0 } else { 8.0 };
        let child_settings = markdown::Settings {
            spacing: inner_spacing.into(),
            ..settings
        };

        let rows: Vec<Element<'a, Message>> = bullets
            .iter()
            .map(|bullet| {
                let (marker, bullet_items): (Element<'a, Message>, &'a [markdown::Item]) =
                    match bullet {
                        markdown::Bullet::Point { items } => {
                            let dot: Element<'a, Message> = match depth {
                                0 => container(space::horizontal())
                                    .width(Length::Fixed(5.5))
                                    .height(Length::Fixed(5.5))
                                    .style(move |_| container::Style {
                                        background: Some(Background::Color(marker_color)),
                                        border: Border {
                                            radius: 3.0.into(),
                                            ..Border::default()
                                        },
                                        ..container::Style::default()
                                    })
                                    .into(),
                                1 => container(space::horizontal())
                                    .width(Length::Fixed(6.0))
                                    .height(Length::Fixed(6.0))
                                    .style(move |_| container::Style {
                                        background: None,
                                        border: Border {
                                            radius: 3.0.into(),
                                            width: 1.3,
                                            color: marker_color,
                                        },
                                        ..container::Style::default()
                                    })
                                    .into(),
                                _ => container(space::horizontal())
                                    .width(Length::Fixed(4.5))
                                    .height(Length::Fixed(4.5))
                                    .style(move |_| container::Style {
                                        background: Some(Background::Color(marker_color)),
                                        border: Border {
                                            radius: 1.0.into(),
                                            ..Border::default()
                                        },
                                        ..container::Style::default()
                                    })
                                    .into(),
                            };

                            let marker_slot = container(dot)
                                .width(Length::Fixed(16.0))
                                .height(Length::Fixed(first_line_h))
                                .center_x(Length::Fixed(16.0))
                                .center_y(Length::Fixed(first_line_h))
                                .into();
                            (marker_slot, items.as_slice())
                        }
                        markdown::Bullet::Task { items, done } => {
                            let cb = container(checkbox(*done).size(settings.text_size))
                                .width(Length::Fixed(18.0))
                                .height(Length::Fixed(first_line_h))
                                .center_y(Length::Fixed(first_line_h))
                                .into();
                            (cb, items.as_slice())
                        }
                    };

                let body = self.render_items(child_settings, bullet_items, depth + 1, code_cursor);
                let r = row![marker, body]
                    .spacing(8.0)
                    .align_y(Alignment::Start);

                if self.in_table {
                    r.into()
                } else {
                    r.width(Fill).into()
                }
            })
            .collect();

        let pad = if depth == 0 {
            Padding {
                top: 2.0,
                right: 0.0,
                bottom: 2.0,
                left: 6.0,
            }
        } else {
            Padding {
                top: 4.0,
                right: 0.0,
                bottom: 2.0,
                left: 4.0,
            }
        };

        let list_col = column(rows).spacing(item_spacing).padding(pad);
        if self.in_table {
            list_col.into()
        } else {
            list_col.width(Fill).into()
        }
    }

    fn render_ordered_list<'a>(
        &self,
        settings: markdown::Settings,
        start: u64,
        bullets: &'a [markdown::Bullet],
        depth: usize,
        code_cursor: &mut usize,
    ) -> Element<'a, Message>
    where
        'p: 'a,
    {
        let max_num = start.saturating_add(bullets.len() as u64).max(1);
        let digits = ((max_num as f32).log10().floor() as usize) + 1;
        let num_width = match digits {
            1 => 22.0,
            2 => 30.0,
            _ => 38.0,
        };

        let item_spacing = if depth == 0 { 12.0 } else { 10.0 };
        let inner_spacing = if depth == 0 { 10.0 } else { 8.0 };
        let child_settings = markdown::Settings {
            spacing: inner_spacing.into(),
            ..settings
        };
        let num_color = self.palette.text_secondary;

        let rows: Vec<Element<'a, Message>> = bullets
            .iter()
            .enumerate()
            .map(|(i, bullet)| {
                let bullet_items = match bullet {
                    markdown::Bullet::Point { items } | markdown::Bullet::Task { items, .. } => {
                        items.as_slice()
                    }
                };
                let number = text(format!("{}.", start.saturating_add(i as u64)))
                    .size(settings.text_size)
                    .line_height(text::LineHeight::Relative(BODY_LINE_HEIGHT))
                    .font(font_medium())
                    .color(num_color)
                    .align_x(alignment::Horizontal::Right)
                    .width(Length::Fixed(num_width));

                let body = self.render_items(child_settings, bullet_items, depth + 1, code_cursor);
                let r = row![number, body]
                    .spacing(8.0)
                    .align_y(Alignment::Start);

                if self.in_table {
                    r.into()
                } else {
                    r.width(Fill).into()
                }
            })
            .collect();

        let pad = Padding {
            top: if depth == 0 { 2.0 } else { 4.0 },
            right: 0.0,
            bottom: 2.0,
            left: if depth == 0 { 2.0 } else { 4.0 },
        };

        let list_col = column(rows).spacing(item_spacing).padding(pad);
        if self.in_table {
            list_col.into()
        } else {
            list_col.width(Fill).into()
        }
    }

    fn render_code_block<'a>(
        &self,
        settings: markdown::Settings,
        language: Option<&'a str>,
        code: &'a str,
        lines: &'a [markdown::Text],
        code_idx: usize,
    ) -> Element<'a, Message> {
        let bg_code_header = self.palette.bg_code_header;
        let lang_label = language
            .filter(|s| !s.trim().is_empty())
            .unwrap_or("code");
        let copy_msg = if self.in_table {
            Message::CopyText(code.to_string())
        } else {
            Message::CopyMarkdownCode(self.copy_target, self.block_idx, code_idx)
        };
        let text_code = self.palette.text_code;
        let is_dark = self.palette.is_dark;
        let (fg_code_header, lang_color) = if is_dark {
            (
                Color::from_rgb(0.84, 0.88, 0.94),
                Color::from_rgb(0.68, 0.74, 0.84),
            )
        } else {
            (self.palette.text_primary, self.palette.text_secondary)
        };
        // 코드 표면 위에 얹는 반투명 덧칠: 다크에서는 밝게, 라이트에서는 어둡게.
        let overlay = move |alpha: f32| {
            if is_dark {
                Color::from_rgba(1.0, 1.0, 1.0, alpha)
            } else {
                Color::from_rgba(0.0, 0.0, 0.0, alpha * 0.65)
            }
        };

        let header = container(
            row![
                text(lang_label)
                    .size(12)
                    .font(font_medium())
                    .color(lang_color),
                space::horizontal(),
                button(
                    row![
                        Icon::Copy.view(13.0, fg_code_header),
                        text(t(self.locale, "복사")).size(12).color(fg_code_header),
                    ]
                    .spacing(5)
                    .align_y(Alignment::Center),
                )
                .on_press(copy_msg)
                .padding([4, 10])
                .style(move |_, status| {
                    let hovered = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: Some(Background::Color(overlay(if hovered {
                            0.14
                        } else {
                            0.06
                        }))),
                        text_color: text_code,
                        border: Border {
                            radius: 6.0.into(),
                            ..Border::default()
                        },
                        ..button::Style::default()
                    }
                }),
            ]
            .align_y(Alignment::Center),
        )
        .padding([7, 14])
        .width(Fill)
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_code_header)),
            border: Border {
                radius: iced::border::Radius {
                    top_left: 12.0,
                    top_right: 12.0,
                    bottom_right: 0.0,
                    bottom_left: 0.0,
                },
                ..Border::default()
            },
            ..container::Style::default()
        });

        // 대형 코드 블록에서 줄마다 위젯을 생성하는 오버헤드를 줄이기 위해 40줄 단위 청크로 병합한다.
        const CODE_CHUNK_LINES: usize = 40;
        let code_lines = if lines.is_empty() {
            column![
                text(" ")
                    .font(settings.style.code_block_font)
                    .size(settings.code_size)
                    .line_height(text::LineHeight::Relative(CODE_LINE_HEIGHT))
            ]
            .spacing(0)
        } else {
            column(lines.chunks(CODE_CHUNK_LINES).map(|chunk| {
                let mut merged: Vec<text::Span<'a, markdown::Uri>> =
                    Vec::with_capacity(chunk.len() * 3);
                for (i, line) in chunk.iter().enumerate() {
                    if i > 0 {
                        merged.push(text::Span::new("\n"));
                    }
                    let spans = line.spans(settings.style);
                    let is_blank = spans.is_empty()
                        || spans.iter().all(|sp| sp.text.is_empty() || sp.text == "\n");
                    if is_blank {
                        merged.push(text::Span::new(" "));
                    } else if is_dark {
                        merged.extend(spans.iter().cloned());
                    } else {
                        // iced 의 구문 강조는 다크 전용(Base16 Ocean)이라 라이트 표면에서는 토큰 색을 바꿔 준다.
                        merged.extend(spans.iter().map(|sp| {
                            let mut sp = sp.clone();
                            sp.color = sp.color.map(|c| light_code_token_color(c, text_code));
                            sp
                        }));
                    }
                }
                SelectableRich::with_spans(merged)
                    .on_link_click(Message::LinkClicked)
                    .font(settings.style.code_block_font)
                    .size(settings.code_size)
                    .line_height(text::LineHeight::Relative(CODE_LINE_HEIGHT))
                    .color(text_code)
                    .selection(self.text_selection.clone(), self.selection_color())
                    .into()
            }))
            .spacing(0)
        };

        // 긴 줄의 끝 글자가 테두리에 붙거나 가로 스크롤 썸이 마지막 줄을 덮지 않도록 오른쪽·아래 여백을 더 준다.
        // 좌우 여백의 절반은 스크롤 영역 바깥에 두어, 썸이 블록의 둥근 모서리를 파고들지 않게 한다.
        let body = container(
            scrollable(container(code_lines).padding(Padding {
                top: 12.0,
                right: 14.0,
                bottom: 17.0,
                left: 8.0,
            }))
            .width(Fill)
            .direction(scrollable::Direction::Horizontal(
                scrollable::Scrollbar::default()
                    .width(5)
                    .scroller_width(5)
                    .margin(3),
            ))
            .style(move |_, status| AppTheme::overflow_scrollable_style_with_fg(text_code, status)),
        )
        .padding(Padding {
            top: 0.0,
            right: 8.0,
            bottom: 0.0,
            left: 8.0,
        })
        .width(Fill);

        let header_divider = container(space::horizontal())
            .width(Fill)
            .height(Length::Fixed(1.0))
            .style(move |_| container::Style {
                background: Some(Background::Color(overlay(0.08))),
                ..container::Style::default()
            });

        let bg_code = self.palette.bg_code;
        let border_col = self.palette.border_subtle;
        container(column![header, header_divider, body].width(Fill))
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_code)),
                border: Border {
                    radius: 12.0.into(),
                    width: 1.0,
                    color: border_col,
                },
                ..container::Style::default()
            })
            .into()
    }

    fn render_quote<'a>(
        &self,
        settings: markdown::Settings,
        contents: &'a [markdown::Item],
        depth: usize,
        code_cursor: &mut usize,
    ) -> Element<'a, Message>
    where
        'p: 'a,
    {
        let bar_color = self.palette.accent;
        let bg_color = self.palette.bg_thought;
        let quote_settings = markdown::Settings {
            spacing: 10.0.into(),
            ..settings
        };

        let inner = self.render_items(quote_settings, contents, depth, code_cursor);
        let row_view = row![
            container(space::vertical().height(Fill))
                .width(Length::Fixed(3.0))
                .style(move |_| container::Style {
                    background: Some(Background::Color(bar_color)),
                    border: Border {
                        radius: 2.0.into(),
                        ..Border::default()
                    },
                    ..container::Style::default()
                }),
            inner,
        ]
        .spacing(12)
        .height(Length::Shrink);

        let row_view = if self.in_table {
            row_view
        } else {
            row_view.width(Fill)
        };

        container(row_view)
            .padding([10, 14])
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_color)),
                border: Border {
                    radius: 8.0.into(),
                    ..Border::default()
                },
                ..container::Style::default()
            })
            .into()
    }

    fn render_rule<'a>(&self) -> Element<'a, Message> {
        let line_color = self.palette.border;
        container(
            container(space::horizontal())
                .width(Fill)
                .height(Length::Fixed(1.0))
                .style(move |_| container::Style {
                    background: Some(Background::Color(line_color)),
                    ..container::Style::default()
                }),
        )
        .padding([8, 0])
        .width(Fill)
        .into()
    }

    /// 커스텀 GFM 표 렌더러: 헤더 음영, 행 구분선, 셀 `<br>` 줄바꿈, 열 폭 균형, 가로 스크롤 및 표 복사 버튼을 제공한다.
    fn render_custom_table<'a>(
        &self,
        settings: markdown::Settings,
        tbl: &'a ParsedTable,
    ) -> Element<'a, Message>
    where
        'p: 'a,
    {
        let cell_viewer = Self {
            in_table: true,
            ..*self
        };
        let cell_settings = markdown::Settings {
            text_size: 13.5.into(),
            spacing: 4.0.into(),
            ..settings
        };
        let header_settings = markdown::Settings {
            text_size: 13.5.into(),
            spacing: 4.0.into(),
            style: markdown::Style {
                font: font_semibold(),
                ..settings.style
            },
            ..settings
        };

        let bg_card = self.palette.bg_composer;
        let bg_header = self.palette.bg_thought;
        let bg_zebra = mix_color(self.palette.bg_composer, self.palette.bg_thought, 0.42);
        let border_col = self.palette.border;
        let border_sub = self.palette.border_subtle;
        let text_secondary = self.palette.text_secondary;
        let bg_hover = self.palette.bg_hover;

        let total_w: f32 = tbl.col_widths.iter().sum();
        let row_width = if tbl.needs_hscroll {
            Length::Fixed(total_w)
        } else {
            Length::Fill
        };
        let cell_width_for = |ci: usize| -> Length {
            if tbl.needs_hscroll {
                Length::Fixed(tbl.col_widths.get(ci).copied().unwrap_or(140.0))
            } else {
                Length::FillPortion(tbl.col_portions.get(ci).copied().unwrap_or(100))
            }
        };

        let render_cell = |lines: &'a [markdown::Content],
                           col_w: Length,
                           align: TableAlign,
                           st: markdown::Settings,
                           is_header: bool|
         -> Element<'a, Message> {
            let align_x = match align {
                TableAlign::Left => alignment::Horizontal::Left,
                TableAlign::Center => alignment::Horizontal::Center,
                TableAlign::Right => alignment::Horizontal::Right,
            };
            let line_elems: Vec<Element<'a, Message>> = lines
                .iter()
                .map(|c| {
                    let items = c.items();
                    if items.is_empty() {
                        text(" ").size(st.text_size).into()
                    } else if is_header {
                        // 헤더 셀 텍스트는 강조 색상과 semibold로 통일
                        let header_blocks: Vec<Element<'a, Message>> = items
                            .iter()
                            .map(|item| match item {
                                markdown::Item::Paragraph(t) => {
                                    let spans = cell_viewer.styled_spans(
                                        t,
                                        st.style,
                                        st.text_size.0,
                                        true,
                                    );
                                    SelectableRich::with_spans(spans)
                                        .size(st.text_size)
                                        .line_height(text::LineHeight::Relative(
                                            TABLE_CELL_LINE_HEIGHT,
                                        ))
                                        .color(cell_viewer.palette.text_strong)
                                        .wrapping(text::Wrapping::WordOrGlyph)
                                        .align_x(align_x)
                                        .width(Fill)
                                        .on_link_click(Message::LinkClicked)
                                        .selection(
                                            cell_viewer.text_selection.clone(),
                                            cell_viewer.selection_color(),
                                        )
                                        .into()
                                }
                                other => {
                                    let mut dummy_code_cursor = 0usize;
                                    cell_viewer.render_item(st, other, 0, 0, &mut dummy_code_cursor)
                                }
                            })
                            .collect();
                        column(header_blocks).spacing(4).width(Fill).into()
                    } else {
                        let aligned_viewer = Self {
                            table_align: Some(align_x),
                            ..cell_viewer
                        };
                        let mut dummy_code_cursor = 0usize;
                        aligned_viewer.render_items(st, items, 0, &mut dummy_code_cursor)
                    }
                })
                .collect();

            container(column(line_elems).spacing(4).width(Fill))
                .width(col_w)
                .padding([9, 12])
                .align_x(align_x)
                .into()
        };

        let mut table_col = column![].spacing(0).width(row_width);

        // 헤더 행 (외곽 카드의 1px 테두리·12px 라운드 안쪽에 맞춰 상단 모서리 11px 마감)
        let header_cells: Vec<Element<'a, Message>> = tbl
            .headers
            .iter()
            .enumerate()
            .map(|(ci, cell_lines)| {
                let w = cell_width_for(ci);
                let align = tbl.alignments.get(ci).copied().unwrap_or(TableAlign::Left);
                render_cell(cell_lines, w, align, header_settings, true)
            })
            .collect();
        let header_row = container(
            row(header_cells)
                .spacing(0)
                .width(row_width)
                .align_y(Alignment::Start),
        )
        .width(row_width)
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_header)),
            border: Border {
                radius: iced::border::Radius {
                    top_left: 11.0,
                    top_right: 11.0,
                    bottom_right: 0.0,
                    bottom_left: 0.0,
                },
                ..Border::default()
            },
            ..container::Style::default()
        });
        table_col = table_col.push(header_row);

        // 헤더 하단 구분선
        table_col = table_col.push(
            container(space::horizontal())
                .width(row_width)
                .height(Length::Fixed(1.0))
                .style(move |_| container::Style {
                    background: Some(Background::Color(border_col)),
                    ..container::Style::default()
                }),
        );

        // 데이터 행
        for (ri, r) in tbl.rows.iter().enumerate() {
            if ri > 0 {
                table_col = table_col.push(
                    container(space::horizontal())
                        .width(row_width)
                        .height(Length::Fixed(1.0))
                        .style(move |_| container::Style {
                            background: Some(Background::Color(border_sub)),
                            ..container::Style::default()
                        }),
                );
            }
            let cells: Vec<Element<'a, Message>> = r
                .iter()
                .enumerate()
                .map(|(ci, cell_lines)| {
                    let w = cell_width_for(ci);
                    let align = tbl.alignments.get(ci).copied().unwrap_or(TableAlign::Left);
                    render_cell(cell_lines, w, align, cell_settings, false)
                })
                .collect();
            let row_bg = if ri % 2 == 1 { bg_zebra } else { bg_card };
            let data_row = container(
                row(cells)
                    .spacing(0)
                    .width(row_width)
                    .align_y(Alignment::Start),
            )
            .width(row_width)
            .style(move |_| container::Style {
                background: Some(Background::Color(row_bg)),
                ..container::Style::default()
            });
            table_col = table_col.push(data_row);
        }

        let table_body: Element<'a, Message> = if tbl.needs_hscroll {
            let scroll_fg = self.palette.text_primary;
            scrollable(table_col)
                .width(Fill)
                .direction(scrollable::Direction::Horizontal(
                    scrollable::Scrollbar::default()
                        .width(5)
                        .scroller_width(5),
                ))
                .style(move |_, status| AppTheme::overflow_scrollable_style_with_fg(scroll_fg, status))
                .into()
        } else {
            table_col.into()
        };

        // 하단 우측 복사 바 (프레임마다 표 원문을 클론하지 않고 블록 인덱스로 지연 복사)
        let copy_target = self.copy_target;
        let block_idx = self.block_idx;
        let footer = container(
            row![
                space::horizontal(),
                button(
                    row![
                        Icon::Copy.view(12.0, text_secondary),
                        text(t(self.locale, "표 복사"))
                            .size(11.5)
                            .color(text_secondary),
                    ]
                    .spacing(5)
                    .align_y(Alignment::Center),
                )
                .on_press(Message::CopyMarkdownTable(copy_target, block_idx))
                .padding([3, 8])
                .style(move |_, status| {
                    let hovered = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: if hovered {
                            Some(Background::Color(bg_hover))
                        } else {
                            None
                        },
                        text_color: text_secondary,
                        border: Border {
                            radius: 6.0.into(),
                            ..Border::default()
                        },
                        ..button::Style::default()
                    }
                }),
            ]
            .align_y(Alignment::Center),
        )
        .padding([4, 8])
        .width(Fill)
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_header)),
            border: Border {
                radius: iced::border::Radius {
                    top_left: 0.0,
                    top_right: 0.0,
                    bottom_right: 11.0,
                    bottom_left: 11.0,
                },
                ..Border::default()
            },
            ..container::Style::default()
        });

        let footer_div = container(space::horizontal())
            .width(Fill)
            .height(Length::Fixed(1.0))
            .style(move |_| container::Style {
                background: Some(Background::Color(border_sub)),
                ..container::Style::default()
            });

        container(column![table_body, footer_div, footer].width(Fill))
            .padding(1.0)
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_card)),
                border: Border {
                    radius: 12.0.into(),
                    width: 1.0,
                    color: border_col,
                },
                ..container::Style::default()
            })
            .into()
    }

    fn render_table<'a>(
        &self,
        settings: markdown::Settings,
        columns: &'a [markdown::Column],
        rows: &'a [markdown::Row],
    ) -> Element<'a, Message>
    where
        'p: 'a,
    {
        let cell_viewer = Self {
            in_table: true,
            ..*self
        };
        let table_settings = markdown::Settings {
            text_size: 13.5.into(),
            spacing: 10.0.into(),
            ..settings
        };
        let table_el = markdown::table(&cell_viewer, table_settings, columns, rows);
        let bg = self.palette.bg_composer;
        let border_col = self.palette.border;
        container(table_el)
            .padding([6, 10])
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg)),
                border: Border {
                    radius: 10.0.into(),
                    width: 1.0,
                    color: border_col,
                },
                ..container::Style::default()
            })
            .into()
    }

    fn render_generated_image_slot<'a>(
        &self,
        img_idx: usize,
        ctx: &RenderContext<'a>,
    ) -> Element<'a, Message> {
        let loc = self.locale;
        let bg_card = self.palette.bg_composer;
        let bg_thought = self.palette.bg_thought;
        let bg_hover = self.palette.bg_hover;
        let border_col = self.palette.border;
        let text_primary = self.palette.text_primary;
        let text_secondary = self.palette.text_secondary;
        let accent = self.palette.accent;

        let matched = ctx.generated_images.get(img_idx);

        let Some(img_meta) = matched else {
            // 서버 미디어 매칭이 없는 경우에도 가짜 googleusercontent URL 대신 안내 칩을 표시한다.
            return container(
                row![
                    Icon::Image.view(16.0, text_secondary),
                    text(t(loc, "생성된 이미지"))
                        .size(13)
                        .font(font_medium())
                        .color(text_primary),
                    space::horizontal(),
                    text(t(loc, "웹 Gemini에서 보기"))
                        .size(12)
                        .color(text_secondary),
                ]
                .spacing(8)
                .align_y(Alignment::Center),
            )
            .padding([10, 14])
            .max_width(420.0)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_thought)),
                border: Border {
                    radius: 12.0.into(),
                    width: 1.0,
                    color: border_col,
                },
                ..container::Style::default()
            })
            .into();
        };

        let cache_key = generated_image_cache_key(&img_meta.url);
        let title_str = if img_meta.title.trim().is_empty() {
            t(loc, "생성된 이미지").to_string()
        } else {
            img_meta.title.clone()
        };

        let media_body: Element<'a, Message> = if let Some(handle) = ctx.image_cache.get(&cache_key)
        {
            container(
                image(handle.clone())
                    .width(Length::Fill)
                    .height(Length::Fixed(340.0))
                    .content_fit(iced::ContentFit::Contain),
            )
            .padding(6)
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_thought)),
                border: Border {
                    radius: iced::border::Radius {
                        top_left: 13.0,
                        top_right: 13.0,
                        bottom_right: 0.0,
                        bottom_left: 0.0,
                    },
                    ..Border::default()
                },
                ..container::Style::default()
            })
            .into()
        } else if ctx.failed_images.contains(&cache_key) {
            let retry_key = cache_key.clone();
            container(
                column![
                    row![
                        Icon::Image.view(18.0, text_secondary),
                        text(t(loc, "이미지를 불러올 수 없습니다"))
                            .size(13)
                            .color(text_secondary),
                    ]
                    .spacing(8)
                    .align_y(Alignment::Center),
                    button(text(t(loc, "다시 시도")).size(12).color(accent))
                        .on_press(Message::RetryLibraryImage(retry_key))
                        .padding([5, 12])
                        .style(move |_, status| {
                            let hovered = matches!(status, button::Status::Hovered);
                            button::Style {
                                background: Some(Background::Color(if hovered {
                                    bg_hover
                                } else {
                                    bg_card
                                })),
                                text_color: accent,
                                border: Border {
                                    radius: 8.0.into(),
                                    width: 1.0,
                                    color: border_col,
                                },
                                ..button::Style::default()
                            }
                        }),
                ]
                .spacing(10)
                .align_x(Alignment::Center),
            )
            .width(Fill)
            .height(Length::Fixed(150.0))
            .center(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_thought)),
                border: Border {
                    radius: iced::border::Radius {
                        top_left: 13.0,
                        top_right: 13.0,
                        bottom_right: 0.0,
                        bottom_left: 0.0,
                    },
                    ..Border::default()
                },
                ..container::Style::default()
            })
            .into()
        } else if ctx.inflight_images.contains(&cache_key) {
            crate::loading::markdown_image(
                self.palette,
                ctx.loading_phase,
                t(loc, "이미지 불러오는 중..."),
            )
        } else {
            let retry_key = cache_key.clone();
            let unloaded_msg = crate::i18n::pick(
                loc,
                "캐시에서 비워진 이미지",
                "Image not cached",
                "キャッシュされていない画像",
                "图片未缓存",
            );
            container(
                column![
                    row![
                        Icon::Image.view(18.0, text_secondary),
                        text(unloaded_msg).size(13).color(text_secondary),
                    ]
                    .spacing(8)
                    .align_y(Alignment::Center),
                    button(text(t(loc, "다시 시도")).size(12).color(accent))
                        .on_press(Message::RetryLibraryImage(retry_key))
                        .padding([5, 12])
                        .style(move |_, status| {
                            let hovered = matches!(status, button::Status::Hovered);
                            button::Style {
                                background: Some(Background::Color(if hovered {
                                    bg_hover
                                } else {
                                    bg_card
                                })),
                                text_color: accent,
                                border: Border {
                                    radius: 8.0.into(),
                                    width: 1.0,
                                    color: border_col,
                                },
                                ..button::Style::default()
                            }
                        }),
                ]
                .spacing(10)
                .align_x(Alignment::Center),
            )
            .width(Fill)
            .height(Length::Fixed(150.0))
            .center(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_thought)),
                border: Border {
                    radius: iced::border::Radius {
                        top_left: 13.0,
                        top_right: 13.0,
                        bottom_right: 0.0,
                        bottom_left: 0.0,
                    },
                    ..Border::default()
                },
                ..container::Style::default()
            })
            .into()
        };

        let open_url = img_meta.url.clone();
        let footer = container(
            row![
                Icon::Image.view(14.0, accent),
                text(title_str)
                    .size(12.5)
                    .font(font_medium())
                    .color(text_primary),
                space::horizontal(),
                button(
                    row![
                        Icon::Video.view(12.5, text_secondary),
                        text(t(loc, "GIF로 애니메이션")).size(12).color(text_secondary),
                    ]
                    .spacing(4)
                    .align_y(Alignment::Center),
                )
                .on_press(Message::AnimateGeneratedImage(ctx.message_idx, img_idx))
                .padding([4, 9])
                .style(move |_, status| {
                    let hovered = matches!(status, button::Status::Hovered);
                    button::Style {
                        background: if hovered {
                            Some(Background::Color(bg_hover))
                        } else {
                            None
                        },
                        text_color: text_secondary,
                        border: Border {
                            radius: 8.0.into(),
                            ..Border::default()
                        },
                        ..button::Style::default()
                    }
                }),
                button(text(t(loc, "원본 열기")).size(12).color(accent))
                    .on_press(Message::LinkClicked(open_url))
                    .padding([4, 10])
                    .style(move |_, status| {
                        let hovered = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: if hovered {
                                Some(Background::Color(bg_hover))
                            } else {
                                None
                            },
                            text_color: accent,
                            border: Border {
                                radius: 8.0.into(),
                                ..Border::default()
                            },
                            ..button::Style::default()
                        }
                    }),
            ]
            .spacing(7)
            .align_y(Alignment::Center),
        )
        .padding([8, 12])
        .width(Fill);

        container(column![media_body, footer].width(Fill))
            .max_width(480.0)
            .width(Fill)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_card)),
                border: Border {
                    radius: 14.0.into(),
                    width: 1.0,
                    color: border_col,
                },
                ..container::Style::default()
            })
            .into()
    }

    fn render_canvas_card<'a>(
        &self,
        canvas_idx: usize,
        ctx: &RenderContext<'a>,
    ) -> Element<'a, Message> {
        let loc = self.locale;
        let bg_card = self.palette.bg_composer;
        let bg_hover = self.palette.bg_hover;
        let accent = self.palette.accent;
        let accent_soft = self.palette.accent_soft;
        let border_col = self.palette.border;
        let text_strong = self.palette.text_strong;
        let text_secondary = self.palette.text_secondary;

        let art_opt = ctx.artifacts.get(canvas_idx);
        let resolved_idx = canvas_idx;

        let Some(art) = art_opt else {
            return container(
                row![
                    Icon::Canvas.view(16.0, accent),
                    text(t(loc, "Canvas 문서"))
                        .size(13.5)
                        .font(font_medium())
                        .color(text_strong),
                ]
                .spacing(8)
                .align_y(Alignment::Center),
            )
            .padding([12, 16])
            .max_width(460.0)
            .style(move |_| container::Style {
                background: Some(Background::Color(bg_card)),
                border: Border {
                    radius: 14.0.into(),
                    width: 1.0,
                    color: border_col,
                },
                ..container::Style::default()
            })
            .into();
        };

        let title = if art.title.trim().is_empty() {
            t(loc, "Canvas 문서").to_string()
        } else {
            art.title.clone()
        };
        let meta = ctx
            .artifact_metas
            .get(canvas_idx)
            .copied()
            .unwrap_or_else(|| ArtifactRenderMeta::from_artifact(art));
        let line_count = meta.line_count;
        let is_md = meta.is_markdown;
        let lang_label = if !art.language.is_empty() {
            art.language.as_str()
        } else if is_md {
            "Markdown"
        } else {
            ""
        };
        let meta_sub = if !lang_label.is_empty() && line_count > 0 {
            match loc {
                crate::i18n::Locale::Ko => format!("Canvas · {} · {}줄", lang_label, line_count),
                crate::i18n::Locale::En => format!("Canvas · {} · {} lines", lang_label, line_count),
                crate::i18n::Locale::Ja => format!("Canvas · {} · {}行", lang_label, line_count),
                crate::i18n::Locale::Zh => format!("Canvas · {} · {} 行", lang_label, line_count),
            }
        } else if !lang_label.is_empty() {
            format!("Canvas · {}", lang_label)
        } else if line_count > 0 {
            match loc {
                crate::i18n::Locale::Ko => format!("Canvas · {}줄", line_count),
                crate::i18n::Locale::En => format!("Canvas · {} lines", line_count),
                crate::i18n::Locale::Ja => format!("Canvas · {}行", line_count),
                crate::i18n::Locale::Zh => format!("Canvas · {} 行", line_count),
            }
        } else {
            "Canvas".to_string()
        };

        let icon_badge = container(Icon::Canvas.view(18.0, accent))
            .width(Length::Fixed(36.0))
            .height(Length::Fixed(36.0))
            .center(Length::Fixed(36.0))
            .style(move |_| container::Style {
                background: Some(Background::Color(accent_soft)),
                border: Border {
                    radius: 10.0.into(),
                    ..Border::default()
                },
                ..container::Style::default()
            });

        let mut actions = row![].spacing(6).align_y(Alignment::Center);
        if !art.content.is_empty() {
            let open_label = if is_md {
                t(loc, "문서 보기")
            } else {
                t(loc, "코드 보기")
            };
            actions = actions.push(
                button(text(open_label).size(12).color(text_strong))
                    .on_press(Message::OpenCanvasPreview(ctx.message_idx, resolved_idx))
                    .padding([6, 12])
                    .style(move |_, status| {
                        let hovered = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if hovered {
                                bg_hover
                            } else {
                                accent_soft
                            })),
                            text_color: text_strong,
                            border: Border {
                                radius: 10.0.into(),
                                ..Border::default()
                            },
                            ..button::Style::default()
                        }
                    }),
            );
        }

        if meta.is_html && !art.content.is_empty() {
            actions = actions.push(
                button(text(t(loc, "브라우저에서 실행")).size(12).color(accent))
                    .on_press(Message::RunCanvasHtml(ctx.message_idx, resolved_idx))
                    .padding([6, 12])
                    .style(move |_, status| {
                        let hovered = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if hovered {
                                bg_hover
                            } else {
                                Color::TRANSPARENT
                            })),
                            text_color: accent,
                            border: Border {
                                radius: 10.0.into(),
                                width: 1.0,
                                color: border_col,
                            },
                            ..button::Style::default()
                        }
                    }),
            );
        } else if !art.url.is_empty() {
            actions = actions.push(
                button(text(t(loc, "웹에서 열기")).size(12).color(accent))
                    .on_press(Message::LinkClicked(art.url.clone()))
                    .padding([6, 12])
                    .style(move |_, status| {
                        let hovered = matches!(status, button::Status::Hovered);
                        button::Style {
                            background: Some(Background::Color(if hovered {
                                bg_hover
                            } else {
                                Color::TRANSPARENT
                            })),
                            text_color: accent,
                            border: Border {
                                radius: 10.0.into(),
                                width: 1.0,
                                color: border_col,
                            },
                            ..button::Style::default()
                        }
                    }),
            );
        }

        container(
            row![
                icon_badge,
                column![
                    text(title)
                        .size(14)
                        .font(font_semibold())
                        .color(text_strong),
                    text(meta_sub).size(12).color(text_secondary),
                ]
                .spacing(2),
                space::horizontal(),
                actions,
            ]
            .spacing(12)
            .align_y(Alignment::Center),
        )
        .padding([12, 16])
        .max_width(580.0)
        .width(Fill)
        .style(move |_| container::Style {
            background: Some(Background::Color(bg_card)),
            border: Border {
                radius: 14.0.into(),
                width: 1.0,
                color: border_col,
            },
            ..container::Style::default()
        })
        .into()
    }

    fn render_image<'a>(
        &self,
        settings: markdown::Settings,
        url: &'a markdown::Uri,
        title: &'a str,
        alt: &markdown::Text,
    ) -> Element<'a, Message> {
        let label = if !title.trim().is_empty() {
            title.to_string()
        } else {
            let alt_str: String = alt
                .spans(settings.style)
                .iter()
                .map(|sp| sp.text.as_ref())
                .collect();
            if alt_str.trim().is_empty() {
                url.clone()
            } else {
                alt_str
            }
        };
        let bg = self.palette.bg_chip;
        let bg_hover = self.palette.bg_hover;
        let border_col = self.palette.border_subtle;
        let fg = self.palette.accent;

        button(
            row![
                Icon::Image.view(14.0, fg),
                text(label).size(13).color(fg),
            ]
            .spacing(6)
            .align_y(Alignment::Center),
        )
        .on_press(Message::LinkClicked(url.clone()))
        .padding([6, 12])
        .style(move |_, status| {
            let hovered = matches!(status, button::Status::Hovered);
            button::Style {
                background: Some(Background::Color(if hovered { bg_hover } else { bg })),
                text_color: fg,
                border: Border {
                    radius: 8.0.into(),
                    width: 1.0,
                    color: border_col,
                },
                ..button::Style::default()
            }
        })
        .into()
    }
}

impl<'a, 'p: 'a> markdown::Viewer<'a, Message> for GeminiMarkdownViewer<'p> {
    fn on_link_click(url: markdown::Uri) -> Message {
        Message::LinkClicked(url)
    }

    fn image(
        &self,
        settings: markdown::Settings,
        url: &'a markdown::Uri,
        title: &'a str,
        alt: &markdown::Text,
    ) -> Element<'a, Message> {
        self.render_image(settings, url, title, alt)
    }

    fn heading(
        &self,
        settings: markdown::Settings,
        level: &'a markdown::HeadingLevel,
        text_item: &'a markdown::Text,
        index: usize,
    ) -> Element<'a, Message> {
        self.render_heading(settings, level, text_item, index)
    }

    fn paragraph(
        &self,
        settings: markdown::Settings,
        text_item: &markdown::Text,
    ) -> Element<'a, Message> {
        self.render_paragraph(settings, text_item)
    }

    fn code_block(
        &self,
        settings: markdown::Settings,
        language: Option<&'a str>,
        code: &'a str,
        lines: &'a [markdown::Text],
    ) -> Element<'a, Message> {
        self.render_code_block(settings, language, code, lines, 0)
    }

    fn unordered_list(
        &self,
        settings: markdown::Settings,
        bullets: &'a [markdown::Bullet],
    ) -> Element<'a, Message> {
        let mut cursor = 0usize;
        self.render_unordered_list(settings, bullets, 0, &mut cursor)
    }

    fn ordered_list(
        &self,
        settings: markdown::Settings,
        start: u64,
        bullets: &'a [markdown::Bullet],
    ) -> Element<'a, Message> {
        let mut cursor = 0usize;
        self.render_ordered_list(settings, start, bullets, 0, &mut cursor)
    }

    fn quote(
        &self,
        settings: markdown::Settings,
        contents: &'a [markdown::Item],
    ) -> Element<'a, Message> {
        let mut cursor = 0usize;
        self.render_quote(settings, contents, 0, &mut cursor)
    }

    fn rule(&self, _settings: markdown::Settings) -> Element<'a, Message> {
        self.render_rule()
    }

    fn table(
        &self,
        settings: markdown::Settings,
        columns: &'a [markdown::Column],
        rows: &'a [markdown::Row],
    ) -> Element<'a, Message> {
        self.render_table(settings, columns, rows)
    }
}

#[cfg(test)]
mod tests {
    use super::{
        MarkdownBlock, ParsedMarkdown, is_parenthesized_citation_span, preprocess_markdown,
        split_cell_br_lines,
    };
    use iced::widget::markdown;

    #[test]
    fn 라이트_코드_토큰_색은_밝은_표면에서_읽힌다() {
        use super::light_code_token_color;
        use crate::theme::AppTheme;
        use iced::Color;

        fn linear(v: f32) -> f32 {
            if v <= 0.04045 { v / 12.92 } else { ((v + 0.055) / 1.055).powf(2.4) }
        }
        fn rel_lum(c: Color) -> f32 {
            0.2126 * linear(c.r) + 0.7152 * linear(c.g) + 0.0722 * linear(c.b)
        }
        fn contrast(a: Color, b: Color) -> f32 {
            let (hi, lo) = if rel_lum(a) > rel_lum(b) { (a, b) } else { (b, a) };
            (rel_lum(hi) + 0.05) / (rel_lum(lo) + 0.05)
        }

        let pal = AppTheme::fallback(false);
        // Base16 Ocean 의 구문 강조 토큰 전부 + 팔레트에 없는 임의의 파스텔 색.
        let tokens = [
            0xbf616a, 0xd08770, 0xebcb8b, 0xa3be8c, 0x96b5b4, 0x8fa1b3, 0xb48ead, 0xab7967,
            0x65737e, 0xc0c5ce, 0xa7adba, 0xffd1dc, 0xb5ead7,
        ];
        for token in tokens {
            let src = Color::from_rgb8((token >> 16) as u8, (token >> 8) as u8, token as u8);
            let mapped = light_code_token_color(src, pal.text_code);
            let ratio = contrast(mapped, pal.bg_code);
            assert!(ratio >= 4.3, "#{token:06x} 대비 {ratio:.2}");
        }
        // 키워드는 보라, 문자열은 초록처럼 색의 의미(계열)는 유지된다.
        let keyword = light_code_token_color(Color::from_rgb8(0xb4, 0x8e, 0xad), pal.text_code);
        assert!(keyword.b > keyword.g && keyword.r > keyword.g);
        let string = light_code_token_color(Color::from_rgb8(0xa3, 0xbe, 0x8c), pal.text_code);
        assert!(string.g > string.r && string.g > string.b);
        // 이미 어두운 색은 건드리지 않는다.
        let dark = Color::from_rgb8(0x2b, 0x30, 0x3b);
        assert_eq!(light_code_token_color(dark, pal.text_code), dark);
    }

    #[test]
    fn 한글_구두점_인접_볼드_파싱_보정() {
        let src = "**엔트로픽(Anthropic)**이 상장했고 가**“강화학습”**을 도입했습니다.";
        let processed = preprocess_markdown(src);
        assert!(processed.contains(")\u{200B}**이"));
        assert!(processed.contains("가**\u{200B}“강화학습”\u{200B}**을"));

        let content = markdown::Content::parse(&processed);
        let style = markdown::Style::from_palette(iced::Theme::Light.palette());
        let Some(markdown::Item::Paragraph(p)) = content.items().first() else {
            panic!("문단 아이템이 생성되어야 합니다");
        };
        let rendered: String = p.spans(style).iter().map(|s| s.text.as_ref()).collect();
        assert!(
            !rendered.contains("**"),
            "볼드 기호가 원문 그대로 노출되면 안 됩니다: {rendered}"
        );
    }

    #[test]
    fn 코드블록과_인라인코드는_전처리에서_보존() {
        let src = "본문 `**코드(괄호)**가` 끝\n```rust\nlet s = \"**유지(괄호)**함\";\n```\n";
        let processed = preprocess_markdown(src);
        assert_eq!(processed, src);
    }

    #[test]
    fn 일반_볼드는_불필요한_문자_없이_유지() {
        let src = "**무슨 일인지 (핵심 요약):** 일반 텍스트와 **강조** 문장입니다.";
        let processed = preprocess_markdown(src);
        assert_eq!(processed, src);
    }

    #[test]
    fn gfm_표와_셀_내부_br_줄바꿈_파싱() {
        let src = "요약입니다.\n\n| 구분 | 설명 |\n| --- | :--- |\n| **1. 단순 조회**<br>`README.md` 점검 | 첫째 줄<br/>둘째 줄 |\n\n끝.";
        let parsed = ParsedMarkdown::parse(src);
        assert_eq!(parsed.blocks.len(), 3);
        let MarkdownBlock::Table(tbl) = &parsed.blocks[1] else {
            panic!("가운데 블록이 Table이어야 합니다");
        };
        assert_eq!(tbl.headers.len(), 2);
        assert_eq!(tbl.rows.len(), 1);
        assert_eq!(tbl.rows[0][0].len(), 2);
        assert_eq!(tbl.rows[0][1].len(), 2);

        // 인라인 코드 내부의 `<br>`은 줄바꿈으로 쪼개지 않아야 한다
        assert_eq!(split_cell_br_lines("`<br>` 유지<br/>다음 줄"), vec!["`<br>` 유지", "다음 줄"]);
    }

    #[test]
    fn 생성_이미지와_canvas_플레이스홀더_분리() {
        let src = "결과입니다.\n\nhttp://googleusercontent.com/image_generation_content/0_868\n\n앱도 만들었습니다.\nhttp://googleusercontent.com/immersive_entry_chip/0\n";
        let parsed = ParsedMarkdown::parse(src);
        assert_eq!(parsed.image_ref_count, 1);
        assert_eq!(parsed.canvas_ref_count, 1);
        assert!(parsed
            .blocks
            .iter()
            .any(|b| matches!(b, MarkdownBlock::GeneratedImageRef(0))));
        assert!(parsed
            .blocks
            .iter()
            .any(|b| matches!(b, MarkdownBlock::CanvasRef(0))));
    }

    #[test]
    fn 괄호_출처_링크와_일반_본문_링크_구분() {
        let src = "[공식 문서](https://example.com)를 참고하세요 ([와우테일](https://wowtale.net), [연합뉴스](https://yna.co.kr)).";
        let content = markdown::Content::parse(src);
        let style = markdown::Style::from_palette(iced::Theme::Light.palette());
        let Some(markdown::Item::Paragraph(p)) = content.items().first() else {
            panic!("문단이 생성되어야 합니다");
        };
        let spans: Vec<_> = p.spans(style).iter().cloned().collect();
        let link_flags: Vec<(String, bool)> = spans
            .iter()
            .enumerate()
            .filter(|(_, s)| s.link.is_some())
            .map(|(i, s)| (s.text.to_string(), is_parenthesized_citation_span(&spans, i)))
            .collect();

        assert_eq!(
            link_flags,
            vec![
                ("공식 문서".to_string(), false),
                ("와우테일".to_string(), true),
                ("연합뉴스".to_string(), true),
            ]
        );
    }

    #[test]
    fn 일반_본문_br_줄바꿈_변환과_코드_내_보존() {
        let src = "첫째 줄<br>• 둘째 줄<BR />셋째 줄<br>\n넷째 줄 `inline <br> keep`\n```html\n<div><br/></div>\n```\n";
        let processed = preprocess_markdown(src);
        assert!(processed.contains("첫째 줄  \n• 둘째 줄  \n셋째 줄  \n넷째 줄"));
        assert!(processed.contains("`inline <br> keep`"));
        assert!(processed.contains("<div><br/></div>"));
    }

    #[test]
    fn 짧은_표_열_너비가_가용_폭_이내로_유지() {
        let src = "| 항목 | 값 |\n| --- | ---: |\n| A | 10 |\n| B | 20 |\n";
        let parsed = ParsedMarkdown::parse(src);
        let MarkdownBlock::Table(tbl) = &parsed.blocks[0] else {
            panic!("표 블록이어야 합니다");
        };
        let total: f32 = tbl.col_widths.iter().sum();
        assert!(
            total <= 685.0,
            "짧은 표의 전체 폭({total})이 가용 폭 이내여야 합니다"
        );
    }

    #[test]
    fn 마크다운_canvas_아티팩트_판별() {
        use super::is_markdown_artifact;
        use crate::ipc::TurnArtifact;

        let report = TurnArtifact {
            id: String::new(),
            title: "심층 리포트".into(),
            language: String::new(),
            content: "# **2026년 복합기 비교**\n\n본문 요약입니다.".into(),
            url: String::new(),
        };
        assert!(is_markdown_artifact(&report));

        let html = TurnArtifact {
            id: String::new(),
            title: "게임".into(),
            language: String::new(),
            content: "<!DOCTYPE html><html><body>hi</body></html>".into(),
            url: String::new(),
        };
        assert!(!is_markdown_artifact(&html));

        let py = TurnArtifact {
            id: String::new(),
            title: "script.py".into(),
            language: "python".into(),
            content: "# comment\nprint('hi')".into(),
            url: String::new(),
        };
        assert!(!is_markdown_artifact(&py));
    }

    #[test]
    fn 다중_블록_후_끝_문단_증분_push_delta_및_지연_재파싱() {
        let initial = "| 항목 | 값 |\n| --- | --- |\n| A | 1 |\n\n설명 시작: ";
        let mut parsed = ParsedMarkdown::parse(initial);
        assert_eq!(parsed.blocks.len(), 2);

        // 표 뒤 일반 텍스트 청크는 전체 재파싱 없이 끝 Rich 블록에 O(delta) 증분 반영
        let full1 = format!("{initial}안녕하세요");
        let deferred = parsed.push_delta(false, "안녕하세요", &full1, true);
        assert!(!deferred);
        assert_eq!(parsed.blocks.len(), 2);

        // 구조 변경 토큰(`*`)이 들어오고 defer_reparse=true면 재파싱을 지연하고 true 반환
        let full2 = format!("{full1} **강조**");
        let deferred2 = parsed.push_delta(false, " **강조**", &full2, true);
        assert!(deferred2);

        // defer_reparse=false면 즉시 재파싱해 정상 반영
        let deferred3 = parsed.push_delta(false, " 끝", &format!("{full2} 끝"), false);
        assert!(!deferred3);
        assert_eq!(parsed.blocks.len(), 2);
    }

    #[test]
    fn 표와_코드블록_인덱스_기반_원문_조회() {
        let src = "머리글\n\n| A | B |\n| --- | --- |\n| 1 | 2 |\n\n```rust\nfn a() {}\n```\n\n중간\n\n```python\nprint(1)\n```\n";
        let parsed = ParsedMarkdown::parse(src);
        assert_eq!(parsed.blocks.len(), 3);

        let tbl_raw = parsed
            .table_raw_markdown(1)
            .expect("1번 블록은 표 원문을 반환해야 합니다");
        assert!(tbl_raw.contains("| A | B |"));
        assert!(parsed.table_raw_markdown(0).is_none());

        let code0 = parsed
            .code_block_text(2, 0)
            .expect("2번 블록 0번째 코드 블록이 있어야 합니다");
        assert_eq!(code0.trim(), "fn a() {}");

        let code1 = parsed
            .code_block_text(2, 1)
            .expect("2번 블록 1번째 코드 블록이 있어야 합니다");
        assert_eq!(code1.trim(), "print(1)");

        assert!(parsed.code_block_text(2, 2).is_none());
    }

    #[test]
    fn 청크_경계_br_태그와_이미지_플레이스홀더_분할_감지() {
        let mut parsed = ParsedMarkdown::parse("첫 줄<");
        let full1 = "첫 줄<Br/>둘째 줄";
        // `<`와 `Br/>`가 서로 다른 청크로 분할되어도 대소문자 무관하게 구조 변경으로 감지해야 한다.
        assert!(parsed.push_delta(false, "Br/>둘째 줄", full1, true));

        let mut img_parsed =
            ParsedMarkdown::parse("이미지: http://googleusercontent.com/image_generation_");
        let full2 = "이미지: http://googleusercontent.com/image_generation_content/0";
        assert!(img_parsed.push_delta(false, "content/0", full2, true));
    }

    #[test]
    fn 대형_코드블록_파싱과_원문_복사_정합성() {
        let mut src = String::from("```rust\n");
        for i in 1..=120 {
            src.push_str(&format!("let v_{i} = {i};\n"));
        }
        src.push_str("```\n");

        let parsed = ParsedMarkdown::parse(&src);
        let code = parsed
            .code_block_text(0, 0)
            .expect("대형 코드블록 원문 조회가 가능해야 합니다");
        assert!(code.contains("let v_1 = 1;"));
        assert!(code.contains("let v_120 = 120;"));
        assert_eq!(code.lines().count(), 120);
    }

    #[test]
    fn 괄호_안_url_링크는_인용으로_축소하지_않고_일반_링크로_유지() {
        use iced::widget::text::Span;
        let spans = vec![
            Span::new("영상 보기 ("),
            Span::new("https://www.youtube.com/watch?v=23egfamDaWA")
                .link("https://www.youtube.com/watch?v=23egfamDaWA".to_string()),
            Span::new(")"),
        ];
        assert!(!is_parenthesized_citation_span(&spans, 1));

        let cite_spans = vec![
            Span::new("요약 ("),
            Span::new("와우테일").link("https://wowtale.net".to_string()),
            Span::new(")"),
        ];
        assert!(is_parenthesized_citation_span(&cite_spans, 1));
    }

    #[test]
    fn canvas_아티팩트_사전계산_메타데이터_정확성() {
        use super::ArtifactRenderMeta;
        use crate::ipc::TurnArtifact;

        let md_art = TurnArtifact {
            id: "a1".into(),
            title: "리포트".into(),
            language: String::new(),
            content: "# 제목\n\n본문 1줄\n본문 2줄".into(),
            url: String::new(),
        };
        let md_meta = ArtifactRenderMeta::from_artifact(&md_art);
        assert_eq!(md_meta.line_count, 4);
        assert!(md_meta.is_markdown);
        assert!(!md_meta.is_html);

        let html_art = TurnArtifact {
            id: "a2".into(),
            title: "데모".into(),
            language: String::new(),
            content: "<!DOCTYPE html>\n<html>\n<body>hi</body>\n</html>".into(),
            url: String::new(),
        };
        let html_meta = ArtifactRenderMeta::from_artifact(&html_art);
        assert_eq!(html_meta.line_count, 4);
        assert!(!html_meta.is_markdown);
        assert!(html_meta.is_html);
    }

    #[test]
    fn 인라인_코드_음영_패딩은_인접_문자를_침범하지_않는다() {
        use super::inline_code_padding_for_span;
        use iced::widget::text::Span;

        // 앞뒤 공백이 있는 경우에만 약간의 가로 여백 허용, 상하 여백은 0
        let spaced = vec![
            Span::new("파일 "),
            Span::new("markdown_view.rs"),
            Span::new(" 점검"),
        ];
        let p_spaced = inline_code_padding_for_span(&spaced, 1);
        assert_eq!(p_spaced.top, 0.0);
        assert_eq!(p_spaced.bottom, 0.0);
        assert_eq!(p_spaced.left, 2.0);
        assert_eq!(p_spaced.right, 2.0);

        // 한글 조사나 괄호가 바로 붙은 쪽은 패딩 0으로 글자 침범 방지
        let tight = vec![
            Span::new("("),
            Span::new("theme.rs"),
            Span::new(")에서"),
        ];
        let p_tight = inline_code_padding_for_span(&tight, 1);
        assert_eq!(p_tight.left, 0.0);
        assert_eq!(p_tight.right, 0.0);

        // 앞은 공백, 뒤는 조사(`에서`)인 흔한 한국어 패턴
        let ko_particle = vec![
            Span::new("파일 "),
            Span::new("theme.rs"),
            Span::new("에서 수정"),
        ];
        let p_ko = inline_code_padding_for_span(&ko_particle, 1);
        assert_eq!(p_ko.left, 2.0);
        assert_eq!(p_ko.right, 0.0);
    }

    #[test]
    fn 일반_표는_가로스크롤_없이_비율_채움_넓은_표만_스크롤() {
        let normal = "| 항목 | 설명 | 비고 |\n| --- | --- | --- |\n| A | 일반 설명 | OK |\n";
        let parsed = ParsedMarkdown::parse(normal);
        let MarkdownBlock::Table(tbl) = &parsed.blocks[0] else {
            panic!("표 블록이어야 합니다");
        };
        assert!(!tbl.needs_hscroll);
        assert_eq!(tbl.col_portions.len(), 3);
        assert!(tbl.col_portions.iter().all(|&p| p >= 1));

        let wide = "| C1 | C2 | C3 | C4 | C5 | C6 |\n| --- | --- | --- | --- | --- | --- |\n| 1 | 2 | 3 | 4 | 5 | 6 |\n";
        let parsed_wide = ParsedMarkdown::parse(wide);
        let MarkdownBlock::Table(tbl_wide) = &parsed_wide.blocks[0] else {
            panic!("넓은 표 블록이어야 합니다");
        };
        assert!(tbl_wide.needs_hscroll);
    }

    #[test]
    fn action_card_content_placeholder_is_stripped_into_action_card_ref() {
        let src = "\nF\n\nhttp://googleusercontent.com/action_card_content/1699684628081590327\n";
        let parsed = ParsedMarkdown::parse(src);
        assert!(parsed.has_action_card_ref());
        assert_eq!(parsed.action_card_ref_count, 1);
        assert!(
            parsed
                .blocks
                .iter()
                .any(|b| matches!(b, MarkdownBlock::ActionCardRef))
        );

        let mut streaming = ParsedMarkdown::empty();
        let dirty = streaming.push_delta(
            false,
            "http://googleusercontent.com/action_card_content/42",
            "확인 필요\nhttp://googleusercontent.com/action_card_content/42",
            false,
        );
        assert!(!dirty);
        assert!(streaming.has_action_card_ref());
    }
}
