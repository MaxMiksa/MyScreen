# Project rules

Windows display controller: brightness/color, scenes, schedules, focus, edge scrolling. Go/Wails 3, React/TypeScript, WebView2. One workspace, main only.

Docs: README.md (default English), README.zh-CN.md; docs/{PRODUCT,DEVELOPMENT,STATUS}.md.

- Reply concisely in Chinese. Update docs before/after; keep current guidance only and this file under 500 tokens. After each completed stage: minimal checks, deploy production, commit and push. Recycle obsolete/merged worktrees; keep five newest packages and protect running/startup paths.
- On each production deployment, pin or update MyScreen in the Start11 Start menu (TargetPath and IconLocation=<exe>,0, plus shell icon refresh). Verify one pin opens the panel from the current release EXE (no arguments); replace stale MyScreen/MonitorsFocus pins only. Leave startup and unrelated pins alone. Then relaunch `build\MyScreen.exe` onto the user's real desktop via the `real-desktop-launch` skill.
- Go at root and internal/{win32,audio,desktop,domain,startup}; UI in frontend/. Build via scripts/build.ps1; build/ holds outputs and the active package. No legacy stack or separate lab.
- Substantial UI changes need approved visuals; reuse components. Segmented controls slide their active indicator. 16:9 at launch/resize: four original full-page images without baked text/UI; material glass without backdrop blur; round scene capsule morphs into wide glass settings overlay. Five compact bottom tabs (Now first), undo/redo at right, autosave, no top chrome/collapse arrow. Bundle Noto Sans/SC. Arrows/WASD navigate; Esc collapses then closes to tray. Test proportionately, recycle obsolete files; preserve live settings, calibration, shared caches.
- Validate bridge origins/actions; no general execution or production Node/business HTTP backend.
- Serialize hardware; timeout is not cancellation. Drain before release and report errors. Write/restore only identified physical-console devices; RDP capture isolation remains unverified.
- Gamma: preserve verified originals and newer external colors; reject HDR/uncertain identity. Compensation only for calibrated internal panels; separate normal/backlight targets and pair curves. Withdraw compensation before color restore/failure/exit. Never default personal calibration.
- Revision conflicts preserve drafts. Back up migrations; failed read/migration/init must not change startup.
- Disable/exit unhooks input; callbacks do no hardware work. Reuse lazy modifier feedback. Missing app audio uses throttled tray notices, never fabricated 0%. Ordinary edges use native OSD; brightness reports the internal panel.
- Unique startup: MyScreen.exe --mode native --hardware --production --background. Exit retains latest normal brightness and restores color.
- docs/STATUS.md: feature status, future work (requires explicit user authorization), and only user-confirmed permanent exclusions. Keep three sections concise; no progress log. Tool paths and Go memory-overlay maintenance: docs/DEVELOPMENT.md.
