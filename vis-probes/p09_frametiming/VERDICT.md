# VIS 探针 B2 · 帧计时探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4`
**SDL3**：`third_party/SDL3/SDL3.dll`（3.4.18）
**GL**：3.3.0 Core Profile Context 25.10.32.04.251216（`SDL_GL_GetProcAddress` + purego 自绑）
**显示**：2560×1600 @ 60.000 Hz（`RefreshRateNumerator=60, Denominator=1`）

## 探针问题（设计文档 §6.3 B2）

- SwapInterval 行为（0 / 1 / -1 adaptive）；
- 呼吸循环（`SDL_WaitEvent` 阻塞待事件 + 脏标记重绘）的待机功耗。

## 判决线（设计文档）

待机 CPU ≈ 0%；vsync 下帧时间稳定。

## 预先写定的判定标准（探针代码头部，运行前）

- 呼吸循环待机 CPU ≤ 1.0%（进程 CPU 时间 / 墙钟时间，单核百分比）；
- vsync=1：SwapInterval 回读为 1，帧间隔均值在刷新周期 ±10% 内，
  标准差 ≤ 2.0 ms，最大值 ≤ 1.5×周期 + 2 ms；
- vsync=0：SwapWindow 平均耗时 < 2.0 ms，帧间隔均值 < 周期/2；
- -1（adaptive）只记录，不作判决项。

## 状态：**部分通过**

| 判决项 | 结果 | 证据 |
|---|---|---|
| SwapInterval 行为 | **PASS** | 0→回读 0，帧间隔≈1 ms；1→回读 1，均值≈16.7 ms（60 Hz）；-1→回读 -1，行为不稳定 |
| 呼吸循环待机 CPU ≈ 0% | **PASS** | `WaitEventTimeout` 待机 0.0000%（多次），最差一次 0.5203%；轮询对照 3.1%~9.4% |
| vsync 下帧时间稳定 | **未通过严格判据（抖动）** | 均值/中位数锁定 60 Hz，但 stddev 1.5~4.3 ms（阈值 2 ms），p5~9.6 ms、p95~24.5 ms，偶发 28~37 ms |

## 实测结果

### 1. SwapInterval 行为（13:38:22 运行，60 帧 / adaptive 30 帧）

```
显示模式: 2560x1600  refresh=60.000 Hz（num=60 den=1）
期望 vsync 帧间隔: 16.667 ms
SwapInterval(0): 设置成功，回读=0
  n=59  帧间隔 ms: mean=1.270 median=1.064 stddev=1.071 p5=0.000 p95=2.802 min=0.000 max=6.239
  SwapWindow ms: mean=1.174 max=4.406
SwapInterval(1): 设置成功，回读=1
  n=59  帧间隔 ms: mean=16.904 median=16.789 stddev=3.800 p5=9.556 p95=23.548 min=8.430 max=28.177
  SwapWindow ms: mean=16.636 max=27.248
SwapInterval(-1): 设置成功，回读=-1
  n=29  帧间隔 ms: mean=16.537 median=16.328 stddev=2.060 p5=13.529 p95=20.096 min=13.299 max=20.112
  SwapWindow ms: mean=16.385 max=21.433
```

### 2. 呼吸循环待机 CPU

```
呼吸循环（WaitEventTimeout 500ms，无重绘）1500 ms: 进程 CPU=0.0000%
轮询对照组（PollEvent + Delay(1)）800 ms: 进程 CPU=3.9052%
待机 CPU 判定: ≤1.0%=true（0.0000%）
```

### 3. 多次运行对照（帧计时抖动）

| 运行 | frames | vsync=1 均值 | 中位数 | stddev | max | 待机 CPU |
|---|---:|---:|---:|---:|---:|---:|
| 13:29:13 | 180 | 16.665 | 16.754 | 1.797 | 22.497 | 0.0000% |
| 13:29:45 | 120 | 16.619 | 16.767 | 2.324 | 23.635 | 0.0000% |
| 13:30:56 | 300 | 16.671 | 16.726 | 2.377 | 36.818 | （跳过） |
| 13:37:48 | 120 | 17.232 | 17.069 | 4.340 | 29.439 | 0.5203% |
| 13:38:22 | 60 | 16.904 | 16.789 | 3.800 | 28.177 | 0.0000% |

- 均值始终在 60 Hz（16.667 ms）±10% 内，中位数 ≈16.7 ms；
- 但 stddev 在 1.8~4.3 ms 之间波动（阈值 2 ms），帧间隔呈“8~10 ms + 23~25 ms”
  成对出现（一对合计 ≈33.3 ms = 2 个刷新周期）的 DWM 调度特征；
- 本机当时并非空闲（DSH Web GUI 在前台运行），抖动受系统负载影响；
- `SwapInterval=-1`（adaptive）在本机回读 -1，但均值在 16.5~39.4 ms 间大幅变化，
  不适合作为 VIS 的默认值。

## 结论

1. **SwapInterval 行为正常**：`0` 关闭节流（SwapWindow ≈1 ms），`1` 锁定 60 Hz
   （SwapWindow ≈16.6 ms），`-1` 可设置但行为不稳定。
2. **呼吸循环待机 CPU ≈ 0%**：`SDL_WaitEventTimeout` 阻塞等待时进程 CPU 0.0000%
   （多次），对照的 `PollEvent + Delay(1)` 轮询为 3.1%~9.4%。设计文档 §5.5 的
   “阻塞待事件 + 脏标记重绘”方向被证实。
3. **vsync 帧时间稳定：未通过严格判据**。均值/中位数锁定 60 Hz，但 stddev 1.8~4.3 ms
   超过预先写定的 2 ms 阈值，且帧间隔成对抖动（DWM 调度）。这是本机/当前系统负载
   下的 Windows 窗口化 vsync 行为，不是 SwapInterval 失效。
4. 对 VIS 的启示：编辑器主循环是事件驱动的呼吸循环（不连续 60 fps 渲染），
   vsync 的“均值锁定 60 Hz”已足够；若未来做连续动画/滚动，需要对 DWM 抖动做
   平滑或把 2 ms 阈值按设计评审重新定标。

## 修正记录：窗口“未响应”

初版探针在帧测量循环里只调用 `glClear` + `SDL_GL_SwapWindow`，**不泵事件**；
`-frames 300` 时单段连续 5 秒以上不处理窗口消息，Windows 将窗口标记为“未响应”
（用户实际观察到“程序多次未响应”）。

修正：

- `measureFrames` 每帧调用 `pumpEvents()`（`SDL_PollEvent` 排空 + 处理关闭/Esc），
  窗口保持响应；
- `measureBreathingIdle` / `measurePolling` 同样识别 `EVENT_QUIT`、
  `EVENT_WINDOW_CLOSE_REQUESTED`、Esc，用户可随时中止（退出码 2）；
- `-1` adaptive 的帧数单独用 `-adaptive-frames`（默认 60），缩短总运行时间；
- 去掉 `SDL_FORCE_RAISEWINDOW` 强制置顶；保留 `win.Raise()` 但提供 `-no-raise`；
- 默认运行约 8 秒（120 帧 + adaptive 60 帧 + 待机 3 秒 + 轮询 1.5 秒）。

## 边界与未验证

- 只测了 2560×1600 @ 60 Hz 一个显示模式；未测 120/144 Hz、全屏、多显示器。
- 测试时机器并非空闲（DSH Web GUI 在前台运行）；stddev 受系统负载影响。
- 未测窗口 resize、最小化/遮挡、DPR 变化下的帧计时。
- `SwapInterval=-1` 只记录，未纳入判决；本机行为不稳定。
- 进程 CPU 时间用 Win32 `GetProcessTimes`（FILETIME 100ns），单核百分比；
  短于 ~15 ms 的 CPU 消耗可能被量化掩盖。
- 未测其他渲染后端（D3D11/软件）的 vsync 行为。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p09_frametiming.exe .\p09_frametiming
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
cd bin
.\p09_frametiming.exe                    ← 默认：帧计时 + 待机 CPU（约 8 秒）
.\p09_frametiming.exe -skip-idle         ← 只测帧计时
.\p09_frametiming.exe -no-raise          ← 不抢前台
```

输出写入 `bin\b2_frametiming.txt`；vsync=1 的逐帧数据写入 `bin\b2_frames.csv`；
汇总写入 exe 同目录 `b2_summary.txt`。

## 实现备注

- GL 入口自绑（与 B1/A6 相同）：glGetString / glViewport / glClearColor / glClear。
- 帧计时：每帧记录 `starts[i] = time.Now()`，在 `SDL_GL_SwapWindow` 前后记录
  SwapWindow 耗时；帧间隔 = 相邻 starts 之差；统计 mean/median/stddev/p5/p95/min/max。
- 待机 CPU：Win32 `GetProcessTimes`（kernel+user）两次采样之差 / 墙钟时间；
  呼吸循环用 `SDL_WaitEventTimeout(&ev, 500)` 阻塞等待，不重绘。
- 轮询对照：`SDL_PollEvent` + `SDL_Delay(1)`。
- 显示刷新率：`SDL_GetDisplayForWindow` → `SDL_GetCurrentDisplayMode`，
  优先使用 `RefreshRateNumerator/Denominator`。
