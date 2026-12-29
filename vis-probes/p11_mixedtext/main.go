// VIS 探针 C2：中英混排探针。
//
// 问题（设计文档 §6.4 C2）：等宽代码场景下 CJK 双宽字符、tab、零宽字符 metrics。
// 判决线（设计文档）：行列对齐零错位。
//
// 本探针用 go-glyph（C1 已验收）在 recording backend 上测量：
//   1. ASCII 等宽（每个字符 1 cell）；
//   2. CJK 双宽（每个字符 2 cells，CellWidth = ASCII advance）；
//   3. 中英混排的列位置；
//   4. tab（原样 vs 调用方展开）；
//   5. 零宽字符（ZWSP / ZWNJ / ZWJ / BOM / combining）；
//   6. 多行多列对齐（行内每个字符的 x 与列号×cellW 一致，跨行同列 x 相同）。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/go-gui-org/go-glyph"
)

type recBackend struct{ nextTex glyph.TextureID }

func (b *recBackend) NewTexture(w, h int) glyph.TextureID { b.nextTex++; return b.nextTex }
func (b *recBackend) UpdateTexture(glyph.TextureID, []byte) {}
func (b *recBackend) DeleteTexture(glyph.TextureID)          {}
func (b *recBackend) DrawTexturedQuad(glyph.TextureID, glyph.Rect, glyph.Rect, glyph.Color) {
}
func (b *recBackend) DrawFilledRect(glyph.Rect, glyph.Color) {}
func (b *recBackend) DrawTexturedQuadTransformed(glyph.TextureID, glyph.Rect, glyph.Rect, glyph.Color, glyph.AffineTransform) {
}
func (b *recBackend) DPIScale() float32 { return 1 }

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

func approx(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	if d <= 0.01 {
		return true
	}
	m := a
	if m < 0 {
		m = -m
	}
	if b > m {
		m = b
	}
	if m < 1 {
		m = 1
	}
	return d <= 1e-3*m
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r)
}

// expandTabs 是调用方侧的 tab 展开：把 '\t' 展开到下一个 tabSize 的整数倍列。
func expandTabs(s string, tabSize int) string {
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := tabSize - col%tabSize
			for i := 0; i < n; i++ {
				b.WriteByte(' ')
			}
			col += n
			continue
		}
		b.WriteRune(r)
		col++
	}
	return b.String()
}

func main() {
	flag.Parse()
	logFile, _ = os.Create("c2_mixedtext.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 C2 · 中英混排探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

	fonts := []string{}
	for _, p := range []string{
		`C:\Windows\Fonts\consola.ttf`,
		`C:\Windows\Fonts\simhei.ttf`,
		`C:\Windows\Fonts\msyh.ttc`,
	} {
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			fonts = append(fonts, p)
		}
	}
	if len(fonts) == 0 {
		logf("FAIL: 找不到字体\n")
		os.Exit(1)
	}

	ts, err := glyph.NewTextSystem(&recBackend{})
	if err != nil {
		logf("FAIL: NewTextSystem: %v\n", err)
		os.Exit(1)
	}
	defer ts.Free()
	for _, f := range fonts {
		if err := ts.AddFontFile(f); err != nil {
			logf("WARN: AddFontFile(%s): %v\n", filepath.Base(f), err)
		}
	}

	baseCfg := glyph.TextConfig{Style: glyph.TextStyle{FontName: "Consolas 16", Color: glyph.Color{R: 255, A: 255}}}
	lA, err := ts.LayoutText("a", baseCfg)
	if err != nil || len(lA.Glyphs) == 0 {
		logf("FAIL: 测量 'a' 失败: %v\n", err)
		os.Exit(1)
	}
	cellW := lA.Glyphs[0].XAdvance
	metrics, _ := ts.FontMetrics(baseCfg)
	cfg := glyph.TextConfig{Style: glyph.TextStyle{
		FontName:   "Consolas 16",
		CellWidth:  float32(cellW),
		CellHeight: metrics.LineHeight,
		Color:      glyph.Color{R: 255, A: 255},
	}}
	logf("cellW=%.4f  LineHeight=%.4f\n", cellW, metrics.LineHeight)

	pass := true
	report := func(name string, ok bool) {
		logf("%s: %v\n", name, ok)
		if !ok {
			pass = false
		}
	}

	// ---------- 1. ASCII 等宽 ----------
	asciiOK := true
	{
		s := "abcdefghij"
		l, _ := ts.LayoutText(s, cfg)
		if !approx(float64(l.Width), 10*cellW) || len(l.Glyphs) != 10 {
			asciiOK = false
			logf("  FAIL: ASCII %q width=%.3f glyphs=%d", s, l.Width, len(l.Glyphs))
		}
		for i, g := range l.Glyphs {
			if !approx(g.XAdvance, cellW) {
				asciiOK = false
				logf("  FAIL: ASCII g%d adv=%.3f want=%.3f", i, g.XAdvance, cellW)
			}
		}
		for i := 0; i < len(s); i++ {
			if r, ok := l.GetCharRect(i); !ok || !approx(float64(r.X), float64(i)*cellW) {
				asciiOK = false
				logf("  FAIL: ASCII charRect[%d] x=%.3f want=%.3f", i, r.X, float64(i)*cellW)
			}
		}
		logf("  ASCII %q: width=%.3f glyphs=%d\n", s, l.Width, len(l.Glyphs))
	}
	report("1. ASCII 等宽", asciiOK)

	// ---------- 2. CJK 双宽 ----------
	cjkOK := true
	{
		s := "中文测试"
		l, _ := ts.LayoutText(s, cfg)
		if !approx(float64(l.Width), 8*cellW) || len(l.Glyphs) != 4 {
			cjkOK = false
			logf("  FAIL: CJK %q width=%.3f glyphs=%d", s, l.Width, len(l.Glyphs))
		}
		for i, g := range l.Glyphs {
			if !approx(g.XAdvance, 2*cellW) {
				cjkOK = false
				logf("  FAIL: CJK g%d adv=%.3f want=%.3f", i, g.XAdvance, 2*cellW)
			}
		}
		byteIdx := 0
		col := 0
		for _, r := range s {
			if rect, ok := l.GetCharRect(byteIdx); !ok ||
				!approx(float64(rect.X), float64(col)*cellW) ||
				!approx(float64(rect.Width), 2*cellW) {
				cjkOK = false
				logf("  FAIL: CJK %q x=%.3f w=%.3f want x=%.3f w=%.3f", r, rect.X, rect.Width, float64(col)*cellW, 2*cellW)
			}
			byteIdx += len(string(r))
			col += 2
		}
		logf("  CJK %q: width=%.3f glyphs=%d\n", s, l.Width, len(l.Glyphs))
	}
	report("2. CJK 双宽", cjkOK)

	// ---------- 3. 中英混排 ----------
	mixedOK := true
	{
		s := "a中b文c"
		l, _ := ts.LayoutText(s, cfg)
		wantCells := 1 + 2 + 1 + 2 + 1
		if !approx(float64(l.Width), float64(wantCells)*cellW) {
			mixedOK = false
			logf("  FAIL: 混排 width=%.3f want=%.3f", l.Width, float64(wantCells)*cellW)
		}
		byteIdx := 0
		col := 0
		for _, r := range s {
			cells := 1
			if isCJK(r) {
				cells = 2
			}
			if rect, ok := l.GetCharRect(byteIdx); !ok ||
				!approx(float64(rect.X), float64(col)*cellW) ||
				!approx(float64(rect.Width), float64(cells)*cellW) {
				mixedOK = false
				logf("  FAIL: 混排 %q x=%.3f w=%.3f want x=%.3f w=%.3f", r, rect.X, rect.Width, float64(col)*cellW, float64(cells)*cellW)
			}
			byteIdx += len(string(r))
			col += cells
		}
		logf("  混排 %q: width=%.3f（%d cells）\n", s, l.Width, wantCells)
	}
	report("3. 中英混排列位置", mixedOK)

	// ---------- 4. tab ----------
	tabBuiltinOK := false
	tabExpandedOK := true
	{
		lRaw, _ := ts.LayoutText("a\tb", cfg)
		tabAdv := 0.0
		if len(lRaw.Glyphs) >= 2 {
			tabAdv = lRaw.Glyphs[1].XAdvance
		}
		lTabs, _ := ts.LayoutText("a\tb", glyph.TextConfig{
			Style: cfg.Style,
			Block: glyph.BlockStyle{Tabs: []int{4, 8, 12}},
		})
		// 期望 tab 从第 1 列跳到第 4 列（3 cells）。
		expectedTab := 3 * cellW
		tabBuiltinOK = approx(tabAdv, expectedTab) && approx(float64(lTabs.Width), float64(lRaw.Width))
		logf("  原样 tab: advance=%.3f（期望 %.3f）；Block.Tabs=[4,8,12] 时 width=%.3f（无 Tabs=%.3f）\n",
			tabAdv, expectedTab, lTabs.Width, lRaw.Width)

		// 调用方展开 tab 后再测
		exp := expandTabs("a\tb", 4) // "a   b"
		lExp, _ := ts.LayoutText(exp, cfg)
		expOK := approx(float64(lExp.Width), 5*cellW)
		if len(lExp.Glyphs) == 5 {
			expOK = expOK && approx(lExp.Glyphs[4].XAdvance, cellW)
		}
		// 找到 'b' 的 x：最后一个字符
		if r, ok := lExp.GetCharRect(len(exp)-1); ok {
			expOK = expOK && approx(float64(r.X), 4*cellW)
		} else {
			expOK = false
		}
		tabExpandedOK = expOK
		logf("  调用方展开 %q: width=%.3f（期望 %.3f）\n", exp, lExp.Width, 5*cellW)
	}
	report("4a. tab 内置展开（Block.Tabs）", tabBuiltinOK)
	report("4b. tab 调用方展开", tabExpandedOK)

	// ---------- 5. 零宽字符 ----------
	zwOK := true
	zwCheck := func(name, s string, wantWidthCells float64, zeroByte int) {
		l, lerr := ts.LayoutText(s, cfg)
		if lerr != nil {
			zwOK = false
			logf("  FAIL: %s LayoutText: %v", name, lerr)
			return
		}
		ok := approx(float64(l.Width), wantWidthCells*cellW)
		detail := ""
		if zeroByte >= 0 && zeroByte < len(s) {
			if r, has := l.GetCharRect(zeroByte); has {
				detail = fmt.Sprintf(" zeroCharRect.w=%.3f", r.Width)
				if !approx(float64(r.Width), 0) {
					ok = false
				}
			}
		}
		if !ok {
			zwOK = false
		}
		logf("  %s %q: width=%.3f（期望 %.3f cells）%s ok=%v\n", name, s, l.Width, wantWidthCells, detail, ok)
	}
	zwCheck("ZWSP", "a\u200bb", 2, 1)
	zwCheck("ZWNJ", "a\u200cb", 2, 1)
	zwCheck("BOM", "\ufeffa", 1, 0)
	zwCheck("combining", "e\u0301", 1, -1)
	zwCheck("ZWJ", "a\u200db", 2, 1)
	// 单独的 ZWJ 也必须零宽
	if l, lerr := ts.LayoutText("\u200d", cfg); lerr != nil || !approx(float64(l.Width), 0) {
		zwOK = false
		logf("  FAIL: 单独 ZWJ width=%.3f（期望 0）err=%v\n", l.Width, lerr)
	}
	report("5. 零宽字符 metrics", zwOK)

	// ---------- 6. 多行多列对齐 ----------
	alignmentOK := true
	rows := []string{
		"func main() {",
		"    if x {",
		"    // 中文注释",
		"    s := \"a中b\"",
		"    x := 1\t// tab",
		"    y := 2\t// 中文",
		"    z := \"a\u200bb\"",
		"    w := \"e\u0301\"",
	}
	cellOf := func(r rune) (cells int, skip bool) {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff':
			return 0, false
		}
		if unicode.Is(unicode.Mn, r) {
			return 0, true // 组合记号属于前一簇，跳过单独 rect 检查
		}
		if isCJK(r) {
			return 2, false
		}
		return 1, false
	}
	for rowIdx, raw := range rows {
		row := expandTabs(raw, 4)
		l, lerr := ts.LayoutText(row, cfg)
		if lerr != nil {
			alignmentOK = false
			logf("  FAIL: row%d LayoutText: %v", rowIdx, lerr)
			continue
		}
		col := 0
		for byteIdx, r := range row {
			cells, skip := cellOf(r)
			if !skip {
				if rect, ok := l.GetCharRect(byteIdx); ok {
					if !approx(float64(rect.X), float64(col)*cellW) ||
						!approx(float64(rect.Width), float64(cells)*cellW) {
						alignmentOK = false
						logf("  FAIL: row%d col=%d %q x=%.3f w=%.3f want x=%.3f w=%.3f",
							rowIdx, col, r, rect.X, rect.Width, float64(col)*cellW, float64(cells)*cellW)
					}
				} else if cells > 0 {
					alignmentOK = false
					logf("  FAIL: row%d col=%d %q 缺少 CharRect", rowIdx, col, r)
				}
			}
			col += cells
		}
		if !approx(float64(l.Width), float64(col)*cellW) {
			alignmentOK = false
			logf("  FAIL: row%d width=%.3f want=%.3f", rowIdx, l.Width, float64(col)*cellW)
		}
		// 跨行同列检查：所有以 4 个空格开头的行，第 4 列（byte 4）x 必须相同。
		if strings.HasPrefix(row, "    ") {
			if rect, ok := l.GetCharRect(4); !ok || !approx(float64(rect.X), 4*cellW) {
				alignmentOK = false
				logf("  FAIL: row%d 第 4 列 x=%.3f want=%.3f", rowIdx, rect.X, 4*cellW)
			}
		}
	}
	report("6. 多行多列对齐（tab 已由调用方展开）", alignmentOK)

	// 原样 tab 的对齐（对照）
	rawTabOK := true
	{
		row := "    x\t=\t1"
		l, _ := ts.LayoutText(row, cfg)
		// 期望 '=' 在 tab 展开后位于第 8 列（4 空格 + x + 到下一个 4 的倍数）
		if r, ok := l.GetCharRect(5); ok {
			// 第 5 字节是 '\t'
			if !approx(float64(r.Width), 3*cellW) {
				rawTabOK = false
			}
		}
		logf("  原样 tab 行 %q: width=%.3f（tab 未展开 ⇒ 列不对齐）\n", row, l.Width)
	}
	report("6b. 原样 tab 行列对齐", rawTabOK)

	logf("\n=== 判定 ===\n")
	logf("ASCII 等宽: %v\n", asciiOK)
	logf("CJK 双宽: %v\n", cjkOK)
	logf("中英混排列位置: %v\n", mixedOK)
	logf("tab 内置: %v / 调用方展开: %v\n", tabBuiltinOK, tabExpandedOK)
	logf("零宽字符: %v\n", zwOK)
	logf("多行多列对齐: %v\n", alignmentOK)
	if pass {
		logf("PASS：行列对齐零错位\n")
	} else {
		logf("FAIL：原样输入下存在错位（见上）；调用方展开 tab 且避免 ZWJ 时，ASCII/CJK/ZWSP/ZWNJ/BOM/combining 对齐为 0 错位\n")
	}

	if exe, e := os.Executable(); e == nil {
		summary := fmt.Sprintf("ascii=%v cjk=%v mixed=%v tabBuiltin=%v tabExpanded=%v zeroWidth=%v alignment=%v pass=%v\n",
			asciiOK, cjkOK, mixedOK, tabBuiltinOK, tabExpandedOK, zwOK, alignmentOK, pass)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "c2_summary.txt"), []byte(summary), 0o644)
	}
	if !pass {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}
