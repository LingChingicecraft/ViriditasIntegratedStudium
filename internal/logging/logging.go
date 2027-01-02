// Package logging 是 VIS 的崩溃追溯日志：JSON Lines、单次运行一个文件、先于窗口启动。
//
// 为什么日志要先于窗口：SDL 加载、GL 属性、建窗、建 context 任何一步
// 都可能失败，甚至原生崩溃；如果日志在窗口之后才初始化，启动阶段反而没有
// 证据。main 在调用 app.Run 之前先 Open，session.start 先落盘，再进入
// SDL/GL 阶段。
//
// 为什么用 JSON Lines 而不是单个 JSON 文档：崩溃时最后一行可能只写了一半，
// JSONL 只损失最后一行；单个 JSON 数组会整体变成非法 JSON。每行一个完整
// 对象，也便于 tail/筛选/合并。
//
// 字段刻意保持精简（与用户确认的 P1 设计一致）：
//
//	每条记录：ts / level / event / data（可选）/ stack（panic 时）
//	会话信息只在 session.start 的 data 里：schema / session / pid / version /
//	go / os / arch / exe
//
// 不记录：F5 构建、工具链发现、项目识别、终端输出、文件内容、完整环境变量、
// 每帧/每次输入。那些不是崩溃追溯需要的东西，而且会让日志迅速膨胀。
//
// 存储位置：`<exe 所在目录>/data/logs/vis-<YYYYMMDD-HHMMSS>-<pid>.jsonl`。
// 这是 VIS 自身文件夹（C2 允许写自身文件夹）；不写 AppData/用户目录/TEMP。
//
// 保留策略：最近 20 个会话文件；Open 时清理最旧的。单次运行一个文件，
// 多实例不会交错；崩溃时文件停在半途，缺少 session.end 就是异常结束的信号。
//
// 写入策略：每条记录直接 Write 一行，不用 bufio 缓冲。崩溃时最怕用户态
// 缓冲里还有没落盘的数据；日志量很低，直接写更安全。日志写失败不影响程序
// 运行（vis 仍应能启动）；调用方在 Open 失败时退回 stderr/继续启动。
//
// 崩溃边界：Go panic 由 main 的 recover 记录 stack；goroutine panic、runtime
// fatal、GPU/驱动原生崩溃无法靠本包捕获，只能依赖最后一条已写记录与缺失的
// session.end。native SEH/minidump 留给后续 platform_win 增强。
//
// 线程安全：Logger 内部用互斥锁保护写入；Info/Error/Panic/End 可并发调用。
// 所有方法在 l==nil 时安全空操作，方便测试与“日志初始化失败仍能运行”路径。
//
// 字段值约定（读取方可以依赖）：
//
//	ts     字符串，格式 yyyy-MM-ddTHH:mm:ss.SSS+hh:mm；本地时区。
//	level  info / warn / error / fatal；不设 debug/trace（P1 不爬流水账）。
//	event  稳定的事件名，点分、小写、不可随意改名；见下方事件表。
//	data   对象，可为空；键为英文 snake_case；不含密钥/完整环境变量。
//	stack  字符串，仅 panic 事件出现；来自 runtime/debug.Stack()。
//
// 事件表（P1 的最小集）：
//
//	session.start   会话开始；data 带 schema/session/pid/version/go/os/arch/exe
//	sdl.load        进入 SDL3 加载（调用之前写；随后崩溃也能看到阶段）
//	sdl.init        进入 SDL_Init(VIDEO)
//	gl.attributes   进入 GL 属性设置
//	window.create   进入建窗；data 带 title/width/height
//	gl.context      进入 GL context 创建
//	gl.bind         进入 GL 入口绑定
//	gl.version      版本校验之后；data 带 major/minor/core
//	loop.enter      进入呼吸循环；data 带 smoke_secs
//	loop.exit       主循环返回；data 可带 error
//	startup.failed  app.Run 返回错误；data 带 error
//	panic           主 goroutine panic；level=fatal；data 带 panic，stack 带栈
//	session.end     会话结束；data 带 exit_code/duration_ms
//
// 事件语义：启动阶段事件在调用“之前”写。这样若原生崩溃发生在 SDL/GL
// 调用内部，最后一条事件就是“正在进入的阶段”；下一次事件/startup.failed
// 的出现表示该阶段已通过或失败。这是为了在无法 recover 的崩溃里仍能定位。
//
// 文件约定：
//
//   - 目录：<exe 目录>/data/logs（exe 目录，不是 cwd；双击时 cwd 可能是 System32）。
//   - 文件名：vis-<YYYYMMDD-HHMMSS>-<pid>[-N].jsonl；O_EXCL 防覆盖。
//   - 每个会话一个文件；最多保留 20 个；只清理 vis-*.jsonl。
//   - 不写 AppData/用户目录/TEMP；这是 C2 允许的“自身文件夹”写入。
//
// 退出约定：
//
//   - 正常退出走 End(exitCode) + Close()，最后一条是 session.end；
//   - panic 由 main 的 recover 捕获，先 Panic 再 End，exitCode=1；
//   - 崩溃（未 recover）不会写 session.end；下次读取时“缺少 session.end”
//     就是上次异常结束的直接证据；
//   - 日志初始化失败不影响 VIS 启动：main 打印 stderr 后以 nil Logger 继续。
//
// 为什么不让 app 直接创建 Logger：日志必须先于窗口/SDL 创建；main 是唯一
// 知道参数、退出码、panic 捕获点的地方。app 只接收 Logger 并写阶段事件。
//
// 与其他包的关系：
//   - main：OpenDefault、panic recover、Session.end；
//   - internal/app：SD​​L/GL/loop 阶段事件；
//   - internal/logging：不依赖 app/GL/SDL，可独立单元测试；
//   - 日志内容不进入 F5 构建（用户 2027-01-02 确认“F5 不写”）。
package logging

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// schemaVersion 是日志记录格式版本；字段变化时递增，读取方可据此兼容。
	schemaVersion = "vis.log.v1"
	// maxFiles 是保留的会话日志文件数；Open 时超出则删最旧。
	maxFiles = 20
	// logDirName/logSubDir 拼出默认日志目录 `<exe目录>/data/logs`。
	logDirName = "data"
	logSubDir  = "logs"
	// sessionIDBytes 是 session ID 的随机字节数（16 字节 = 32 位十六进制）。
	sessionIDBytes = 16
	// timestampLayout 是 ts 字段格式：毫秒 + 时区偏移（RFC3339 风格）。
	// Windows 上本地时区通常是 +08:00；用 Z07:00 让 UTC 时输出 Z。
	timestampLayout = "2006-01-02T15:04:05.000Z07:00"
)

// Logger 是一个会话的 JSONL 日志写入器。
//
// 生命周期：Open → Info/Error/Panic → End → Close。
// 只有 Open 创建文件；Close 之后所有写入静默丢弃。字段不导出，调用方只
// 通过方法写入，保证格式集中在这一处。
type Logger struct {
	// mu 保护 file/session/started/closed；写入必须串行化，
	// 否则多个 goroutine 的 JSON 行可能交错。
	mu      sync.Mutex
	file    *os.File
	path    string
	session string
	started time.Time
	closed  bool
}

// record 是单条 JSONL 记录的结构。
//
// 字段故意少：ts/level/event 是稳定接口，data 放事件细节，stack 只在 panic。
// 不要在这里加 session/pid/seq：会话信息只在 session.start，避免每行重复。
type record struct {
	TS    string         `json:"ts"`
	Level string         `json:"level"`
	Event string         `json:"event"`
	Data  map[string]any `json:"data,omitempty"`
	Stack string         `json:"stack,omitempty"`
}

// OpenDefault 打开默认目录（exe 同级的 data/logs）并写 session.start。
//
// 返回错误时调用方应继续启动（没有日志总比打不开窗口好），可把错误打印到
// stderr。默认目录来自 exe 位置，而不是当前工作目录：双击启动时 cwd 可能是
// System32，不能把日志写错地方。
func OpenDefault() (*Logger, error) {
	dir, err := DefaultDir()
	if err != nil {
		return nil, err
	}
	return Open(dir)
}

// DefaultDir 返回 exe 所在目录下的 data/logs。
//
// 使用 os.Executable 而非 os.Getwd：单文件夹分发的“自身文件夹”是 exe 所在
// 目录；双击时 cwd 不可靠。exe 路径解析失败直接返回错误，由调用方决定降级。
func DefaultDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("定位可执行文件: %w", err)
	}
	return filepath.Join(filepath.Dir(exe), logDirName, logSubDir), nil
}

// Open 在 dir 下创建本会话日志文件，写入 session.start，并返回 Logger。
//
// 步骤：
//  1. 创建目录（已存在不报错）；
//  2. 清理超过 maxFiles 的旧日志；
//  3. 生成 session ID 与唯一文件名（时间戳-PID，冲突时追加序号）；
//  4. 写 session.start（含 schema/session/pid/version/go/os/arch/exe）。
//
// 目录不可创建/文件不可创建时返回错误；清理失败不阻止打开（最多旧文件多留
// 几个，不影响本次日志）。
func Open(dir string) (*Logger, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("日志目录为空")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建日志目录 %s: %w", dir, err)
	}
	cleanupOld(dir)

	session := newSessionID()
	f, path, err := createLogFile(dir)
	if err != nil {
		return nil, err
	}
	l := &Logger{file: f, path: path, session: session, started: time.Now()}
	// session.start 是第一条记录：即使随后在 SDL/GL 启动阶段崩溃，文件里
	// 也已经能回答“哪次运行、什么版本、什么 exe”。
	l.Info("session.start", map[string]any{
		"schema":  schemaVersion,
		"session": session,
		"pid":     os.Getpid(),
		"version": buildVersion(),
		"go":      runtime.Version(),
		"os":      runtime.GOOS,
		"arch":    runtime.GOARCH,
		"exe":     executablePath(),
	})
	return l, nil
}

// Info 记录普通生命周期事件（启动阶段、主循环入口等）。
//
// data 可为 nil；为避免调用方在日志关闭后崩溃，方法对 nil Logger 安全。
func (l *Logger) Info(event string, data map[string]any) {
	l.write("info", event, data, "")
}

// Warn 记录可恢复但值得注意的情况（当前 P1 事件集未使用，保留给后续）。
func (l *Logger) Warn(event string, data map[string]any) {
	l.write("warn", event, data, "")
}

// Error 记录已处理/即将退出的错误（例如 startup.failed）。
func (l *Logger) Error(event string, data map[string]any) {
	l.write("error", event, data, "")
}

// Panic 记录主 goroutine 捕获到的 panic，并附带完整 stack。
//
// recovered 是 recover() 的返回值；stack 用 runtime/debug.Stack() 取得。
// 事件级别是 fatal；写完后由调用方 End/Close。其他 goroutine 的 panic 不能
// 被这里捕获（Go 不允许跨 goroutine recover），这是已知边界。
func (l *Logger) Panic(recovered any, stack []byte) {
	// fmt.Sprint 处理 nil/任意类型，不会因为 panic 值不可 JSON 化而失败。
	l.write("fatal", "panic", map[string]any{"panic": fmt.Sprint(recovered)}, string(stack))
}

// End 记录会话正常结束（含退出码与耗时）。
//
// 崩溃时不会调用 End，因此“缺少 session.end”= 上次会话异常结束。
// 即使退出码非 0，只要 End 写了，也说明进程走到了收尾（不是 hard crash）。
func (l *Logger) End(exitCode int) {
	if l == nil {
		// nil Logger 在 main 的日志初始化失败路径会出现；End 也必须空操作，
		// 否则 defer 里的收尾本身会 panic。
		return
	}
	// duration 用毫秒整数，避免浮点/时区歧义；started 在 Open 时记录。
	l.write("info", "session.end", map[string]any{
		"exit_code":   exitCode,
		"duration_ms": time.Since(l.started).Milliseconds(),
	}, "")
}

// Close 关闭日志文件；可重复调用。
//
// 写失败不报错（崩溃日志不应反向影响退出）；关闭后 write 静默丢弃。
// 不调用 Sync：每条记录本来就是一次 Write，正常 close 会让内核落盘；崩溃
// 场景下 Sync 也未必来得及。
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// Path 返回本会话日志文件的绝对路径（调试/测试用）。
func (l *Logger) Path() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.path
}

// write 是唯一的写入点：序列化一条 JSON + 换行，直接写入文件。
//
// 注意：
//   - 不缓冲（见包注释）；每条记录一次 Write，崩溃时最多损失正在写的一行；
//   - 加锁后再检查 closed，避免 Close 与并发写入竞争；
//   - 序列化/写入失败静默忽略：日志是诊断辅助，不得让主流程失败；
//   - 不自动 Sync：日志量低，但 Sync 会显著拖慢每次事件；崩溃后内核页缓存
//     通常仍会落盘。fatal/panic 之后的 Close 会走正常关闭。
func (l *Logger) write(level, event string, data map[string]any, stack string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.file == nil {
		return
	}
	rec := record{
		TS:    time.Now().Format(timestampLayout),
		Level: level,
		Event: event,
		Data:  data,
		Stack: stack,
	}
	b, err := json.Marshal(rec)
	if err != nil {
		// 事件 data 里出现不可 JSON 化的值（chan/func/NaN 等）：丢弃这条，
		// 但不要把错误抛给业务代码。
		return
	}
	b = append(b, '\n')
	_, _ = l.file.Write(b)
}

// createLogFile 创建唯一文件名：vis-<YYYYMMDD-HHMMSS>-<pid>[-N].jsonl。
//
// 用 O_EXCL 避免同一秒同 PID 的极端冲突；冲突时追加 -2/-3。创建失败
// （目录不可写等）返回错误；最多尝试 100 次，避免死循环。
func createLogFile(dir string) (*os.File, string, error) {
	base := fmt.Sprintf("vis-%s-%d", time.Now().Format("20060102-150405"), os.Getpid())
	for i := 1; i <= 100; i++ {
		name := base + ".jsonl"
		if i > 1 {
			name = fmt.Sprintf("%s-%d.jsonl", base, i)
		}
		path := filepath.Join(dir, name)
		// O_EXCL 才是“唯一文件名”的保证；不覆盖已有日志。
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			return f, path, nil
		}
		if !os.IsExist(err) {
			return nil, "", fmt.Errorf("创建日志文件 %s: %w", path, err)
		}
	}
	return nil, "", fmt.Errorf("无法创建唯一的日志文件（基名 %s）", base)
}

// cleanupOld 在 Open 时清理最旧的日志，保证新建后最多保留 maxFiles 个。
//
// 只匹配 `vis-*.jsonl`，不碰用户放进目录的其它文件。清理失败静默忽略：
// 多点旧日志不影响本次记录；不能让清理失败阻止程序启动。
func cleanupOld(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type oldFile struct {
		name string
		mod  time.Time
	}
	var files []oldFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		// 只认 VIS 自己的日志命名；不删除用户手工放进去的文件。
		if !strings.HasPrefix(name, "vis-") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, oldFile{name: name, mod: info.ModTime()})
	}
	// 新建一个文件后总数不超过 maxFiles：先删到 len < maxFiles。
	if len(files) < maxFiles {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].mod.Equal(files[j].mod) {
			return files[i].name < files[j].name
		}
		return files[i].mod.Before(files[j].mod)
	})
	remove := len(files) - maxFiles + 1
	for i := 0; i < remove; i++ {
		_ = os.Remove(filepath.Join(dir, files[i].name))
	}
}

// newSessionID 生成 32 位十六进制会话 ID；随机源失败时退回时间戳。
//
// 不追求加密强度，只需要在几份日志之间可区分；crypto/rand 在 Windows 上
// 正常可用。退回分支保证极端情况下仍能启动。
func newSessionID() string {
	b := make([]byte, sessionIDBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// buildVersion 取主模块版本（本地 build 通常是 (devel)）。
//
// 不包含依赖版本/构建设置：精简字段，避免 session.start 过长；需要时可用
// debug.ReadBuildInfo 在诊断工具里补充。
func buildVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "unknown"
}

// executablePath 返回当前 exe 的绝对路径；失败返回空串（不阻塞 Open）。
func executablePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}
