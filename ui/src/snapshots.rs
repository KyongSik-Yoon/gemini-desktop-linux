//! 헤드리스 UI 스냅샷 하네스.
//!
//! 실제 창·데몬·계정 없이 `App::view()`를 소프트웨어 렌더러로 그려 PNG로 떨어뜨린다.
//! 화면을 고친 뒤 눈으로 확인하거나, 화면이 없는 CI 러너에서 변경 전후를 비교할 때 쓴다.
//! `GEMINI_UI_SNAPSHOT_DIR`가 없으면 아무것도 하지 않으므로 일반 `cargo test`에는 영향이 없다.
//!
//! ```sh
//! GEMINI_UI_SNAPSHOT_DIR=/tmp/gemini-ui-shots cargo test snapshots
//! # 특정 화면만: GEMINI_UI_SNAPSHOT_ONLY=chat,settings
//! ```

use std::path::PathBuf;

use iced::{Size, window};
use iced_test::Simulator;
use serde::de::DeserializeOwned;
use serde_json::json;

use crate::i18n::Locale;
use crate::theme::{AppTheme, ThemeMode, font_regular};
use crate::{ActiveSection, App, ChatMessage};

const WINDOW: (f32, f32) = (1230.0, 1390.0);

fn out_dir() -> Option<PathBuf> {
    std::env::var_os("GEMINI_UI_SNAPSHOT_DIR").map(PathBuf::from)
}

fn wanted(name: &str) -> bool {
    match std::env::var("GEMINI_UI_SNAPSHOT_ONLY") {
        Ok(only) if !only.trim().is_empty() => only.split(',').any(|p| name.contains(p.trim())),
        _ => true,
    }
}

fn de<T: DeserializeOwned>(value: serde_json::Value) -> T {
    serde_json::from_value(value).expect("스냅샷용 샘플 데이터 역직렬화")
}

const SAMPLE_ANSWER: &str = "## 피보나치 구현\n\n반복문으로 풀면 **O(n)** 시간에 끝납니다. `checked_add`로 넘침을 잡고, \
넘치면 `None`을 돌려줍니다.\n\n```rust\n/// n번째 피보나치 수. u64 범위를 넘으면 None.\npub fn fib(n: u32) -> Option<u64> {\n    let (mut a, mut b) = (0u64, 1u64);\n    for _ in 0..n {\n        let next = a.checked_add(b)?; // 넘침 검사\n        a = b;\n        b = next;\n    }\n    Some(a)\n}\n```\n\n바꾼 부분만 보면 이렇습니다.\n\n```diff\n- let next = a + b;\n+ let next = a.checked_add(b)?;\n  a = b;\n```\n\n한 줄이 아주 긴 명령은 가로로 스크롤됩니다.\n\n```bash\ncargo test --manifest-path ui/Cargo.toml --all-targets --no-fail-fast -- --nocapture --test-threads=1 2>&1 | tee /tmp/gemini-ui-test.log | grep -E 'test result|panicked|FAILED' # 아주 긴 한 줄\n```\n\n| 입력 | 결과 | 비고 |\n| --- | --- | --- |\n| `fib(10)` | `Some(55)` | 정상 |\n| `fib(93)` | `Some(12200160415121876738)` | u64 마지막 값 |\n| `fib(94)` | `None` | 넘침 |\n\n1. 작은 입력은 그대로 계산합니다.\n2. 큰 입력은 `u128`이나 `num-bigint`로 넘깁니다.\n\n> 참고: 재귀 구현은 호출 깊이가 깊어지면 느려집니다.\n";

/// 데몬·계정 없이도 실제 사용 화면과 같은 상태가 되도록 가짜 데이터를 채운 앱을 만든다.
fn sample_app(mode: ThemeMode) -> App {
    let (mut app, _) = App::new(true);
    app.theme_mode = mode;
    app.palette = AppTheme::load_with_mode(mode, false);
    app.cached_iced_theme = app.palette.to_iced_theme();
    app.daemon_connected = true;
    app.daemon_connecting = false;
    app.daemon_label = "연결됨".into();
    app.window_width = WINDOW.0;
    app.window_height = WINDOW.1;
    app.conversations_loading = false;
    app.models_loading = false;
    app.profile = de(json!({
        "name": "김하늘", "given_name": "하늘", "email": "haneul@example.com",
        "tier": "Google AI Pro", "device_name": "sample-laptop"
    }));
    app.devices = de(json!([
        {"device_id": "dev-a", "device_name": "sample-laptop", "remote_enabled": true, "tool_count": 12,
         "folders": ["/home/haneul/projects"]},
        {"device_id": "dev-b", "device_name": "office-desktop", "remote_enabled": false, "tool_count": 0}
    ]));
    app.selected_device_id = Some("dev-a".into());
    app.remote_status = de(json!({
        "device_id": "dev-a", "device_name": "sample-laptop", "remote_enabled": true,
        "punctual_connected": true, "tool_count": 12,
        "connected_folders": ["/home/haneul/projects"]
    }));
    app.models = de(json!([
        {"id": "fast", "title": "빠른 모드", "description": "일상적인 작업을 빠르게", "title_for_picker": "빠른 모드",
         "description_for_picker": "일상적인 작업을 빠르게", "in_picker": true},
        {"id": "think", "title": "사고 모드", "description": "복잡한 문제를 깊이 있게", "title_for_picker": "사고 모드",
         "description_for_picker": "복잡한 문제를 깊이 있게", "in_picker": true, "supports_thinking": true},
        {"id": "pro", "title": "Pro", "description": "고급 수학·코딩", "title_for_picker": "Pro",
         "description_for_picker": "고급 수학·코딩", "in_picker": true, "requires_advanced": true,
         "supports_thinking": true}
    ]));
    app.selected_model_id = Some("think".into());
    app.conversations = de(json!([
        {"conversation_id": "c1", "title": "러스트 피보나치 구현", "pinned": true, "timestamp_unix": 1796900000},
        {"conversation_id": "c2", "title": "주간 회의록 요약과 후속 조치 정리", "has_unread": true, "timestamp_unix": 1796890000},
        {"conversation_id": "c3", "title": "원격 저장소 정리 작업", "is_agent_chat": true, "in_progress": true,
         "timestamp_unix": 1796880000},
        {"conversation_id": "c4", "title": "여행 일정 짜기", "timestamp_unix": 1796800000},
        {"conversation_id": "c5", "title": "A very long English conversation title that should be elided nicely",
         "timestamp_unix": 1796700000}
    ]));
    app.bots = de(json!([
        {"id": "g1", "name": "코딩 파트너", "description": "코드 리뷰와 디버깅을 돕습니다", "is_custom": false},
        {"id": "g2", "name": "글쓰기 도우미", "description": "문장을 다듬어 줍니다", "is_custom": true}
    ]));
    app.notebooks = de(json!([
        {"id": "n1", "title": "제품 리서치", "emoji": "📚", "description": "경쟁 제품 조사",
         "source_count": 4, "updated_at_unix": 1796890000},
        {"id": "n2", "title": "회의 메모", "emoji": "📝", "source_count": 1, "updated_at_unix": 1796800000}
    ]));
    app.schedules = de(json!([
        {"id": "s1", "title": "아침 뉴스 브리핑", "prompt": "오늘의 주요 기술 뉴스를 요약해 줘",
         "schedule_type": "daily", "time_of_day": "08:00", "schedule_desc": "매일 08:00", "enabled": true,
         "last_run_unix": 1796870000, "last_status": "succeeded", "last_excerpt": "오늘의 주요 소식 5건을 정리했습니다."},
        {"id": "s2", "title": "주간 저장소 점검", "prompt": "열린 이슈를 정리해 줘", "schedule_type": "weekly",
         "time_of_day": "09:30", "schedule_desc": "매주 월요일 09:30", "enabled": false, "is_remote": true}
    ]));
    app.recommended_schedules = de(json!([
        {"id": "r1", "title": "하루 일정 요약", "description": "매일 아침 일정을 정리합니다", "prompt": "오늘 일정 요약"},
        {"id": "r2", "title": "주간 회고", "description": "한 주를 돌아봅니다", "prompt": "이번 주 회고"}
    ]));
    app.library_items = de(json!([
        {"id": "l1", "kind": "document", "title": "분기 보고서 초안", "content_preview": "1. 개요\n2. 실적",
         "created_at_unix": 1796890000},
        {"id": "l2", "kind": "code", "title": "fib.rs", "content_preview": "pub fn fib(n: u32) -> Option<u64>",
         "created_at_unix": 1796880000},
        {"id": "l3", "kind": "image", "title": "산 풍경 일러스트", "created_at_unix": 1796870000}
    ]));
    app.usage_info = Some(de(json!({
        "buckets": [
            {"bucket_type": 1, "label": "사고 모드", "used_ratio": 0.42, "reset_at_unix": 1796950000,
             "remaining_val": 58, "max_val": 100},
            {"bucket_type": 2, "label": "Pro", "used_ratio": 0.91, "reset_at_unix": 1796950000,
             "remaining_val": 9, "max_val": 100}
        ],
        "notice_text": "한도는 주기적으로 초기화됩니다."
    })));
    app.skills = de(json!([
        {"skill_id": "k1", "display_name": "코드 리뷰", "description": "변경 사항을 검토합니다", "enabled": true},
        {"skill_id": "k2", "display_name": "회의록 정리", "description": "회의 내용을 요약합니다", "enabled": false,
         "is_draft": true}
    ]));
    app.skills_loaded = true;
    app
}

fn sample_chat(app: &mut App) {
    app.active_conv_id = Some("c1".into());
    app.active_title = "러스트 피보나치 구현".into();
    app.messages.push(ChatMessage::user(
        "러스트로 피보나치 함수를 짜 주고, u64 오버플로는 어떻게 막는지도 알려줘".into(),
        Vec::new(),
    ));
    let mut answer = ChatMessage::model(
        SAMPLE_ANSWER.into(),
        "요청을 나눠 봅니다. 먼저 반복 구현을 쓰고, 넘침은 checked_add 로 처리합니다.".into(),
        "Gemini 3 Pro".into(),
    );
    answer.thoughts_expanded = Some(true);
    answer.worked_secs = Some(5);
    answer.tool_activities = de(json!([
        {"id": "t1", "name": "run_command", "action": "실행", "summary": "cargo test --quiet",
         "tool_name": "run_command"},
        {"id": "t2", "name": "read_file", "action": "읽기", "summary": "ui/src/main.rs", "tool_name": "read_file"}
    ]));
    answer.action_cards = de(json!([
        {"id": "action_1"}
    ]));
    answer.awaiting_input = true;
    answer.follow_up = Some(de(json!({"label": "u128 버전도 보기", "query": "u128 버전도 보여줘"})));
    app.messages.push(answer);
}

/// 짧은 답 아래에 "다음 단계" 제안 단추가 달린 대화.
fn sample_next_steps_chat(app: &mut App) {
    app.messages.push(ChatMessage::user("교토 여행 계획을 짜 줘".into(), Vec::new()));
    let mut answer = ChatMessage::model("이동 직전에 지도에서 경로를 확인하세요.".into(), String::new(), "Gemini 3 Pro".into());
    answer.elicitations = Some(de(json!({"message": "다음 단계", "items": [
        {"label": "기온·폰토초 저녁 맛집 추천받기", "query": "기온·폰토초 저녁 맛집 추천받기"},
        {"label": "아라시야마 주변 카페 찾아보기", "query": "아라시야마 주변 카페 찾아보기"}
    ]})));
    app.messages.push(answer);
}

fn shoot(app: &App, name: &str) {
    shoot_element(app, app.view(window::Id::unique()), name);
}

fn shoot_element(app: &App, view: iced::Element<'_, crate::Message>, name: &str) {
    shoot_sized(view, WINDOW, &app.cached_iced_theme, name);
}

/// 화면 하나를 그 크기대로 그린다. 작은 창(`quick`)도 이것을 쓴다.
pub(crate) fn shoot_sized<M>(view: iced::Element<'_, M>, size: (f32, f32), theme: &iced::Theme, name: &str) {
    let Some(dir) = out_dir() else { return };
    if !wanted(name) {
        return;
    }
    std::fs::create_dir_all(&dir).expect("스냅샷 디렉터리 생성");
    let settings = iced_test::core::Settings {
        default_font: font_regular(),
        ..iced_test::core::Settings::default()
    };
    let mut sim = Simulator::with_size(settings, Size::new(size.0, size.1), view);
    let snapshot = sim.snapshot(theme).expect("스냅샷 렌더링");
    // `matches_image`는 파일이 없을 때만 새로 쓰므로, 매번 최신 화면이 남도록 먼저 지운다.
    if let Ok(entries) = std::fs::read_dir(&dir) {
        for entry in entries.flatten() {
            let file = entry.file_name().to_string_lossy().into_owned();
            if file.starts_with(&format!("{name}-")) && file.ends_with(".png") {
                let _ = std::fs::remove_file(entry.path());
            }
        }
    }
    snapshot
        .matches_image(dir.join(format!("{name}.png")))
        .expect("스냅샷 저장");
}

pub(crate) const MODES: [(ThemeMode, &str); 3] = [
    (ThemeMode::Light, "light"),
    (ThemeMode::Dark, "dark"),
    (ThemeMode::System, "system"),
];

#[test]
fn 채팅_화면_스냅샷() {
    if out_dir().is_none() {
        return;
    }
    for (mode, tag) in MODES {
        let app = sample_app(mode);
        shoot(&app, &format!("welcome-{tag}"));

        let mut app = sample_app(mode);
        sample_chat(&mut app);
        shoot(&app, &format!("chat-{tag}"));

        let mut app = sample_app(mode);
        sample_next_steps_chat(&mut app);
        shoot(&app, &format!("chat-next-steps-{tag}"));

        let mut ac_app = sample_app(mode);
        sample_action_card_chat(&mut ac_app, true);
        shoot(&ac_app, &format!("chat-action-card-{tag}"));

        let mut ac_long_app = sample_app(mode);
        sample_action_card_chat(&mut ac_long_app, true);
        ac_long_app.messages[1].action_cards = de(json!([{
            "id": "card_long",
            "title": "Run deployment command?",
            "description": "Allow Gemini to run this command on your machine?",
            "details_label": "Command",
            "details_body": "bash -lc 'set -euo pipefail\ncargo fmt --check\ncargo test --workspace --all-targets\ncargo clippy --workspace --all-targets -- -D warnings\necho \"checking step 1\"\necho \"checking step 2\"\necho \"checking step 3\"\necho \"checking step 4\"\necho \"checking step 5\"\necho \"checking step 6\"\necho \"checking step 7\"\necho \"checking step 8\"\necho \"checking step 9\"\necho \"checking step 10\"\necho \"checking step 11\"\necho \"checking step 12\"\necho \"TAIL_VISIBLE_CHECK\"'",
            "allow_label": "Allow",
            "allow_reply": "Allow",
            "cancel_label": "Cancel",
            "cancel_reply": "Cancel"
        }]));
        shoot(&ac_long_app, &format!("chat-action-card-long-{tag}"));

        for (name, expanded) in [("folded", false), ("open", true)] {
            let mut app = sample_app(mode);
            sample_working_chat(&mut app, expanded);
            shoot(&app, &format!("chat-working-{name}-{tag}"));
            app.messages[1].raw_text = "I will run the listing first.".into();
            app.messages[1].markdown = crate::markdown_view::ParsedMarkdown::parse(&app.messages[1].raw_text);
            shoot(&app, &format!("chat-working-text-{name}-{tag}"));
        }
        app.error_banner = Some("스트리밍 오류: 연결이 끊어졌습니다".into());
        app.toast = Some(("클립보드에 복사했습니다".into(), 3));
        shoot(&app, &format!("chat-banner-toast-{tag}"));

        // 도우미 카드: 도는 중, 끝남(펼침), 멈춤, 실패
        let mut app = sample_app(mode);
        app.active_conv_id = Some("c1".into());
        app.active_title = "폴더 정리".into();
        app.messages.push(ChatMessage::user("폴더 네 개를 도우미에게 나눠 정리해 줘".into(), Vec::new()));
        let mut answer = ChatMessage::model(String::new(), String::new(), "Gemini 3 Pro".into());
        answer.subagents = de(json!([
            {"conversation_id": "s1", "title": "사진 폴더", "state": 1, "status_text": "Running command"},
            {"conversation_id": "s2", "title": "문서 폴더", "state": 2, "completed": true,
             "summary": "문서 12개를 연도별로 옮겼습니다.\n겹치는 이름은 없었습니다.",
             "tool_activities": [{"id": "t1", "name": "Listing directory", "explanation": "문서 폴더의 내용 목록 확인"}]},
            {"conversation_id": "s3", "title": "내려받기 폴더", "state": 2, "completed": true, "outcome": "stopped",
             "status_text": "Running command"},
            {"conversation_id": "s4", "title": "음악 폴더", "state": 2, "completed": true, "outcome": "failed",
             "status_text": "gRPC 오류 (status=8, msg=quota exceeded)"}
        ]));
        answer.expanded_subagents.insert(1);
        app.messages.push(answer);
        shoot(&app, &format!("chat-subagents-{tag}"));
    }
}

/// 사이드바 하단 프로필 줄은 폭·언어·원격 상태에 따라 글자 길이가 크게 달라진다.
#[test]
fn 사이드바_하단_스냅샷() {
    if out_dir().is_none() {
        return;
    }
    let cases: [(&str, Locale, f32, &str); 5] = [
        ("ko", Locale::Ko, crate::SIDEBAR_DEFAULT_WIDTH, ""),
        ("en-narrow", Locale::En, crate::SIDEBAR_MIN_WIDTH, ""),
        ("en-wide", Locale::En, 360.0, ""),
        ("ko-running", Locale::Ko, crate::SIDEBAR_DEFAULT_WIDTH, "run_command"),
        ("ja-narrow-running", Locale::Ja, crate::SIDEBAR_MIN_WIDTH, "search_files"),
    ];
    for (name, locale, width, tool) in cases {
        let mut app = sample_app(ThemeMode::Light);
        app.locale = locale;
        app.sidebar_width = width;
        app.remote_status.current_tool = tool.into();
        shoot(&app, &format!("footer-{name}"));
    }
}

#[test]
fn 팝오버_스냅샷() {
    if out_dir().is_none() {
        return;
    }
    type Open = fn(&mut App);
    let popovers: [(&str, Open); 9] = [
        ("model-menu", |a| a.model_menu_open = true),
        ("thinking-submenu", |a| {
            a.model_menu_open = true;
            a.thinking_submenu_open = true;
        }),
        ("tools-menu", |a| a.tools_menu_open = true),
        ("more-menu", |a| a.more_menu_open = true),
        ("filter-menu", |a| a.filter_menu_open = true),
        ("settings-menu", |a| a.settings_menu_open = true),
        ("settings-theme-sub", |a| {
            a.settings_menu_open = true;
            a.settings_theme_sub = true;
        }),
        ("conv-menu", |a| a.conv_menu_target = Some("c2".into())),
        ("header-conv-menu", |a| a.header_conv_menu_open = true),
    ];
    for (mode, tag) in MODES {
        for (name, open) in popovers {
            let mut app = sample_app(mode);
            sample_chat(&mut app);
            open(&mut app);
            shoot(&app, &format!("popover-{name}-{tag}"));
        }
        let mut app = sample_app(mode);
        app.device_menu_open = true;
        shoot(&app, &format!("popover-device-menu-{tag}"));
        for (name, in_chat, selected) in [("welcome", false, 0), ("chat", true, 4), ("last", true, 8)] {
            let mut app = mention_app(mode, in_chat);
            app.mention_query = Some(String::new());
            app.mention_selected = selected;
            shoot(&app, &format!("popover-mention-{name}-{tag}"));
        }
    }
}

#[test]
fn 모달_스냅샷() {
    if out_dir().is_none() {
        return;
    }
    for (mode, tag) in MODES {
        let mut app = sample_app(mode);
        sample_chat(&mut app);
        app.settings_modal_open = true;
        shoot(&app, &format!("modal-settings-{tag}"));

        let mut app = sample_app(mode);
        sample_chat(&mut app);
        app.search_modal_open = true;
        app.search_query = "피보나치".into();
        app.search_hits = de(json!([
            {"conversation_id": "c1", "title": "러스트 피보나치 구현",
             "snippet": "반복문으로 풀면 O(n) 시간에 끝납니다", "request_id": "r1"},
            {"conversation_id": "c4", "title": "여행 일정 짜기", "snippet": "피보나치 수열처럼 늘어나는 일정", "request_id": "r2"}
        ]));
        shoot(&app, &format!("modal-search-{tag}"));

        let mut app = sample_app(mode);
        sample_chat(&mut app);
        app.debug_info_msg_idx = Some(1);
        shoot(&app, &format!("modal-debug-info-{tag}"));

        let mut app = sample_app(mode);
        app.active_section = ActiveSection::Notebooks;
        app.notebook_editor_open = true;
        app.editing_notebook = app.notebooks[0].clone();
        shoot(&app, &format!("modal-notebook-editor-{tag}"));
    }
}

#[test]
fn 페이지_스냅샷() {
    if out_dir().is_none() {
        return;
    }
    let pages = [
        ("library", ActiveSection::Library),
        ("images", ActiveSection::Images),
        ("schedules", ActiveSection::Schedules),
        ("student", ActiveSection::Student),
        ("notebooks", ActiveSection::Notebooks),
        ("gems", ActiveSection::GemsHub),
        ("videos", ActiveSection::Videos),
        ("personalize", ActiveSection::Personalize),
        ("usage", ActiveSection::UsageLimits),
    ];
    for (mode, tag) in MODES {
        for (name, section) in &pages {
            let mut app = sample_app(mode);
            app.active_section = section.clone();
            shoot(&app, &format!("page-{name}-{tag}"));
        }
    }
}

/// 컴퓨터 사용: 켜기 확인, 칩, 앱 허락, 제어 막대, 설정.
fn cu_app(mode: ThemeMode, state: serde_json::Value) -> App {
    let mut app = sample_app(mode);
    app.locale = Locale::Ko;
    sample_chat(&mut app);
    app.remote_status.computer_use = de(state);
    app
}

fn cu_asking() -> serde_json::Value {
    json!({"enabled": true, "eligibility": "yes", "pending":
        {"id": "7", "session_id": "c1", "app": {"id": "calc", "name": "Calculator"}}})
}

fn cu_running(control: &str) -> serde_json::Value {
    json!({"enabled": true, "eligibility": "yes", "active": true,
        "session_id": "c1", "control": control, "request_kind": "password_field"})
}

fn shoot_computer_use(mode: ThemeMode, tag: &str) {
    use crate::computer_use::{AppList, Prompt};
    let mut app = cu_app(mode, json!({"enabled": false, "eligibility": "no"}));
    app.tools_menu_open = true;
    shoot(&app, &format!("cu-menu-{tag}"));
    app.tools_menu_open = false;
    app.computer_use.prompt = Some(Prompt::Enable { send: false });
    shoot(&app, &format!("cu-enable-{tag}"));

    let mut app = cu_app(mode, json!({"enabled": true, "eligibility": "yes"}));
    app.computer_use.attached = true;
    shoot(&app, &format!("cu-chip-{tag}"));

    app.composer_mode = crate::ComposerMode::Task;
    app.composer_has_text = true;
    shoot(&app, &format!("cu-chip-task-{tag}"));

    let mut app = cu_app(mode, cu_asking());
    app.computer_use.risks_open = true;
    shoot(&app, &format!("cu-consent-{tag}"));
    for control in ["gemini", "requested", "user"] {
        let mut app = cu_app(mode, cu_running(control));
        app.remote_status.current_tool = "click".into();
        shoot(&app, &format!("cu-bar-{control}-{tag}"));
    }

    let mut app = cu_app(mode, json!({"enabled": true, "eligibility": "no",
        "allowed_apps": [{"id": "calc", "name": "Calculator"}], "blocked_apps": [{"id": "slack", "name": "Slack"}]}));
    app.settings_modal_open = true;
    app.computer_use.picker = Some(AppList::Allowed);
    app.computer_use.apps = de(json!([{"id": "chromium", "name": "Chromium"}, {"id": "files", "name": "Files"}]));
    shoot(&app, &format!("cu-settings-{tag}"));
    // 창에서는 스크롤 아래에 있는 앱 목록까지 보려고 카드만 따로 그린다.
    shoot_element(&app, app.view_computer_use_settings(), &format!("cu-settings-card-{tag}"));
    for (name, has_key) in [("nokey", false), ("key", true)] {
        let mut app = cu_app(mode, json!({"enabled": true, "eligibility": "yes", "fast_mode": true,
            "live": {"has_key": has_key, "runs": 21, "usd": 0.424}}));
        if !has_key {
            app.computer_use.live_key.error = Some("API 키가 맞지 않습니다. 설정 > 컴퓨터 사용에서 다시 넣어 주세요".into());
        }
        shoot_element(&app, app.view_computer_use_settings(), &format!("cu-fast-{name}-{tag}"));
    }
    let plan = cu_app(mode, json!({"enabled": true, "eligibility": "yes", "fast_mode": true, "fast_plan": true, "a11y_on": true,
        "live": {"has_key": true, "runs": 21, "usd": 0.424}}));
    shoot_element(&plan, plan.view_computer_use_settings(), &format!("cu-plan-{tag}"));
    for (name, need, has_key) in [("nokey", "key", false), ("noext", "extension", false), ("key", "", true)] {
        let app = cu_app(mode, json!({"enabled": true, "eligibility": "yes", "chrome": true,
            "chrome_has_key": has_key, "chrome_need": need}));
        shoot_element(&app, app.view_computer_use_settings(), &format!("cu-chrome-{name}-{tag}"));
    }
    app.settings_modal_open = false;
    app.computer_use.prompt = Some(Prompt::Chrome);
    shoot(&app, &format!("cu-chrome-ask-{tag}"));
    app.computer_use.prompt = Some(Prompt::AllowAll);
    shoot(&app, &format!("cu-allow-all-{tag}"));
    app.computer_use.prompt = Some(Prompt::FastMode);
    shoot(&app, &format!("cu-fast-ask-{tag}"));
    app.computer_use.prompt = Some(Prompt::FastPlan);
    shoot(&app, &format!("cu-plan-ask-{tag}"));
}

#[test]
fn 컴퓨터_사용_스냅샷_밝게() {
    shoot_computer_use(ThemeMode::Light, "light");
}

#[test]
fn 컴퓨터_사용_스냅샷_어둡게() {
    shoot_computer_use(ThemeMode::Dark, "dark");
}

/// 버튼이 뜻하는 답과 실제로 보내는 답이 같은지 눌러서 확인한다.
#[test]
fn 컴퓨터_사용_버튼이_맞는_답을_보낸다() {
    use crate::computer_use::Msg;
    let click = |app: &App, label: &str| -> Vec<crate::Message> {
        let settings = iced_test::core::Settings {
            default_font: font_regular(),
            ..iced_test::core::Settings::default()
        };
        let mut sim = Simulator::with_size(
            settings,
            Size::new(WINDOW.0, WINDOW.1),
            app.view(window::Id::unique()),
        );
        sim.click(label).unwrap_or_else(|e| panic!("'{label}' 클릭 실패: {e:?}"));
        sim.into_messages().collect()
    };
    let app = cu_app(ThemeMode::Light, cu_asking());
    for (label, want) in [("한 번 허용", "once"), ("이 채팅에 허용", "chat"), ("항상 허용", "always"), ("허용 안함", "deny")] {
        assert!(
            click(&app, label).iter().any(|m| matches!(m, crate::Message::ComputerUse(Msg::Answer(a)) if *a == want)),
            "'{label}' 이 {want} 를 보내지 않음"
        );
    }
    for (control, label, want) in [
        ("gemini", "직접 제어", "take"),
        ("requested", "직접 제어", "take"),
        ("user", "Gemini에게 다시 맡기기", "hand_back"),
        ("user", "태스크 중지", "stop"),
    ] {
        let app = cu_app(ThemeMode::Light, cu_running(control));
        assert!(
            click(&app, label).iter().any(|m| matches!(m, crate::Message::ComputerUse(Msg::Control(a)) if *a == want)),
            "'{label}' 이 {want} 를 보내지 않음"
        );
    }
}

/// 에이전트 작업 패널: 실패한 실행은 서버가 `can_retry`를 준 경우에만 '다시 시도'가 보인다.
#[test]
fn 에이전트_작업_패널_스냅샷() {
    if out_dir().is_none() {
        return;
    }
    for (mode, tag) in MODES {
        let mut app = sample_app(mode);
        app.locale = Locale::Ko;
        sample_chat(&mut app);
        app.active_conv_is_monothread = true;
        app.agent_runs_open = true;
        app.agent_runs = de(json!([
            {"run_id": "r1", "task_id": "t1", "title": "릴리즈 노트 확인", "state_label": "running",
             "activity_text": "웹 검색 중"},
            {"run_id": "r2", "task_id": "t2", "revision": 5, "title": "아침 뉴스 브리핑",
             "state_label": "failed", "summary": "연결이 끊어졌습니다", "can_retry": true},
            {"run_id": "r3", "task_id": "t3", "title": "메일 정리", "state_label": "failed"},
            {"run_id": "r4", "task_id": "t4", "title": "주간 점검", "state_label": "completed"}
        ]));
        shoot(&app, &format!("agent-runs-{tag}"));

        let settings = iced_test::core::Settings {
            default_font: font_regular(),
            ..iced_test::core::Settings::default()
        };
        let mut sim = Simulator::with_size(
            settings,
            Size::new(WINDOW.0, WINDOW.1),
            app.view(window::Id::unique()),
        );
        sim.click("다시 시도").expect("'다시 시도' 버튼 클릭");
        assert!(
            sim.into_messages().any(|m| matches!(
                m,
                crate::Message::ApplyAgentTaskAction { run_id, revision: 5, action, .. }
                    if run_id == "r2" && action == "retry_run"
            )),
            "ApplyAgentTaskAction(retry_run) 미발생"
        );
    }
}

/// `GEMINI_UI_LIVE_E2E_DIR`이 설정된 경우 실제 데몬 소켓에 연결하고
/// `iced_test::Simulator`로 각 버튼을 하나하나 클릭해 메시지 방출·상태 전이·렌더링을 검증한다.
#[test]
fn 에이전트_클릭_및_실서버_동작_검증() {
    let Ok(dir_str) = std::env::var("GEMINI_UI_LIVE_E2E_DIR") else {
        return;
    };
    let dir = PathBuf::from(dir_str);
    std::fs::create_dir_all(&dir).expect("E2E 출력 디렉터리 생성");

    let save_shot = |app: &App, name: &str| {
        let settings = iced_test::core::Settings {
            default_font: font_regular(),
            ..iced_test::core::Settings::default()
        };
        let mut sim = Simulator::with_size(
            settings,
            Size::new(WINDOW.0, WINDOW.1),
            app.view(window::Id::unique()),
        );
        let snapshot = sim.snapshot(&app.cached_iced_theme).expect("렌더링");
        let path = dir.join(format!("{name}-tiny-skia.png"));
        let _ = std::fs::remove_file(&path);
        snapshot.matches_image(path).expect("PNG 저장");
    };

    let click_label = |app: &mut App, label: &str| -> Vec<crate::Message> {
        let settings = iced_test::core::Settings {
            default_font: font_regular(),
            ..iced_test::core::Settings::default()
        };
        let mut sim = Simulator::with_size(
            settings,
            Size::new(WINDOW.0, WINDOW.1),
            app.view(window::Id::unique()),
        );
        sim.click(label)
            .unwrap_or_else(|e| panic!("'{label}' 버튼 클릭 실패: {e:?}"));
        let msgs: Vec<crate::Message> = sim.into_messages().collect();
        assert!(!msgs.is_empty(), "'{label}' 클릭 후 메시지 미발생");
        msgs
    };

    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .expect("tokio runtime");

    let (mut app, _) = App::new(true);
    app.locale = Locale::Ko;
    app.theme_mode = ThemeMode::Dark;
    app.palette = AppTheme::load_with_mode(ThemeMode::Dark, false);
    app.cached_iced_theme = app.palette.to_iced_theme();
    app.window_width = WINDOW.0;
    app.window_height = WINDOW.1;
    app.daemon_connected = true;
    app.daemon_connecting = false;
    app.daemon_label = "연결됨".into();

    // 0) 초기 대화 목록 실서버 로드
    let convs = rt
        .block_on(crate::ipc::list_conversations(20))
        .expect("실서버 대화 목록 조회");
    let _ = app.update(crate::Message::ConversationsLoaded(Ok(convs.clone())));
    save_shot(&app, "01-initial-home");

    // 1) 사이드바 '에이전트' 버튼 직접 클릭 -> OpenAgentMonothread 방출 확인
    let msgs = click_label(&mut app, "에이전트");
    assert!(
        msgs.iter()
            .any(|m| matches!(m, crate::Message::OpenAgentMonothread)),
        "OpenAgentMonothread 미발생: {msgs:?}"
    );
    for m in msgs {
        let _ = app.update(m);
    }
    assert!(app.active_conv_is_monothread);
    assert!(app.loading_history);

    // 실서버 Monothread 대화 로드
    let mono = rt
        .block_on(crate::ipc::get_agent_monothread(
            String::new(),
            30,
            String::new(),
        ))
        .expect("실서버 Monothread 조회");
    let mono_turns_count = mono.turns.len();
    let seq = app.conv_load_seq;
    let _ = app.update(crate::Message::AgentMonothreadLoaded(
        seq,
        Ok(Box::new(mono)),
    ));
    assert!(!app.loading_history);
    assert!(app.active_conv_is_monothread);
    assert!(!app.messages.is_empty(), "Monothread 메시지가 비어 있음");
    println!("[E2E] 에이전트 클릭 -> Monothread {mono_turns_count}턴 로드 & 렌더 성공");
    save_shot(&app, "02-agent-monothread-live");

    // 2) 에이전트 작업(Vega) 패널 토글 & 중지 버튼 클릭 검증
    let sample_runs: Vec<crate::ipc::VegaTaskRun> = de(json!([{
        "run_id": "run_test_1",
        "task_id": "task_test_1",
        "revision": 3,
        "title": "백그라운드 저장소 점검",
        "state": 2,
        "state_label": "running",
        "activity_text": "릴리즈 노트 확인 중"
    }]));
    let _ = app.update(crate::Message::AgentRunsLoaded(Ok(sample_runs)));
    let toggle_msgs = click_label(&mut app, "에이전트 작업 (1)");
    assert!(
        toggle_msgs
            .iter()
            .any(|m| matches!(m, crate::Message::ToggleAgentRunsPanel)),
        "ToggleAgentRunsPanel 미발생"
    );
    for m in toggle_msgs {
        let _ = app.update(m);
    }
    assert!(app.agent_runs_open);
    save_shot(&app, "03-agent-runs-panel-open");

    let stop_msgs = click_label(&mut app, "중지");
    assert!(
        stop_msgs.iter().any(|m| matches!(
            m,
            crate::Message::ApplyAgentTaskAction { action, .. } if action == "stop_run"
        )),
        "ApplyAgentTaskAction(stop_run) 미발생"
    );
    println!("[E2E] 에이전트 작업 토글 & 중지 버튼 클릭 검증 성공");

    // 3) 사이드바 '새 채팅' 버튼 직접 클릭 -> Monothread 상태 해제 확인
    let new_chat_msgs = click_label(&mut app, "새 채팅");
    assert!(
        new_chat_msgs
            .iter()
            .any(|m| matches!(m, crate::Message::NewChat)),
        "NewChat 미발생"
    );
    for m in new_chat_msgs {
        let _ = app.update(m);
    }
    assert!(!app.active_conv_is_monothread);
    assert!(!app.agent_runs_open);
    assert!(app.messages.is_empty());
    save_shot(&app, "04-back-to-new-chat");

    // 4) 일반 대화방 클릭 -> SelectConversation + 실서버 턴 로드 검증
    if let Some(first) = convs.conversations.first() {
        let cid = first.conversation_id.clone();
        let _ = app.update(crate::Message::SelectConversation(
            cid.clone(),
            first.title.clone(),
        ));
        assert!(!app.active_conv_is_monothread);
        let turns = rt
            .block_on(crate::ipc::list_turns(cid.clone(), 20))
            .expect("일반 대화 턴 조회");
        let seq2 = app.conv_load_seq;
        let _ = app.update(crate::Message::TurnsLoaded(seq2, cid, Ok(turns)));
        save_shot(&app, "05-normal-conversation-live");
        println!("[E2E] 일반 대화 선택 및 전환 검증 성공");
    }
}

/// 칩이 여러 개 붙어도 맨 끝의 보내기 버튼은 제 크기여야 한다.
#[test]
fn 좁은_창에서도_보내기_버튼이_눌리지_않는다() {
    let mut app = cu_app(ThemeMode::Light, json!({"enabled": true, "eligibility": "yes"}));
    app.locale = Locale::En;
    app.computer_use.attached = true;
    app.composer_mode = crate::ComposerMode::Task;
    app.composer_has_text = true;
    for width in [780.0, 1000.0, WINDOW.0] {
        app.window_width = width;
        let settings = iced_test::core::Settings { default_font: font_regular(), ..Default::default() };
        let mut sim = Simulator::with_size(
            settings,
            Size::new(width, WINDOW.1),
            app.view(window::Id::unique()),
        );
        let send = sim
            .find(iced_test::selector::id("composer-send"))
            .expect("보내기 버튼")
            .bounds();
        assert_eq!((send.width, send.height), (34.0, 34.0), "창 폭 {width}");
        assert!(send.x + send.width <= width, "창 폭 {width}: 화면 밖으로 나감");
    }
}

/// 대화를 다시 읽는 동안 뜨는 진행선이 본문을 밀지 않는다.
#[test]
fn 진행선이_켜지고_꺼져도_본문은_제자리다() {
    let mut app = sample_app(ThemeMode::Light);
    app.active_conv_id = Some("c1".into());
    app.messages.push(ChatMessage::user("질문".into(), Vec::new()));
    let top = |app: &App| {
        let settings = iced_test::core::Settings { default_font: font_regular(), ..Default::default() };
        let mut sim = Simulator::with_size(settings, Size::new(WINDOW.0, WINDOW.1), app.view(window::Id::unique()));
        sim.find(iced_test::selector::id(crate::CHAT_SCROLL_ID)).expect("본문").bounds().y
    };
    let idle = top(&app);
    app.refreshing_conversation = true;
    assert!(app.is_main_content_loading());
    assert_eq!(top(&app), idle);
}

/// 입력창을 누르고 이미지를 붙여 넣은 뒤, 다시 누르지 않아도 이어서 칠 수 있다.
#[test]
fn 첨부가_붙고_빠져도_입력창_포커스가_남는다() {
    use iced_test::core::{clipboard, mouse, renderer::Headless};
    use iced_test::runtime::user_interface::{Cache, UserInterface};

    let size = Size::new(WINDOW.0, WINDOW.1);
    let mut renderer = iced_test::futures::futures::executor::block_on(<iced::Renderer as Headless>::new(
        font_regular(),
        14.0.into(),
        Some("tiny-skia"),
    ))
    .expect("렌더러");
    let image = std::path::PathBuf::from("/tmp/gemini-clipboard-test.png");
    for in_chat in [false, true] {
        let mut app = sample_app(ThemeMode::Light);
        if in_chat {
            sample_chat(&mut app);
        }
        let input = {
            let settings = iced_test::core::Settings { default_font: font_regular(), ..Default::default() };
            let mut sim = Simulator::with_size(settings, size, app.view(window::Id::unique()));
            sim.find(iced_test::selector::id("composer-input")).expect("입력창").bounds()
        };
        let cursor = mouse::Cursor::Available(input.center());
        let mut send = |app: &App, cache: Cache, events: Vec<iced::Event>| {
            let mut ui = UserInterface::build(app.view(window::Id::unique()), size, cache, &mut renderer);
            let mut messages = Vec::new();
            let _ = ui.update(&events, cursor, &mut renderer, &mut clipboard::Null, &mut messages);
            let typed = messages.iter().any(|m| matches!(m, crate::Message::EditorAction(iced::widget::text_editor::Action::Edit(_))));
            (ui.into_cache(), typed)
        };
        let typing = || iced_test::simulator::typewrite("a").collect::<Vec<_>>();

        let (cache, typed) = send(&app, Cache::default(), typing());
        assert!(!typed, "아직 누르지 않은 입력창");
        let (cache, _) = send(&app, cache, iced_test::simulator::click().collect());

        let _ = app.update(crate::Message::ClipboardImageRead { result: Ok(Some(image.clone())), fallback_to_editor: true });
        assert_eq!(app.attached_files.len(), 1);
        let (cache, typed) = send(&app, cache, typing());
        assert!(typed, "이미지를 붙인 뒤 (대화 안: {in_chat})");

        app.attached_files.clear();
        let (_, typed) = send(&app, cache, typing());
        assert!(typed, "첨부가 빠진 뒤 (대화 안: {in_chat})");
    }
}

/// `@` 로 연 멘션 창을 Esc 로 닫으면 창만 닫히고, 입력창에서 이어서 칠 수 있다.
#[test]
fn 멘션_창을_esc_로_닫아도_입력창_포커스가_남는다() {
    use iced_test::core::{clipboard, keyboard::key::Named, mouse, renderer::Headless};
    use iced_test::runtime::user_interface::{Cache, UserInterface};

    let size = Size::new(WINDOW.0, WINDOW.1);
    let mut renderer = iced_test::futures::futures::executor::block_on(<iced::Renderer as Headless>::new(
        font_regular(),
        14.0.into(),
        Some("tiny-skia"),
    ))
    .expect("렌더러");
    for in_chat in [false, true] {
        let mut app = sample_app(ThemeMode::Light);
        if in_chat {
            sample_chat(&mut app);
        }
        let input = {
            let settings = iced_test::core::Settings { default_font: font_regular(), ..Default::default() };
            let mut sim = Simulator::with_size(settings, size, app.view(window::Id::unique()));
            sim.find(iced_test::selector::id("composer-input")).expect("입력창").bounds()
        };
        let cursor = mouse::Cursor::Available(input.center());
        // 위젯이 낸 메시지를 앱에 돌려주고, 글자가 입력됐는지 알려 준다.
        let mut send = |app: &mut App, cache: Cache, events: Vec<iced::Event>| {
            let mut messages = Vec::new();
            let mut ui = UserInterface::build(app.view(window::Id::unique()), size, cache, &mut renderer);
            let _ = ui.update(&events, cursor, &mut renderer, &mut clipboard::Null, &mut messages);
            let cache = ui.into_cache();
            let typed = messages.iter().any(|m| matches!(m, crate::Message::EditorAction(iced::widget::text_editor::Action::Edit(_))));
            for message in messages {
                let _ = app.update(message);
            }
            (cache, typed)
        };
        let typing = |text: &str| iced_test::simulator::typewrite(text).collect::<Vec<_>>();

        let (cache, _) = send(&mut app, Cache::default(), iced_test::simulator::click().collect());
        let (cache, _) = send(&mut app, cache, typing("@"));
        assert!(app.mention_query.is_some(), "멘션 창이 열림 (대화 안: {in_chat})");
        // 답을 받는 중이어도 이 Esc 는 창만 닫고 답을 멈추지 않는다.
        app.is_streaming = true;

        let esc: Vec<iced::Event> = iced_test::simulator::tap_key(Named::Escape, None).collect();
        let (cache, _) = send(&mut app, cache, esc.clone());
        // 실제 앱에서는 같은 키가 전역 구독으로도 들어온다.
        for event in esc {
            let _ = app.update(crate::Message::RuntimeEvent(event));
        }
        assert!(app.mention_query.is_none(), "멘션 창이 닫힘 (대화 안: {in_chat})");
        assert!(app.is_streaming, "답이 멈추지 않음 (대화 안: {in_chat})");
        let (_, typed) = send(&mut app, cache, typing("a"));
        assert!(typed, "Esc 뒤에도 입력됨 (대화 안: {in_chat})");
        assert_eq!(app.composer.text().trim_end(), "@a");
    }
}

/// 기본 항목 6개에 MCP 서버 3개를 더해, 멘션 목록이 창보다 길다.
fn mention_app(mode: ThemeMode, in_chat: bool) -> App {
    let mut app = sample_app(mode);
    app.locale = Locale::En;
    if in_chat {
        sample_chat(&mut app);
    }
    app.remote_status.mcp_servers = ["Git", "Obsidian", "Blender"]
        .map(|name| de(json!({"server_id": name, "display_name": name})))
        .into();
    app
}

/// 입력창을 누르고 `@` 를 친 뒤, 키보드와 마우스로 멘션을 고른다.
#[test]
fn 멘션을_키보드와_마우스로_고른다() {
    use iced_test::core::{clipboard, keyboard::key::Named, mouse, renderer::Headless};
    use iced_test::runtime::user_interface::{Cache, UserInterface};
    use iced_test::simulator::{click, tap_key, typewrite};

    let size = Size::new(WINDOW.0, WINDOW.1);
    let mut renderer = iced_test::futures::futures::executor::block_on(<iced::Renderer as Headless>::new(
        font_regular(),
        14.0.into(),
        Some("tiny-skia"),
    ))
    .expect("렌더러");
    let center = |app: &App, target: &'static str| {
        let settings = iced_test::core::Settings { default_font: font_regular(), ..Default::default() };
        let mut sim = Simulator::with_size(settings, size, app.view(window::Id::unique()));
        if target == "composer-input" {
            sim.find(iced_test::selector::id(target)).expect("입력창").bounds().center()
        } else {
            sim.find(target).expect(target).bounds().center()
        }
    };
    for in_chat in [false, true] {
        let mut app = mention_app(ThemeMode::Light, in_chat);
        let input = center(&app, "composer-input");
        let mut cache = Some(Cache::default());
        let mut send = |app: &mut App, at: iced::Point, events: Vec<iced::Event>| {
            // 이벤트마다 화면을 다시 만들어 실제 앱처럼 바로 반영한다.
            for event in events {
                let mut messages = Vec::new();
                let mut ui = UserInterface::build(app.view(window::Id::unique()), size, cache.take().expect("캐시"), &mut renderer);
                let _ = ui.update(&[event], mouse::Cursor::Available(at), &mut renderer, &mut clipboard::Null, &mut messages);
                cache = Some(ui.into_cache());
                for message in messages {
                    let _ = app.update(message);
                }
            }
        };
        let key = |k: Named| tap_key(k, None).collect::<Vec<_>>();
        let moved = |at: iced::Point| vec![iced::Event::Mouse(mouse::Event::CursorMoved { position: at })];
        let body = |app: &App| app.composer.text().trim_end_matches('\n').to_string();

        // 아래로 두 칸 내려가 Enter: 보내지 않고 멘션만 넣는다.
        send(&mut app, input, click().collect());
        send(&mut app, input, typewrite("@").collect());
        assert_eq!(app.mention_selected, 0);
        send(&mut app, input, key(Named::ArrowDown));
        send(&mut app, input, key(Named::ArrowDown));
        let sent = app.messages.len();
        send(&mut app, input, key(Named::Enter));
        assert_eq!(body(&app), "@Gmail ");
        assert!(app.mention_query.is_none() && app.messages.len() == sent);

        // 맨 위에서 위로 가면 7개 뒤에 숨어 있던 맨 끝 항목이다. Tab 으로도 고른다.
        send(&mut app, input, typewrite("@").collect());
        send(&mut app, input, key(Named::ArrowUp));
        send(&mut app, input, key(Named::Tab));
        assert_eq!(body(&app), "@Gmail @Blender ");

        // 찾는 말이 바뀌면 맨 위부터 다시 고른다.
        send(&mut app, input, typewrite("@").collect());
        send(&mut app, input, key(Named::ArrowDown));
        send(&mut app, input, typewrite("obs").collect());
        assert_eq!(app.mention_selected, 0);
        send(&mut app, input, key(Named::Enter));
        assert_eq!(body(&app), "@Gmail @Blender @Obsidian ");

        // 마우스 밑에 창이 뜬 것만으로는 고르지 않고, 움직이면 고른다. 눌러 넣은 뒤에도 이어서 친다.
        app.composer = iced::widget::text_editor::Content::new();
        send(&mut app, input, typewrite("@").collect());
        let calendar = center(&app, "@Google Calendar");
        send(&mut app, calendar, moved(calendar));
        assert_eq!(app.mention_selected, 0, "가만히 있는 마우스");
        let nudged = calendar + iced::Vector::new(1.0, 0.0);
        send(&mut app, nudged, moved(nudged));
        assert_eq!(app.mention_selected, 3, "움직인 마우스");
        send(&mut app, nudged, click().collect());
        send(&mut app, nudged, typewrite("a").collect());
        assert_eq!(body(&app), "@Google Calendar a", "눌러 고른 뒤 (대화 안: {in_chat})");

        // 맞는 항목이 없으면 Enter 는 평소처럼 보낸다.
        app.composer = iced::widget::text_editor::Content::new();
        send(&mut app, input, typewrite("@zzz").collect());
        assert!(app.mention_query.is_some() && !app.mention_has_choices());
        app.is_streaming = false;
        send(&mut app, input, key(Named::Enter));
        assert!(app.messages.iter().any(|m| m.raw_text == "@zzz"));
    }
}

/// 목록이 창보다 길어도, 위아래 키로 고른 줄은 늘 보인다.
#[test]
fn 멘션_목록은_고른_줄을_따라_밀린다() {
    use iced_test::core::{renderer::Headless, widget::Operation, widget::operation};
    use iced_test::futures::futures::{StreamExt, executor::block_on};
    use iced_test::runtime::{Action, task, user_interface::{Cache, UserInterface}};
    use iced_test::selector::Selector;

    let mut renderer = block_on(<iced::Renderer as Headless>::new(font_regular(), 14.0.into(), Some("tiny-skia"))).expect("렌더러");
    let names = [
        "Computer Use", "Google Drive", "Gmail", "Google Calendar", "YouTube", "user-instructions", "Git", "Obsidian", "Blender",
    ];
    for (in_chat, height) in [(true, WINDOW.1), (true, 520.0), (false, 520.0)] {
        let size = Size::new(WINDOW.0, height);
        let mut app = mention_app(ThemeMode::Light, in_chat);
        app.window_height = height;
        app.mention_query = Some(String::new());
        let mut cache = Cache::default();
        for step in [1; 9].into_iter().chain([-1; 9]) {
            let scroll = app.update(crate::Message::MoveMention(step));
            let mut ui = UserInterface::build(app.view(window::Id::unique()), size, cache, &mut renderer);
            let actions = task::into_stream(scroll).map(|s| block_on(s.collect::<Vec<_>>())).unwrap_or_default();
            for action in actions {
                if let Action::Widget(mut op) = action {
                    ui.operate(&renderer, op.as_mut());
                }
            }
            let name = format!("@{}", names[app.mention_selected]);
            let mut find = Selector::find(name.as_str());
            ui.operate(&renderer, &mut operation::black_box(&mut find));
            let operation::Outcome::Some(Some(row)) = find.finish() else { panic!("{name} 없음") };
            let seen = row.visible_bounds().unwrap_or_default();
            assert!((seen.height - row.bounds().height).abs() < 0.5, "{name} 가려짐 (대화 안: {in_chat}, 높이 {height})");
            cache = ui.into_cache();
        }
    }
}

/// 설명이 길어도 오른쪽 종류 글자가 목록 밖으로 나가지 않는다.
#[test]
fn 멘션_종류_글자가_칸_안에_있다() {
    for locale in [Locale::Ko, Locale::En, Locale::Ja, Locale::Zh] {
        let mut app = mention_app(ThemeMode::Light, true);
        app.locale = locale;
        app.mention_query = Some("YouTube".into());
        let settings = iced_test::core::Settings { default_font: font_regular(), ..Default::default() };
        let mut sim = Simulator::with_size(settings, Size::new(WINDOW.0, WINDOW.1), app.view(window::Id::unique()));
        let list = sim.find(iced_test::selector::id("mention-list")).expect("목록").bounds();
        let badge = sim.find(crate::i18n::t(locale, "커넥터")).expect("종류").bounds();
        assert!(badge.x + badge.width <= list.x + list.width - 9.0, "{badge:?} / {list:?}");
    }
}

/// 검색 창에서 다시 찾는 동안에도 결과 목록은 제자리다.
#[test]
fn 검색_진행선이_켜지고_꺼져도_결과는_제자리다() {
    let mut app = sample_app(ThemeMode::Light);
    app.search_modal_open = true;
    app.search_hits = de(json!([{"conversation_id": "c1", "title": "자리를 재는 결과", "snippet": "", "request_id": ""}]));
    let top = |app: &App| {
        let settings = iced_test::core::Settings { default_font: font_regular(), ..Default::default() };
        let mut sim = Simulator::with_size(settings, Size::new(WINDOW.0, WINDOW.1), app.view(window::Id::unique()));
        sim.find("자리를 재는 결과").expect("검색 결과").bounds().y
    };
    let idle = top(&app);
    app.search_loading = true;
    assert_eq!(top(&app), idle);
}

/// `ask_question` 으로 물은 대화. `intro` 는 질문 앞에 쓴 글이다.
fn asked_app(mode: ThemeMode, intro: &str, questions: serde_json::Value) -> App {
    let question = "\n\n(질문)";
    let mut app = sample_app(mode);
    app.active_conv_id = Some("c-ask".into());
    app.active_title = "교토 여행".into();
    app.messages.push(ChatMessage::user("교토 여행 계획을 짜 줘".into(), Vec::new()));
    let mut asked = ChatMessage::model(format!("{intro}{question}"), String::new(), "Gemini 3 Pro".into());
    asked.awaiting_input = true;
    asked.set_ask_question(&de(json!({"call_id": "call_1", "title": "여행 취향 확인", "text": question, "questions": questions})));
    app.messages.push(asked);
    app
}

#[test]
fn 창이_낮고_질문이_길어도_보내기_단추가_보인다() {
    let long = "산과 숲이 있는 자연에서 쉬고 근처 마을의 작은 식당과 찻집까지 천천히 걸어서 둘러보는 일정 ".repeat(3);
    let questions = json!([{"prompt": long.repeat(2), "options": [long, long, long, long, long]}]);
    let mut app = asked_app(ThemeMode::Light, "", questions);
    (app.window_width, app.window_height) = (780.0, 520.0);
    app.composer_has_text = true;
    shoot_sized(app.view(window::Id::unique()), (780.0, 520.0), &app.cached_iced_theme, "ask-question-small");
    let settings = iced_test::core::Settings { default_font: font_regular(), ..Default::default() };
    let mut sim = Simulator::with_size(settings, Size::new(780.0, 520.0), app.view(window::Id::unique()));
    for bounds in [
        sim.find("Send answer").expect("답변 보내기 단추").bounds(),
        sim.find(iced_test::selector::id("composer-send")).expect("입력창의 보내기 단추").bounds(),
    ] {
        assert!(bounds.height > 14.0 && bounds.y + bounds.height <= 520.0, "눌리거나 화면 밖으로 나감: {bounds:?}");
    }
}

/// 여러 단계를 밟고 질문으로 끝난 답.
fn asked_after_work(mode: ThemeMode) -> App {
    let questions = json!([{"prompt": "어느 폴더를 정리할까요?", "options": ["work", "home"]}]);
    let mut app = asked_app(mode, "두 폴더를 살펴봤어요.", questions);
    let last = app.messages.last_mut().unwrap();
    last.thoughts = "Listing both folders\n\nAsking which one to clean".into();
    last.worked_secs = Some(7);
    last.tool_activities = de(json!([
        {"id": "t1", "name": "Running command", "summary": "ls work home", "tool_name": "run_command"},
        {"id": "call_1", "name": "ask_question", "tool_name": "ask_question", "explanation": "정리할 폴더 확인"},
    ]));
    app
}

#[test]
fn 질문_카드가_뜨면_대기_알림은_없고_한_일은_남는다() {
    let finds = |app: &App, label: &str| {
        let settings = iced_test::core::Settings { default_font: font_regular(), ..Default::default() };
        Simulator::with_size(settings, Size::new(WINDOW.0, WINDOW.1), app.view(window::Id::unique())).find(label).is_ok()
    };
    let mut app = asked_after_work(ThemeMode::Light);
    app.locale = Locale::En;
    assert!(finds(&app, "Send answer") && finds(&app, "Worked for 7s"));
    assert!(!finds(&app, "Waiting for your reply"), "알림이 둘이면 안 된다");

    // 질문을 모르면 대기 알림만
    app.messages.last_mut().unwrap().ask = None;
    assert!(finds(&app, "Waiting for your reply") && !finds(&app, "Send answer"));

    // 스트림이 아직 열려 있어도 기다리는 동안에는 시계와 스피너가 돌지 않는다
    let mut app = asked_after_work(ThemeMode::Light);
    app.locale = Locale::En;
    app.is_streaming = true;
    app.stream_started_at = Some(std::time::Instant::now());
    app.messages.last_mut().unwrap().raw_text.clear();
    assert!(!app.is_streaming_waiting_indicator_visible() && !app.is_work_clock_visible());
    app.messages.last_mut().unwrap().awaiting_input = false;
    assert!(app.is_streaming_waiting_indicator_visible());
}

#[test]
fn ask_question_스냅샷() {
    use crate::Message;
    use crate::ask_question::Action;

    if out_dir().is_none() {
        return;
    }
    let questions = json!([
        {"prompt": "언제 가고 싶으신가요?", "options": ["봄 (3월~5월)", "가을 (9월~11월)", "겨울 (12월~2월)"]},
        {"prompt": "어떤 것을 좋아하시나요?", "options": ["절과 신사, 오래된 거리", "시장과 차, 가이세키 요리", "아라시야마 대나무 숲 산책", "나라나 우지 당일치기"]},
    ]);
    let intro = "교토는 794년부터 천 년 넘게 일본의 수도였습니다.\n\n1. **세계 유산이 17곳**\n   - 금각사와 니조성이 있습니다.\n2. **음식**\n   - 우지의 말차가 유명합니다.\n\n일정에 맞추려고 몇 가지 여쭤볼게요.";
    for (mode, tag) in [(ThemeMode::Light, "light"), (ThemeMode::Dark, "dark")] {
        shoot(&asked_after_work(mode), &format!("ask-question-steps-{tag}"));
        let mut app = asked_app(mode, intro, questions.clone());
        shoot(&app, &format!("ask-question-first-{tag}"));
        for action in [
            Action::Toggle(0, 1),
            Action::Next,
            Action::Toggle(1, 0),
            Action::Toggle(1, 2),
            Action::Custom(1, "밤에 하는 행사".into()),
        ] {
            let _ = app.update(Message::AskQuestion(action));
        }
        shoot(&app, &format!("ask-question-second-{tag}"));

        let _ = app.update(Message::AskQuestion(Action::Submit));
        app.is_streaming = false;
        app.messages.pop();
        app.messages.push(ChatMessage::model("좋습니다. 가을 교토 일정을 짜 볼게요.".into(), String::new(), "Gemini 3 Pro".into()));
        shoot(&app, &format!("ask-question-answered-{tag}"));
    }
}

fn sample_action_card_chat(app: &mut App, awaiting: bool) {
    app.locale = Locale::En;
    app.active_conv_id = Some("c_action_card".into());
    app.active_title = "Action Card Check".into();
    app.messages.push(ChatMessage::user(
        "Run the cleanup script".into(),
        Vec::new(),
    ));
    let mut answer = ChatMessage::model(
        "I prepared the requested local actions.".into(),
        "Inspecting workspace files\n\nPreparing tool call for approval".into(),
        "Gemini 3 Pro".into(),
    );
    answer.thoughts_expanded = Some(true);
    answer.worked_secs = Some(5);
    answer.tool_activities = de(json!([
        {"id": "t1", "name": "run_command", "action": "Run", "summary": "cargo test --quiet", "tool_name": "run_command"},
        {"id": "t2", "name": "write_to_file", "action": "Write", "summary": "README.md", "tool_name": "write_to_file"}
    ]));
    answer.action_cards = de(json!([{"id": "card_123"}]));
    answer.awaiting_input = awaiting;
    app.messages.push(answer);
}

#[test]
fn action_card_click_and_state_guards() {
    let settings = || iced_test::core::Settings {
        default_font: font_regular(),
        ..Default::default()
    };

    let mut app = sample_app(ThemeMode::Dark);
    sample_action_card_chat(&mut app, true);
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            app.view(window::Id::unique()),
        );
        sim.click("Worked for 5s").expect("click Worked for 5s");
        let msgs: Vec<crate::Message> = sim.into_messages().collect();
        assert!(msgs
            .iter()
            .any(|m| matches!(m, crate::Message::ToggleMessageThoughts(1))));
        for m in msgs {
            let _ = app.update(m);
        }
        assert_eq!(app.messages[1].thoughts_expanded, Some(false));
    }

    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            app.view(window::Id::unique()),
        );
        assert!(sim.find("write_to_file").is_ok());
        assert!(sim.find("Write").is_ok());
        assert!(sim.find("README.md").is_ok());
        assert!(sim.find("Cancel").is_ok());
        assert!(sim.find("Allow").is_ok());
        assert!(sim.find("Approval required").is_err());
        assert!(sim.find("Approve & continue").is_err());
        assert!(sim.find("2 pending tool calls").is_err());
        sim.click("Allow").expect("click Allow");
        let msgs: Vec<crate::Message> = sim.into_messages().collect();
        assert!(msgs
            .iter()
            .any(|m| matches!(m, crate::Message::SubmitActionCardReply(1, true))));
    }

    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            app.view(window::Id::unique()),
        );
        sim.click("Cancel").expect("click Cancel");
        let msgs: Vec<crate::Message> = sim.into_messages().collect();
        assert!(msgs
            .iter()
            .any(|m| matches!(m, crate::Message::SubmitActionCardReply(1, false))));
    }

    let mut status_fallback = sample_app(ThemeMode::Dark);
    sample_action_card_chat(&mut status_fallback, true);
    status_fallback.messages[1].status_text = "Waiting for command approval".into();
    status_fallback.messages[1].tool_activities = de(json!([{
        "id": "t3",
        "name": "run_command",
        "action": "Run",
        "summary": "rm -rf target/tmp",
        "explanation": "Clean temporary build artifacts",
        "tool_name": "run_command"
    }]));
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            status_fallback.view(window::Id::unique()),
        );
        assert!(sim.find("Waiting for command approval").is_ok());
        assert!(sim.find("run_command — Clean temporary build artifacts").is_ok());
        assert!(sim.find("rm -rf target/tmp").is_ok());
        assert!(sim.find("Allow").is_ok());
        assert!(sim.find("Cancel").is_ok());
    }

    let mut bare_fallback = sample_app(ThemeMode::Dark);
    sample_action_card_chat(&mut bare_fallback, true);
    bare_fallback.messages[1].status_text.clear();
    bare_fallback.messages[1].tool_activities.clear();
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            bare_fallback.view(window::Id::unique()),
        );
        assert!(sim.find("Waiting for your reply").is_ok());
        assert!(sim.find("Reply to continue this turn.").is_ok());
        assert!(sim.find("Allow").is_ok());
        assert!(sim.find("Cancel").is_ok());
    }

    let mut confirm_app = sample_app(ThemeMode::Dark);
    sample_action_card_chat(&mut confirm_app, true);
    confirm_app.messages[1].action_cards = de(json!([{
        "id": "11030807301645194019",
        "title": "Run delegate_task?",
        "description": "Allow Gemini to run delegate_task on your machine?",
        "details_label": "Details",
        "details_body": "{\"prompt\":\"Capture live test\"}",
        "allow_label": "Allow",
        "allow_reply": "Allow",
        "cancel_label": "Cancel",
        "cancel_reply": "Cancel"
    }]));
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            confirm_app.view(window::Id::unique()),
        );
        assert!(sim.find("Run delegate_task?").is_ok());
        assert!(sim.find("Allow Gemini to run delegate_task on your machine?").is_ok());
        assert!(sim.find("{\"prompt\":\"Capture live test\"}").is_ok());
        sim.click("Allow").expect("click decoded Allow");
        let msgs: Vec<crate::Message> = sim.into_messages().collect();
        assert!(msgs
            .iter()
            .any(|m| matches!(m, crate::Message::SubmitActionCardReply(1, true))));
    }

    let mut long_details_app = sample_app(ThemeMode::Dark);
    sample_action_card_chat(&mut long_details_app, true);
    let long_cmd = format!(
        "{} TAIL_MARKER_END_999",
        "echo step && ".repeat(45)
    );
    assert!(long_cmd.chars().count() > 500);
    long_details_app.messages[1].action_cards = de(json!([{
        "id": "card_long",
        "title": "Run long command?",
        "description": "Review full command before allowing.",
        "details_label": "Command",
        "details_body": long_cmd,
        "allow_label": "Allow",
        "cancel_label": "Cancel"
    }]));
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            long_details_app.view(window::Id::unique()),
        );
        assert!(sim.find("Show all").is_ok());
        assert!(sim.find(long_cmd.as_str()).is_ok());
        sim.click("Show all").expect("click Show all");
        let msgs: Vec<crate::Message> = sim.into_messages().collect();
        assert!(msgs
            .iter()
            .any(|m| matches!(m, crate::Message::ToggleActionCardDetails(1))));
        for m in msgs {
            let _ = long_details_app.update(m);
        }
        assert!(long_details_app.messages[1].action_card_details_expanded);
    }
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            long_details_app.view(window::Id::unique()),
        );
        assert!(sim.find("Collapse").is_ok());
        assert!(sim.find(long_cmd.as_str()).is_ok());
    }

    let mut no_target_app = sample_app(ThemeMode::Dark);
    sample_action_card_chat(&mut no_target_app, true);
    no_target_app.active_conv_id = None;
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            no_target_app.view(window::Id::unique()),
        );
        assert!(sim.find("Allow").is_err());
        assert!(sim.find("Cancel").is_err());
    }

    let mut question_only = sample_app(ThemeMode::Dark);
    question_only.locale = Locale::En;
    question_only.active_conv_id = Some("c_question".into());
    question_only
        .messages
        .push(ChatMessage::user("Write a poem".into(), Vec::new()));
    let mut question_answer = ChatMessage::model(
        "Which color would you like, red or blue?".into(),
        String::new(),
        "Gemini 3 Pro".into(),
    );
    question_answer.awaiting_input = true;
    question_only.messages.push(question_answer);
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            question_only.view(window::Id::unique()),
        );
        assert!(sim.find("Waiting for your reply").is_ok());
        assert!(sim.find("Approval required").is_err());
        assert!(sim.find("Approve & continue").is_err());
        assert!(sim.find("Cancel").is_err());
        assert!(sim.find("Allow").is_err());
    }

    let mut resolved = sample_app(ThemeMode::Dark);
    sample_action_card_chat(&mut resolved, false);
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            resolved.view(window::Id::unique()),
        );
        assert!(sim.find("Action card").is_ok());
        assert!(sim.find("Action approval").is_err());
        assert!(sim.find("Approve & continue").is_err());
        assert!(sim.find("Cancel").is_err());
        assert!(sim.find("Allow").is_err());
    }

    let mut streaming_subagent = sample_app(ThemeMode::Dark);
    streaming_subagent.locale = Locale::En;
    streaming_subagent.active_conv_id = Some("c_streaming_subagent".into());
    streaming_subagent.is_streaming = true;
    streaming_subagent
        .messages
        .push(ChatMessage::user("continue".into(), Vec::new()));
    let mut sub_answer = ChatMessage::model(String::new(), String::new(), "Gemini 3 Pro".into());
    sub_answer.awaiting_input = true;
    sub_answer.action_cards = de(json!([{"id": "card_sub"}]));
    sub_answer.subagents = de(json!([{
        "conversation_id": "c_child",
        "title": "Remove Windows support",
        "status_text": "Isolating Linux files",
        "completed": false
    }]));
    streaming_subagent.messages.push(sub_answer);
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            streaming_subagent.view(window::Id::unique()),
        );
        assert!(sim.find("Remove Windows support").is_ok());
        assert!(sim.find("Waiting for your reply").is_err());
        assert!(sim.find("Action card").is_err());
    }
    streaming_subagent.is_streaming = false;
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            streaming_subagent.view(window::Id::unique()),
        );
        assert!(sim.find("Remove Windows support").is_ok());
        assert!(sim.find("Waiting for your reply").is_ok());
        assert!(sim.find("Allow").is_ok());
        assert!(sim.find("Cancel").is_ok());
    }

    let mut streaming_only = sample_app(ThemeMode::Dark);
    sample_action_card_chat(&mut streaming_only, true);
    streaming_only.is_streaming = true;
    {
        let mut sim = Simulator::with_size(
            settings(),
            Size::new(WINDOW.0, WINDOW.1),
            streaming_only.view(window::Id::unique()),
        );
        assert!(sim.find("Waiting for your reply").is_err());
        assert!(sim.find("Action card").is_err());
        assert!(sim.find("Allow").is_err());
        assert!(sim.find("Cancel").is_err());
    }

    let mut err_app = sample_app(ThemeMode::Dark);
    sample_action_card_chat(&mut err_app, true);
    err_app.is_streaming = true;
    err_app.stream_seq = 9;
    let _ = err_app.update(crate::Message::StreamReceived(
        9,
        crate::ipc::StreamEvent::Error("network reset".into()),
    ));
    assert!(!err_app.is_streaming);
    assert!(!err_app.messages[1].awaiting_input);

    let mut abort_app = sample_app(ThemeMode::Dark);
    sample_action_card_chat(&mut abort_app, true);
    abort_app.is_streaming = true;
    let _ = abort_app.update(crate::Message::AbortStream);
    assert!(!abort_app.is_streaming);
    assert!(abort_app.messages[1].aborted);
    assert!(!abort_app.messages[1].awaiting_input);
}

/// 도구를 돌리며 일하는 중인 답. 도우미 카드도 함께 있다.
fn sample_working_chat(app: &mut App, expanded: bool) {
    app.locale = Locale::En;
    app.active_conv_id = Some("c_working".into());
    app.messages.push(ChatMessage::user("Read the two files and add them up".into(), Vec::new()));
    let mut answer = ChatMessage::model(
        String::new(),
        "Preparing your computer for terminal commands\n\nReading your scratchpad file".into(),
        "Gemini 3 Pro".into(),
    );
    answer.thoughts_expanded = expanded.then_some(true);
    answer.status_text = "Reading your scratchpad file".into();
    answer.tool_activities = de(json!([
        {"id": "t1", "name": "Running command", "summary": "Listing the folder", "tool_name": "run_command"}
    ]));
    answer.subagents = de(json!([
        {"conversation_id": "s1", "title": "Read r.txt", "state": 1, "local": true, "status_text": "Reading requested file contents"}
    ]));
    app.messages.push(answer);
    app.is_streaming = true;
    app.stream_started_at = Some(std::time::Instant::now());
}

#[test]
fn folded_timeline_still_says_what_gemini_is_doing() {
    let finds = |app: &App, label: &str| {
        let settings = iced_test::core::Settings { default_font: font_regular(), ..Default::default() };
        Simulator::with_size(settings, Size::new(WINDOW.0, WINDOW.1), app.view(window::Id::unique()))
            .find(label)
            .is_ok()
    };
    let mut app = sample_app(ThemeMode::Dark);
    sample_working_chat(&mut app, false);
    assert!(finds(&app, "Working for 0s") && finds(&app, "· Reading your scratchpad file"));
    assert!(finds(&app, "Read r.txt"), "the worker card stays next to the timeline");

    app.remote_status.current_tool = "run_command".into();
    assert!(finds(&app, "· Running run_command"));

    app.remote_status.current_tool.clear();
    app.messages[1].thoughts.clear();
    app.messages[1].status_text.clear();
    assert!(finds(&app, "· Thinking"));

    app.is_streaming = false;
    assert!(!finds(&app, "· Thinking"));
}
