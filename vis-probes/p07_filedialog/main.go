// VIS 探针 A5：文件对话框探针。
//
// 问题（设计文档 §6.2 A5）：SDL3 3.x 原生文件对话框在 Go 绑定下可用性
// （绑定覆盖面需实测）。
//
// 判决线：能弹原生对话框并取回路径。
//
// 自动化：探针打开“打开文件”对话框时把本目录下的 a5_target.txt 作为
// default_location（SDL 会把它拆成文件夹 + 文件名并调用 SetFileName），
// 然后由 Win32 辅助代码找到原生对话框窗口并程序化确认（IDOK / 按钮 / Enter），
// 不需要人手点选。回调在 SDL 的对话框工作线程上触发，结果经 channel 送回主循环。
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
	"sync"
	"time"

	"github.com/Zyko0/go-sdl3/sdl"
)

const probeTitle = "VIS 探针 A5 · 文件对话框探针"

type dialogOutcome struct {
	files  []string
	filter int32
	err    string
	when   time.Time
}

var (
	logFile *os.File

	outMu     sync.Mutex
	outcome   *dialogOutcome
	outcomeCh = make(chan struct{}, 1)
)

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	seconds := flag.Float64("seconds", 30, "最长等待（秒）")
	manual := flag.Bool("manual", false, "不自动确认对话框，改由人手点选")
	flag.Parse()

	logFile, _ = os.Create("a5_filedialog.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 A5 · 文件对话框探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))

	if *dllPath == "" {
		*dllPath = sdl.Path()
	}
	if err := sdl.LoadLibrary(*dllPath); err != nil {
		logf("FAIL: 加载 SDL3.dll 失败: %v\n", err)
		os.Exit(1)
	}
	initSDLError(*dllPath)
	logf("SDL 版本: %s\n", sdl.GetVersion().String())

	if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
		logf("FAIL: SDL_Init(VIDEO): %v\n", err)
		os.Exit(1)
	}
	defer sdl.Quit()

	win, err := sdl.CreateWindow(probeTitle, 480, 320, sdl.WINDOW_RESIZABLE)
	if err != nil {
		logf("FAIL: CreateWindow: %v\n", err)
		os.Exit(1)
	}
	defer win.Destroy()

	// 目标文件：放在当前工作目录（探针自己的文件夹）。
	wd, _ := os.Getwd()
	target := filepath.Join(wd, "a5_target.txt")
	if err := os.WriteFile(target, []byte("VIS A5 file dialog target\n"), 0o644); err != nil {
		logf("FAIL: 写目标文件失败: %v\n", err)
		os.Exit(1)
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		absTarget = target
	}
	logf("目标文件: %s\n", absTarget)
	logf("自动确认: %v（-manual 可关闭）\n", !*manual)

	// SDL 对话框回调：在工作线程被调用。
	cb := sdl.NewDialogFileCallback(func(files []string, filter int32) {
		cp := append([]string(nil), files...)
		outMu.Lock()
		outcome = &dialogOutcome{files: cp, filter: filter, err: sdlError(), when: time.Now()}
		outMu.Unlock()
		select {
		case outcomeCh <- struct{}{}:
		default:
		}
	})

	// 注意：SDL3 的 pattern 是扩展名列表（如 "txt" / "txt;md"），不是通配符
	// "*.txt"；后者会被 validate_filters 判为非法并立即回调 (NULL, -1)。
	filters := []sdl.DialogFileFilter{
		{Name: "文本文件", Pattern: "txt"},
		{Name: "所有文件", Pattern: "*"},
	}

	// 记录调用前后的时间；调用本身应立即返回（对话框在 SDL 的工作线程里）。
	t0 := time.Now()
	sdl.ShowOpenFileDialog(cb, win, filters, absTarget, false)
	callMs := float64(time.Since(t0).Microseconds()) / 1000.0
	logf("ShowOpenFileDialog 调用返回: %.3f ms（应远小于人工操作时间）\n", callMs)

	pid := uint32(os.Getpid())
	deadline := time.Now().Add(time.Duration(*seconds * float64(time.Second)))

	var dialogHwnd uintptr
	reported := false
	autoTried := false
	var autoNote string
	var ev sdl.Event
	gotOutcome := false

	for time.Now().Before(deadline) && !gotOutcome {
		// 保持 SDL 事件泵存活（父窗口不“未响应”）。
		for sdl.PollEvent(&ev) {
		}

		if dialogHwnd == 0 {
			dialogHwnd = findTopLevelDialog(pid)
			if dialogHwnd != 0 {
				logf("检测到原生对话框窗口: hwnd=0x%X %s\n", dialogHwnd, describeWindow(dialogHwnd))
				children := listChildWindows(dialogHwnd, 12)
				for _, c := range children {
					logf("  子窗口: %s\n", c.desc())
				}
				reported = true
			}
		} else if !*manual && !autoTried {
			// 等对话框初始化完（文件名框已填好）再确认。
			time.Sleep(600 * time.Millisecond)
			autoTried = true
			autoNote = acceptDialog(dialogHwnd)
			logf("自动确认: %s\n", autoNote)
		}

		select {
		case <-outcomeCh:
			gotOutcome = true
		default:
			time.Sleep(20 * time.Millisecond)
		}
	}

	if !reported && dialogHwnd == 0 && !gotOutcome {
		logf("WARN: 在超时前没有检测到原生对话框窗口\n")
	}

	if !gotOutcome {
		logf("FAIL: 等待对话框回调超时（%.0f 秒）\n", *seconds)
		if dialogHwnd != 0 {
			_ = closeDialog(dialogHwnd)
		}
		os.Exit(1)
	}

	outMu.Lock()
	out := *outcome
	outMu.Unlock()

	logf("\n=== 回调结果 ===\n")
	logf("回调文件数: %d\n", len(out.files))
	for i, f := range out.files {
		logf("  [%d] %q\n", i, f)
	}
	logf("filter 索引: %d\n", out.filter)
	logf("SDL 错误: %q\n", out.err)
	logf("回调时间: %s\n", out.when.Format(time.RFC3339))

	// 判定：取回的路径与目标文件一致（Windows 路径大小写不敏感）。
	pass := false
	for _, f := range out.files {
		if strings.EqualFold(filepath.Clean(f), filepath.Clean(absTarget)) {
			pass = true
			break
		}
	}

	logf("\n=== 判定 ===\n")
	if pass {
		logf("PASS: 原生对话框弹出并取回路径 = %s\n", absTarget)
	} else if len(out.files) == 0 {
		logf("FAIL: 回调返回空文件列表（取消/错误），未取回路径；filter=%d\n", out.filter)
	} else {
		logf("FAIL: 取回路径与目标不一致\n")
	}

	// 汇总文件
	if exe, err := os.Executable(); err == nil {
		summary := fmt.Sprintf("dialogShown=%v auto=%v callMs=%.3f files=%d match=%v filter=%d\n",
			reported, autoTried, callMs, len(out.files), pass, out.filter)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "a5_summary.txt"), []byte(summary), 0o644)
	}

	if !pass {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}
