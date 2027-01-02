//go:build !windows

// 非 Windows 平台的宪法测试桩。
//
// VIS 的 C2 检测依赖 Windows 注册表/环境陷阱与 SDL3/GL 窗口，当前只在
// Windows 上验收；交叉编译（F2）仍需要本包能编译，所以这里提供一个明确的
// “不支持”实现，而不是假装通过。
package main

import "fmt"

// run 在非 Windows 平台返回错误；CI 脚本用 -SkipConstitution 跳过。
func run(o options) error {
	return fmt.Errorf("constitution 仅在 Windows 上运行（vis=%q sdl=%q smoke=%d timeout=%s）",
		o.Vis, o.SDL, o.SmokeSecs, o.Timeout)
}
