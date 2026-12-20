//! 작은 창을 부르는 단축키. 지금은 Hyprland에서만 앱이 직접 정한다.
//!
//! 사용자의 설정 파일은 고치지 않는다. 단축키는 따로 둔 파일에 쓰고, 그 파일을 부르는 한 줄만 덧붙인다.

use std::fmt::Write as _;
use std::io::Write as _;
use std::path::{Path, PathBuf};
use std::time::Duration;

use iced::keyboard::{Modifiers, key};
use serde::Deserialize;

/// 단축키 목록에 보이는 이름. 이 이름으로 우리 것을 알아본다.
const NAME: &str = "Ask Gemini";
const FILE: &str = "gemini-desktop";

// Hyprland가 쓰는 값.
pub(crate) const SHIFT: u32 = 1;
pub(crate) const CTRL: u32 = 4;
pub(crate) const ALT: u32 = 8;
pub(crate) const SUPER: u32 = 64;

/// 보여 주고 적는 순서.
pub(crate) const MODIFIERS: [(u32, &str); 4] =
    [(SUPER, "Super"), (CTRL, "Ctrl"), (ALT, "Alt"), (SHIFT, "Shift")];

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct Combo {
    pub(crate) mods: u32,
    /// 대문자 이름(`O`, `F5`, `SPACE`).
    pub(crate) key: String,
}

impl Default for Combo {
    fn default() -> Self {
        Self { mods: SUPER | ALT, key: "O".into() }
    }
}

impl Combo {
    /// 사람이 읽는 이름. `Super+Alt+O`
    pub(crate) fn label(&self) -> String {
        let mut out = String::new();
        for (bit, name) in MODIFIERS {
            if self.mods & bit != 0 {
                let _ = write!(out, "{name}+");
            }
        }
        out + if self.key == "SPACE" { "Space" } else { &self.key }
    }

    /// 글자 하나만으로는 안 된다. 그 글자를 어디서도 못 치게 된다.
    pub(crate) fn usable(&self) -> bool {
        self.mods & (SUPER | CTRL | ALT) != 0 || is_function_key(&self.key)
    }

    fn mods_joined(&self, with: &str) -> String {
        let names: Vec<_> =
            MODIFIERS.iter().filter(|(bit, _)| self.mods & bit != 0).map(|(_, n)| n.to_uppercase()).collect();
        names.join(with)
    }
}

fn is_function_key(key: &str) -> bool {
    key.strip_prefix('F').and_then(|n| n.parse::<u8>().ok()).is_some_and(|n| (1..=12).contains(&n))
}

/// 누른 자판을 단축키의 글쇠 이름으로 바꾼다. 자판의 자리로 보므로 한글 상태에서도 된다.
pub(crate) fn key_name(physical: key::Physical) -> Option<String> {
    let key::Physical::Code(code) = physical else {
        return None;
    };
    let name = format!("{code:?}");
    if let Some(letter) = name.strip_prefix("Key") {
        return Some(letter.to_string());
    }
    (name == "Space").then(|| "SPACE".to_string()).or_else(|| is_function_key(&name).then_some(name))
}

pub(crate) fn held(modifiers: Modifiers) -> u32 {
    [(modifiers.logo(), SUPER), (modifiers.control(), CTRL), (modifiers.alt(), ALT), (modifiers.shift(), SHIFT)]
        .into_iter()
        .filter_map(|(on, bit)| on.then_some(bit))
        .sum()
}

/// 지금 걸려 있는 단축키들.
#[derive(Debug, Clone, Default)]
pub(crate) struct Keys {
    /// 앱이 직접 정할 수 있는 데스크톱인지.
    pub(crate) settable: bool,
    pub(crate) ours: Option<Combo>,
    taken: Vec<(Combo, String)>,
}

impl Keys {
    #[cfg(test)]
    pub(crate) fn sample(taken_by: &str) -> Self {
        Self { settable: true, ours: None, taken: vec![(Combo::default(), taken_by.into())] }
    }

    /// 이 단축키를 이미 쓰는 다른 기능의 이름.
    pub(crate) fn taken_by(&self, combo: &Combo) -> Option<&str> {
        self.taken.iter().find(|(c, _)| c == combo).map(|(_, name)| name.as_str())
    }
}

fn parse_binds(raw: &[u8]) -> Option<Keys> {
    #[derive(Deserialize)]
    struct Bind {
        modmask: u32,
        key: String,
        #[serde(default)]
        submap: String,
        #[serde(default)]
        description: String,
        #[serde(default)]
        dispatcher: String,
    }
    let binds: Vec<Bind> = serde_json::from_slice(raw).ok()?;
    let mut keys = Keys { settable: true, ..Keys::default() };
    for b in binds.into_iter().filter(|b| b.submap.is_empty() && !b.key.is_empty()) {
        let combo = Combo { mods: b.modmask, key: b.key.to_uppercase() };
        if b.description == NAME {
            keys.ours = Some(combo);
        } else {
            keys.taken.push((combo, if b.description.is_empty() { b.dispatcher } else { b.description }));
        }
    }
    Some(keys)
}

async fn hyprctl(args: &[&str]) -> Option<Vec<u8>> {
    let run = tokio::process::Command::new("hyprctl").args(args).kill_on_drop(true).output();
    let out = tokio::time::timeout(Duration::from_secs(3), run).await.ok()?.ok()?;
    out.status.success().then_some(out.stdout)
}

pub(crate) async fn read() -> Keys {
    if std::env::var_os("HYPRLAND_INSTANCE_SIGNATURE").is_none() {
        return Keys::default();
    }
    hyprctl(&["binds", "-j"]).await.and_then(|raw| parse_binds(&raw)).unwrap_or_default()
}

/// 단축키를 쓰고 바로 걸어 본다. 걸린 것을 확인한 뒤에만 성공이다.
pub(crate) async fn save(combo: Combo, exe: PathBuf) -> Result<Keys, String> {
    write_config(&config_dir().ok_or("~/.config/hypr")?, &combo, &exe).map_err(|e| e.to_string())?;
    hyprctl(&["reload"]).await.ok_or("hyprctl reload")?;
    let keys = read().await;
    if keys.ours.as_ref() == Some(&combo) { Ok(keys) } else { Err("hyprctl binds".into()) }
}

fn config_dir() -> Option<PathBuf> {
    let base = std::env::var_os("XDG_CONFIG_HOME")
        .filter(|v| !v.is_empty())
        .map(PathBuf::from)
        .or_else(|| Some(PathBuf::from(std::env::var_os("HOME")?).join(".config")))?;
    Some(base.join("hypr"))
}

fn write_config(dir: &Path, combo: &Combo, exe: &Path) -> std::io::Result<()> {
    let lua = dir.join("hyprland.lua");
    let (main, ext) = if lua.exists() { (lua, "lua") } else { (dir.join("hyprland.conf"), "conf") };
    let ours = dir.join(format!("{FILE}.{ext}"));
    let shell = format!("'{}' --ask", exe.display().to_string().replace('\'', r"'\''"));
    let body = if ext == "lua" {
        let keys = format!("{} + {}", combo.mods_joined(" + "), combo.key);
        let keys = keys.trim_start_matches(" + ");
        let shell = shell.replace('\\', r"\\").replace('"', "\\\"");
        format!(
            "-- Written by Gemini Desktop (Settings > Shortcut). Change the key there.\n\
             hl.unbind(\"{keys}\")\n\
             hl.bind(\"{keys}\", hl.dsp.exec_cmd(\"{shell}\"), {{ description = \"{NAME}\" }})\n"
        )
    } else {
        let mods = combo.mods_joined(" ");
        format!(
            "# Written by Gemini Desktop (Settings > Shortcut). Change the key there.\n\
             unbind = {mods}, {key}\n\
             bindd = {mods}, {key}, {NAME}, exec, {shell}\n",
            key = combo.key,
        )
    };
    let old = std::fs::read_to_string(&main)?; // 설정 파일이 없으면 만들지 않는다
    std::fs::write(&ours, body)?;
    let path = ours.display();
    if old.contains(&format!("{FILE}.{ext}")) {
        return Ok(());
    }
    let include = if ext == "lua" {
        format!("\n-- Gemini Desktop shortcut\npcall(dofile, \"{path}\")\n")
    } else {
        format!("\n# Gemini Desktop shortcut\nsource = {path}\n")
    };
    std::fs::OpenOptions::new().append(true).open(&main)?.write_all(include.as_bytes())
}

#[cfg(test)]
mod tests {
    use super::*;
    use iced::keyboard::key::{Code, Physical};

    #[test]
    fn 이름과_쓸_수_있는_조합() {
        assert_eq!(Combo::default().label(), "Super+Alt+O");
        let combo = |mods, key: &str| Combo { mods, key: key.into() };
        assert_eq!(combo(CTRL | SHIFT, "SPACE").label(), "Ctrl+Shift+Space");
        assert!(!combo(0, "O").usable() && !combo(SHIFT, "O").usable(), "글자를 못 치게 된다");
        assert!(combo(0, "F5").usable() && combo(ALT, "SPACE").usable());
        assert_eq!(key_name(Physical::Code(Code::KeyO)).as_deref(), Some("O"));
        assert_eq!(key_name(Physical::Code(Code::F12)).as_deref(), Some("F12"));
        assert_eq!(key_name(Physical::Code(Code::Space)).as_deref(), Some("SPACE"));
        for other in [Code::F13, Code::Digit1, Code::Enter, Code::Escape, Code::ControlLeft] {
            assert_eq!(key_name(Physical::Code(other)), None, "{other:?}");
        }
    }

    #[test]
    fn 이미_쓰는_단축키를_알아본다() {
        let keys = parse_binds(
            br#"[{"modmask":72,"key":"O","submap":"","description":"Open Other","dispatcher":"exec"},
                 {"modmask":64,"key":"space","submap":"","description":"","dispatcher":"global"},
                 {"modmask":72,"key":"","submap":"","description":"by keycode"},
                 {"modmask":72,"key":"P","submap":"resize","description":"elsewhere"},
                 {"modmask":12,"key":"G","submap":"","description":"Ask Gemini"}]"#,
        )
        .expect("목록");
        assert!(keys.settable);
        assert_eq!(keys.ours.as_ref().map(Combo::label).as_deref(), Some("Ctrl+Alt+G"));
        assert_eq!(keys.taken_by(&Combo::default()), Some("Open Other"));
        assert_eq!(keys.taken_by(&Combo { mods: SUPER, key: "SPACE".into() }), Some("global"));
        assert_eq!(keys.taken_by(&Combo { mods: SUPER | ALT, key: "P".into() }), None);
    }

    #[test]
    fn 사용자_설정에는_한_줄만_덧붙인다() {
        let dir = std::env::temp_dir().join(format!("gemini-hotkey-{}", std::process::id()));
        for ext in ["lua", "conf"] {
            let _ = std::fs::remove_dir_all(&dir);
            std::fs::create_dir_all(&dir).expect("폴더");
            let main = dir.join(format!("hyprland.{ext}"));
            std::fs::write(&main, "mine\n").expect("원래 설정");
            let exe = Path::new("/opt/it's here/gemini-ui");
            write_config(&dir, &Combo::default(), exe).expect("첫 저장");
            write_config(&dir, &Combo { mods: 0, key: "F9".into() }, exe).expect("다시 저장");

            let kept = std::fs::read_to_string(&main).expect("설정");
            assert!(kept.starts_with("mine\n"), "{kept}");
            assert_eq!(kept.matches(FILE).count(), 1, "두 번 붙이면 안 됨: {kept}");
            let ours = std::fs::read_to_string(dir.join(format!("{FILE}.{ext}"))).expect("우리 파일");
            assert!(ours.contains("F9") && !ours.contains("SUPER"), "{ours}");
            assert!(ours.contains("it'") && ours.contains("gemini-ui' --ask"), "{ours}");
        }
        std::fs::remove_dir_all(&dir).expect("치우기");
        assert!(write_config(&dir, &Combo::default(), Path::new("/x")).is_err(), "Hyprland 설정이 없으면 만들지 않는다");
    }
}
