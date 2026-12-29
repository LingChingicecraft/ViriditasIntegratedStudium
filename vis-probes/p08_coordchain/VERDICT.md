# VIS 探针 A6 · 坐标链探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4`
**SDL3**：`third_party/SDL3/SDL3.dll`（3.4.18）
**GL**：3.3.0 Core Profile Context 25.10.32.04.251216（runtime binding via `SDL_GL_GetProcAddress` + purego）

## 探针问题（设计文档 §6.2 A6）

y 方向翻转、DPI 缩放换算，纯算术验证。

## 判决线（设计文档）

400/400 网格钉死，读回与算术一致；**进 CI**（编辑器 UI 永处于 dst.b=0 掩盖区，
该类错误不会自然现身，必须主动测）。

## 状态：**PASS（400/400 网格 + 40/40 DPI 算术 + 9/9 GL 读回；`-arithmetic-only` 可进 CI）**

## 实现

按 C++ 侧《坐标系链条》复刻（`space/rect.hpp` 的 `from_rects` 与
`space/viewport.hpp` 的 `framebuffer_box_for`）：

- **逻辑坐标**：中心原点、+y 向上；render 矩形 `{-w/2, -h/2, w, h}`。
- **窗口坐标**：左上原点、+y 向下（`rect.b` 是“距窗口顶”）。
- **帧缓冲坐标**：左下原点、+y 向上（GL 规范）。
- 两次 y 翻转：
  1. `from_rects`：`m11 = -s.y`，`m12 = dst.b + src.top()*s.y`；
  2. `framebuffer_box_for`：`y = fb_h − (b + h)`（`b` 为窗口坐标的“距顶”）。

探针分三部分：

1. **坐标链纯算术网格**：4×4 个 render 尺寸 × 5×5 个窗口尺寸 = **400 组**。
   每组检查：x 映射、逻辑上→窗口 y=0 / 逻辑下→窗口 y=wh（+y 向下）、
   `m11 < 0`、5 个点的往返、letterbox 视口居中/保持比例/不越界、
   帧缓冲盒上边 `= fb_h − round(b)`、帧缓冲盒不越界、第二次翻转方向（上边 GL 行 >
   下边 GL 行）。
2. **DPI 换算算术**：8 个缩放比例（1.0、1.25、1.5、1.75、2.0、2.25、2.5、3.0）×
   5 组 DIP 尺寸 = **40 组**。检查 `像素 = round(DIP×scale)`、
   `|DIP − 像素/scale| ≤ 0.5/scale`、以及“逻辑→DIP→像素”与“逻辑→像素”等价。
3. **真实 GL 读回**（需桌面会话）：640×480 窗口 + 1920×1080 render 的 letterbox
   （`dst.b = 60`，非零！）；用 scissor + glClear 画 9 个 5×5 红色标记，
   `glReadPixels` 读回整帧，逐像素与算术预测的掩码比较；并检查逻辑上/下方向与
   上标记的镜像行是黑。

## 实测结果（2026-12-28 13:12）

```
--- 1. 坐标链纯算术网格（4×4 render × 5×5 窗口）---
一致: 400/400
示例 1920x1080→640x480: 视口(l=0,b=60,w=640,h=360) 逻辑上(0,+540)→窗口 y=60, 逻辑下(0,-540)→窗口 y=420
  帧缓冲盒: x=0 y=60 w=640 h=360（上边 GL 行=420，下边 GL 行=60）

--- 2. DPI 换算算术（DIP×scale→像素）---
一致: 40/40
示例 1920x1080 @1.5: 像素=2880x1620；@2.0: 3840x2160

--- 3. 运行时窗口/DPI 实测 ---
SDL窗口(点)=640x480  SDL像素=640x480  Win32客户区=640x480
DisplayScale=1.500  PixelDensity=1.000  HIGH_PIXEL_DENSITY=true
像素/窗口比: x=1.000 y=1.000

--- 4. GL 读回 vs 算术预测 ---
GL_VERSION="3.3.0 Core Profile Context 25.10.32.04.251216"
初始 GL_VIEWPORT=(0,0,640,480)
信箱视口(窗口坐标): l=0.0 b=60.0 w=640.0 h=360.0
上标记中心 GL 行=419，其镜像行=60，镜像处为黑=true
整帧像素比较: 不一致=0（预测红像素=225，实际红像素=225）
  m0 逻辑(-400,540) → 帧缓冲中心(186,419)  OK
  m1 逻辑(400,-540) → 帧缓冲中心(453,59)  OK
  m2 逻辑(-900,0) → 帧缓冲中心(20,239)  OK
  m3 逻辑(900,0) → 帧缓冲中心(620,239)  OK
  m4 逻辑(0,0) → 帧缓冲中心(320,239)  OK
  m5 逻辑(-480,270) → 帧缓冲中心(160,329)  OK
  m6 逻辑(480,270) → 帧缓冲中心(480,329)  OK
  m7 逻辑(-480,-270) → 帧缓冲中心(160,149)  OK
  m8 逻辑(480,-270) → 帧缓冲中心(480,149)  OK
标记匹配: 9/9
方向: 逻辑上(+540) GL 行=419，逻辑下(-540) GL 行=59（上应大于下）
y 方向: true
整帧不一致像素: 0，上标记镜像处为黑: true

=== 判定 ===
坐标链网格: 400/400
DPI 算术: 40/40
PASS
```

## 结论

- **400/400 网格钉死**：4×4 render 尺寸 × 5×5 窗口尺寸共 400 组组合全部一致，
  包括非零 `dst.b` 的 letterbox 情形。
- **读回与算术一致**：640×480 帧缓冲、1920×1080 render、`dst.b=60` 的
  letterbox 下，9 个标记的整帧像素比较 0 不一致（预测红像素 225 = 实际 225）；
  逻辑上标记落在 GL 行 419，逻辑下落在 GL 行 59（上 > 下），上标记的镜像行 60
  为黑。
- **DPI 换算**：40/40 组（1.0~3.0 倍缩放）算术一致。
- **运行时 DPI 观察**：本机 `DisplayScale=1.500`，但
  `SDL窗口(点)=SDL像素=Win32客户区=640x480`（`HIGH_PIXEL_DENSITY=true` 也不改变），
  像素/窗口比 = 1.000 —— 与 A3/日记 B6“Windows 上 SDL_GetWindowSize ≡
  SDL_GetWindowSizeInPixels”一致；DPI 缩放只存在于算术层，运行时尺寸不体现。
- **进 CI**：`-arithmetic-only` 不建窗口、不建 GL，只跑 1、2 部分，退出码 0，
  可直接进 CI；完整模式需要桌面会话。

## 边界与未验证

- GL 读回只测了 640×480 一个窗口尺寸、1920×1080 一个 render 尺寸；
  其余组合由纯算术网格覆盖（不经过 GL）。
- 未测窗口 resize 后的坐标链（帧缓冲尺寸变化时的读回）。
- 未测 fractional DPI（如 1.25/1.75）的**真实**窗口（本机显示缩放为 150%，
  且 SDL 窗口尺寸不随缩放变化）；这些只在纯算术网格里验证。
- 未测 D3D/其他渲染后端；GL 读回只验证 GL 3.3 core。
- “400/400”按日记的 4×4 render × 5×5 窗口 = 400 组组合解释，不是 400×400 像素网格。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p08_coordchain.exe .\p08_coordchain
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
cd bin
.\p08_coordchain.exe                    ← 纯算术 + GL 读回（需桌面）
.\p08_coordchain.exe -arithmetic-only   ← 只跑纯算术（CI）
```

输出写入 `bin\a6_coordchain.txt`；汇总写入 exe 同目录 `a6_summary.txt`。

## 实现备注

- GL 入口用 `SDL_GL_GetProcAddress` + `purego.RegisterFunc` 自绑（与 B1 相同）：
  glGetString / glGetIntegerv / glGetError / glViewport / glScissor / glEnable /
  glDisable / glClearColor / glClear / glFinish / glReadPixels。
- 标记用 scissor + glClear 画（不需要 shader）；`glReadPixels` 的 y 从底部起，
  与帧缓冲坐标一致。
- 第一版标记验证用了“每个标记中心的镜像必须为黑”，但对称摆放时镜像会落到
  另一个标记或自己身上，产生假 FAIL；已改为**整帧预测掩码逐像素比较**，并把
  上/下标记错开 x（上 -400、下 +400），镜像检查只用于上标记。
- `glGetError` 已绑定但本探针未使用（保留供后续扩展）。
