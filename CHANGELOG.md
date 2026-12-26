# Changelog

All notable user-facing changes to `gemini-desktop-linux` (`gemini-ui` and `gemini-remote`) are documented in this file in English.

During release, `.github/workflows/release.yml` promotes `## [Unreleased]` to `## [vX.Y.Z] - YYYY-MM-DD` and publishes that section as the GitHub Release body (falling back to the git commit list if empty).

## [Unreleased]

<!-- Add user-facing changes in English under ### Highlights, ### Features, or ### Fixes & Polish. -->

### Fixes & Polish

- **Long Tasks Stay in Progress Until They Finish**: When a task on your PC ran for more than about 45 seconds, the app showed it as finished and removed the Stop button while Gemini and the command kept going. The answer now stays in progress until Gemini really finishes, asks you something, or is stopped, so you can press Stop at any time and the final answer appears when it is ready. Stopping it on your phone or on the web also ends it here and marks it as stopped. In temporary chats a long task can still look finished early.
- **Stop Also Ends Background Commands**: When Gemini moved a long command on your PC to the background, pressing Stop left it running until it finished by itself. Stop now ends it, along with everything it started, including servers started with `&` that keep running after the command itself returns (this part needs Linux 6.9 or newer). Programs that detach themselves, such as an editor Gemini opened for you, stay open. Local helpers that stop with the chat are handled the same way. It works the same when you press Stop on your phone or on the web, and it now takes effect right away there too: a command, script, or screen action that was still running used to keep going until it finished by itself, which could take minutes. Commands from earlier answers that finished normally, such as a dev server you asked for, and commands from other chats keep running.
- **Question Cards Survive Switching Chats**: If you switch to another chat or close the window while Gemini is still sending a question card, the card is now saved in the background so it is waiting when you come back. Pressing Stop or deleting the chat still cancels it.
- **Approve or Cancel Tool Actions Directly in Chat**: When Gemini pauses to ask for permission before running a tool, the card now has **Allow** and **Cancel** buttons, even in temporary chats or while a helper is still active. It shows Gemini's own description of the request when there is one. Otherwise it lists the activity in the current turn and suggests cancelling if you are not sure. Long command details can be scrolled or expanded in full instead of being cut off.
- **No More Web-Only Notice When Attaching Files**: Attaching a file to a chat no longer makes Gemini answer that files can only be read on the web. Raw `[file-tag: ...]` markers that Gemini includes when it creates a file are also removed from responses.

## [v0.10.1] - 2026-12-23


### Features

- **Pick from the @ List with the Keyboard**: When the `@` list is open, press Up or Down to move and Enter or Tab to insert the highlighted item. The list now scrolls, so every connected MCP server is in it; before, only the first seven items were shown. Each item also has its own icon, and long descriptions no longer push the label on the right out of the list.

### Fixes & Polish

- **Keep Typing After Closing the @ List**: Pressing Esc to close the list that opens when you type `@` no longer takes the cursor out of the message box.
- **Guided Learning and Canvas Stay On**: Guided Learning and Canvas now stay on for the whole chat instead of turning off after one message. Press the X on the chip to turn the tool off. It also turns off when you open another chat or switch to a task on your PC.

## [v0.10.0] - 2026-12-23

### Features

- **Question Cards**: When Gemini asks you something before it starts a task, the question appears as a card above the message box. Pick one or more options, type your own answer, or both, then press **Send answer**. Several questions are shown one at a time. The card is still there after you refresh the chat or restart the app, and stays in the conversation with your answer. By [@remsysc](https://github.com/remsysc) ([#29](https://github.com/KyongSik-Yoon/gemini-desktop-linux/pull/29)).
- **Native Text Selection in Chat and Canvas**: Drag across chat bubbles, thoughts, markdown responses, code blocks, tables, and canvas previews to select text and copy it with `Ctrl+C`. By [@remsysc](https://github.com/remsysc) ([#21](https://github.com/KyongSik-Yoon/gemini-desktop-linux/pull/21)).
- **Local Subagents**: In an agent task, Gemini can hand parts of the work to helpers that run side by side and use the files and commands on your computer. Each helper gets a card in the chat that shows live what it is doing and how it ended: done, stopped, or failed. Helpers that Gemini runs in the cloud get the same cards, and none of their chats fill up the sidebar. The cards are still there after you reopen the chat or restart your computer. Stop also stops the local helpers, and deleting a chat deletes their chats too. Temporary chats do not use local helpers, because a helper's chat is saved to your account. By [@remsysc](https://github.com/remsysc) ([#20](https://github.com/KyongSik-Yoon/gemini-desktop-linux/pull/20)).

<!-- Add user-facing changes in English under ### Highlights, ### Features, or ### Fixes & Polish. -->

### Fixes & Polish

- **Keep Typing After Pasting an Image**: Pasting an image with Ctrl+V no longer takes the cursor out of the message box.
- **No More Nudge When a Chat Reloads**: The thin loading line under the header pushed the page down by two pixels and let it snap back when it went away. The line now has its own reserved spot, so the text stays still. The results in the search window no longer move while a search runs, either.
- **Travel Plans No Longer Go Missing**: Gemini sometimes puts a whole trip plan in one big card, and the app showed nothing in its place. The plan now appears in the answer as a day-by-day list with times, places, notes and how to get to the next stop. Place names in trip answers open Google Maps. If a card is of a kind the app cannot show yet, the answer says so. Map addresses such as `map_content/0` no longer flash by while an answer is being written.
- **Next Steps at the End of an Answer**: Suggestions such as "Find dinner places nearby" are buttons again. They had turned into plain text stuck together on one line. Long meaningless `lmdx_content` addresses no longer show up in the middle of an answer while it is being written.
- **See What Gemini Is Doing, Step by Step**: While Gemini works, one line shows how long it has been working and what it is doing now. Click it to see every step; the steps stay with the answer afterwards. When Gemini has asked you something and is waiting, the chat now says "Waiting for your reply". Links such as `googleusercontent.com/action_card_content/...`, which stood for a card this app cannot show, are replaced by a short note. By [@remsysc](https://github.com/remsysc) ([#23](https://github.com/KyongSik-Yoon/gemini-desktop-linux/pull/23)).
- **Windows Stay Open When You Click Inside Them**: Clicking an empty spot inside the canvas preview, search, settings, or debug information window no longer closes it, and you can start a drag from an empty spot in the canvas to select text. Click outside the window or use its close button to close it.
- **Follow-Up Questions No Longer Get an Empty Answer**: When you asked a follow-up question in an agent task, Gemini sometimes thought for about 30 seconds and then answered nothing, and the work on your PC never started. A request that reaches your PC while the app is renewing its connection is now carried out on the new connection instead of being lost.
- **Stop Really Stops the Work on Your PC**: Pressing Stop now also ends the command Gemini is running on this PC. Before, that command kept running until it finished, and in a temporary chat Gemini even went on with the rest of the task.
- **Answers Show Up Without a Manual Refresh**: If you switched to another chat while Gemini was working on your PC and then came back, the chat could keep showing only your question until you pressed refresh. The answer now appears as soon as it is ready, and an answer that you stopped from another device is marked as stopped right away. By [@remsysc](https://github.com/remsysc) ([#30](https://github.com/KyongSik-Yoon/gemini-desktop-linux/pull/30)).
- **Tools Blocked by Google Are Labeled Correctly**: When Google's servers refuse a tool call before it reaches your PC, the tool list on that answer now says it was blocked. The label existed but never showed up. It is not shown for tools that did run, for answers you stopped, or for tasks sent while your PC was asleep or turned off. After `gemini-remote` restarts, older answers no longer carry the label.
- **Turning Off Remote Control Removes This PC From Your Devices**: Turning remote control off now really takes this PC off your account's device list. Before, the app said it was done, but the PC stayed on the list. `gemini-remote unregister` had the same problem.
- **File Edits From Gemini No Longer Hit the Wrong Place**: When Gemini works on your files, creating a file no longer silently replaces one that already exists, a replacement stays inside the lines Gemini named, and "replace all" replaces every match. Editing several places in one step used to report success without changing anything; it now works, and if any part cannot be applied, the file is left untouched and Gemini is told why.
- **Commands Run in the Folder Gemini Picks**: Commands from Gemini now start in the working folder it asked for instead of always starting in your first connected folder, and file paths such as `$HOME/notes.txt` are understood. Reading and editing files is still limited to your connected folders.
- **File Search Ignores Upper and Lower Case**: When Gemini searches inside your files, `hello` now also finds `Hello`, unless it asks for an exact match.
- **Checked Against Gemini 1.159.5.1849**: Compared with 1.159.4.1815, the new macOS release has the same service paths, feature modes, tool names, and Korean and English interface text, so nothing needed to be ported. ([#19](https://github.com/KyongSik-Yoon/gemini-desktop-linux/issues/19))

### Contributors

Thank you to [@remsysc](https://github.com/remsysc) for five pull requests in this release: [#20](https://github.com/KyongSik-Yoon/gemini-desktop-linux/pull/20), [#21](https://github.com/KyongSik-Yoon/gemini-desktop-linux/pull/21), [#23](https://github.com/KyongSik-Yoon/gemini-desktop-linux/pull/23), [#29](https://github.com/KyongSik-Yoon/gemini-desktop-linux/pull/29), [#30](https://github.com/KyongSik-Yoon/gemini-desktop-linux/pull/30).

## [v0.9.1] - 2026-12-21


### Features

- **Start in Task Mode**: A new switch under **Settings** opens the app and every new chat in Task mode. It is off by default, and opening an existing conversation still uses Chat mode. ([#17](https://github.com/KyongSik-Yoon/gemini-desktop-linux/issues/17))

### Fixes & Polish

- **Image, Video, and Memory Requests Stay in Chat**: Requests sent from the image, video, learning, Gem, and memory import screens are no longer sent to your computer as a task when the composer was left in Task mode.
- **Terms of Service Acceptance (`gemini-remote accept-tos`)**: Accounts that have not yet accepted updated Terms of Service for the macOS client surface (`ClientTypeMacOS = 21`) now see the structured `RobinStatus` error code (`1040`) and an actionable hint in `gemini-remote doctor`, and can accept the updated terms directly via `gemini-remote accept-tos`.

## [v0.9.0] - 2026-12-21


### Highlights

- **Chrome Control (Experimental)**: Gemini can now open web pages in your own Chrome, read them, fill in fields, and press buttons by name, in normal mode and in fast mode. It works in a background tab grouped as "Gemini", so you can keep using your mouse, keyboard, and other tabs, which it never touches. Turn it on under **Settings > Computer use**. It needs Node.js and the [Playwright Extension](https://chromewebstore.google.com/detail/playwright-extension/mmlmfjhmonkocbjadbfplnigmagldckm) in Chrome, plus the key that extension shows; the key is stored only on your computer. Once on, it does not ask again before opening a site, including ones you are signed in to, and page content is sent to Google. Stop, take control, blocking Chrome in the app list, and locking the screen all still stop it. It never fills in password, card, or verification code fields and leaves out what is already typed in them. Some pages only accept a real mouse; on Hyprland, if Chrome is hidden on another monitor, it is brought into view for a few seconds and put back. It does not turn on your desktop's accessibility features, so Chrome does not get slower.

### Fixes & Polish

- **Blocking Chrome Now Works Everywhere**: On systems where Chrome installs a second, hidden launcher, choosing Google Chrome under blocked or allowed apps had no effect. It now applies to the window and to opening it.

## [v0.8.1] - 2026-12-21


### Fixes & Polish

- **Button Names in Normal Mode**: Computer use outside fast mode now gets the names and positions of the buttons in the front window, including icon buttons with no text, and can click them by number. This never worked on systems without the `pyatspi` package; it now uses the same reader as plan mode (`python-gobject` and `at-spi2-core`). GTK apps share names out of the box, and Qt apps do when Gemini opens them. Apps like Chrome do not and are still operated from the screenshot.
- **Plan Mode No Longer Changes PC Settings**: In v0.8.0, plan mode turned on your desktop's accessibility features, which can make Chrome noticeably slower for as long as they stay on. It never does that now, and if v0.8.0 left them on, this version turns them off when it starts. If another program has turned them on, Settings > Computer use shows a warning. Instead, when Gemini opens a Qt app, it asks only that app to share its button names. If the app in front shares no names, plan mode hands the task over to regular fast mode, which looks and thinks before clicking.

## [v0.8.0] - 2026-12-21


### Features

- **Plan Mode for Fast Mode (Experimental)**: A new switch under fast mode, off by default. Gemini plans the whole task first, then finds buttons by their names and presses them in one go, so simple tasks finish in a few seconds instead of several round trips. It still moves the real mouse and asks before using each app as before. To read button names it turns on your desktop's accessibility features (and turns them off again when you switch it off, unless you had them on already); apps that were already open may need a restart before they share names. On screens without names it falls back to clicking by position with less thinking, so it can be less accurate there. Needs `python3` with GObject introspection for AT-SPI.

## [v0.7.1] - 2026-12-20


### Fixes & Polish

- **Faster Start in Fast Mode**: When fast mode is on, the shortcut box connects to Gemini Live while you type, so a task starts about half a second sooner. An unused connection sends nothing, costs nothing, and closes when you close the box or after 90 seconds.

## [v0.7.0] - 2026-12-20

### Highlights

- **Computer Use from Any Screen**: Press a shortcut, type what Gemini should do, and it gets to work without opening the app. While it works, a thin strip at the top of the screen shows what it is doing, with buttons to take control or stop; questions about using an app and the final answer appear there too, including for tasks started from your phone. Press the shortcut again to stop. It needs a Wayland desktop with layer-shell support, such as Hyprland or Sway; on GNOME and X11, `gemini-ui --ask` opens the main window instead.

### Features

- **Quick Settings in the Box**: Hover over the box and a button appears that opens fast mode, asking before each app, the model and thinking level for normal mode, and the shortcut itself.
- **Shortcut Setup**: On Hyprland the app sets the shortcut for you, tells you if another feature already uses it, and keeps it in its own file next to your configuration. A matching stop shortcut uses the same keys with `Esc`, and replaces another feature's shortcut only if you switch it on. On other desktops the app shows the command to bind.
- **Computer Use for Other AI Tools**: The `gemini_remote_run` MCP tool has a new `computer_use` option (`auto`, `fast`, or `normal`), so tools like Claude Code can hand over screen tasks and use fast mode when you have turned it on.
- **New Launch Options**: `gemini-ui --ask`, `--ask-settings`, `--ask-stop`, and `--settings`.

### Fixes & Polish

- **Fast Mode Uses the Computer**: Fast mode sometimes answered from its own head without opening the app you asked for. It is now sent back once to do the task on the screen first.
- **Sharper Icons at 1.5x Scaling**: Small icons no longer blur or lose a line on displays with fractional scaling.

<!-- Add user-facing changes in English under ### Highlights, ### Features, or ### Fixes & Polish. -->

## [v0.6.4] - 2026-12-19

### Features

- **Computer Use Finishes Sooner**: Gemini can now open an app and type into it in one step, in both normal and fast mode. Typing starts only once the opened app's window is in front, so text cannot land in another window. Fast mode also shows its answer as soon as it is written instead of waiting for an unused spoken reply to finish, and it must have looked at the latest screen before it can answer.

<!-- Add user-facing changes in English under ### Highlights, ### Features, or ### Fixes & Polish. -->

## [v0.6.3] - 2026-12-19


### Features

- **Fast Mode for Computer Use (Experimental)**: Turn it on under **Settings > Computer use** and add a Gemini API key, and `@Computer Use` requests sent from this app run on Google's real-time Live API instead of a Gemini chat. App permissions, blocked apps, stopping, and taking control work the same way. It is off by default, uses the credits or money on your API key, handles one request at a time without earlier messages, and does not appear in your Gemini chat list. With a free key, Google may use what is sent to improve its products.
- **Fast Mode Usage**: Settings show an estimate of what fast mode has used this month, with a button that opens Google's billing page, the only place that shows your remaining credits.

## [v0.6.2] - 2026-12-19


### Features

- **Faster Computer Use**: Gemini can now perform several actions you can already see the targets for, such as pressing a row of calculator buttons, in one step instead of one at a time. Each action still checks that the app under it is allowed, and the rest are skipped as soon as one is refused. Screenshots are also taken and sent in about a third of the time, and opening an app now waits for its window to appear. A short calculator task that took about two minutes finishes in under one.

### Fixes

- **Tool Definitions Use the Right Field Numbers**: Local tool parameters were registered with shifted field numbers, so longer definitions could make the server reject every tool call.

## [v0.6.1] - 2026-12-19


### Fixes

- **Gemini Can See the Screen During Computer Use**: Screenshots were uploaded with a label that made the server withhold the picture from the model, so Gemini guessed where to click and could ask for, or click in, the wrong app. It now receives the actual picture.
- **No Second Copy of an App After Taking Control**: If you took control while Gemini was opening an app, it was told that nothing had happened and opened the app again. It is now told to check the screen first.
- **Send Button No Longer Squashed**: With the **Computer use** chip and the device chip both shown, a narrower window squeezed the send button to a sliver or hid it. The chips now move to a second line instead.
- **Typing Continues After a Picked `@` Entry**: Picking an entry from the `@` list put the cursor before it, so the rest of your message landed in front of the mention. The cursor now goes to the end.

## [v0.6.0] - 2026-12-19


### Features

- **Computer Use You Turn On Yourself**: Pick **Computer use** from the `+` menu or type `@Computer Use` to let Gemini work with the apps on this PC. It is off until you enable it, and it asks before using each app: allow once, for this chat, always, or not at all. **Allow all apps** in Settings skips the questions. While Gemini is in control you can take over, hand back, or stop the task, and locking the screen stops it. On Hyprland, password managers, terminals, and this app itself are always off limits; other desktops do not report their windows, so computer use there needs **Allow all apps** and cannot block them. Google must also have made it available to your account; for now that means English only (`locale` set to `en-US` in `~/.config/gemini-remote/config.json`), and the app tells you when that is the reason.

### Fixes

- **Screen Tools Find the Desktop After Boot**: When `gemini-remote` started before the compositor (the usual order at boot) or outlived a compositor restart, its GUI control tools had no or stale `WAYLAND_DISPLAY` / `HYPRLAND_INSTANCE_SIGNATURE` values, so screenshots, window lists, and mouse input failed. They now read the current session values from the systemd user manager each time they run.
- **Correct Keyboard Input on Hyprland with Input Methods**: GUI control typed through `wtype`, whose keys came out wrong (for example `56789` became `1234`) when an input method such as kime was running, and still reported success. On Hyprland, single keys and shortcuts now go through the compositor, text is pasted and your clipboard is put back afterwards, and rejected keys are reported as errors. Short numbers and symbols (such as `12+34` in a calculator) are pressed key by key, since many such fields ignore pasted text. Typing needs `wl-clipboard`; holding a key down is not supported there.
- **Opening an App No Longer Stalls the Task**: GUI control waited until the opened app was closed before reporting back, so the task stopped there. It now continues right away, and the opened app stays open when the daemon restarts.

## [v0.5.2] - 2026-12-19


### Features

- **Gemini 1.159.4.1815 Compatibility & Retry for Failed Agent Tasks (#3)**: Updated `gemini-remote` to `AppVersion` `1.159.4.1815`. Failed background Agent tasks that the server marks as retryable now show a **Retry** (`다시 시도`) button in the `gemini-ui` Agent tasks panel, backed by the new `retry_run` action and `can_retry` run field. Failed tasks are also labeled in your language instead of the raw `failed` state.

## [v0.5.1] - 2026-12-16

### Fixes

- **Keep Remote Device Online Past 15 Minutes (#2)**: Shortened the periodic `RegisterDevice` heartbeat interval in `gemini-remote` from 30 minutes to 5 minutes so Gemini's device picker (which tracks `LastRegisteredTime`) keeps the Linux device online between turns. Also decoupled periodic re-registration from the 2-minute `ReportClientPresence` loop, prevented overlapping calls during initial startup backoff, emitted `register_sync` status events on periodic syncs, and added regression tests.

## [v0.5.0] - 2026-12-16

### Highlights

- **Gemini 1.156.8.1774 Compatibility & Gemini Agent (Monothread)**: Updated `gemini-remote` to `AppVersion` `1.156.8.1774` and ported the newly launched Gemini Agent continuous conversation (`GetMonothreadConversation`, `is_agent_direct_message` field #61) along with Vega background agent task/run APIs (`ListVegaTasks`, `GetVegaTask`, `ListVegaTaskRuns`, `GetVegaTaskRun`, `ApplyVegaTaskAction`).
- **Agent Tab in Desktop UI & CLI**: Added an **Agent** (`에이전트`) entry at the top of the `gemini-ui` sidebar to open and chat in the continuous Monothread conversation, with an expandable background Agent tasks panel (auto-enabled when the account's Vega facade is active) and a new `gemini-remote agent` CLI command.
- **Computer Use `request_take_control` Tool**: Added the 26th granular CUA tool (`request_take_control` from `desktop_computer_use_agent.json`) with Linux desktop notification (`notify-send`) and fresh screenshot handoff for sensitive user steps (passwords, 2FA, CAPTCHA, payments).

## [v0.4.7] - 2026-12-15

### Fixes

- **Stable Usage Limits Bucket Order**: Sort decoded usage limit buckets deterministically (`Current usage` before `Weekly limit`) in both `gemini-remote` and `gemini-ui` so clicking Refresh no longer swaps the first two items when upstream protobuf map entries arrive in varying order.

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
