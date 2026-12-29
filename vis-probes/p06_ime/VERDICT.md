# VIS 探针 A4 · IME 合成探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4`
**SDL3**：`third_party/SDL3/SDL3.dll`（3.4.18）
**SDL3_ttf**：`third_party/SDL3_ttf/SDL3_ttf.dll`（3.2.2）
**输入法**：前三轮为搜狗拼音 16.10.0.6125 + 小鹤双拼；第四轮为微软拼音

## 探针问题（设计文档 §6.2 A4 —— 全清单唯一无前朝实测数据的盲区）

`SDL_EVENT_TEXT_EDITING` 在 Go 绑定下的合成事件完整性；`SDL_SetTextInputArea`
候选框定位；中文/日文合成期不丢字。

## 判决线

合成期文本完整、候选框跟光标、提交无误。

## 状态：**PASS（微软拼音：合成事件、提交、候选框跟随全部通过）；搜狗 TSF 只送 RESULTSTR（环境限制）**

## 第一轮（2026-12-28 09:27，搜狗 + 小鹤双拼，未设 SDL_IME_IMPLEMENTED_UI）

输入 `啊你说得对但是我没有日文输入法`（15 个汉字）：

```
[INPUT] text="啊"
[INPUT] text="你"
...（共 15 条，每条 1 个字）
TEXT_EDITING 事件=0  TEXT_INPUT 事件=15
```

- 提交 15/15 正确；
- 每条 `TEXT_INPUT` 只带 1 个字；
- 合成期 0 个 `TEXT_EDITING`：默认 `none` 下 SDL 用原生 IME UI，不发 EDITING；
- 本机没有日文输入法，日文路径未测。

## 第二轮（2026-12-28 09:36，搜狗 + 小鹤双拼，已设 composition）

```
SDL_IME_IMPLEMENTED_UI="composition"（在 SDL_Init 之前设置）
[INPUT] text="你好"
[INPUT] text="世界"
[INPUT] text="啊啊啊啊"
TEXT_EDITING 事件=0  TEXT_INPUT 事件=3
```

- 设了 `composition` 后仍 0 个 `TEXT_EDITING`；
- 三条 INPUT 每条是整词；
- 使用者反馈：“主窗口依然是黑的，没有出现任何内容”。

## 第三轮修正（renderer + SDL3_ttf + Windows 消息钩子）

- **黑屏原因**：前两版探针只建窗口，没有 renderer、没有画任何像素。已加
  SDL3 2D renderer（`direct3d11`）和 SDL3_ttf（3.2.2，系统黑体 26pt），每帧绘制
  深色背景、输入区蓝框、标题、计数、“合成: …”“提交: …”两行中文。
- **消息钩子**：`SDL_SetWindowsMessageHook` 统计 `WM_IME_SETCONTEXT /
  STARTCOMPOSITION / COMPOSITION / ENDCOMPOSITION / NOTIFY / CHAR / REQUEST`，
  并记录 `WM_IME_COMPOSITION` 的 lParam（前 8 个原值）。
  （第三轮时 GCS 常量误写为 0x0001 / 0x0008；第四轮后已修正为
  `GCS_COMPSTR=0x0008`、`GCS_RESULTSTR=0x0800`，并重新编译。）
- 冒烟：`Renderer: direct3d11`、`SDL3_ttf 版本: 3.2.2`、`字体: simhei.ttf（26pt）`、
  `TextInputArea 回读: rect=(100,100,600,40) cursor=5`、`TextInputActive=true`；
  截图目视渲染正常，黑屏消除。

## 第三轮人工测试（2026-12-28 12:25，搜狗 + 小鹤双拼）

```
TEXT_EDITING 事件=0  TEXT_INPUT 事件=12
提交文本: 啊 | 你说得对 |   |   | 啊啊 | 舔舔舔 |   |   |   |   | 噢噢噢噢 | 齁哦哦哦哦
WM_IME_STARTCOMPOSITION=6  WM_IME_COMPOSITION=6  WM_IME_ENDCOMPOSITION=6
WM_IME_NOTIFY=73
前 6 个 WM_IME_COMPOSITION lParam: 0x800 0x800 0x800 0x800 0x800 0x800
```

- 6 个 lParam 全是 **0x800 = `GCS_RESULTSTR`**，没有 `GCS_COMPSTR`（0x0008）；
- 6 次整词提交 ↔ 6 条 `WM_IME_COMPOSITION`；6 个空格是普通 `WM_CHAR`；
- 结论：**搜狗 TSF 只把最终结果送给窗口，不送合成串**；SDL 的 IMM32 路径拿不到
  `GCS_COMPSTR`，`TEXT_EDITING=0` 是必然结果。
- 小鹤双拼只是按键→拼音映射，与是否发 `GCS_COMPSTR` 无关。

## 第四轮人工测试（2026-12-28 12:37，微软拼音）

```
TEXT_EDITING 事件=37  TEXT_INPUT 事件=7
最大合成长度=8  空合成事件=7
提交文本: 假如 | 我 | 使用 | 的 | 是 | 微软 | 拼音
合成序列: j → ji → jia → jia'r → jia'ru →  → w → ... → shi'yong →  → ... → pin'yin →
WM_IME_STARTCOMPOSITION=7  WM_IME_COMPOSITION=36  WM_IME_ENDCOMPOSITION=6
WM_IME_NOTIFY=67
前 8 个 WM_IME_COMPOSITION lParam: 0x1b8 ×6, 0x1c00, 0x1b8
```

- `0x1b8` = `GCS_DELTASTART(0x100) | GCS_CURSORPOS(0x80) | GCS_COMPCLAUSE(0x20) |
  GCS_COMPATTR(0x10) | GCS_COMPSTR(0x08)` ⇒ 带 `GCS_COMPSTR`；
- `0x1c00` = `GCS_RESULTCLAUSE(0x1000) | GCS_RESULTSTR(0x800) |
  GCS_RESULTREADCLAUSE(0x400)` ⇒ 带 `GCS_RESULTSTR`；
- 36 条 `WM_IME_COMPOSITION`：修正前错误计数可反推 30 条带 0x0008（`GCS_COMPSTR`）；
  与 7 次提交对齐，约 7 条带 `GCS_RESULTSTR`（其中 1 条可能与 COMPSTR 同消息）。
  修正常量后应显示 `compstr≈30`、`resultstr=7`；
- **微软拼音下 `TEXT_EDITING` 正常到达**，覆盖 7 个词的完整拼音过程
  （如 `j→ji→jia→jia'r→jia'ru` → 提交“假如”），提交 7/7 正确；
- 7 条空合成事件对应每次提交前的清空；`STARTCOMPOSITION=7`、`ENDCOMPOSITION=6`
  （最后一个会话结束时程序到时/未收到 END，不影响结论）。

## 判决线核对

| 判决项 | 结果 | 证据 |
|---|---|---|
| 合成期文本完整 | **PASS（微软拼音）** | 37 条 `TEXT_EDITING`，最大长度 8，序列连续，提交前清空 |
| 提交无误 | **PASS** | 7/7 个词到达，顺序正确 |
| 候选框跟光标 | **PASS（人工目视，2026-12-28 20:33）** | 微软拼音输入时黄色竖线随合成串右移，候选框贴着竖线出现；截图见 `a4_candidate_follow.png`。该轮日志：`TEXT_EDITING=22`、`TEXT_INPUT=2`、最大合成长度 21、`GCS_COMPSTR=19`、`GCS_RESULTSTR=2`、`随合成更新=23`、`[AREA] cursor` 从 78 递增到 351 再回 78 |
| 日文路径 | 未测 | 本机无日文输入法 |

## 候选框跟随（2026-12-28 修改）

原探针只在启动时固定调用一次 `SetTextInputArea(100,100,600,40)`、cursor=5，光标不动，
所以“候选框跟随”无从验证。现改为：

- `uiState.inputRect` 记住输入区矩形；每帧在事件处理之后调用 `updateCursor(ui)`；
- cursor = “合成: <合成串>”的 `TTF_MeasureString` 宽度（含前缀，光标在整段文字之后），
  只在变化时调用 `SetTextInputArea(&rect, int32(cursor))`；
- 窗口里画一条黄色竖线表示当前 cursor（x = 100 + cursor），候选框应出现在这条线附近；
- 日志打印 `[AREA] cursor=…（合成长度 N）`，小结与 `a4_summary.txt` 增加
  `areaUpdates` / `lastCursor`。

SDL 侧路径（读 SDL3 3.4.18 源码确认）：`SDL_SetTextInputArea` →
`WIN_UpdateTextInputArea` → `IME_SetTextInputArea` → `ImmSetCompositionWindow` +
`ImmSetCandidateWindow`（IMM32）。因此：

- 走 IMM32 的输入法（微软拼音兼容层）大概率会跟随；
- 只走 TSF、不读 IMM32 的输入法（搜狗）连 `GCS_COMPSTR` 都不送，候选框更不会跟随；
- 这条结论只对“遵守 IMM32 的输入法”有意义；对搜狗类输入法的回退（原生 IME UI /
  只处理 `TEXT_INPUT`）不变。

冒烟（2026-12-28 20:09:25，官方 SDL3 3.4.18 + `-seconds 3`，未输入）：
`SetTextInputArea 成功=1 失败=0 随合成更新=1 最后 cursor=78`，`[AREA] cursor=78（合成长度 0）`
——启动后从 cursor=5 更新到“合成: ”前缀宽度 78，逻辑生效；真实输入跟随见下节人工目视结果。

## 人工目视结果（2026-12-28 20:33，微软拼音）

使用者用微软拼音输入 `去`、`分为五个`，并用一段长拼音（`e'f'ge'g'ge'g'we'ge'g`，21 个字符）
测试长合成串。截图 `a4_candidate_follow.png` 显示：合成串显示在输入区里，黄色光标竖线紧贴
合成串末尾，微软拼音候选框（“1 二发哥哥哥哥为各个 2 二分 3 而非 4 俄方 …”）出现在竖线
正下方并随合成串变长右移。使用者确认“应该符合预期”。

该轮日志（`bin\a4_ime.txt`，20:33:19 开始）：

```
TEXT_EDITING 事件=22  TEXT_INPUT 事件=2  TEXT_EDITING_CANDIDATES 事件=0
最大合成长度=21  空合成事件=3
SetTextInputArea 成功=1  失败=0  随合成更新=23  最后 cursor=78
提交文本: 去 | 分为五个
WM_IME_COMPOSITION 中 GCS_COMPSTR=19  GCS_RESULTSTR=2
[AREA] cursor: 78 → 91 → 117 → 143 → 156 → 182 → 208 → 221 → 247 → 273 → 286 → 312 → 325 → 351 → 78
```

- 光标从 78（“合成: ”前缀）一路递增到 351（21 字），提交后回到 78；
- 22 条 `TEXT_EDITING` 对应 19 条 `GCS_COMPSTR` + 3 条空合成清屏，2 条提交对应 2 条
  `GCS_RESULTSTR`，计数自洽；
- `[AREA]` 更新 23 次 = 初始 1 次 + 22 次变化（同宽度重复时去重，属设计内）；
- 候选框是输入法自己绘制的窗口，探针只能证明 API 调用、参数、时机正确；位置正确性由
  这次人工目视确认。

## 搜狗 TSF 的边界（2026-12-28 20:25 那轮）

使用者最初用搜狗输入，日志显示 `TEXT_EDITING=0`、`TEXT_INPUT=62`、
`WM_IME_COMPOSITION` 3 次全是 `0x800`（`GCS_RESULTSTR`）、`GCS_COMPSTR=0`，
`[AREA]` 只有初始 1 次。搜狗 TSF 不走 SDL 的 IMM32 合成路径、不送 `GCS_COMPSTR`，
`SetTextInputArea` 对它的自绘候选框无效——这是输入法侧行为，不是探针或绑定问题。
结论仍为：VIS 若依赖 `TEXT_EDITING`，必须为搜狗这类 TSF-only 输入法准备回退。

## 关键结论

- **SDL 3.4.18 + go-sdl3 v0.1.4 的 `TEXT_EDITING` 链路正常**：微软拼音下
  `GCS_COMPSTR` → `TEXT_EDITING` 完整到达，go-sdl3 的 `TextEditingEvent`
  （`Text/Start/Length`）读取正确。
- **输入法差异**：搜狗（TSF，SogouTSF.ime/SogouTSF.dll 16.10）只发
  `GCS_RESULTSTR`；微软拼音会发 `GCS_COMPSTR`。这是 IME/TSF 兼容层行为，
  不是 go-sdl3 或探针问题。
- **对 VIS 的启示**：若 VIS 依赖 `SDL_EVENT_TEXT_EDITING` 做内联合成，必须为
  搜狗这类只发结果串的输入法准备回退（原生 IME UI 或只处理 `TEXT_INPUT`）。
- **`TEXT_INPUT` 粒度不稳定**：第一轮逐字（15 事件）、第二轮整词（3 事件）、
  第三轮整词（6 词 + 6 空格）、第四轮整词（7 词）⇒ 必须按事件追加，不能假设
  “一个事件 = 一个字/一个词”。

## 实现备注

- go-sdl3 的 `TextEditingEvent` 字段是 `Text string` / `Start int32` / `Length int32`
  （不是方法）；`TextInputEvent.Text` 为 `string`。
- `SDL_SetTextInputArea`（SDL3 新名字，替代旧 `SDL_SetTextInputRect`）已在
  go-sdl3 绑定中存在（`window.SetTextInputArea(rect, cursor)`）。
- go-sdl3 已有 `HINT_IME_IMPLEMENTED_UI` 常量与 `EVENT_TEXT_EDITING_CANDIDATES` 枚举。
- SDL3_ttf 绑定在 `github.com/Zyko0/go-sdl3/ttf`：`LoadLibrary` → `Init` →
  `OpenFont` → `CreateRendererTextEngine` → `CreateText` → `DrawRenderer`；
  本机 3.2.2 + 系统黑体可用（CGO_ENABLED=0）。
- 探针新增参数：`-ttfdll`（默认 exe 同目录 `SDL3_ttf.dll`）、`-font`（默认系统黑体/雅黑）。
- 2026-12-28 新增 `updateCursor`：每帧在事件处理后调用，用 `Font.MeasureString("合成: "+合成串)`
  算 cursor，变化时调用 `SetTextInputArea`；`stats.areaUpdates`/`lastCursor` 写入日志与
  `a4_summary.txt`。窗口里画黄色竖线表示 cursor。
- `SDL_SetWindowsMessageHook` 自绑方式：`syscall.LoadLibrary` + `GetProcAddress`
  + `purego.RegisterFunc` + `syscall.NewCallback`（与 p04 相同）。
