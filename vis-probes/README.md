# VIS 探针索引

探针是独立程序（设计文档 §6.0）：每个探针 = 一个独立文件夹 + 一个 `main.go` + 一份 `VERDICT.md`，有自己的依赖表，不 import VIS，也不被 VIS import。

## 目录

```
vis-probes/
├── go.mod                  ← 独立依赖表，与 VIS 零共享
├── third_party/SDL3/       ← 随探针分发的 SDL3.dll（官方 3.4.18，含 LICENSE/README/INSTALL）
├── third_party/SDL3_ttf/   ← 随探针分发的 SDL3_ttf.dll（3.2.2，A4 画中文用）
├── p01_dllload/
│   ├── main.go             ← 探针 A1：DLL 加载 + 弹窗
│   └── VERDICT.md
├── p02_glcontext/
│   ├── main.go             ← 探针 B1：GL 上下文 + 运行时 GL 绑定
│   └── VERDICT.md
├── p03_drag/
│   ├── main.go             ← 探针 A2：五组拖拽对照（需人手拖拽）
│   └── VERDICT.md
├── p04_dynamicdrag/
│   ├── main.go             ← 探针 A2b：动态拖拽（复刻 LuaWAG）
│   ├── messagehook_windows.go / messagehook_other.go
│   └── VERDICT.md
├── p05_winsize/
│   ├── main.go             ← 探针 A3：窗口尺寸语义（三源/同步性/合并成本）
│   ├── win32_windows.go / win32_other.go
│   └── VERDICT.md
├── p06_ime/
│   ├── main.go             ← 探针 A4：IME 合成（需人手用输入法；含窗口绘制）
│   ├── imehook_windows.go / imehook_other.go
│   └── VERDICT.md
├── p07_filedialog/
│   ├── main.go             ← 探针 A5：原生文件对话框（全自动确认）
│   ├── auto_windows.go / auto_other.go
│   └── VERDICT.md
├── p08_coordchain/
│   ├── main.go             ← 探针 A6：坐标链（纯算术 400 组 + GL 读回）
│   ├── win32_windows.go / win32_other.go
│   └── VERDICT.md
├── p09_frametiming/
│   ├── main.go             ← 探针 B2：帧计时（SwapInterval + 待机 CPU）
│   ├── cpu_windows.go / cpu_other.go
│   ├── winfocus_windows.go / winfocus_other.go
│   └── VERDICT.md
├── p10_goglyph/
│   ├── main.go             ← 探针 C1：go-glyph 验收（纯 Go，无窗口）
│   └── VERDICT.md
├── p11_mixedtext/
│   ├── main.go             ← 探针 C2：中英混排（纯 Go，无窗口）
│   └── VERDICT.md
├── p12_batchrender/
│   ├── main.go             ← 探针 D1：最小批渲染（1000 glyph / 1 atlas / 1 batch）
│   └── VERDICT.md
├── p13_virtualviewport/
│   ├── main.go             ← 探针 D2：虚拟化视口（10 万行、三条死刑线）
│   └── VERDICT.md
├── p14_fsnotify/
│   ├── main.go             ← 探针 E1：fsnotify 洪水（事件速率/防抖/10 万条目）
│   └── VERDICT.md
├── p15_gopherlua/
│   ├── main.go             ← 探针 E2：GopherLua 沙箱（panic/逃逸/隔次调用）
│   └── VERDICT.md
├── p16_zerowrite/
│   ├── main.go             ← 探针 F1：零写入（注册表重定向 + 文件 trap）
│   └── VERDICT.md
├── p17_crossbuild/
│   ├── main.go             ← 探针 F2：交叉编译握手（五目标 + 无 Win32 泄漏）
│   ├── seam/seam.go        ← 平台无关依赖夹具（go-sdl3/go-glyph/fsnotify/gopher-lua）
│   └── VERDICT.md
├── p18_multiwindow/
│   ├── main.go             ← 探针 G1：多窗口（两个 SDL 窗口 + 两个 GL context）
│   ├── win32_windows.go / win32_other.go
│   └── VERDICT.md
├── p19_win32control/
│   ├── main.go             ← 探针 G1b：纯 Win32 双窗口对照（无 SDL/GL）
│   ├── win32_windows.go / win32_other.go
│   └── VERDICT.md
├── p20_embeddedterm/
│   ├── main.go             ← 探针 G2：内嵌终端（cvt + go-pty + ConPTY）
│   ├── shells_windows.go / shells_other.go
│   └── VERDICT.md
└── bin/                    ← 构建产物（不入库）
```

## 探针列表

| 编号 | 目录 | 回答什么问题 | 判决 |
|---|---|---|---|
| A1 | `p01_dllload` | `CGO_ENABLED=0` 下 purego 能否加载 SDL3.dll 并弹窗 | PASS（本机 + `-cleanroom` 净化复现；官方 SDL3 3.4.18；真正干净机器不做），见 [VERDICT.md](p01_dllload/VERDICT.md) |
| B1 | `p02_glcontext` | purego 调 `SDL_GL_CreateContext` 能否取得 core 3.3；GL 运行时加载与 SDL3 context 共存 | PASS（go-gl/gl 不可零 cgo 构建，改走 `SDL_GL_GetProcAddress` + purego 自绑），见 [VERDICT.md](p02_glcontext/VERDICT.md) |
| A2 | `p03_drag` | 五组拖拽对照；与 C++ 侧日记统计互证 | 目视完成：组1/2/3 符合；组4 按 2026-12-29 新判决线（画面不更新）符合；数值项降级为非判据，见 [VERDICT.md](p03_drag/VERDICT.md) |
| A2b | `p04_dynamicdrag` | 按 LuaWAG C++ 引擎写法复刻动态拖拽，看 Go 能否复现 | PASS（人工观测正常；自动模拟补跑 191 帧），见 [VERDICT.md](p04_dynamicdrag/VERDICT.md) |
| A3 | `p05_winsize` | SetWindowSize 请求语义、三源交叉验证、SyncWindow 代价、合并纪律 | PASS（三源一致；同步噪声级；连续 3 次 ≈3× 单次），见 [VERDICT.md](p05_winsize/VERDICT.md) |
| A4 | `p06_ime` | IME 合成事件完整性、候选框定位、提交 | PASS（微软拼音：合成/提交 + 候选框跟随目视通过；搜狗 TSF 只送 RESULTSTR），见 [VERDICT.md](p06_ime/VERDICT.md) |
| A5 | `p07_filedialog` | SDL3 原生文件对话框在 Go 绑定下的可用性 | PASS（自动确认；取回路径与目标一致；`-manual` 可人手），见 [VERDICT.md](p07_filedialog/VERDICT.md) |
| A6 | `p08_coordchain` | 坐标链：y 翻转、DPI 缩放、400/400 网格、GL 读回 | PASS（400/400 + 40/40 + 9/9；`-arithmetic-only` 可进 CI），见 [VERDICT.md](p08_coordchain/VERDICT.md) |
| B2 | `p09_frametiming` | SwapInterval 行为；呼吸循环待机 CPU；vsync 帧时间 | 部分通过（保留记录，不作 P1 门槛；SwapInterval/待机 CPU PASS；vsync 均值 60 Hz 但 stddev 1.8~4.3 ms 超 2 ms 阈值），见 [VERDICT.md](p09_frametiming/VERDICT.md) |
| C1 | `p10_goglyph` | go-glyph 验收：CJK shaping、atlas、editing API、API 稳定度 | PASS（四项全过；go-glyph v1.31.0，`CGO_ENABLED=0`），见 [VERDICT.md](p10_goglyph/VERDICT.md) |
| C2 | `p11_mixedtext` | 等宽代码场景：CJK 双宽、tab、零宽字符 metrics | FAIL（原样：tab 不展开、ZWJ 非零宽；调用方展开 tab + 避免 ZWJ 后对齐 0 错位），见 [VERDICT.md](p11_mixedtext/VERDICT.md) |
| D1 | `p12_batchrender` | 一个 atlas 纹理 + 一个 batch 画 1000 glyph quad；矩阵列主序陷阱 | PASS（1000 glyph / 1 atlas / 1 batch；标记/网格/InkBounds 读回逐像素一致），见 [VERDICT.md](p12_batchrender/VERDICT.md) |
| D2 | `p13_virtualviewport` | 10 万行文本，只画视口 ±50 行；三条死刑线 | PASS（打开 243ms / 滚动 max 8.63ms / 按键 max 4.51ms），见 [VERDICT.md](p13_virtualviewport/VERDICT.md) |
| E1 | `p14_fsnotify` | 洪水事件速率、300ms 防抖补丁、10 万条目懒扫描 | PASS（3000 事件/0 溢出；补丁 0.98~2.03ms；懒扫描 median 106.69ms；展开 median 111.86ms；200ms 改为记录值），见 [VERDICT.md](p14_fsnotify/VERDICT.md) |
| E2 | `p15_gopherlua` | Lua 回调 panic 兜底、禁 os/io 逃逸、隔次调用 | PASS（panic 兜底、逃逸拦截、err/ok 交替、context 超时 200ms），见 [VERDICT.md](p15_gopherlua/VERDICT.md) |
| F1 | `p16_zerowrite` | 运行期是否写注册表 / AppData / 用户目录（C2 零越界写入） | PASS（带驱动 allowlist；检测器有效；窗口 / AddFontFile 零写入；GL 驱动写 `HKCU\SOFTWARE\AMD\HKIDs` 在 allowlist 内；AddFontBytes 写 TEMP 为记录项），见 [VERDICT.md](p16_zerowrite/VERDICT.md) |
| F2 | `p17_crossbuild` | `GOOS=linux/darwin` 交叉编译握手、无 Win32 泄漏（C1/C5） | PASS（五目标构建；冷缓存 93.97s < 120s；非 Windows 依赖图 0 Win32 泄漏），见 [VERDICT.md](p17_crossbuild/VERDICT.md) |
| G1 | `p18_multiwindow` | 同进程两个 SDL 窗口、各自 GL 3.3 context：事件按 WindowID、钩子按 HWND、空闲 CPU、销毁后主窗口存活；可撕下窗口的前提 | FAIL（D 未过：双窗口空闲 CPU 1.5s 0~7%、5s 0.85~1.71% >1%；A/B/C/E 通过；单窗口对照 0.0000%），见 [VERDICT.md](p18_multiwindow/VERDICT.md) |
| G1b | `p19_win32control` | 纯 Win32 双窗口对照：不用 SDL/GL，判断双窗口空闲 1 tick 是否 SDL/GL 特有 | PASS（对照有效；阳性：纯 Win32 双窗口 10 次中 4 次 ≥1 tick，单窗口 10/10 为 0；1% 非 SDL/GL 特有），见 [VERDICT.md](p19_win32control/VERDICT.md) |
| G2 | `p20_embeddedterm` | cvt + go-pty（ConPTY）跑 cmd / Windows PowerShell 5.1 / PowerShell 7 / Git Bash / MSYS2：中文、CWD、Resize、cvt 网格/滚动缓冲/draw list、C2 历史写入、退出清理 | PASS（五种 shell 全部通过；cvt 网格 API 通过；PowerShell/bash 写历史文件；WSL 未装）；见 [VERDICT.md](p20_embeddedterm/VERDICT.md) |

## 运行方式

```
cd vis-probes
set CGO_ENABLED=0
go build -o bin\p01_dllload.exe .\p01_dllload
go build -o bin\p02_glcontext.exe .\p02_glcontext
go build -o bin\p03_drag.exe .\p03_drag
go build -o bin\p04_dynamicdrag.exe .\p04_dynamicdrag
go build -o bin\p05_winsize.exe .\p05_winsize
go build -o bin\p06_ime.exe .\p06_ime
go build -o bin\p07_filedialog.exe .\p07_filedialog
go build -o bin\p08_coordchain.exe .\p08_coordchain
go build -o bin\p09_frametiming.exe .\p09_frametiming
go build -o bin\p10_goglyph.exe .\p10_goglyph
go build -o bin\p11_mixedtext.exe .\p11_mixedtext
go build -o bin\p12_batchrender.exe .\p12_batchrender
go build -o bin\p13_virtualviewport.exe .\p13_virtualviewport
go build -o bin\p14_fsnotify.exe .\p14_fsnotify
go build -o bin\p15_gopherlua.exe .\p15_gopherlua
go build -o bin\p16_zerowrite.exe .\p16_zerowrite
go build -o bin\p17_crossbuild.exe .\p17_crossbuild
go build -o bin\p18_multiwindow.exe .\p18_multiwindow
go build -o bin\p19_win32control.exe .\p19_win32control
go build -o bin\p20_embeddedterm.exe .\p20_embeddedterm
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
copy third_party\SDL3_ttf\SDL3_ttf.dll bin\SDL3_ttf.dll   ← A4 画中文用
cd bin
.\p01_dllload.exe
.\p01_dllload.exe -cleanroom   ← 净化复现：只复制 exe+SDL3.dll、PATH 只留 System32+Windows
.\p02_glcontext.exe
.\p03_drag.exe          ← 需在每组窗口内拖动右侧/下侧边缘
.\p03_group0.exe        ← 免 CLI：直接双击，只跑组0
.\p03_group1.exe        ← 免 CLI：直接双击，只跑组1
.\p03_group2.exe        ← 免 CLI：直接双击，只跑组2
.\p03_group3.exe        ← 免 CLI：直接双击，只跑组3
.\p03_group4.exe        ← 免 CLI：直接双击，只跑组4
.\p04_dynamicdrag.exe   ← 动态拖拽（复刻 LuaWAG）；-simulate 可免人手模拟
.\p05_winsize.exe       ← 窗口尺寸语义（自动跑，无需人手）
.\p06_ime.exe           ← IME 合成（需人手用中文/日文输入法；-seconds 60）
.\p07_filedialog.exe    ← 原生文件对话框（全自动；-manual 可人手）
.\p08_coordchain.exe    ← 坐标链（纯算术 + GL 读回；-arithmetic-only 可进 CI）
.\p09_frametiming.exe   ← 帧计时（SwapInterval + 待机 CPU；约 8 秒，-skip-idle/-no-raise）
.\p10_goglyph.exe       ← C1 go-glyph 验收（纯 Go，无窗口，可进 CI）
.\p11_mixedtext.exe     ← C2 中英混排（纯 Go，无窗口，可进 CI）
.\p12_batchrender.exe   ← D1 最小批渲染（GL 3.3，1000 glyph / 1 batch，自动退出）
.\p13_virtualviewport.exe ← D2 虚拟化视口（GL 3.3，10 万行，自动退出）
.\p14_fsnotify.exe      ← E1 fsnotify 洪水（自动跑，约 60 秒：含生成 10 万空文件）
.\p15_gopherlua.exe     ← E2 GopherLua 沙箱（纯 Go，无窗口，约 1 秒）
.\p16_zerowrite.exe     ← F1 零写入（注册表重定向 + 文件 trap；约 30 秒，需 SDL3.dll；-allow-driver 默认开）
.\p17_crossbuild.exe    ← F2 交叉编译握手（五目标冷缓存；约 1.5 分钟）
.\p18_multiwindow.exe   ← G1 多窗口（约 4~5 秒；-single/-child-no-gl/-share-context/-no-warmup/-no-hook/-idle-ms/-diag-threads 可诊断对照）
.\p19_win32control.exe  ← G1b 纯 Win32 双窗口对照（无 SDL/GL；约 10 秒；-idle-ms/-quiet-ms/-warmup-ms）
.\p20_embeddedterm.exe  ← G2 内嵌终端（ConPTY + cvt + go-pty；约 10 秒；-timeout/-cwd；需 Medium IL 运行）
```

> `p03_groupN.exe` 的默认组由编译期 `-ldflags "-X main.defaultGroup=N"` 注入；
> 默认 20 秒/组，命令行 `-group` 可覆盖。

依赖下载：`set GOPROXY=https://goproxy.cn,direct`（本机直连 proxy.golang.org 超时）。

C1/C2 依赖 `github.com/go-gui-org/go-glyph v1.31.0`（纯 Go，`CGO_ENABLED=0`），
字体使用系统字体 `C:\Windows\Fonts\consola.ttf`、`simhei.ttf`、`msyh.ttc`、`simsun.ttc`。
E1 依赖 `github.com/fsnotify/fsnotify v1.10.1`，E2 依赖
`github.com/yuin/gopher-lua v1.1.2`（均纯 Go）。
F1/F2 还直接依赖 `golang.org/x/sys v0.50.0`（F1 的 `RegOverridePredefKey`、
F2 的依赖图检查）；F1 需要 `bin\SDL3.dll`。
G2 额外依赖 `charm.land/cvt v1.1.0` 与 `github.com/aymanbagabas/go-pty v0.2.3`
（均纯 Go，`CGO_ENABLED=0`）。PowerShell 7 从 PATH、Program Files、`%LOCALAPPDATA%\Programs\PowerShell\7`
或 WindowsApps 发现。
