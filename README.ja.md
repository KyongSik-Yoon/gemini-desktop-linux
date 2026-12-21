# gemini-desktop-linux

[English](./README.md) · [한국어](./README.ko.md) · [简体中文](./README.zh.md) · **[プロジェクトホームページ (gemini-desktop.ksyoon.com)](https://gemini-desktop.ksyoon.com/)**

Ubuntu・Arch・Fedora・Wayland/Hyprland・X11 環境で動作する非公式の **Linux ネイティブ Gemini デスクトップアプリ（`gemini-ui`, Rust + `iced 0.14`）** と **リモート PC 実行デーモン／CLI（`gemini-remote`, Go）** です。

Linux 上でネイティブな Gemini デスクトップ体験をそのまま利用でき、スマートフォン・Web ブラウザ・`gemini-ui` からローカル作業フォルダへのアクセス、シェル／Python 実行、ファイル編集、MCP サーバー連携、Wayland/X11 の GUI 操作（Computer Use）まで統合的に行えます。

> **免責事項**: 本プロジェクトは Gemini デスクトッププロトコルを利用した非公式コミュニティクライアントです。OAuth シークレット・トークン・独自アセットは一切同梱しておらず、ご自身で OAuth クライアント資格情報を設定し、Google アカウントでログインする必要があります。

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./assets/screenshots/chat-dark.webp" />
    <source media="(prefers-color-scheme: light)" srcset="./assets/screenshots/chat-light.webp" />
    <img alt="gemini-ui Linux ネイティブデスクトップチャット画面" src="./assets/screenshots/chat-light.webp" width="100%" />
  </picture>
</p>

## スクリーンショット

| チャット — ライトテーマ | チャット — ダークテーマ |
| :---: | :---: |
| ![チャット ライトテーマ](./assets/screenshots/chat-light.webp) | ![チャット ダークテーマ](./assets/screenshots/chat-dark.webp) |

| スケジュール済みアクション (Scheduled Actions) | 設定・リモート PC 制御 |
| :---: | :---: |
| ![スケジュール済みアクション](./assets/screenshots/schedules.webp) | ![設定とリモート PC 制御](./assets/screenshots/settings.webp) |

## 主な機能

- **ネイティブ Linux デスクトップ GUI（`gemini-ui`, Rust + `iced 0.14`）**
  - **チャット＆タスク**: 増分 SSE マークダウンストリーミング（GFM 表、シンタックスハイライト付きコードブロック、通常 URL と引用チップの区別、Canvas ドキュメント／HTML プレビュー）、折りたたみ可能な思考プロセス表示、チャット／タスク切替とリモート PC 指定実行、一時チャット、モデル＆思考レベル（`低` / `中` / `高`）選択、`+` ツールポップオーバー、`@` コネクタ・MCP メンション
  - **ワークスペース各ページ**: ライブラリ（重複排除された Canvas 文書・生成画像サムネイル）、画像スタジオ、スケジュール済みアクション（クラウド・ローカル・おすすめ予約とデスクトップ通知）、学習ヘルパー、ノートブック（上部編集パネル・ソース連携チャット）、Gems ハブ、動画スタジオ、パーソナライズ
  - **検索・ナビゲーション・ショートカット**: 会話タイトル／本文の全文検索（`Ctrl+K`）と該当ターンへのスクロール移動、過去会話のページネーション、新しいチャット（`Ctrl+N`）、サイドバー開閉（`Ctrl+B`）、設定（`Ctrl+,` またはプロフィールクリック）
  - **外観＆多言語対応**: システム／Omarchy のライト・ダークテーマ自動追従（手動切替対応）、**English / 한국어 / 日本語 / 中文 の多言語対応**（システムロケール自動検出＋設定から即時切替）
  - **高効率設計**: アイドル時の再描画ゼロ、`O(delta)` 増分マークダウンパース、サムネイル遅延読み込み、イベントフィルタリング入力処理
- **リモートデスクトップデーモン＆CLI（`gemini-remote`, Go 1.27+）**
  - デバイス登録、オンラインプレゼンス報告、双方向ストリーミングによるリモートツール実行とマルチターンセッション自動更新、デスクトップ通知（`notify-send`）、Google ドライブ添付対応、`0600` 権限の Unix ソケットローカル IPC
  - **シェル／コード**: `run_command`, `command_status`, `send_command_input`, `run_python`
  - **ファイルシステム／検索**: `read_file`, `view_file`, `write_file`, `replace_file_content`, `multi_replace_file_content`, `list_directory`, `find_by_name`, `grep_search`, `find_folders`, `connect_folders`
  - **スキル／MCP（23 ツール）**: `list_skills`, `ReadSkill`, `list_mcp`, `execute_mcp`（組み込み `git` — `git_checkout`/`git_commit` 対応、`obsidian`、外部 stdio MCP サーバーブリッジ）
  - **GUI / Computer Use**: `ui_control` による **Wayland / Hyprland**（純 Python `zwlr_virtual_pointer_manager_v1` 仮想ポインタ、AT-SPI2 アクセシビリティツリー、`hyprctl`, `grim`, `wtype`, `ydotool`）および **X11**（`xdotool`, `import`）操作

## 動作要件

- **デーモン**: Go 1.27+
- **デスクトップ GUI（`ui/`）**: Rust 1.85+（`edition = "2024"`）
- **任意のランタイムツール**（GUI の便利機能用）:
  - ネイティブファイル／フォルダ選択: `xdg-desktop-portal`
  - 画面キャプチャ: `slurp` + `grim`（Wayland）または `import` / `scrot`（X11）
  - 音声入力: `pw-record`（PipeWire）または `arecord`（ALSA）
  - デスクトップ通知: `notify-send`（`libnotify`）
  - Chrome 操作（試験運用）: Node.js（`npx`）と Chrome の [Playwright Extension](https://chromewebstore.google.com/detail/playwright-extension/mmlmfjhmonkocbjadbfplnigmagldckm)。Chrome のツールバーで拡張機能をクリックすると表示されるキーを **設定 > コンピュータの使用** に入力します。初回に補助プログラム（`@playwright/mcp`、約 14 MB）を npm からダウンロードします。
  - CJK 文字描画: `Noto Sans CJK`（`JP` / `KR` / `SC`、またはシステム CJK ゴシック体フォント）

## インストールとクイックスタート

### クローン＆ワンコマンドインストール（バイナリ＋ランチャー・アイコン登録）

```bash
git clone https://github.com/KyongSik-Yoon/gemini-desktop-linux.git
cd gemini-desktop-linux
./install.sh
```

`./install.sh` は `gemini-remote` と `gemini-ui`（リリースビルド）をビルドして `~/.local/bin/` に配置し、デスクトップランチャー（`~/.local/share/applications/gemini-ui.desktop`）、アプリアイコン（`~/.local/share/icons/hicolor/scalable/apps/gemini-ui.svg`）、および設定済みであれば `systemd` ユーザーサービスを自動登録します。

インストールしたバイナリ・デスクトップエントリ・アイコン・systemd ユーザーサービスを削除するには:

```bash
./uninstall.sh
```

### 初期アカウント＆デーモン設定

```bash
# 1. OAuth クライアント資格情報を設定（既存の Gemini デスクトップアプリから抽出、または ~/.config/gemini-remote/config.json に記入）
gemini-remote extract-keys /path/to/Gemini.app

# 2. Google アカウントで OAuth 2.0 ログイン
gemini-remote login

# 3. 許可するローカル作業フォルダを追加
gemini-remote folders add ~/dev/git-repo
gemini-remote folders add ~/Downloads

# 4. Linux マシンを登録してデーモンを起動
gemini-remote register
gemini-remote service install   # またはフォアグラウンド実行: gemini-remote serve

# 5. アプリランチャーから "Gemini" を起動（またはターミナルで `gemini-ui`）
gemini-ui
```

## ライセンス

[MIT](LICENSE)
