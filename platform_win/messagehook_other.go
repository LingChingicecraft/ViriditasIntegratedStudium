//go:build !windows

// 非 Windows 平台的桩实现：保持与 Windows 版相同的类型与函数签名，
// 让主程序在 GOOS=linux/darwin 下也能编译（F2 交叉编译握手）。
//
// 这里不模拟任何行为：调用方得到 ErrUnsupported，自行决定降级或退出。
// 当前运营平台是 Windows（设计文档 §3），其余平台只承诺“工件可移植”。
package platformwin

import "errors"

// MessageHook 在非 Windows 平台上是空实现。
type MessageHook struct{}

// NewMessageHook 在非 Windows 平台返回 ErrUnsupported。
func NewMessageHook(string, func(entering bool)) (*MessageHook, error) {
	return nil, ErrUnsupported
}

// Close 是空操作。
func (h *MessageHook) Close() {}

// ErrUnsupported 表示该平台没有对应的 Windows 专用能力。
//
// 调用方应把它当作“能力缺失”，而不是致命错误；只有当前平台的硬依赖才应
// 把 ErrUnsupported 升级为启动失败。
var ErrUnsupported = errors.New("platformwin: 该能力仅在 Windows 可用")
