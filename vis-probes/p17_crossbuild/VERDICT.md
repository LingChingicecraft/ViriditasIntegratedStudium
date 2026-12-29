# VIS 探针 F2 · 交叉编译握手探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5
**依赖**：go-sdl3 v0.1.4、purego v0.10.2、go-glyph v1.31.0、fsnotify v1.10.1、
gopher-lua v1.1.2（经 `p17_crossbuild/seam` 夹具整条链引入）
**日志**：`vis-probes/bin/f2_crossbuild.txt`、`vis-probes/bin/f2_summary.txt`

## 探针问题（设计文档 §6.7 F2 / 宪法 C1、C5）

- `GOOS=linux/darwin go build` 两分钟出活，确认平台接缝无 Win32 泄漏；
- 构建链仅依赖 Go 本体（`CGO_ENABLED=0`）。

## 判决线（预先写定；设计文档给了“两分钟出活”）

- 五个目标（windows/amd64、linux/amd64、linux/arm64、darwin/amd64、darwin/arm64）
  全部在 `CGO_ENABLED=0` 下构建成功；
- **冷缓存**（全新 GOCACHE）下五个目标的总构建时间 < 120 秒；
- 非 Windows 目标（linux/darwin）的依赖图中不出现任何
  `golang.org/x/sys/windows` 或 Win32 绑定包（无 Win32 泄漏）；
- 探针自身（含 seam 夹具）也能被交叉编译。

> “两分钟出活”是设计文档给的字面判决线；上列冷缓存总时间 < 120s 是本探针按
> “五个目标都要出活”做的保守解释（单目标更是远低于 120s）。判据在跑之前写定。

## 状态：**PASS**（五目标全部构建；冷缓存总 93.97s < 120s；非 Windows 依赖图 0 泄漏）

## 实现

- `p17_crossbuild/seam` 夹具：一个**平台无关**的包，import 了 VIS 计划使用的整条依赖
  图（go-sdl3、purego、go-glyph、fsnotify、gopher-lua），不含任何 Windows 专用
  import；探针 import 它，因此交叉编译测的是真实依赖链，不是空 main；
- 每个目标用 `exec.Command(go, "build", "-trimpath", "-ldflags", "-s -w", "-o", out,
  "./p17_crossbuild")`，环境里 `CGO_ENABLED=0`、`GOOS`/`GOARCH` 逐目标设置，
  `GOCACHE` 指向本探针新建的临时目录（**冷缓存**）；
- 构建后 `go list -deps` 检查非 Windows 目标依赖图里有没有
  `golang.org/x/sys/windows`、`win32`、`syscall/js` 之类；
- 产物写到 `os.MkdirTemp`，运行结束删除；不污染仓库。

## 实测结果（2026-12-28 19:19:29）

```
=== VIS 探针 F2 · 交叉编译握手探针 ===
GOOS/GOARCH: windows/amd64, Go: go1.27.5
seam 夹具依赖: [go-sdl3 go-glyph fsnotify gopher-lua purego]（Probe()=5）

--- 1. 五目标交叉编译（CGO_ENABLED=0，冷 GOCACHE）---
  windows  amd64   21.85s  OK   （2827264 bytes）
  linux    amd64   18.99s  OK   （2670855 bytes）
  linux    arm64   16.92s  OK   （2621703 bytes）
  darwin   amd64   18.67s  OK   （2655232 bytes）
  darwin   arm64   17.54s  OK   （2627458 bytes）
总构建时间: 93.97s（阈值 < 120s）

--- 2. 非 Windows 目标的依赖图（无 Win32 泄漏）---
  linux/amd64: 依赖 124 个，Win32/JS 泄漏 0 个
  linux/arm64: 依赖 123 个，Win32/JS 泄漏 0 个
  darwin/amd64: 依赖 122 个，Win32/JS 泄漏 0 个
  darwin/arm64: 依赖 121 个，Win32/JS 泄漏 0 个

=== 判定 ===
五目标全部构建成功: true
冷缓存总构建时间 < 120s: true（实际 93.97s）
非 Windows 依赖图无 Win32 泄漏: true
PASS：交叉编译握手成立
```

（同一探针更早一次运行的冷缓存总时间是 76.18s；本次 93.97s 是更高的一次。
两者都 < 120s。热缓存下五目标合计约 10s。）

## 结论

1. **五目标交叉编译成立**：windows/amd64、linux/amd64、linux/arm64、darwin/amd64、
   darwin/arm64 全部在 `CGO_ENABLED=0` 下构建成功；
2. **两分钟线**：冷缓存（全新 GOCACHE）五目标合计 **93.97s**（另一次 76.18s），
   < 120s；热缓存约 10s；
3. **无 Win32 泄漏**：非 Windows 目标的依赖图 121~124 个包，含
   `golang.org/x/sys/windows` / `win32` / `syscall/js` 的为 **0**；
4. **seam 夹具成立**：整条 VIS 依赖链（含 go-sdl3、go-glyph、fsnotify、gopher-lua）
   都是平台无关的，能被交叉编译；平台专用代码只应出现在 `platform_win/` 里，
   这条接缝现在有可复现的检查。

## 边界与未验证

- 只验证**构建**，未在 Linux/macOS 上**运行**产物（本机没有 WSL 发行版、没有
  macOS）；“能编译”不等于“能跑”；
- 未测 Linux 下 SDL3 动态库 / 系统库的运行时依赖（交叉编译只产出 exe，不含 .so）；
- 未测 `GOOS=freebsd`、`GOOS=android` 等目标；
- 冷缓存时间受机器负载影响（76.18s ~ 93.97s），阈值 120s 有余量但不算宽；
- 依赖图检查是字符串匹配（`/windows`、`win32`、`syscall/js`），可能漏掉换了包名
  的 Win32 绑定；
- 探针本身在 Windows 上运行 `go`，未验证在 Linux/macOS 主机上的交叉编译。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p17_crossbuild.exe .\p17_crossbuild
cd bin
.\p17_crossbuild.exe
```

输出写入 `bin\f2_crossbuild.txt`；汇总写入 exe 同目录 `f2_summary.txt`。
退出码：任一目标构建失败 / 总时间 ≥ 120s / 有 Win32 泄漏 → 1；否则 0。

## 实现备注

- 冷缓存：`os.MkdirTemp("", "vis-f2-gocache-*")`，每个目标都用同一个新建缓存目录
  （先 windows 目标热身，后四个目标吃冷缓存 + 部分共享）；这比“每目标各自全新缓存”
  更接近 CI 里“换一台机器跑一遍”的实际；
- 目标列表写死在 `targets`；要加目标只改这一处；
- `go list -deps` 在非 Windows 目标下运行，因此列出的是该 GOOS/GOARCH 的真实依赖图。
