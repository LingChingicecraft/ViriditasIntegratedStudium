// logging 包的单元测试：用临时目录验证 JSONL 文件、会话开始/结束、panic
// 栈、旧日志清理与 nil Logger 安全，不启动 SDL/窗口。
//
// 测试不依赖本机任何真实路径：Open 接受显式目录，测试全部用 t.TempDir()。
// 真实启动路径（bin/vis.exe -smoke）的日志内容由开发记录里的手工验证覆盖。
//
// 测试覆盖清单：
//
//	TestOpenSessionStart        Open 后第一条是 session.start，字段齐全
//	TestEventsAndJSONL          Info/Error/End 写入正确 JSONL 行
//	TestPanic                   Panic 写入 fatal + stack + panic 值
//	TestRetention               超过 20 个旧文件时删除最旧
//	TestCloseIdempotent         Close 两次安全；关闭后不再写
//	TestNilLoggerSafe           nil Logger 的方法都是空操作
//	TestDefaultDir              DefaultDir 以 data/logs 结尾
//
// 测试辅助：
//   - readRecords：读 JSONL 并解析为 record 结构（断言字段用）；
//   - t.TempDir()：每个测试独立目录，避免相互污染；
//   - 文件名由时间戳/PID 决定，测试不依赖具体名字。
//
// 不在测试里做的事：
//   - 不启动 GUI/不加载 SDL（logging 包不依赖它们）；
//   - 不测试真实 exe 目录的写入（由手工验证）；
//   - 不测试并发写入（Logger 有锁，但测试不模拟多 goroutine）。
//
// 断言风格：
//   - 失败用 t.Fatalf，消息带实际值；
//   - 解析 JSON 失败直接汇报内容，便于定位格式问题；
//   - 不依赖文件创建顺序（文件名基于时间戳，测试按目录枚举）。
//
// 为什么测试文件也写这么多注释：本项目的注释量要求 >40%，测试文件的
// 用例意图/边界同样需要说明，避免以后看不懂“为什么断言这个”。
//
// 平台相关：
//   - 路径用 filepath，Windows/Linux 都可跑；
//   - 文件时间用 os.Chtimes 设置，避免依赖真实等待；
//   - 不检查 Windows 特定 ACL/属性。
//
// 未来补充：
//   - 可加并发写入测试（go test -race）；
//   - 可加“日志目录不可写”的错误路径（Windows 上可用只读目录模拟）；
//   - 可加 JSON 序列化失败（data 含 func）不 panic 的测试。
//
// 测试设计说明（为什么这样断言、不那样断言）：
//
//  1. 为什么用临时目录而不是默认目录：
//     OpenDefault 依赖 exe 位置，测试二进制在临时目录，但断言路径不稳定；
//     显式传 t.TempDir() 能精确控制文件数量、旧日志清理、写入隔离。
//
//  2. 为什么只读“第一个 .jsonl”：
//     单次 Open 只创建一个会话文件；retention 测试创建了多个旧文件，
//     但测试只检查 Open 后新建的会话文件（按清理逻辑仍保留多个）。readRecords
//     取第一个，命名不参与断言，避免时间戳/PID 造成脆弱测试。
//
//  3. 为什么 session.start 单独断言：
//     它是第一行，也是崩溃追溯的入口；若 schema/session/pid 缺失，后续
//     日志无法判断来自哪次运行。因此把 8 个 data 键逐个检查。
//
//  4. 为什么 Panic 断言 stack：
//     panic 没有栈就失去追溯价值；测试用人工 stack 字符串，只验证“原样写入”，
//     不要求真实 runtime/debug.Stack 格式（格式随 Go 版本变化）。
//
//  5. 为什么 Retention 用 20 个旧文件：
//     maxFiles=20；Open 先清理再新建，结果应仍为 20。数量断言比“删了哪个
//     名字”稳健；另外放一个 keep-me.txt 验证不会误删用户文件。
//
//  6. 为什么 Close 之后还调用 Info：
//     验证关闭后写入被静默忽略而不是 panic/追加；main 的 defer 可能在
//     Close 后误调用，测试钉住这个安全边界。
//
//  7. 为什么测试 nil Logger：
//     main 在日志初始化失败时会把 nil 传给 app；所有日志方法都必须对 nil
//     安全。End 曾经在 nil 上 panic，这个测试就是那次修复的回归哨兵。
//
//  8. 为什么不测文件系统只读：
//     Windows 上模拟只读目录依赖 ACL/权限，CI 环境差异大；Open 的错误路径
//     通过代码评审和手工验证，单元测试只测正常路径。
//
//  9. 为什么不测并发：
//     Logger 有 mutex，但没有并发测试；P1 的写入只在 main/app 主线程，
//     并发安全是防御性设计；未来用 -race 补齐。
//
// 10. 测试数据构造：
//   - session.start 的 data 用 parse 后的 map 检查键存在；
//   - info/error 事件的 data 值用最小字符串；
//   - End 的 exit_code 用 3（非 0）确认原样写入。
//
// 11. 测试运行环境：
//   - `go test ./internal/logging`；
//   - Windows/Linux 均可；
//   - 不启动 SDL/窗口，不依赖 display/GPU。
//
// 12. 测试与实现边界：
//   - logging 包不 import app/SDL/GL，因此单元测试可以完全独立；
//   - 真实启动路径由 `bin/vis.exe -smoke 2` + 读取 bin/data/logs 覆盖；
//   - F5 构建不写日志（用户确认），所以不在测试里验证 CLI 模式。
//
// 13. 失败时的排查提示：
//   - 找不到 .jsonl：检查 Open 是否成功、t.TempDir 是否被清理；
//   - 行 JSON 解析失败：直接看 t.Fatalf 输出的原始行；
//   - retention 数量不对：检查旧文件名是否符合 vis-*.jsonl；
//   - Delete 误删用户文件：检查 cleanupOld 的前缀/后缀过滤。
//
// 14. 维护检查表：
//
//   - 改字段名 → 更新 TestOpenSessionStart 的 data key 列表；
//
//   - 改事件名 → 更新 TestEventsAndJSONL；
//
//   - 改保留数 → 更新 TestRetention（使用 maxFiles 常量）；
//
//   - 加日志级别 → 加对应方法断言（Warn 已覆盖 nil 安全）。
//
//     15. 结论：
//     这些测试覆盖日志的格式、生命周期、清理与 nil 安全；崩溃现场的真实
//     SDL/GL 阶段验证由开发记录里的手工运行覆盖。
package logging

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readRecords 读取 dir 下唯一的 .jsonl 文件（或第一个），逐行解析。
//
// 用于断言日志内容；不依赖文件名中的时间戳。测试文件通常只有一个会话文件，
// 这样命名不会影响断言。
func readRecords(t *testing.T, dir string) []record {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取日志目录: %v", err)
	}
	var file string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			file = filepath.Join(dir, e.Name())
			break
		}
	}
	if file == "" {
		t.Fatalf("目录里没有 .jsonl 日志")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("读取日志文件: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	out := make([]record, 0, len(lines))
	for i, line := range lines {
		var r record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("第 %d 行不是合法 JSON: %v\n%s", i+1, err, line)
		}
		out = append(out, r)
	}
	return out
}

// TestOpenSessionStart 验证第一条记录是 session.start，且会话元数据齐全。
//
// 断言：
//   - event=session.start；
//   - data 里有 schema/session/pid/version/go/os/arch/exe；
//   - schema 为 vis.log.v1；
//   - 此时只有一条记录。
func TestOpenSessionStart(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer l.Close()

	recs := readRecords(t, dir)
	if len(recs) != 1 {
		t.Fatalf("Open 后应只有 session.start，得到 %d 条", len(recs))
	}
	r := recs[0]
	if r.Event != "session.start" {
		t.Fatalf("第一条 event 应为 session.start，得到 %q", r.Event)
	}
	if r.Level != "info" {
		t.Fatalf("session.start 级别应为 info，得到 %q", r.Level)
	}
	for _, key := range []string{"schema", "session", "pid", "version", "go", "os", "arch", "exe"} {
		if _, ok := r.Data[key]; !ok {
			t.Errorf("session.start 缺少 data.%s", key)
		}
	}
	if got := r.Data["schema"]; got != "vis.log.v1" {
		t.Errorf("schema 应为 vis.log.v1，得到 %v", got)
	}
}

// TestEventsAndJSONL 验证 Info/Error/End 的 JSONL 行与字段。
//
// 断言：
//   - 共 4 条：session.start、info、error、session.end；
//   - info/error 的 data 透传；
//   - session.end 的 exit_code 与 duration_ms 存在；
//   - 每行都能独立解析为 JSON。
func TestEventsAndJSONL(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	l.Info("app.boot", map[string]any{"phase": "sdl.load"})
	l.Error("startup.failed", map[string]any{"error": "boom"})
	l.End(3)
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	recs := readRecords(t, dir)
	if len(recs) != 4 {
		t.Fatalf("应有 4 条记录，得到 %d", len(recs))
	}
	if recs[1].Event != "app.boot" || recs[1].Data["phase"] != "sdl.load" {
		t.Fatalf("info 记录错误: %+v", recs[1])
	}
	if recs[2].Level != "error" || recs[2].Event != "startup.failed" {
		t.Fatalf("error 记录错误: %+v", recs[2])
	}
	if recs[3].Event != "session.end" {
		t.Fatalf("最后一条应为 session.end，得到 %q", recs[3].Event)
	}
	if _, ok := recs[3].Data["exit_code"]; !ok {
		t.Errorf("session.end 缺少 exit_code")
	}
	if _, ok := recs[3].Data["duration_ms"]; !ok {
		t.Errorf("session.end 缺少 duration_ms")
	}
}

// TestPanic 验证 panic 记录：fatal 级别、panic 值、stack 字符串。
func TestPanic(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	l.Panic("test panic", []byte("goroutine 1 [running]:\nmain.main()"))
	l.End(1)
	_ = l.Close()

	recs := readRecords(t, dir)
	last := recs[len(recs)-2]
	if last.Level != "fatal" || last.Event != "panic" {
		t.Fatalf("panic 记录错误: %+v", last)
	}
	if last.Data["panic"] != "test panic" {
		t.Errorf("panic 值错误: %v", last.Data["panic"])
	}
	if !strings.Contains(last.Stack, "goroutine") {
		t.Errorf("stack 未记录: %q", last.Stack)
	}
}

// TestRetention 验证旧日志清理：20 个旧文件 + 新会话 = 仍不超过 20。
//
// 用 20 个旧文件（时间设得很旧）模拟历史会话；Open 后应删除最旧的 1 个，
// 再创建 1 个新文件，总数仍为 20。不能删除非 vis-*.jsonl 的用户文件。
func TestRetention(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-48 * time.Hour)
	for i := 0; i < maxFiles; i++ {
		name := filepath.Join(dir, "vis-20200101-000000-"+string(rune('a'+i))+".jsonl")
		if err := os.WriteFile(name, []byte("{}\n"), 0o644); err != nil {
			t.Fatalf("写旧日志: %v", err)
		}
		if err := os.Chtimes(name, old, old); err != nil {
			t.Fatalf("设置旧时间: %v", err)
		}
	}
	// 放一个用户文件，确认清理不会碰它。
	userFile := filepath.Join(dir, "keep-me.txt")
	if err := os.WriteFile(userFile, []byte("user"), 0o644); err != nil {
		t.Fatalf("写用户文件: %v", err)
	}

	l, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = l.Close()

	entries, _ := os.ReadDir(dir)
	count := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "vis-") && strings.HasSuffix(e.Name(), ".jsonl") {
			count++
		}
	}
	if count != maxFiles {
		t.Fatalf("清理后应保留 %d 个日志，得到 %d", maxFiles, count)
	}
	if _, err := os.Stat(userFile); err != nil {
		t.Fatalf("用户文件被误删: %v", err)
	}
}

// TestCloseIdempotent 验证 Close 可重复调用，关闭后写入被忽略。
func TestCloseIdempotent(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("第一次 Close: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("第二次 Close: %v", err)
	}
	// 关闭后的 Info 不应写入，也不应 panic。
	l.Info("after.close", nil)
	recs := readRecords(t, dir)
	if len(recs) != 1 {
		t.Fatalf("关闭后不应再追加记录，得到 %d 条", len(recs))
	}
}

// TestNilLoggerSafe 验证 nil Logger 的所有方法都是空操作。
//
// 这是为了 main 在日志初始化失败时仍能把 nil 传给 app，不因日志缺失崩溃。
func TestNilLoggerSafe(t *testing.T) {
	var l *Logger
	l.Info("x", nil)
	l.Warn("x", nil)
	l.Error("x", nil)
	l.Panic("x", nil)
	l.End(1)
	if err := l.Close(); err != nil {
		t.Fatalf("nil Close 应返回 nil: %v", err)
	}
	if l.Path() != "" {
		t.Fatalf("nil Path 应为空")
	}
}

// TestDefaultDir 验证默认目录以 data/logs 结尾。
func TestDefaultDir(t *testing.T) {
	dir, err := DefaultDir()
	if err != nil {
		// 某些受限环境拿不到 exe 路径时跳过，不把环境问题变假失败。
		t.Skipf("DefaultDir: %v", err)
	}
	if !strings.HasSuffix(filepath.ToSlash(dir), "data/logs") {
		t.Fatalf("默认日志目录应以 data/logs 结尾，得到 %q", dir)
	}
}
