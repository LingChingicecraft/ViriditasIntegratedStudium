// Package platformwin 是 VIS 唯一的 Windows 专用代码落点（设计文档 §9.5 / C5）。
//
// 为什么单独一个包：宪法 C5 要求“一切 Windows 特有知识封死在 platform_win/ 包，
// 主代码不直接接触 Win32 API”。把 Win32、注册表、HWND、消息号、路径习惯都放在
// 这里，主代码只依赖平台无关的接口，F2 交叉编译握手才能通过。
//
// 约定：
//   - 每个功能成对提供 *_windows.go 与 *_other.go 桩，保证 GOOS=linux/darwin
//     也能编译主程序（F2 交叉编译握手，每周执行）；
//   - 包名用 platformwin（Go 包名不带下划线），目录名按设计文档叫 platform_win；
//   - 非 Windows 平台上的桩函数返回 ErrUnsupported，调用方应把它当作“能力缺失”
//     而不是致命错误（除非该能力是当前平台的硬依赖）。
//
// 当前 P1 只包含消息钩子的最小接线（动态拖拽要用）；后续 HWND 获取、工具链
// 发现（vswhere/VS 路径）、注册表读取都落在这里。
package platformwin
