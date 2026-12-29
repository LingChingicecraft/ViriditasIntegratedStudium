//go:build !windows

package main

import "errors"

func processCPUTime() (float64, error) {
	return 0, errors.New("processCPUTime 仅在 Windows 可用")
}
