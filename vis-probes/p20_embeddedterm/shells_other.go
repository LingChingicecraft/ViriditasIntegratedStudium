//go:build !windows

// 非 Windows 桩：G2 当前只验收 Windows ConPTY。
package main

import "errors"

func detectShells() ([]shellProfile, error) {
	return nil, errors.New("G2 内嵌终端探针当前仅在 Windows 可用")
}
