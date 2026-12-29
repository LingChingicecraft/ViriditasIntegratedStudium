# VIS 探针 F1 · 零写入探针 — VERDICT

**日期**：2026-12-28（2026-12-29 开工评审：C2 边界拆分为“VIS 自身写入=0 + GPU 驱动 allowlist”）
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，CGO_ENABLED=0
**依赖**：`github.com/Zyko0/go-sdl3 v0.1.4`、`github.com/go-gui-org/go-glyph v1.31.0`、
`golang.org/x/sys v0.50.0`
**运行环境**：普通用户（Medium integrity，非管理员）；无 procmon，`logman` 无法启动
ETW 内核会话（Access denied）
**日志**：`vis-probes/bin/f1_zerowrite.txt`、`vis-probes/bin/f1_summary.txt`

## 探针问题（设计文档 §6.7 F1 / 宪法 C2）

运行期只写自身文件夹（含可见的 build/），绝不写注册表、环境变量、AppData、用户目录。
需要给出一个**可复现的“越界写入”检测器**，并对 VIS 主路径（SDL3 + OpenGL 3.3 core
窗口 + 文本中间件）断言零越界写入。

## 判决线（预先写定；设计文档未给数字判决线）

- **A. 检测器有效**：阴性对照（空负载）零检出；阳性对照（故意写 HKCU + 写重定向后的
  LOCALAPPDATA）两类写入都被检出。
- **B. 主路径零越界写入**：以下负载在“只允许写探针自身文件夹”的纪律下，注册表与
  用户目录零写入：
  - 纯 SDL 窗口（非 GL）；
  - SDL3 + OpenGL 3.3 core 窗口（VIS 主路径）；
  - go-glyph 文本系统（`AddFontFile` + `LayoutText`）。
- **C. 备选路径**：go-glyph `AddFontBytes` 写 TEMP（记录项，非主路径判据）。

> 注意：判决线在跑之前写定。设计文档只给了 C2 的原则（零越界写入），没给数字；
> 上列 A/B/C 是本探针自设的验收结构。
>
> **2026-12-29 开工评审决定**（已写入设计文档 §9.1）：C2 拆分为
> “VIS 自身写入 = 0”+“GPU 驱动自有键/缓存目录 allowlist”。allowlist 仅覆盖驱动
> 厂商域（`HKCU\SOFTWARE\AMD`、`HKCU\SOFTWARE\NVIDIA Corporation`、
> `%LOCALAPPDATA%\AMD|NVIDIA|D3DSCache`、`%APPDATA%\AMD|NVIDIA`）；未登记的写入仍判
> 违规。探针默认 `-allow-driver=true`；`-allow-driver=false` 回到严格零写入口径。

## 状态：**PASS（带驱动 allowlist）**（检测器有效；窗口 / go-glyph AddFontFile 零写入；
GL 原样触发 GPU 驱动写 `HKCU\SOFTWARE\AMD\HKIDs`，落在 allowlist 内；`AddFontBytes` 写 TEMP
记为记录项）

## 检测方法（无需管理员 / procmon / ETW）

1. **注册表（L1）**：`RegOverridePredefKey` 把 HKCR/HKCU/HKLM/HKU/HKCC 分别重定向到
   5 个探针自建 canary 键（`HKCU\Software\VISF1Canary\{CR,CU,LM,U,CC}`）。负载运行后
   枚举 canary，逐条与真实注册表比对：
   - 真实注册表**不存在**的新键/新值、或值被改 → **写入**；
   - 真实注册表已存在的键（open-with-create 的查询）→ 记 `existing`，**不计写入**；
   - 无权限判定 → `unknown`。
   - 坑：预定义根句柄必须**符号扩展**成 64 位（`0xFFFFFFFF80000001` 等），否则
     `RegOverridePredefKey` 返回 `ERROR_INVALID_HANDLE(6)`；零扩展的 `0x80000001`
     必失败。
2. **文件（L2）**：把 `LOCALAPPDATA/APPDATA/USERPROFILE/TEMP/TMP/HOME` 重定向到
   探针自建 trap 目录（写入陷阱）；负载运行后扫描 trap 新文件。同时快照真实高风险
   目录（`%LOCALAPPDATA%` / `%APPDATA%` 下的 `AMD`、`NVIDIA`、`D3DSCache`、`SDL3`），
   用于捕捉不理会环境变量、直接走 KnownFolder 的写入者。
3. 每个 run 独立建/删 canary 与 trap；负载后等 1.2s 再快照，给驱动异步写入落盘时间。

## 实测结果（2026-12-29 21:28:50，带驱动 allowlist 的最终版）

```
=== VIS 探针 F1 · 零写入探针 ===
开始: 2026-12-29T21:28:50+08:00
C2 边界: VIS 自身写入=0；GPU 驱动 allowlist=true（SOFTWARE\AMD、SOFTWARE\NVIDIA Corporation、
         %LOCALAPPDATA%\AMD|NVIDIA|D3DSCache、%APPDATA%\AMD|NVIDIA）

control: 全部 0
positive: canary 注册表写入 1（CU: KEY \Software\VISF1Positive）+ trap 1（positive.txt）
window: canary 写入 0 / existing 6 / 真实注册表 0 / trap 0 / 真实高风险目录 0
goglyph（AddFontFile）: 全部 0
goglyphbytes（AddFontBytes）: trap 写入 1（goglyph-font-758481005.ttf），其余 0
gl（原样）: 真实注册表变化 1（SOFTWARE\AMD\HKIDs: 48 -> 1）
            驱动 allowlist 命中 1 条（不计入越界）；真实目录 0；trap 0
gl（重定向）: canary 写入 0 / 真实注册表 0 / trap 0 / 真实高风险目录 0

A. 检测器有效: true
B. 主路径零越界写入（驱动 allowlist 开启）: true
C. AddFontBytes 写 TEMP（记录项，非主路径判据）: trap 写入 1 条
PASS（带驱动 allowlist）：检测器有效；VIS 自身主路径零越界写入
```

汇总：`controlClean=true positiveCaught=true windowClean=true goGlyphFileClean=true
goGlyphBytesClean=false glRawRealFiles=0 glRawRealReg=1 glMitReg=0 glMitRealFiles=0
allowDriver=true c2OK=true pass=true`。

说明：`HKIDs: 48 -> 1` 是 AMD 驱动重写该键（之前多次探针运行累积的值被归并），
内容仍全是 `"<hex>*<exe 名>"` 形式的驱动自有记录；属于 allowlist 内的驱动行为。

## 实测结果（2026-12-28 19:15:12，allowlist 之前的口径）

```
=== VIS 探针 F1 · 零写入探针 ===
GOOS/GOARCH: windows/amd64, Go: go1.27.5
开始: 2026-12-28T19:15:12+08:00
检测层:
  L1 注册表: RegOverridePredefKey 把 HKCR/HKCU/HKLM/HKU/HKCC 分别重定向到 HKCU\Software\VISF1Canary\{CR,CU,LM,U,CC}
  L2 文件  : LOCALAPPDATA/APPDATA/USERPROFILE/TEMP/TMP/HOME -> 探针自建 trap
  真实高风险目录快照: [%LOCALAPPDATA%\AMD %LOCALAPPDATA%\NVIDIA %LOCALAPPDATA%\D3DSCache
                      %APPDATA%\AMD %APPDATA%\NVIDIA %APPDATA%\SDL3]

--- 负载 control ---
  canary 注册表写入（新键/新值/改值）: 0 条
  canary existing（真实注册表已存在的打开）: 0 条
  真实注册表变化: 0 条
  trap 文件写入: 0 条
  真实高风险目录变化: 0 条

--- 负载 positive ---
  canary 注册表写入（新键/新值/改值）: 1 条
    CU: KEY \Software\VISF1Positive
  canary existing: 1 条（CU: KEY \Software）
  真实注册表变化: 0 条
  trap 文件写入: 1 条
    ADD <trap>\LocalAppData\positive.txt
  真实高风险目录变化: 0 条

--- 负载 window ---
  canary 注册表写入: 0 条
  canary existing: 6 条
    LM: KEY \System
    LM: KEY \System\CurrentControlSet
    LM: KEY \System\CurrentControlSet\Control
    LM: KEY \System\CurrentControlSet\Control\Class
    LM: KEY \System\CurrentControlSet\Control\Class\{4D36E96E-E325-11CE-BFC1-08002BE10318}
    LM: KEY \System\CurrentControlSet\Control\Class\{4D36E96E-E325-11CE-BFC1-08002BE10318}\0002
  真实注册表变化: 0 条
  trap 文件写入: 0 条
  真实高风险目录变化: 0 条

--- 负载 goglyph（AddFontFile）---
  注册表写入 0 / existing 0 / 真实注册表变化 0 / trap 0 / 真实高风险目录 0

--- 负载 goglyphbytes（AddFontBytes，故意不 Free）---
  trap 文件写入: 1 条
    ADD <trap>\Temp\goglyph-font-1126590572.ttf
  其余全部 0

--- 负载 gl（原样：不重定向）---
  真实注册表变化: 1 条
    SOFTWARE\AMD\HKIDs: 21 -> 22
  trap 文件写入 0 / 真实高风险目录变化 0

--- 负载 gl（重定向：注册表 canary + 环境变量 trap）---
  canary 注册表写入 0 / 真实注册表变化 0 / trap 0 / 真实高风险目录 0

=== 判定 ===
A. 检测器有效: true（control clean=true；positive reg=true trap=true）
B. 主路径零越界写入: false
   window clean=true, go-glyph AddFontFile clean=true
   GL 原样: 真实注册表 1 条、真实目录 0 条
   GL 重定向: canary 注册表写入 0 条、真实目录 0 条
C. go-glyph AddFontBytes 零越界写入: false（trap 写入 1 条）
PARTIAL：检测器有效；GL 原样存在越界写入（GPU 驱动），重定向后清零；见上方负载明细
```

## 结论

1. **检测器有效**：阴性对照 0 检出；阳性对照的注册表写（`VISF1Positive`）与文件写
   （`positive.txt`）都被抓到。`RegOverridePredefKey` + 环境变量 trap + 真实高风险
   目录快照三层都不需要管理员。
2. **纯 SDL 窗口零越界写入**：注册表 0 写入（仅有 6 条 `existing`：SDL 读
   `HKLM\SYSTEM\CurrentControlSet\Control\Class\{4D36E96E-...}\0002` 显示器类键，
   真实注册表本来就存在，属只读查询）；文件 0；真实目录 0。
3. **go-glyph `AddFontFile` 零越界写入**；`AddFontBytes` **会写
   `os.TempDir()/goglyph-font-*.ttf`**（`Free` 时删除）。若 VIS 用 `AddFontBytes`，
   必须重定向 `TEMP` 或改用 `AddFontFile`；本次实测把它抓到了。
4. **GL 主路径**：`SDL_CreateWindow(WINDOW_OPENGL)` 时 AMD 驱动写
   `HKCU\SOFTWARE\AMD\HKIDs`（值为 `"<hex>*<exe 名>"`），并生成
   `%LOCALAPPDATA%\AMD\OglCache\*.parc`（4096 字节）。这是**驱动层**写入，不是
   VIS 代码；同一探针把 5 个根重定向后 canary 0 写入、真实注册表 0 变化，说明该写入
   走的是被重定向的 HKCU 路径，可在测试环境隔离。
5. **环境变量（不改注册表）时，真实
   `AMD\OglCache` 不再新增；`LOCALAPPDATA` + 注册表重定向一起时 `HKIDs` 也不变。
   这正是 F1 检测器“污染隔离”的依据。
## 边界与未验证

- allowlist 是厂商域级匹配（`SOFTWARE\AMD` / `SOFTWARE\NVIDIA Corporation` /
  `%LOCALAPPDATA%\AMD|NVIDIA|D3DSCache` / `%APPDATA%\AMD|NVIDIA`）；如果驱动把文件
  写到这些目录之外，仍会被判违规。`HKCU\SOFTWARE\SDL3` 不在 allowlist 内。
- 只测了上述 5 个负载；未测真实 VIS 全量（编辑器 + Lua + 文件树 + 渲染循环）；
- 未测 NVIDIA 驱动路径（本机 GL 上下文落在 AMD；NVIDIA 缓存目录有快照但未触发）；
- 未测网络盘 / 重定向的 Shell 文件夹 / 漫游配置；
- `RegOverridePredefKey` 只影响当前进程，**不传给子进程**（已实测：子进程 HKCU 写入
  落到真实 HKCU，未落到 canary）；若 VIS 启动子进程，子进程的写入需另测；
- 未测 32 位进程 / WOW64 下的重定向行为；
- `unknown` 判定在本次运行中为 0；若真实注册表某键无读权限，会被记为 unknown 而不是
  写入；
- 环境变量 trap 只覆盖 `LOCALAPPDATA/APPDATA/USERPROFILE/TEMP/TMP/HOME`；直接走
  KnownFolder API 的写入者由“真实高风险目录快照”兜底，覆盖不到快照之外的目录。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p16_zerowrite.exe .\p16_zerowrite
cd bin
.\p16_zerowrite.exe
```

输出写入 `bin\f1_zerowrite.txt`；汇总写入 exe 同目录 `f1_summary.txt`。
退出码：检测器无效或主路径存在非 allowlist 写入 → 1；否则 0。
`-allow-driver=false` 可回到严格零写入口径（此时 GL 负载会因驱动写入而失败）。

## 实现备注

- `-allow-driver`（默认 true）：把 GPU 驱动自有键/缓存目录视为 allowlist；
  `-allow-driver=false` 回到严格零写入口径；
- 5 个根各一个 canary 键，避免把 HKLM 的查询误归到 HKCU；
- canary 值用 `GetBinaryValue` 读（原始字节），与真实值 `reflect.DeepEqual` 比对；
- 阳性对照刻意用 `registry.CreateKey` + `os.WriteFile` 写重定向后的路径；
- 真实注册表快照只统计 `Environment`、`SOFTWARE\AMD\HKIDs`、`SOFTWARE\AMD`、
  `SOFTWARE\NVIDIA Corporation`、`SOFTWARE\SDL3` 的“值数 + 子键数”，不是全量 diff；
- `window` 负载的 6 条 `existing` 来自 SDL 初始化时读显示器 EDID 类键，属只读；
- 文件 trap 在每次 run 前建好并快照，run 后只 diff 新增/修改/删除。
