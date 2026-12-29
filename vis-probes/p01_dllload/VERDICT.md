# VIS 探针 A1 · DLL 加载探针 — VERDICT

**日期**：2026-12-27（2026-12-28 修订：换官方 DLL + 净化复现）
**机器**：Windows x64（win-amd64），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4`（purego v0.10.2 间接依赖）
**SDL3**：`third_party/SDL3/SDL3.dll`，运行时报告版本 **3.4.18**
**DLL 来源**：官方发布包 `SDL3-3.4.18-win32-x64.zip`（GitHub libsdl-org/SDL release-3.4.18），
大小 2,848,256 字节，SHA-256 `2B4B128D8D510CC2D442693CF848C050D700D43DC667AFE9E5FD82B0570D667E`，
`.git-hash` 文件为 `829a65d769d935c4852f8159e964312c0957260a`。
随 DLL 一起放入 `third_party/SDL3/` 的还有该发布包自带的 `LICENSE.txt`、`README.md`、
`INSTALL.md`、`.git-hash`。

> 修订原因：2026-12-28 的净化复现发现，原先随包的 msys64 构建（4,033,450 字节，
> SHA-256 `7C856CC7…`）**导入 `libiconv-2.dll`**，而该 DLL 没有随包分发、系统目录里
> 也没有；本机之所以能跑，是 Strawberry/msys 的 gcc bin 在 PATH 上意外提供了它。
> 这同时是 A1 的“干净机器”风险与 C3（运行时依赖置于文件夹内）的缺口。
> 官方 3.4.18 的导入表只有系统 DLL（见下），已替换并重新验证。

## 探针问题（设计文档 §6.2 A1）

`CGO_ENABLED=0` 下 purego 能否加载 SDL3.dll 并弹出窗口。

## 判决线（运行前已定）

- 加载成功；
- 窗口正常弹出（640×360）。

## 状态：**PASS（本机 + 净化复现）**；真正的“干净机器”未做，按决定不再做

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p01_dllload.exe .\p01_dllload
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
cd bin
.\p01_dllload.exe              ← 常规运行（本机 PATH）
.\p01_dllload.exe -cleanroom   ← 净化复现：只复制 exe+SDL3.dll，PATH 只留 System32+Windows
```

构建产物经 `go version -m` 确认 `build CGO_ENABLED=0`。

## 结果（常规运行，2026-12-28 20:01:44）

```
=== VIS 探针 A1 · DLL 加载探针 ===
GOOS/GOARCH: windows/amd64
cgo 编译模式: go1.27.5 (运行时无法读 CGO_ENABLED，由构建命令断言)
探针开始: 2026-12-28T20:01:44+08:00
尝试加载: SDL3.dll
PASS: 加载 SDL3.dll 成功（5.798 ms）
SDL 运行时版本: 3.4.18
PASS: 窗口已创建并显示，像素尺寸 640x360
窗口将在 5s 后自动关闭（也可以点关闭按钮或按 Esc 提前结束）
=== 判定: PASS（DLL 加载 + 窗口弹出均成功；自动关闭）===
exit=0
```

## 净化复现（2026-12-28 20:01:38）

本机没有 Windows Sandbox（`WindowsSandbox.exe` 不存在）、没有 WSL 发行版、没有 Docker、
当前非管理员，无法真的开一台“无任何开发环境的机器”。改用 `-cleanroom`：
父进程把 exe 与 SDL3.dll 复制到临时目录（**只有这两个文件**），把子进程 PATH 设成
`C:\Windows\System32;C:\Windows`，其余环境只保留 SYSTEMROOT/TEMP/TMP/USERPROFILE/
LOCALAPPDATA/APPDATA，再启动子进程跑完整判决线。

```
=== VIS 探针 A1 · 净化复现（cleanroom）===
父进程: vis-probes\bin\p01_dllload.exe
净化目录: %TEMP%\vis-a1-cleanroom-438418342
净化目录内容: 只有 p01_dllload.exe 与 SDL3.dll（不随包 libiconv 等）
净化 PATH: C:\Windows\System32;C:\Windows
SDL3.dll: vis-probes\bin\SDL3.dll（2848256 bytes）
子进程将弹出 640x360 窗口并 5 秒后自动关闭。

PASS: 加载 SDL3.dll 成功（7.887 ms）
SDL 运行时版本: 3.4.18
PASS: 窗口已创建并显示，像素尺寸 640x360
=== 判定: PASS（DLL 加载 + 窗口弹出均成功；自动关闭）===

=== 净化复现判定: PASS（依赖闭包完整，无开发环境 PATH 也能加载并弹窗）===
```

汇总写入 `bin\a1_cleanroom.txt`：
`cleanroom=true dll=SDL3.dll size=2848256 childExit=<nil>`。

### 净化复现对照（2026-12-28，同一 `-cleanroom` 方法）

| SDL3.dll | 大小 | 导入表里的非系统 DLL | 净化复现 |
|---|---|---|---|
| msys64 构建（旧） | 4,033,450 | **libiconv-2.dll** | **FAIL**（`The specified module could not be found`） |
| 同上 + 手动补 `libiconv-2.dll` | — | — | PASS（45.5 ms） |
| 官方 3.4.18（现用） | 2,848,256 | 无 | **PASS**（7.9 ms） |

官方 3.4.18 的导入表：`SETUPAPI / WINMM / IMM32 / VERSION / KERNEL32 / USER32 / GDI32 /
ADVAPI32 / SHELL32 / ole32 / OLEAUT32`，全部是系统 DLL；旧 msys 构建额外导入
`libiconv-2.dll` 与 `api-ms-win-crt-*`。

## 判定

**PASS**。零 cgo 构建下 purego 加载随包 SDL3.dll 成功，窗口创建并显示，退出码 0。
净化复现通过，说明依赖闭包完整、不依赖本机开发环境 PATH。

## 边界与未验证

- **没有真正的干净机器**：按 2026-12-28 决定不做；`-cleanroom` 只能证明“依赖闭包
  完整”，不能替代第二台无开发环境的机器（例如没装 VC++ 运行库、没装字体、不同
  显卡驱动的机器）。
- 净化复现只清 PATH，不清注册表/AppData/用户目录（零写入由 F1 探针覆盖）；
- 只验了加载与弹窗（A1 判决线），未验 GL 上下文（B1）、暴露回调（A2）等；
- 换 DLL 后 B1（GL 3.3 core）、D1（批渲染）已在净化 PATH 下复跑并 PASS；A2/A4 的
  旧目视结论基于 msys 构建，A4 的新一轮目视（见 `p06_ime/VERDICT.md`）用官方 DLL；
  A2 的目视结论未用新 DLL 重跑（结论是现象定性，不依赖 DLL 来源）；
- 人工目视确认窗口弹出（640×360 标题为探针名）待补一条目击记录；程序侧已确认
  `SDL_ShowWindow` 成功并读回像素尺寸。

## 实现备注

- `-cleanroom` 的父进程把子进程输出原样转发，并检查输出里同时出现
  `PASS: 窗口已创建并显示` 与退出码 0；
- 子进程用 `-dll SDL3.dll` 相对路径加载（当前目录=净化目录），不传绝对路径，
  避免把父进程所在目录带进加载链；
- 子进程的 PATH 里没有任何编译器/msys 目录，也没有 `third_party` 之外的内容。
