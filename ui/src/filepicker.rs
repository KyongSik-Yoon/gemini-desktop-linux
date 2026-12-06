use crate::i18n::{Locale, t};
use iced::futures::StreamExt;
use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::atomic::{AtomicU64, Ordering};
use zbus::zvariant::{ObjectPath, OwnedValue, Value};
use zbus::{Connection, Proxy};

static REQ_COUNTER: AtomicU64 = AtomicU64::new(1);

struct PortalChooserConfig<'a> {
    token_prefix: &'a str,
    title: &'a str,
    accept_label: &'a str,
    directory: bool,
    multiple: bool,
    kind_label: &'a str,
}

async fn open_portal_file_chooser(cfg: PortalChooserConfig<'_>) -> Result<Vec<PathBuf>, String> {
    let conn = Connection::session()
        .await
        .map_err(|e| format!("세션 D-Bus 연결 실패: {e}"))?;

    let unique = conn
        .unique_name()
        .ok_or_else(|| "D-Bus 고유 이름을 가져올 수 없습니다".to_string())?
        .as_str()
        .trim_start_matches(':')
        .replace('.', "_");

    let seq = REQ_COUNTER.fetch_add(1, Ordering::Relaxed);
    let token = format!("{}_{}_{seq}", cfg.token_prefix, std::process::id());
    let req_path = format!("/org/freedesktop/portal/desktop/request/{unique}/{token}");
    let obj_path = ObjectPath::try_from(req_path.as_str())
        .map_err(|e| format!("요청 객체 경로 생성 실패: {e}"))?;

    let req_proxy = Proxy::new(
        &conn,
        "org.freedesktop.portal.Desktop",
        obj_path,
        "org.freedesktop.portal.Request",
    )
    .await
    .map_err(|e| format!("Portal Request 프록시 생성 실패: {e}"))?;

    let mut response_stream = req_proxy
        .receive_signal("Response")
        .await
        .map_err(|e| format!("Portal Response 시그널 구독 실패: {e}"))?;

    let chooser = Proxy::new(
        &conn,
        "org.freedesktop.portal.Desktop",
        "/org/freedesktop/portal/desktop",
        "org.freedesktop.portal.FileChooser",
    )
    .await
    .map_err(|e| format!("FileChooser 프록시 생성 실패: {e}"))?;

    let mut options: HashMap<&str, Value<'_>> = HashMap::new();
    options.insert("handle_token", Value::from(token.as_str()));
    if cfg.directory {
        options.insert("directory", Value::from(true));
    }
    options.insert("multiple", Value::from(cfg.multiple));
    options.insert("accept_label", Value::from(cfg.accept_label));

    let _handle: zbus::zvariant::OwnedObjectPath = chooser
        .call("OpenFile", &("", cfg.title, options))
        .await
        .map_err(|e| format!("{} 호출 실패: {e}", cfg.kind_label))?;

    let Some(signal) = response_stream.next().await else {
        return Ok(Vec::new());
    };

    let (code, results): (u32, HashMap<String, OwnedValue>) = signal
        .body()
        .deserialize()
        .map_err(|e| format!("{} 응답 파싱 실패: {e}", cfg.kind_label))?;

    if code != 0 {
        // 사용자가 취소한 경우 빈 목록 반환
        return Ok(Vec::new());
    }

    let mut paths = Vec::new();
    if let Some(uris_val) = results.get("uris")
        && let Ok(uris) = <Vec<String>>::try_from(uris_val.clone())
    {
        for uri in uris {
            if let Some(path) = file_uri_to_path(&uri) {
                let matches_kind = if cfg.directory {
                    path.is_dir()
                } else {
                    path.is_file()
                };
                if matches_kind {
                    paths.push(path);
                }
            }
        }
    }
    Ok(paths)
}

/// XDG Desktop Portal(`org.freedesktop.portal.FileChooser`)을 통해 네이티브 파일 선택기를 연다.
pub async fn pick_files(locale: Locale) -> Result<Vec<PathBuf>, String> {
    open_portal_file_chooser(PortalChooserConfig {
        token_prefix: "gemini_ui",
        title: t(locale, "첨부할 파일 선택"),
        accept_label: t(locale, "첨부"),
        directory: false,
        multiple: true,
        kind_label: t(locale, "파일 선택기"),
    })
    .await
}

/// XDG Desktop Portal을 통해 원격 제어 허용 폴더를 하나 선택한다.
pub async fn pick_folder(locale: Locale) -> Result<Option<PathBuf>, String> {
    let paths = open_portal_file_chooser(PortalChooserConfig {
        token_prefix: "gemini_ui_dir",
        title: t(locale, "원격 제어에 허용할 폴더 선택"),
        accept_label: t(locale, "허용"),
        directory: true,
        multiple: false,
        kind_label: t(locale, "폴더 선택기"),
    })
    .await?;
    Ok(paths.into_iter().next())
}

fn file_uri_to_path(uri: &str) -> Option<PathBuf> {
    let after_scheme = uri.strip_prefix("file://")?;
    let raw = if after_scheme.starts_with('/') {
        after_scheme
    } else if after_scheme
        .get(..10)
        .is_some_and(|prefix| prefix.eq_ignore_ascii_case("localhost/"))
    {
        &after_scheme[9..]
    } else {
        return None;
    };

    let bytes = raw.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%'
            && i + 2 < bytes.len()
            && let (Some(hi), Some(lo)) = (hex_val(bytes[i + 1]), hex_val(bytes[i + 2]))
        {
            out.push((hi << 4) | lo);
            i += 3;
            continue;
        }
        out.push(bytes[i]);
        i += 1;
    }

    if out.contains(&0) {
        return None;
    }

    #[cfg(unix)]
    {
        use std::ffi::OsString;
        use std::os::unix::ffi::OsStringExt;
        Some(PathBuf::from(OsString::from_vec(out)))
    }
    #[cfg(not(unix))]
    {
        let decoded = String::from_utf8(out).ok()?;
        Some(PathBuf::from(decoded))
    }
}

fn hex_val(b: u8) -> Option<u8> {
    match b {
        b'0'..=b'9' => Some(b - b'0'),
        b'a'..=b'f' => Some(b - b'a' + 10),
        b'A'..=b'F' => Some(b - b'A' + 10),
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn file_uri_표준_및_localhost_경로_디코딩() {
        assert_eq!(
            file_uri_to_path("file:///home/user/doc.txt"),
            Some(PathBuf::from("/home/user/doc.txt"))
        );
        assert_eq!(
            file_uri_to_path("file://localhost/home/user/doc.txt"),
            Some(PathBuf::from("/home/user/doc.txt"))
        );
        assert_eq!(
            file_uri_to_path("file://LOCALHOST/var/log/app.log"),
            Some(PathBuf::from("/var/log/app.log"))
        );
        // 원격 호스트나 잘못된 스킴, NUL 바이트는 거부한다.
        assert_eq!(file_uri_to_path("file://otherhost/share/a.txt"), None);
        assert_eq!(file_uri_to_path("file://localhost"), None);
        assert_eq!(file_uri_to_path("https://example.com/a.txt"), None);
        assert_eq!(file_uri_to_path("file:///tmp/bad%00name.txt"), None);
    }

    #[test]
    fn file_uri_퍼센트_인코딩_한글_공백_디코딩() {
        assert_eq!(
            file_uri_to_path("file:///tmp/%ED%95%9C%EA%B8%80%20%ED%8C%8C%EC%9D%BC%201.png"),
            Some(PathBuf::from("/tmp/한글 파일 1.png"))
        );
        assert_eq!(
            file_uri_to_path("file://localhost/tmp/hello%20world%2520.txt"),
            Some(PathBuf::from("/tmp/hello world%20.txt"))
        );
    }

    #[cfg(unix)]
    #[test]
    fn file_uri_비_utf8_바이트_손실_없이_복원() {
        use std::os::unix::ffi::OsStrExt;

        let path = file_uri_to_path("file:///tmp/raw_%FF%FE_file.bin")
            .expect("비-UTF-8 바이트 파일명도 복원되어야 함");
        assert_eq!(path.as_os_str().as_bytes(), b"/tmp/raw_\xff\xfe_file.bin");
    }
}
