# VIS 探针 B1 · OpenGL 上下文探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4` + `github.com/ebitengine/purego v0.10.2`
**SDL3**：`third_party/SDL3/SDL3.dll`（3.4.18）
**显卡**：AMD Radeon(TM) Graphics，驱动 `25.10.32.04.251216`

## 探针问题（设计文档 §6.3 B1）

purego 调 `SDL_GL_CreateContext` 能否取得 core 3.3；go-gl/gl 运行时加载与 SDL3 context 共存。

## 判决线（运行前已定）

- `glGetString(GL_VERSION)` 返回 3.3 core profile。

## 实现前的一次关键实测

设计文档 §4.2 写“OpenGL core 3.3 + go-gl/gl（运行时加载，零 cgo）”，但实际拉到的
`github.com/go-gl/gl v0.0.0-20260331235117-4566fea9a276` 的 `v3.3-core/gl` 包含
`import "C"`（`procaddr.go` / `conversions.go` / `debug.go`），在 `CGO_ENABLED=0` 下
直接报 `build constraints exclude all Go files`。⇒ **go-gl/gl 当前不可用于零 cgo 构建**，
与宪法 C1 冲突。本探针因此不走 go-gl/gl，而走设计文档 §4.2 的兜底路径：
`SDL_GL_GetProcAddress` + `purego.RegisterFunc` 运行时绑定 GL 入口（本探针只绑了
`glGetString` / `glGetIntegerv` / `glClearColor` / `glClear` / `glViewport` 五个入口）。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p02_glcontext.exe .\p02_glcontext
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
cd bin
.\p02_glcontext.exe
```

`go version -m` 确认 `build CGO_ENABLED=0`。

## 结果

```
=== VIS 探针 B1 · GL 上下文探针 ===
GOOS/GOARCH: windows/amd64, Go: go1.27.5
SDL 运行时版本: 3.4.18
PASS: SDL_GL_CreateContext 成功
PASS: purego 运行时绑定 GL 入口成功
GL_VERSION  : 3.3.0 Core Profile Context 25.10.32.04.251216
GL_RENDERER : AMD Radeon(TM) Graphics
GL_VENDOR   : ATI Technologies Inc.
GLSL        : 4.60
GL major=3 minor=3 profileMask=0x1 (core=true)
PASS: 判决线满足（3.3 core profile）
PASS: glClear + SDL_GL_SwapWindow 成功；窗口将显示 5s 后自动关闭
=== 判定: PASS ===
exit=0
```

## 判定

**PASS**（判决线满足）。`SDL_GL_CreateContext` 在 purego 绑定下取得 3.3 core context，
`glGetString(GL_VERSION)` 返回 `3.3.0 Core Profile Context ...`，`GL_CONTEXT_PROFILE_MASK`
读回 `0x1`（core bit）。

## 附带发现（需回写设计文档）

1. **go-gl/gl 不是零 cgo**：`v3.3-core/gl` 依赖 cgo，`CGO_ENABLED=0` 下不可编译。
   设计文档 §4.2 “go-gl/gl（运行时加载，零 cgo）”与 §4.1 分层图需更正为
   “SDL_GL_GetProcAddress + purego 自绑 GL 入口（零 cgo）”，或明确 go-gl/gl 已被
   宪法 C1 否决（与 Fyne/cimgui 同类）。
2. **SDL_GL_SetAttribute 必须在 SDL_Init(VIDEO) 之后、CreateWindow 之前**：
   先设属性会报 `Video subsystem has not been initialized`（本次首跑即踩到）。
3. 运行时驱动只给 `3.3.0 Core` 上下文，但 `GLSL` 报 `4.60`——版本字符串按驱动/上下文
   不同而不同，判定以 `GL_VERSION` + `GL_CONTEXT_PROFILE_MASK` 为准，不单看 GLSL。

## 边界

- 只验了 GL context 创建与五个 GL 入口的运行时绑定，未验 go-gl/gl（因其不可零 cgo 构建）。
- 未验 SwapInterval / 帧计时（B2）、未验窗口暴露回调（A2）。
- 本机带 AMD 显卡；未在无独显/软件渲染机器上复跑。
