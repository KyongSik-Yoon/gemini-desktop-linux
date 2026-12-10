use std::fs::{self, OpenOptions};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use tokio::process::Command as AsyncCommand;

const MEDIA_DIR_NAME: &str = "gemini-ui-media";
const SCREEN_FILE_PREFIX: &str = "gemini-screen-";
const VOICE_FILE_PREFIX: &str = "gemini-voice-";
const CLIPBOARD_FILE_PREFIX: &str = "gemini-clipboard-";
const STALE_MEDIA_MAX_AGE: Duration = Duration::from_secs(24 * 60 * 60);
const CLIPBOARD_CMD_TIMEOUT: Duration = Duration::from_secs(3);
const MAX_CLIPBOARD_IMAGE_BYTES: usize = 50 * 1024 * 1024;

static MEDIA_FILE_SEQ: AtomicU64 = AtomicU64::new(1);

fn timestamp_ms() -> u128 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis())
        .unwrap_or(0)
}

#[cfg(unix)]
pub(crate) fn current_uid() -> u32 {
    use std::os::unix::fs::MetadataExt;
    if let Ok(meta) = fs::metadata("/proc/self") {
        return meta.uid();
    }
    std::env::var("UID")
        .ok()
        .and_then(|v| v.parse::<u32>().ok())
        .unwrap_or_else(std::process::id)
}

#[cfg(not(unix))]
pub(crate) fn current_uid() -> u32 {
    std::process::id()
}

fn resolve_media_temp_dir_from(
    runtime_dir: Option<&str>,
    cache_home: Option<&str>,
    home: Option<&str>,
    temp_dir: &Path,
    uid: u32,
) -> PathBuf {
    if let Some(dir) = runtime_dir.filter(|s| !s.is_empty()) {
        return PathBuf::from(dir).join(MEDIA_DIR_NAME);
    }
    if let Some(dir) = cache_home.filter(|s| !s.is_empty()) {
        return PathBuf::from(dir).join(MEDIA_DIR_NAME);
    }
    if let Some(dir) = home.filter(|s| !s.is_empty()) {
        return PathBuf::from(dir).join(".cache").join(MEDIA_DIR_NAME);
    }
    temp_dir
        .join(format!("gemini-ui-{uid}"))
        .join(MEDIA_DIR_NAME)
}

/// 이 앱이 생성하는 임시 화면 캡처·음성 녹음 파일 전용 디렉터리 경로를 반환한다.
pub fn media_temp_dir() -> PathBuf {
    let runtime_dir = std::env::var("XDG_RUNTIME_DIR").ok();
    let cache_home = std::env::var("XDG_CACHE_HOME").ok();
    let home = std::env::var("HOME").ok();
    resolve_media_temp_dir_from(
        runtime_dir.as_deref(),
        cache_home.as_deref(),
        home.as_deref(),
        &std::env::temp_dir(),
        current_uid(),
    )
}

fn ensure_media_temp_dir_at(dir: &Path) -> Result<PathBuf, String> {
    if let Some(parent) = dir.parent()
        && parent
            .file_name()
            .and_then(|n| n.to_str())
            .is_some_and(|n| n.starts_with("gemini-ui-"))
    {
        fs::create_dir_all(parent)
            .map_err(|e| format!("임시 미디어 상위 디렉터리 생성 실패: {e}"))?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::{MetadataExt, PermissionsExt};
            let pmeta = fs::symlink_metadata(parent)
                .map_err(|e| format!("임시 미디어 상위 디렉터리 확인 실패: {e}"))?;
            if pmeta.file_type().is_symlink() || !pmeta.is_dir() {
                return Err("임시 미디어 상위 경로가 안전한 디렉터리가 아닙니다".into());
            }
            if pmeta.uid() != current_uid() {
                return Err("임시 미디어 상위 디렉터리 소유자가 현재 사용자와 다릅니다".into());
            }
            fs::set_permissions(parent, fs::Permissions::from_mode(0o700))
                .map_err(|e| format!("임시 미디어 상위 디렉터리 권한 설정 실패: {e}"))?;
        }
    }

    fs::create_dir_all(dir).map_err(|e| format!("임시 미디어 디렉터리 생성 실패: {e}"))?;
    let meta =
        fs::symlink_metadata(dir).map_err(|e| format!("임시 미디어 디렉터리 확인 실패: {e}"))?;
    if meta.file_type().is_symlink() || !meta.is_dir() {
        return Err("임시 미디어 경로가 안전한 디렉터리가 아닙니다".into());
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::{MetadataExt, PermissionsExt};
        if meta.uid() != current_uid() {
            return Err("임시 미디어 디렉터리 소유자가 현재 사용자와 다릅니다".into());
        }
        fs::set_permissions(dir, fs::Permissions::from_mode(0o700))
            .map_err(|e| format!("임시 미디어 디렉터리 권한 설정 실패: {e}"))?;
    }
    Ok(dir.to_path_buf())
}

fn ensure_media_temp_dir() -> Result<PathBuf, String> {
    ensure_media_temp_dir_at(&media_temp_dir())
}

fn enforce_file_mode_0600(path: &Path) {
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = fs::set_permissions(path, fs::Permissions::from_mode(0o600));
    }
    #[cfg(not(unix))]
    let _ = path;
}

fn next_media_file_path(dir: &Path, prefix: &str, ext: &str) -> PathBuf {
    let seq = MEDIA_FILE_SEQ.fetch_add(1, Ordering::Relaxed);
    dir.join(format!(
        "{prefix}{}-{}-{seq}.{ext}",
        std::process::id(),
        timestamp_ms()
    ))
}

fn create_private_media_file(dir: &Path, prefix: &str, ext: &str) -> Result<PathBuf, String> {
    for _ in 0..8 {
        let path = next_media_file_path(dir, prefix, ext);
        let mut opts = OpenOptions::new();
        opts.write(true).create_new(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            opts.mode(0o600);
        }
        match opts.open(&path) {
            Ok(_) => {
                enforce_file_mode_0600(&path);
                return Ok(path);
            }
            Err(e) if e.kind() == std::io::ErrorKind::AlreadyExists => continue,
            Err(e) => return Err(format!("임시 미디어 파일 생성 실패: {e}")),
        }
    }
    Err("고유한 임시 미디어 파일 경로를 생성하지 못했습니다".into())
}

fn has_managed_media_prefix(path: &Path) -> bool {
    path.file_name()
        .and_then(|n| n.to_str())
        .is_some_and(|name| {
            name.starts_with(SCREEN_FILE_PREFIX)
                || name.starts_with(VOICE_FILE_PREFIX)
                || name.starts_with(CLIPBOARD_FILE_PREFIX)
        })
}

fn is_managed_media_file_in(path: &Path, media_dir: &Path) -> bool {
    if !has_managed_media_prefix(path) {
        return false;
    }
    let Ok(lmeta) = fs::symlink_metadata(path) else {
        return false;
    };
    if !lmeta.file_type().is_file() {
        return false;
    }
    let Some(parent) = path.parent() else {
        return false;
    };
    let (Ok(canon_dir), Ok(canon_parent)) = (fs::canonicalize(media_dir), fs::canonicalize(parent))
    else {
        return false;
    };
    canon_parent == canon_dir
}

/// 경로가 이 앱의 전용 임시 미디어 디렉터리 소속 정규 파일인지 안전하게 판별한다.
pub fn is_managed_media_file(path: &Path) -> bool {
    is_managed_media_file_in(path, &media_temp_dir())
}

fn remove_managed_media_file_in(path: &Path, media_dir: &Path) -> bool {
    if !is_managed_media_file_in(path, media_dir) {
        return false;
    }
    fs::remove_file(path).is_ok()
}

/// 이 앱의 임시 미디어 디렉터리 소속 파일인 경우에만 안전하게 삭제한다.
/// 사용자가 파일 피커로 선택한 일반 파일이나 심볼릭 링크는 절대 삭제하지 않는다.
pub fn remove_managed_media_file(path: &Path) -> bool {
    remove_managed_media_file_in(path, &media_temp_dir())
}

fn cleanup_stale_media_files_in(dir: &Path, max_age: Duration) -> usize {
    let Ok(dmeta) = fs::symlink_metadata(dir) else {
        return 0;
    };
    if dmeta.file_type().is_symlink() || !dmeta.is_dir() {
        return 0;
    }
    let Ok(entries) = fs::read_dir(dir) else {
        return 0;
    };
    let now = SystemTime::now();
    let mut removed = 0usize;
    for entry in entries.flatten() {
        let path = entry.path();
        if !has_managed_media_prefix(&path) {
            continue;
        }
        let Ok(lmeta) = fs::symlink_metadata(&path) else {
            continue;
        };
        if !lmeta.file_type().is_file() {
            continue;
        }
        let Ok(modified) = lmeta.modified() else {
            continue;
        };
        if now
            .duration_since(modified)
            .map(|age| age >= max_age)
            .unwrap_or(false)
            && fs::remove_file(&path).is_ok()
        {
            removed += 1;
        }
    }
    removed
}

/// 앱 시작 시 전용 미디어 디렉터리의 24시간 이상 경과한 오래된 임시 파일을 정리한다.
pub fn cleanup_stale_media_files() -> usize {
    cleanup_stale_media_files_in(&media_temp_dir(), STALE_MEDIA_MAX_AGE)
}

/// 화면 영역 또는 전체 화면을 캡처해 PNG 임시 파일 경로를 반환한다.
/// Wayland에서는 `slurp + grim`(폴백: `grim`)을, X11에서는 ImageMagick `import` 또는 `scrot`를 사용한다.
pub async fn capture_screen() -> Result<PathBuf, String> {
    let media_dir = ensure_media_temp_dir()?;
    let is_wayland = std::env::var_os("WAYLAND_DISPLAY").is_some();

    if is_wayland {
        // 1. Wayland: slurp로 영역 선택 시도 (취소/드롭 시 잔여 포인터 그랩 프로세스 정리)
        match AsyncCommand::new("slurp")
            .kill_on_drop(true)
            .output()
            .await
        {
            Ok(sel) => {
                if !sel.status.success() {
                    return Err("화면 캡처가 취소되었습니다".into());
                }
                let geom = String::from_utf8_lossy(&sel.stdout).trim().to_string();
                if geom.is_empty() {
                    return Err("선택된 화면 영역이 없습니다".into());
                }
                let out_path = create_private_media_file(&media_dir, SCREEN_FILE_PREFIX, "png")?;
                let cap = match AsyncCommand::new("grim")
                    .args(["-g", &geom, &out_path.to_string_lossy()])
                    .output()
                    .await
                {
                    Ok(cap) => cap,
                    Err(e) => {
                        let _ = fs::remove_file(&out_path);
                        return Err(format!("grim 실행 실패: {e}"));
                    }
                };
                if !cap.status.success() {
                    let _ = fs::remove_file(&out_path);
                    let err = String::from_utf8_lossy(&cap.stderr);
                    return Err(format!("화면 캡처 실패: {}", err.trim()));
                }
                enforce_file_mode_0600(&out_path);
                return Ok(out_path);
            }
            Err(_) => {
                // slurp 미설치 시 grim 전체 화면 폴백
                let out_path = create_private_media_file(&media_dir, SCREEN_FILE_PREFIX, "png")?;
                match AsyncCommand::new("grim").arg(&out_path).output().await {
                    Ok(cap) if cap.status.success() => {
                        enforce_file_mode_0600(&out_path);
                        return Ok(out_path);
                    }
                    Ok(cap) => {
                        let _ = fs::remove_file(&out_path);
                        let err = String::from_utf8_lossy(&cap.stderr);
                        return Err(format!("화면 캡처 실패: {}", err.trim()));
                    }
                    Err(_) => {
                        let _ = fs::remove_file(&out_path);
                    }
                }
            }
        }
    }

    // 2. X11 폴백 (또는 Wayland에서 grim 미설치 시): ImageMagick import → scrot 순으로 시도
    let import_path = create_private_media_file(&media_dir, SCREEN_FILE_PREFIX, "png")?;
    if let Ok(cap) = AsyncCommand::new("import")
        .args(["-window", "root", &import_path.to_string_lossy()])
        .output()
        .await
        && cap.status.success()
    {
        enforce_file_mode_0600(&import_path);
        return Ok(import_path);
    }
    let _ = fs::remove_file(&import_path);

    // scrot은 기존 파일이 있으면 덮어쓰지 않고 이름을 바꿀 수 있으므로 0700 디렉터리 내 새 경로로 생성 후 0600 적용
    let scrot_path = next_media_file_path(&media_dir, SCREEN_FILE_PREFIX, "png");
    if let Ok(cap) = AsyncCommand::new("scrot").arg(&scrot_path).output().await {
        if cap.status.success() {
            enforce_file_mode_0600(&scrot_path);
            return Ok(scrot_path);
        }
        let _ = fs::remove_file(&scrot_path);
        let err = String::from_utf8_lossy(&cap.stderr);
        return Err(format!("화면 캡처 실패: {}", err.trim()));
    }

    Err(if is_wayland {
        "화면 캡처 도구(grim/slurp)를 찾을 수 없습니다".into()
    } else {
        "화면 캡처 도구(import 또는 scrot)를 찾을 수 없습니다".into()
    })
}

/// 클립보드 타깃 목록에서 지원하는 이미지 MIME 타입을 우선순위에 따라 선택한다.
fn select_clipboard_image_mime(targets: &str) -> Option<(&'static str, &'static str)> {
    const SUPPORTED: [(&str, &str); 6] = [
        ("image/png", "png"),
        ("image/jpeg", "jpg"),
        ("image/jpg", "jpg"),
        ("image/webp", "webp"),
        ("image/gif", "gif"),
        ("image/bmp", "bmp"),
    ];
    let offered: Vec<String> = targets
        .lines()
        .map(|line| {
            line.split(';')
                .next()
                .unwrap_or("")
                .trim()
                .to_ascii_lowercase()
        })
        .filter(|s| !s.is_empty())
        .collect();
    for (mime, ext) in SUPPORTED {
        if offered.iter().any(|t| t == mime) {
            return Some((mime, ext));
        }
    }
    None
}

fn write_clipboard_image_bytes(dir: &Path, ext: &str, bytes: &[u8]) -> Result<PathBuf, String> {
    if bytes.is_empty() {
        return Err("클립보드 이미지 데이터가 비어 있습니다".into());
    }
    if bytes.len() > MAX_CLIPBOARD_IMAGE_BYTES {
        return Err("클립보드 이미지 크기가 너무 큽니다 (최대 50MB)".into());
    }
    let out_path = create_private_media_file(dir, CLIPBOARD_FILE_PREFIX, ext)?;
    if let Err(e) = fs::write(&out_path, bytes) {
        let _ = fs::remove_file(&out_path);
        return Err(format!("클립보드 이미지 저장 실패: {e}"));
    }
    enforce_file_mode_0600(&out_path);
    Ok(out_path)
}

async fn run_clipboard_command(
    program: &str,
    args: &[&str],
) -> Result<std::process::Output, String> {
    let mut cmd = AsyncCommand::new(program);
    cmd.args(args).kill_on_drop(true);
    match tokio::time::timeout(CLIPBOARD_CMD_TIMEOUT, cmd.output()).await {
        Ok(Ok(output)) => Ok(output),
        Ok(Err(e)) => Err(format!("{program} 실행 실패: {e}")),
        Err(_) => Err(format!("{program} 응답 시간 초과")),
    }
}

/// 시스템 클립보드에 이미지가 들어 있으면 전용 임시 디렉터리에 저장하고 경로를 반환한다.
/// 클립보드에 이미지가 없거나 텍스트만 들어 있으면 `Ok(None)`을 반환한다.
/// Wayland에서는 `wl-paste`, X11에서는 `xclip`을 사용한다.
pub async fn read_clipboard_image() -> Result<Option<PathBuf>, String> {
    let is_wayland = std::env::var_os("WAYLAND_DISPLAY").is_some();
    let is_x11 = std::env::var_os("DISPLAY").is_some();

    if is_wayland {
        match run_clipboard_command("wl-paste", &["--list-types"]).await {
            Ok(list_out) => {
                if !list_out.status.success() {
                    return Ok(None);
                }
                let types = String::from_utf8_lossy(&list_out.stdout);
                let Some((mime, ext)) = select_clipboard_image_mime(&types) else {
                    return Ok(None);
                };
                let img_out =
                    run_clipboard_command("wl-paste", &["--no-newline", "--type", mime]).await?;
                if !img_out.status.success() {
                    let err = String::from_utf8_lossy(&img_out.stderr);
                    return Err(format!("클립보드 이미지 읽기 실패: {}", err.trim()));
                }
                let media_dir = ensure_media_temp_dir()?;
                let path = write_clipboard_image_bytes(&media_dir, ext, &img_out.stdout)?;
                return Ok(Some(path));
            }
            Err(_) => {
                // wl-paste 미설치·실패 시 X11(DISPLAY) 폴백으로 진행
            }
        }
    }

    if is_x11
        && let Ok(list_out) =
            run_clipboard_command("xclip", &["-selection", "clipboard", "-t", "TARGETS", "-o"])
                .await
    {
        if !list_out.status.success() {
            return Ok(None);
        }
        let types = String::from_utf8_lossy(&list_out.stdout);
        let Some((mime, ext)) = select_clipboard_image_mime(&types) else {
            return Ok(None);
        };
        let img_out =
            run_clipboard_command("xclip", &["-selection", "clipboard", "-t", mime, "-o"]).await?;
        if !img_out.status.success() {
            let err = String::from_utf8_lossy(&img_out.stderr);
            return Err(format!("클립보드 이미지 읽기 실패: {}", err.trim()));
        }
        let media_dir = ensure_media_temp_dir()?;
        let path = write_clipboard_image_bytes(&media_dir, ext, &img_out.stdout)?;
        return Ok(Some(path));
    }

    Ok(None)
}

/// PipeWire(`pw-record`) 또는 ALSA(`arecord`)를 이용한 실시간 음성 녹음 세션.
pub struct VoiceRecorder {
    child: Child,
    path: PathBuf,
    keep_file: bool,
}

impl VoiceRecorder {
    pub fn start() -> Result<Self, String> {
        let media_dir = ensure_media_temp_dir()?;
        let path = create_private_media_file(&media_dir, VOICE_FILE_PREFIX, "wav")?;
        let path_str = path.to_string_lossy().to_string();

        // pw-record 우선, 실패 시 arecord 폴백
        let child = match Command::new("pw-record")
            .args(["--format", "s16", "--rate", "16000", "--channels", "1", &path_str])
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .or_else(|_| {
                Command::new("arecord")
                    .args(["-f", "S16_LE", "-r", "16000", "-c", "1", "-t", "wav", &path_str])
                    .stdin(Stdio::null())
                    .stdout(Stdio::null())
                    .stderr(Stdio::null())
                    .spawn()
            }) {
            Ok(child) => child,
            Err(e) => {
                let _ = fs::remove_file(&path);
                return Err(format!("마이크 녹음 시작 실패 (pw-record/arecord 확인 필요): {e}"));
            }
        };

        Ok(Self {
            child,
            path,
            keep_file: false,
        })
    }

    /// 녹음 프로세스에 SIGINT를 보내 WAV 헤더를 정상 마무리하고 파일 경로를 반환한다.
    pub fn stop(mut self) -> Result<PathBuf, String> {
        let already_exited = matches!(self.child.try_wait(), Ok(Some(_)));
        if !already_exited {
            let pid = self.child.id().to_string();
            let _ = Command::new("kill")
                .args(["-INT", &pid])
                .stdin(Stdio::null())
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .status();

            let mut exited = false;
            for _ in 0..20 {
                if let Ok(Some(_)) = self.child.try_wait() {
                    exited = true;
                    break;
                }
                std::thread::sleep(Duration::from_millis(25));
            }
            if !exited {
                let _ = self.child.kill();
                let _ = self.child.wait();
            }
        }

        let meta =
            fs::metadata(&self.path).map_err(|e| format!("녹음 파일을 읽을 수 없습니다: {e}"))?;
        if meta.len() <= 44 {
            let _ = fs::remove_file(&self.path);
            return Err("녹음된 음성이 너무 짧습니다".into());
        }
        enforce_file_mode_0600(&self.path);
        self.keep_file = true;
        Ok(self.path.clone())
    }
}

impl Drop for VoiceRecorder {
    fn drop(&mut self) {
        if !matches!(self.child.try_wait(), Ok(Some(_))) {
            let _ = self.child.kill();
            let _ = self.child.wait();
        }
        if !self.keep_file {
            let _ = fs::remove_file(&self.path);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn make_test_root(tag: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "gemini-ui-capture-test-{tag}-{}-{}",
            std::process::id(),
            MEDIA_FILE_SEQ.fetch_add(1, Ordering::Relaxed)
        ));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).expect("테스트 루트 디렉터리 생성");
        dir
    }

    #[test]
    fn 임시_미디어_디렉터리_우선순위_결정() {
        let tmp = Path::new("/tmp");
        assert_eq!(
            resolve_media_temp_dir_from(
                Some("/run/user/1000"),
                Some("/home/u/.cache"),
                Some("/home/u"),
                tmp,
                1000
            ),
            PathBuf::from("/run/user/1000/gemini-ui-media")
        );
        assert_eq!(
            resolve_media_temp_dir_from(
                Some(""),
                Some("/home/u/custom-cache"),
                Some("/home/u"),
                tmp,
                1000
            ),
            PathBuf::from("/home/u/custom-cache/gemini-ui-media")
        );
        assert_eq!(
            resolve_media_temp_dir_from(None, None, Some("/home/u"), tmp, 1000),
            PathBuf::from("/home/u/.cache/gemini-ui-media")
        );
        assert_eq!(
            resolve_media_temp_dir_from(None, None, None, tmp, 1000),
            PathBuf::from("/tmp/gemini-ui-1000/gemini-ui-media")
        );
    }

    #[test]
    fn 전용_디렉터리_0700_및_파일_0600_권한과_안전_삭제_판별() {
        let root = make_test_root("perms");
        let media_dir = ensure_media_temp_dir_at(&root.join(MEDIA_DIR_NAME))
            .expect("전용 미디어 디렉터리 생성");
        let managed = create_private_media_file(&media_dir, SCREEN_FILE_PREFIX, "png")
            .expect("임시 캡처 파일 생성");

        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let dir_mode = fs::metadata(&media_dir).unwrap().permissions().mode() & 0o777;
            let file_mode = fs::metadata(&managed).unwrap().permissions().mode() & 0o777;
            assert_eq!(dir_mode, 0o700);
            assert_eq!(file_mode, 0o600);
        }

        // 외부 일반 사용자 파일 및 전용 디렉터리 내 비대상 파일·심볼릭 링크는 절대 삭제되지 않아야 한다.
        let user_file = root.join("gemini-screen-user.png");
        fs::write(&user_file, b"keep").unwrap();
        let unrelated_in_media = media_dir.join("notes.txt");
        fs::write(&unrelated_in_media, b"keep").unwrap();
        let traversal = media_dir.join("..").join("gemini-screen-user.png");

        #[cfg(unix)]
        let symlink_in_media = {
            let link = media_dir.join("gemini-screen-link.png");
            std::os::unix::fs::symlink(&user_file, &link).unwrap();
            link
        };

        assert!(is_managed_media_file_in(&managed, &media_dir));
        assert!(!is_managed_media_file_in(&user_file, &media_dir));
        assert!(!is_managed_media_file_in(&unrelated_in_media, &media_dir));
        assert!(!is_managed_media_file_in(&traversal, &media_dir));
        #[cfg(unix)]
        assert!(!is_managed_media_file_in(&symlink_in_media, &media_dir));

        assert!(!remove_managed_media_file_in(&user_file, &media_dir));
        assert!(!remove_managed_media_file_in(&unrelated_in_media, &media_dir));
        assert!(!remove_managed_media_file_in(&traversal, &media_dir));
        #[cfg(unix)]
        assert!(!remove_managed_media_file_in(&symlink_in_media, &media_dir));
        assert!(user_file.exists());
        assert!(unrelated_in_media.exists());

        assert!(remove_managed_media_file_in(&managed, &media_dir));
        assert!(!managed.exists());

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn 오래된_임시_미디어_정리_및_음성_드롭_정리() {
        let root = make_test_root("cleanup");
        let media_dir = ensure_media_temp_dir_at(&root.join(MEDIA_DIR_NAME))
            .expect("전용 미디어 디렉터리 생성");
        let f1 = create_private_media_file(&media_dir, SCREEN_FILE_PREFIX, "png").unwrap();
        let f2 = create_private_media_file(&media_dir, VOICE_FILE_PREFIX, "wav").unwrap();
        let non_managed = media_dir.join("other.dat");
        fs::write(&non_managed, b"keep").unwrap();

        // 24시간 기준으로는 방금 만든 파일이 유지되어야 한다.
        assert_eq!(cleanup_stale_media_files_in(&media_dir, STALE_MEDIA_MAX_AGE), 0);
        assert!(f1.exists() && f2.exists());

        // 만료 기준 0초로 호출하면 관리 대상 파일만 정리되고 비관리 파일은 유지된다.
        assert_eq!(cleanup_stale_media_files_in(&media_dir, Duration::ZERO), 2);
        assert!(!f1.exists() && !f2.exists());
        assert!(non_managed.exists());

        // VoiceRecorder가 stop() 없이 드롭되면 미사용 임시 WAV 파일이 자동 정리되어야 한다.
        let orphan_wav = create_private_media_file(&media_dir, VOICE_FILE_PREFIX, "wav").unwrap();
        assert!(orphan_wav.exists());
        if let Ok(child) = Command::new("sleep")
            .arg("5")
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
        {
            let rec = VoiceRecorder {
                child,
                path: orphan_wav.clone(),
                keep_file: false,
            };
            drop(rec);
            assert!(!orphan_wav.exists());
        }

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn 이미_종료된_녹음_프로세스_stop시_안전하게_종료() {
        let root = make_test_root("stopped-child");
        let media_dir = ensure_media_temp_dir_at(&root.join(MEDIA_DIR_NAME))
            .expect("전용 미디어 디렉터리 생성");
        let wav_path = create_private_media_file(&media_dir, VOICE_FILE_PREFIX, "wav").unwrap();
        // WAV 헤더(44바이트)보다 큰 더미 데이터를 미리 기록
        fs::write(&wav_path, vec![0u8; 64]).unwrap();

        if let Ok(mut child) = Command::new("true")
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
        {
            // 프로세스가 종료될 때까지 대기(아직 reap 전)
            for _ in 0..20 {
                if matches!(child.try_wait(), Ok(Some(_))) {
                    break;
                }
                std::thread::sleep(Duration::from_millis(10));
            }
            let rec = VoiceRecorder {
                child,
                path: wav_path.clone(),
                keep_file: false,
            };
            let out = rec.stop().expect("이미 종료된 프로세스에서도 정상 반환");
            assert_eq!(out, wav_path);
            assert!(wav_path.exists());
        }

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn 클립보드_이미지_mime_우선순위_선택() {
        assert_eq!(
            select_clipboard_image_mime("text/plain\nimage/bmp\nimage/png\n"),
            Some(("image/png", "png"))
        );
        assert_eq!(
            select_clipboard_image_mime("TIMESTAMP\nTARGETS\nimage/jpeg;charset=binary\n"),
            Some(("image/jpeg", "jpg"))
        );
        assert_eq!(
            select_clipboard_image_mime("image/webp\n"),
            Some(("image/webp", "webp"))
        );
        assert_eq!(
            select_clipboard_image_mime("text/plain;charset=utf-8\nUTF8_STRING\n"),
            None
        );
    }

    #[test]
    fn 클립보드_이미지_임시파일_저장_및_관리대상_삭제() {
        let root = make_test_root("clipboard-img");
        let media_dir = ensure_media_temp_dir_at(&root.join(MEDIA_DIR_NAME))
            .expect("전용 미디어 디렉터리 생성");
        let png_bytes = b"\x89PNG\r\n\x1a\nfake-png-body";
        let saved = write_clipboard_image_bytes(&media_dir, "png", png_bytes)
            .expect("클립보드 이미지 저장");

        assert!(saved.exists());
        assert_eq!(fs::read(&saved).unwrap(), png_bytes);
        assert!(is_managed_media_file_in(&saved, &media_dir));
        assert!(remove_managed_media_file_in(&saved, &media_dir));
        assert!(!saved.exists());

        assert!(write_clipboard_image_bytes(&media_dir, "png", b"").is_err());
        let _ = fs::remove_dir_all(&root);
    }
}
