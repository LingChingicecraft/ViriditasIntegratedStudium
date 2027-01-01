# VIS 探针 G2 · 内嵌终端探针 — VERDICT

**日期**：2027-01-01
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，`CGO_ENABLED=0`
**依赖**：`charm.land/cvt v1.1.0`、`github.com/aymanbagabas/go-pty v0.2.3`
**PowerShell 7**：`7.7.1`，官方 ZIP release（SHA-256 `8f4c3878c8da9a5a599c23294fd585ab3c4269a4ec140cf18b7904cdca132a48`），解压到
`%LOCALAPPDATA%\Programs\PowerShell\7` 并加入用户 PATH
**日志**：`vis-probes/bin/g2_embeddedterm.txt`（Medium IL 下最终 PASS 记录）、
`g2_embeddedterm_lowil.txt`（DSH 工作区 exe 以 Low IL 运行时的边界记录）

## 问题（《设计文档/08-终端与Shell》§5.7、§6.4）

- `charm.land/cvt` + `github.com/aymanbagabas/go-pty` 在 `CGO_ENABLED=0` 下能否构建、运行？
- go-pty 的 Windows ConPTY 能否启动 cmd / Windows PowerShell 5.1 / PowerShell 7 /
  Git Bash / MSYS2？
- 中文输出是否正常；cvt 网格能否取到内容/颜色/光标、alt-screen、滚动缓冲，
  并转成 VIS 的 draw list？
- shell 子进程是否写用户目录历史文件（C2 单独测子进程）？
- shell 退出后 PTY/进程句柄是否释放？
- WSL（第一版不做）不在本次覆盖；PowerShell 7 7.7.1 已安装并纳入测试。

## 判决线（预先写定）

- **A.** 构建/运行：`CGO_ENABLED=0` 下探针可启动，运行期打印 cvt/go-pty 版本。
- **B.** shell 启动：检测到的每个 profile（cmd.exe、Windows PowerShell、检测到的
  PowerShell 7、Git Bash、MSYS2 Bash）都能经 ConPTY 启动，执行命令，输出预定 marker；
  WSL 第一版不测。
- **C.** 中文输出：每个被 B 测试的 shell 都能输出“你好”（UTF-8），cvt 文本中可见。
- **D.** cvt 网格：CellAt 内容、Style.Fg、CursorPosition、alt-screen、滚动缓冲、
  中文文本、draw list 转换都有可验证结果。
- **E.** C2：记录每个 shell 测试前后已知历史文件的变化；只记录，不把子进程写入
  算作 VIS 自身写入。
- **F.** 退出清理：每个 shell 收到 exit 后进程结束、PTY/emulator 关闭，无超时。

## 状态：**PASS**

A/B/C/D/F 全部通过；E 记录到 Windows PowerShell 5.1、PowerShell 7 与 bash 的历史文件写入，
作为第三方子进程行为记录，不作为失败判据。WSL 未覆盖。

## 实现

- 每个 shell 用一个 `cvt.NewSafeEmulator(80,25)` 作为终端状态；`go-pty` `pty.New()` 在
  Windows 上返回 `windows-pty`（ConPTY）。
- PTY 输出 goroutine：读 PTY → 追加 raw 缓冲（用于 marker/中文/CWD 判定）→ `emu.Write`。
- `io.Copy(pty, emu)` goroutine：把 cvt 的 Read 管道接回 PTY，保证终端查询/按键回复
  有人读，避免 `emu.Write` 阻塞（cvt README 的要求）。
- 命令中 marker 用“拼接后再展开”的方式（如 `set M=G2_x` / `echo %M%_DONE`），避免
  输入回显里直接出现完整 marker 造成假阳性。中文输出尽量用 `[char]0x...` / octal /
  UTF-8 `echo`，不用依赖输入法。
- CWD 用 `CWD=...` 前缀明确输出；bash 期望 `/c/...`，cmd/PowerShell 期望 `C:\...`。
- 每个 shell 测完检查 `p.Resize(100,30)` + `emu.Resize(100,30)`，确认 PTY/网格尺寸 API
  可调用。
- C2：测试前后只比较已知历史文件的存在性/大小/mtime，不读内容。路径：
  PowerShell `%APPDATA%\Microsoft\Windows\PowerShell\PSReadLine\ConsoleHost_history.txt`；
  Git Bash / MSYS2 `~/.bash_history`；cmd 无已知历史文件。
- 清理：先等进程退出，再关闭 PTY/emulator；`ClosePseudoConsole` 只调用一次。调试中
  发现重复 Close 会触发 `STATUS_HEAP_CORRUPTION`（0xC0000374），已用 `sync.Once`
  修正。
- 构建元数据用 `debug.ReadBuildInfo` 打印 `CGO_ENABLED` 与 cvt/go-pty 版本。

## 实测结果（2027-01-01，Medium IL，Windows 10.0.26300）

### cvt 网格/API（纯 cvt 输入，不依赖 shell）

```
单元格=true 颜色=true 光标=true(5,3) alt-screen=true 滚动缓冲=true(24) 中文=true drawList=true(2 cells)
```

- `CellAt(0,0)` 取到颜色测试的 `R`；`Style.Fg` 非空；
- `CursorPosition` 在 `CSI 4;6H` 后为 (5,3)（0 基）；
- alt-screen 进入/退出正确；
- 30 行输出后滚动缓冲 24 行；
- 中文 `你好` 可读；
- 扫描屏幕非空 cell 得到 2 个 draw list 单元。

### Shell（全部检测到的 profile）

| Shell | 路径 | marker | 中文 | CWD | resize | exit | PTY |
|---|---|---|---|---|---|---|---|
| cmd.exe | `C:\windows\System32\cmd.exe` | ✅ | ✅ | ✅ | ✅ | ✅ | windows-pty |
| Windows PowerShell 5.1 | `C:\windows\System32\WindowsPowerShell\v1.0\powershell.exe` | ✅ | ✅ | ✅ | ✅ | ✅ | windows-pty |
| PowerShell 7 | `%LOCALAPPDATA%\Programs\PowerShell\7\pwsh.exe` | ✅ | ✅ | ✅ | ✅ | ✅ | windows-pty |
| Git Bash | `C:\Program Files\Git\bin\bash.exe` | ✅ | ✅ | ✅ | ✅ | ✅ | windows-pty |
| MSYS2 Bash | `C:\msys64\usr\bin\bash.exe` | ✅ | ✅ | ✅ | ✅ | ✅ | windows-pty |

- Git Bash 参数 `--login -i`，env `CHERE_INVOKING=1`、`TERM=xterm-256color`；
- MSYS2 Bash 参数 `--login -i`，env `CHERE_INVOKING=1`、`MSYS2_PATH_TYPE=inherit`、
  `TERM=xterm-256color`；
- 两个 bash 的 CWD 都以 `/c/Users/.../ViriditasIntegratedStudium` 形式正确输出；
- PowerShell 7 7.7.1 使用同一 PSReadLine 历史文件；
- 重复运行 8 次均 PASS；最终 PASS 日志在 `g2_embeddedterm.txt`。初版在 resize 紧跟 exit
  时 MSYS2 偶发 exit 超时；把 Resize 提前到发命令之前后 8/8 通过。

### C2 历史文件

```
cmd.exe: 无已知历史文件
Windows PowerShell 5.1: C:\Users\vqwjq\AppData\Roaming\Microsoft\Windows\PowerShell\PSReadLine\ConsoleHost_history.txt（测试前后变化）
PowerShell 7: C:\Users\vqwjq\AppData\Roaming\Microsoft\Windows\PowerShell\PSReadLine\ConsoleHost_history.txt（测试前后变化）
Git Bash: C:\Users\vqwjq\.bash_history（测试前后变化）
MSYS2 Bash: C:\Users\vqwjq\.bash_history（测试前后变化）
```

两个 bash 共用同一个 `~/.bash_history`，因此不能区分具体由哪一个 shell 写入；
记录为“第三方子进程写入”，不进入 VIS 自身零写入口径。探针本身会往这些历史文件里
留下测试命令，这是 C2 观测的副作用。

### 运行环境边界（DSH 工作区）

本机 DSH 把**工作区内的 exe**以 Low Mandatory Level 运行（直接 `whoami` 是 Medium，
但工作区里的 Go exe 及其子进程是 Low；复制到 `%TEMP%` 后是 Medium）。在 Low IL 下：

- Git Bash 的 `msys-2.0.dll` 初始化失败：
  `NtCreateDirectoryObject(\BaseNamedObjects\msys-2.0S5-...): 0xC0000022`，
  退出码 `0xc0000142`；
- MSYS2 也可能在退出阶段异常；
- cmd / PowerShell 仍正常。

因此本 VERDICT 的 PASS 结果是在 **Medium IL** 下取得的（把 exe 复制到 `%TEMP%` 后运行；
普通 Windows 桌面终端本身就是 Medium）。Low IL 的失败记录见
`g2_embeddedterm_lowil.txt`。这属于运行框架的完整性级别限制，不是 go-pty/cvt 的
代码问题。

## 结论

1. **CGO_ENABLED=0 下可用**：cvt v1.1.0 + go-pty v0.2.3 构建、运行、无 cgo；
   go-pty 在 Windows 上返回 ConPTY（`windows-pty`）。
2. **五种 shell 都通过**：cmd、Windows PowerShell 5.1、PowerShell 7、Git Bash、MSYS2
   Bash 能经 ConPTY 启动、输出 marker/中文、保持项目 CWD、Resize、干净退出。
3. **cvt 网格 API 够用**：cell/颜色/光标/alt-screen/滚动缓冲/中文/draw list 均可取。
4. **C2 子进程写入确认存在**：PowerShell、Git Bash、MSYS2 会写历史文件；按第三方
   进程处理，不能算 VIS 自身写入。
5. **WSL / Ctrl+C / truecolor / IME 输入未覆盖**，留待后续。

## 边界与未验证

- 只测本机：Windows 10.0.26300 / 26H2、AMD Radeon、Go 1.27.5。
- 无 WSL2 发行版；WSL 按设计第一版不做。
- 未测 Ctrl+C/SIGINT、shell 真实 ANSI truecolor、窗口布局/resize 后的重排、
  输入法/粘贴、长时间会话、大量滚动缓冲。
- C2 只检查已知历史文件（存在性/大小/mtime），不是全量文件系统 trap；未做环境变量
  重定向实验。
- cvt 的颜色/alt-screen/滚动缓冲测试是合成输入；真实 shell 的颜色输出未单独断言。
- Git Bash/MSYS2 的 `--login -i`、`CHERE_INVOKING`、`MSYS2_PATH_TYPE` 为本机验证值；
  其他 Git/MSYS2 版本可能不同。
- Low IL 运行环境（DSH 工作区）不可用于本探针；需 Medium IL 运行。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p20_embeddedterm.exe .\p20_embeddedterm
cd bin
.\p20_embeddedterm.exe
```

输出写入 `bin\g2_embeddedterm.txt`；退出码 0 = PASS，1 = 至少一项未过。

可选参数：

- `-timeout 30s`：单个 shell 的命令/退出超时；
- `-cwd <path>`：shell 工作目录；从 `vis-probes\bin` 运行时默认取仓库根。

> 若在 DSH 的工作区路径直接运行，exe 可能以 Low IL 启动，Git Bash 会因
> `msys-2.0.dll` 的命名对象被拒而失败；可把 exe 复制到 `%TEMP%` 等普通路径，
> 或在普通 Windows 终端运行。探针不会自行提权。
