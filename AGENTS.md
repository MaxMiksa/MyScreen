# Project Rules

Windows display controller (brightness/color, scenes, schedules, focus, edge scrolling). Go/Wails 3, React/TypeScript, WebView2. One workspace, `main` only.

Docs: `README.md` (English), `README.zh-CN.md`, `docs/{PRODUCT,DEVELOPMENT,STATUS}.md`. Keep docs current-state only—no changelogs or one-off verification logs. Update docs only when product behavior or engineering constraints actually change.

## Architecture & Workflow
- Go at root and `internal/{win32,audio,desktop,domain,startup}`; UI in `frontend/`; scripts in `scripts/`. No legacy stack or separate lab.
- **Tiered verification**: during development, run targeted checks for touched areas only; run full `scripts/build.ps1 -Check -Package` at stage closeout before deploying via `scripts/Update-NativeGo.ps1` (which handles live switch, Start11 pin sync, and retention).
- Preserve live user settings, `calibrations/`, active running/startup packages, and shared caches (`D:/.pnpm-store`, `D:/.pnpm-cache`).

## Engineering Redlines
- **Bridge & runtime**: validate Wails bridge origins and action allowlist; no general shell/fs execution or production Node/business HTTP backend.
- **Hardware & concurrency**: serialize hardware calls; timeout is not cancellation; drain before release and report errors. Write/restore only identified physical-console devices (RDP capture isolation unverified).
- **Gamma & compensation**: preserve verified originals and newer external colors; reject HDR/uncertain identity. Warm-color backlight compensation applies only to calibrated non-primary internal panels, keeping normal vs. backlight targets separate; withdraw compensation before color restore/failure/exit. Never default personal calibration.
- **Config & startup**: revision conflicts preserve drafts; back up migrations; failed read/migration/init must never alter startup. Unique startup: `MyScreen.exe --mode native --hardware --production --background`. Exit retains latest normal brightness and restores color.
- **Input & audio**: disable/exit unhooks input; hook callbacks do no hardware work. Missing app audio uses throttled tray notices, never fabricated `0%`. Ordinary edges use native OSD.
- **UI**: follow `docs/PRODUCT.md` for layout, visual tokens, keyboard/Esc rules, and on-demand rendering lifecycles; reuse existing components and `index.css` tokens.
- **Status tracking**: `docs/STATUS.md` keeps three concise sections (current module status, future work requiring explicit user authorization, and user-confirmed permanent exclusions).
