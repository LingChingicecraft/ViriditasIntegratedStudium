// VIS 探针 A4：IME 合成探针（设计文档 §6.2 A4 —— 全清单唯一无前朝实测数据的盲区）。
//
// 问题：SDL_EVENT_TEXT_EDITING 在 Go 绑定下的合成事件完整性；SDL_SetTextInputArea
// 候选框定位；中文/日文合成期不丢字。
//
// 判决线：合成期文本完整、候选框跟光标、提交无误。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
// 需要人手用输入法（中文/日文）在窗口里输入。
//
// 第二版（第三轮）：窗口里实际绘制合成文本与提交文本（SDL3 renderer +
// SDL3_ttf），并用 Windows 消息钩子统计 WM_IME_* 消息，回答两个问题：
//   1) 之前“窗口全黑”是因为探针没有创建 renderer、没有画任何东西；
//   2) TEXT_EDITING=0 时，WM_IME_COMPOSITION 到底有没有带 GCS_COMPSTR 到达。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/Zyko0/go-sdl3/ttf"
)

const probeTitle = "VIS 探针 A4 · IME 合成探针"

type stats struct {
	editingEvents  int
	textEvents     int
	candEvents     int
	committed      []string
	composing      []string
	lastComposing  string
	started        bool
	compositionLen int
	maxComposeLen  int
	emptyCompose   int
	areaSet        int
	areaErr        int
	areaUpdates    int // 随合成/提交更新 SetTextInputArea 的次数
	lastCursor     int // 最后一次设置的 cursor（相对输入区左缘，像素）
}

var st stats

// logLine 把一行写入日志并打印。
var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

// uiState 保存绘制所需的 SDL 对象与上一帧文本。
type uiState struct {
	renderer  *sdl.Renderer
	win       *sdl.Window
	engine    *ttf.TextEngine
	font      *ttf.Font
	editText  *ttf.Text
	commitText *ttf.Text
	lastEdit  string
	lastCommit string
	ttfReady  bool
	inputRect sdl.Rect // 当前文本输入区（窗口坐标），候选框跟随它的 cursor 移动
}

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	ttfDLL := flag.String("ttfdll", "", "SDL3_ttf.dll 的路径（留空则用 exe 同目录或 ttf.Path()）")
	fontPath := flag.String("font", "", "字体文件（留空则用系统黑体/雅黑）")
	seconds := flag.Float64("seconds", 60, "运行时长（秒）")
	imeUI := flag.String("imeui", "composition", "SDL_IME_IMPLEMENTED_UI（none/composition/candidates）")
	flag.Parse()

	logFile, _ = os.Create("a4_ime.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 A4 · IME 合成探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))

	if *dllPath == "" {
		*dllPath = sdl.Path()
	}
	if err := sdl.LoadLibrary(*dllPath); err != nil {
		logf("FAIL: 加载 SDL3.dll 失败: %v\n", err)
		os.Exit(1)
	}
	logf("SDL 版本: %s\n", sdl.GetVersion().String())

	// 关键：SDL_IME_IMPLEMENTED_UI。默认是 none（应用不渲染合成文本 ⇒ 原生 IME UI 接管，
	// SDL 不发送 TEXT_EDITING 事件）。要让 TEXT_EDITING 事件到达应用，必须在 SDL_Init
	// 之前声明应用能渲染 composition（或 candidates）。
	if *imeUI != "" {
		if err := sdl.SetHint(sdl.HINT_IME_IMPLEMENTED_UI, *imeUI); err != nil {
			logf("WARN: SetHint(SDL_IME_IMPLEMENTED_UI=%q): %v\n", *imeUI, err)
		} else {
			logf("SDL_IME_IMPLEMENTED_UI=%q（在 SDL_Init 之前设置）\n", *imeUI)
		}
	}

	if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
		logf("FAIL: SDL_Init(VIDEO): %v\n", err)
		os.Exit(1)
	}
	defer sdl.Quit()

	logf("SDL_Init 后 GetHint(SDL_IME_IMPLEMENTED_UI)=%q\n", sdl.GetHint(sdl.HINT_IME_IMPLEMENTED_UI))
	logf("EVENT_TEXT_EDITING enabled=%v  EVENT_TEXT_INPUT enabled=%v\n",
		sdl.EventEnabled(sdl.EVENT_TEXT_EDITING), sdl.EventEnabled(sdl.EVENT_TEXT_INPUT))

	win, err := sdl.CreateWindow(probeTitle, 900, 500, sdl.WINDOW_RESIZABLE)
	if err != nil {
		logf("FAIL: CreateWindow: %v\n", err)
		os.Exit(1)
	}
	defer win.Destroy()

	// 第二版新增：真正的 2D renderer，否则窗口里没有任何像素可看（第一/二轮“全黑”）。
	renderer, err := win.CreateRenderer("")
	if err != nil {
		logf("FAIL: CreateRenderer: %v\n", err)
		os.Exit(1)
	}
	defer renderer.Destroy()
	if name, err := renderer.Name(); err == nil {
		logf("Renderer: %s\n", name)
	}
	_ = renderer.SetVSync(1)

	ui := &uiState{renderer: renderer, win: win}

	// SDL3_ttf：把中文画到窗口里，让合成/提交状态肉眼可见。
	if *ttfDLL == "" {
		if exe, err := os.Executable(); err == nil {
			cand := filepath.Join(filepath.Dir(exe), "SDL3_ttf.dll")
			if _, statErr := os.Stat(cand); statErr == nil {
				*ttfDLL = cand
			}
		}
	}
	if *ttfDLL == "" {
		*ttfDLL = ttf.Path()
	}
	if *fontPath == "" {
		for _, cand := range []string{
			`C:\Windows\Fonts\simhei.ttf`,
			`C:\Windows\Fonts\msyh.ttc`,
			`C:\Windows\Fonts\Deng.ttf`,
		} {
			if _, statErr := os.Stat(cand); statErr == nil {
				*fontPath = cand
				break
			}
		}
	}
	if err := ttf.LoadLibrary(*ttfDLL); err != nil {
		logf("WARN: 加载 SDL3_ttf.dll 失败: %v（窗口只显示 ASCII 计数）\n", err)
	} else {
		ttfLibLoaded = true
		if err := ttf.Init(); err != nil {
			logf("WARN: TTF_Init 失败: %v（窗口只显示 ASCII 计数）\n", err)
		} else {
			ttfInited = true
		}
	}
	if ttfInited {
		logf("SDL3_ttf 版本: %s\n", ttf.GetVersion().String())
		if *fontPath == "" {
			logf("WARN: 找不到可用中文字体（-font 指定）\n")
		} else if font, ferr := ttf.OpenFont(*fontPath, 26); ferr != nil {
			logf("WARN: OpenFont(%q) 失败: %v\n", *fontPath, ferr)
		} else if engine, eerr := ttf.CreateRendererTextEngine(renderer); eerr != nil {
			logf("WARN: CreateRendererTextEngine 失败: %v\n", eerr)
			font.Close()
		} else {
			editText, e1 := engine.CreateText(font, "合成: ")
			commitText, e2 := engine.CreateText(font, "提交: ")
			if e1 != nil || e2 != nil {
				logf("WARN: CreateText 失败: %v / %v\n", e1, e2)
			} else {
				_ = editText.SetColor(255, 255, 255, 255)
				_ = commitText.SetColor(160, 240, 180, 255)
				ui.engine = engine
				ui.font = font
				ui.editText = editText
				ui.commitText = commitText
				ui.ttfReady = true
				logf("字体: %s（26pt）\n", *fontPath)
			}
		}
	}
	defer func() {
		if ui.editText != nil {
			ui.editText.Destroy()
		}
		if ui.commitText != nil {
			ui.commitText.Destroy()
		}
		if ui.engine != nil {
			ui.engine.DestroyRenderer()
		}
		if ui.font != nil {
			ui.font.Close()
		}
		if ttfInited {
			ttf.Quit()
		}
		if ttfLibLoaded {
			_ = ttf.CloseLibrary()
		}
	}()

	// Windows 消息钩子：统计 WM_IME_*，看 SDL 是否真的收到了 COMPSTR。
	// 非 Windows 平台上是空实现。
	if err := installIMEHook(*dllPath); err != nil {
		logf("WARN: 安装 Windows 消息钩子失败: %v\n", err)
	} else {
		logf("Windows 消息钩子已安装（统计 WM_IME_*）\n")
	}
	defer uninstallIMEHook()

	if err := win.StartTextInput(); err != nil {
		logf("FAIL: StartTextInput: %v\n", err)
		os.Exit(1)
	}
	defer win.StopTextInput()
	st.started = true

	// 候选框定位：设一个文本输入区域 + 光标位置（窗口坐标）。
	// 之后每次合成/提交都会按“合成: <文本>”的宽度更新 cursor，让候选框跟随光标。
	rect := sdl.Rect{X: 100, Y: 100, W: 600, H: 40}
	ui.inputRect = rect
	if err := win.SetTextInputArea(&rect, 5); err != nil {
		st.areaErr++
		logf("WARN: SetTextInputArea: %v\n", err)
	} else {
		st.areaSet++
		st.lastCursor = 5
	}
	if r, cur, err := win.TextInputArea(); err == nil {
		logf("TextInputArea 回读: rect=(%d,%d,%d,%d) cursor=%d\n", r.X, r.Y, r.W, r.H, cur)
	}
	logf("TextInputActive=%v\n", win.TextInputActive())

	logf("已启动文本输入。请用中文/日文输入法在窗口里输入（合成中会显示编辑文本）。\n")
	logf("按 Esc 退出；%.0f 秒后自动退出。\n", *seconds)

	var ev sdl.Event
	deadline := time.Now().Add(time.Duration(*seconds * float64(time.Second)))
	quit := false
	for !quit && time.Now().Before(deadline) {
		if sdl.WaitEventTimeout(&ev, 16) {
			switch ev.Type {
			case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
				quit = true
			case sdl.EVENT_KEY_DOWN:
				if ev.KeyboardEvent().Scancode == sdl.SCANCODE_ESCAPE {
					quit = true
				}
			case sdl.EVENT_TEXT_EDITING:
				st.editingEvents++
				te := ev.TextEditingEvent()
				text := te.Text
				start, length := te.Start, te.Length
				st.compositionLen = len([]rune(text))
				if st.compositionLen > st.maxComposeLen {
					st.maxComposeLen = st.compositionLen
				}
				if text == "" {
					st.emptyCompose++
				}
				if text != st.lastComposing {
					st.lastComposing = text
					st.composing = append(st.composing, text)
				}
				logf("[EDITING] text=%q start=%d length=%d\n", text, start, length)
			case sdl.EVENT_TEXT_INPUT:
				st.textEvents++
				ti := ev.TextInputEvent()
				text := ti.Text
				st.committed = append(st.committed, text)
				logf("[INPUT] text=%q\n", text)
			case sdl.EVENT_TEXT_EDITING_CANDIDATES:
				st.candEvents++
				tc := ev.TextEditingCandidatesEvent()
				logf("[CANDIDATES] n=%d selected=%d horizontal=%v first=%q\n",
					tc.NumCandidates, tc.SelectedCandidate, tc.Horizontal,
					firstOrEmpty(tc.Candidates))
			}
		}
		updateCursor(ui)
		drawFrame(ui)
	}

	logf("\n=== 小结 ===\n")
	logf("TEXT_EDITING 事件=%d  TEXT_INPUT 事件=%d  TEXT_EDITING_CANDIDATES 事件=%d\n",
		st.editingEvents, st.textEvents, st.candEvents)
	logf("最大合成长度=%d  空合成事件=%d\n", st.maxComposeLen, st.emptyCompose)
	logf("SetTextInputArea 成功=%d  失败=%d  随合成更新=%d  最后 cursor=%d\n",
		st.areaSet, st.areaErr, st.areaUpdates, st.lastCursor)
	logf("提交文本: %s\n", strings.Join(st.committed, " | "))
	logf("合成序列: %s\n", strings.Join(st.composing, " → "))

	// Windows 消息层统计（非 Windows 为空）。
	hs := imeHookSnapshot()
	logf("--- Windows 消息层 ---\n")
	logf("WM_IME_SETCONTEXT=%d  WM_IME_STARTCOMPOSITION=%d  WM_IME_COMPOSITION=%d  WM_IME_ENDCOMPOSITION=%d\n",
		hs.SetContext, hs.StartComp, hs.Composition, hs.EndComp)
	logf("WM_IME_COMPOSITION 中 GCS_COMPSTR=%d  GCS_RESULTSTR=%d\n", hs.CompStr, hs.ResultStr)
	logf("WM_IME_NOTIFY=%d  WM_IME_CHAR=%d  WM_IME_REQUEST=%d\n", hs.Notify, hs.Char, hs.Request)
	if len(hs.FirstCompositions) > 0 {
		parts := make([]string, 0, len(hs.FirstCompositions))
		for _, lp := range hs.FirstCompositions {
			parts = append(parts, fmt.Sprintf("0x%x", lp))
		}
		logf("前 %d 个 WM_IME_COMPOSITION lParam: %s\n", len(hs.FirstCompositions), strings.Join(parts, " "))
	}

	// 写一份汇总到 exe 同目录（双击时也能留存）。
	if exe, err := os.Executable(); err == nil {
		summary := fmt.Sprintf(
			"editing=%d input=%d cand=%d maxLen=%d areaUpdates=%d lastCursor=%d committed=%q ime: setcontext=%d start=%d composition=%d compstr=%d resultstr=%d end=%d notify=%d char=%d\n",
			st.editingEvents, st.textEvents, st.candEvents, st.maxComposeLen, st.areaUpdates, st.lastCursor, st.committed,
			hs.SetContext, hs.StartComp, hs.Composition, hs.CompStr, hs.ResultStr, hs.EndComp, hs.Notify, hs.Char)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "a4_summary.txt"), []byte(summary), 0o644)
	}
	logf("=== 探针结束 ===\n")
}

// updateCursor 让候选框跟随光标：把“合成: <文本>”的显示宽度作为 cursor，
// 每次合成串变化时调用 SetTextInputArea（同一矩形、只改 cursor）。
// SDL 内部用 ImmSetCompositionWindow / ImmSetCandidateWindow 把位置交给输入法；
// 走 IMM32 的输入法（微软拼音）会跟，走 TSF 且不读 IMM32 的输入法（搜狗）不会。
func updateCursor(ui *uiState) {
	if ui == nil || ui.win == nil {
		return
	}
	cur := 5
	if ui.ttfReady && ui.font != nil {
		// 输入区里显示的是“合成: <文本>”，光标在整段文字之后。
		s := "合成: " + st.lastComposing
		if w, _, err := ui.font.MeasureString(s, 100000); err == nil && w > 0 {
			cur = int(w)
		}
	}
	if cur == st.lastCursor {
		return
	}
	rect := ui.inputRect
	if err := ui.win.SetTextInputArea(&rect, int32(cur)); err != nil {
		st.areaErr++
		logf("WARN: SetTextInputArea(cursor=%d): %v\n", cur, err)
		return
	}
	st.areaUpdates++
	st.lastCursor = cur
	logf("[AREA] cursor=%d（合成长度 %d）\n", cur, len([]rune(st.lastComposing)))
}

// ttfLibLoaded / ttfInited 记录 SDL3_ttf 的加载与初始化状态，供 defer 清理。
var (
	ttfLibLoaded bool
	ttfInited    bool
)

func firstOrEmpty(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

// drawFrame 每帧重画：背景、输入区边框、ASCII 计数、中文合成/提交文本。
func drawFrame(ui *uiState) {
	r := ui.renderer
	if r == nil {
		return
	}

	// 背景：深色，明显区别于“全黑无内容”。
	_ = r.SetDrawColor(22, 26, 36, 255)
	_ = r.Clear()

	// 文本输入区边框（对应 SetTextInputArea 的 (100,100,600,40)）。
	_ = r.SetDrawColor(90, 150, 230, 255)
	_ = r.RenderRect(&sdl.FRect{X: 100, Y: 100, W: 600, H: 40})
	// 光标（跟随合成文本宽度）：候选框应出现在这条竖线附近。
	_ = r.SetDrawColor(255, 220, 120, 255)
	_ = r.RenderFillRect(&sdl.FRect{X: float32(100 + st.lastCursor), Y: 100, W: 2, H: 40})

	// 顶部标题（ASCII，内置字体即可）。
	_ = r.SetDrawColor(230, 230, 240, 255)
	_ = r.DebugText(24, 20, "VIS probe A4 - IME composition (type with Chinese IME; Esc to quit)")

	// 中文合成/提交文本（SDL3_ttf）。
	if ui.ttfReady {
		editStr := "合成: " + st.lastComposing
		commitStr := "提交: " + strings.Join(st.committed, "")
		if editStr != ui.lastEdit {
			if ui.editText.SetString(editStr) == nil {
				ui.lastEdit = editStr
			}
		}
		if commitStr != ui.lastCommit {
			if ui.commitText.SetString(commitStr) == nil {
				ui.lastCommit = commitStr
			}
		}
		_ = ui.editText.DrawRenderer(100, 100)
		_ = ui.commitText.DrawRenderer(100, 190)
	}

	// 底部 ASCII 计数（即使 ttf 失败也能看见状态）。
	_ = r.SetDrawColor(200, 200, 210, 255)
	_ = r.DebugTextFormat(24, 440, "editing=%d input=%d maxLen=%d", st.editingEvents, st.textEvents, st.maxComposeLen)

	_ = r.Present()
}
