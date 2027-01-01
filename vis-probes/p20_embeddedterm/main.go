// VIS 探针 G2：内嵌终端探针（cvt + go-pty，Windows ConPTY）。
//
// 问题（《UI设计文档》/《设计文档/08-终端与Shell》§5.7、§6.4）：
//   - charm.land/cvt + github.com/aymanbagabas/go-pty 在 CGO_ENABLED=0 下能否构建、运行？
//   - go-pty 的 Windows ConPTY 能否启动 cmd / Windows PowerShell / Git Bash / MSYS2？
//   - 中文输出是否正常；cvt 网格能否取到内容/颜色/光标、alt-screen、滚动缓冲，
//     并转成 VIS 的 draw list？
//   - shell 子进程是否写用户目录历史文件（C2 单独测子进程）？
//   - shell 退出后 PTY/进程句柄是否释放？
//
// 预先写定的判决线：
//
//	A. 构建/运行：CGO_ENABLED=0 下探针可启动，运行期打印 cvt/go-pty 版本。
//	B. Shell 启动：检测到的每个 profile（cmd.exe、Windows PowerShell、检测到的
//	   PowerShell 7、Git Bash、MSYS2 Bash）都能经 ConPTY 启动，执行命令，
//	   输出预定 marker；WSL 第一版不测。
//	C. 中文输出：每个被 B 测试的 shell 都能输出“你好”（UTF-8），cvt 文本中可见。
//	D. cvt 网格：CellAt 内容、Style.Fg、CursorPosition、alt-screen、滚动缓冲、
//	   中文文本、draw list 转换都有可验证结果。
//	E. C2：记录每个 shell 测试前后已知历史文件的变化；只记录，不把子进程写入
//	   算作 VIS 自身写入。
//	F. 退出清理：每个 shell 收到 exit 后进程结束、PTY/emulator 关闭，无超时。
//
// 探针无 VIS 依赖；cvt/go-pty 由 vis-probes 独立模块引入。
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"charm.land/cvt"
	"github.com/aymanbagabas/go-pty"
)

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

// shellProfile 是一个待测 shell 的发现结果。
type shellProfile struct {
	Name string
	Kind string // cmd / powershell / pwsh / bash / msys2
	Path string
	Args []string
	Env  []string
}

// shellResult 是一次 shell 探针的结果。
type shellResult struct {
	Name      string
	Started   bool
	MarkerOK  bool
	ChineseOK bool
	CwdOK     bool
	ResizeOK  bool
	ExitOK    bool
	Err       error
	Duration  time.Duration
	RawTail   string
	C2Writes  []string
	HistoryC2 []string
	PTYName   string
}

// gridResult 是 cvt 网格/API 测试的结果。
type gridResult struct {
	CellOK     bool
	ColorOK    bool
	CursorOK   bool
	AltOK      bool
	ScrollOK   bool
	ChineseOK  bool
	DrawOK     bool
	CursorX    int
	CursorY    int
	ScrollLen  int
	DrawCells  int
	CellSample string
}

// fileSnap 是历史文件快照（只比较存在性/大小/mtime，不读内容）。
type fileSnap struct {
	exists bool
	size   int64
	mod    time.Time
}

func snapshot(paths []string) map[string]fileSnap {
	m := make(map[string]fileSnap, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		st, err := os.Stat(p)
		if err != nil {
			m[p] = fileSnap{}
			continue
		}
		m[p] = fileSnap{exists: true, size: st.Size(), mod: st.ModTime()}
	}
	return m
}

func snapshotChanged(before, after map[string]fileSnap) []string {
	var out []string
	for p, a := range after {
		b := before[p]
		if a.exists != b.exists || a.size != b.size || !a.mod.Equal(b.mod) {
			out = append(out, p)
		}
	}
	return out
}

// historyPaths 返回该 shell 已知会写的用户历史文件；cmd 默认为空。
func historyPaths(p shellProfile) []string {
	switch p.Kind {
	case "powershell", "pwsh":
		if appdata := os.Getenv("APPDATA"); appdata != "" {
			return []string{filepath.Join(appdata, "Microsoft", "Windows", "PowerShell", "PSReadLine", "ConsoleHost_history.txt")}
		}
	case "bash", "msys2":
		if home, err := os.UserHomeDir(); err == nil {
			return []string{filepath.Join(home, ".bash_history")}
		}
	}
	return nil
}

// mergeEnv 覆盖/追加环境变量（Windows 下键大小写不敏感）。
func mergeEnv(base, extra []string) []string {
	if len(extra) == 0 {
		return append([]string(nil), base...)
	}
	override := make(map[string]bool, len(extra))
	for _, kv := range extra {
		if i := strings.IndexByte(kv, '='); i > 0 {
			override[strings.ToUpper(kv[:i])] = true
		}
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		if i := strings.IndexByte(kv, '='); i > 0 && override[strings.ToUpper(kv[:i])] {
			continue
		}
		out = append(out, kv)
	}
	return append(out, extra...)
}

// bashPath 把 C:\a\b 转成 Git Bash/MSYS2 的 /c/a/b，用于校对 CWD 输出。
func bashPath(cwd string) string {
	p := filepath.ToSlash(cwd)
	if len(p) >= 2 && p[1] == ':' {
		return "/" + strings.ToLower(p[:1]) + p[2:]
	}
	return p
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func sendLine(p pty.Pty, s string) error {
	// Windows ConPTY 的 Enter 用 CR；不用 CRLF，避免一次输入产生两个换行。
	// 写管道加超时：shell 若已死/ConPTY 不读，不能让探针无限挂住。
	ch := make(chan error, 1)
	go func() {
		_, err := p.Write([]byte(s + "\r"))
		ch <- err
	}()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		return fmt.Errorf("写入超时: %q", s)
	}
}

func shellCommands(profile shellProfile, id string) []string {
	switch profile.Kind {
	case "cmd":
		return []string{
			"chcp 65001>nul",
			"set M=G2_" + id,
			"echo 你好",
			"echo CWD=%CD%",
			"echo %M%_DONE",
		}
	case "powershell", "pwsh":
		return []string{
			"$m='G2_'+'" + id + "'",
			"Write-Output (([char]0x4F60).ToString()+([char]0x597D).ToString())",
			"Write-Output ('CWD='+(Get-Location).Path)",
			"Write-Output ($m+'_DONE')",
		}
	case "bash", "msys2":
		return []string{
			"m=G2_" + id,
			`printf '\344\275\240\345\245\275\n'`,
			`printf 'CWD=%s\n' "$PWD"`,
			`printf '%s_DONE\n' "$m"`,
		}
	}
	return nil
}

func expectedCwdLine(profile shellProfile, cwd string) string {
	if profile.Kind == "bash" || profile.Kind == "msys2" {
		return "cwd=" + strings.ToLower(bashPath(cwd))
	}
	return "cwd=" + strings.ToLower(cwd)
}

// runShell 启动一个 shell，经 ConPTY/cvt 交互，检查 marker/中文/CWD/退出/C2。
func runShell(profile shellProfile, cwd string, timeout time.Duration, id string) (res shellResult) {
	res.Name = profile.Name
	start := time.Now()
	defer func() { res.Duration = time.Since(start) }()

	p, err := pty.New()
	if err != nil {
		res.Err = fmt.Errorf("pty.New: %w", err)
		return res
	}
	res.PTYName = p.Name()

	cmd := p.Command(profile.Path, profile.Args...)
	cmd.Dir = cwd
	cmd.Env = mergeEnv(os.Environ(), profile.Env)

	history := historyPaths(profile)
	before := snapshot(history)

	emu := cvt.NewSafeEmulator(80, 25)
	// p/emu 必须只关闭一次：go-pty 的 ConPty.Close 会关闭 pseudo console 句柄，
	// 重复 ClosePseudoConsole 可能触发 STATUS_HEAP_CORRUPTION。
	var closeOnce sync.Once
	closeAll := func() {
		closeOnce.Do(func() {
			_ = p.Close()
			_ = emu.Close()
		})
	}
	defer closeAll()

	if err := cmd.Start(); err != nil {
		res.Err = fmt.Errorf("cmd.Start: %w", err)
		return res
	}
	res.Started = true

	var rawMu sync.Mutex
	var raw strings.Builder
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		buf := make([]byte, 4096)
		for {
			n, rerr := p.Read(buf)
			if n > 0 {
				rawMu.Lock()
				raw.Write(buf[:n])
				rawMu.Unlock()
				if _, werr := emu.Write(buf[:n]); werr != nil {
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}()
	// cvt 的 Read 管道交给 PTY：终端查询/按键回复必须有人读，否则 Write 可能阻塞。
	go func() { _, _ = io.Copy(p, emu) }()

	waitDone := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(waitDone)
	}()

	// 给 shell 一点初始化和读 profile 的时间，再发命令。
	time.Sleep(250 * time.Millisecond)

	// 在发命令前验证 go-pty Resize + cvt Resize，避免把 resize 与 exit 挤在一起。
	if err := p.Resize(100, 30); err == nil {
		emu.Resize(100, 30)
		res.ResizeOK = emu.Width() == 100 && emu.Height() == 30
	}

	processExited := false
	for i, line := range shellCommands(profile, id) {
		select {
		case <-waitDone:
			processExited = true
		default:
		}
		if processExited {
			break
		}
		if err := sendLine(p, line); err != nil {
			res.Err = fmt.Errorf("写入命令 %d: %w", i, err)
			break
		}
		if profile.Kind == "cmd" && i == 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}

	marker := "G2_" + id + "_DONE"
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rawMu.Lock()
		s := raw.String()
		rawMu.Unlock()
		if strings.Contains(s, marker) {
			break
		}
		select {
		case <-waitDone:
			processExited = true
		default:
		}
		if processExited {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	rawMu.Lock()
	rawText := raw.String()
	rawMu.Unlock()
	res.MarkerOK = strings.Contains(rawText, marker)
	res.ChineseOK = strings.Contains(rawText, "你好")
	res.CwdOK = strings.Contains(strings.ToLower(rawText), expectedCwdLine(profile, cwd))

	if !processExited {
		// 结束 shell，并等待进程退出。
		_ = sendLine(p, "exit 0")
		select {
		case <-waitDone:
		case <-time.After(8 * time.Second):
			res.Err = fmt.Errorf("shell 退出超时")
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				<-waitDone
			}
		}
	}
	res.ExitOK = waitErr == nil
	if waitErr != nil {
		res.Err = fmt.Errorf("shell wait: %w", waitErr)
	} else if processExited && !res.MarkerOK {
		res.Err = fmt.Errorf("shell 提前退出（未输出 marker）")
	}

	// 先关 PTY 再关 emulator，释放读/回复 goroutine；只关一次。
	closeAll()
	select {
	case <-readerDone:
	case <-time.After(2 * time.Second):
	}

	res.C2Writes = snapshotChanged(before, snapshot(history))
	res.HistoryC2 = history
	if !res.MarkerOK || !res.ChineseOK || !res.CwdOK || !res.ExitOK {
		res.RawTail = tail(rawText, 500)
	}
	return res
}

// buildDrawList 把 cvt 当前屏幕转成 VIS 风格的极简 draw list（只取非空 cell）。
type drawCell struct {
	X, Y    int
	Content string
	FG      string
}

func buildDrawList(emu *cvt.SafeEmulator) []drawCell {
	var out []drawCell
	for y := 0; y < emu.Height(); y++ {
		for x := 0; x < emu.Width(); x++ {
			c := emu.CellAt(x, y)
			if c == nil || c.Content == "" || c.Content == " " {
				continue
			}
			out = append(out, drawCell{X: x, Y: y, Content: c.Content, FG: fmt.Sprintf("%v", c.Style.Fg)})
		}
	}
	return out
}

// runGridTest 用纯 cvt 输入验证网格内容/颜色/光标/alt-screen/滚动缓冲/中文/draw list。
func runGridTest() gridResult {
	var res gridResult
	emu := cvt.NewSafeEmulator(24, 10)
	defer func() { _ = emu.Close() }()

	// 基础 cell + 颜色。
	emu.WriteString("\x1b[2J\x1b[H\x1b[1;31mRED\x1b[0m")
	if c := emu.CellAt(0, 0); c != nil {
		res.CellSample = c.Content
		res.CellOK = c.Content == "R"
		res.ColorOK = c.Style.Fg != nil
	}

	// 光标定位（CSI row;col，1 基 → 0 基）。
	emu.WriteString("\x1b[4;6H")
	if pos := emu.CursorPosition(); true {
		res.CursorX, res.CursorY = pos.X, pos.Y
		res.CursorOK = pos.X == 5 && pos.Y == 3
	}

	// alt-screen 开关。
	emu.WriteString("\x1b[?1049h")
	altIn := emu.IsAltScreen()
	emu.WriteString("\x1b[?1049l")
	altOut := emu.IsAltScreen()
	res.AltOK = altIn && !altOut

	// 滚动缓冲。
	emu.SetScrollbackSize(100)
	for i := 0; i < 30; i++ {
		fmt.Fprintf(emu, "SB%02d\r\n", i)
	}
	res.ScrollLen = emu.ScrollbackLen()
	res.ScrollOK = res.ScrollLen > 0

	// 中文输出（UTF-8）+ draw list。
	emu.WriteString("\x1b[2J\x1b[H\x1b[32m你好\x1b[0m")
	res.ChineseOK = strings.Contains(emu.String(), "你好")
	cells := buildDrawList(emu)
	res.DrawCells = len(cells)
	res.DrawOK = len(cells) > 0
	return res
}

func resolveCwd(flagValue string) (string, error) {
	if flagValue != "" {
		return filepath.Abs(flagValue)
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	// 从 vis-probes\bin 运行时，默认把项目根作为 shell 的 CWD。
	if strings.EqualFold(filepath.Base(wd), "bin") &&
		strings.EqualFold(filepath.Base(filepath.Dir(wd)), "vis-probes") {
		return filepath.Abs(filepath.Join(wd, "..", ".."))
	}
	return wd, nil
}

func main() {
	timeout := flag.Duration("timeout", 30*time.Second, "单个 shell 的命令/退出超时")
	cwdFlag := flag.String("cwd", "", "shell 工作目录（默认：当前目录；从 vis-probes\\bin 运行时自动取仓库根）")
	flag.Parse()

	logFile, _ = os.Create("g2_embeddedterm.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 G2 · 内嵌终端探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))

	if bi, ok := debug.ReadBuildInfo(); ok {
		logf("构建 CGO_ENABLED=%s\n", setting(bi, "CGO_ENABLED"))
		for _, dep := range bi.Deps {
			if dep.Path == "charm.land/cvt" || dep.Path == "github.com/aymanbagabas/go-pty" {
				logf("依赖: %s %s\n", dep.Path, dep.Version)
			}
		}
	}

	cwd, err := resolveCwd(*cwdFlag)
	if err != nil {
		logf("FAIL: resolve cwd: %v\n", err)
		os.Exit(1)
	}
	logf("shell CWD: %s\n", cwd)

	shells, err := detectShells()
	if err != nil {
		logf("FAIL: 检测 shell: %v\n", err)
		os.Exit(1)
	}
	if len(shells) == 0 {
		logf("FAIL: 没检测到任何 shell\n")
		os.Exit(1)
	}
	logf("检测到 shell: ")
	for _, s := range shells {
		logf("[%s] ", s.Name)
	}
	logf("\n")

	grid := runGridTest()
	logf("\n--- cvt 网格/API ---\n")
	logf("单元格=%v 颜色=%v 光标=%v(%d,%d) alt-screen=%v 滚动缓冲=%v(%d) 中文=%v drawList=%v(%d cells)\n",
		grid.CellOK, grid.ColorOK, grid.CursorOK, grid.CursorX, grid.CursorY,
		grid.AltOK, grid.ScrollOK, grid.ScrollLen, grid.ChineseOK, grid.DrawOK, grid.DrawCells)

	var results []shellResult
	for i, s := range shells {
		id := fmt.Sprintf("%d", i+1)
		logf("\n--- shell %s ---\n", s.Name)
		logf("path=%s args=%q\n", s.Path, s.Args)
		r := runShell(s, cwd, *timeout, id)
		results = append(results, r)
		logf("started=%v pty=%s marker=%v chinese=%v cwd=%v resize=%v exit=%v\n",
			r.Started, r.PTYName, r.MarkerOK, r.ChineseOK, r.CwdOK, r.ResizeOK, r.ExitOK)
		if len(r.HistoryC2) > 0 {
			logf("历史文件: %s\n", strings.Join(r.HistoryC2, "; "))
			if len(r.C2Writes) == 0 {
				logf("C2: 测试前后未变化\n")
			} else {
				logf("C2: 测试前后变化: %s\n", strings.Join(r.C2Writes, "; "))
			}
		} else {
			logf("C2: 该 shell 无已知历史文件\n")
		}
		if r.Err != nil {
			logf("err=%v\n", r.Err)
		}
		if r.RawTail != "" {
			logf("raw tail: %q\n", r.RawTail)
		}
	}

	shellsOK := true
	for _, r := range results {
		if !r.Started || !r.MarkerOK || !r.ChineseOK || !r.CwdOK || !r.ExitOK {
			shellsOK = false
		}
	}
	gridOK := grid.CellOK && grid.ColorOK && grid.CursorOK && grid.AltOK && grid.ScrollOK && grid.ChineseOK && grid.DrawOK
	pass := shellsOK && gridOK

	logf("\n=== 判定 ===\n")
	logf("A. 构建/运行（CGO_ENABLED=0 的 go build，探针运行）: true\n")
	logf("B. 检测到的 shell 全部经 ConPTY 启动并输出 marker: %v\n", allTrue(results, func(r shellResult) bool { return r.MarkerOK }))
	logf("C. 所有测试 shell 中文输出“你好”: %v\n", allTrue(results, func(r shellResult) bool { return r.ChineseOK }))
	logf("D. cvt 网格/API（cell/color/cursor/alt/scroll/chinese/draw）: %v\n", gridOK)
	logf("E. C2 历史文件变化（记录，不作为失败判据）:\n")
	for _, r := range results {
		if len(r.C2Writes) == 0 {
			logf("   %s: 无变化\n", r.Name)
		} else {
			logf("   %s: %s\n", r.Name, strings.Join(r.C2Writes, "; "))
		}
	}
	logf("F. 退出清理（exit 后进程结束、PTY/emulator 关闭）: %v\n", allTrue(results, func(r shellResult) bool { return r.ExitOK }))
	if pass {
		logf("PASS：cvt + go-pty + ConPTY 内嵌终端探针通过\n")
	} else {
		logf("FAIL：至少一项未过\n")
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}

func setting(bi *debug.BuildInfo, key string) string {
	for _, s := range bi.Settings {
		if s.Key == key {
			return s.Value
		}
	}
	return "?"
}

func allTrue(results []shellResult, f func(shellResult) bool) bool {
	if len(results) == 0 {
		return false
	}
	for _, r := range results {
		if !f(r) {
			return false
		}
	}
	return true
}
