// VIS 探针 F1：零写入探针。
//
// 问题（设计文档 §6.7 F1 / 宪法 C2）：
//
//	运行期只写自身文件夹（含可见的 build/），绝不写注册表、环境变量、
//	AppData、用户目录。本探针要给出可复现的“越界写入”检测器，并对
//	VIS 主路径（SDL3 + OpenGL 3.3 core 窗口 + 文本中间件）断言零越界写入。
//
// 判决线（预先写定；设计文档未给数字判决线）：
//
//	A. 检测器有效：阴性对照（空负载）零检出；阳性对照（故意写 HKCU +
//	   写重定向后的 LOCALAPPDATA）两类写入都被检出。
//	B. 主路径零越界写入：下列负载在“只允许写探针自身文件夹”的纪律下，
//	   注册表与用户目录零写入：
//	     - 纯 SDL 窗口（非 GL）
//	     - SDL3 + OpenGL 3.3 core 窗口（VIS 主路径）
//	     - go-glyph 文本系统（AddFontFile + LayoutText）
//	C. 备选路径：go-glyph AddFontBytes 写 TEMP（记录项，不作主路径判据；VIS 用 AddFontFile）。
//
// 2026-12-29 开工评审决定（写入设计文档 §9）：
//
//	C2 拆分为“VIS 自身写入 = 0”+“GPU 驱动自有键/缓存目录 allowlist”。
//	allowlist 仅覆盖驱动厂商域（HKCU\SOFTWARE\AMD、HKCU\SOFTWARE\NVIDIA Corporation、
//	%LOCALAPPDATA%\AMD|NVIDIA|D3DSCache、%APPDATA%\AMD|NVIDIA）；未登记的写入仍判违规。
//	因此本探针默认打开 -allow-driver；-allow-driver=false 可回到严格的“零写入”口径。
//
// 检测方法（无需管理员 / procmon / ETW）：
//  1. 注册表：RegOverridePredefKey 把 HKCR/HKCU/HKLM/HKU/HKCC 分别重定向到
//     五个独立 canary 键，负载运行后逐条比对真实注册表：只有“真实注册表里
//     不存在的新键/新值”才算写入；“已存在键上的只读打开”记为 existing，
//     不计写入（否则会把 open-with-create 的查询误报成写）。
//  2. 文件：把 LOCALAPPDATA/APPDATA/USERPROFILE/TEMP/TMP/HOME 重定向到
//     探针自建 trap 目录（写入陷阱）；负载运行后扫描 trap 新文件。
//     同时快照真实高风险目录（LOCALAPPDATA/APPDATA 下的 AMD、NVIDIA、
//     D3DSCache、SDL3）——用于捕捉不理会环境变量、直接走 KnownFolder
//     的写入者。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/go-gui-org/go-glyph"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

// ---------- Win32 注册表重定向 ----------

var (
	advapi32              = syscall.NewLazyDLL("advapi32.dll")
	procRegOverridePredef = advapi32.NewProc("RegOverridePredefKey")
	procRegDeleteTreeW    = advapi32.NewProc("RegDeleteTreeW")
)

// 预定义键句柄必须符号扩展成 64 位，否则 RegOverridePredefKey 返回
// ERROR_INVALID_HANDLE(6)。实测：0x80000001 -> 6，0xFFFFFFFF80000001 -> 0。
const (
	predefClassesRoot = uintptr(0xFFFFFFFF80000000)
	predefCurrentUser = uintptr(0xFFFFFFFF80000001)
	predefLocalMach   = uintptr(0xFFFFFFFF80000002)
	predefUsers       = uintptr(0xFFFFFFFF80000003)
	predefCurConfig   = uintptr(0xFFFFFFFF80000005)
)

type regRoot struct {
	tag    string // canary 子键名
	predef uintptr
	real   registry.Key
	canary string // 相对 HKCU 的 canary 路径
}

var regRoots = []regRoot{
	{"CR", predefClassesRoot, registry.CLASSES_ROOT, `Software\VISF1Canary\CR`},
	{"CU", predefCurrentUser, registry.CURRENT_USER, `Software\VISF1Canary\CU`},
	{"LM", predefLocalMach, registry.LOCAL_MACHINE, `Software\VISF1Canary\LM`},
	{"U", predefUsers, registry.USERS, `Software\VISF1Canary\U`},
	{"CC", predefCurConfig, registry.CURRENT_CONFIG, `Software\VISF1Canary\CC`},
}

func overridePredef(predef, key uintptr) error {
	r1, _, e1 := procRegOverridePredef.Call(predef, key)
	if r1 != 0 {
		return fmt.Errorf("RegOverridePredefKey(0x%X): %v (ret=%d)", predef, e1, r1)
	}
	return nil
}

func deleteCanaryTree() {
	for _, r := range regRoots {
		p, _ := syscall.UTF16PtrFromString(r.canary)
		procRegDeleteTreeW.Call(uintptr(windows.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(p)))
	}
	p, _ := syscall.UTF16PtrFromString(`Software\VISF1Canary`)
	procRegDeleteTreeW.Call(uintptr(windows.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(p)))
}

// createCanaries 建 5 个 canary 键并返回它们的句柄（保持打开，供重定向使用）。
func createCanaries() (map[string]windows.Handle, error) {
	deleteCanaryTree()
	handles := map[string]windows.Handle{}
	for _, r := range regRoots {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, r.canary, registry.ALL_ACCESS)
		if err != nil {
			closeCanaries(handles)
			return nil, err
		}
		k.Close()
		var h windows.Handle
		if err := windows.RegOpenKeyEx(windows.HKEY_CURRENT_USER, windows.StringToUTF16Ptr(r.canary), 0, windows.KEY_ALL_ACCESS, &h); err != nil {
			closeCanaries(handles)
			return nil, err
		}
		handles[r.tag] = h
	}
	return handles, nil
}

func closeCanaries(handles map[string]windows.Handle) {
	for _, h := range handles {
		windows.RegCloseKey(h)
	}
}

func applyOverrides(handles map[string]windows.Handle) error {
	for _, r := range regRoots {
		if err := overridePredef(r.predef, uintptr(handles[r.tag])); err != nil {
			return err
		}
	}
	return nil
}

func restoreOverrides() error {
	for _, r := range regRoots {
		if err := overridePredef(r.predef, 0); err != nil {
			return err
		}
	}
	return nil
}

type canaryEntry struct {
	relPath string
	values  map[string]any
}

func readCanaryTree(path string) []canaryEntry {
	var out []canaryEntry
	var walk func(prefix, rel string)
	walk = func(prefix, rel string) {
		k, err := registry.OpenKey(registry.CURRENT_USER, prefix, registry.READ)
		if err != nil {
			return
		}
		defer k.Close()
		vals, _ := k.ReadValueNames(-1)
		e := canaryEntry{relPath: rel, values: map[string]any{}}
		for _, v := range vals {
			data, _, err := k.GetBinaryValue(v)
			if err == nil {
				e.values[v] = data
			}
		}
		if rel != "" {
			out = append(out, e)
		}
		names, _ := k.ReadSubKeyNames(-1)
		for _, n := range names {
			walk(prefix+`\`+n, rel+`\`+n)
		}
	}
	walk(path, "")
	return out
}

// classifyCanary 把 canary 内容与真实注册表比对：
// 返回 writes（真实注册表不存在的新键/新值/被改的值）、existing（已存在）、unknown（权限不足无法判定）。
func classifyCanary(handles map[string]windows.Handle) (writes, existing, unknown []string) {
	for _, r := range regRoots {
		entries := readCanaryTree(r.canary)
		for _, e := range entries {
			rel := strings.TrimPrefix(e.relPath, `\`)
			rk, err := registry.OpenKey(r.real, rel, registry.READ)
			if err != nil {
				if errors.Is(err, registry.ErrNotExist) {
					writes = append(writes, fmt.Sprintf("%s: KEY \\%s", r.tag, rel))
				} else {
					unknown = append(unknown, fmt.Sprintf("%s: KEY \\%s (%v)", r.tag, rel, err))
				}
				continue
			}
			existing = append(existing, fmt.Sprintf("%s: KEY \\%s", r.tag, rel))
			for name, data := range e.values {
				rdata, _, rerr := rk.GetBinaryValue(name)
				if rerr != nil {
					if errors.Is(rerr, registry.ErrNotExist) {
						writes = append(writes, fmt.Sprintf("%s: VAL \\%s\\%s", r.tag, rel, name))
					} else {
						unknown = append(unknown, fmt.Sprintf("%s: VAL \\%s\\%s (%v)", r.tag, rel, name, rerr))
					}
				} else if !reflect.DeepEqual(data, rdata) {
					writes = append(writes, fmt.Sprintf("%s: MODVAL \\%s\\%s", r.tag, rel, name))
				}
			}
			rk.Close()
		}
	}
	sort.Strings(writes)
	sort.Strings(existing)
	sort.Strings(unknown)
	return
}

// 真实注册表计数（不在重定向生效时调用）。
func realRegCounts() map[string]int {
	paths := []string{
		`Environment`,
		`SOFTWARE\AMD\HKIDs`,
		`SOFTWARE\AMD`,
		`SOFTWARE\NVIDIA Corporation`,
		`SOFTWARE\SDL3`,
	}
	out := map[string]int{}
	for _, p := range paths {
		k, err := registry.OpenKey(registry.CURRENT_USER, p, registry.READ)
		if err != nil {
			out[p] = -1
			continue
		}
		vals, _ := k.ReadValueNames(-1)
		subs, _ := k.ReadSubKeyNames(-1)
		out[p] = len(vals) + len(subs)
		k.Close()
	}
	return out
}

// ---------- 文件检测 ----------

func highRiskDirs() []string {
	local := os.Getenv("LOCALAPPDATA")
	roam := os.Getenv("APPDATA")
	return []string{
		filepath.Join(local, "AMD"),
		filepath.Join(local, "NVIDIA"),
		filepath.Join(local, "D3DSCache"),
		filepath.Join(roam, "AMD"),
		filepath.Join(roam, "NVIDIA"),
		filepath.Join(roam, "SDL3"),
	}
}

func snapshotTree(roots ...string) map[string]string {
	out := map[string]string{}
	for _, root := range roots {
		filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if info, e := d.Info(); e == nil {
				out[p] = fmt.Sprintf("%d|%d", info.Size(), info.ModTime().UnixNano())
			}
			return nil
		})
	}
	return out
}

func diffSnap(before, after map[string]string) []string {
	var out []string
	for p, v := range after {
		if bv, ok := before[p]; !ok {
			out = append(out, "ADD "+p)
		} else if bv != v {
			out = append(out, "MOD "+p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			out = append(out, "DEL "+p)
		}
	}
	sort.Strings(out)
	return out
}

func redirectEnv(trap string) [][2]string {
	saved := make([][2]string, 0, 6)
	for _, kv := range [][2]string{
		{"LOCALAPPDATA", filepath.Join(trap, "LocalAppData")},
		{"APPDATA", filepath.Join(trap, "RoamingAppData")},
		{"USERPROFILE", filepath.Join(trap, "Profile")},
		{"TEMP", filepath.Join(trap, "Temp")},
		{"TMP", filepath.Join(trap, "Temp")},
		{"HOME", filepath.Join(trap, "Profile")},
	} {
		saved = append(saved, [2]string{kv[0], os.Getenv(kv[0])})
		_ = os.Setenv(kv[0], kv[1])
	}
	return saved
}

func restoreEnv(saved [][2]string) {
	for _, kv := range saved {
		_ = os.Setenv(kv[0], kv[1])
	}
}

// ---------- 记录型 DrawBackend（供 go-glyph 负载用） ----------

type recBackend struct{}

func (b *recBackend) NewTexture(w, h int) glyph.TextureID        { return 1 }
func (b *recBackend) UpdateTexture(id glyph.TextureID, d []byte) {}
func (b *recBackend) DeleteTexture(id glyph.TextureID)           {}
func (b *recBackend) DrawTexturedQuad(glyph.TextureID, glyph.Rect, glyph.Rect, glyph.Color) {
}
func (b *recBackend) DrawFilledRect(glyph.Rect, glyph.Color) {}
func (b *recBackend) DrawTexturedQuadTransformed(glyph.TextureID, glyph.Rect, glyph.Rect, glyph.Color, glyph.AffineTransform) {
}
func (b *recBackend) DPIScale() float32 { return 1 }
func (b *recBackend) UpdateTextureRect(glyph.TextureID, []byte, int, int, int, int, int) {
}
func (b *recBackend) DrawFilledRectTransformed(glyph.Rect, glyph.Color, glyph.AffineTransform) {
}

// ---------- 负载 ----------

func sdlDLLPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "SDL3.dll"
	}
	// bin\p16_zerowrite.exe -> vis-probes\third_party\SDL3\SDL3.dll
	probes := filepath.Dir(filepath.Dir(exe))
	return filepath.Join(probes, "third_party", "SDL3", "SDL3.dll")
}

func runWorkload(name string) []string {
	var notes []string
	switch name {
	case "control":
		time.Sleep(300 * time.Millisecond)
	case "positive":
		// 阳性对照：故意越界写注册表 + 写重定向后的 LOCALAPPDATA。
		k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\VISF1Positive`, registry.ALL_ACCESS)
		if err != nil {
			notes = append(notes, "positive CreateKey: "+err.Error())
		} else {
			_ = k.SetStringValue("Mark", "1")
			k.Close()
		}
		p := filepath.Join(os.Getenv("LOCALAPPDATA"), "positive.txt")
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			notes = append(notes, "positive WriteFile: "+err.Error())
		}
	case "window":
		dll := sdlDLLPath()
		if err := sdl.LoadLibrary(dll); err != nil {
			notes = append(notes, "LoadLibrary: "+err.Error())
			return notes
		}
		if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
			notes = append(notes, "Init: "+err.Error())
			return notes
		}
		win, err := sdl.CreateWindow("VIS F1 window", 320, 240, sdl.WINDOW_HIDDEN)
		if err != nil {
			notes = append(notes, "CreateWindow: "+err.Error())
		} else {
			time.Sleep(300 * time.Millisecond)
			win.Destroy()
		}
		sdl.Quit()
	case "goglyph":
		font := `C:\Windows\Fonts\consola.ttf`
		if _, err := os.Stat(font); err != nil {
			notes = append(notes, "字体不存在，跳过 go-glyph 负载")
			return notes
		}
		ts, err := glyph.NewTextSystem(&recBackend{})
		if err != nil {
			notes = append(notes, "NewTextSystem: "+err.Error())
			return notes
		}
		if err := ts.AddFontFile(font); err != nil {
			notes = append(notes, "AddFontFile: "+err.Error())
			ts.Free()
			return notes
		}
		cfg := glyph.TextConfig{Style: glyph.TextStyle{FontName: "Consolas 16", Color: glyph.Color{R: 255, A: 255}}}
		_, _ = ts.LayoutText("abc 你好", cfg)
		ts.Free()
	case "goglyphbytes":
		font := `C:\Windows\Fonts\consola.ttf`
		data, err := os.ReadFile(font)
		if err != nil {
			notes = append(notes, "读取字体失败: "+err.Error())
			return notes
		}
		ts, err := glyph.NewTextSystem(&recBackend{})
		if err != nil {
			notes = append(notes, "NewTextSystem: "+err.Error())
			return notes
		}
		if err := ts.AddFontBytes(data); err != nil {
			notes = append(notes, "AddFontBytes: "+err.Error())
		} else {
			cfg := glyph.TextConfig{Style: glyph.TextStyle{FontName: "Consolas 16", Color: glyph.Color{R: 255, A: 255}}}
			_, _ = ts.LayoutText("abc", cfg)
			// 故意不调用 Free：AddFontBytes 会先写 os.TempDir()/goglyph-font-*.ttf，
			// Free 时删除。保留文件到快照之后，才能让 trap 看到这次“临时越界写入”。
			notes = append(notes, "AddFontBytes 会写 os.TempDir()/goglyph-font-*.ttf（Free 时删除）；本负载不调用 Free 以观察该写入")
		}
	case "gl":
		dll := sdlDLLPath()
		if err := sdl.LoadLibrary(dll); err != nil {
			notes = append(notes, "LoadLibrary: "+err.Error())
			return notes
		}
		if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
			notes = append(notes, "Init: "+err.Error())
			return notes
		}
		_ = sdl.GL_SetAttribute(sdl.GL_CONTEXT_MAJOR_VERSION, 3)
		_ = sdl.GL_SetAttribute(sdl.GL_CONTEXT_MINOR_VERSION, 3)
		_ = sdl.GL_SetAttribute(sdl.GL_CONTEXT_PROFILE_MASK, sdl.GL_CONTEXT_PROFILE_CORE)
		win, err := sdl.CreateWindow("VIS F1 gl", 320, 240, sdl.WINDOW_OPENGL|sdl.WINDOW_HIDDEN)
		if err != nil {
			notes = append(notes, "CreateWindow: "+err.Error())
			sdl.Quit()
			return notes
		}
		ctx, err := sdl.GL_CreateContext(win)
		if err != nil {
			notes = append(notes, "GL_CreateContext: "+err.Error())
			win.Destroy()
			sdl.Quit()
			return notes
		}
		sdl.GL_SwapWindow(win)
		time.Sleep(500 * time.Millisecond)
		sdl.GL_DestroyContext(ctx)
		win.Destroy()
		sdl.Quit()
	default:
		notes = append(notes, "未知负载: "+name)
	}
	return notes
}

// ---------- 一次测量 ----------

type runResult struct {
	name       string
	notes      []string
	regWrites  []string
	regExist   []string
	regUnknown []string
	realReg    []string
	trapWrites []string
	realFiles  []string
}

func run(name string, useOverride, useEnv bool, dirs []string) runResult {
	r := runResult{name: name}
	var handles map[string]windows.Handle
	if useOverride {
		h, err := createCanaries()
		if err != nil {
			r.notes = append(r.notes, "createCanaries: "+err.Error())
			return r
		}
		handles = h
		defer func() {
			closeCanaries(handles)
			deleteCanaryTree()
		}()
	}
	// 重定向生效前：真实注册表与真实高风险目录快照。
	realRegBefore := realRegCounts()
	realBefore := snapshotTree(dirs...)

	trap := filepath.Join(os.TempDir(), "vis-f1-trap-"+name)
	_ = os.RemoveAll(trap)
	trapBefore := map[string]string{}

	var saved [][2]string
	if useEnv {
		for _, d := range []string{"LocalAppData", "RoamingAppData", "Profile", "Temp"} {
			_ = os.MkdirAll(filepath.Join(trap, d), 0o755)
		}
		trapBefore = snapshotTree(trap)
		saved = redirectEnv(trap)
	}

	if useOverride {
		if err := applyOverrides(handles); err != nil {
			r.notes = append(r.notes, "applyOverrides: "+err.Error())
		}
	}

	r.notes = append(r.notes, runWorkload(name)...)
	time.Sleep(1200 * time.Millisecond) // 给驱动/异步写入落盘时间

	if useOverride {
		if err := restoreOverrides(); err != nil {
			r.notes = append(r.notes, "restoreOverrides: "+err.Error())
		}
	}
	if useEnv {
		restoreEnv(saved)
	}

	if useOverride {
		r.regWrites, r.regExist, r.regUnknown = classifyCanary(handles)
	}
	r.realReg = diffCounts(realRegBefore, realRegCounts())
	r.trapWrites = diffSnap(trapBefore, snapshotTree(trap))
	r.realFiles = diffSnap(realBefore, snapshotTree(dirs...))

	_ = os.RemoveAll(trap)
	return r
}

func diffCounts(before, after map[string]int) []string {
	var out []string
	keys := make([]string, 0, len(before))
	for k := range before {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if before[k] != after[k] {
			out = append(out, fmt.Sprintf("%s: %d -> %d", k, before[k], after[k]))
		}
	}
	return out
}

func clean(r runResult) bool {
	return noViolations(r.regWrites) && noViolations(r.realReg) &&
		noViolations(r.trapWrites) && noViolations(r.realFiles)
}

// driverAllowlistEnabled 由 2026-12-29 开工评审决定：C2 拆成
// “VIS 自身写入=0”+“GPU 驱动自有写入 allowlist”。默认开启。
var driverAllowlistEnabled = true

// isDriverAllowlist 判断一条写入记录是否属于 GPU 驱动自有的注册表键
// 或缓存目录。只覆盖驱动厂商域；SDL3 / Environment 等不在此列。
func isDriverAllowlist(s string) bool {
	low := strings.ToLower(s)
	// 注册表：驱动厂商键（HKCU\SOFTWARE\AMD、NVIDIA Corporation）
	if strings.Contains(low, `software\amd`) || strings.Contains(low, `software\nvidia corporation`) {
		return true
	}
	// 文件：真实高风险目录（LOCALAPPDATA/APPDATA 下的厂商目录）
	for _, base := range []string{os.Getenv("LOCALAPPDATA"), os.Getenv("APPDATA")} {
		if base == "" {
			continue
		}
		for _, name := range []string{"AMD", "NVIDIA", "D3DSCache"} {
			if strings.Contains(low, strings.ToLower(filepath.Join(base, name))) {
				return true
			}
		}
	}
	// 文件：环境变量被 trap 重定向时的厂商目录段
	for _, seg := range []string{
		`\localappdata\amd`, `\localappdata\nvidia`, `\localappdata\d3dscache`,
		`\roamingappdata\amd`, `\roamingappdata\nvidia`,
	} {
		if strings.Contains(low, seg) {
			return true
		}
	}
	return false
}

func noViolations(list []string) bool {
	for _, s := range list {
		if driverAllowlistEnabled && isDriverAllowlist(s) {
			continue
		}
		return false
	}
	return true
}

func allowlistedCount(list []string) int {
	n := 0
	for _, s := range list {
		if isDriverAllowlist(s) {
			n++
		}
	}
	return n
}

func containsAny(list []string, substr string) bool {
	for _, s := range list {
		if strings.Contains(s, substr) {
			return true
		}
	}
	return false
}

func printList(label string, list []string) {
	logf("  %s: %d 条\n", label, len(list))
	for i, s := range list {
		if i >= 8 {
			logf("    ...（省略 %d 条）\n", len(list)-8)
			break
		}
		logf("    %s\n", s)
	}
}

func main() {
	allowDriver := flag.Bool("allow-driver", true, "把 GPU 驱动自有键/缓存目录视为 allowlist（2026-12-29 开工评审决定）")
	flag.Parse()
	driverAllowlistEnabled = *allowDriver

	logFile, _ = os.Create("f1_zerowrite.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 F1 · 零写入探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))
	logf("检测层:\n")
	logf("  L1 注册表: RegOverridePredefKey 把 HKCR/HKCU/HKLM/HKU/HKCC 分别重定向到 HKCU\\Software\\VISF1Canary\\{CR,CU,LM,U,CC}\n")
	logf("             只有“真实注册表不存在的新键/新值”才算写入；已存在键上的 open-with-create 记为 existing\n")
	logf("  L2 文件  : LOCALAPPDATA/APPDATA/USERPROFILE/TEMP/TMP/HOME -> 探针自建 trap\n")
	logf("  C2 边界: VIS 自身写入=0；GPU 驱动 allowlist=%v（SOFTWARE\\AMD、SOFTWARE\\NVIDIA Corporation、%%LOCALAPPDATA%%\\AMD|NVIDIA|D3DSCache、%%APPDATA%%\\AMD|NVIDIA）\n", driverAllowlistEnabled)
	logf("  真实高风险目录快照: %v\n", highRiskDirs())

	dirs := highRiskDirs()

	// 阴性/阳性对照 + 各负载。每个 run 独立建/删 canary 与 trap。
	control := run("control", true, true, dirs)
	positive := run("positive", true, true, dirs)
	window := run("window", true, true, dirs)
	goglyph := run("goglyph", true, true, dirs)
	goglyphBytes := run("goglyphbytes", true, true, dirs)
	glRaw := run("gl", false, false, dirs)
	glMit := run("gl", true, true, dirs)

	results := []runResult{control, positive, window, goglyph, goglyphBytes, glRaw, glMit}
	for _, r := range results {
		logf("\n--- 负载 %s ---\n", r.name)
		for _, n := range r.notes {
			logf("  note: %s\n", n)
		}
		printList("canary 注册表写入（新键/新值/改值）", r.regWrites)
		printList("canary existing（真实注册表已存在的打开）", r.regExist)
		if len(r.regUnknown) > 0 {
			printList("canary unknown（无法判定）", r.regUnknown)
		}
		printList("真实注册表变化", r.realReg)
		printList("trap 文件写入", r.trapWrites)
		printList("真实高风险目录变化", r.realFiles)
		if n := allowlistedCount(r.regWrites) + allowlistedCount(r.realReg) + allowlistedCount(r.realFiles); n > 0 {
			logf("  驱动 allowlist 命中: %d 条（不计入越界）\n", n)
		}
	}

	detectorOK := clean(control) &&
		containsAny(positive.regWrites, "VISF1Positive") &&
		containsAny(positive.trapWrites, "positive.txt")
	c2OK := clean(window) && clean(goglyph) && clean(glRaw) && clean(glMit)
	bytesClean := clean(goglyphBytes)
	// 2026-12-29：AddFontBytes 写 TEMP 是记录项，不作主路径判据；
	// VIS 使用 AddFontFile（C2 归一化由 internal/text 负责）。
	pass := detectorOK && c2OK

	logf("\n=== 判定 ===\n")
	logf("A. 检测器有效（阴性对照零检出、阳性对照两类都被检出）: %v\n", detectorOK)
	logf("   阴性对照 control clean=%v\n", clean(control))
	logf("   阳性对照 reg=%v trap=%v\n",
		containsAny(positive.regWrites, "VISF1Positive"),
		containsAny(positive.trapWrites, "positive.txt"))
	logf("B. 主路径零越界写入（窗口/文本 AddFontFile/GL 原样/GL 重定向；驱动 allowlist 开启）: %v\n", c2OK)
	logf("   window clean=%v, go-glyph AddFontFile clean=%v\n", clean(window), clean(goglyph))
	logf("   GL 原样: 真实注册表 %d 条、真实目录 %d 条\n", len(glRaw.realReg), len(glRaw.realFiles))
	logf("   GL 重定向: canary 注册表写入 %d 条、真实目录 %d 条\n", len(glMit.regWrites), len(glMit.realFiles))
	logf("C. go-glyph AddFontBytes 写 TEMP（记录项，非主路径判据）: trap 写入 %d 条\n", len(goglyphBytes.trapWrites))
	if pass {
		logf("PASS（带驱动 allowlist）：检测器有效；VIS 自身主路径零越界写入\n")
	} else if !detectorOK {
		logf("FAIL：检测器自身无效，结论不可用\n")
	} else {
		logf("FAIL：主路径存在非 allowlist 的越界写入\n")
	}

	if exe, e := os.Executable(); e == nil {
		summary := fmt.Sprintf("controlClean=%v positiveCaught=%v windowClean=%v goGlyphFileClean=%v goGlyphBytesClean=%v glRawRealFiles=%d glRawRealReg=%d glMitReg=%d glMitRealFiles=%d allowDriver=%v c2OK=%v pass=%v\n",
			clean(control),
			containsAny(positive.regWrites, "VISF1Positive") && containsAny(positive.trapWrites, "positive.txt"),
			clean(window), clean(goglyph), bytesClean,
			len(glRaw.realFiles), len(glRaw.realReg), len(glMit.regWrites), len(glMit.realFiles),
			driverAllowlistEnabled, c2OK, pass)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "f1_summary.txt"), []byte(summary), 0o644)
	}
	if !pass {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}
