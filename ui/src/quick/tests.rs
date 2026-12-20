use serde_json::json;

use super::*;

pub(crate) fn status(computer_use: serde_json::Value) -> RemoteEvent {
    RemoteEvent::Status(
        serde_json::from_value(json!({
            "device_id": "dev-a", "device_name": "pc", "remote_enabled": true, "computer_use": computer_use
        }))
        .expect("상태"),
    )
}

fn models() -> Msg {
    let result = serde_json::from_value(json!({"models": [
        {"id": "fast", "title": "Fast", "mode_category": 1, "in_picker": true},
        {"id": "pro", "title": "Pro", "mode_category": 3, "in_picker": true, "supports_thinking": true}
    ]}))
    .map_err(|e| e.to_string());
    Msg::Models { ask: None, result }
}

/// 데몬과 이어진, 막 부른 작은 창.
fn summoned(computer_use: serde_json::Value) -> Quick {
    let (mut quick, _) = Quick::boot(Ask::Toggle);
    let _ = quick.update(Msg::Remote(status(computer_use)));
    let _ = quick.update(models());
    quick
}

fn shape(quick: &Quick) -> Option<Shape> {
    quick.surface.as_ref().map(|s| s.shape)
}

fn ask(quick: &mut Quick, text: &str) {
    let _ = quick.update(Msg::Typed(text.into()));
    let _ = quick.update(Msg::Submit);
}

fn chunk(value: serde_json::Value) -> Box<ChatStreamChunk> {
    serde_json::from_value(value).expect("조각")
}

const READY: &str = r#"{"enabled": true, "eligibility": "yes"}"#;

fn ready() -> serde_json::Value {
    serde_json::from_str(READY).expect("상태")
}

#[test]
fn 부르면_뜨고_다시_부르면_들어간다() {
    let mut quick = summoned(ready());
    assert_eq!(shape(&quick), Some(Shape::Bar));
    assert!(quick.surface.as_ref().is_some_and(|s| s.held), "바로 쳐 넣을 수 있어야 한다");
    let _ = quick.update(Msg::Typed("치다 만 글".into()));
    let _ = quick.update(Msg::Call(Ask::Toggle));
    assert_eq!(shape(&quick), None);
    let _ = quick.update(Msg::Call(Ask::Toggle));
    assert!(quick.input.is_empty(), "치다 만 글이 다음 부탁에 섞이면 안 됨");
}

#[test]
fn 시키면_키보드를_놓고_끝나면_답을_보여_준다() {
    let mut quick = summoned(ready());
    ask(&mut quick, "계산기로 12+34");
    assert_eq!(shape(&quick), Some(Shape::Strip));
    assert!(!quick.held && !quick.open, "일할 앱이 글자를 받아야 한다");
    let seq = quick.seq;

    // 동작 사이에 글이 깜빡이지 않는다.
    let active = json!({"enabled": true, "eligibility": "yes", "active": true, "session_id": "c_1", "control": "gemini"});
    let _ = quick.update(Msg::Remote(status(active)));
    for (tool, phase) in [("click", "started"), ("click", "finished")] {
        let event = serde_json::from_value(json!({"tool_name": tool, "phase": phase})).expect("도구");
        let _ = quick.update(Msg::Remote(RemoteEvent::Tool(event)));
        assert_eq!(quick.doing, Some("클릭 중…"));
    }

    let first = chunk(json!({"conversation_id": "c_1", "request_id": "r_1", "delta": "결과는 "}));
    let _ = quick.update(Msg::Stream(seq, StreamEvent::Chunk(first)));
    let last = chunk(json!({"response_id": "rc_1", "text": "결과는 **46**입니다."}));
    let _ = quick.update(Msg::Stream(seq, StreamEvent::Done(last)));
    // 데몬이 아직 조작이 끝났다고 알리지 않았어도 답이 먼저다.
    assert!(quick.cu().active);
    assert_eq!(shape(&quick), Some(Shape::Bar));
    assert_eq!(quick.answer.as_ref().map(|a| a.text.as_str()), Some("결과는 46입니다."));
    assert!(!quick.held, "쓰던 앱의 키보드를 뺏으면 안 됨");

    // 이어서 시키면 같은 대화다. 거두면 잊는다.
    let next = quick.request("하나 더", false);
    assert_eq!((next.conversation_id.as_str(), next.parent_response_id.as_str()), ("c_1", "rc_1"));
    let _ = quick.update(Msg::Dismiss);
    assert!(quick.request("새 일", false).conversation_id.is_empty());
}

#[test]
fn 모델과_사고_수준은_고른_것_없으면_앱의_것() {
    let mut quick = summoned(ready());
    let prefs = |v: serde_json::Value| Msg::Prefs(serde_json::from_value(v).map_err(|e| e.to_string()));
    let _ = quick.update(prefs(json!({"selected_model_id": "pro", "thinking_level": 2, "language": "ko"})));
    let sent = quick.request("계산", false);
    assert_eq!((sent.mode_variant_id.as_str(), sent.mode_category, sent.thinking_level), ("pro", 3, 2));
    assert_eq!(sent.text, "@Computer Use 계산");
    assert!(sent.agent_task && sent.target_device_id == "dev-a");

    let _ = quick.update(Msg::Level(1));
    assert_eq!(quick.request("계산", false).thinking_level, 1);
    let _ = quick.update(Msg::Model("fast".into()));
    let sent = quick.request("계산", false);
    assert_eq!((sent.mode_variant_id.as_str(), sent.thinking_level), ("fast", 0), "생각을 못 고르는 모델");
    let sent = quick.request("계산", true);
    assert!(sent.fast_computer_use && sent.mode_variant_id.is_empty());
}

#[test]
fn 빠른_모드면_치는_동안_연결을_미리_열어_둔다() {
    let fast = json!({"enabled": true, "eligibility": "yes", "fast_mode": true, "live": {"has_key": true}});
    let mut quick = summoned(fast.clone());
    assert!(quick.warmed, "처음 뜰 때는 상태를 받자마자 열어야 한다");
    let _ = quick.update(Msg::Call(Ask::Toggle));
    assert!(!quick.warmed, "그냥 닫으면 연결도 닫아야 한다");
    let _ = quick.update(Msg::Call(Ask::Toggle));
    assert!(quick.warmed);
    let _ = quick.update(Msg::Remote(status(ready())));
    assert!(!quick.warmed, "빠른 모드를 끄면 닫아야 한다");
    let _ = quick.update(Msg::Remote(status(fast)));
    ask(&mut quick, "계산기로 12+34");
    assert!(quick.run.as_ref().is_some_and(|r| r.fast) && !quick.warmed, "보낸 부탁이 미리 연 연결을 가져간다");

    assert!(!summoned(ready()).warmed, "보통 모드에서는 열지 않는다");
}

#[test]
fn 꺼져_있으면_켤지_먼저_묻는다() {
    let mut quick = summoned(json!({"enabled": false}));
    ask(&mut quick, "계산기");
    assert_eq!(quick.confirm, Some(Prompt::Enable { send: true }));
    assert!(quick.run.is_none());
    let on = serde_json::from_value(ready()).map_err(|e| e.to_string());
    let _ = quick.update(Msg::Confirm(true));
    assert!(quick.run.is_none(), "데몬이 켜졌다고 답하기 전에 보내면 안 됨");
    let _ = quick.update(Msg::EnabledThenSend(on));
    assert!(quick.run.is_some());
}

#[test]
fn 못_쓰는_까닭을_알리고_글을_남긴다() {
    let mut quick = summoned(json!({"enabled": true, "eligibility": "no"}));
    ask(&mut quick, "계산기");
    assert!(quick.run.is_none() && quick.answer.as_ref().is_some_and(|a| a.failed));
    assert_eq!(quick.input, "계산기");
    // 빠른 모드는 계정에 열려 있지 않아도 된다.
    let fast = json!({"enabled": true, "eligibility": "no", "fast_mode": true, "live": {"has_key": true}});
    let _ = quick.update(Msg::Remote(status(fast)));
    let _ = quick.update(Msg::Submit);
    assert!(quick.run.as_ref().is_some_and(|r| r.fast));
    let _ = quick.update(Msg::Stream(quick.seq, StreamEvent::Error("안 됨".into())));
    assert_eq!(quick.input, "계산기", "고쳐서 다시 시킬 수 있어야 한다");

    let (mut lost, _) = Quick::boot(Ask::Toggle);
    ask(&mut lost, "계산기");
    assert!(lost.answer.as_ref().is_some_and(|a| a.text.contains("gemini-remote")));
}

#[test]
fn 앱_물음은_뜨자마자_허락되지_않는다() {
    let (mut quick, _) = Quick::boot(Ask::Watch);
    let pending = json!({"enabled": true, "active": true, "session_id": "c_1",
        "pending": {"id": "p1", "session_id": "c_1", "app": {"id": "calc", "name": "계산기"}}});
    let _ = quick.update(Msg::Remote(status(pending.clone())));
    assert_eq!(shape(&quick), Some(Shape::Card), "부르지 않았어도 물음은 보여야 한다");
    assert!(quick.surface.as_ref().is_some_and(|s| !s.held));
    assert_eq!(quick.settled, None);
    let _ = quick.update(Msg::Settled("old".into()));
    assert_eq!(quick.settled, None, "옛 물음의 타이머");
    let _ = quick.update(Msg::Settled("p1".into()));
    assert_eq!(quick.settled.as_deref(), Some("p1"));
    // 같은 물음의 소식이 또 와도 다시 잠기지 않고, 새 물음은 다시 잠긴다.
    let _ = quick.update(Msg::Remote(status(pending.clone())));
    assert_eq!(quick.settled.as_deref(), Some("p1"));
    let mut next = pending;
    next["pending"]["id"] = json!("p2");
    let _ = quick.update(Msg::Remote(status(next)));
    assert_ne!(quick.settled.as_deref(), Some("p2"));
}

#[test]
fn 일하는_중에_부르면_멈춘다() {
    let mut quick = summoned(ready());
    ask(&mut quick, "계산기");
    let seq = quick.seq;
    let _ = quick.update(Msg::Call(Ask::Toggle));
    assert!(quick.run.is_none() && shape(&quick).is_none());
    let late = chunk(json!({"text": "늦은 답"}));
    let _ = quick.update(Msg::Stream(seq, StreamEvent::Done(late)));
    assert!(shape(&quick).is_none(), "멈춘 일의 답이 뜨면 안 됨");

    // 휴대폰이 시킨 일도 같다.
    let phone = json!({"enabled": true, "active": true, "session_id": "c_9", "control": "gemini"});
    let _ = quick.update(Msg::Remote(status(phone)));
    assert_eq!(shape(&quick), Some(Shape::Strip));
    let _ = quick.update(Msg::Call(Ask::Toggle));
    assert!(shape(&quick).is_none());
}

#[test]
fn 멈추기_단축키는_멈추기만_한다() {
    let mut quick = summoned(ready());
    ask(&mut quick, "계산기");
    let _ = quick.update(Msg::Call(Ask::Stop));
    assert!(quick.run.is_none() && shape(&quick).is_none());
    let _ = quick.update(Msg::Call(Ask::Stop));
    assert_eq!(shape(&quick), None, "쉴 때 눌러도 창이 뜨면 안 됨");
    let _ = quick.update(Msg::Call(Ask::Toggle));
    let _ = quick.update(Msg::Call(Ask::Stop));
    assert_eq!(shape(&quick), None, "떠 있던 입력칸도 거둔다");
}

#[test]
fn 남이_쓰는_멈추기_단축키는_켜야만_바꾼다() {
    let mut quick = summoned(ready());
    let _ = quick.update(Msg::Open(Some(Page::Shortcut)));
    quick.keys.settable = true;
    let open = Combo::default();
    assert_eq!(quick.new_keys(), Some((open.clone(), open.stop())), "비어 있으면 함께 건다");
    quick.keys = Keys::sample("Other");
    assert_eq!(quick.new_keys(), Some((open.clone(), None)));
    let _ = quick.update(Msg::StopKey(true));
    assert_eq!(quick.new_keys(), Some((open.clone(), open.stop())));

    // 부르는 단축키가 그대로여도 멈추기만 켜서 저장할 수 있다.
    quick.keys.ours = Some(open.clone());
    assert!(quick.new_keys().is_some());
    quick.keys.stop = open.stop();
    assert_eq!(quick.new_keys(), None);
}

#[test]
fn 위험한_설정만_한_번_더_묻는다() {
    let mut quick = summoned(json!({"enabled": true, "live": {"has_key": true, "runs": 0}}));
    let _ = quick.update(Msg::Open(Some(Page::Main)));
    let _ = quick.update(Msg::Fast(true));
    assert_eq!(quick.confirm, Some(Prompt::FastMode), "처음에는 돈이 든다고 알린다");
    let _ = quick.update(Msg::Escape(quick.surface.as_ref().expect("표면").id));
    assert_eq!((quick.confirm, quick.page), (None, Some(Page::Main)), "Esc는 한 걸음씩");
    let used = json!({"enabled": true, "live": {"has_key": true, "runs": 3}});
    let _ = quick.update(Msg::Remote(status(used)));
    let _ = quick.update(Msg::Fast(true));
    assert_eq!(quick.confirm, None);
    let _ = quick.update(Msg::Plan(true));
    assert_eq!(quick.confirm, Some(Prompt::FastPlan), "PC 설정을 바꾸는 계획 모드는 늘 확인한다");
    let _ = quick.update(Msg::Confirm(false));
    let _ = quick.update(Msg::AllowAll(true));
    assert_eq!(quick.confirm, Some(Prompt::AllowAll), "묻지 않기는 늘 확인한다");
    let _ = quick.update(Msg::Confirm(false));
    let _ = quick.update(Msg::AllowAll(false));
    assert_eq!(quick.confirm, None);
}

#[test]
fn 설정_단추는_마우스를_대야_보이고_자리는_그대로다() {
    let mut quick = summoned(ready());
    let size = |q: &Quick| q.draw(Shape::Bar).0;
    let before = size(&quick);
    let _ = quick.update(Msg::Over(true));
    assert_eq!(size(&quick), before);
    let _ = quick.update(Msg::Open(Some(Page::Main)));
    assert!(size(&quick).1 > before.1);
    assert_eq!(quick.surface.as_ref().map(|s| s.size.1), Some(size(&quick).1.ceil() as u32));
}

#[test]
fn 단축키는_자판에서_바로_고른다() {
    let mut quick = summoned(ready());
    let press = |q: &mut Quick, code, held| {
        let _ = q.update(Msg::Key(key::Physical::Code(code), held));
    };
    press(&mut quick, key::Code::KeyG, Modifiers::CTRL);
    assert_eq!(quick.draft, Combo::default(), "단축키 쪽이 아니면 듣지 않는다");
    let _ = quick.update(Msg::Open(Some(Page::Shortcut)));
    quick.keys.settable = true;
    press(&mut quick, key::Code::KeyG, Modifiers::empty());
    assert_eq!(quick.draft.label(), "Super+Alt+G");
    press(&mut quick, key::Code::F6, Modifiers::CTRL | Modifiers::SHIFT);
    assert_eq!(quick.draft.label(), "Ctrl+Shift+F6");
    let _ = quick.update(Msg::Modifier(hotkey::CTRL));
    assert_eq!(quick.draft.label(), "Shift+F6");
}

#[test]
fn 꾸밈_표시를_뺀다() {
    assert_eq!(plain("## 결과\n\n**46**입니다. `12+34`\n#태그"), "결과\n\n46입니다. 12+34\n#태그");
}

#[test]
fn 화면_글은_모두_번역되어_있다() {
    let hangul = |s: &str| s.chars().any(|c| ('가'..='힣').contains(&c));
    let mut seen = 0;
    for source in [include_str!("../quick.rs"), include_str!("view.rs")] {
        for line in source.lines().filter(|l| !l.trim_start().starts_with("//")) {
            for lit in line.split('"').skip(1).step_by(2).filter(|s| hangul(s)) {
                seen += 1;
                for loc in [Locale::En, Locale::Ja, Locale::Zh] {
                    assert_ne!(t(loc, lit), lit, "번역 없음({loc:?}): {lit}");
                }
            }
        }
    }
    assert!(seen > 30, "{seen}");
}

/// 작은 창의 모든 모습. 표면과 같은 크기로 그려서 잘리는 글이 있으면 그림에 나타난다.
#[test]
fn 작은_창_스냅샷() {
    let shoot = |quick: &Quick, name: &str| {
        let shape = quick.shape().expect("보이는 모습");
        let (size, view) = quick.draw(shape);
        let size = (size.0.ceil(), size.1.ceil());
        crate::snapshots::shoot_sized(view, size, &quick.palette.to_iced_theme(), name);
    };
    let state = |fast: bool, key: bool, more: serde_json::Value| {
        let mut v = json!({"enabled": true, "eligibility": "yes", "fast_mode": fast,
            "live": {"has_key": key, "runs": 19, "usd": 0.38}});
        v.as_object_mut().expect("객체").extend(more.as_object().cloned().unwrap_or_default());
        status(v)
    };
    for (mode, tag) in crate::snapshots::MODES {
        for (loc, lang) in [(Locale::Ko, "ko"), (Locale::En, "en")] {
            let fresh = || {
                let mut quick = summoned(ready());
                quick.loc = loc;
                quick.palette = AppTheme::load_with_mode(mode, false);
                quick.prefs = serde_json::from_value(json!({"selected_model_id": "pro", "thinking_level": 2})).expect("설정");
                quick
            };
            let name = |part: &str| format!("quick-{part}-{lang}-{tag}");

            let mut quick = fresh();
            shoot(&quick, &name("bar"));
            quick.over = true;
            quick.input = "계산기를 열고 12+34를 계산해 줘".into();
            shoot(&quick, &name("bar-over"));
            for (part, fast, key) in [("normal", false, true), ("fast", true, true), ("nokey", false, false)] {
                let _ = quick.remote(state(fast, key, json!({})));
                quick.page = Some(Page::Main);
                shoot(&quick, &name(&format!("settings-{part}")));
            }
            let _ = quick.remote(state(true, true, json!({"fast_plan": true, "a11y": "off"})));
            shoot(&quick, &name("settings-plan"));
            quick.page = Some(Page::Model);
            shoot(&quick, &name("model"));
            quick.page = Some(Page::Shortcut);
            shoot(&quick, &name("keys-none"));
            quick.keys = Keys::sample("Open Opensky");
            shoot(&quick, &name("keys-taken"));
            quick.draft.mods = 0;
            shoot(&quick, &name("keys-bad"));
            quick.page = Some(Page::Main);
            for (part, prompt) in [
                ("allow", Prompt::AllowAll),
                ("fast", Prompt::FastMode),
                ("plan", Prompt::FastPlan),
                ("enable", Prompt::Enable { send: true }),
            ] {
                quick.confirm = Some(prompt);
                shoot(&quick, &name(&format!("ask-{part}")));
            }

            let mut quick = fresh();
            for (part, text, failed) in [
                ("short", "계산기에 12+34를 넣었고, 결과는 46입니다.".to_string(), false),
                ("long", "브라우저에서 찾은 내용을 정리했습니다. 이 문장은 조금 깁니다.\n".repeat(20), false),
                ("failed", t(loc, "gemini-remote 데몬에 연결할 수 없습니다. 터미널에서 이 명령을 실행해 주세요: systemctl --user start gemini-remote").to_string(), true),
            ] {
                quick.answer = Some(Answer { text, failed, copied: false });
                shoot(&quick, &name(&format!("answer-{part}")));
            }

            let mut quick = fresh();
            let asked = json!({"active": true, "session_id": "c1", "pending":
                {"id": "7", "session_id": "c1", "app": {"id": "calc", "name": "Calculator"}}});
            let _ = quick.remote(state(false, false, asked));
            shoot(&quick, &name("question-new"));
            quick.settled = Some("7".into());
            shoot(&quick, &name("question"));
            for control in ["gemini", "requested", "user"] {
                let at = json!({"active": true, "session_id": "c1", "control": control, "request_kind": "password_field"});
                let _ = quick.remote(state(false, false, at));
                quick.doing = Some("클릭 중…");
                shoot(&quick, &name(&format!("strip-{control}")));
            }
            let mut quick = fresh();
            ask(&mut quick, "계산기");
            shoot(&quick, &name("strip-thinking"));
        }
    }
}
