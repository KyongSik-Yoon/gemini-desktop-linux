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
    answer.thoughts_expanded = true;
    answer.tool_activities = de(json!([
        {"id": "t1", "name": "run_command", "action": "실행", "summary": "cargo test --quiet",
         "tool_name": "run_command"},
        {"id": "t2", "name": "read_file", "action": "읽기", "summary": "ui/src/main.rs", "tool_name": "read_file"}
    ]));
    answer.follow_up = Some(de(json!({"label": "u128 버전도 보기", "query": "u128 버전도 보여줘"})));
    app.messages.push(answer);
}

fn shoot(app: &App, name: &str) {
    let Some(dir) = out_dir() else { return };
    if !wanted(name) {
        return;
    }
    std::fs::create_dir_all(&dir).expect("스냅샷 디렉터리 생성");
    let settings = iced_test::core::Settings {
        default_font: font_regular(),
        ..iced_test::core::Settings::default()
    };
    let mut sim = Simulator::with_size(
        settings,
        Size::new(WINDOW.0, WINDOW.1),
        app.view(window::Id::unique()),
    );
    let snapshot = sim.snapshot(&app.cached_iced_theme).expect("스냅샷 렌더링");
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

const MODES: [(ThemeMode, &str); 3] = [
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

        app.error_banner = Some("스트리밍 오류: 연결이 끊어졌습니다".into());
        app.toast = Some(("클립보드에 복사했습니다".into(), 3));
        shoot(&app, &format!("chat-banner-toast-{tag}"));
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
