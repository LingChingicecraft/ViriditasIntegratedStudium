# VIS 探针 C1 · go-glyph 验收探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，CGO_ENABLED=0
**文本中间件**：`github.com/go-gui-org/go-glyph v1.31.0`
**依赖**：`go-text/typesetting v0.3.5`、`rivo/uniseg v0.4.7`、`golang.org/x/image v0.48.0`、`golang.org/x/text v0.44.0`
**字体**：Consolas、Consolas Bold、SimHei、Microsoft YaHei、SimSun（系统字体）

## 探针问题（设计文档 §6.4 C1）

go-glyph 是否可作为 VIS 的文本中间件，四项验收：

1. CJK shaping 正确性；
2. rasterization→atlas 打包接口是否够用；
3. editing API 能否支撑编辑器骨架；
4. v0.x API 稳定度。

## 判决线（设计文档）

四项全过 → 采用 go-glyph；任一崩 → 降档 `go-text/typesetting + x/image/vector` 自拼（成本 +1~2 周，不锁死项目）。

## 状态：**PASS（四项全过 → 采用 go-glyph）**

## 实现

- 不建窗口、不依赖 GPU：探针实现一个 recording `DrawBackend`
  （NewTexture / UpdateTexture / DeleteTexture / DrawTexturedQuad / DrawFilledRect /
  DrawTexturedQuadTransformed / DPIScale），并实现可选扩展
  `RectTextureUpdater`（UpdateTextureRect）与 `TransformedFillBackend`。
- 通过 `glyph.NewTextSystem(backend)` + `AddFontFile` 注册系统字体；
  以 ASCII 字体（Consolas 16）的 advance 作为网格单元宽度
  `cellW = 8.7969`，`LineHeight = 18.7344`，`CellWidth = cellW`、`CellHeight = LineHeight`。
- 纯 Go、可进 CI：`CGO_ENABLED=0 go build`，运行不依赖 SDL/GL。

## 实测结果（2026-12-28 14:12）

```
ResolveFontName("Consolas 16") = "Consolas"
ResolveFontName("SimHei 16")   = "SimHei"
ResolveFontName("Sans 16")     = "Segoe UI"
网格单元: cellW=8.7969  LineHeight=18.7344  Ascender=11.8828 Descender=4.1172

--- ① CJK shaping 正确性 ---
  "你好世界": glyphs=4 width=70.375 (期望 8 cells)
  "日本語":   glyphs=3 width=52.781 (期望 6 cells)
  "a中b":     glyphs=3 width=35.188 (期望 4 cells)
  "abc中文def": glyphs=8 width=87.969 (期望 10 cells)
① CJK shaping: true（99 检查，0 失败）

--- ② rasterization→atlas 打包接口 ---
  DrawLayout+Commit: textures=1 uploads=0 rectUploads=1 quads=10 pages=1
  InsertBitmap: cg={X:1 Y:59 Width:8 Height:8 Left:2 Top:2 Page:0} page=0 reset=false
  小 atlas(128x128) + 400 CJK: pages=1 textures=5 quads=400
② rasterization→atlas: true（442 检查，0 失败）

--- ③ editing API ---
③ editing API: true（28 检查，0 失败）

--- ④ v0.x API 稳定度 ---
  build info: go-glyph="v1.31.0" CGO_ENABLED="0"
④ API 稳定度: true（3 检查，0 失败）

=== 判定 ===
① CJK shaping: true
② rasterization→atlas: true
③ editing API: true
④ API 稳定度: true
PASS：四项全过 → 采用 go-glyph
```

### ① CJK shaping

- `你好世界` 4 glyphs、`日本語` 3 glyphs、`a中b` 3 glyphs、`abc中文def` 8 glyphs；
- 所有 `GlyphID != 0`（无 .notdef），advance 为正；
- 每个 ASCII 字符 1 cell、每个 CJK 字符 2 cells（`CellWidth = ASCII advance` 时
  精确等于 2×cellW）；`GetCharRect` 的 x/width 与列号逐项一致；
- 位置单调递增，`sum(advance) == Layout.Width`，`TextWidth == Layout.Width`；
- 99 项检查 0 失败。

### ② rasterization→atlas

- `DrawLayout + Commit`：创建 1 个 atlas 纹理，产生 10 个 `DrawTexturedQuad`，
  走 `RectTextureUpdater` 路径（`rectUploads=1`，`uploads=0`），
  Commit 后 page 的 Dirty 被清除；
- 所有 quad 的 src 矩形都在对应纹理页内，dst 尺寸为正；
- `InsertBitmap(8×8, left=2, top=2)` 成功：`CachedGlyph{X:1,Y:59,Width:8,Height:8,Page:0}`，
  reset=false；`SwapAndUpload` / `UploadDirtyRects` 正常；
- 小 atlas（128×128）+ 400 个 CJK 字符：pages=1、textures=5、quads=400，
  全部 quad 合法（该 atlas 按需增长高度，未触发多页；接口可用）；
- 442 项检查 0 失败。

### ③ editing API

- `InsertText`、`DeleteBackward`（按字素删除“界”）、`DeleteForward`、
  `GetSelectedText("世界")`、`InsertReplacingSelection`、`DeleteSelection`、
  `CutSelection` 全部正确；
- `UndoManager`：RecordMutation → Undo → Redo 往返正确；
- `CompositionState`：`HandleMarkedText("nihao",5,0)` 后 `IsComposing=true`、
  `PreeditText="nihao"`、`CursorOffset=5`、`CompositionBounds` 可用、`Commit()=="nihao"`；
- Layout 查询：`GetCharRect`（世 width=2×cellW）、`HitTest`、`GetCursorPos`、
  `GetSelectionRects`（总宽 4×cellW）、`MoveCursorRight/Left`、
  `MoveCursorWordRight`、`GetWordAtIndex`、`GetParagraphAtIndex`、
  `GetValidCursorPositions` 全部通过；
- 28 项检查 0 失败。

### ④ API 稳定度

- build info 实测 `go-glyph="v1.31.0"`、`CGO_ENABLED="0"`；
- 本探针使用并编译通过的 API 覆盖：CJK shaping、atlas（含 `RectTextureUpdater`）、
  editing、layout queries；
- **与设计文档不一致之处**：风险表仍写“go-glyph 为 v0.x，API/覆盖面未定”，
  实测模块已是 **v1.31.0**（>=1.0.0，semver 主版本稳定，MIT 许可）；
  仓库较新（GitHub 4 stars、2026-12-22 仍有推送、版本迭代快）属于工程风险，
  不是接口缺失；
- 3 项检查 0 失败。

## 结论

**PASS（四项全过）** → 按设计文档采用 go-glyph 作为 VIS 文本中间件。

- 当前 `go.mod` 固定 `github.com/go-gui-org/go-glyph v1.31.0`；
- 探针纯 Go、`CGO_ENABLED=0`，可进 CI；
- 需要记住：go-glyph 的 `CellWidth` 只影响网格/fallback 拟合，ASCII 的 cell
  宽度应取 ASCII advance；C2 会进一步验证中英混排、tab 与零宽字符。

## 边界与未验证

- 只在 Windows x64 + Consolas/SimHei/Microsoft YaHei/SimSun 上验证；
- 未测真实 GPU 后端（backend/gpu 等，含 cgo 的可选后端）——本探针只用
  recording backend，验证的是 go-glyph 核心（shaping/layout/atlas/editing）；
- 未测 WASM / Linux / macOS 路径；
- 未测 emoji、竖排、富文本、gradient、stroke 等扩展特性；
- 版本固定 v1.31.0；后续升级需重跑本探针。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p10_goglyph.exe .\p10_goglyph
cd bin
.\p10_goglyph.exe
```

输出写入 `bin\c1_goglyph.txt`；汇总写入 exe 同目录 `c1_summary.txt`。

## 实现备注

- go-glyph 的 `DrawBackend` 接口要求实现 7 个方法；`RectTextureUpdater` 与
  `TransformedFillBackend` 是可选扩展，本探针实现它们以验证 mid-frame
  子矩形上传与旋转填充路径。
- `GlyphAtlas.InsertBitmap` 的第二个返回值是 **resetOccurred**（不是 ok），
  探针按此语义使用。
- `TextStyle.FontName` 是 Pango 风格描述（如 `"Consolas 16"`）；
  `AddFontFile` 会注册字体族，`ResolveFontName` 可查实际解析结果。
