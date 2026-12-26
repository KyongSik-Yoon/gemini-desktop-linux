use std::env;

/// 사용자가 선택한 UI 언어 설정 (`system`, `ko`, `en`, `ja`, `zh`).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum LanguagePref {
    #[default]
    System,
    Ko,
    En,
    Ja,
    Zh,
}

/// 실제 렌더링에 적용되는 활성 로케일.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Locale {
    Ko,
    En,
    Ja,
    Zh,
}

impl LanguagePref {
    pub const ALL: [Self; 5] = [Self::System, Self::Ko, Self::En, Self::Ja, Self::Zh];

    pub fn as_str(self) -> &'static str {
        match self {
            Self::System => "system",
            Self::Ko => "ko",
            Self::En => "en",
            Self::Ja => "ja",
            Self::Zh => "zh",
        }
    }

    pub fn from_str(s: &str) -> Self {
        match s.trim().to_ascii_lowercase().as_str() {
            "ko" | "ko-kr" | "ko_kr" => Self::Ko,
            "en" | "en-us" | "en_us" => Self::En,
            "ja" | "ja-jp" | "ja_jp" | "jp" => Self::Ja,
            "zh" | "zh-cn" | "zh_cn" | "zh-hans" | "zh_hans" | "zh-sg" | "zh_sg" | "zh-tw"
            | "zh_tw" | "zh-hk" | "zh_hk" | "zh-hant" | "zh_hant" => Self::Zh,
            _ => Self::System,
        }
    }

    pub fn resolve(self) -> Locale {
        match self {
            Self::Ko => Locale::Ko,
            Self::En => Locale::En,
            Self::Ja => Locale::Ja,
            Self::Zh => Locale::Zh,
            Self::System => Locale::from_env(),
        }
    }

    pub fn label(self, locale: Locale) -> &'static str {
        match self {
            Self::System => t(locale, "시스템"),
            Self::Ko => "한국어",
            Self::En => "English",
            Self::Ja => "日本語",
            Self::Zh => "中文",
        }
    }
}

impl Locale {
    /// 환경변수(`LC_ALL`, `LC_MESSAGES`, `LANG`)에서 시스템 로케일을 판별한다.
    pub fn from_env() -> Self {
        for key in ["LC_ALL", "LC_MESSAGES", "LANG"] {
            if let Ok(val) = env::var(key) {
                let trimmed = val.trim();
                if trimmed.is_empty()
                    || trimmed.eq_ignore_ascii_case("C")
                    || trimmed.eq_ignore_ascii_case("POSIX")
                {
                    continue;
                }
                return Self::from_lang_tag(trimmed);
            }
        }
        Self::En
    }

    pub fn from_lang_tag(tag: &str) -> Self {
        let lower = tag.trim().to_ascii_lowercase();
        if lower.starts_with("ko") {
            Self::Ko
        } else if lower.starts_with("ja") {
            Self::Ja
        } else if lower.starts_with("zh") {
            Self::Zh
        } else {
            Self::En
        }
    }
}

/// 인라인 4개 언어(한국어·영어·일본어·중국어) 분기 헬퍼.
pub fn pick<'a>(locale: Locale, ko: &'a str, en: &'a str, ja: &'a str, zh: &'a str) -> &'a str {
    match locale {
        Locale::Ko => ko,
        Locale::En => en,
        Locale::Ja => ja,
        Locale::Zh => zh,
    }
}

/// 한국어 기준 UI 문자열을 현재 로케일에 맞게 번역한다.
/// `Locale::Ko`일 때는 추가 할당 없이 원문을 그대로 반환한다.
pub fn t(locale: Locale, ko: &str) -> &str {
    if matches!(locale, Locale::Ko) {
        return ko;
    }
    let Some((en, ja, zh)) = lookup(ko) else {
        return ko;
    };
    match locale {
        Locale::Ko => ko,
        Locale::En => en,
        Locale::Ja => ja,
        Locale::Zh => zh,
    }
}

/// `(English, 日本語, 简体中文)` 번역 테이블.
fn lookup(ko: &str) -> Option<(&'static str, &'static str, &'static str)> {
    let entry = match ko {
        "직접 입력..." => ("Type a custom answer...", "自由に入力...", "输入自定义回答..."),
        "답변 보내기" => ("Send answer", "回答を送信", "发送回答"),
        "답변 완료" => ("Answered", "回答済み", "已回答"),
        "질문" => ("Question", "質問", "问题"),
        "이전" => ("Back", "戻る", "上一步"),
        "다음" => ("Next", "次へ", "下一步"),
        "여러 개를 고를 수 있습니다." => ("You can choose more than one.", "複数選択できます。", "可以选择多项。"),
        // 공통 · 테마 · 언어 · 필터 · 기능 모드
        "시스템" => ("System", "システム", "系统"),
        "라이트" => ("Light", "ライト", "浅色"),
        "다크" => ("Dark", "ダーク", "深色"),
        "전체" => ("All", "すべて", "全部"),
        "준비됨" => ("Ready", "準備完了", "就绪"),
        "확인 필요" => ("Needs attention", "要確認", "需要处理"),
        "진행 중" => ("In progress", "進行中", "进行中"),
        "고정됨" => ("Pinned", "固定済み", "已置顶"),
        "플래시카드" => ("Flashcards", "フラッシュカード", "抽认卡"),
        "퀴즈" => ("Quiz", "クイズ", "测验"),
        "동영상 만들기" => ("Create video", "動画を作成", "制作视频"),
        "이미지 생성" => ("Generate image", "画像を生成", "生成图片"),
        "음악 만들기" => ("Create music", "音楽を作成", "创作音乐"),
        "가이드 학습" => ("Guided Learning", "ガイド付き学習", "引导式学习"),
        "복사" => ("Copy", "コピー", "复制"),
        "공유" => ("Share", "共有", "分享"),
        "다시 생성" => ("Regenerate", "再生成", "重新生成"),
        "닫기" => ("Close", "閉じる", "关闭"),
        "추가" => ("Add", "追加", "添加"),
        "저장" => ("Save", "保存", "保存"),
        "삭제" => ("Delete", "削除", "删除"),
        "새로고침" => ("Refresh", "更新", "刷新"),
        "동기화" => ("Sync", "同期", "同步"),
        "켜짐" => ("On", "オン", "开启"),
        "꺼짐" => ("Off", "オフ", "关闭"),
        "예" => ("Yes", "はい", "是"),
        "취소" => ("Cancel", "キャンセル", "取消"),
        "연결됨" => ("Connected", "接続済み", "已连接"),
        "미연결" => ("Disconnected", "未接続", "未连接"),
        "오프라인" => ("Offline", "オフライン", "离线"),
        "대기" => ("Idle", "待機", "空闲"),
        "서버" => ("Cloud", "クラウド", "云端"),
        "로컬" => ("Local", "ローカル", "本地"),

        // 사이드바 · 내비게이션
        "새 채팅" => ("New chat", "新しいチャット", "新对话"),
        "라이브러리" => ("Library", "ライブラリ", "资料库"),
        "이미지" => ("Images", "画像", "图片"),
        "예약" => ("Schedules", "スケジュール", "定时任务"),
        "학생" => ("Student", "学習", "学习"),
        "더보기" => ("More", "もっと見る", "更多"),
        "노트북" => ("Notebooks", "ノートブック", "笔记本"),
        "새 노트북" => ("New notebook", "新しいノートブック", "新建笔记本"),
        "모든 노트북" => ("All notebooks", "すべてのノートブック", "所有笔记本"),
        "표시할 대화가 없습니다" => (
            "No conversations to show",
            "表示する会話がありません",
            "没有可显示的对话",
        ),
        "Gemini 사용자" => ("Gemini User", "Gemini ユーザー", "Gemini 用户"),
        "원격 연결됨" => ("Remote connected", "リモート接続済み", "远程已连接"),
        "원격 대기" => ("Remote idle", "リモート待機", "远程待机"),
        "원격 꺼짐" => ("Remote off", "リモートオフ", "远程已关闭"),
        "데몬 끊김" => ("Daemon offline", "デーモン切断", "守护进程离线"),
        "데몬 연결 중..." => (
            "Connecting to daemon...",
            "デーモンに接続中...",
            "正在连接守护进程...",
        ),
        "데몬 비정상" => ("Daemon unhealthy", "デーモン異常", "守护进程异常"),
        "데몬 미연결" => ("Daemon disconnected", "デーモン未接続", "守护进程未连接"),
        "새 제목" => ("New title", "新しいタイトル", "新标题"),

        // 환영 화면 · 컴포저 · 채팅
        "임시 채팅" => ("Temporary chat", "一時チャット", "临时对话"),
        "여기에 파일을 놓으면 질문에 첨부됩니다 (이미지·PDF·문서·코드)" => (
            "Drop files here to attach to your prompt (images, PDFs, docs, code)",
            "ここにファイルをドロップすると質問に添付されます（画像・PDF・文書・コード）",
            "将文件拖放到此处即可添加到提示词中（图片、PDF、文档、代码）",
        ),
        "임시 채팅 · 이 대화는 최근 항목에 표시되지 않으며 저장되지 않습니다." => (
            "Temporary chat · This chat won't appear in recent history or be saved.",
            "一時チャット · この会話は最近の履歴に表示されず、保存されません。",
            "临时对话 · 此对话不会显示在最近记录中，也不会被保存。",
        ),
        "이 대화는 최근 항목에 표시되지 않으며 저장되지 않습니다." => (
            "This chat won't appear in recent history or be saved.",
            "この会話は最近の履歴に表示されず、保存されません。",
            "此对话不会显示在最近记录中，也不会被保存。",
        ),
        "대화 이력을 불러오는 중..." => (
            "Loading conversation history...",
            "会話履歴を読み込み中...",
            "正在加载对话历史...",
        ),
        "목록에서 어떤 일을 처리해 드릴까요?" => (
            "What can I help you get done?",
            "どのようなタスクをお手伝いしましょうか？",
            "有什么任务需要我帮你完成？",
        ),
        "무엇을 도와드릴까요?" => (
            "Where should we start?",
            "何から始めましょうか？",
            "我们可以从哪里开始？",
        ),
        "채팅" => ("Chat", "チャット", "对话"),
        "태스크" => ("Tasks", "タスク", "任务"),
        "Gemini는 실수를 할 수 있으므로 다시 한번 확인하세요." => (
            "Gemini can make mistakes, so double-check it.",
            "Gemini は不正確な情報を表示することがあるため、回答を再確認してください。",
            "Gemini 可能会出错，请再次核实重要信息。",
        ),
        "태스크를 설명하세요" => (
            "Describe a task",
            "タスクを入力してください",
            "描述一个任务",
        ),
        "Gemini에게 물어보기" => ("Ask Gemini", "Gemini に相談", "向 Gemini 提问"),
        "캡처 중..." => ("Capturing...", "キャプチャ中...", "正在截屏..."),
        "화면 공유" => ("Share screen", "画面を共有", "共享屏幕"),
        "자동 모드" => ("Auto", "自動", "自动"),
        "원격 PC 선택" => ("Select remote PC", "リモート PC を選択", "选择远程电脑"),
        "사고 과정 숨기기" => ("Hide thinking", "思考プロセスを隠す", "隐藏思考过程"),
        "사고 과정 표시" => ("Show thinking", "思考プロセスを表示", "显示思考过程"),
        "원격 도구 실행" => ("Remote tool execution", "リモートツール実行", "远程工具执行"),
        "첨부한 음성 녹음을 듣고 답변해 주세요." => (
            "Please listen to the attached audio recording and respond.",
            "添付した音声録音を聞いて回答してください。",
            "请听取附带的语音录音并回答。",
        ),
        "첨부한 화면/파일을 확인하고 설명해 주세요." => (
            "Please review and explain the attached screen/files.",
            "添付した画面・ファイルを確認して説明してください。",
            "请查看并解释附带的屏幕截图/文件。",
        ),

        // 팝오버 (+ 도구 / 모델 / 사고 수준 / @ 멘션 / 더보기 / 대화 메뉴)
        "파일 업로드" => ("Upload files", "ファイルをアップロード", "上传文件"),
        "Drive에서 파일 추가" => (
            "Add from Drive",
            "ドライブからファイルを追加",
            "从云端硬盘添加",
        ),
        "화면 캡처 첨부" => (
            "Attach screenshot",
            "スクリーンショットを添付",
            "添加屏幕截图",
        ),
        "기기 선택" => ("Select device", "デバイスを選択", "选择设备"),
        "데스크톱에서 실행" => ("Run on desktop", "デスクトップで実行", "在桌面端运行"),
        "이미지 만들기" => ("Create image", "画像を作成", "生成图片"),
        "개인 인텔리전스" => (
            "Personal Intelligence",
            "パーソナル インテリジェンス",
            "个性化智能",
        ),
        "사용 가능한 모델을 불러오는 중..." => (
            "Loading available models...",
            "利用可能なモデルを読み込み中...",
            "正在加载可用模型...",
        ),
        "낮음" => ("Low", "低", "低"),
        "보통" => ("Medium", "中", "中"),
        "높음" => ("High", "高", "高"),
        "사고 수준" => ("Thinking level", "思考レベル", "思考深度"),
        "속도 및 효율성" => ("Fast & efficient", "高速で効率的", "快速高效"),
        "균형 잡힌 깊이" => ("Balanced depth", "バランスの取れた深さ", "深度均衡"),
        "매우 철저함" => ("Extra thorough", "非常に徹底的", "极其深入"),
        "드라이브 파일 검색·요약" => (
            "Search & summarize Drive files",
            "ドライブのファイルを検索・要約",
            "搜索并总结云端硬盘文件",
        ),
        "이메일 검색 및 초안 작성" => (
            "Search emails & draft replies",
            "メールを検索して返信を下書き",
            "搜索邮件并起草回复",
        ),
        "일정 조회 및 생성" => (
            "View & create calendar events",
            "予定を確認・作成",
            "查看和创建日程",
        ),
        "동영상 검색 및 내용 요약" => (
            "Search videos & summarize content",
            "動画を検索して内容を要約",
            "搜索视频并总结内容",
        ),
        "내 맞춤 지침 적용" => (
            "Apply my custom instructions",
            "カスタム指示を適用",
            "应用我的自定义指令",
        ),
        "커넥터" => ("Connector", "コネクタ", "连接器"),
        "스킬" => ("Skill", "スキル", "技能"),
        "로컬 연동 MCP 서버" => (
            "Local MCP server",
            "ローカル連携 MCP サーバー",
            "本地 MCP 服务器",
        ),
        "@ 멘션 — 커넥터 및 MCP" => (
            "@ Mentions — Connectors & MCP",
            "@ メンション — コネクタと MCP",
            "@ 提及 — 连接器与 MCP",
        ),
        "일치하는 커넥터나 MCP 서버가 없습니다" => (
            "No matching connectors or MCP servers",
            "一致するコネクタまたは MCP サーバーがありません",
            "没有匹配的连接器或 MCP 服务器",
        ),
        "맞춤설정" => ("Personalize", "パーソナライズ", "个性化"),
        "동영상" => ("Videos", "動画", "视频"),
        "대화 공유" => ("Share chat", "チャットを共有", "分享对话"),
        "고정 해제" => ("Unpin", "固定を解除", "取消置顶"),
        "고정" => ("Pin", "固定", "置顶"),
        "이름 변경" => ("Rename", "名前を変更", "重命名"),
        "읽음으로 표시" => ("Mark as read", "既読にする", "标为已读"),
        "읽지 않음으로 표시" => ("Mark as unread", "未読にする", "标为未读"),
        "노트북에 추가" => ("Add to notebook", "ノートブックに追加", "添加到笔记本"),
        "노트북 없음" => ("No notebooks", "ノートブックなし", "暂无笔记本"),

        // 검색 모달
        "대화 제목이나 본문 키워드 입력 후 Enter..." => (
            "Search conversation titles or messages and press Enter...",
            "会話のタイトルや本文キーワードを入力して Enter...",
            "输入对话标题或正文关键词并按 Enter...",
        ),
        "검색 중..." => ("Searching...", "検索中...", "正在搜索..."),
        "본문 검색" => ("Search messages", "本文を検索", "搜索消息"),
        "서버 전체 본문 검색 결과" => (
            "Server full-text search results",
            "サーバー全文検索の結果",
            "云端全文搜索结果",
        ),
        "최근 대화" => ("Recent chats", "最近のチャット", "最近对话"),
        "로컬 목록 일치 항목" => (
            "Matching local conversations",
            "ローカル一覧の一致項目",
            "本地列表匹配项",
        ),

        // 설정 모달 · 원격 PC 팝오버
        "설정" => ("Settings", "設定", "设置"),
        "Google 계정" => ("Google Account", "Google アカウント", "Google 账号"),
        "화면 테마" => ("Appearance", "外観", "外观"),
        "언어" => ("Language", "言語", "语言"),
        "개인 인텔리전스 (Labs)" => (
            "Personal Intelligence (Labs)",
            "パーソナル インテリジェンス (Labs)",
            "个性化智能 (Labs)",
        ),
        "내 활동과 워크스페이스 컨텍스트를 답변에 자동 반영합니다." => (
            "Automatically use your activity and workspace context in responses.",
            "アクティビティとワークスペースの文脈を回答に自動反映します。",
            "自动将你的活动和工作区上下文融入回答中。",
        ),
        "사용량 한도" => ("Usage limits", "使用量の上限", "使用限额"),
        "현재 표시할 사용량 한도 버킷이 없습니다." => (
            "No usage limit buckets to display.",
            "表示できる使用量上限の情報はありません。",
            "暂无可显示的使用限额项。",
        ),
        "사용량 한도 정보를 불러오는 중..." => (
            "Loading usage limits...",
            "使用量の上限情報を読み込み中...",
            "正在加载使用限额信息...",
        ),
        "처리 중..." => ("Working...", "処理中...", "处理中..."),
        "원격 제어 끄기" => (
            "Disable remote control",
            "リモート制御をオフにする",
            "关闭远程控制",
        ),
        "원격 제어 켜기" => (
            "Enable remote control",
            "リモート制御をオンにする",
            "开启远程控制",
        ),
        "지금 재등록" => ("Re-register now", "今すぐ再登録", "立即重新注册"),
        "허용 폴더" => ("Allowed folders", "許可フォルダ", "允许的文件夹"),
        "폴더 선택" => ("Choose folder", "フォルダを選択", "选择文件夹"),
        "등록된 허용 폴더가 없습니다. (도구는 기본 작업 경로 기준으로 동작)" => (
            "No allowed folders configured. (Tools run relative to default workspace)",
            "許可フォルダが登録されていません。（ツールは既定の作業ディレクトリ基準で動作します）",
            "未配置允许的文件夹。（工具将基于默认工作区运行）",
        ),
        "폴더 경로 직접 입력 (예: ~/dev)" => (
            "Enter folder path (e.g. ~/dev)",
            "フォルダパスを直接入力（例: ~/dev）",
            "直接输入文件夹路径（例如 ~/dev）",
        ),
        "연동 MCP 서버" => (
            "Connected MCP servers",
            "連携 MCP サーバー",
            "已连接的 MCP 服务器",
        ),
        "최근 원격 도구 실행 기록" => (
            "Recent remote tool activity",
            "最近のリモートツール実行履歴",
            "最近的远程工具执行记录",
        ),
        "이 PC 원격 제어" => (
            "Remote control on this PC",
            "この PC のリモート制御",
            "此电脑的远程控制",
        ),
        "다른 등록 기기" => (
            "Other registered devices",
            "その他の登録デバイス",
            "其他已注册设备",
        ),
        "단축키" => ("Keyboard shortcuts", "キーボードショートカット", "快捷键"),
        "Ctrl+N 새 채팅   ·   Ctrl+K 대화 검색   ·   Ctrl+B 사이드바   ·   Esc 닫기/중단" => (
            "Ctrl+N New chat   ·   Ctrl+K Search   ·   Ctrl+B Sidebar   ·   Esc Close/Stop",
            "Ctrl+N 新規チャット   ·   Ctrl+K 検索   ·   Ctrl+B サイドバー   ·   Esc 閉じる/停止",
            "Ctrl+N 新对话   ·   Ctrl+K 搜索   ·   Ctrl+B 侧边栏   ·   Esc 关闭/停止",
        ),
        "원격 실행 대상 PC" => (
            "Target remote PC",
            "リモート実行先の PC",
            "远程执行目标电脑",
        ),
        "등록된 원격 기기가 없습니다." => (
            "No registered remote devices.",
            "登録されているリモートデバイスがありません。",
            "没有已注册的远程设备。",
        ),
        "원격 PC 및 허용 폴더 설정" => (
            "Manage remote PC & allowed folders",
            "リモート PC と許可フォルダの設定",
            "管理远程电脑与允许的文件夹",
        ),
        "주기적 자동 초기화" => (
            "Resets periodically",
            "定期的に自動リセット",
            "定期自动重置",
        ),
        "곧 초기화됨" => ("Resets soon", "まもなくリセット", "即将重置"),

        // 페이지: 라이브러리
        "Gemini에서 만든 Canvas 문서·이미지 미디어와 첨부 파일을 모아봅니다." => (
            "Browse Canvas documents, generated images, and attachments created with Gemini.",
            "Gemini で作成した Canvas 文書・生成画像・添付ファイルをまとめて確認できます。",
            "集中浏览使用 Gemini 创建的 Canvas 文档、生成的图片和附件。",
        ),
        "문서" => ("Documents", "ドキュメント", "文档"),
        "미디어" => ("Media", "メディア", "媒体"),
        "로컬 파일" => ("Local files", "ローカルファイル", "本地文件"),
        "표시할 라이브러리 항목이 없습니다" => (
            "No library items to display",
            "表示するライブラリ項目がありません",
            "没有可显示的资料库项目",
        ),
        "Canvas 문서나 이미지를 생성하거나 파일을 첨부하면 이곳에 표시됩니다." => (
            "Canvas documents, generated images, and attached files will appear here.",
            "Canvas 文書や画像を生成したりファイルを添付すると、ここに表示されます。",
            "生成的 Canvas 文档、图片以及附加的文件将显示在这里。",
        ),
        "Canvas 문서" => ("Canvas doc", "Canvas ドキュメント", "Canvas 文档"),
        "오디오" => ("Audio", "オーディオ", "音频"),
        "파일" => ("File", "ファイル", "文件"),
        "이미지 썸네일 불러오는 중..." => (
            "Loading image thumbnail...",
            "サムネイルを読み込み中...",
            "正在加载图片缩略图...",
        ),
        "대화 열기" => ("Open chat", "会話を開く", "打开对话"),
        "링크 복사" => ("Copy link", "リンクをコピー", "复制链接"),
        "채팅에 첨부" => ("Attach to chat", "チャットに添付", "附加到对话"),

        // 페이지: 이미지 스튜디오
        "이미지 스튜디오" => ("Image Studio", "画像スタジオ", "图片工作室"),
        "스타일 템플릿을 고르거나 원하는 장면을 입력하면 바로 이미지를 생성합니다." => (
            "Pick a style template or describe any scene to generate an image right away.",
            "スタイルテンプレートを選ぶか、シーンを入力するとすぐに画像を生成します。",
            "选择风格模板或输入想要呈现的场景，即可立即生成图片。",
        ),
        "실사" => ("Photorealistic", "写実", "写实"),
        "도시락" => ("Bento", "お弁当", "便当"),
        "정갈한 일본식 도시락 일러스트 스타일" => (
            "Neat Japanese bento box illustration style",
            "整然とした和風お弁当イラストスタイル",
            "精致的日式便当插画风格",
        ),
        "파스텔" => ("Pastel", "パステル", "粉彩"),
        "부드러운 파스텔 톤 수채화 감성" => (
            "Soft pastel watercolor aesthetic",
            "やわらかなパステル調の水彩タッチ",
            "柔和粉彩色调水彩质感",
        ),
        "피어난 꽃" => ("Blooming", "花咲く", "繁花"),
        "햇살 가득한 보태니컬 플로럴 아트워크" => (
            "Sunlit botanical floral artwork",
            "陽射しあふれるボタニカル・フローラルアート",
            "充满阳光感的植物花卉艺术风",
        ),
        "페인트" => ("Painted", "ペイント", "油画"),
        "질감이 살아있는 아크릴 유화 붓터치" => (
            "Textured acrylic and oil brushwork",
            "質感豊かなアクリル・油絵の筆致",
            "富有质感的丙烯与油画笔触",
        ),
        "점토" => ("Clay", "クレイ", "黏土"),
        "귀여운 3D 클레이 스톱모션 미니어처" => (
            "Cute 3D clay stop-motion miniature",
            "かわいい 3D クレイ・ストップモーション風ミニチュア",
            "可爱的 3D 黏土定格微缩模型",
        ),
        "만들고 싶은 이미지를 자세히 설명해 주세요 (예: 비 오는 서울 밤거리 네온사인)" => (
            "Describe the image you want to create (e.g. neon-lit rainy night street in Seoul)",
            "作成したい画像を詳しく説明してください（例: 雨の夜のネオン街）",
            "详细描述你想生成的图片（例如：霓虹闪烁的雨夜街道）",
        ),
        "비율:" => ("Aspect:", "比率:", "比例:"),
        "최근 생성한 이미지" => (
            "Recently generated images",
            "最近生成した画像",
            "最近生成的图片",
        ),
        "아직 생성된 이미지가 없습니다. 위 입력창에서 첫 이미지를 만들어 보세요." => (
            "No generated images yet. Describe your first image above.",
            "まだ生成された画像はありません。上の入力欄から最初の画像を作ってみましょう。",
            "还没有生成的图片。请在上方输入框描述你的第一张图片。",
        ),
        "이미지 미리보기" => ("Image preview", "画像プレビュー", "图片预览"),

        // 페이지: 예약
        "예약된 작업" => ("Scheduled actions", "スケジュール済みアクション", "定时任务"),
        "지정한 일정에 따라 Gemini가 자동으로 브리핑과 작업을 실행합니다." => (
            "Gemini automatically runs briefings and actions on your chosen schedule.",
            "指定したスケジュールに沿って Gemini がブリーフィングやタスクを自動実行します。",
            "Gemini 将按照你设定的计划自动执行简报和任务。",
        ),
        "예약할 작업을 설명하세요 (예: 매일 오전 9시에 AI 뉴스 요약해 줘)" => (
            "Describe a scheduled task (e.g. Summarize AI news every day at 9:00 AM)",
            "予約するタスクを入力してください（例: 毎朝9時に AI ニュースを要約して）",
            "描述定时任务（例如：每天上午 9 点总结 AI 新闻）",
        ),
        "제목 (선택)" => ("Title (optional)", "タイトル（任意）", "标题（可选）"),
        "예약 추가" => ("Add schedule", "スケジュールを追加", "添加定时任务"),
        "매일" => ("Daily", "毎日", "每天"),
        "매주" => ("Weekly", "毎週", "每周"),
        "매시간" => ("Hourly", "毎時", "每小时"),
        "활성" => ("Active", "有効", "启用"),
        "일시중지" => ("Paused", "一時停止", "已暂停"),
        "표시할 예약 작업이 없습니다. 아래 추천 예약을 추가하거나 직접 만들어 보세요." => (
            "No scheduled actions yet. Add a recommended schedule below or create your own.",
            "スケジュール済みアクションがありません。下のおすすめを追加するか、新しく作成してください。",
            "暂无定时任务。可从下方添加推荐任务或自行创建。",
        ),
        "서버 활성" => ("Cloud active", "クラウド有効", "云端启用"),
        "서버 중지" => ("Cloud paused", "クラウド一時停止", "云端已暂停"),
        "로컬 활성" => ("Local active", "ローカル有効", "本地启用"),
        "실행 중..." => ("Running...", "実行中...", "正在运行..."),
        "지금 실행" => ("Run now", "今すぐ実行", "立即运行"),
        "최근 결과 열기" => ("Open last result", "最新の結果を開く", "打开最近结果"),
        "다시 켜기" => ("Resume", "再開", "恢复"),
        "추천 예약" => ("Recommended", "おすすめ", "推荐"),
        "서버 추천 예약 목록을 불러오는 중입니다." => (
            "Loading recommended schedules...",
            "おすすめのスケジュールを読み込み中...",
            "正在加载推荐定时任务...",
        ),
        "매일 아침 브리핑" => (
            "Daily morning briefing",
            "毎朝のブリーフィング",
            "每日早间简报",
        ),
        "오늘 주요 기술 뉴스와 주목할 AI 업데이트 5가지를 한국어로 요약해 주세요." => (
            "Summarize today's top 5 tech news stories and notable AI updates.",
            "今日の主要テックニュースと注目の AI アップデートを 5 つ日本語で要約してください。",
            "请用中文总结今天的 5 条主要科技新闻和值得关注的 AI 动态。",
        ),
        "예약 브리핑" => (
            "Scheduled briefing",
            "スケジュールブリーフィング",
            "定时简报",
        ),

        // 페이지: 학생
        "학습 도우미" => ("Learning helper", "学習ヘルパー", "学习助手"),
        "강의 계획서 정리, 몰입형 탐색, 확인 퀴즈, 플래시카드로 깊이 있게 학습하세요." => (
            "Study deeper with syllabus notebooks, immersive exploration, quizzes, and flashcards.",
            "シラバス整理、没入型探索、確認クイズ、フラッシュカードで理解を深めましょう。",
            "借助课程大纲整理、沉浸式探索、巩固测验和抽认卡进行深度学习。",
        ),
        "강의 계획서로 학습 노트북 만들기" => (
            "Build a study notebook from a syllabus",
            "シラバスから学習ノートブックを作成",
            "根据课程大纲创建学习笔记本",
        ),
        "수업 일정과 핵심 개념을 주차별 학습 계획으로 구조화합니다." => (
            "Organize course schedules and core concepts into a weekly study plan.",
            "授業日程と重要概念を週ごとの学習計画に構造化します。",
            "将课程进度和核心概念整理为按周划分的学习计划。",
        ),
        "강의 계획서를 바탕으로 주차별 학습 로드맵과 핵심 개념 요약표를 만들어 주세요." => (
            "Create a weekly study roadmap and key concept summary table based on my syllabus.",
            "シラバスをもとに週ごとの学習ロードマップと重要概念のまとめ表を作成してください。",
            "请根据我的课程大纲制作每周学习路线图和核心概念总结表。",
        ),
        "몰입형 탐색" => ("Immersive exploration", "没入型探索", "沉浸式探索"),
        "단계별 질문과 시각적 비유로 어려운 개념을 끝까지 이해합니다." => (
            "Master complex concepts through step-by-step questions and visual analogies.",
            "段階的な質問と視覚的なたとえで難しい概念を最後まで理解します。",
            "通过循序渐进的提问和直观类比彻底掌握复杂概念。",
        ),
        "새로운 주제를 단계별로 질문하며 함께 탐구하는 가이드 학습을 시작해 주세요." => (
            "Start a guided learning session exploring a new topic step by step with interactive questions.",
            "新しいテーマを段階的に質問しながら一緒に深掘りするガイド付き学習を始めてください。",
            "请开始一次引导式学习，通过互动提问带我循序渐进地探索新主题。",
        ),
        "확인 퀴즈" => ("Practice quiz", "確認クイズ", "巩固测验"),
        "주제별 객관식·서술형 문제를 풀고 즉각적인 해설을 받습니다." => (
            "Solve multiple-choice and short-answer questions with instant explanations.",
            "テーマ別の選択・記述問題に挑戦し、すぐに解説を受け取れます。",
            "练习各主题的选择题和简答题，并即时获得解析。",
        ),
        "이해도를 점검할 수 있는 확인 퀴즈 5문항을 난이도 순으로 출제해 주세요." => (
            "Give me a 5-question practice quiz ordered by difficulty to check my understanding.",
            "理解度を確認できるクイズを難易度順に 5 問出題してください。",
            "请按难度由浅入深出 5 道测验题，检验我的理解程度。",
        ),
        "플래시카드 만들기" => (
            "Create flashcards",
            "フラッシュカードを作成",
            "制作抽认卡",
        ),
        "핵심 용어와 개념을 암기용 앞뒤 플래시카드로 자동 정리합니다." => (
            "Turn key terms and concepts into front-and-back study flashcards.",
            "重要な用語と概念を表裏の暗記用フラッシュカードに自動整理します。",
            "将核心术语和概念自动整理成正反面记忆抽认卡。",
        ),
        "핵심 용어와 정의를 빠르게 암기할 수 있는 플래시카드 세트를 만들어 주세요." => (
            "Create a set of study flashcards with key terms and concise definitions.",
            "重要な用語と簡潔な定義を素早く暗記できるフラッシュカードセットを作ってください。",
            "请制作一套包含核心术语和简明定义的记忆抽认卡。",
        ),
        "새 학습 노트북" => (
            "New study notebook",
            "新しい学習ノートブック",
            "新建学习笔记本",
        ),
        "학습 노트북" => ("Study notebooks", "学習ノートブック", "学习笔记本"),
        "모든 노트북 보기" => (
            "View all notebooks",
            "すべてのノートブックを表示",
            "查看所有笔记本",
        ),

        // 페이지: 노트북
        "서버 Gemini 노트북과 로컬 소스·메모 노트북을 한곳에서 관리합니다." => (
            "Manage cloud Gemini notebooks and local source/note notebooks in one place.",
            "クラウドの Gemini ノートブックとローカルのソース・メモを一括管理します。",
            "统一管理云端 Gemini 笔记本与本地来源/笔记笔记本。",
        ),
        "노트북 제목" => ("Notebook title", "ノートブックのタイトル", "笔记本标题"),
        "노트북 설명 (선택)" => (
            "Description (optional)",
            "説明（任意）",
            "描述（可选）",
        ),
        "로컬 소스 추가" => ("Add local source", "ローカルソースを追加", "添加本地来源"),
        "노트북 메모나 참고 컨텍스트를 적어 두세요..." => (
            "Write notes or reference context for this notebook...",
            "このノートブックのメモや参考コンテキストを入力...",
            "写下此笔记本的笔记或参考上下文...",
        ),
        "이 노트북으로 채팅" => (
            "Chat with notebook",
            "このノートブックでチャット",
            "基于此笔记本对话",
        ),
        "노트북 상세 / 편집" => (
            "Notebook details / edit",
            "ノートブックの詳細 / 編集",
            "笔记本详情 / 编辑",
        ),

        // 페이지: Gems
        "특정 목적에 맞춰 미리 구성된 맞춤형 Gemini 어시스턴트를 선택하세요." => (
            "Choose a custom Gemini assistant tailored for a specific task.",
            "目的に合わせてカスタマイズされた Gemini アシスタントを選択してください。",
            "选择针对特定任务预先定制的 Gemini 助手。",
        ),
        "사용 가능한 Gem 목록을 불러오는 중입니다..." => (
            "Loading available Gems...",
            "利用可能な Gem を読み込み中...",
            "正在加载可用 Gem...",
        ),
        "내 Gem" => ("My Gems", "マイ Gem", "我的 Gem"),
        "Google 공식" => ("By Google", "Google 公式", "Google 官方"),
        "선택한 Gem을 찾을 수 없습니다." => (
            "Selected Gem could not be found.",
            "選択した Gem が見つかりません。",
            "找不到所选的 Gem。",
        ),
        "Gems 목록" => ("All Gems", "すべての Gem", "全部 Gem"),
        "이 Gem으로 자유 대화 시작" => (
            "Start chatting with this Gem",
            "この Gem でチャットを開始",
            "使用此 Gem 开始对话",
        ),

        // 페이지: 동영상 (Veo)
        "장면·카메라 움직임·분위기를 설명하면 짧은 고화질 동영상을 생성합니다." => (
            "Describe a scene, camera motion, and mood to generate a short high-quality video.",
            "シーン・カメラワーク・雰囲気を説明すると高画質なショート動画を生成します。",
            "描述场景、镜头运动和氛围，即可生成高质量短视频。",
        ),
        "생성할 동영상 장면을 설명하세요 (예: 노을 지는 바닷가를 드론으로 천천히 비행하는 장면)" => (
            "Describe the video scene (e.g. a slow drone flight along a sunlit beach at sunset)",
            "生成したい動画シーンを説明してください（例: 夕暮れの海辺をドローンでゆっくり飛行する映像）",
            "描述想生成的视频场景（例如：无人机缓缓飞过夕阳下的海滩）",
        ),
        "길이:" => ("Duration:", "長さ:", "时长:"),
        "5초" => ("5s", "5秒", "5秒"),
        "8초" => ("8s", "8秒", "8秒"),
        "동영상 생성" => ("Generate video", "動画を生成", "生成视频"),
        "파스텔 톤 영화 세트장 속 대칭 구도의 시네마틱 숏" => (
            "Symmetrical cinematic shot inside a pastel-toned film set",
            "パステル調の映画セット内で対称構図のシネマティックショット",
            "粉彩色调电影布景中的对称构图电影镜头",
        ),
        "광활한 노을 풍경 속 인물을 뒤로 천천히 줌아웃하는 드론 숏" => (
            "Slowly zooming-out drone shot pulling back from a figure in a vast sunset landscape",
            "広大な夕焼け風景の中の人物からゆっくりズームアウトするドローンショット",
            "在辽阔日落风景中从人物缓缓拉远的无人机镜头",
        ),
        "우주와 물리 법칙을 홀로그램 궤도로 시각화하는 교육 영상" => (
            "Educational video visualizing space and physics laws with holographic orbits",
            "宇宙と物理法則をホログラム軌道で可視化する教育映像",
            "用全息轨道可视化宇宙与物理定律的科普视频",
        ),
        "초록빛 숲속을 360도 미니어처 행성처럼 감싸는 타임랩스" => (
            "360-degree miniature planet timelapse wrapping a lush green forest",
            "緑あふれる森を 360 度ミニチュア惑星のように包むタイムラプス",
            "将翠绿森林包裹成 360 度微缩星球的延时摄影",
        ),
        "새벽 안개가 피어오르는 한옥 마을을 천천히 걷는 1인칭 시점 시네마틱 영상" => (
            "Cinematic first-person walk through a misty historic village at dawn",
            "朝霧の立ち込める歴史ある街並みをゆっくり歩く一人称シネマティック映像",
            "清晨薄雾缭绕中漫步古村落的第一人称电影感画面",
        ),
        "우주 정거장 창밖으로 지구의 푸른 지평선과 오로라가 펼쳐지는 타임랩스" => (
            "Timelapse of Earth's glowing blue horizon and aurora from a space station window",
            "宇宙ステーションの窓から地球の青い地平線とオーロラが広がるタイムラプス",
            "从空间站舷窗俯瞰地球蓝色地平线与极光的延时摄影",
        ),
        "아늑한 카페 테이블 위 따뜻한 라떼 아트가 완성되는 클로즈업 슬로우 모션" => (
            "Slow-motion close-up of warm latte art being poured on a cozy cafe table",
            "落ち着いたカフェのテーブルで温かいラテアートが仕上がるクローズアップのスローモーション",
            "温馨咖啡桌上热拿铁拉花成型的特写慢动作",
        ),
        "추천 프롬프트" => ("Suggested prompts", "おすすめプロンプト", "推荐提示词"),

        // 페이지: 맞춤설정
        "Gemini가 나를 이해하고 원하는 어조와 형식으로 응답하도록 설정합니다." => (
            "Help Gemini understand you and respond in your preferred tone and format.",
            "Gemini があなたを理解し、好みのトーンや形式で応答するよう設定します。",
            "让 Gemini 更了解你，并按你偏好的语气和格式回复。",
        ),
        "이전 대화 맥락과 선호 사항을 반영해 더 개인화된 답변을 제공합니다." => (
            "Use past conversation context and preferences for more personalized answers.",
            "過去の会話の文脈や好みを反映して、よりパーソナライズされた回答を提供します。",
            "结合过往对话上下文和偏好，提供更具个性化的回答。",
        ),
        "Gemini가 기억해야 할 선호·응답 스타일을 입력하세요 (예: 항상 간결한 한국어 불릿으로 답변)" => (
            "Enter preferences and response style for Gemini to remember (e.g. always reply in concise bullets)",
            "Gemini に記憶してほしい好みや応答スタイルを入力してください（例: 常に簡潔な箇条書きで回答）",
            "输入希望 Gemini 记住的偏好和回复风格（例如：始终使用简洁的要点回复）",
        ),
        "Gemini를 위한 저장된 지침" => (
            "Saved info & instructions for Gemini",
            "Gemini 向けに保存された情報と指示",
            "为 Gemini 保存的信息和指令",
        ),
        "입력한 지침은 로컬 설정에 영속 저장되며 `@user-instructions` 멘션으로도 활용할 수 있습니다." => (
            "Instructions are saved locally and can also be referenced with `@user-instructions`.",
            "入力した指示はローカル設定に保存され、`@user-instructions` メンションでも参照できます。",
            "输入的指令会保存在本地配置中，也可以通过 `@user-instructions` 提及来引用。",
        ),
        "지침 저장" => ("Save instructions", "指示を保存", "保存指令"),

        // 토스트 · 알림 메시지
        "원격 제어를 켰습니다" => (
            "Remote control enabled",
            "リモート制御を有効にしました",
            "已开启远程控制",
        ),
        "원격 제어를 껐습니다" => (
            "Remote control disabled",
            "リモート制御を無効にしました",
            "已关闭远程控制",
        ),
        "기기 등록 상태를 동기화했습니다" => (
            "Device registration synced",
            "デバイス登録状態を同期しました",
            "已同步设备注册状态",
        ),
        "허용 폴더를 추가했습니다" => (
            "Allowed folder added",
            "許可フォルダを追加しました",
            "已添加允许的文件夹",
        ),
        "허용 폴더를 제거했습니다" => (
            "Allowed folder removed",
            "許可フォルダを削除しました",
            "已移除允许的文件夹",
        ),
        "개인 인텔리전스를 켰습니다" => (
            "Personal Intelligence enabled",
            "パーソナル インテリジェンスを有効にしました",
            "已开启个性化智能",
        ),
        "개인 인텔리전스를 껐습니다" => (
            "Personal Intelligence disabled",
            "パーソナル インテリジェンスを無効にしました",
            "已关闭个性化智能",
        ),
        "맞춤 지침을 저장했습니다" => (
            "Custom instructions saved",
            "カスタム指示を保存しました",
            "已保存自定义指令",
        ),
        "대화 제목이 변경되었습니다" => (
            "Conversation renamed",
            "会話のタイトルを変更しました",
            "已重命名对话",
        ),
        "대화를 상단에 고정했습니다" => (
            "Conversation pinned",
            "会話を上部に固定しました",
            "已将对话置顶",
        ),
        "대화 고정을 해제했습니다" => (
            "Conversation unpinned",
            "会話の固定を解除しました",
            "已取消置顶对话",
        ),
        "읽지 않음으로 표시했습니다" => (
            "Marked as unread",
            "未読にしました",
            "已标为未读",
        ),
        "읽음으로 표시했습니다" => (
            "Marked as read",
            "既読にしました",
            "已标为已读",
        ),
        "대화를 노트북에 추가했습니다" => (
            "Added conversation to notebook",
            "会話をノートブックに追加しました",
            "已将对话添加到笔记本",
        ),
        "대화가 삭제되었습니다" => (
            "Conversation deleted",
            "会話を削除しました",
            "已删除对话",
        ),
        "좋은 응답으로 피드백을 보냈습니다" => (
            "Sent positive feedback",
            "良い回答としてフィードバックを送信しました",
            "已发送正面反馈",
        ),
        "개선 필요 피드백을 보냈습니다" => (
            "Sent feedback for improvement",
            "改善が必要なフィードバックを送信しました",
            "已发送改进反馈",
        ),
        "노트북이 저장되었습니다" => (
            "Notebook saved",
            "ノートブックを保存しました",
            "已保存笔记本",
        ),
        "노트북이 삭제되었습니다" => (
            "Notebook deleted",
            "ノートブックを削除しました",
            "已删除笔记本",
        ),
        "예약 작업 입력란에 기본 템플릿을 채웠습니다" => (
            "Filled schedule template",
            "スケジュール入力欄に基本テンプレートを入力しました",
            "已填充默认定时任务模板",
        ),
        "예약 실행할 프롬프트를 입력해 주세요" => (
            "Please enter a prompt for the schedule",
            "スケジュール実行するプロンプトを入力してください",
            "请输入要定时执行的提示词",
        ),
        "예약 작업이 등록되었습니다" => (
            "Scheduled action created",
            "スケジュール済みアクションを登録しました",
            "已创建定时任务",
        ),
        "예약 작업이 삭제되었습니다" => (
            "Scheduled action deleted",
            "スケジュール済みアクションを削除しました",
            "已删除定时任务",
        ),
        "대화 저장됨" => ("Chat saved", "会話を保存しました", "对话已保存"),
        "라이브러리 파일이 입력창에 첨부되었습니다" => (
            "Attached library file to prompt",
            "ライブラリファイルを入力欄に添付しました",
            "已将资料库文件附加到输入框",
        ),
        "원본 로컬 파일을 찾을 수 없습니다" => (
            "Original local file not found",
            "元のローカルファイルが見つかりません",
            "找不到原始本地文件",
        ),
        "생성할 이미지 설명을 입력해 주세요" => (
            "Please describe the image to generate",
            "生成する画像の説明を入力してください",
            "请输入要生成的图片描述",
        ),
        "생성할 동영상 장면을 입력해 주세요" => (
            "Please describe the video scene to generate",
            "生成する動画のシーンを入力してください",
            "请输入要生成的视频场景描述",
        ),
        "화면 캡처가 첨부되었습니다" => (
            "Screenshot attached",
            "スクリーンショットを添付しました",
            "已附加屏幕截图",
        ),
        "클립보드 이미지가 첨부되었습니다" => (
            "Clipboard image attached",
            "クリップボードの画像を添付しました",
            "已附加剪贴板图片",
        ),
        "음성 녹음이 첨부되었습니다 (전송 시 분석)" => (
            "Voice recording attached (analyzed on send)",
            "音声録音を添付しました（送信時に解析）",
            "已附加语音录音（发送时分析）",
        ),
        "음성 녹음을 시작했습니다 (다시 누르면 종료)" => (
            "Recording voice (click again to stop)",
            "音声録音を開始しました（もう一度押すと停止）",
            "已开始语音录音（再次点击停止）",
        ),
        "응답 생성을 중단했습니다" => (
            "Generation stopped",
            "応答の生成を停止しました",
            "已停止生成回复",
        ),
        "응답 생성이 중단되었습니다" => (
            "Response generation was stopped",
            "応答の生成が停止されました",
            "回复生成已停止",
        ),
        "클립보드에 복사되었습니다" => (
            "Copied to clipboard",
            "クリップボードにコピーしました",
            "已复制到剪贴板",
        ),
        "안전하지 않은 링크 형식은 열 수 없습니다" => (
            "Blocked unsupported link scheme",
            "安全でないリンク形式は開けません",
            "已阻止不安全的链接协议",
        ),

        // 리치 렌더러 · 표 · 예약 실행 · 도구 접힘 · 생성 이미지 · Canvas
        "표 복사" => ("Copy table", "表をコピー", "复制表格"),
        "예약 실행됨" => ("Scheduled run", "スケジュール実行", "定时运行"),
        "도구 활동 숨기기" => (
            "Hide tool activity",
            "ツールアクティビティを隠す",
            "隐藏工具活动",
        ),
        "도구 활동 표시" => (
            "Show tool activity",
            "ツールアクティビティを表示",
            "显示工具活动",
        ),
        "이미지 불러오는 중..." => (
            "Loading image...",
            "画像を読み込み中...",
            "正在加载图片...",
        ),
        "이미지를 불러올 수 없습니다" => (
            "Failed to load image",
            "画像を読み込めませんでした",
            "无法加载图片",
        ),
        "다시 시도" => ("Retry", "再試行", "重试"),
        "생성된 이미지" => ("Generated image", "生成された画像", "生成的图片"),
        "원본 열기" => ("Open image", "元の画像を開く", "打开原图"),
        "웹 Gemini에서 보기" => (
            "View in Gemini web",
            "ウェブ版 Gemini で表示",
            "在 Gemini 网页版中查看",
        ),
        "코드 보기" => ("View code", "コードを表示", "查看代码"),
        "문서 보기" => ("View document", "ドキュメントを表示", "查看文档"),
        "원문 보기" => ("View source", "ソースを表示", "查看源码"),
        "브라우저에서 실행" => (
            "Run in browser",
            "ブラウザで実行",
            "在浏览器中运行",
        ),
        "웹에서 열기" => ("Open in web", "ウェブで開く", "在网页中打开"),
        "코드 복사" => ("Copy code", "コードをコピー", "复制代码"),
        "내용 복사" => ("Copy content", "内容をコピー", "复制内容"),
        "분기" => ("Branch", "分岐", "分支"),
        "분기 중..." => ("Branching...", "分岐中...", "正在创建分支..."),
        "새 채팅으로 분기했습니다" => (
            "Branched into a new chat",
            "新しいチャットに分岐しました",
            "已分支为新对话",
        ),
        "서버 스킬" => ("Server skills", "サーバースキル", "云端技能"),
        "실시간 쿼터" => ("Live quota", "リアルタイム枠", "实时配额"),
        "등록된 서버 스킬이 없습니다." => (
            "No server skills found.",
            "登録されているサーバースキルはありません。",
            "没有已注册的云端技能。",
        ),
        "서버 스킬을 불러오는 중..." => (
            "Loading server skills...",
            "サーバースキルを読み込み中...",
            "正在加载云端技能...",
        ),
        "스킬을 켰습니다" => ("Skill enabled", "スキルを有効にしました", "已启用技能"),
        "스킬을 껐습니다" => ("Skill disabled", "スキルを無効にしました", "已停用技能"),
        "다음 턴 권장 모드" => (
            "Recommended mode",
            "次のターン推奨モード",
            "下轮推荐模式",
        ),
        "잔여" => ("Remaining", "残り", "剩余"),
        "초안" => ("Draft", "下書き", "草稿"),
        "공유됨" => ("Shared", "共有済み", "已共享"),
        "Gems가 스킬로 전환되는 동안 여기에서 Gems를 확인할 수 있습니다." => (
            "While Gems transition to Skills, you can access Gems here.",
            "Gems からスキルへの移行期間中、こちらから Gems を利用できます。",
            "在 Gems 向技能过渡期间，你可以在此处访问 Gems。",
        ),
        "브라우저에서 Canvas HTML을 열었습니다" => (
            "Opened Canvas HTML in browser",
            "ブラウザで Canvas HTML を開きました",
            "已在浏览器中打开 Canvas HTML",
        ),
        "Canvas HTML 임시 파일 생성에 실패했습니다" => (
            "Failed to create temporary Canvas HTML file",
            "Canvas HTML の一時ファイル作成に失敗しました",
            "创建 Canvas HTML 临时文件失败",
        ),
        "첨부 파일" => ("Attachment", "添付ファイル", "附件"),
        "제목 없는 노트북" => (
            "Untitled notebook",
            "無題のノートブック",
            "未命名笔记本",
        ),
        "서버 예약" => ("Cloud schedule", "クラウド予約", "云端定时"),
        "이전 대화 더 불러오기" => (
            "Load older chats",
            "以前の会話をさらに読み込む",
            "加载更多历史对话",
        ),
        "불러오는 중..." => ("Loading...", "読み込み中...", "正在加载..."),
        "사용 가능한 모델이 없습니다." => (
            "No available models.",
            "利用可能なモデルがありません。",
            "暂无可用模型。",
        ),
        "표시할 Gem이 없습니다." => (
            "No Gems available.",
            "表示できる Gem がありません。",
            "暂无可用的 Gem。",
        ),
        "표시할 추천 예약이 없습니다." => (
            "No recommended schedules available.",
            "表示できるおすすめスケジュールがありません。",
            "暂无推荐定时任务。",
        ),
        "표시할 노트북이 없습니다." => (
            "No notebooks yet.",
            "ノートブックがありません。",
            "暂无笔记本。",
        ),
        "사용량 한도 정보를 불러올 수 없습니다." => (
            "Unable to load usage limits.",
            "使用量上限情報を読み込めませんでした。",
            "无法加载使用限额信息。",
        ),
        "이미지 썸네일 로드 실패" => (
            "Failed to load thumbnail",
            "サムネイルの読み込みに失敗",
            "加载缩略图失败",
        ),
        "이미지 로드 실패" => (
            "Failed to load image",
            "画像の読み込みに失敗",
            "加载图片失败",
        ),

        // 시작 모드
        "태스크 모드로 시작" => (
            "Start in Task mode",
            "タスクモードで開始",
            "以任务模式启动",
        ),
        "앱을 켜거나 새 채팅을 열 때 태스크 모드로 시작합니다." => (
            "Open the app and new chats in Task mode.",
            "アプリの起動時と新しいチャットをタスクモードで開始します。",
            "打开应用和新建对话时使用任务模式。",
        ),
        "새 채팅을 태스크 모드로 시작합니다" => (
            "New chats will start in Task mode",
            "新しいチャットをタスクモードで開始します",
            "新对话将以任务模式开始",
        ),
        "새 채팅이 마지막에 쓴 모드를 따릅니다" => (
            "New chats will keep the last mode you used",
            "新しいチャットは最後に使ったモードのままになります",
            "新对话将沿用上次使用的模式",
        ),

        // 시스템 트레이
        "창 닫기 시 트레이로 최소화" => (
            "Minimize to system tray on close",
            "ウィンドウを閉じる時にトレイへ最小化",
            "关闭窗口时最小化到系统托盘",
        ),
        "창을 닫아도 시스템 트레이에서 백그라운드로 유지합니다." => (
            "Keep running in the system tray when closing the window.",
            "ウィンドウを閉じてもシステムトレイでバックグラウンド実行を維持します。",
            "关闭窗口后仍在系统托盘中保持后台运行。",
        ),
        "창 닫기 시 트레이 최소화를 켰습니다" => (
            "Close to system tray enabled",
            "閉じる時のトレイ最小化を有効にしました",
            "已开启关闭时最小化到托盘",
        ),
        "창 닫기 시 앱을 바로 종료합니다" => (
            "Closing window will quit the app",
            "ウィンドウを閉じるとアプリを終了します",
            "关闭窗口时将直接退出应用",
        ),

        // 1:1 UI 정합화 추가 문구
        "커넥터, 스킬 등을 보려면 @ 입력하세요" => (
            "Type @ to see connectors, skills, and more",
            "@ を入力してコネクタやスキルなどを表示",
            "输入 @ 查看连接器、技能等",
        ),
        "템플릿을 사용해 보거나 채팅으로 아이디어를 설명하세요. Nano Banana 모델로 만듭니다." => (
            "Try a template or describe your idea in chat. Powered by Nano Banana.",
            "テンプレートを試すか、チャットでアイデアを説明してください。Nano Banana モデルで作成します。",
            "试用模板或在对话中描述你的想法。由 Nano Banana 模型生成。",
        ),
        "이미지를 설명하세요" => (
            "Describe your image",
            "画像を説明してください",
            "描述你的图片",
        ),
        "가로세로 비율" => ("Aspect ratio", "アスペクト比", "宽高比"),
        "형식" => ("Style", "スタイル", "风格"),
        "가로" => ("Landscape", "横向き", "横向"),
        "세로" => ("Portrait", "縦向き", "纵向"),
        "정사각형" => ("Square", "正方形", "正方形"),
        "모두" => ("All", "すべて", "全部"),
        "스타일" => ("Styles", "スタイル", "风格"),
        "축하 행사" => ("Celebrations", "お祝い", "庆祝活动"),
        "크리에이터" => ("Creators", "クリエイター", "创作者"),
        "동영상 장면을 설명하세요" => (
            "Describe your video scene",
            "動画のシーンを説明してください",
            "描述你的视频场景",
        ),
        "인디 파스텔" => ("Indie Pastel", "インディパステル", "独立粉彩"),
        "축소" => ("Zoom Out", "ズームアウト", "拉远镜头"),
        "과학 개념" => ("Science Concept", "科学コンセプト", "科学概念"),
        "작은 세상" => ("Tiny World", "小さな世界", "微缩世界"),
        "새벽 한옥" => ("Misty Village", "朝霧の街並み", "晨雾古村"),
        "라떼 아트" => ("Latte Art", "ラテアート", "拿铁拉花"),
        "10초" => ("10s", "10秒", "10秒"),
        "학습 능력을 레벨 업하세요" => (
            "Level up your learning",
            "学習スキルをレベルアップ",
            "提升你的学习力",
        ),
        "Gemini 맞춤설정" => (
            "Personalize Gemini",
            "Gemini をパーソナライズ",
            "个性化 Gemini",
        ),
        "앱과 스킬을 추가하여 더 스마트해진 Gemini를 경험해 보세요" => (
            "Add apps and skills to make Gemini smarter for you.",
            "アプリやスキルを追加して、よりスマートな Gemini を体験しましょう。",
            "添加应用和技能，体验更智能的 Gemini。",
        ),
        "탐색" => ("Explore", "探索", "探索"),
        "검색" => ("Search", "検索", "搜索"),
        "일상 도구" => ("Everyday tools", "日常ツール", "日常工具"),
        "로컬 연동 MCP 및 원격 도구" => (
            "Local MCP & remote tools",
            "ローカル MCP とリモートツール",
            "本地 MCP 与远程工具",
        ),
        "계정" => ("Account", "アカウント", "账号"),
        "환경설정" => ("Preferences", "環境設定", "偏好设置"),
        "테마" => ("Theme", "テーマ", "主题"),
        "태스크 · 원격 설정" => (
            "Tasks & Remote",
            "タスク・リモート設定",
            "任务与远程设置",
        ),
        "전체 설정 및 기기 관리" => (
            "All settings & devices",
            "すべての設定とデバイス管理",
            "所有设置与设备管理",
        ),
        "지금 동기화" => ("Sync now", "今すぐ同期", "立即同步"),
        "방금 업데이트됨" => ("Just updated", "たった今更新", "刚刚更新"),
        "추천" => ("Suggested", "おすすめ", "推荐"),
        "세부 옵션" => ("Options", "詳細オプション", "详细选项"),
        "Google 검색" => ("Google Search", "Google 検索", "Google 搜索"),
        "채팅 모드" => ("Chat mode", "チャットモード", "对话模式"),
        "태스크 모드" => ("Task mode", "タスクモード", "任务模式"),
        "서버 정책으로 차단됨 · PC 미도착" => (
            "Blocked by server policy · Not received on PC",
            "サーバーポリシーによりブロック · PC 未着",
            "已被服务器策略拦截 · 未送达电脑",
        ),
        "스크린샷 원문을 제외하거나 대상 파일 경로·내용을 명시해 다시 시도해 보세요." => (
            "Try retrying without raw screenshot text, or specify the target file path and contents explicitly.",
            "スクリーンショット原文を外すか、対象ファイルのパスと内容を明示して再試行してください。",
            "请尝试去掉截图原文，或明确指定目标文件路径与内容后重试。",
        ),
        "대화 새로고침 (Ctrl+R)" => (
            "Refresh conversation (Ctrl+R)",
            "会話を更新 (Ctrl+R)",
            "刷新对话 (Ctrl+R)",
        ),
        "새로고침 중..." => ("Refreshing...", "更新中...", "正在刷新..."),
        "대화를 새로고침했습니다" => (
            "Conversation refreshed",
            "会話を更新しました",
            "已刷新对话",
        ),

        // 파일 선택기 포털 다이얼로그
        "첨부할 파일 선택" => (
            "Select files to attach",
            "添付するファイルを選択",
            "选择要附加的文件",
        ),
        "첨부" => ("Attach", "添付", "附加"),
        "파일 선택기" => ("File picker", "ファイル選択", "文件选择器"),
        "원격 제어에 허용할 폴더 선택" => (
            "Select folder to allow for remote control",
            "リモート制御で許可するフォルダを選択",
            "选择远程控制允许的文件夹",
        ),
        "허용" => ("Allow", "許可", "允许"),
        "폴더 선택기" => ("Folder picker", "フォルダ選択", "文件夹选择器"),

        // Gemini 1.153 신규 UX 문자열
        "디버그 정보" => ("Debug information", "デバッグ情報", "调试信息"),
        "디버그 정보 복사" => ("Copy debug info", "デバッグ情報をコピー", "复制调试信息"),
        "디버그 정보가 없습니다." => (
            "No debug information available.",
            "デバッグ情報はありません。",
            "暂无调试信息。",
        ),
        "메모리에 저장됨" => ("Saved to memory", "メモリに保存済み", "已保存到记忆"),
        "응답 세그먼트 구분" => ("Response segment", "応答セグメント区切り", "回复分段"),
        "브라우저 작업 요약" => ("Browser activity", "ブラウザ操作サマリー", "浏览器任务摘要"),
        "GIF로 애니메이션" => ("Animate", "GIFアニメ化", "生成GIF动图"),
        "형식: 동영상" => ("Format: Video", "形式: 動画", "格式：视频"),
        "형식: GIF" => ("Format: GIF", "形式: GIF", "格式：GIF"),
        "메모리 가져오기" => ("Import memory", "メモリをインポート", "导入记忆"),
        "타 AI 내보내기 프롬프트 복사" => (
            "Copy export prompt",
            "エクスポート用プロンプトをコピー",
            "复制导出提示词",
        ),
        "외부 AI 응답을 여기에 붙여넣으세요..." => (
            "Paste your info here…",
            "他のAIからの応答をここに貼り付け…",
            "在此粘贴外部 AI 的回复…",
        ),
        "메모리로 전송" => ("Add memory", "メモリを追加", "添加到记忆"),
        "가져온 대화 이력" => ("Imported chats", "インポートしたチャット", "已导入的对话"),
        "가져온 대화 이력이 없습니다." => (
            "No imported chats yet.",
            "インポート履歴はありません。",
            "暂无已导入的对话记录。",
        ),
        "가져오기 기록을 삭제했습니다" => (
            "Import deleted",
            "インポート履歴を削除しました",
            "已删除导入记录",
        ),
        "채팅에서 보기" => ("Show in chat", "チャットで表示", "在对话中查看"),
        "아이콘 선택" => ("Choose icon", "アイコンを選択", "选择图标"),
        "웹사이트/YouTube URL 입력..." => (
            "Paste website or YouTube URL…",
            "WebサイトやYouTubeのURLを入力…",
            "粘贴网站或 YouTube 链接…",
        ),
        "URL 추가" => ("Add URL", "URLを追加", "添加链接"),
        "참고 텍스트 붙여넣기..." => (
            "Paste copied text source…",
            "参考テキストを貼り付け…",
            "粘贴文本来源…",
        ),
        "텍스트 추가" => ("Add text", "テキストを追加", "添加文本"),
        "오프라인 — 클릭하여 재연결" => (
            "Offline — click to reconnect",
            "オフライン — クリックで再接続",
            "离线 — 点击重新连接",
        ),
        "에이전트" => ("Agent", "エージェント", "智能体"),
        "에이전트 작업" => ("Agent tasks", "エージェントタスク", "智能体任务"),
        "에이전트 대화 불러오기 실패" => (
            "Failed to load Agent conversation",
            "エージェント会話の読み込みに失敗",
            "加载智能体对话失败",
        ),
        "에이전트 작업 제어 실패" => (
            "Failed to update agent task",
            "エージェントタスクの操作に失敗",
            "操作智能体任务失败",
        ),
        "중지" => ("Stop", "停止", "停止"),
        "실패" => ("Failed", "失敗", "失败"),
        "중지됨" => ("Stopped", "停止しました", "已停止"),

        // 컴퓨터 사용
        "컴퓨터 사용" => (
            "Computer use",
            "コンピュータの使用",
            "使用电脑",
        ),
        "Gemini가 이 컴퓨터를 사용해 작업하게 합니다" => (
            "Let Gemini work with your computer to complete tasks",
            "Gemini がこのコンピュータを使ってタスクを行えるようにします",
            "让 Gemini 使用这台电脑完成任务",
        ),
        "도구" => (
            "Tool",
            "ツール",
            "工具",
        ),
        "클릭 중…" => (
            "Clicking…",
            "クリック中…",
            "正在点击…",
        ),
        "더블클릭 중…" => (
            "Double-clicking…",
            "ダブルクリック中…",
            "正在双击…",
        ),
        "마우스 오른쪽 버튼 클릭 중…" => (
            "Right-clicking…",
            "右クリック中…",
            "正在右键点击…",
        ),
        "드래그 중…" => (
            "Dragging…",
            "ドラッグ中…",
            "正在拖动…",
        ),
        "커서 이동 중…" => (
            "Moving cursor…",
            "カーソルを移動中…",
            "正在移动光标…",
        ),
        "스크롤 중…" => (
            "Scrolling…",
            "スクロール中…",
            "正在滚动…",
        ),
        "입력 중…" => (
            "Typing…",
            "入力中…",
            "正在输入…",
        ),
        "앱 여는 중…" => (
            "Opening app…",
            "アプリを開いています…",
            "正在打开应用…",
        ),
        "화면 확인 중…" => (
            "Looking at the screen…",
            "画面を確認中…",
            "正在查看屏幕…",
        ),
        "여러 동작 하는 중…" => (
            "Performing several actions…",
            "複数の操作を実行中…",
            "正在执行多个操作…",
        ),
        "대기 중…" => (
            "Waiting…",
            "待機中…",
            "等待中…",
        ),
        "비밀번호를 입력해야 합니다. 직접 입력하려면 '직접 제어'를 누르세요." => (
            "Password required. Click Take control to enter it yourself.",
            "パスワードが必要です。「自分で操作」を押して入力してください。",
            "需要输入密码。请点击“接管控制”自行输入。",
        ),
        "인증 번호가 필요합니다. '직접 제어'를 누르고 입력해 주세요." => (
            "A verification code is required. Click Take control to enter it.",
            "確認コードが必要です。「自分で操作」を押して入力してください。",
            "需要验证码。请点击“接管控制”后输入。",
        ),
        "사람인지 확인하는 단계입니다. '직접 제어'를 누르고 풀어 주세요." => (
            "This step checks that you are human. Click Take control to solve it.",
            "人間かどうかの確認です。「自分で操作」を押して解いてください。",
            "此步骤需要验证您是真人。请点击“接管控制”后完成。",
        ),
        "결제나 동의 단계입니다. '직접 제어'를 누르고 직접 확인해 주세요." => (
            "This is a payment or legal step. Click Take control to review it yourself.",
            "支払いまたは同意の手順です。「自分で操作」を押して確認してください。",
            "这是付款或法律确认步骤。请点击“接管控制”自行确认。",
        ),
        "직접 해야 하는 단계입니다. '직접 제어'를 눌러 주세요." => (
            "You need to do this step yourself. Click Take control.",
            "この手順はご自身で行う必要があります。「自分で操作」を押してください。",
            "此步骤需要您亲自完成。请点击“接管控制”。",
        ),
        "Gemini는 민감한 작업을 하기 전에 물어보도록 만들어졌지만, 실수할 수 있습니다." => (
            "Gemini is designed to ask before taking sensitive actions, but it may make mistakes.",
            "Gemini は慎重を要する操作の前に確認するよう設計されていますが、間違えることがあります。",
            "Gemini 会在执行敏感操作前询问，但可能会出错。",
        ),
        "작업을 하려고 이름, 파일, 위치처럼 민감한 정보를 앱에 입력할 수 있습니다." => (
            "To complete tasks, Gemini may share sensitive details like your name, files, and location with apps.",
            "タスクのために、名前・ファイル・場所などの機密情報をアプリに入力することがあります。",
            "为完成任务，Gemini 可能会向应用提供您的姓名、文件、位置等敏感信息。",
        ),
        "작업하는 동안 화면 전체의 사진이 Google에 전송됩니다." => (
            "While it works, pictures of your whole screen are sent to Google.",
            "作業中は、画面全体の画像が Google に送信されます。",
            "工作期间，整个屏幕的截图会发送给 Google。",
        ),
        "앱 안에서 파일을 바꾸거나 지운 일은 되돌릴 수 없을 수 있습니다." => (
            "Actions inside apps, such as file edits or deletions, may not be undoable.",
            "アプリ内でのファイルの編集や削除は、元に戻せないことがあります。",
            "应用内的文件修改或删除可能无法撤消。",
        ),
        "Google이 아직 이 계정에 컴퓨터 사용을 열지 않았습니다" => (
            "Google hasn’t made computer use available to this account yet",
            "このアカウントでは、コンピュータの使用がまだ提供されていません",
            "Google 尚未向此账号开放使用电脑功能",
        ),
        "Google이 지금은 영어에서만 컴퓨터 사용을 엽니다. ~/.config/gemini-remote/config.json 의 locale 을 en-US 로 바꾸고 데몬을 다시 시작해 주세요." => (
            "Google currently offers computer use in English only. Set locale to en-US in ~/.config/gemini-remote/config.json and restart the daemon.",
            "Google は現在、コンピュータの使用を英語でのみ提供しています。~/.config/gemini-remote/config.json の locale を en-US に変更し、デーモンを再起動してください。",
            "Google 目前仅在英语环境下提供使用电脑功能。请将 ~/.config/gemini-remote/config.json 中的 locale 改为 en-US，然后重启守护进程。",
        ),
        "먼저 설정에서 이 PC의 원격 제어를 켜 주세요" => (
            "Turn on remote control for this PC in Settings first",
            "先に設定でこの PC のリモート制御をオンにしてください",
            "请先在设置中开启此电脑的远程控制",
        ),
        "앱 목록을 불러오지 못했습니다" => (
            "Couldn’t load the app list",
            "アプリの一覧を読み込めませんでした",
            "无法加载应用列表",
        ),
        "컴퓨터 사용 변경 실패" => (
            "Couldn’t update computer use",
            "コンピュータの使用の変更に失敗",
            "更改使用电脑设置失败",
        ),
        "Gemini가 {app} 앱을 사용하도록 허용할까요?" => (
            "Let Gemini work with {app}?",
            "Gemini が {app} を使用することを許可しますか？",
            "允许 Gemini 使用 {app} 吗？",
        ),
        "한 번 허용" => (
            "Allow once",
            "1 回だけ許可",
            "允许一次",
        ),
        "이 채팅에 허용" => (
            "Allow for this chat",
            "このチャットで許可",
            "在此对话中允许",
        ),
        "항상 허용" => (
            "Always allow",
            "常に許可",
            "始终允许",
        ),
        "허용 안함" => (
            "Don’t allow",
            "許可しない",
            "不允许",
        ),
        "위험 검토" => (
            "Review risks",
            "リスクを確認",
            "查看风险",
        ),
        "묻지 않고 모든 앱 허용…" => (
            "Allow all apps without asking…",
            "確認せずにすべてのアプリを許可…",
            "不再询问，允许所有应用…",
        ),
        "gemini-remote 데몬에 연결할 수 없습니다. 터미널에서 이 명령을 실행해 주세요: systemctl --user start gemini-remote" => (
            "Can't reach the gemini-remote daemon. Run this in a terminal: systemctl --user start gemini-remote",
            "gemini-remote デーモンに接続できません。ターミナルで次のコマンドを実行してください: systemctl --user start gemini-remote",
            "无法连接 gemini-remote 守护进程。请在终端中运行：systemctl --user start gemini-remote",
        ),
        "끝났습니다" => (
            "Done",
            "完了しました",
            "已完成",
        ),
        "단축키를 저장하지 못했습니다" => (
            "Couldn't save the shortcut",
            "ショートカットを保存できませんでした",
            "无法保存快捷键",
        ),
        "모델과 사고 수준" => (
            "Model and thinking level",
            "モデルと思考レベル",
            "模型和思考深度",
        ),
        "멈추는 단축키" => (
            "Shortcut to stop",
            "停止のショートカット",
            "停止快捷键",
        ),
        "{key} · 지금은 '{name}'에 쓰입니다" => (
            "{key} · Now used for '{name}'",
            "{key} · 現在「{name}」で使われています",
            "{key} · 目前用于“{name}”",
        ),
        "{key} · 하던 일을 멈추고 창을 닫습니다" => (
            "{key} · Stops the task and closes this box",
            "{key} · 作業を止めてこのウィンドウを閉じます",
            "{key} · 停止任务并关闭此窗口",
        ),
        "부르는 단축키" => (
            "Shortcut to open this",
            "呼び出しショートカット",
            "打开快捷键",
        ),
        "이어서 시킬 일을 적어 주세요" => (
            "What next?",
            "続けて頼むことを入力",
            "接下来要做什么？",
        ),
        "Gemini가 이 컴퓨터로 할 일을 적어 주세요" => (
            "What should Gemini do on this computer?",
            "このコンピュータで Gemini に頼むことを入力",
            "让 Gemini 在这台电脑上做什么？",
        ),
        "복사했습니다" => (
            "Copied",
            "コピーしました",
            "已复制",
        ),
        "앱에서 API 키 넣기" => (
            "Add an API key in the app",
            "アプリで API キーを入力",
            "在应用中添加 API 密钥",
        ),
        "빠른 모드에서는 쓰지 않습니다" => (
            "Not used in fast mode",
            "高速モードでは使いません",
            "快速模式下不使用",
        ),
        "아직 없음" => (
            "None yet",
            "未設定",
            "尚未设置",
        ),
        "앱에서 모든 설정 보기" => (
            "All settings in the app",
            "アプリですべての設定を見る",
            "在应用中查看所有设置",
        ),
        "모델 목록을 불러오지 못했습니다. 기본 모델로 작업합니다." => (
            "Couldn't load the models. The default model will be used.",
            "モデル一覧を読み込めませんでした。既定のモデルを使います。",
            "无法加载模型列表，将使用默认模型。",
        ),
        "이 데스크톱에서는 앱이 단축키를 정할 수 없습니다. 시스템의 단축키 설정에서 이 명령을 걸어 주세요." => (
            "The app can't set a shortcut on this desktop. Bind this command in your system's keyboard settings.",
            "このデスクトップではアプリからショートカットを設定できません。システムのキーボード設定でこのコマンドを割り当ててください。",
            "在此桌面上应用无法设置快捷键。请在系统的键盘设置中绑定此命令。",
        ),
        "Super, Ctrl, Alt 가운데 하나는 함께 눌러야 합니다" => (
            "Include at least one of Super, Ctrl or Alt",
            "Super、Ctrl、Alt のいずれかを含めてください",
            "至少包含 Super、Ctrl 或 Alt 之一",
        ),
        "지금은 '{name}'에 쓰이는 단축키입니다. 저장하면 이 창을 부르게 바뀝니다." => (
            "This is now used for '{name}'. Saving makes it open this box instead.",
            "現在「{name}」で使われています。保存するとこのウィンドウの呼び出しに変わります。",
            "此快捷键目前用于“{name}”。保存后将改为打开此窗口。",
        ),
        "지금 쓰고 있는 단축키입니다" => (
            "This is the current shortcut",
            "現在のショートカットです",
            "这是当前的快捷键",
        ),
        "저장하면 바로 쓸 수 있습니다" => (
            "Works as soon as you save",
            "保存するとすぐに使えます",
            "保存后立即可用",
        ),
        "쓰고 싶은 글자를 누르고, 함께 누를 것을 고르세요." => (
            "Press the key you want, then pick what to hold with it.",
            "使いたいキーを押し、一緒に押すキーを選んでください。",
            "按下想用的键，再选择要一起按住的键。",
        ),
        "Gemini가 생각하는 중…" => (
            "Gemini is thinking…",
            "Gemini が考えています…",
            "Gemini 正在思考…",
        ),
        "어디서나 부르기" => (
            "Open from anywhere",
            "どこからでも呼び出す",
            "随处呼出",
        ),
        "단축키를 누르면 작은 입력칸이 떠서 바로 시킬 수 있습니다" => (
            "Press a shortcut to get a small box and ask right away",
            "ショートカットで小さな入力欄を開き、すぐに頼めます",
            "按快捷键弹出小输入框，立即下达任务",
        ),
        "단축키 정하기" => (
            "Set up",
            "設定する",
            "设置",
        ),
        "태스크 중지" => (
            "Stop task",
            "タスクを停止",
            "停止任务",
        ),
        "사용자가 제어 중입니다 · 태스크가 일시중지됨" => (
            "You are in control · Task paused",
            "あなたが操作中です · タスクは一時停止中",
            "您正在控制 · 任务已暂停",
        ),
        "Gemini에게 다시 맡기기" => (
            "Hand back to Gemini",
            "Gemini に戻す",
            "交还给 Gemini",
        ),
        "직접 제어" => (
            "Take control",
            "自分で操作",
            "接管控制",
        ),
        "Gemini가 제어 중입니다" => (
            "Gemini is in control",
            "Gemini が操作中です",
            "Gemini 正在控制",
        ),
        "화면이 잠겨 컴퓨터 사용이 중지되었습니다. 잠금을 푼 뒤 다시 시도해 주세요." => (
            "Computer use was stopped because the screen was locked. Unlock it and try again.",
            "画面がロックされたため、コンピュータの使用を停止しました。ロックを解除してもう一度お試しください。",
            "屏幕已锁定，使用电脑功能已停止。请解锁后重试。",
        ),
        "켜진 화면이 없어 컴퓨터 사용이 중지되었습니다. 화면을 켠 뒤 다시 시도해 주세요." => (
            "Computer use was stopped because no display is on. Turn on a display and try again.",
            "オンの画面がないため、コンピュータの使用を停止しました。画面をオンにしてもう一度お試しください。",
            "没有已开启的显示器，使用电脑功能已停止。请开启显示器后重试。",
        ),
        "컴퓨터 사용을 켤까요?" => (
            "Enable computer use?",
            "コンピュータの使用をオンにしますか？",
            "启用使用电脑功能吗？",
        ),
        "켜면 Gemini가 이 컴퓨터의 화면을 보고 마우스와 키보드를 사용하여 작업할 수 있습니다. 앱마다 먼저 물어봅니다. 언제든지 설정에서 끌 수 있습니다." => (
            "This allows Gemini to view your screen and take actions using your mouse and keyboard. It asks first for each app. You can turn this off anytime in Settings.",
            "オンにすると、Gemini がこのコンピュータの画面を見て、マウスとキーボードで操作できます。アプリごとに先に確認します。設定でいつでもオフにできます。",
            "启用后，Gemini 可以查看此电脑的屏幕并使用鼠标和键盘进行操作。每个应用都会先询问。您可以随时在设置中关闭。",
        ),
        "사용 설정" => (
            "Enable",
            "オンにする",
            "启用",
        ),
        "아니요" => (
            "No thanks",
            "いいえ",
            "不用了",
        ),
        "모든 앱을 묻지 않고 허용할까요?" => (
            "Allow all apps without asking?",
            "確認せずにすべてのアプリを許可しますか？",
            "允许所有应用而不再询问吗？",
        ),
        "켜면 Gemini가 앱마다 물어보지 않고 바로 사용합니다. 비밀번호 앱, 터미널, 이 앱, 차단한 앱은 켜도 쓰지 못합니다. 단, Hyprland가 아닌 데스크톱에서는 창을 구분할 수 없어 이 앱들도 막지 못합니다." => (
            "Gemini will use any app right away without asking. Password apps, terminals, this app, and apps you blocked stay off limits. On desktops other than Hyprland, windows can’t be told apart, so those apps can’t be blocked either.",
            "Gemini がアプリごとに確認せず、すぐに使用します。パスワードアプリ、ターミナル、このアプリ、ブロックしたアプリは引き続き使用できません。ただし Hyprland 以外のデスクトップではウィンドウを区別できないため、これらのアプリもブロックできません。",
            "Gemini 将直接使用任何应用而不再询问。密码应用、终端、本应用以及您屏蔽的应用仍无法使用。但在 Hyprland 以外的桌面上无法区分窗口，因此也无法阻止这些应用。",
        ),
        "거부" => (
            "Deny",
            "拒否",
            "拒绝",
        ),
        "Gemini가 이 컴퓨터의 앱을 사용하도록 허용" => (
            "Let Gemini use applications on this computer",
            "Gemini がこのコンピュータのアプリを使用することを許可",
            "允许 Gemini 使用此电脑上的应用",
        ),
        "화면을 보고 마우스와 키보드로 작업합니다" => (
            "It sees the screen and works with the mouse and keyboard",
            "画面を見て、マウスとキーボードで作業します",
            "它会查看屏幕并使用鼠标和键盘工作",
        ),
        "빠른 모드(실험)" => (
            "Fast mode (experimental)",
            "高速モード（試験運用）",
            "快速模式（实验）",
        ),
        "실시간 API로 더 빠르게 작업합니다. API 키가 필요합니다" => (
            "Works faster with the real-time API. Needs an API key",
            "リアルタイム API でより速く作業します。API キーが必要です",
            "使用实时 API 更快完成任务，需要 API 密钥",
        ),
        "빠른 모드(실험)를 켤까요?" => (
            "Turn on fast mode (experimental)?",
            "高速モード（試験運用）をオンにしますか？",
            "要开启快速模式（实验）吗？",
        ),
        "Gemini 대화 대신 Google의 실시간 API로 처리해서 훨씬 빠릅니다. 내 API 키의 크레딧이나 돈을 씁니다. 부탁 하나만 처리하고 앞의 대화는 모르며, Gemini 대화 목록에 남지 않습니다. 무료 키로 쓰면 보낸 화면을 Google이 제품 개선에 씁니다. 앱마다 묻는 것은 그대로입니다." => (
            "Tasks run on Google’s real-time API instead of a Gemini chat, which is much faster. It uses the credits or money on your API key. Each request stands alone: it does not know earlier messages and is not saved to your Gemini chats. With a free key, Google uses the screens you send to improve its products. You are still asked before each app is used.",
            "Gemini のチャットの代わりに Google のリアルタイム API で処理するため、はるかに高速です。お使いの API キーのクレジットまたは料金を消費します。依頼は 1 件ずつ処理され、以前の会話は参照されず、Gemini のチャット一覧にも残りません。無料キーの場合、送信した画面は Google の製品改善に使われます。アプリごとの確認はこれまでどおりです。",
            "任务将通过 Google 的实时 API 而不是 Gemini 对话处理，速度快得多。会消耗您 API 密钥的额度或费用。每个请求单独处理，不了解之前的对话，也不会保存到 Gemini 对话列表。使用免费密钥时，Google 会将您发送的屏幕画面用于改进产品。使用每个应用前仍会询问您。",
        ),
        "계획 모드(실험)" => (
            "Plan mode (experimental)",
            "プランモード（試験運用）",
            "计划模式（实验）",
        ),
        "계획을 먼저 세우고 단추를 이름으로 한 번에 눌러 더 빠릅니다" => (
            "Plans first, then presses buttons by name in one go, which is faster",
            "先に計画を立て、ボタンを名前でまとめて押すので速くなります",
            "先制定计划，再按名称一次性点击按钮，速度更快",
        ),
        "계획 모드(실험)를 켤까요?" => (
            "Turn on plan mode (experimental)?",
            "プランモード（試験運用）をオンにしますか？",
            "要开启计划模式（实验）吗？",
        ),
        "Gemini가 계획을 먼저 세우고 단추를 이름으로 찾아 한 번에 눌러서 더 빠릅니다. 크롬처럼 단추 이름을 알려 주지 않는 앱에서는 보통 빠른 모드로 바꿔서 이어 합니다. PC 설정은 바꾸지 않습니다." => (
            "Gemini plans first, then finds buttons by name and presses them in one go, which is faster. In apps that don’t share their button names, such as Chrome, it switches to regular fast mode and carries on. Your PC settings are not changed.",
            "Gemini が先に計画を立て、ボタンを名前で探してまとめて押すので速くなります。Chrome のようにボタン名を伝えないアプリでは、通常の高速モードに切り替えて続けます。PC の設定は変更しません。",
            "Gemini 会先制定计划，再按名称找到按钮并一次性点击，速度更快。对于 Chrome 等不提供按钮名称的应用，会切换到普通快速模式继续操作。不会更改电脑设置。",
        ),
        "PC의 접근성 기능이 켜져 있어 크롬 같은 앱이 느려질 수 있습니다. 이 앱이 켠 것이 아닙니다. 화면 읽기 프로그램을 쓰지 않으면 PC 설정에서 꺼 주세요" => (
            "Your PC’s accessibility features are on, which can slow down apps like Chrome. This app did not turn them on. If you don’t use a screen reader, turn them off in your PC settings",
            "PC のアクセシビリティ機能がオンのため、Chrome などのアプリが遅くなることがあります。このアプリがオンにしたものではありません。スクリーンリーダーを使わない場合は、PC の設定でオフにしてください",
            "电脑的无障碍功能已开启，可能会使 Chrome 等应用变慢。这不是由此应用开启的。如果您不使用屏幕阅读器，请在电脑设置中关闭",
        ),
        "크롬에서 작업 중…" => (
            "Working in Chrome…",
            "Chrome で作業中…",
            "正在 Chrome 中操作…",
        ),
        "크롬 조종(실험)" => (
            "Chrome control (experimental)",
            "Chrome 操作（試験運用）",
            "Chrome 控制（实验）",
        ),
        "크롬에 새 탭을 열어 웹 페이지에서 작업합니다. 쓰던 탭은 만지지 않습니다" => (
            "Works on web pages in a new Chrome tab. It does not touch the tabs you are using",
            "Chrome の新しいタブでウェブページを操作します。使用中のタブには触れません",
            "在 Chrome 的新标签页中操作网页，不会触碰您正在使用的标签页",
        ),
        "크롬 조종(실험)을 켤까요?" => (
            "Turn on Chrome control (experimental)?",
            "Chrome 操作（試験運用）をオンにしますか？",
            "要开启 Chrome 控制（实验）吗？",
        ),
        "Gemini가 내 크롬에 새 탭을 열고 웹 페이지를 읽고 누릅니다. 로그인된 사이트도 허락 없이 쓸 수 있고, 페이지 내용이 Google로 전송됩니다. 이미 열어 둔 탭은 만지지 않고, 비밀번호와 카드 번호는 넣지 않습니다. 언제든지 멈출 수 있습니다." => (
            "Gemini opens a new tab in your Chrome and reads and clicks web pages. It can use sites you are signed in to without asking, and the page content is sent to Google. It does not touch tabs you already have open and never enters passwords or card numbers. You can stop it at any time.",
            "Gemini がお使いの Chrome に新しいタブを開き、ウェブページを読んでクリックします。ログイン済みのサイトも確認なしで使えます。ページの内容は Google に送信されます。すでに開いているタブには触れず、パスワードやカード番号は入力しません。いつでも停止できます。",
            "Gemini 会在您的 Chrome 中打开新标签页，读取并点击网页。它可以不经询问使用您已登录的网站，网页内容会发送给 Google。它不会触碰您已打开的标签页，也不会输入密码或卡号。您可以随时停止。",
        ),
        "크롬에 Playwright Extension이 없습니다. 먼저 설치해 주세요" => (
            "Chrome does not have the Playwright Extension. Install it first",
            "Chrome に Playwright Extension がありません。先にインストールしてください",
            "Chrome 中没有 Playwright Extension，请先安装",
        ),
        "확장 설치 화면 열기" => (
            "Get the extension",
            "拡張機能を入手",
            "获取扩展程序",
        ),
        "Node.js가 없습니다. 설치한 뒤 데몬을 다시 시작해 주세요" => (
            "Node.js is missing. Install it, then restart the daemon",
            "Node.js がありません。インストールしてからデーモンを再起動してください",
            "缺少 Node.js，请安装后重启守护进程",
        ),
        "Node.js 화면 열기" => (
            "Open Node.js site",
            "Node.js のサイトを開く",
            "打开 Node.js 网站",
        ),
        "크롬 열쇠가 저장되어 있습니다" => (
            "Chrome key saved",
            "Chrome のキーを保存済みです",
            "已保存 Chrome 密钥",
        ),
        "열쇠 지우기" => (
            "Remove Chrome key",
            "Chrome のキーを削除",
            "删除 Chrome 密钥",
        ),
        "크롬 열쇠" => (
            "Chrome key",
            "Chrome のキー",
            "Chrome 密钥",
        ),
        "크롬 도구 막대에서 Playwright Extension을 누르면 열쇠가 나옵니다. 그대로 복사해 넣어 주세요. 열쇠는 이 컴퓨터에만 저장됩니다." => (
            "Click Playwright Extension in the Chrome toolbar to see the key, then copy it here as is. The key is stored only on this computer.",
            "Chrome のツールバーで Playwright Extension をクリックするとキーが表示されます。そのままコピーして入力してください。キーはこのコンピューターにのみ保存されます。",
            "点击 Chrome 工具栏中的 Playwright Extension 即可看到密钥，请原样复制到这里。密钥仅保存在此电脑上。",
        ),
        "이 PC에서는 단추 이름을 읽을 수 없어 보통 빠른 모드로 작업합니다" => (
            "Button names cannot be read on this PC, so it works like normal fast mode",
            "この PC ではボタン名を読めないため、通常の高速モードで作業します",
            "此电脑无法读取按钮名称，因此将按普通快速模式工作",
        ),
        "이번 달 약 ${usd} · {runs}번 (유료 키일 때)" => (
            "About ${usd} this month · {runs} runs (with a paid key)",
            "今月 約 ${usd} · {runs} 回（有料キーの場合）",
            "本月约 ${usd} · {runs} 次（付费密钥）",
        ),
        "API 키가 저장되어 있습니다" => (
            "API key saved",
            "API キーを保存済みです",
            "已保存 API 密钥",
        ),
        "키 지우기" => (
            "Remove key",
            "キーを削除",
            "删除密钥",
        ),
        "남은 크레딧 보기" => (
            "View remaining credits",
            "残りのクレジットを見る",
            "查看剩余额度",
        ),
        "이 앱이 쓴 만큼만 어림한 금액입니다. 남은 크레딧은 Google 결제 화면에서만 볼 수 있습니다." => (
            "An estimate of what this app used. Only Google’s billing page shows your remaining credits.",
            "このアプリが使った分の概算です。残りのクレジットは Google のお支払い画面でのみ確認できます。",
            "这是本应用用量的估算金额。剩余额度只能在 Google 结算页面查看。",
        ),
        "Gemini API 키" => (
            "Gemini API key",
            "Gemini API キー",
            "Gemini API 密钥",
        ),
        "확인 중…" => (
            "Checking…",
            "確認中…",
            "正在检查…",
        ),
        "키 만들기" => (
            "Create a key",
            "キーを作成",
            "创建密钥",
        ),
        "키를 넣기 전에는 보통 방식으로 작동합니다. 키는 이 컴퓨터에만 저장됩니다." => (
            "Until you add a key, tasks run the normal way. The key is stored only on this computer.",
            "キーを追加するまでは通常の方法で動作します。キーはこのコンピュータにのみ保存されます。",
            "添加密钥之前按普通方式运行。密钥仅保存在这台电脑上。",
        ),
        "모든 앱 허용" => (
            "Allow all apps",
            "すべてのアプリを許可",
            "允许所有应用",
        ),
        "앱마다 묻지 않고 바로 사용합니다" => (
            "Uses apps right away without asking for each one",
            "アプリごとに確認せず、すぐに使用します",
            "直接使用应用，不再逐个询问",
        ),
        "허용된 앱" => (
            "Allowed apps",
            "許可したアプリ",
            "允许的应用",
        ),
        "묻지 않고 사용할 수 있는 앱입니다" => (
            "Gemini can use these apps without asking",
            "確認なしで使用できるアプリです",
            "Gemini 无需询问即可使用这些应用",
        ),
        "차단된 앱" => (
            "Blocked apps",
            "ブロックしたアプリ",
            "屏蔽的应用",
        ),
        "절대 사용할 수 없는 앱입니다" => (
            "Gemini is never allowed to use these apps",
            "決して使用できないアプリです",
            "Gemini 永远不能使用这些应用",
        ),
        "앱 추가" => (
            "Add app",
            "アプリを追加",
            "添加应用",
        ),
        "앱 이름 검색" => (
            "Search apps",
            "アプリ名を検索",
            "搜索应用",
        ),
        "서브에이전트" => (
            "Subagents",
            "サブエージェント",
            "子智能体",
        ),
        "작업 중" => (
            "Working",
            "作業中",
            "进行中",
        ),
        "답변 대기 중" => ("Waiting for your reply", "返信待ち", "等待您的回复"),
        "계속하려면 답변을 입력해 주세요." => (
            "Reply to continue this turn.",
            "続行するには返信を入力してください。",
            "请回复以继续此轮对话。",
        ),
        "작업 카드" => ("Action card", "アクションカード", "操作卡片"),
        "이 턴에 작업 카드가 포함되어 있습니다." => (
            "This turn included an action card.",
            "このターンにはアクションカードが含まれています。",
            "此轮对话包含操作卡片。",
        ),
        "무엇을 허락하는지 Gemini가 정확히 알려 주지 않았습니다. 확실하지 않으면 취소하고 물어보세요." => (
            "Gemini did not say exactly what it is asking to do. If you are not sure, cancel and ask.",
            "Gemini は何の許可を求めているかを正確に示していません。不明な場合はキャンセルして確認してください。",
            "Gemini 没有准确说明请求允许的操作。如不确定，请取消并询问。",
        ),
        "이번 턴의 활동" => ("Activity in this turn", "このターンのアクティビティ", "本轮活动"),
        "세부 정보" => ("Details", "詳細", "详细信息"),
        "전체 보기" => ("Show all", "すべて表示", "展开全部"),
        "접기" => ("Collapse", "折りたたむ", "收起"),
        "생각하는 중" => ("Thinking", "思考中", "思考中"),

        _ => return None,
    };
    Some(entry)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn language_pref_roundtrip_and_locale_detection() {
        assert_eq!(LanguagePref::from_str("ko"), LanguagePref::Ko);
        assert_eq!(LanguagePref::from_str("en"), LanguagePref::En);
        assert_eq!(LanguagePref::from_str("ja"), LanguagePref::Ja);
        assert_eq!(LanguagePref::from_str("ja_JP"), LanguagePref::Ja);
        assert_eq!(LanguagePref::from_str("zh"), LanguagePref::Zh);
        assert_eq!(LanguagePref::from_str("zh-CN"), LanguagePref::Zh);
        assert_eq!(LanguagePref::from_str("zh_TW"), LanguagePref::Zh);
        assert_eq!(LanguagePref::from_str("system"), LanguagePref::System);
        assert_eq!(LanguagePref::from_str(""), LanguagePref::System);

        assert_eq!(LanguagePref::Ko.as_str(), "ko");
        assert_eq!(LanguagePref::En.as_str(), "en");
        assert_eq!(LanguagePref::Ja.as_str(), "ja");
        assert_eq!(LanguagePref::Zh.as_str(), "zh");
        assert_eq!(LanguagePref::System.as_str(), "system");

        assert_eq!(Locale::from_lang_tag("ko_KR.UTF-8"), Locale::Ko);
        assert_eq!(Locale::from_lang_tag("ko-KR"), Locale::Ko);
        assert_eq!(Locale::from_lang_tag("en_US.UTF-8"), Locale::En);
        assert_eq!(Locale::from_lang_tag("ja_JP.UTF-8"), Locale::Ja);
        assert_eq!(Locale::from_lang_tag("ja-JP"), Locale::Ja);
        assert_eq!(Locale::from_lang_tag("zh_CN.UTF-8"), Locale::Zh);
        assert_eq!(Locale::from_lang_tag("zh-Hans-CN"), Locale::Zh);
        assert_eq!(Locale::from_lang_tag("zh-TW"), Locale::Zh);
        assert_eq!(Locale::from_lang_tag("fr_FR.UTF-8"), Locale::En);
    }

    #[test]
    fn key_translations_cover_ko_en_ja_zh() {
        for key in [
            "새 채팅",
            "사고 수준",
            "화면 테마",
            "언어",
            "허용 폴더",
            "답변 대기 중",
            "작업 카드",
        ] {
            assert_eq!(t(Locale::Ko, key), key);
            assert_ne!(t(Locale::En, key), key, "missing EN for {key}");
            assert_ne!(t(Locale::Ja, key), key, "missing JA for {key}");
            assert_ne!(t(Locale::Zh, key), key, "missing ZH for {key}");
        }
        assert_eq!(t(Locale::En, "새 채팅"), "New chat");
        assert_eq!(t(Locale::Ja, "새 채팅"), "新しいチャット");
        assert_eq!(t(Locale::Zh, "새 채팅"), "新对话");
        assert_eq!(t(Locale::Ja, "언어"), "言語");
        assert_eq!(t(Locale::Zh, "언어"), "语言");

        assert_eq!(LanguagePref::Ja.label(Locale::Ko), "日本語");
        assert_eq!(LanguagePref::Zh.label(Locale::Ko), "中文");
        assert_eq!(LanguagePref::System.label(Locale::Ja), "システム");
        assert_eq!(LanguagePref::System.label(Locale::Zh), "系统");
    }
}
