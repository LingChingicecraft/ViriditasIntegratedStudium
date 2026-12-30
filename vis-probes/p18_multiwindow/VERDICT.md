# VIS 探针 G1 · 多窗口探针 — VERDICT

**日期**：2026-12-30
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，`CGO_ENABLED=0`
**运行环境**：SDL3 3.4.18；AMD Radeon(TM) Graphics（GL 3.3.0 Core Profile Context 25.10.32.04.251216）
**依赖**：go-sdl3 v0.1.4、purego v0.10.2（无新增依赖）
**日志**：`vis-probes/bin/g1_multiwindow.txt`（最终一次默认运行）、`g1_dual_fail.txt`（代表性失败）、`g1_single.txt`（单窗口对照）、`g1_childnogl.txt`（子窗口不建 GL context 对照）、`g1_share.txt`（共享 context 对照）

## 探针问题（《UI设计文档.md》§5.5、§6.4）

- 同一进程两个 SDL 窗口，各自建独立的 GL 3.3 core context，能否同时存活、各自 Swap？
- 事件队列能否用 `WindowID` 正确区分两个窗口的 `EXPOSED` / `RESIZED` / `CLOSE`？
- Windows 消息钩子能否按 HWND 区分两个窗口的 `WM_ENTERSIZEMOVE`/`EXITSIZEMOVE`？
- 两个窗口的呼吸循环，空闲时 CPU 是否仍接近 0？
- 子窗口销毁后主窗口是否仍可正常重绘（“撕下/停靠”迁移不杀主窗口）？
- 退出顺序：先销毁子窗口的 context/window，再销毁主窗口，是否干净？

## 判决线（预先写定）

- **A.** 两个窗口都拿到 GL 3.3 core context，且各自成功 Swap（主窗口帧数 ≥ 5、子窗口帧数 ≥ 5）。
- **B.** 事件按 WindowID 路由正确：主窗口与子窗口都收到过 RESIZED 事件（各自计数 > 0）；
  向子窗口投递 WM_CLOSE 后只有子窗口收到 CLOSE 事件，主窗口 CLOSE 计数 = 0。
- **C.** 消息钩子按 HWND 区分：向两个 HWND 各投递一次 ENTERSIZEMOVE/EXITSIZEMOVE 后，
  两个 HWND 各自的进入/退出计数都 ≥ 1。
- **D.** 双窗口空闲 CPU ≤ 1.0%（与 B2 同口径：进程 CPU 时间 / 墙钟时间；
  停止重绘 500ms 后开始测，默认测 1.5s）。
- **E.** 子窗口销毁后主窗口仍能重绘（再收到一次 RESIZED 并 Swap 成功）。
- **F.** 退出干净：无崩溃；先销毁子窗口再销毁主窗口；全部判据通过时退出码 0。

## 状态：**FAIL（D 未过；A/B/C/E 通过；F 无崩溃，退出码 1 反映判定）**

功能性问题（A/B/C/E）全部成立；唯一未过的是 **D：双窗口空闲 CPU**。
1.5s 测量下多次运行落在 **0.00%~7.29%**（多数 1.5%~5%，偶有 0%）；把测量延长到 5s 仍为
**0.85%~1.71%**。单窗口对照始终 **0.0000%**，说明开销与“第二个顶层窗口”相关，而不是
呼吸循环本身在空转。详见“实测结果”和“结论”。

## 实现

- 主窗口在 `main()` 建；GL 入口在第一个 context 创建并 current 之后才绑定（B1 的启动顺序，
  否则 `GL_GetProcAddress("glGetString")` 返回空——首次运行即被这个顺序挡住）。
- 300ms 创建子窗口（模拟“撕下”发生在一个已经运行的循环里）；600ms 对两个窗口各 `SetSize`
  一次；900ms 向两个 HWND 各投递 `WM_ENTERSIZEMOVE/EXITSIZEMOVE`；1150ms 抓钩子计数。
- 1200ms 前每轮把两个窗口标脏，强制预热：保证 A 的“各 Swap ≥ 5 次”测的是两个 context
  反复切换，而不是只测首帧。1200ms 后停止强制重绘。
- 1700ms 开始空闲测量（留 500ms 静默期，避开刚结束连续渲染后的驱动收尾）；默认测 1.5s。
  测量期间只统计事件数、主循环循环次数和两窗口帧增量，用于区分“CPU 是渲染/事件造成的”
  还是“渲染/事件都停了但后台线程在跑”。
- 空闲结束后向子窗口投递 `WM_CLOSE`，确认只有子窗口收到关闭事件并被销毁；子窗口销毁后
  400ms 再改一次主窗口尺寸，E 检查主窗口帧数与 RESIZED 计数是否都真的增长过。
- 自定义 `validateContext`：用 `glGetIntegerv` 的 major/minor + profile mask 判 3.3 core，
  比只匹配 `GL_VERSION` 字符串更稳。
- 诊断开关（默认全关）：`-single`、`-child-no-gl`、`-share-context`、`-no-warmup`、
  `-no-hook`、`-diag-threads`、`-idle-ms`。它们只是排查工具，不是正式判据。

## 实测结果

### 默认路径（两个窗口 + 两个独立 GL context）

代表性失败日志（`g1_dual_fail.txt`）：

```
空闲测量结束: 墙钟 1.500s，CPU 3.1246%（事件=0 循环=3 帧增量=0）
A. 两个窗口 GL 3.3 core 且各自 Swap: true（主帧=37 子帧=25）
B. 事件按 WindowID 路由: true（主 RESIZED=2 子 RESIZED=1 子 CLOSE=1 主 CLOSE=0）
C. 消息钩子按 HWND 区分: true（主 进/退=2/2 子 进/退=2/2）
D. 双窗口空闲 CPU ≤ 1.0%: false（3.1246%，墙钟 1.500s）
E. 子窗口销毁后主窗口仍可重绘: true（主帧=37）
FAIL：至少一项未过
```

A/B/C/E 在多次运行中一致通过；A 的帧数随预热次数在 30~40（主）/ 18~28（子）之间。
B 中主窗口 RESIZED=2 是因为 600ms 的 SetSize 之后，子窗口销毁后 E 又改了一次主窗口尺寸。
C 的两个 HWND 计数都是 2/2（900ms 的显式投递，另加系统在 SetSize 时产生的进入/退出）。

### 空闲 CPU 的分层对照

| 实验 | 配置 | 观测（CPU / 墙钟） | 结果 |
|---|---|---|---|
| 主实验 | 2 窗口 + 2 独立 GL context | 多次 0.00%~7.29%（多数 1.5%~5%）；0 事件、0 帧、循环 3~4 次 | **D 未过** |
| 主实验（5s） | 同上，`-idle-ms 5000` | 0.85%、1.14%、1.71%、0.85% | 仍高于 1%，偶过 |
| 单窗口（G1） | `-single`，1 窗口 + 1 context | 6/6 次 0.0000% | 对照通过 |
| 单窗口（B2 重跑） | 1 窗口 + 1 context | 5/5 次 0.0000% | 对照通过 |
| 两窗口、子窗口无 GL | `-child-no-gl` | 1.56%~5.13%，8 次中 1 次 0% | 仍不过 |
| 共享 context | `-share-context` | 0.00%~4.17%，10 次中 6 次 0% | 有改善但不稳 |
| 不做预热 | `-no-warmup` | 0.00%~3.91%，10 次中 2 次 0% | 仍不过 |
| 不装消息钩子 | `-no-hook` | 单次 3.12% | 仍不过 |
| 两窗口错开 | 子窗口移到 (1200,120) 不重叠 | 2.08%~5.20%，0/8 通过 | 重叠不是主因 |

关键观察：

- **主循环没有空转**：空闲期 `WaitEventTimeout(500)` 正常阻塞，1.5s 测量只有 3~4 次循环；
  5s 测量只有 11 次循环；事件数=0、帧增量=0。CPU 不是探测循环、SDL 事件或 GL 重绘造成的。
- **单窗口对照是 0.0000%**；一旦存在第二个顶层 SDL 窗口，哪怕它**没有 GL context**
  （`-child-no-gl`），空闲 CPU 仍会偶发升高。
- **CPU 呈 15.6ms 整刻度**：1.5s 下 1 个 tick ≈ 1.04%，观测值 1.04/2.08/3.12/4.16/5.20/7.29
  正好对应 1/2/3/4/5/7 个 tick；5s 下平均降到 ~1%。这说明更像 OS/驱动的后台工作被记入
  进程 CPU，而不是我们的代码在持续消耗 CPU。
- 线程采样（`-diag-threads`）没有找到稳定的单个长寿命线程与全部 tick 对应；采样本身
  还会创建临时线程、干扰 CPU 判定，所以默认关闭。未能进一步定位到具体驱动线程。

## 结论

1. **多窗口功能成立**：两个 SDL 窗口、两个独立 GL 3.3 core context 可以同时存活并各自
   Swap；事件按 WindowID 路由正确；消息钩子按 HWND 区分正确；子窗口销毁后主窗口仍能重绘。
   “可撕下窗口”的会话/窗口模型在**功能上**可行。
2. **空闲 CPU 判据不成立**：双窗口空闲期的进程 CPU 不能稳定 ≤1.0%。1.5s 窗口典型为
   1.5%~5%（个别 7%），5s 窗口约 0.85%~1.71%。单窗口（G1 单窗口与 B2 重跑）都是 0.0000%。
   触发因素与“第二个顶层窗口”相关；共享 context 能降低出现频率（6/10 通过），但不足以
   作为稳定方案；第二窗口不建 GL context 仍会触发。
3. **F 的边界**：进程正常退出、无崩溃，销毁顺序为子窗口 context/window → 主窗口；
   退出码 1 是因为 D 未过，不是崩溃。
4. **对设计的含义**：如果“常驻空闲 CPU ≈ 0”是硬指标，双窗口（可撕下终端）当前不满足，
   需要把 D 判据的目标从 1.0% 放宽、接受约 1% 的平均开销，或另开探针定位并消除 OS/驱动
   的后台开销。若只关心功能正确性，A/B/C/E 的结果已经支持继续设计，但不应把 D 写成通过。

## 边界与未验证

- 只有一台 Windows 机器、一个 GPU（AMD Radeon）；未测 NVIDIA/Intel/软件渲染，未测
  Linux/macOS。
- CPU 测量是进程级、受 Windows 15.6ms 计时粒度影响；没有 ETW/procmon，线程归因不完整。
  1.5s 测量对单 tick 很敏感（1.04%），5s 测量也有波动。
- 未测长时间空闲（分钟级）、最小化/隐藏窗口、多显示器/DPI 变化、超过 2 个窗口、
  子窗口无边框/工具窗口等窗口标志。
- 共享 context 只验证了“创建时共享”且仍有两个 context；未验证共享纹理/VAO/着色器的
  语义，也未验证共享是否在其它驱动上稳定。
- 探针通过 `SDL_SetWindowsMessageHook` 自绑 Win32 消息钩子（C5 的探针侧临时实现），
  该钩子的长期稳定性不在本探针结论内。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p18_multiwindow.exe .\p18_multiwindow
cd bin
.\p18_multiwindow.exe
```

输出写入 `bin\g1_multiwindow.txt`；退出码 0 = 全部判据通过，1 = 至少一项未过（当前 D 未过）。
默认运行约 4~5 秒。诊断对照：

```
.\p18_multiwindow.exe -single          ← 只建主窗口
.\p18_multiwindow.exe -child-no-gl     ← 子窗口不建 GL context
.\p18_multiwindow.exe -share-context   ← 子 context 与主 context 共享
.\p18_multiwindow.exe -no-warmup       ← 不做连续预热
.\p18_multiwindow.exe -no-hook         ← 不装消息钩子（C 必失败）
.\p18_multiwindow.exe -idle-ms 5000    ← 空闲测量 5 秒
.\p18_multiwindow.exe -diag-threads    ← 打印空闲期线程 CPU（会干扰判定）
```

## 实现备注

- 首次运行（`GL` 绑定早于主 context）报 `GL_GetProcAddress("glGetString") 返回空`；
  已把 `bindGL()` 移到主窗口创建并 current 之后，`validateContext` 再绑定后调用。
- 为了 A 的“各 Swap ≥ 5 次”在自动退出前可重复满足，加了 1200ms 预热；E 因此不能只看
  “主窗口帧数 ≥6”，改为记录子窗口销毁时的主窗口帧数/RESIZED 计数并要求它们增长。
- 1.5s 是 B2 的 1500ms 口径；5s 对照用 `-idle-ms 5000`。D 的 1.0% 判据在 1.5s 下
  只要一个 15.6ms tick 就 1.04%，这是判据本身的量化边界，不应靠改阈值掩盖，故保留 FAIL。
- 诊断开关让本探针可以复现“单窗口/无 GL 子窗口/共享 context/无预热/无钩子”的对照；
  默认关闭，正式判据只跑默认实验。
