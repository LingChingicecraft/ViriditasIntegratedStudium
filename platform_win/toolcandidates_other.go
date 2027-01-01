//go:build !windows

// 非 Windows 平台的工具链候选桩：返回空列表，保持签名一致。
//
// 当前工具链发现只针对 Windows 标准安装位置（vswhere、MSYS2、Program Files）；
// 非 Windows 平台仍可交叉编译主程序，但 F5 构建环不会在这里假装发现工具链。
//
// 为什么返回空而不是报错：
//   - 调用方（internal/toolchain.Detect）按“候选列表为空”处理，返回空工具链列表；
//   - CLI 会显示“没有发现工具链”，GUI 可以据此禁用 F5；
//   - 交叉编译握手（F2）只需要能编译，不需要真的发现工具链。
//
// DiscoverSupportTool 的非 Windows 实现只查 PATH：cmake/ninja 在 Unix 上
// 通常就在 PATH 里；找不到返回空串，由调用方报错。
package platformwin

import "os/exec"

// DiscoverToolchainCandidates 在非 Windows 平台返回空列表。
func DiscoverToolchainCandidates() []ToolCandidate {
	return nil
}

// DiscoverSupportTool 在非 Windows 平台只查 PATH；没有 PATH 命中就返回空。
func DiscoverSupportTool(name string) string {
	if name == "" {
		return ""
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return p
}
