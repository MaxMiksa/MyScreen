# 开发与构建

## 工程结构与环境

```text
React/TypeScript (frontend/) → Wails 桥 → Go 宿主 / dispatcher (根目录 *.go)
                                           ├─ internal/win32：DDC/CI、WMI、Gamma、前台会话、颜色恢复
                                           ├─ internal/audio：CoreAudio COM
                                           ├─ internal/desktop：滚轮/快捷键钩子、遮罩、反馈、原生浮层
                                           ├─ internal/domain：设置、场景、计划、日出日落、联动与补光规则
                                           └─ internal/startup：唯一 HKCU 登录自启项
```

- `scripts/`：构建、开发、部署与诊断脚本；`calibrations/`：个人设备校准；`build/`：可重建产物与诊断（非源码）。
- 正式构建将 `frontend/dist` 嵌入 exe，无生产 Node/Vite 或业务 HTTP 服务。
- 本机工具链：Go 1.27.3（`D:/Apps/go/bin/go.exe`）、Wails 3.1.0、Node 24.11.1、pnpm 12.16.1（`D:/Apps/pnpm/12.16.1/pnpm.exe`），共享依赖存储 `D:/.pnpm-store` 与共享缓存 `D:/.pnpm-cache`。

## 常用命令

```powershell
# 正式构建（快速 / 含全检 / 同时打不可变包）
./scripts/build.ps1
./scripts/build.ps1 -Check
./scripts/build.ps1 -Check -Package

# 无损热切换部署（内置：排空旧核心、恢复目标/计划、核对自启、同步 Start11 磁贴、清理旧包与旧诊断）
./scripts/Update-NativeGo.ps1 -Executable <build\packages\...\MyScreen.exe>

# 开发预览（独立 mock，不写硬件、不改自启）
./scripts/Dev.ps1

# 公开发布便携包（需先执行 build.ps1 -Check）
./scripts/Package-Portable.ps1 -Version v3.x.y

# 内存测量（五轮开关 / 单帧只读）
./scripts/Measure-NativeMemory.ps1 -Label <唯一标签>
./scripts/Measure-OwnedProcessMemory.ps1 -OwnerId <PID>
```

- 正式 exe 参数：无参打开面板；`--background` 仅托盘；唯一自启命令为 `MyScreen.exe --mode native --hardware --production --background`。
- 若正在运行 `build/MyScreen.exe`，须先正常退出再构建；从 `build/packages/` 运行的独立包不受影响。
- 更新 `frontend/public/favicon.svg` 后运行 `D:/Apps/python/python.exe scripts/export-icons.py` 派生 ICO；构建时 `Set-ExecutableIcon.ps1` 自动写入 exe 图标资源。

## 验证与部署分层

- **开发期快验**：改动后仅运行受影响侧的定向检查（前端 `pnpm --dir frontend run lint`/`build` 或对应 `go test ./internal/...`、`node scripts/Test-*.mjs`），不做无谓全量重跑。
- **阶段收尾全检与部署**：完成阶段后执行 `./scripts/build.ps1 -Check -Package`（冻结安装、前端 lint/构建、Go test/vet、PE `.data` 校验），再通过 `./scripts/Update-NativeGo.ps1` 部署新包（自动同步 Start11 磁贴图标、保留最近 5 包及最近 5 组诊断）。
- **文档维护**：仅当产品行为或工程约束变化时更新文档，禁止写入历史流水账或一次性验收日志。

## 安全、硬件与并发边界

- **桥与 IPC**：Wails 前端仅允许 `http://wails.localhost` 同源消息并经 `Backend.Request` 动作白名单分发，生产 CSP 仅放行 `uapis.cn` / `api.open-meteo.com` / `geocoding-api.open-meteo.com` 且禁止 frame；本地命名管道仅限当前用户同物理控制台会话客户端。
- **线程与串行化**：`dispatcher` 串行处理请求，仅合并同一控件相邻同方向调节；每个 `win32.Worker`、音频 MTA 线程与桌面消息线程固定 OS 线程，退出前必须排空在途调用。超时只释放调用方，不取消在途硬件/COM 调用。
- **低级钩子**：滚轮与窗口快捷键钩子回调只做有界判断与入队，严禁在回调内做硬件/音量/绘制操作；含 `Win`/`Alt` 快捷键拦截时发送无映射键抑制开始菜单。关闭或退出前先卸载钩子。
- **硬件与颜色安全**：每次亮度/Gamma 写入前校验物理控制台会话与稳定 PnP 身份；Gamma 读回校验、颜色 journal 持久化、拒绝 HDR/复制目标、发现外部新颜色即停写；补光仅作用于已校准非主屏内屏并在恢复/失败/退出前先撤回。
- **配置与自启**：`domain.Store` 原子替换留 `.bak`、校验 `Revision`；读取/迁移/初始化失败不得改写自启；`startup` 操作前快照并逐项读回，失败逆序回滚。

## Go 内存 Overlay 维护

Go 1.27.3 标准库 `crypto/internal/fips140/drbg` 存在 32 MiB 静态可写熵缓冲，会直接计入 Windows Private Bytes（[Go issue 81956](https://github.com/golang/go/issues/81956)）。`scripts/New-GoMemoryOverlay.ps1` 在 `build/go-memory-overlay/` 生成按需分配补丁；`build.ps1` 自动应用并校验 PE `.data` 段 `< 8 MiB`。升级 Go 工具链时若精确匹配失败，须先确认上游是否已修复再决定移除或适配 overlay，禁止静默跳过。

## 前端资源与按需生命周期

- **面板与浮层**：窗口在 React 提交首屏或错误页发出 `ui-ready` 后再亮出（约 2 秒兜底），关闭即销毁 WebView2；设置编辑器在首次展开时懒加载，收拢归零后卸载内容区但保留外框、草稿与 20 步历史。
- **图形与动效**：单机器舞台常态仅保留当前背景纹理、灰度遮罩与飞絮补片图集，切换支持中断并用 GPU FBO 衔接（中断瞬时最多 3 张场景纹理）；天空（Three.js/pmndrs）与雨景（three.quarks，DPR 1 / 30 fps）均按开关懒加载，停用/隐藏/关闭即销毁画布与 WebGL 上下文。
- **天气与日出日落**：`weather.ts` 单一所有者负责天气请求（10 秒超时、64 KiB 上限、禁凭据/跳转），隐藏取消请求、卸载清计时器；日出日落由 `internal/domain/solar.go` 本地计算并缓存五天，前端仅在渐变页按需查询只读 `solar-times`。
