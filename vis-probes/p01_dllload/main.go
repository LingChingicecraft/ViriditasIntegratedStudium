// VIS 探针 A1：DLL 加载探针。
//
// 问题：在 CGO_ENABLED=0 下，purego 能否加载随包分发的 SDL3.dll，
// 并正常弹出一个窗口（设计文档 §6.2 A1）。
//
// 判决线：加载成功 + 窗口正常弹出。
//
// 干净机器说明（2026-12-28 修订）：
//   真正的“干净机器”（无任何开发环境）本机没有条件复现（无 Windows Sandbox、
//   无 WSL 发行版、无 Docker、非管理员）。改用**净化复现**：`-cleanroom`
//   把 exe 与 SDL3.dll 复制到临时目录，PATH 只留 System32 + Windows，再启动
//   自身跑一遍。它验证的是“依赖闭包是否完整”（C3），不能替代第二台干净机器。
//   2026-12-28 净化复现抓到：旧 msys 构建的 SDL3.dll 导入 libiconv-2.dll 且
//   未随包，净化 PATH 下加载失败；改用官方 SDL3 3.4.18 后通过。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Zyko0/go-sdl3/sdl"
)

const (
	probeTitle = "VIS 探针 A1 · DLL 加载探针"
	// 自动关闭时间给手动目视留出足够窗口，同时保证无人值守时能跑完。
	autoClose = 5 * time.Second
)

// cleanroom 是净化复现的父进程入口：复制 exe + SDL3.dll 到临时目录，
// 把 PATH 缩到 System32 + Windows，再以子进程跑一遍。
func cleanroom(dllPath string) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Printf("FAIL: os.Executable: %v\n", err)
		return 1
	}
	dir, err := os.MkdirTemp("", "vis-a1-cleanroom-*")
	if err != nil {
		fmt.Printf("FAIL: MkdirTemp: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)

	if dllPath == "" {
		dllPath = sdl.Path()
	}
	if dllPath == "SDL3.dll" {
		// 父进程没显式给路径时，用 exe 同目录的 DLL（bin\SDL3.dll）。
		dllPath = filepath.Join(filepath.Dir(exe), "SDL3.dll")
	}
	absDLL, err := filepath.Abs(dllPath)
	if err != nil {
		fmt.Printf("FAIL: Abs(%q): %v\n", dllPath, err)
		return 1
	}
	childExe := filepath.Join(dir, "p01_dllload.exe")
	childDLL := filepath.Join(dir, "SDL3.dll")
	if err := copyFile(exe, childExe); err != nil {
		fmt.Printf("FAIL: 复制 exe: %v\n", err)
		return 1
	}
	if err := copyFile(absDLL, childDLL); err != nil {
		fmt.Printf("FAIL: 复制 SDL3.dll: %v\n", err)
		return 1
	}

	fmt.Println("=== VIS 探针 A1 · 净化复现（cleanroom）===")
	fmt.Printf("父进程: %s\n", exe)
	fmt.Printf("净化目录: %s\n", dir)
	fmt.Printf("净化目录内容: 只有 p01_dllload.exe 与 SDL3.dll（不随包 libiconv 等）\n")
	fmt.Printf("净化 PATH: C:\\Windows\\System32;C:\\Windows\n")
	fmt.Printf("SDL3.dll: %s（%d bytes）\n", absDLL, fileSize(absDLL))
	fmt.Println("子进程将弹出 640x360 窗口并 5 秒后自动关闭。")
	fmt.Println()

	cmd := exec.Command(childExe, "-dll", "SDL3.dll")
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=C:\\Windows\\System32;C:\\Windows",
		"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"),
		"TEMP=" + os.Getenv("TEMP"),
		"TMP=" + os.Getenv("TMP"),
		"USERPROFILE=" + os.Getenv("USERPROFILE"),
		"LOCALAPPDATA=" + os.Getenv("LOCALAPPDATA"),
		"APPDATA=" + os.Getenv("APPDATA"),
	}
	out, runErr := cmd.CombinedOutput()
	output := string(out)
	fmt.Print(output)

	pass := runErr == nil && strings.Contains(output, "PASS: 窗口已创建并显示")
	fmt.Println()
	if pass {
		fmt.Println("=== 净化复现判定: PASS（依赖闭包完整，无开发环境 PATH 也能加载并弹窗）===")
	} else {
		fmt.Printf("=== 净化复现判定: FAIL（%v）===\n", runErr)
	}
	// 汇总文件写到 exe 同目录（父进程所在 bin/）。
	if exe, err := os.Executable(); err == nil {
		summary := fmt.Sprintf("cleanroom=%v dll=%s size=%d childExit=%v\n",
			pass, filepath.Base(absDLL), fileSize(absDLL), runErr)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "a1_cleanroom.txt"), []byte(summary), 0o644)
	}
	if !pass {
		return 1
	}
	return 0
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

func fileSize(path string) int64 {
	if st, err := os.Stat(path); err == nil {
		return st.Size()
	}
	return -1
}

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	clean := flag.Bool("cleanroom", false, "净化复现：只复制 exe+SDL3.dll 到临时目录并清空 PATH 后跑一遍")
	flag.Parse()

	if *clean {
		os.Exit(cleanroom(*dllPath))
	}

	fmt.Println("=== VIS 探针 A1 · DLL 加载探针 ===")
	fmt.Printf("GOOS/GOARCH: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("cgo 编译模式: %v (运行时无法读 CGO_ENABLED，由构建命令断言)\n", runtime.Version())
	fmt.Printf("探针开始: %s\n", time.Now().Format(time.RFC3339))

	if *dllPath == "" {
		*dllPath = sdl.Path()
	}
	fmt.Printf("尝试加载: %s\n", *dllPath)

	start := time.Now()
	if err := sdl.LoadLibrary(*dllPath); err != nil {
		fmt.Printf("FAIL: 加载 SDL3.dll 失败: %v\n", err)
		os.Exit(1)
	}
	loadMS := float64(time.Since(start).Microseconds()) / 1000.0
	fmt.Printf("PASS: 加载 SDL3.dll 成功（%.3f ms）\n", loadMS)

	ver := sdl.GetVersion()
	fmt.Printf("SDL 运行时版本: %s\n", ver.String())

	if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
		fmt.Printf("FAIL: SDL_Init(VIDEO) 失败: %v\n", err)
		os.Exit(1)
	}
	defer sdl.Quit()

	window, err := sdl.CreateWindow(probeTitle, 640, 360, sdl.WINDOW_RESIZABLE)
	if err != nil {
		fmt.Printf("FAIL: SDL_CreateWindow 失败: %v\n", err)
		os.Exit(1)
	}
	defer window.Destroy()

	if err := window.Show(); err != nil {
		fmt.Printf("FAIL: SDL_ShowWindow 失败: %v\n", err)
		os.Exit(1)
	}

	w, h, err := window.SizeInPixels()
	if err != nil {
		fmt.Printf("FAIL: 读取窗口像素尺寸失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("PASS: 窗口已创建并显示，像素尺寸 %dx%d\n", w, h)
	fmt.Printf("窗口将在 %s 后自动关闭（也可以点关闭按钮或按 Esc 提前结束）\n", autoClose)

	// 事件泵：展示窗口直到自动关闭时间到、用户关闭窗口或按 Esc。
	deadline := time.Now().Add(autoClose)
	var ev sdl.Event
	for time.Now().Before(deadline) {
		if sdl.PollEvent(&ev) {
			switch ev.Type {
			case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
				fmt.Println("收到关闭事件，提前结束")
				fmt.Println("=== 判定: PASS（DLL 加载 + 窗口弹出均成功）===")
				return
			case sdl.EVENT_KEY_DOWN:
				if ev.KeyboardEvent().Scancode == sdl.SCANCODE_ESCAPE {
					fmt.Println("收到 Esc，提前结束")
					fmt.Println("=== 判定: PASS（DLL 加载 + 窗口弹出均成功）===")
					return
				}
			}
		} else {
			sdl.Delay(10)
		}
	}
	fmt.Println("=== 判定: PASS（DLL 加载 + 窗口弹出均成功；自动关闭）===")
}
