# Changelog

All notable user-facing changes to `gemini-desktop-linux` (`gemini-ui` and `gemini-remote`) are documented in this file in English.

During release, `.github/workflows/release.yml` promotes `## [Unreleased]` to `## [vX.Y.Z] - YYYY-MM-DD` and publishes that section as the GitHub Release body (falling back to the git commit list if empty).

## [Unreleased]

<!-- Add user-facing changes in English under ### Highlights, ### Features, or ### Fixes & Polish. -->

## [v0.4.6] - 2026-12-11

### Fixes

- **Unified Full-Bleed Gemini App & Tray Icon**: Replaced the small white-card app icon with a unified, `QtSvg`-compatible full-bleed transparent 4-color gradient Gemini sparkle (directly filling the sparkle paths without `<clipPath>`) for the desktop launcher, and switched the SNI system tray item to use multi-resolution live ARGB32 `IconPixmap` (24/32/48/64px) instead of cached theme icon names for crisp, consistent visibility on both light and dark panels.
- **Resilient Conversation Loading & Clean Error Banners**: Automatically retry transient backend gRPC timeouts (`DEADLINE_EXCEEDED`, `UNAVAILABLE`, and internal dependency RPC timeouts) once on idempotent read RPCs. Decode and summarize verbose percent-encoded gRPC Java stack traces in `gemini-remote`, extract `error` messages from JSON HTTP errors in `gemini-ui`, and wrap/clamp error banner text so the Dismiss button never gets pushed off-screen.

## [v0.4.5] - 2026-12-10

### Highlights

- **Faster UI & Smaller Binary**: Enabled Thin LTO and `codegen-units = 1` for release builds of `gemini-ui`, cutting `view()` frame assembly time by **~19%** (`269.5ms` to `218.9ms` across 400 passes) and shrinking the release binary by **~23%** (`40.7 MB` to `31.3 MB`) while preserving symbols for crash backtraces.
- **Redesigned Light-Theme Code Blocks & Horizontal Scrollbars**: Light theme code blocks now render on a soft light surface with dark text and Google-palette syntax highlighting instead of a dark box, matching official Gemini. Overflowing code blocks and wide tables now show a subtle, always-visible horizontal scrollbar thumb with cleaner padding and a header divider.
- **Smarter Streaming Auto-Scroll**: Scrolling up to read earlier parts of a live response no longer snaps you back to the bottom on every chunk. Auto-follow now pauses only on intentional upward scrolling, resists stray scroll-state resets during widget updates, and resumes when you return to the bottom or click the down-arrow button.

### Fixes & Polish

- **No More Missing Trailing Markdown on Stream Pauses**: Delayed structural Markdown deltas (80ms throttle) now flush cleanly when streaming pauses (such as while waiting on tool execution) without adding redraw overhead during normal streaming.
- **Semantic Status Colors on Custom/Omarchy Themes**: Status indicators (error, warning, success) now validate theme ANSI hue ranges and fall back to official Gemini status colors when a theme remaps hues unexpectedly (e.g., `lupine`), while preserving semantically aligned themes like Catppuccin, Nord, and Tokyo Night.
- **Sidebar Footer & Settings Modal Cleanup**: Prevented bottom sidebar status text from overlapping the Settings gear on narrow widths by prioritizing remote status, clipping the profile region, and ellipsizing long status/tool strings. Also removed duplicated theme mode text in the Settings modal.
- **Scheduled Actions Localization**: Fixed the active schedule action button displaying `"Paused"` / `"已暂停"` instead of `"Pause"` / `"暂停"` in English and Chinese.

## [v0.4.4] - 2026-12-10

### Fixes

- **Prevent Chat Scroll Jump to Top**: Stopped the chat viewport from resetting to the top when refreshing conversations, toggling banners or modals, or opening/closing the sidebar.

## [v0.4.3] - 2026-12-10

### Performance & Fixes

- **Faster Remote Tool & MCP Execution**: Parallelized pre-execution requests, extended cache TTLs, and enabled parallel batch execution for read-only tools in the MCP remote bridge.
- **Lower Latency Local Sessions**: Added local session mode and proactive remote-tool stream setup to cut cold-start delays on local PC tool runs.
- **Reduced Idle Stream Churn**: Prevented redundant idle stream refreshes triggered by post-turn sync hints in the daemon.

## [v0.4.2] - 2026-12-10

### Fixes

- **Resilient Chat Streaming & Early EOF Recovery**: Added a safe automatic retry when a chat stream hits an early EOF before the first frame, and automatic turn recovery without duplicate sends if the stream drops mid-response.
- **Explicit SSE Error Reporting**: Surfaced JSON parsing failures on SSE completion events in `gemini-ui` instead of silently ignoring them, alongside improved failure logging.

## [v0.4.1] - 2026-12-10

### Features & Fixes

- **Clipboard Image Paste (`Ctrl+V`)**: Paste images directly from the system clipboard into the chat composer.
- **Preserved Collapse/Expand State**: Kept expanded/collapsed sections (such as thinking blocks and tool outputs) intact across conversation refreshes.

## [v0.4.0] - 2026-12-09

### Highlights

- **Gemini 1.153.4 Compatibility & New Capabilities**: Updated `gemini-remote` for Gemini 1.153.4 compatibility (model display names, memory-saved indicators, and updated response blocks) and added batch conversation pinning and memory import management across the daemon, LocalAPI, and CLI.
- **Import Memories from External AI**: Added memory import workflows in Settings with copy/send support and import history management.
- **GIF Animation & Richer Response Cards**: Added one-click GIF animation for generated images, a Video/GIF format toggle on Video Studio, and upgraded response cards with model name, memory-saved badge, segment dividers, collapsed browser summaries, and a debug info modal.
- **Notebook & UX Enhancements**: Added notebook emoji icon picker, website URL and text source inputs, jump-to-chat from Canvas previews, and an offline reconnect pill in the sidebar, with full EN/KO/JA/ZH localization.
- **Linux Computer Use & Built-in Git MCP Improvements**: Added `systemd-inhibit` sleep prevention and pause/resume control hooks during Computer Use, plus `path` filtering and `<rev>:<path>` support in built-in `git_log` and `git_show`.
