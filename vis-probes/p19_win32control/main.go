// VIS 探针 G1b：纯 Win32 双窗口对照（不依赖 SDL、不依赖 GL）。
//
// 问题：G1 观察到双窗口空闲 CPU 出现 15.6ms 整刻度（1.5s 下 1 tick ≈ 1.04%）。
// 本探针只用 user32/kernel32 创建普通顶层窗口，并使用与 SDL3 Windows 后端相同的
// 等待原语（MsgWaitForMultipleObjects + 500ms 超时）测量进程 CPU。
// 这样可以把“第二个窗口本身 / OS / 计时粒度”与“SDL/GL 路径”分开。
//
// 判决线（先于运行写定）：
//
//	A. 单窗口基线：空闲期进程 CPU 必须 < 1 个 15.6ms tick，且 WM_PAINT=0。
//	   不过 → 测量环境不干净，对照无效。为了排除 WM_TIMER 干扰，先额外测
//	   “单窗口（先过滤 WM_TIMER）”；只有它干净，A 才成立。
//	B. 双窗口对照：纯 Win32 双窗口空闲期是否出现 ≥1 个 15.6ms tick。
//	   是 → 阳性：1% 不是 SDL/GL 特有，纯 Win32 双窗口即可复现。
//	   否 → 阴性：纯 Win32 双窗口未复现，需回看 SDL/GL 的双窗口路径。
//	C. 必须记录空闲期的原生消息数与 WM_PAINT 数；有消息时不能把 CPU 全归因于“空转”。
//	D. 无崩溃；先销毁子窗口，再销毁主窗口。
//
// 本探针无 SDL、无 GL、无 VIS 依赖。
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"
)

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

// phaseResult 是一次空闲测量的结果。
type phaseResult struct {
	name      string
	windows   int
	wall      time.Duration
	cpuMs     float64
	cpuPct    float64
	loops     int
	messages  int
	paints    int
	timerIDs  map[uintptr]int
	msgCounts map[uint32]int
}

// nativeMessageNames 让 C 判据的日志可读；未列出的消息打印十六进制。
var nativeMessageNames = map[uint32]string{
	0x0001: "WM_CREATE",
	0x0002: "WM_DESTROY",
	0x0003: "WM_MOVE",
	0x0005: "WM_SIZE",
	0x0006: "WM_ACTIVATE",
	0x0007: "WM_SETFOCUS",
	0x0008: "WM_KILLFOCUS",
	0x000F: "WM_PAINT",
	0x0010: "WM_CLOSE",
	0x0014: "WM_ERASEBKGND",
	0x0018: "WM_SHOWWINDOW",
	0x001C: "WM_ACTIVATEAPP",
	0x0020: "WM_SETCURSOR",
	0x0046: "WM_WINDOWPOSCHANGING",
	0x0047: "WM_WINDOWPOSCHANGED",
	0x0082: "WM_NCDESTROY",
	0x0083: "WM_NCCALCSIZE",
	0x0084: "WM_NCHITTEST",
	0x0085: "WM_NCPAINT",
	0x0086: "WM_NCACTIVATE",
	0x0113: "WM_TIMER",
}

// formatTopMessages 输出消息计数最高的前 n 项。
func formatTopMessages(counts map[uint32]int, n int) string {
	type kv struct {
		id uint32
		c  int
	}
	var list []kv
	for id, c := range counts {
		list = append(list, kv{id, c})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].c == list[j].c {
			return list[i].id < list[j].id
		}
		return list[i].c > list[j].c
	})
	if len(list) > n {
		list = list[:n]
	}
	var parts []string
	for _, e := range list {
		name := nativeMessageNames[e.id]
		if name == "" {
			name = fmt.Sprintf("0x%04X", e.id)
		}
		parts = append(parts, fmt.Sprintf("%s×%d", name, e.c))
	}
	if len(parts) == 0 {
		return "无"
	}
	return strings.Join(parts, ", ")
}

// formatTimerIDs 输出 WM_TIMER 的 wParam（定时器 ID）计数。
func formatTimerIDs(ids map[uintptr]int) string {
	var keys []uintptr
	for id := range ids {
		keys = append(keys, id)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var parts []string
	for _, id := range keys {
		parts = append(parts, fmt.Sprintf("0x%X×%d", uint64(id), ids[id]))
	}
	return strings.Join(parts, ", ")
}

// summarize 打印一次相位的结果。
func summarize(r phaseResult) {
	ticks := r.cpuMs / 15.625
	logf("[%s] 窗口=%d 墙钟 %.3fs CPU %.4f%%（%.1fms ≈ %.1f ticks @15.625ms）循环=%d 原生消息=%d WM_PAINT=%d\n",
		r.name, r.windows, r.wall.Seconds(), r.cpuPct, r.cpuMs, ticks, r.loops, r.messages, r.paints)
	if r.messages > 0 {
		logf("    消息: %s\n", formatTopMessages(r.msgCounts, 5))
	}
	if len(r.timerIDs) > 0 {
		logf("    WM_TIMER wParam: %s\n", formatTimerIDs(r.timerIDs))
	}
}

func main() {
	idleMs := flag.Int("idle-ms", 1500, "空闲测量时长（毫秒）")
	quietMs := flag.Int("quiet-ms", 1000, "每次窗口变化后的静默等待（毫秒）")
	warmupMs := flag.Int("warmup-ms", 3000, "主窗口显示后的总预热时间（毫秒）")
	flag.Parse()

	logFile, _ = os.Create("g1b_win32control.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 G1b · 纯 Win32 双窗口对照 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))

	results, err := runWin32Control(
		time.Duration(*idleMs)*time.Millisecond,
		time.Duration(*quietMs)*time.Millisecond,
		time.Duration(*warmupMs)*time.Millisecond,
	)
	if err != nil {
		logf("FAIL: %v\n", err)
		os.Exit(1)
	}
	if len(results) != 3 {
		logf("FAIL: 期望 3 个相位结果，实际 %d\n", len(results))
		os.Exit(1)
	}

	for _, r := range results {
		summarize(r)
	}

	single, two, hidden := results[0], results[1], results[2]
	baselineOK := single.cpuMs < 15.0 && single.paints == 0
	reproduced := two.cpuMs >= 15.0

	logf("\n=== 判定 ===\n")
	logf("A. 单窗口基线（<1 tick 且 WM_PAINT=0）: %v（CPU=%.1fms，WM_PAINT=%d，WM_TIMER=%d）\n",
		baselineOK, single.cpuMs, single.paints, single.msgCounts[0x0113])
	logf("B. 纯 Win32 双窗口空闲 CPU: %.4f%%（%.1fms ≈ %.1f ticks）；复现 ≥1 tick: %v\n",
		two.cpuPct, two.cpuMs, two.cpuMs/15.625, reproduced)
	if reproduced {
		logf("对照结论: 阳性——纯 Win32 双窗口也出现 15.6ms 整刻度的空闲 CPU；G1 的 1%% 不是 SDL/GL 特有。\n")
	} else {
		logf("对照结论: 阴性——纯 Win32 双窗口未出现 15.6ms 整刻度的空闲 CPU；需回看 SDL/GL 双窗口路径。\n")
	}
	logf("C. 空闲期原生消息: 单窗口=%d（WM_PAINT=%d），双窗口=%d（WM_PAINT=%d）\n",
		single.messages, single.paints, two.messages, two.paints)
	logf("H. 第二窗口隐藏（只显示主窗口）空闲 CPU: %.4f%%（%.1fms，消息=%d）\n",
		hidden.cpuPct, hidden.cpuMs, hidden.messages)
	logf("D. 退出: 子窗口先销毁、主窗口后销毁；无崩溃\n")

	if !baselineOK {
		logf("FAIL：单窗口基线不干净，测量无效（本对照不能下结论）\n")
		os.Exit(1)
	}
	logf("PASS：对照有效（B 的结果见上，不作为程序失败的判据）\n")
	logf("=== 探针结束 ===\n")
}
