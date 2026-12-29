# VIS 探针 A5 · 文件对话框探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4`
**SDL3**：`third_party/SDL3/SDL3.dll`（3.4.18）

## 探针问题（设计文档 §6.2 A5）

SDL3 3.x 原生文件对话框在 Go 绑定下可用性（绑定覆盖面需实测）。

## 判决线（设计文档）

能弹原生对话框并取回路径。

## 状态：**PASS（本机，全自动；打开文件对话框）**

## 自动化方式（不需要人手点选）

- `SDL_ShowOpenFileDialog` 的 `default_location` 传入本目录下的
  `a5_target.txt` 的绝对路径；SDL 的 Windows 实现会把它拆成“文件夹 + 文件名”
  并调用 `IFileDialog::SetFolder` / `SetFileName`，对话框打开时文件名框已填好。
- 探针主循环用 Win32 `EnumWindows` 找本进程可见的 `#32770` 顶层窗口（原生对话框），
  再依次尝试 `WM_COMMAND(IDOK)`、子按钮 `BM_CLICK`、前台 `VK_RETURN`。
- SDL 对话框在 SDL 自己创建的工作线程里运行，回调也在该线程触发；探针通过
  channel 把结果送回主循环。`-manual` 可关闭自动确认，改由人手点选。

## 实测结果（2026-12-28 13:06）

```
ShowOpenFileDialog 调用返回: 0.000 ms（应远小于人工操作时间）
检测到原生对话框窗口: hwnd=0x92EC2 class="#32770" title="打开" rect=(1040,604)-(2320,1404)
  子窗口: hwnd=0x212F98 class="DUIViewWndClassName" text=""
  子窗口: hwnd=0x232F8E class="DirectUIHWND" text=""
  子窗口: hwnd=0xA29DA class="CtrlNotifySink" text=""
  子窗口: hwnd=0xC6153C class="NamespaceTreeControl" text="命名空间树状控制项"
  ...（其余为导航/预览等子窗口）
自动确认: VK_RETURN 已关闭对话框

=== 回调结果 ===
回调文件数: 1
  [0] "C:\\Users\\vqwjq\\Documents\\GitHub\\ViriditasIntegratedStudium\\vis-probes\\bin\\a5_target.txt"
filter 索引: 0
SDL 错误: ""
=== 判定 ===
PASS: 原生对话框弹出并取回路径 = C:\Users\vqwjq\Documents\GitHub\ViriditasIntegratedStudium\vis-probes\bin\a5_target.txt
```

## 结论

1. **原生对话框能弹出**：窗口类 `#32770`、标题“打开”，属于本进程；子窗口为
   `DUIViewWndClassName` / `DirectUIHWND` 等现代文件对话框结构。
2. **能取回路径**：回调返回 1 个文件，路径与 `default_location` 完全一致；
   `filter` 索引为 0（“文本文件”过滤器），`SDL_GetError()` 为空。
3. **`SDL_ShowOpenFileDialog` 立即返回**（0.000 ms）；对话框在 SDL 的工作线程中
   运行，回调也在工作线程触发（探针用 channel 送回主循环，未在回调里调用 SDL）。
4. **过滤器 pattern 的坑**：SDL3 的 `SDL_DialogFileFilter.pattern` 是**扩展名列表**
   （如 `"txt"` / `"txt;md"`）或单个 `"*"`，**不是通配符** `"*.txt"`。
   本探针第一次用 `"*.txt"` 时，`ShowOpenFileDialog` 立即回调 `(NULL, -1)`，
   `SDL_GetError()` 为：
   `Invalid dialog file filters: Invalid character in pattern (Only [a-zA-Z0-9_.-] allowed, or a single *)`。
   改成 `"txt"` 后正常。这是使用 SDL3 对话框 API 必须记住的一点。

## 未验证/边界

- 仅验证了“打开文件”对话框（`ShowOpenFileDialog`）；`ShowSaveFileDialog`、
  `ShowOpenFolderDialog`、`ShowFileDialogWithProperties` 未单独跑。
- 取消路径（`files` 为空、`filter >= 0`）未单独跑；错误路径已由上面的
  `"*.txt"` 过滤器实测（`files` 空、`filter = -1`）。
- 多选（`allowMany=true`）未测。
- 非 Windows 平台未测。
- 自动确认依赖 Win32 `#32770` 窗口与 `VK_RETURN`；不同 Windows 版本/语言可能
  需要不同策略（`-manual` 兜底）。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p07_filedialog.exe .\p07_filedialog
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
cd bin
.\p07_filedialog.exe            ← 全自动；-manual 改人手点选
```

输出写入 `bin\a5_filedialog.txt`；汇总写入 exe 同目录 `a5_summary.txt`。

## 实现备注

- go-sdl3 v0.1.4 已绑定 `ShowOpenFileDialog` / `ShowSaveFileDialog` /
  `ShowOpenFolderDialog` / `ShowFileDialogWithProperties`，回调类型为
  `DialogFileCallback`，用 `sdl.NewDialogFileCallback` 构造。
- 绑定没有导出 `SDL_GetError`，探针用 `syscall.LoadLibrary` + `GetProcAddress`
  + `purego.RegisterFunc` 自绑 `SDL_GetError`，在回调线程读取线程局部的错误串。
- 自动确认的 Win32 调用（`EnumWindows` / `GetWindowThreadProcessId` /
  `GetClassNameW` / `PostMessageW` / `SetForegroundWindow` / `keybd_event`）
  封装在 `auto_windows.go`；非 Windows 为 `auto_other.go` 空实现。
- 为避免 `syscall.NewCallback` 配额耗尽，`EnumWindows`/`EnumChildWindows` 的
  回调在 `init()` 中只创建一次，枚举状态放在包级变量。
