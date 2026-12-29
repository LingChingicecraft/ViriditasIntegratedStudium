// VIS 探针 F2：交叉编译握手探针。
//
// 问题（设计文档 §6.7 F2 / 宪法 C1、C5）：
//   - `GOOS=linux/darwin go build` 两分钟出活，确认平台接缝无 Win32 泄漏；
//   - 构建链仅依赖 Go 本体（CGO_ENABLED=0）。
//
// 判决线（预先写定；设计文档给了“两分钟出活”）：
//   - 五个目标（windows/amd64、linux/amd64、linux/arm64、darwin/amd64、
//     darwin/arm64）全部在 CGO_ENABLED=0 下构建成功；
//   - 冷缓存（全新 GOCACHE）下五个目标的总构建时间 < 120 秒；
//   - 非 Windows 目标（linux/darwin）的依赖图中不出现任何
//     golang.org/x/sys/windows 或 Win32 绑定包（无 Win32 泄漏）；
//   - 探针自身（含 seam 夹具）也能被交叉编译。
//
// 夹具：p17_crossbuild/seam 包 import 了 VIS 计划使用的整条平台无关依赖图
// （go-sdl3、purego、go-glyph、fsnotify、gopher-lua），本探针 import 该夹具，
// 所以交叉编译测试的是真实依赖链，而不是一个空 main。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"vis-probes/p17_crossbuild/seam"
)

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

type target struct {
	goos, goarch string
}

var targets = []target{
	{"windows", "amd64"},
	{"linux", "amd64"},
	{"linux", "arm64"},
	{"darwin", "amd64"},
	{"darwin", "arm64"},
}

func goBinary() string {
	if v := os.Getenv("GO"); v != "" {
		return v
	}
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	return `C:\Program Files\Go\bin\go.exe`
}

// runBuild 在给定环境块下构建 ./p17_crossbuild（含 seam 夹具）。
func runBuild(goBin, dir, cache string, t target, out string) (time.Duration, string, error) {
	cmd := exec.Command(goBin, "build", "-trimpath", "-ldflags", "-s -w", "-o", out, "./p17_crossbuild")
	// 先清掉外部 GOCACHE，再写入本次专用缓存目录（顺序不能反，否则刚写入的值也被过滤掉）。
	env := filterEnv(os.Environ(), "GOCACHE")
	env = append(env,
		"CGO_ENABLED=0",
		"GOOS="+t.goos,
		"GOARCH="+t.goarch,
		"GOCACHE="+cache,
		"GOFLAGS=-mod=mod",
	)
	cmd.Env = env
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	start := time.Now()
	err := cmd.Run()
	return time.Since(start), strings.TrimSpace(buf.String()), err
}

func filterEnv(env []string, key string) []string {
	prefix := key + "="
	out := env[:0]
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// depsFor 返回非 Windows 目标的依赖列表（go list -deps）。
func depsFor(goBin, dir string, t target) ([]string, error) {
	cmd := exec.Command(goBin, "list", "-deps", "-f", "{{.ImportPath}}", "./p17_crossbuild")
	env := append([]string{}, os.Environ()...)
	env = append(env,
		"CGO_ENABLED=0",
		"GOOS="+t.goos,
		"GOARCH="+t.goarch,
		"GOFLAGS=-mod=mod",
	)
	cmd.Env = env
	cmd.Dir = dir
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(errBuf.String()))
	}
	var deps []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			deps = append(deps, line)
		}
	}
	return deps, nil
}

func windowsLeaks(deps []string) []string {
	var leaks []string
	for _, d := range deps {
		low := strings.ToLower(d)
		if strings.Contains(low, "/windows") || strings.Contains(low, "win32") || strings.Contains(low, "syscall/js") {
			leaks = append(leaks, d)
		}
	}
	return leaks
}

func moduleInfo(goBin, dir string) string {
	cmd := exec.Command(goBin, "env", "GOMOD", "GOVERSION", "GOROOT")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "(无法读取 go env)"
	}
	return strings.ReplaceAll(strings.TrimSpace(string(out)), "\n", "; ")
}

func main() {
	flag.Parse()

	logFile, _ = os.Create("f2_crossbuild.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 F2 · 交叉编译握手探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))
	logf("模块: %s\n", moduleInfo(goBinary(), "."))
	logf("seam 夹具依赖: %v（Probe()=%d）\n", seam.Deps(), seam.Probe())

	goBin := goBinary()
	dir, err := os.Getwd()
	if err != nil {
		logf("FAIL: Getwd: %v\n", err)
		os.Exit(1)
	}
	// 若从 bin 目录运行，回到模块根（go.mod 所在目录）。
	for d := dir; ; d = filepath.Dir(d) {
		if _, e := os.Stat(filepath.Join(d, "go.mod")); e == nil {
			dir = d
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	logf("工作目录: %s\n", dir)

	outDir, err := os.MkdirTemp("", "vis-f2-build-*")
	if err != nil {
		logf("FAIL: MkdirTemp: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(outDir)
	cacheDir, err := os.MkdirTemp("", "vis-f2-gocache-*")
	if err != nil {
		logf("FAIL: MkdirTemp cache: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(cacheDir)

	logf("\n--- 1. 五目标交叉编译（CGO_ENABLED=0，冷 GOCACHE）---\n")
	allBuildOK := true
	var total time.Duration
	var buildLines []string
	for _, t := range targets {
		out := filepath.Join(outDir, fmt.Sprintf("vis-f2-%s-%s", t.goos, t.goarch))
		if t.goos == "windows" {
			out += ".exe"
		}
		dur, log, err := runBuild(goBin, dir, cacheDir, t, out)
		total += dur
		status := "OK"
		if err != nil {
			status = "FAIL"
			allBuildOK = false
		}
		line := fmt.Sprintf("%-8s %-5s %7.2fs  %s", t.goos, t.goarch, dur.Seconds(), status)
		logf("  %s\n", line)
		if err != nil {
			logf("    错误: %v\n", err)
			if log != "" {
				logf("    输出: %s\n", log)
			}
		} else if st, e := os.Stat(out); e == nil {
			logf("    产物: %s（%d bytes）\n", filepath.Base(out), st.Size())
		}
		buildLines = append(buildLines, line)
	}
	logf("总构建时间: %.2fs（阈值 < 120s）\n", total.Seconds())
	totalOK := total < 120*time.Second

	logf("\n--- 2. 非 Windows 目标的依赖图（无 Win32 泄漏）---\n")
	leakOK := true
	for _, t := range targets {
		if t.goos == "windows" {
			continue
		}
		deps, derr := depsFor(goBin, dir, t)
		if derr != nil {
			logf("  %s/%s: 依赖列表失败: %v\n", t.goos, t.goarch, derr)
			leakOK = false
			continue
		}
		leaks := windowsLeaks(deps)
		logf("  %s/%s: 依赖 %d 个，Win32/JS 泄漏 %d 个\n", t.goos, t.goarch, len(deps), len(leaks))
		for _, l := range leaks {
			logf("    LEAK %s\n", l)
			leakOK = false
		}
	}

	pass := allBuildOK && totalOK && leakOK
	logf("\n=== 判定 ===\n")
	logf("五目标全部构建成功: %v\n", allBuildOK)
	logf("冷缓存总构建时间 < 120s: %v（实际 %.2fs）\n", totalOK, total.Seconds())
	logf("非 Windows 依赖图无 Win32 泄漏: %v\n", leakOK)
	if pass {
		logf("PASS：交叉编译握手成立\n")
	} else {
		logf("FAIL\n")
	}

	if exe, e := os.Executable(); e == nil {
		summary := fmt.Sprintf("buildsOK=%v totalSec=%.2f totalOK=%v leakOK=%v pass=%v\n",
			allBuildOK, total.Seconds(), totalOK, leakOK, pass)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "f2_summary.txt"), []byte(summary), 0o644)
	}
	if !pass {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}
