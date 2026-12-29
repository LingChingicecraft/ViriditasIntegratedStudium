# VIS 探针 E2 · GopherLua 沙箱探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，CGO_ENABLED=0
**依赖**：`github.com/yuin/gopher-lua v1.1.2`（纯 Go Lua 5.1 VM）

## 探针问题（设计文档 §6.6 E2）

- Lua 回调 panic → Go `defer recover` 兜底有效性；
- 禁 `os`/`io` 后的逃逸测试；
- 异常与症状隔次调用的检查表验证。

## 判决线（预先写定）

- Go 注册回调里的 panic 被 `defer recover` 兜住，Lua 侧收到错误，进程不崩，
  后续调用仍正常；
- 沙箱中 `os`/`io`/`package`/`debug`/`channel`/`require`/`dofile`/`loadfile`
  不可用，无法读写文件或执行命令；
- 隔次调用（第 1、3、5 次）抛异常的 Go 回调，每次都被捕获且错误可观察；
- 死循环可被 context 取消（`SetContext`）。

## 状态：**PASS**

## 沙箱构造

```go
L := lua.NewState(lua.Options{SkipOpenLibs: true, CallStackSize: 128})
// 只打开 base（然后移除文件系统/模块入口）
L.Push(L.NewFunction(lua.OpenBase)); L.Push(lua.LString(lua.BaseLibName)); L.Call(1, 0)
L.SetGlobal("dofile", lua.LNil)
L.SetGlobal("loadfile", lua.LNil)
L.SetGlobal("load", lua.LNil)
L.SetGlobal("require", lua.LNil)
L.SetGlobal("module", lua.LNil)
L.SetGlobal("newproxy", lua.LNil)
L.SetGlobal("_printregs", lua.LNil)
// 白名单库
// table / string / math / coroutine
```

## 实测结果（2026-12-28 16:35:42）

```
--- 1. Lua 回调 panic → Go defer recover ---
  1a 带 recover 的 panic 回调: err=<nil> recovered=[kaboom]
  1b 不带 recover 的 panic 回调（PCall 兜底）: err=<nil>
  1c panic 后 LState 仍可用: err=<nil>
① panic → recover: true

--- 2. 禁用 os/io 后的逃逸测试 ---
  全局 "os" = nil ✓
  全局 "io" = nil ✓
  全局 "package" = nil ✓
  全局 "debug" = nil ✓
  全局 "channel" = nil ✓
  全局 "dofile" = nil ✓
  全局 "loadfile" = nil ✓
  全局 "load" = nil ✓
  全局 "require" = nil ✓
  13 条逃逸语句已执行（均在 pcall 内失败）
  os/io 均为 nil，逃逸语句全部被拦截 ✓
  白名单库（string/table/math）可用 ✓
② 沙箱逃逸测试: true

--- 3. 异常与症状隔次调用 ---
  6 次调用结果: [err ok err ok err ok]（calls=6 caught=3）
  隔次调用模式 err,ok,err,ok,err,ok: true
③ 隔次调用检查表: true

--- 4. 死循环 + context 取消 ---
  while true do end: err=<string>:1: context deadline exceeded
  （200.7 ms）
④ context 超时取消: true

--- 5. 递归深度（CallStackSize=128）---
  递归 100000 层: err=<string>:1: stack overflow
⑤ 递归深度限制: true

=== 判定 ===
① panic → Go recover 兜底: true
② 禁 os/io 后逃逸被拦截: true
③ 隔次调用检查表: true
④ 死循环 context 超时: true
⑤ 递归深度限制: true
PASS：沙箱与 panic 兜底成立
```

## 结论

1. **panic 兜底有效**：Go 回调里的 `panic("kaboom")` 被回调自身的
   `defer recover` 捕获（`recovered=[kaboom]`），再 `L.RaiseError` 转成 Lua 错误；
   Lua 侧 `pcall` 收到 `false`，进程不崩，之后 `LState` 仍可调用（1c 通过）。
   另外，**即使 Go 回调没有自己 recover，gopher-lua 的 `PCall` 也会把
   panic 转成 `ApiError`**（1b 通过）——但设计纪律仍要求 Go 回调自己 `defer recover`。
2. **沙箱逃逸被拦截**：`os`/`io`/`package`/`debug`/`channel`/`dofile`/`loadfile`/
   `load`/`require`/`module` 全部为 nil；13 条逃逸语句（`os.getenv`、`io.open`、
   `io.popen`、`os.execute`、`dofile`、`loadfile`、`require`、`package.loadlib`、
   `debug.getinfo`、`channel.make`、`os.remove`、`os.exit`、`os.rename`）
   在 `pcall` 内全部失败；白名单库（string/table/math）仍可用。
   - 注意：`OpenBase` 会注册 `require`/`module`（loadlib 一组），
     仅“不打开 package 库”不够，必须显式把 `require`/`module` 设为 nil；
     本探针初版只移除了 `dofile`/`loadfile`/`load`，`require` 仍在（虽然
     `require` 在没有 package.loaders 时会报错），已修正。
3. **隔次调用检查表**：Go 回调第 1/3/5 次 panic、第 2/4/6 次正常，
   Lua 侧结果 `err,ok,err,ok,err,ok`，`calls=6 caught=3`；
   异常不会“隔次调用才显现”而逃逸，每次都被捕获且错误可观察。
4. **死循环可被 context 取消**：`SetContext(200ms timeout)` 后
   `while true do end` 在 200.7ms 返回 `context deadline exceeded`，
   之后换回 `context.Background()` 的 LState 仍可用。
5. **递归深度受 CallStackSize 限制**：100000 层递归返回 `stack overflow`，
   不会让 Go 栈溢出崩溃。

## 边界与未验证

- 只测 GopherLua v1.1.2（Lua 5.1）；未测 Teal 编译流水线；
- 未测内存上限（`RegistrySize`/`RegistryMaxSize`）与 `collectgarbage` 滥用；
- 未测 `os`/`io` 之外的其他宿主 API 逃逸（如通过自定义 Go 回调泄露文件句柄）；
- 未测多协程/多 LState 并发；未测 Windows 路径/编码相关的逃逸；
- 未测“异常与症状隔次调用”的真实插件场景（这里用合成 `flaky` 回调模拟）。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p15_gopherlua.exe .\p15_gopherlua
cd bin
.\p15_gopherlua.exe
```

输出写入 `bin\e2_gopherlua.txt`；汇总写入 exe 同目录 `e2_summary.txt`。

## 实现备注

- `lua.NewState(lua.Options{SkipOpenLibs: true})` 后手动 `OpenBase` + 白名单库，
  比 `OpenLibs()` 再删更干净（不打开 os/io/package/debug/channel 的代码路径）；
- `OpenBase` 仍会注册 `dofile`/`loadfile`/`load`/`require`/`module`/`newproxy`，
  需逐个设为 nil；
- `runLua` 外层再加一次 `defer recover` 作为最后防线；
- 回调内的 `defer recover` 把 panic 转成 `L.RaiseError`，Lua 侧用 `pcall` 接住。
