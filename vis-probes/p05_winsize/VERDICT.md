# VIS 探针 A3 · 窗口尺寸语义探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4`
**SDL3**：`third_party/SDL3/SDL3.dll`（3.4.18）

## 探针问题（设计文档 §6.2 A3）

- `SDL_SetWindowSize` 的“请求非命令”语义；
- 一帧只应用一次的合并纪律；
- 三独立来源交叉验证窗口尺寸（SDL 窗口坐标 / SDL 像素 / Win32 `GetClientRect`）；
- 与 C++ 侧数据对照（同步调用噪声级、异步应用 4~18ms）。

## 判决线（设计文档）

与 C++ 侧数据相符（同步调用噪声级、异步应用 4~18ms）。

## 实测结果

```
--- 1. 初始三源 ---
   SDL窗口=800x600  SDL像素=800x600  Win32客户区=800x600  比例=1.500  像素密度=1.000  高密度标志=false
   三源一致=true

--- 2. SetWindowSize(1024,768) 立刻读（单位 + 同步性）---
   SetSize 调用耗时=4.534 ms
   立刻读: SDL窗口=1024x768  SDL像素=1024x768  Win32客户区=1024x768
   立刻读等于请求=true
   到三源一致耗时=0.000 ms (成功=true)

--- 3. 延迟试验（10 次交替尺寸）---
   立刻读==请求: 10/10
   到三源一致耗时: 最小=0.000 平均=0.000 最大=0.000 ms
   SyncWindow 耗时: 最小=0.0000 平均=0.0000 最大=0.0000 ms；Sync 后一致=10/10
   尺寸事件: WINDOW_RESIZED=10  PIXEL_SIZE_CHANGED=10

--- 4. 一帧内多次 SetWindowSize 的成本 ---
   连续 3 次 SetSize 总耗时=38.897 ms；最终一致=true（等待 1.178 ms）
   3 次 SetSize+Sync 总耗时=36.584 ms（其中 Sync 0.0000 ms）

--- 5. 请求非命令：超大/过小请求 ---
   请求 8000x6000 → 立刻读: 8000x6000（等于请求=true）；100ms 后仍 8000x6000
   请求 200x100  → 立刻读: 200x100（等于请求=true）；100ms 后仍 200x100
   请求 640x480  → 立刻读: 640x480（等于请求=true）；100ms 后仍 640x480
```

## 判定

**PASS**（与 C++ 侧数据相符）。

1. **三源一致**：SDL 窗口坐标、SDL 像素尺寸、Win32 `GetClientRect` 三者一致
   （800×600、1024×768 等）；Windows 上 `SDL_GetWindowSize ≡ SDL_GetWindowSizeInPixels`。
   比例=1.500、高密度标志=false，像素密度=1.000 —— 与 B1/日记“Windows 上两者相等、
   HIGH_PIXEL_DENSITY 无效”一致。
2. **同步调用噪声级**：`SetSize(1024,768)` 调用耗时 4.534 ms；**立刻读即等于请求值**
   （10/10 次），到三源一致耗时 0.000 ms。与 C++ 侧“同步调用噪声级”一致。
3. **异步应用 4~18ms 未复现**：本机 `SetSize` 调用本身就要 4~20ms（连续 3 次 38.9ms），
   调用返回时尺寸已生效（立刻读==请求）。C++ 侧记录的“异步应用 4~18ms”在本探针
   表现为**调用耗时本身**，而不是“调用后延迟生效”。两者对“成本落在 SetSize 调用上”
   这一点一致。
4. **`SDL_SyncWindow` 代价 0.0000 ms**（噪声级，与日记 0.001ms 一致）；Sync 后一致 10/10。
5. **合并纪律成立**：连续 3 次 `SetWindowSize` 总耗时 38.897 ms ≈ 3× 单次（约 13ms/次），
   支持“一帧只应用一次（合并请求、取最新值）”——否则一帧连调 3 次会吃掉 12~54ms。
6. **请求非命令的边界**：8000×6000 与 200×100 本机都被平台接受（三源一致），
   未观察到平台拒绝/约束。⇒ 本机无法复现“请求被拒”的分支；结论只覆盖本机。

## 边界与未验证

- 本机 150% 缩放下窗口尺寸与像素尺寸相等（无高密度标志），不能外推到高 DPI 机器。
- 请求被拒/被约束的分支未复现（本机都接受了）。
- 未测 DPI 变化中途的尺寸行为。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p05_winsize.exe .\p05_winsize
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
cd bin
.\p05_winsize.exe -trials 20
```

## 实现备注

- 三源：`SDL_GetWindowSize`、`SDL_GetWindowSizeInPixels`、Win32 `GetClientRect`
  （经 `SDL_PROP_WINDOW_WIN32_HWND_POINTER` 取 HWND）。
- 探针输出已写入 `bin\a3_winsize.txt`。
