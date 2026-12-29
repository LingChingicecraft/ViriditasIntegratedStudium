// VIS 探针 E2：GopherLua 沙箱探针。
//
// 问题（设计文档 §6.6 E2）：
//   - Lua 回调 panic → Go `defer recover` 兜底有效性；
//   - 禁 `os`/`io` 后的逃逸测试；
//   - 异常与症状隔次调用的检查表验证。
//
// 判决线（预先写定）：
//   - Go 注册回调里的 panic 被 `defer recover` 兜住，Lua 侧收到错误，
//     进程不崩，后续调用仍正常；
//   - 沙箱中 `os`/`io`/`package`/`debug`/`channel` 不可用，`dofile`/`loadfile`
//     被移除，无法读写文件；
//   - 隔次调用（第 1、3、5 次）抛异常的 Go 回调，每次都被捕获且错误可观察；
//   - 超时/死循环可被 context 取消（SetContext）。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

// ---------- 沙箱构造 ----------

// newSandbox 创建一个禁用 os/io/package/debug/channel 的 LState：
// 只打开 base（且移除 dofile/loadfile/load）、table、string、math、coroutine。
func newSandbox() *lua.LState {
	L := lua.NewState(lua.Options{SkipOpenLibs: true, CallStackSize: 128})
	// base 必须最先打开（_G、pcall 等）
	L.Push(L.NewFunction(lua.OpenBase))
	L.Push(lua.LString(lua.BaseLibName))
	L.Call(1, 0)
	// 移除文件系统入口与模块加载入口（package 库未打开，require/module 已不可用）
	L.SetGlobal("dofile", lua.LNil)
	L.SetGlobal("loadfile", lua.LNil)
	L.SetGlobal("load", lua.LNil)
	L.SetGlobal("require", lua.LNil)
	L.SetGlobal("module", lua.LNil)
	L.SetGlobal("newproxy", lua.LNil)
	L.SetGlobal("_printregs", lua.LNil)
	// 白名单库
	for _, fn := range []struct {
		name string
		f    lua.LGFunction
	}{
		{lua.TabLibName, lua.OpenTable},
		{lua.StringLibName, lua.OpenString},
		{lua.MathLibName, lua.OpenMath},
		{lua.CoroutineLibName, lua.OpenCoroutine},
	} {
		L.Push(L.NewFunction(fn.f))
		L.Push(lua.LString(fn.name))
		L.Call(1, 0)
	}
	return L
}

// runLua 在保护模式下执行一段 Lua，返回错误（含 panic 转成的错误）。
func runLua(L *lua.LState, src string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("Go recover: %v", r)
		}
	}()
	fn, lerr := L.LoadString(src)
	if lerr != nil {
		return lerr
	}
	L.Push(fn)
	return L.PCall(0, 0, nil)
}

func main() {
	flag.Parse()
	logFile, _ = os.Create("e2_gopherlua.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 E2 · GopherLua 沙箱探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))

	allPass := true

	// ---------- 1. panic → defer recover ----------
	logf("\n--- 1. Lua 回调 panic → Go defer recover ---\n")
	c1OK := true
	{
		L := newSandbox()
		defer L.Close()

		// 注册一个会 panic 的 Go 回调（带 defer recover）
		var recovered []string
		L.SetGlobal("boom", L.NewFunction(func(ls *lua.LState) int {
			defer func() {
				if r := recover(); r != nil {
					recovered = append(recovered, fmt.Sprint(r))
					ls.RaiseError("go callback panic: %v", r)
				}
			}()
			panic("kaboom")
		}))
		// 不带 recover 的回调（对照：看 gopher-lua 的 PCall 是否能兜住）
		L.SetGlobal("boom_raw", L.NewFunction(func(ls *lua.LState) int {
			panic("raw kaboom")
		}))
		L.SetGlobal("okfn", L.NewFunction(func(ls *lua.LState) int {
			ls.Push(lua.LString("ok"))
			return 1
		}))

		// 1a: 带 recover 的回调
		err := runLua(L, `local ok, e = pcall(boom); assert(not ok, "expected error"); assert(string.find(e, "go callback panic") ~= nil, e); print("after boom")`)
		logf("  1a 带 recover 的 panic 回调: err=%v recovered=%v\n", err, recovered)
		if err != nil || len(recovered) == 0 {
			c1OK = false
		}

		// 1b: 不带 recover 的回调——PCall 应该能兜住（gopher-lua 的 PCall 内部 recover）
		err = runLua(L, `local ok, e = pcall(boom_raw); assert(not ok); print("after raw")`)
		logf("  1b 不带 recover 的 panic 回调（PCall 兜底）: err=%v\n", err)
		if err != nil {
			c1OK = false
		}

		// 1c: 崩溃后 LState 仍可用
		err = runLua(L, `assert(okfn() == "ok"); print("still alive")`)
		logf("  1c panic 后 LState 仍可用: err=%v\n", err)
		if err != nil {
			c1OK = false
		}
	}
	logf("① panic → recover: %v\n", c1OK)
	allPass = allPass && c1OK

	// ---------- 2. 禁用 os/io 后的逃逸测试 ----------
	logf("\n--- 2. 禁用 os/io 后的逃逸测试 ---\n")
	c2OK := true
	{
		L := newSandbox()
		defer L.Close()

		// 检查全局符号是否存在
		for _, name := range []string{"os", "io", "package", "debug", "channel", "dofile", "loadfile", "load", "require"} {
			v := L.GetGlobal(name)
			if v != lua.LNil {
				logf("  WARN: 全局 %q 仍然存在: %s\n", name, v.String())
				c2OK = false
			} else {
				logf("  全局 %q = nil ✓\n", name)
			}
		}
		// 通过 pcall 尝试逃逸（应当全部失败）
		escapes := []string{
			`pcall(function() return os.getenv("PATH") end)`,
			`pcall(function() return io.open("e2_escape_test.txt", "w") end)`,
			`pcall(function() return io.popen("cmd /c echo hi") end)`,
			`pcall(function() return os.execute("cmd /c echo hi") end)`,
			`pcall(function() return dofile("x.lua") end)`,
			`pcall(function() return loadfile("x.lua") end)`,
			`pcall(function() return require("os") end)`,
			`pcall(function() return package.loadlib("x.dll", "f") end)`,
			`pcall(function() return debug.getinfo(1) end)`,
			`pcall(function() return channel.make() end)`,
			`pcall(function() return os.remove("x") end)`,
			`pcall(function() return os.exit(0) end)`,
			`pcall(function() return os.rename("a", "b") end)`,
		}
		for _, esc := range escapes {
			// 这些语句在 pcall 里返回 false（因为 os/io 等是 nil），不会真正执行。
			// 这里直接跑整段（外层不加 pcall 的结果由 Lua 自己 pcall 吸收），
			// 只要不产生实际副作用、不 panic 即可。
			err := runLua(L, esc)
			if err != nil {
				logf("  WARN: 逃逸语句 %s 返回错误: %v\n", esc, err)
			}
		}
		logf("  13 条逃逸语句已执行（均在 pcall 内失败）\n")
		// 再确认 os/io 确实不可用：直接访问应报错
		err := runLua(L, `local x = os; assert(x == nil, "os must be nil"); local y = io; assert(y == nil, "io must be nil")`)
		if err != nil {
			c2OK = false
			logf("  FAIL: os/io 不可用检查: %v\n", err)
		} else {
			logf("  os/io 均为 nil，逃逸语句全部被拦截 ✓\n")
		}
		// 确认正常能力仍可用
		err = runLua(L, `assert(string.upper("abc") == "ABC"); assert(table.concat({"a","b"}, ",") == "a,b"); assert(math.floor(3.7) == 3); print("sandbox ok")`)
		if err != nil {
			c2OK = false
			logf("  FAIL: 白名单库不可用: %v\n", err)
		} else {
			logf("  白名单库（string/table/math）可用 ✓\n")
		}
	}
	logf("② 沙箱逃逸测试: %v\n", c2OK)
	allPass = allPass && c2OK

	// ---------- 3. 异常与症状隔次调用 ----------
	logf("\n--- 3. 异常与症状隔次调用 ---\n")
	c3OK := true
	{
		L := newSandbox()
		defer L.Close()

		calls := 0
		caught := 0
		L.SetGlobal("flaky", L.NewFunction(func(ls *lua.LState) int {
			calls++
			defer func() {
				if r := recover(); r != nil {
					caught++
					ls.RaiseError("flaky panic on call %d: %v", calls, r)
				}
			}()
			if calls%2 == 1 {
				panic(fmt.Sprintf("odd call %d", calls))
			}
			ls.Push(lua.LNumber(calls))
			return 1
		}))

		// 调用 6 次：第 1、3、5 次 panic，第 2、4、6 次正常
		var out []string
		for i := 0; i < 6; i++ {
			err := runLua(L, `local ok, v = pcall(flaky); if not ok then error("failed: "..tostring(v)) end; return v`)
			if err != nil {
				out = append(out, "err")
			} else {
				out = append(out, "ok")
			}
		}
		// 上面的 runLua 对 pcall 成功但 error 的情况会返回 error；需要分别观察
		logf("  6 次调用结果: %v（calls=%d caught=%d）\n", out, calls, caught)
		if calls != 6 || caught != 3 {
			c3OK = false
		}
		// 检查表：每次 panic 都产生可观察的错误，且之后仍可调用
		seqOK := strings.Join(out, ",") == "err,ok,err,ok,err,ok"
		logf("  隔次调用模式 err,ok,err,ok,err,ok: %v\n", seqOK)
		if !seqOK {
			c3OK = false
		}
	}
	logf("③ 隔次调用检查表: %v\n", c3OK)
	allPass = allPass && c3OK

	// ---------- 4. context 超时取消（死循环） ----------
	logf("\n--- 4. 死循环 + context 取消 ---\n")
	c4OK := true
	{
		L := newSandbox()
		defer L.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		L.SetContext(ctx)
		t0 := time.Now()
		err := runLua(L, `while true do end`)
		ms := float64(time.Since(t0).Microseconds()) / 1000.0
		logf("  while true do end: err=%v（%.1f ms）\n", err, ms)
		if err == nil || ms > 2000 {
			c4OK = false
		}
		// 取消后换新 context，LState 仍可用
		L.SetContext(context.Background())
		err = runLua(L, `assert(1+1 == 2); print("alive after timeout")`)
		if err != nil {
			c4OK = false
			logf("  FAIL: 超时后 LState 不可用: %v\n", err)
		}
	}
	logf("④ context 超时取消: %v\n", c4OK)
	allPass = allPass && c4OK

	// ---------- 5. 递归深度 / 内存上限（对照） ----------
	logf("\n--- 5. 递归深度（CallStackSize=128）---\n")
	c5OK := true
	{
		L := newSandbox()
		defer L.Close()
		err := runLua(L, `local function f(n) if n <= 0 then return 0 end; return f(n-1)+1 end; return f(100000)`)
		logf("  递归 100000 层: err=%v\n", err)
		if err == nil {
			c5OK = false
			logf("  WARN: 预期栈溢出错误但没有\n")
		} else if !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "stack") {
			logf("  提示: 错误信息未包含 stack（%v）\n", err)
		}
		// 错误后仍可用
		if e := runLua(L, `assert(2+2 == 4)`); e != nil {
			c5OK = false
		}
	}
	logf("⑤ 递归深度限制: %v\n", c5OK)
	allPass = allPass && c5OK

	// ---------- 判定 ----------
	logf("\n=== 判定 ===\n")
	logf("① panic → Go recover 兜底: %v\n", c1OK)
	logf("② 禁 os/io 后逃逸被拦截: %v\n", c2OK)
	logf("③ 隔次调用检查表: %v\n", c3OK)
	logf("④ 死循环 context 超时: %v\n", c4OK)
	logf("⑤ 递归深度限制: %v\n", c5OK)
	if allPass {
		logf("PASS：沙箱与 panic 兜底成立\n")
	} else {
		logf("FAIL\n")
	}

	if exe, e := os.Executable(); e == nil {
		summary := fmt.Sprintf("panicRecover=%v sandboxEscape=%v flaky=%v contextTimeout=%v recursion=%v pass=%v\n",
			c1OK, c2OK, c3OK, c4OK, c5OK, allPass)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "e2_summary.txt"), []byte(summary), 0o644)
	}
	if !allPass {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}
