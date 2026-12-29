# VIS 探针 C2 · 中英混排探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，CGO_ENABLED=0
**文本中间件**：`github.com/go-gui-org/go-glyph v1.31.0`（C1 已验收）
**字体**：Consolas 16 + SimHei / Microsoft YaHei（系统字体）

## 探针问题（设计文档 §6.4 C2）

等宽代码场景下 CJK 双宽字符、tab、零宽字符 metrics。

## 判决线（设计文档）

行列对齐零错位。

## 状态：**FAIL（原样输入：tab 未展开、ZWJ 非零宽）；调用方展开 tab 且避免 ZWJ 时，ASCII/CJK/ZWSP/ZWNJ/BOM/combining 对齐为 0 错位**

> 2026-12-29 开工评审（设计文档 §9.4）：该结论转为 `internal/text` 的**强制归一化规则**
> ——`\t` 展开到下一个 tab stop、清洗 ZWJ（U+200D）等不可见控制字符、ZWSP/ZWNJ/BOM/
> combining 按探针结果处理；归一化在进入布局/渲染前完成。规则写入包注释与测试，
> 不依赖调用方自觉。

## 实现

- 与 C1 相同：recording `DrawBackend`，不建窗口、不依赖 GPU；
- 以 Consolas 16 的 ASCII advance 为网格单元 `cellW = 8.7969`，
  `CellHeight = LineHeight = 18.7344`，`CellWidth = cellW`；
- 逐字符用 `GetCharRect` 取 x/width，与“列号 × cellW”比较；
- tab 分两种：原样 `\t`（含 `BlockStyle.Tabs`）与调用方展开
  （把 `\t` 替换到下一个 tab stop 的空格）；
- 零宽字符：ZWSP U+200B、ZWNJ U+200C、ZWJ U+200D、BOM U+FEFF、combining U+0301；
- 多行多列：8 行代码风格文本（含 tab、CJK、ZWSP、combining），逐行逐字符检查，
  并检查跨行第 4 列 x 相同。

## 实测结果（2026-12-28 14:13）

```
cellW=8.7969  LineHeight=18.7344
  ASCII "abcdefghij": width=87.969 glyphs=10
1. ASCII 等宽: true
  CJK "中文测试": width=70.375 glyphs=4
2. CJK 双宽: true
  混排 "a中b文c": width=61.578（7 cells）
3. 中英混排列位置: true
  原样 tab: advance=2.969（期望 26.391）；Block.Tabs=[4,8,12] 时 width=20.562（无 Tabs=20.562）
  调用方展开 "a   b": width=43.984（期望 43.984）
4a. tab 内置展开（Block.Tabs）: false
4b. tab 调用方展开: true
  ZWSP "a\u200bb": width=17.594（期望 2 cells） zeroCharRect.w=0.000 ok=true
  ZWNJ "a\u200cb": width=17.594（期望 2 cells） ok=true
  BOM "\ufeffa": width=8.797（期望 1 cell） zeroCharRect.w=0.000 ok=true
  combining "e\u0301": width=8.797（期望 1 cell） ok=true
  ZWJ "a\u200db": width=16.938（期望 2 cells） ok=false
  FAIL: 单独 ZWJ width=18.734（期望 0）
5. 零宽字符 metrics: false
6. 多行多列对齐（tab 已由调用方展开）: true
  原样 tab 行 "    x\t=\t1": width=67.516（tab 未展开 ⇒ 列不对齐）
6b. 原样 tab 行列对齐: false

=== 判定 ===
ASCII 等宽: true
CJK 双宽: true
中英混排列位置: true
tab 内置: false / 调用方展开: true
零宽字符: false
多行多列对齐: true
FAIL：原样输入下存在错位（见上）；调用方展开 tab 且避免 ZWJ 时，ASCII/CJK/ZWSP/ZWNJ/BOM/combining 对齐为 0 错位
```

## 结论

### 通过项

- **ASCII 等宽**：`abcdefghij` 每个字符 advance = cellW = 8.7969，width = 10 cells；
- **CJK 双宽**：`中文测试` 每个字符 advance = 2×cellW = 17.594，width = 8 cells；
  `GetCharRect` 的 x/width 与列号逐项一致；
- **中英混排**：`a中b文c` 的列位置为 0,1,3,4,6，width = 7 cells；
- **ZWSP / ZWNJ / BOM / combining**：advance 0（combining 不推进），
  后续字符仍在正确列；
- **调用方展开 tab 后**：`a   b` 的 b 在 4×cellW，8 行代码文本逐字符对齐，
  跨行同列 x 相同，0 错位。

### 未通过项（go-glyph v1.31.0 的限制）

1. **tab 不展开**：原样 `\t` 的 advance 是字体 tab 字形的 2.969（约 1/3 cell），
   不是到下一个 tab stop（期望 3×cellW=26.391）；`BlockStyle.Tabs` 设为
   `[4,8,12]` 也不改变 width（`glyph.go` 只把 Tabs 计入 layout cache hash，
   layout 实现未使用）。⇒ **编辑器必须自己把 tab 展开成空格**（本探针的
   `expandTabs` 已验证该 workaround 成立）。
2. **ZWJ（U+200D）不是零宽**：单独 ZWJ 的 width=18.734（一个 LineHeight），
   `a\u200db` 的第一个字形 gid=0、advance=8.141（b 落在 8.141 而非 8.797），
   `中\u200d文` 也出现 gid=0/8.797 的异常。⇒ ZWJ 在 go-glyph v1.31.0 下会
   破坏列位置；代码编辑器文本中 ZWJ 极罕见，但若出现必须由调用方剥离或特殊处理。

### 对 VIS 的结论

- **go-glyph 可用于等宽代码编辑器**：CJK 双宽、ASCII 等宽、ZWSP/ZWNJ/BOM/
  combining 的 metrics 正确，调用方展开 tab 后行列对齐 0 错位；
- **必须由编辑器侧承担的两件事**：
  1. tab → 空格展开（go-glyph 不做 tab stop）；
  2. ZWJ 等非常规零宽连接符的清洗/降级（go-glyph 对 ZWJ 处理异常）。
- 因此按设计文档原判决线（原样输入行列对齐零错位）判 **FAIL**；
  若把“编辑器侧展开 tab + 不含 ZWJ”作为前提，则对齐结论为 **PASS（0 错位）**。
  建议设计评审明确 C2 的输入前提。

## 边界与未验证

- 只测 Consolas 16 + SimHei/Microsoft YaHei；其他字体/字号未测；
- 未测 emoji、VS15/VS16、双向文本、竖排、富文本；
- 未测真实 GPU 后端（只验证 go-glyph 核心 layout metrics）；
- `CellWidth` 必须设为 ASCII advance（本探针实测 8.7969）；若直接用字体
  point size 当 cell 宽会错位；
- 未测 resize/DPI 变化下的 metrics（C1/C2 在 1.0 scale 下测）。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p11_mixedtext.exe .\p11_mixedtext
cd bin
.\p11_mixedtext.exe
```

输出写入 `bin\c2_mixedtext.txt`；汇总写入 exe 同目录 `c2_summary.txt`。

## 实现备注

- 零宽字符判定：U+200B（ZWSP）、U+200C（ZWNJ）、U+200D（ZWJ）、U+FEFF（BOM）
  期望 advance 0；combining 用 `unicode.Is(unicode.Mn, r)` 识别，属于前一簇。
- `GetCharRect` 对某些零宽字符（ZWNJ）可能不返回 rect；探针只要求列号不前进、
  后续字符 x 正确。
- tab 展开：`expandTabs(s, 4)` 把 `\t` 替换为到下一个 4 的整数倍列的空格。
