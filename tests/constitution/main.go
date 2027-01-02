// Command constitution 是 VIS 的宪法断言（C2：只写自身文件夹，不写注册表/
// 环境变量/AppData/用户目录/TEMP）。
//
// 它不是 VIS 的单元测试，也不 import VIS；它用“复制一份可运行的 VIS 安装”
// 启动真实 vis.exe，把用户目录/TEMP 指到 trap，再比较启动前后：
//
//  1. trap 下是否多出文件（AppData/用户目录/TEMP 写入）；
//  2. 真实高风险目录（AMD/NVIDIA/D3DSCache/SDL3）是否变化；
//  3. HKCU\Environment、HKCU\Software\SDL3 等注册表是否变化；
//  4. VIS 自身目录 <install>/data/logs 是否真的有日志（logging 回归）。
//
// 允许 GPU 驱动自有写入：注册表的 SOFTWARE\AMD、SOFTWARE\NVIDIA Corporation，
// 以及 LOCALAPPDATA/APPDATA 下的 AMD、NVIDIA、D3DSCache（与《06》§9.1 一致）。
//
// 重要边界（不要把本程序当 F1 的完全替代）：
//   - F1 用 RegOverridePredefKey 在**同一进程**里把注册表重定向到 canary，
//     能捕获任意注册表写入；该重定向不继承给子进程。
//   - 本程序启动的是独立 vis.exe，只能对已知高风险键做前后快照；
//     HKCU\Software 下的任意新键不会被发现。F1 探针仍然是强检测器，
//     本程序是每次 CI 都能跑的快速门槛。
//   - 同样，真实高风险目录只覆盖驱动常见落点；任意用户目录写入由 trap
//     环境变量覆盖（若 VIS 绕过环境变量走 KnownFolder，则依赖真实目录快照）。
//
// CI 用法：scripts/check.ps1 默认会构建 bin\vis.exe 并调用本程序。
// 在没有 OpenGL 3.3/GPU 的托管 CI 上可用 -SkipConstitution 跳过；本程序
// 不假装在无 GPU 环境能创建窗口。
//
// 退出码：0 = 通过；1 = 有越界写入/启动失败/检测器自检失败。
package main

import (
	"flag"
	"fmt"
	"os"
	"time"
)

// options 是宪法测试的输入。
type options struct {
	// Vis 是可运行的 vis.exe 路径（默认 bin\vis.exe）。
	Vis string
	// SDL 是 SDL3.dll 路径（默认 bin\SDL3.dll），会复制到临时安装目录。
	SDL string
	// SmokeSecs 是 vis -smoke 的秒数；必须 > 0。
	SmokeSecs int
	// Timeout 是等待 vis 退出的上限。
	Timeout time.Duration
}

// main 解析参数并调用平台实现。
//
// 命令行：
//
//	go run ./tests/constitution -vis bin\vis.exe -sdl bin\SDL3.dll
//
// 默认值假设从仓库根运行；scripts/check.ps1 会显式传路径。
func main() {
	var o options
	flag.StringVar(&o.Vis, "vis", `bin\vis.exe`, "待测的 vis.exe")
	flag.StringVar(&o.SDL, "sdl", `bin\SDL3.dll`, "SDL3.dll")
	flag.IntVar(&o.SmokeSecs, "smoke", 2, "vis -smoke 的秒数（必须 > 0）")
	flag.DurationVar(&o.Timeout, "timeout", 30*time.Second, "等待 vis 退出")
	flag.Parse()

	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "constitution: FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("constitution: PASS")
}
