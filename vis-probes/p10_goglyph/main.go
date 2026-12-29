// VIS 探针 C1：go-glyph 验收探针。
//
// 问题（设计文档 §6.4 C1）：go-glyph 是否可作为 VIS 的文本中间件。
// 四项验收：
//   ① CJK shaping 正确性
//   ② rasterization→atlas 打包接口是否够用
//   ③ editing API 能否支撑编辑器骨架
//   ④ v0.x API 稳定度
// 判决线（设计文档）：四项全过 → 采用 go-glyph；任一崩 → 降档
// go-text/typesetting + x/image/vector 自拼（成本 +1~2 周，不锁死项目）。
//
// 本探针不建窗口、不依赖 GPU：用一个 recording DrawBackend 记录
// NewTexture / UpdateTexture / DrawTexturedQuad 等调用，纯 Go、可进 CI。
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-gui-org/go-glyph"
)

// ---------- recording backend ----------

type texInfo struct {
	w, h int
}

type quadInfo struct {
	id  glyph.TextureID
	src glyph.Rect
	dst glyph.Rect
}

type recBackend struct {
	nextTex     glyph.TextureID
	textures    map[glyph.TextureID]texInfo
	uploads     int
	rectUploads int
	quads       []quadInfo
	filled      int
	transformed int
}

func newRecBackend() *recBackend {
	return &recBackend{textures: map[glyph.TextureID]texInfo{}}
}

func (b *recBackend) NewTexture(w, h int) glyph.TextureID {
	b.nextTex++
	b.textures[b.nextTex] = texInfo{w: w, h: h}
	return b.nextTex
}
func (b *recBackend) UpdateTexture(id glyph.TextureID, data []byte) { b.uploads++ }
func (b *recBackend) DeleteTexture(id glyph.TextureID)              { delete(b.textures, id) }
func (b *recBackend) DrawTexturedQuad(id glyph.TextureID, src, dst glyph.Rect, c glyph.Color) {
	b.quads = append(b.quads, quadInfo{id: id, src: src, dst: dst})
}
func (b *recBackend) DrawFilledRect(dst glyph.Rect, c glyph.Color) { b.filled++ }
func (b *recBackend) DrawTexturedQuadTransformed(id glyph.TextureID, src, dst glyph.Rect, c glyph.Color, t glyph.AffineTransform) {
	b.transformed++
	b.quads = append(b.quads, quadInfo{id: id, src: src, dst: dst})
}
func (b *recBackend) DPIScale() float32 { return 1 }

// 可选扩展：子矩形上传（OpenGL 正确性所需）与旋转填充。
func (b *recBackend) UpdateTextureRect(id glyph.TextureID, data []byte, srcStride, x, y, w, h int) {
	b.rectUploads++
}
func (b *recBackend) DrawFilledRectTransformed(dst glyph.Rect, c glyph.Color, t glyph.AffineTransform) {
	b.transformed++
}

// ---------- 日志 ----------

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

type checks struct {
	name   string
	passed bool
	total  int
	failed int
}

func (c *checks) check(cond bool, format string, a ...any) {
	c.total++
	if cond {
		return
	}
	c.failed++
	if c.failed <= 8 {
		logf("  FAIL: "+format+"\n", a...)
	}
}
func (c *checks) ok() bool { return c.failed == 0 }

// ---------- 字体 ----------

func pickFonts() []string {
	var out []string
	for _, p := range []string{
		`C:\Windows\Fonts\consola.ttf`,
		`C:\Windows\Fonts\consolab.ttf`,
		`C:\Windows\Fonts\simhei.ttf`,
		`C:\Windows\Fonts\msyh.ttc`,
		`C:\Windows\Fonts\simsun.ttc`,
	} {
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			out = append(out, p)
		}
	}
	return out
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r)
}

func approx(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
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
	return d <= 1e-4*m
}

func main() {
	fontFlag := flag.String("font", "", "主字体路径（默认 C:\\Windows\\Fonts\\consola.ttf）")
	cjkFlag := flag.String("cjkfont", "", "CJK 字体路径（默认 simhei.ttf）")
	flag.Parse()

	logFile, _ = os.Create("c1_goglyph.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 C1 · go-glyph 验收探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", os.Getenv("USERNAME"))

	fonts := pickFonts()
	if *fontFlag != "" {
		fonts = append([]string{*fontFlag}, fonts...)
	}
	if *cjkFlag != "" {
		fonts = append([]string{*cjkFlag}, fonts...)
	}
	if len(fonts) == 0 {
		logf("FAIL: 找不到可用字体\n")
		os.Exit(1)
	}
	logf("候选字体: %v\n", fonts)

	be := newRecBackend()
	ts, err := glyph.NewTextSystem(be)
	if err != nil {
		logf("FAIL: NewTextSystem: %v\n", err)
		os.Exit(1)
	}
	defer ts.Free()

	added := 0
	for _, f := range fonts {
		if err := ts.AddFontFile(f); err != nil {
			logf("WARN: AddFontFile(%s): %v\n", filepath.Base(f), err)
		} else {
			added++
		}
	}
	if added == 0 {
		logf("FAIL: 没有成功注册任何字体\n")
		os.Exit(1)
	}
	logf("已注册字体: %d；字体族数量: %d\n", added, len(ts.ListFontFamilies()))

	for _, name := range []string{"Consolas 16", "SimHei 16", "Sans 16"} {
		got, rerr := ts.ResolveFontName(name)
		logf("ResolveFontName(%q) = %q err=%v\n", name, got, rerr)
	}

	// 以 ASCII 等宽字体的 advance 作为网格单元宽度。
	baseCfg := glyph.TextConfig{Style: glyph.TextStyle{FontName: "Consolas 16", Color: glyph.Color{R: 255, A: 255}}}
	lA, err := ts.LayoutText("a", baseCfg)
	if err != nil || len(lA.Glyphs) == 0 {
		logf("FAIL: 测量 'a' 失败: %v\n", err)
		os.Exit(1)
	}
	cellW := lA.Glyphs[0].XAdvance
	metrics, err := ts.FontMetrics(baseCfg)
	if err != nil {
		logf("FAIL: FontMetrics: %v\n", err)
		os.Exit(1)
	}
	logf("网格单元: cellW=%.4f（ASCII advance）  LineHeight=%.4f  Ascender=%.4f Descender=%.4f\n",
		cellW, metrics.LineHeight, metrics.Ascender, metrics.Descender)

	cfg := glyph.TextConfig{Style: glyph.TextStyle{
		FontName:   "Consolas 16",
		CellWidth:  float32(cellW),
		CellHeight: metrics.LineHeight,
		Color:      glyph.Color{R: 255, A: 255},
	}}

	allPass := true

	// ---------- ① CJK shaping 正确性 ----------
	logf("\n--- ① CJK shaping 正确性 ---\n")
	c1 := &checks{name: "CJK shaping"}
	texts := []string{"你好世界", "日本語", "a中b", "abc中文def"}
	for _, text := range texts {
		l, lerr := ts.LayoutText(text, cfg)
		if lerr != nil {
			c1.check(false, "LayoutText(%q): %v", text, lerr)
			continue
		}
		runes := []rune(text)
		c1.check(len(l.Glyphs) == len(runes), "%q glyphs=%d want=%d", text, len(l.Glyphs), len(runes))
		sum := 0.0
		for _, g := range l.Glyphs {
			c1.check(g.GlyphID != 0, "%q 有 GlyphID=0（.notdef）", text)
			c1.check(g.XAdvance > 0, "%q 有非正 advance=%.3f", text, g.XAdvance)
			sum += g.XAdvance
		}
		c1.check(approx(sum, float64(l.Width)), "%q width=%.3f sum(adv)=%.3f", text, l.Width, sum)
		// 逐字符期望 advance：ASCII=1 cell，CJK=2 cells
		byteIdx := 0
		expectedCol := 0.0
		for _, r := range runes {
			cells := 0.0
			if isCJK(r) {
				cells = 2
			} else if r < 128 {
				cells = 1
			}
			if cells > 0 {
				if rect, ok := l.GetCharRect(byteIdx); ok {
					c1.check(approx(float64(rect.X), expectedCol*cellW),
						"%q %q x=%.3f want=%.3f", text, r, rect.X, expectedCol*cellW)
					c1.check(approx(float64(rect.Width), cells*cellW),
						"%q %q width=%.3f want=%.3f", text, r, rect.Width, cells*cellW)
				} else {
					c1.check(false, "%q %q 缺少 CharRect", text, r)
				}
				expectedCol += cells
			}
			byteIdx += len(string(r))
		}
		// 位置单调递增
		pos := l.GlyphPositions()
		c1.check(len(pos) == len(l.Glyphs), "%q GlyphPositions=%d glyphs=%d", text, len(pos), len(l.Glyphs))
		for i := 1; i < len(pos); i++ {
			c1.check(pos[i].X >= pos[i-1].X, "%q 位置回退: %.3f < %.3f", text, pos[i].X, pos[i-1].X)
		}
		logf("  %q: glyphs=%d width=%.3f (期望 %.0f cells)\n", text, len(l.Glyphs), l.Width, expectedCol)
	}
	// TextWidth 与 Layout.Width 一致
	if w, werr := ts.TextWidth("a中b", cfg); werr == nil {
		l, _ := ts.LayoutText("a中b", cfg)
		c1.check(approx(float64(w), float64(l.Width)), "TextWidth=%.3f Layout.Width=%.3f", w, l.Width)
	} else {
		c1.check(false, "TextWidth: %v", werr)
	}
	logf("① CJK shaping: %v（%d 检查，%d 失败）\n", c1.ok(), c1.total, c1.failed)
	allPass = allPass && c1.ok()

	// ---------- ② rasterization→atlas ----------
	logf("\n--- ② rasterization→atlas 打包接口 ---\n")
	c2 := &checks{name: "atlas"}
	drawLayout, lerr := ts.LayoutText("Hello 中文 abc", cfg)
	if lerr != nil {
		c2.check(false, "LayoutText: %v", lerr)
	} else {
		beforeUploads := be.uploads + be.rectUploads
		ts.DrawLayout(drawLayout, 10, 30)
		ts.Commit()
		c2.check(len(be.textures) >= 1, "没有创建 atlas 纹理")
		c2.check(be.uploads+be.rectUploads > beforeUploads, "没有发生纹理上传")
		c2.check(len(be.quads) > 0, "没有产生 DrawTexturedQuad")
		atlas := ts.Renderer().Atlas()
		c2.check(atlas != nil && len(atlas.Pages) >= 1, "atlas/pages 为空")
		// 每个 quad 的纹理与 src 矩形必须落在对应页内
		for _, q := range be.quads {
			ti, ok := be.textures[q.id]
			c2.check(ok, "quad 引用了不存在的纹理 id=%d", q.id)
			c2.check(q.dst.Width > 0 && q.dst.Height > 0, "quad dst 尺寸非正")
			if ok && atlas != nil {
				c2.check(q.src.X >= 0 && q.src.Y >= 0 &&
					q.src.X+q.src.Width <= float32(ti.w)+0.01 &&
					q.src.Y+q.src.Height <= float32(ti.h)+0.01,
					"quad src=(%.1f,%.1f,%.1f,%.1f) 超出纹理 %dx%d",
					q.src.X, q.src.Y, q.src.Width, q.src.Height, ti.w, ti.h)
			}
		}
		// Commit 后脏标记应清掉
		for i := range atlas.Pages {
			c2.check(!atlas.Pages[i].Dirty, "Commit 后 page[%d] 仍为 dirty", i)
		}
		logf("  DrawLayout+Commit: textures=%d uploads=%d rectUploads=%d quads=%d pages=%d\n",
			len(be.textures), be.uploads, be.rectUploads, len(be.quads), len(atlas.Pages))

		// 直接 InsertBitmap
		bmp := glyph.Bitmap{Data: make([]byte, 8*8*4), Width: 8, Height: 8, Channels: 4}
		for i := 3; i < len(bmp.Data); i += 4 {
			bmp.Data[i] = 255
		}
		cg, reset, pageIdx, ierr := atlas.InsertBitmap(bmp, 2, 2)
		c2.check(ierr == nil, "InsertBitmap: %v", ierr)
		c2.check(cg.Width == 8 && cg.Height == 8, "InsertBitmap cg=%dx%d", cg.Width, cg.Height)
		c2.check(pageIdx >= 0 && pageIdx < len(atlas.Pages), "InsertBitmap page=%d", pageIdx)
		c2.check(!reset, "InsertBitmap 意外 reset")
		beforeU := be.uploads + be.rectUploads
		atlas.SwapAndUpload()
		atlas.UploadDirtyRects()
		c2.check(be.uploads+be.rectUploads >= beforeU, "SwapAndUpload 后上传计数异常")
		logf("  InsertBitmap: cg=%+v page=%d reset=%v\n", cg, pageIdx, reset)
	}

	// 小 atlas 压力：多页/增长
	be2 := newRecBackend()
	ts2, err2 := glyph.NewTextSystemAtlasSize(be2, 128, 128)
	if err2 != nil {
		c2.check(false, "NewTextSystemAtlasSize: %v", err2)
	} else {
		for _, f := range fonts {
			_ = ts2.AddFontFile(f)
		}
		var sb strings.Builder
		for i := 0; i < 400; i++ {
			sb.WriteRune(rune(0x4E00 + i))
		}
		l, lerr2 := ts2.LayoutText(sb.String(), cfg)
		if lerr2 != nil {
			c2.check(false, "小 atlas LayoutText: %v", lerr2)
		} else {
			ts2.DrawLayout(l, 0, 20)
			ts2.Commit()
			pages := len(ts2.Renderer().Atlas().Pages)
			c2.check(pages >= 1, "小 atlas 没有页")
			c2.check(len(be2.quads) > 0, "小 atlas 没有 quad")
			for _, q := range be2.quads {
				if ti, ok := be2.textures[q.id]; ok {
					c2.check(q.src.X >= 0 && q.src.Y >= 0 &&
						q.src.X+q.src.Width <= float32(ti.w)+0.01 &&
						q.src.Y+q.src.Height <= float32(ti.h)+0.01,
						"小 atlas quad src 越界")
				} else {
					c2.check(false, "小 atlas quad 纹理缺失")
				}
			}
			logf("  小 atlas(128x128) + 400 CJK: pages=%d textures=%d quads=%d\n",
				pages, len(be2.textures), len(be2.quads))
		}
		ts2.Free()
	}
	logf("② rasterization→atlas: %v（%d 检查，%d 失败）\n", c2.ok(), c2.total, c2.failed)
	allPass = allPass && c2.ok()

	// ---------- ③ editing API ----------
	logf("\n--- ③ editing API ---\n")
	c3 := &checks{name: "editing"}
	text := "hello世界"
	lEdit, lerr3 := ts.LayoutText(text, cfg)
	if lerr3 != nil {
		c3.check(false, "LayoutText: %v", lerr3)
	} else {
		ins := glyph.InsertText(text, len(text), " 你好")
		c3.check(ins.NewText == "hello世界 你好", "InsertText -> %q", ins.NewText)
		c3.check(ins.CursorPos == len(ins.NewText), "InsertText cursor=%d", ins.CursorPos)

		delB := glyph.DeleteBackward(text, lEdit, len(text))
		c3.check(delB.NewText == "hello世", "DeleteBackward -> %q", delB.NewText)
		c3.check(delB.DeletedText == "界", "DeleteBackward deleted=%q", delB.DeletedText)

		delF := glyph.DeleteForward(text, lEdit, 0)
		c3.check(delF.NewText == "ello世界", "DeleteForward -> %q", delF.NewText)

		sel := glyph.GetSelectedText(text, 5, 11)
		c3.check(sel == "世界", "GetSelectedText=%q", sel)
		rep := glyph.InsertReplacingSelection(text, 11, 5, "VIS")
		c3.check(rep.NewText == "helloVIS", "InsertReplacingSelection -> %q", rep.NewText)
		delSel := glyph.DeleteSelection(text, 11, 5)
		c3.check(delSel.NewText == "hello", "DeleteSelection -> %q", delSel.NewText)
		cut, cutRes := glyph.CutSelection(text, 11, 5)
		c3.check(cut == "世界" && cutRes.NewText == "hello", "CutSelection cut=%q res=%q", cut, cutRes.NewText)

		// Undo/Redo
		um := glyph.NewUndoManager(10)
		r0 := glyph.InsertText("", 0, "abc")
		um.RecordMutation(r0, "abc", 0, 0)
		u := um.Undo("abc")
		c3.check(u != nil && u.Text == "", "Undo -> %+v", u)
		if u != nil {
			rr := um.Redo(u.Text)
			c3.check(rr != nil && rr.Text == "abc", "Redo -> %+v", rr)
		}

		// CompositionState
		cs := glyph.NewCompositionState()
		cs.Start(0)
		cerr := cs.HandleMarkedText("nihao", 5, 0)
		c3.check(cerr == nil, "HandleMarkedText: %v", cerr)
		c3.check(cs.IsComposing(), "CompositionState 未进入 composing")
		c3.check(cs.PreeditText == "nihao", "PreeditText=%q", cs.PreeditText)
		c3.check(cs.CursorOffset == 5, "CursorOffset=%d", cs.CursorOffset)
		lPre, _ := ts.LayoutText("nihao", cfg)
		if b, ok := cs.CompositionBounds(&lPre); ok {
			c3.check(b.Width > 0 && b.Height > 0, "CompositionBounds=%+v", b)
		} else {
			c3.check(false, "CompositionBounds 不可用")
		}
		c3.check(cs.Commit() == "nihao", "Commit=%q", cs.Commit())

		// Layout 查询
		if r, ok := lEdit.GetCharRect(5); ok {
			c3.check(approx(float64(r.Width), 2*cellW), "世 CharRect.Width=%.3f", r.Width)
			idx := lEdit.HitTest(r.X+1, r.Y+1)
			c3.check(idx >= 5 && idx <= 8, "HitTest 世 -> %d", idx)
		} else {
			c3.check(false, "GetCharRect(5) 不可用")
		}
		if cp, ok := lEdit.GetCursorPos(5); ok {
			c3.check(cp.Height > 0, "GetCursorPos(5) height=%.3f", cp.Height)
		} else {
			c3.check(false, "GetCursorPos(5) 不可用")
		}
		rects := lEdit.GetSelectionRects(5, 11)
		c3.check(len(rects) > 0, "GetSelectionRects 为空")
		sumW := 0.0
		for _, r := range rects {
			sumW += float64(r.Width)
		}
		// "世界" 是 2 个 CJK 字符，每个 2 cell ⇒ 4 cells。
		c3.check(approx(sumW, 4*cellW), "GetSelectionRects 总宽=%.3f want=%.3f", sumW, 4*cellW)
		c3.check(lEdit.MoveCursorRight(5) == 8, "MoveCursorRight(5)=%d", lEdit.MoveCursorRight(5))
		c3.check(lEdit.MoveCursorLeft(11) == 8, "MoveCursorLeft(11)=%d", lEdit.MoveCursorLeft(11))
		c3.check(lEdit.MoveCursorWordRight(0) == 5, "MoveCursorWordRight(0)=%d", lEdit.MoveCursorWordRight(0))
		ws, we := lEdit.GetWordAtIndex(5)
		c3.check(ws == 5 && we == 11, "GetWordAtIndex(5)=(%d,%d)", ws, we)
		ps, pe := lEdit.GetParagraphAtIndex(0, text)
		c3.check(ps == 0 && pe == len(text), "GetParagraphAtIndex(0)=(%d,%d)", ps, pe)
		valid := lEdit.GetValidCursorPositions()
		has := func(n int) bool {
			for _, v := range valid {
				if v == n {
					return true
				}
			}
			return false
		}
		c3.check(has(0) && has(5) && has(8) && has(11), "GetValidCursorPositions=%v", valid)
	}
	logf("③ editing API: %v（%d 检查，%d 失败）\n", c3.ok(), c3.total, c3.failed)
	allPass = allPass && c3.ok()

	// ---------- ④ API 稳定度 ----------
	logf("\n--- ④ v0.x API 稳定度 ---\n")
	c4 := &checks{name: "api"}
	version := ""
	cgoEnabled := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			if d.Path == "github.com/go-gui-org/go-glyph" {
				version = d.Version
			}
		}
		for _, s := range bi.Settings {
			if s.Key == "CGO_ENABLED" {
				cgoEnabled = s.Value
			}
		}
		logf("  build info: go-glyph=%q CGO_ENABLED=%q\n", version, cgoEnabled)
	}
	c4.check(version != "" && version != "(devel)", "go-glyph 版本未知: %q", version)
	major := -1
	if strings.HasPrefix(version, "v") {
		parts := strings.Split(strings.TrimPrefix(version, "v"), ".")
		if len(parts) > 0 {
			if n, e := strconv.Atoi(parts[0]); e == nil {
				major = n
			}
		}
	}
	c4.check(major >= 1, "go-glyph 主版本=%d（设计文档假设 v0.x；当前版本 %s）", major, version)
	c4.check(cgoEnabled == "0", "CGO_ENABLED=%q，期望 0", cgoEnabled)
	logf("  API 覆盖：CJK shaping / atlas / editing / layout queries 全部已在本探针编译并调用\n")
	if major >= 1 {
		logf("  说明：设计文档风险表仍写“go-glyph 为 v0.x”，实测为 %s（>=1.0.0，semver 主版本稳定）；仓库较新属工程风险\n", version)
	}
	logf("④ API 稳定度: %v（%d 检查，%d 失败）\n", c4.ok(), c4.total, c4.failed)
	allPass = allPass && c4.ok()

	logf("\n=== 判定 ===\n")
	logf("① CJK shaping: %v\n", c1.ok())
	logf("② rasterization→atlas: %v\n", c2.ok())
	logf("③ editing API: %v\n", c3.ok())
	logf("④ API 稳定度: %v\n", c4.ok())
	if allPass {
		logf("PASS：四项全过 → 采用 go-glyph\n")
	} else {
		logf("FAIL：未四项全过 → 按设计文档降档 go-text/typesetting + x/image/vector 自拼\n")
	}

	if exe, e := os.Executable(); e == nil {
		summary := fmt.Sprintf("cjk=%v atlas=%v editing=%v api=%v version=%s cgo=%s\n",
			c1.ok(), c2.ok(), c3.ok(), c4.ok(), version, cgoEnabled)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "c1_summary.txt"), []byte(summary), 0o644)
	}
	if !allPass {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}
