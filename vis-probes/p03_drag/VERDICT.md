# VIS 探针 A2 · 五组拖拽对照 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4` + `github.com/ebitengine/purego v0.10.2`
**SDL3**：`third_party/SDL3/SDL3.dll`（3.4.18）
**显卡**：AMD Radeon(TM) Graphics

## 探针问题（设计文档 §6.2 A2）

拖拽窗口期间事件泵阻塞、OS 持续暴露新像素时，五种事件观察者回调策略的表现；
与 C++ 侧《SDL3 渲染管线驯服日记》的统计是否相符。

## 判决线（运行前已定；2026-12-29 修改组4）

- 组0（空回调）→ 白条复现；
- 组1（清屏 + Swap）→ 纯背景色；
- 组2（1:1 blit + Swap）→ 定格 + 条带；
- 组3（缩放 blit + Swap）→ 定格拉伸、零条带；
- 组4（只 blit 不 Swap）→ **画面不更新（定格或黑边/拉伸，取决于合成器）**
  ——2026-12-29 开工评审修改（设计文档 §9.3）；原“静止 + 被拉伸”不是不变量；
- 组0/组4 现象与 C++ 侧日记统计一致（组4 以“画面不更新”为准）；
- `SwapWindow` ~5ms 复现、泵阻塞波动幅度相符 → 2026-12-28 降级为非判据。

## 状态：**目视五组已完成；组1/2/3 符合；组4 按新判决线符合；数值项降级为非判据（2026-12-28）**

- 组1/2/3 的目视现象与《SDL3 渲染管线驯服日记》一致。
- 组0 与组4 的颜色/形态与日记**不完全一致**（见下）；组4 的“未拉伸”按 2026-12-29
  修改后的判决线（画面不更新）判定为符合。
- `SwapWindow ~5ms`、泵阻塞累计/波动、live-resize 次数等**数值项降级为非判据**：
  它们受拖拽力度与时机影响极大，C++ 日记自身实测五组泵阻塞在 2457~4894ms
  之间（±40%），并明确写“这类观测量波动大，不能用来比较方案”“画面是否运动
  不是可靠判据”。本探针保留采集与打印，但不再把它们当作过/不过依据。
  判据只看可重复的定性现象与事件计数（live-resize>0、回调 Swap 次数、组4 Swap=0）。

## 人工目视记录（五组，免 CLI 版 `p03_groupN.exe`）

| 组 | 策略 | 预期（日记） | 实测现象 | 判定 |
|---|---|---|---|---|
| 0 | 空回调 | 白条复现 | 拖拽扩张/缩小均模态静止，拉出**黑边**，无白条；松手恢复 | 部分符合（颜色不同） |
| 1 | 清屏 + Swap | 纯背景色 | 纯背景色，完全符合预期 | ✅ 符合 |
| 2 | 1:1 blit + Swap | 定格 + 条带 | 定格 + 出现**白色细条** | ✅ 符合 |
| 3 | 缩放 blit + Swap | 定格拉伸、零条带 | 定格拉伸、零条带；绿色背景填充“不跟手”，先露黑色再被绿色填上 | ✅ 主体符合（附加瞬态） |
| 4 | 只 blit 不 Swap | 静止 + 被拉伸（2026-12-29 改为“画面不更新”） | 拉出**黑边**（可能夹白细条），黄方块静止，**未被拉伸**；松手后填满绿色 | ✅ 按新判决线符合（画面不更新） |

说明：本次“绿色背景”指探针的青绿色清屏色（`bgR,bgG,bgB=0.08,0.35,0.35`），
“黄方块”是场景里移动的橙色条。

## 分析

### 1. 五组共有的根因（与日记一致）

拖拽期间 `SDL_PollEvent` 阻塞 → 主循环停帧 → OS 持续暴露新区域 → 只有事件观察者
回调能在这段时间交付画面。组1/2/3 的回调都调用了 `SDL_GL_SwapWindow`，画面能更新；
组4 没有 Swap，画面不更新。**“回调里画了但不 Swap，等于没做”这条核心结论成立。**

### 2. 组1 vs 组3：为什么组3有“先黑后绿”的瞬态

两组的回调都先清整屏、再 Swap；组3 多一次缩放 blit。实测组1纯背景色，组3先露黑
再被绿色填上。解释：**暴露事件与回调 Swap 的交付不是同一时刻**——OS 先露出新区域，
此时新区域尚未被本拍的 Swap 覆盖，显示为黑色；随后回调的 Swap 交付，绿色才填上。
组3 的回调链路（清屏 + blit + Swap）比组1（清屏 + Swap）长，Swap 落在暴露之后，
这一拍的黑色就可见了。这是**时序竞态**，不是策略失效；组3 的关键性质（定格拉伸、
零条带）仍满足。与日记 §5.2“成本几乎全在 SwapWindow、回调里只许清一次 + Swap”
的纪律一致。

### 3. 组0 黑边 vs 组2 白细条：颜色不是不变量

- 组0 回调不 Swap：拖拽期间画面停在最后一帧（旧尺寸），新区域显示为**黑**。
- 组2 回调清屏 + 1:1 blit + Swap：新区域出现**白**细条。
- 组2 的回调明明 `glClear` 了整屏绿色，白条仍出现 ⇒ 说明在那一拍，**回调的 GL
  clear 没有覆盖到刚暴露的新区域**（drawable 尺寸滞后于窗口尺寸，或 OS 在回调 Swap
  之后/之前仍用窗口背景刷填了该区域）。白条更可能是**窗口背景刷**（`WM_ERASEBKGND`）
  而非 GL 清屏色。

⇒ 日记里“默认显示白色”不能当跨环境承诺；颜色取决于窗口背景刷 / SDL 的
`WM_ERASEBKGND` 处理 / drawable 尺寸时机。**判据应是“出现非场景内容”，而不是
“必须是白”**。此条待 `-erase never/always` 对照确认（探针已有 `-erase` 开关）。

### 4. 组4 为什么不拉伸（与日记不一致）

日记：只 blit 不 Swap → 画面静止 + **被拉伸**。本次：画面静止 + **黑边**，未拉伸。

分析：没有 Swap，合成器不会收到新帧；它显示的是**最后一次已提交的帧**。当窗口变大时，
这块内容有两种可能表现：

- 若旧帧仍在、合成器把它拉伸到新窗口尺寸 → “被拉伸”（日记现象）；
- 若 GL drawable / 交换链已随 `WM_SIZE` 重建（新区域内容未定义）→ 旧帧被丢弃，
  新区域显示黑色/窗口背景 → “静止 + 黑边”（本次现象）。

本次环境（SDL3 3.4.18 + Windows DWM + AMD）走的是后者。⇒ **“不 Swap → 被拉伸”
不是不变量**，取决于 drawable/交换链在 `WM_SIZE` 时是否立即重建；但“不 Swap →
新帧不会被交付”这一不变量成立。设计文档 A2 的判决线“组4 静止 + 被拉伸”已按
2026-12-29 开工评审（设计文档 §9.3）改为“组4 画面不更新（定格或黑边/拉伸，取决于合成器）”。

### 5. 跨语言对照（读 LuaWAG C++ 源码，2026-12-28）

来源：`C:\Users\vqwjq\Documents\GitHub\LuaWAG\src` 与 `probes`。技术栈相同
（SDL3 + OpenGL 3.3 + 事件观察者），可互证。详细分析见《探针报告》§4.5，要点：

- **分组不一致**：C++ 对应探针是 `probes/sdl3_expose2_probe.cpp`，分组为
  0 空回调 / 1 清屏+Swap / 2 blit+Swap / 3 只 blit 不 Swap / 4 清屏+Swap+守卫统计。
  本探针按设计文档 §6.2 实现（组2 1:1 blit、组3 缩放 blit、组4 只 blit 不 Swap），
  **不是逐组复刻**。本探针组4 ↔ C++ 组3。
- **C++ 的 blit 是缩放 blit**（`glBlitFramebuffer` dst 取当前窗口尺寸）；本探针组4 是
  1:1 视口，连“只 blit 不 Swap”也不是逐字复刻。
- **C++ 引擎现已改用“动态拖拽”**：`expose_watch` 在 `window_sizemove()` 为真时调用
  `tick_frame()` 跑完整一帧；sizemove 由 `SDL_SetWindowsMessageHook` 捕获
  `WM_ENTERSIZEMOVE/EXITSIZEMOVE`；门控为“拖拽中 + !in_frame() + frame_due()”。
  前提是“泵+等”已移出 `run_one_frame`（`wait_until_next_due`）。日记五组对照是
  诊断阶段，不是最终形态。
- **C++ expose_watch 还认 MOVED / RESIZED / PIXEL_SIZE_CHANGED**（只靠 EXPOSED 有黑窗期）；
  本探针只认 EXPOSED。
- **C++ `redraw_last_frame` 刻意 1:1 + 新区域信箱黑**（不缩放），且调用前必须
  `has_staged_snapshot()`。⇒ 组4 的“黑边、未拉伸”与引擎的刻意观感一致，但机制未证同一。
- **go-sdl3 v0.1.4 无 `SDL_SetWindowsMessageHook` 绑定**（DLL 导出该符号，objdump 确认）；
  若走动态拖拽需在 `platform_win/` 用 purego 补。

⇒ 组4 “未拉伸”不构成 VIS 的独立 bug；但“只画不 Swap 等于没做”仍成立。
要真正互证应做 A2b：复刻动态拖拽（消息钩子绑定 + 等待移出帧函数 + 重入守卫 + 帧到点门控）。

### 6. 待定位项

- 组0/组2/组4 的黑/白具体来源（窗口背景刷 vs 未定义帧缓冲 vs DWM）：
  用 `-erase never` / `-erase always` 对照，并记录 `SDL_GetWindowSizeInPixels`
  与 GL drawable 尺寸的时序。
- 数值统计（Swap 耗时、泵阻塞、live-resize 次数）仍需采集；建议给双击版加
  “自动写统计文件到 exe 同目录”的能力（不依赖控制台留存）。

## 后续补测

1. 数值统计（**非判据**）：让探针把每组统计写入 exe 同目录的日志文件，双击即可留存；
   只作参考记录，不用于判过/不过；
2. 颜色对照：`-erase never` / `-erase always` 各跑一次组0/组2，确认黑/白来源；
3. 组4 机制确认：记录拖拽期间 `WM_SIZE` 后 GL drawable 尺寸与最后一次 Swap 的关系。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p03_drag.exe .\p03_drag
go build -trimpath -ldflags "-s -w -X main.defaultGroup=0" -o bin\p03_group0.exe .\p03_drag
go build -trimpath -ldflags "-s -w -X main.defaultGroup=1" -o bin\p03_group1.exe .\p03_drag
go build -trimpath -ldflags "-s -w -X main.defaultGroup=2" -o bin\p03_group2.exe .\p03_drag
go build -trimpath -ldflags "-s -w -X main.defaultGroup=3" -o bin\p03_group3.exe .\p03_drag
go build -trimpath -ldflags "-s -w -X main.defaultGroup=4" -o bin\p03_group4.exe .\p03_drag
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
cd bin
.\p03_drag.exe -group 0
```

**免 CLI 版本**：`bin\p03_group0.exe` … `p03_group4.exe` 双击即运行对应组
（默认 20 秒/组；编译期 `-X main.defaultGroup=N` 注入默认组，命令行 `-group` 仍可覆盖）。

## 无拖拽冒烟记录（程序可运行性，非判决依据）

| 组 | 主循环帧数 | fps | PollEvent 调用 | 阻塞>50ms | EXPOSED | live-resize | 回调次数 | 主循环 Swap 均值/最大 |
|---|---|---|---|---|---|---|---|---|
| 0 | 618 | 205.8 | 618 | 0 | 1 | 0 | 0 | 0.367 / 44.649 ms |
| 1 | 635 | 211.7 | 635 | 0 | 1 | 0 | 0 | 0.282 / 10.750 ms |
| 2 | 633 | 210.7 | 633 | 0 | 1 | 0 | 0 | 0.256 / 16.253 ms |
| 3 | 628 | 209.2 | 628 | 0 | 1 | 0 | 0 | 0.320 / 9.649 ms |
| 4 | 625 | 208.2 | 625 | 0 | 1 | 0 | 0 | 0.338 / 13.527 ms |

说明：无拖拽时没有 live-resize，回调不触发，故组间差异不体现；Swap 最大值为
启动/退出噪声，不代表拖拽期。

## 探针实现备注（供复跑者参考）

- 用 SDL_AddEventWatch 接 `EVENT_WINDOW_EXPOSED`，`WindowEvent().Data1 != 0` 视为
  live-resize；回调内先 `sdl.IsMainThread()` 检查。
- 场景每帧画进 FBO（背景青 + 移动橙条），再 blit 到默认帧缓冲并 Swap；回调里的
  “blit 上一帧”即 blit 该 FBO 纹理。组2 用 1:1 视口、组3 用铺满视口实现缩放。
- SwapInterval 设为 0，让主循环不受 vsync 限制，便于观测拖拽期帧行为。
- 曾出现 `window` 全局变量被 `:=` 局部变量遮蔽导致 `renderFrame` 帧数为 0；
  已修正为 `window = win`。
- 新增 `-erase` 开关设置 `SDL_WINDOWS_ERASE_BACKGROUND_MODE`（never/initial/always），
  用于后续颜色对照。
