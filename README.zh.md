# gemini-desktop-linux

[English](./README.md) · [한국어](./README.ko.md) · [日本語](./README.ja.md) · **[项目主页 (gemini-desktop.ksyoon.com)](https://gemini-desktop.ksyoon.com/)**

适用于 Linux（Ubuntu、Arch、Fedora、Wayland/Hyprland、X11）的非官方 **原生 Gemini 桌面应用（`gemini-ui`，Rust + `iced 0.14`）** 与 **远程电脑执行守护进程 / CLI（`gemini-remote`，Go）**。

在 Linux 上原生获得完整的 Gemini 桌面体验，并将你的 Linux 电脑或工作站连接到 Gemini（手机端、网页端和 `gemini-ui`），支持受控本地工作区访问、Shell / Python 执行、文件编辑、MCP 服务器以及 Wayland/X11 图形界面控制（Computer Use）。

> **免责声明**：本项目是基于 Gemini 桌面协议的非官方社区客户端。仓库不包含任何 OAuth 密钥、令牌或专有资源——你需要自行提供 OAuth 客户端凭据并使用自己的 Google 账号登录。

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./assets/screenshots/chat-dark.webp" />
    <source media="(prefers-color-scheme: light)" srcset="./assets/screenshots/chat-light.webp" />
    <img alt="gemini-ui Linux 原生桌面对话界面" src="./assets/screenshots/chat-light.webp" width="100%" />
  </picture>
</p>

## 界面截图

| 对话 — 浅色主题 | 对话 — 深色主题 |
| :---: | :---: |
| ![对话 浅色主题](./assets/screenshots/chat-light.webp) | ![对话 深色主题](./assets/screenshots/chat-dark.webp) |

| 定时任务 (Scheduled Actions) | 设置与远程电脑控制 |
| :---: | :---: |
| ![定时任务](./assets/screenshots/schedules.webp) | ![设置与远程电脑控制](./assets/screenshots/settings.webp) |

## 核心功能

- **原生 Linux 桌面界面（`gemini-ui`，Rust + `iced 0.14`）**
  - **对话与任务**：增量 SSE Markdown 流式渲染（GFM 表格、语法高亮代码块、普通链接与引用芯片区分、Canvas 文档 / HTML 预览）、可折叠思考过程、对话/任务模式切换与远程电脑指定执行、临时对话、模型与思考深度（`低` / `中` / `高`）选择、`+` 工具菜单以及 `@` 连接器 / MCP 提及
  - **工作区页面**：资料库（去重后的 Canvas 文档与生成图片缩略图）、图片工作室、定时任务（云端 + 本地 + 推荐任务及桌面通知）、学习助手、笔记本（顶部编辑面板与来源对话绑定）、Gems 中心、视频工作室与个性化设置
  - **搜索、导航与快捷键**：对话标题与正文全文搜索（`Ctrl+K`）并跳转到对应轮次、历史对话分页加载、新对话（`Ctrl+N`）、侧边栏切换（`Ctrl+B`）、设置（`Ctrl+,` 或点击左下角个人资料）
  - **外观与多语言**：自动跟随系统 / Omarchy 浅色与深色主题（支持手动切换），以及 **English / 한국어 / 日本語 / 中文 多语言支持**（自动检测系统语言环境，并可在设置中随时切换）
  - **高性能设计**：空闲零重绘、`O(delta)` 增量 Markdown 解析、缩略图按需懒加载、事件过滤输入处理
- **远程桌面守护进程与 CLI（`gemini-remote`，Go 1.27+）**
  - 设备注册、在线状态上报、双向流式远程工具执行与多轮会话自动续期、桌面通知（`notify-send`）、Google 云端硬盘附件支持以及 `0600` 权限 Unix 套接字本地 IPC
  - **Shell / 代码**：`run_command`、`command_status`、`send_command_input`、`run_python`
  - **文件系统与搜索**：`read_file`、`view_file`、`write_file`、`replace_file_content`、`multi_replace_file_content`、`list_directory`、`find_by_name`、`grep_search`、`find_folders`、`connect_folders`
  - **技能 / MCP（23 个工具）**：`list_skills`、`ReadSkill`、`list_mcp`、`execute_mcp`（内置 `git`——含 `git_checkout`/`git_commit`、`obsidian` 以及外部 stdio MCP 服务器桥接）
  - **GUI / Computer Use**：通过 `ui_control` 支持 **Wayland / Hyprland**（纯 Python `zwlr_virtual_pointer_manager_v1` 虚拟指针、AT-SPI2 无障碍树、`hyprctl`、`grim`、`wtype`、`ydotool`）与 **X11**（`xdotool`、`import`）

## 环境要求

- **守护进程**：Go 1.27+
- **桌面 GUI（`ui/`）**：Rust 1.85+（`edition = "2024"`）
- **可选运行时工具**（用于完整桌面体验）：
  - 原生文件 / 文件夹选择器：`xdg-desktop-portal`
  - 屏幕截图：`slurp` + `grim`（Wayland）或 `import` / `scrot`（X11）
  - 语音输入：`pw-record`（PipeWire）或 `arecord`（ALSA）
  - 桌面通知：`notify-send`（`libnotify`）
  - Chrome 控制（实验）：Node.js（`npx`）以及 Chrome 中的 [Playwright Extension](https://chromewebstore.google.com/detail/playwright-extension/mmlmfjhmonkocbjadbfplnigmagldckm)。点击 Chrome 工具栏中的扩展程序，将显示的密钥填入 **设置 > 使用电脑**。首次使用时会从 npm 下载辅助程序（`@playwright/mcp`，约 14 MB）。
  - 中日韩文字渲染：`Noto Sans CJK`（`SC` / `KR` / `JP` 或系统任意 CJK 无衬线字体）

## 安装与快速开始

### 克隆并一键安装（二进制文件 + 桌面启动器与图标）

```bash
git clone https://github.com/KyongSik-Yoon/gemini-desktop-linux.git
cd gemini-desktop-linux
./install.sh
```

`./install.sh` 会编译发布版 `gemini-remote` 与 `gemini-ui` 并安装到 `~/.local/bin/`，同时注册桌面启动项（`~/.local/share/applications/gemini-ui.desktop`）、应用图标（`~/.local/share/icons/hicolor/scalable/apps/gemini-ui.svg`），并在配置完成后自动安装 `systemd` 用户服务。

如需卸载已安装的二进制文件、桌面启动项、图标和 systemd 用户服务：

```bash
./uninstall.sh
```

### 初始账号与守护进程配置

```bash
# 1. 配置 OAuth 客户端凭据（从已有的 Gemini 桌面版提取，或手动写入 ~/.config/gemini-remote/config.json）
gemini-remote extract-keys /path/to/Gemini.app

# 2. 使用 Google 账号进行 OAuth 2.0 登录
gemini-remote login

# 3. 添加允许访问的本地工作目录
gemini-remote folders add ~/dev/git-repo
gemini-remote folders add ~/Downloads

# 4. 注册 Linux 设备并启动守护进程
gemini-remote register
gemini-remote service install   # 或前台运行：gemini-remote serve

# 5. 从应用启动器打开 "Gemini"（或在终端运行 `gemini-ui`）
gemini-ui
```

## 许可证

[MIT](LICENSE)
