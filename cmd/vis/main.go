// Command vis 是 VIS 的入口。
//
// main 只做三件事：解析命令行、把参数交给 internal/app、把错误写到 stderr。
// 所有业务逻辑都在 internal/app 及其下层，main 里不放任何窗口/GL/文件逻辑，
// 这样 main 可以保持极薄，也方便后续给 app 写测试。
//
// 退出码约定：0 = 正常关闭窗口；1 = 启动失败（DLL 加载、SDL 初始化、
// GL 建上下文或版本不符）。错误信息带 "vis:" 前缀，便于在日志里定位。
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/app"
)

func main() {
	// -sdl：显式指定 SDL3.dll 路径；留空时 app 会先找 exe 同目录，再退回系统搜索。
	// 单文件夹分发（C3）要求 DLL 随包，所以正常使用不需要传这个参数。
	dll := flag.String("sdl", "", "SDL3.dll 的路径（留空则用 exe 同目录或系统搜索路径）")
	// -smoke：冒烟模式，运行 N 秒后自动退出；0 表示正常交互模式。
	// 这个参数只给 CI/自动化用，正常用户不会传。
	smoke := flag.Int("smoke", 0, "冒烟模式：运行 N 秒后自动退出（0=不启用）")
	flag.Parse()

	// 把参数交给组装根；出错时 main 只负责打印和退出码，不做恢复。
	if err := app.Run(app.Options{
		SDLDLL:    *dll,
		SmokeSecs: *smoke,
	}); err != nil {
		fmt.Fprintln(os.Stderr, "vis:", err)
		os.Exit(1)
	}
}
