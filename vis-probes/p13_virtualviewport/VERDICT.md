# VIS 探针 D2 · 虚拟化视口探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4`；GL 3.3 core 经 `SDL_GL_GetProcAddress` + purego 自绑
**文本中间件**：`github.com/go-gui-org/go-glyph v1.31.0`
**SDL3**：`third_party/SDL3/SDL3.dll`（3.4.18）

## 探针问题（设计文档 §6.5 D2）

10 万行文本，只画视口 ±50 行；测三条死刑线。

## 判决线（设计文档）

按键 < 50ms / 滚动帧 < 33ms / 打开 < 2s。全过 → 编辑器内核绿灯。

## 状态：**PASS（三条死刑线全过 → 编辑器内核绿灯）**

## 实现

- SDL3 + OpenGL 3.3 core 窗口 800×600；`SDL_GL_SetSwapInterval(0)` 关 vsync，
  隔离内核工作耗时（B2 已测得 vsync=1 另加约 16.7ms）；
- 自写最小 batch（与 D1 同构）+ go-glyph（Consolas 16 + SimHei）；
- **10 万行**代码风格文本：
  `func f%06d(x int) int { return x + %d } // 中文注释`；
- 视口 31 行（800×600、LineHeight=18.734、上下各 8px 边距）；
  **布局缓存只覆盖视口 ±50 行**（最多 131 行），每帧只绘制可见的 31 行，
  滚动时只新布局 1 行；
- 三条死刑线：
  1. **打开**：生成 10 万行 + 首帧（布局 81 行 + 绘制 + 呈现）；
  2. **滚动帧**：60 帧，每帧滚动 1 行（布局 1 新行 + 绘制 31 行 + 呈现）；
  3. **按键**：20 次，在第 15 行插入 `x`（`glyph.InsertText` + 重排该行 + 重绘）；
- 计时用 `time.Now()` 墙钟，包含布局/绘制/`glFinish`/`SDL_GL_SwapWindow`；
- 每帧泵 SDL 事件（避免“未响应”，沿用 B2 的教训）。

## 实测结果（2026-12-28 15:11:01）

```
GL_VERSION: 3.3.0 Core Profile Context 25.10.32.04.251216
帧缓冲: 800x600
cellW=8.797 lineHeight=18.734 可见行=31 缓冲=±50
生成 100000 行: 27.47 ms
打开（生成+首帧）: 243.49 ms（首帧新布局 81 行，缓存 81 行）
滚动帧 (60): mean=3.49 p95=5.67 max=8.63 ms；每帧新布局行数 min/max=1/1
按键 (20): mean=2.61 p95=3.86 max=4.51 ms

=== 判定 ===
打开 243.49 ms < 2000ms: true
滚动 max 8.63 ms < 33ms: true（mean=3.49 p95=5.67）
按键 max 4.51 ms < 50ms: true（mean=2.61 p95=3.86）
虚拟化: 缓存 131 行（上限 131），滚动每帧新布局 max=1: true；累计 LayoutText=161 次
PASS：三条死刑线全过 → 编辑器内核绿灯
```

## 结论

| 死刑线 | 判决线 | 实测 | 结果 |
|---|---|---|---|
| 打开 | < 2000 ms | 243.49 ms（生成 27.47 ms + 首帧布局 81 行 + 绘制） | **PASS** |
| 滚动帧 | < 33 ms | mean 3.49 / p95 5.67 / max 8.63 ms | **PASS** |
| 按键 | < 50 ms | mean 2.61 / p95 3.86 / max 4.51 ms | **PASS** |

- **虚拟化成立**：缓存 131 行 = 31 可见 + 2×50 缓冲，正好是上限；
  60 帧滚动每帧只新布局 1 行（min/max=1/1），累计 `LayoutText` 161 次
  （首帧 81 + 滚动 60 + 按键 20）；
- 10 万行生成 27.47 ms，打开总耗时 243.49 ms，远低于 2s；
- 滚动/按键均在 9ms 内（关 vsync），相对 33ms/50ms 判决线有 3.8×/11× 余量；
- 与 B2 的关系：B2 测得 vsync=1 下 `SwapWindow` 本身约 16.3ms、均值 16.7ms
  锁定 60Hz；若把 vsync 计入，滚动帧约 3.5+16.7 ≈ 20ms 仍 < 33ms，
  按键约 2.6+16.7 ≈ 19ms 仍 < 50ms。

## 边界与未验证

- 只测 800×600、Consolas 16、10 万行、单行长度 ~55 字符；
- 未测超长行（10 万字符一行）、软换行、折叠、语法高亮；
- 未测 CJK 混合行的真实渲染（文本含中文注释，但布局只测了视口行）；
- 未测多视口/多标签、未测鼠标选择/拖拽滚动；
- 未测 resize/DPI 变化；未测真实 D3D 后端；
- 打开时间不含读盘（文本在内存生成），真实文件打开需另测；
- 未测 10 万行以上的规模（如 100 万行）。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p13_virtualviewport.exe .\p13_virtualviewport
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
cd bin
.\p13_virtualviewport.exe
```

可选参数：`-lines 100000`、`-scroll-frames 60`、`-key-frames 20`。

输出写入 `bin\d2_viewport.txt`；汇总写入 exe 同目录 `d2_summary.txt`。

## 实现备注

- 布局缓存 `map[int]glyph.Layout`，滚动时删除窗口外行、只为新进入窗口的行
  调 `LayoutText`；每帧 `DrawLayout` 只画可见的 31 行；
- 按键路径：`glyph.InsertText(line, cursor, "x")` → 更新该行缓存 →
  重绘一帧；
- 计时：`t0 := time.Now()` … `draw()`（含 `glFinish` + `SDL_GL_SwapWindow`）；
- 关 vsync：`sdl.GL_SetSwapInterval(0)`，避免 16.7ms 的刷新周期掩盖内核耗时。
