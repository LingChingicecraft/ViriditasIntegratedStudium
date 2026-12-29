# VIS 探针 A2b · 动态拖拽（按 LuaWAG 引擎写法用 Go 复刻）— VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4` + `github.com/ebitengine/purego v0.10.2`
**SDL3**：`third_party/SDL3/SDL3.dll`（3.4.18）
**显卡**：AMD Radeon(TM) Graphics

## 探针问题

LuaWAG C++ 引擎最终采用的“动态拖拽”写法，能否在 Go + purego + go-sdl3 下
复刻出相同行为（语言不同，技术栈相同：SDL3 + OpenGL 3.3 + 事件观察者）。

## 复刻的 C++ 写法（见 LuaWAG/src）

1. **帧循环**（`main.cpp`）：先 `wait_until_next_due`（在帧外等 + 泵事件），再按
   `!has_next_due() || frame_due()` 决定是否跑整帧。
2. **帧管线**（`frame.cpp`）：阶段 2 只做节拍记账（`rate_epoch` / `rate_ticks` /
   `next_due`），不睡；整帧 = 渲染 + 快照 + 呈现。
3. **事件观察者**（`engine.cpp` 的 `expose_watch`）：
   - 认 `EXPOSED(data1 != 0)`、`MOVED`、`RESIZED`、`PIXEL_SIZE_CHANGED`；
   - 主线程判断；渲染器/窗口就绪判断；
   - 拖拽中（`window_sizemove`）→ `tick_frame()`，三条门控：拖拽中、`!in_frame()`、
     `frame_due()`；
   - 非拖拽 → 有快照才 `redraw_last_frame` + present。
4. **拖拽状态**（`engine.cpp`）：`SDL_SetWindowsMessageHook` 捕获
   `WM_ENTERSIZEMOVE` / `WM_EXITSIZEMOVE`。
5. **快照**（`renderer.cpp`）：每帧把默认帧缓冲 1:1 blit 到 staged FBO；
   `redraw_last_frame` 清成信箱黑后把快照 1:1 锚在左上角画回（不缩放）。

## 判决线

- 拖拽期间画面持续更新（不是模态静止）；
- 不出现白条/黑条等未绘制区域（或至少与 C++ 引擎“快照 1:1 + 新区域信箱黑”一致）；
- 拖拽补跑由事件观察者发起，且被“拖拽中 / 非帧中 / 帧到点”三条门控约束；
- 松手后恢复正常。

## 结果

**人工观测：正常**（使用者 2026-12-28 反馈“观测发现正常”）。

- 拖动窗口时画面持续更新，没有出现白条；松手后恢复正常。
- 与 C++ 引擎的“动态拖拽”行为一致。

### 自动模拟路径（`-simulate`，辅助证据）

用 `PostMessageW(WM_ENTERSIZEMOVE)` + 主线程定时 `SDL_SetWindowSize` 模拟拖拽，
5 秒运行：

```
总帧数=301  主循环帧=110  拖拽补跑帧=191  其中在观察者内=191  fps=59.8
Swap 次数=301  快照=301  非拖拽重画=0  渲染失败=0
拖拽补跑尝试=203  被in_frame拒=0  未到点拒=12  重入拒绝=0
主循环跳过（被补跑吃掉）=24
EXPOSED=132（live-resize=69） MOVED=0 RESIZED=67 PIXEL_SIZE=67
非主线程回调=0
sizemove 进入=1  退出=0
消息钩子：总消息=678  WM_SIZE=67  WM_MOVE=0  WM_PAINT=125  WM_NCLBUTTONDOWN=0
WaitEventTimeout 调用=70  返回true=15  返回false=54  阻塞>50ms=0  累计=0.0ms  最大=0.0ms
PollEvent 轮次=64  阻塞>50ms=0  累计=0.0ms  最大=0.0ms
```

- **动态拖拽成立**：拖拽期间由观察者补跑了 191 帧，主循环被吃掉 24 帧（未重复跑）。
- **三条门控生效**：未到点拒 12 次；无重入拒绝；无主线程外回调。
- **sizemove 退出=0**：模拟脚本的 120 次 `SetWindowSize`（每次 4~18ms）在 5 秒
  窗口内没跑完，`WM_EXITSIZEMOVE` 没来得及投递，不是钩子失败（进入=1 已证明钩子
  能看到消息）。

## 跨语言实现差异（Go 侧补的东西）

1. **go-sdl3 v0.1.4 没有绑定 `SDL_SetWindowsMessageHook`**（模块里 grep 无结果，
   但 `SDL3.dll` 导出该符号）。本探针用 `syscall.LoadLibrary` + `GetProcAddress`
   取地址、`purego.RegisterFunc` 调用，回调由 `syscall.NewCallback` 生成 stdcall
   函数指针；Win64 下 `MSG.message` 偏移 = 8。
2. **`SDL_WaitEventTimeout(1)` 在本机会立即返回 false**（毫秒取整/下界），外层
   “等 1ms 再重试”会空转；本探针在 `timeoutMs <= 1` 时改用 `SDL_Delay(1)`，语义
   等价且不污染等待统计。
3. **`SDL_WaitEventTimeout` 返回 true 表示“等到事件”**（不是“超时”）；C++ 侧
   `window::wait_events_or_timeout` 的用法一致（返回 false 即超时退出循环）。

## 判定

**PASS**。Go + purego + go-sdl3 能复刻 C++ 引擎的“动态拖拽”行为：拖拽期间由
事件观察者补跑整帧、三条门控约束、松手恢复，人工观测正常。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p04_dynamicdrag.exe .\p04_dynamicdrag
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
cd bin
.\p04_dynamicdrag.exe
```

`-seconds N` 调运行时长；`-simulate` 用 PostMessage 模拟拖拽（无需人手）。

## 实现备注

- 统计写入 exe 同目录的 `a2b_stats.txt`（双击运行也能留存）。
- 快照每帧捕获（C++ 侧 B 方案是“按请求才拍”，本探针为了演示动态拖拽简化为每帧拍）。
- 渲染器只保留场景绘制 + 快照 + 重画，不包含 C++ 引擎的 12 阶段与脚本钩子。
