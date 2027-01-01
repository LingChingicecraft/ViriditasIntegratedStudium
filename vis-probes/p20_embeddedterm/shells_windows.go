//go:build windows

// Windows 侧的 shell 发现。
// 只做 G2 探针需要的发现；完整的 profile 扫描/注册表/版本校验留给 VIS 实现。
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func exists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if exists(p) {
			return p
		}
	}
	return ""
}

func detectShells() ([]shellProfile, error) {
	var out []shellProfile
	sysroot := os.Getenv("SystemRoot")
	if sysroot == "" {
		sysroot = `C:\Windows`
	}

	cmdPath := filepath.Join(sysroot, "System32", "cmd.exe")
	if exists(cmdPath) {
		out = append(out, shellProfile{Name: "cmd.exe", Kind: "cmd", Path: cmdPath})
	}

	psPath := filepath.Join(sysroot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if exists(psPath) {
		out = append(out, shellProfile{
			Name: "Windows PowerShell 5.1",
			Kind: "powershell",
			Path: psPath,
			Args: []string{"-NoLogo"},
		})
	}

	pwshPath := ""
	if p, err := exec.LookPath("pwsh.exe"); err == nil {
		pwshPath = p
	}
	if pwshPath == "" {
		pwshPath = firstExisting(
			filepath.Join(os.Getenv("ProgramFiles"), "PowerShell", "7", "pwsh.exe"),
			filepath.Join(os.Getenv("ProgramW6432"), "PowerShell", "7", "pwsh.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "PowerShell", "7", "pwsh.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps", "pwsh.exe"),
		)
	}
	if pwshPath != "" {
		out = append(out, shellProfile{
			Name: "PowerShell 7",
			Kind: "pwsh",
			Path: pwshPath,
			Args: []string{"-NoLogo"},
		})
	}

	gitBash := firstExisting(
		filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Git", "usr", "bin", "bash.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Git", "bin", "bash.exe"),
	)
	if gitBash != "" {
		out = append(out, shellProfile{
			Name: "Git Bash",
			Kind: "bash",
			Path: gitBash,
			Args: []string{"--login", "-i"},
			Env:  []string{"CHERE_INVOKING=1", "TERM=xterm-256color"},
		})
	}

	msysBash := firstExisting(
		`C:\msys64\usr\bin\bash.exe`,
		filepath.Join(os.Getenv("MSYS2_ROOT"), "usr", "bin", "bash.exe"),
	)
	if msysBash != "" {
		out = append(out, shellProfile{
			Name: "MSYS2 Bash",
			Kind: "msys2",
			Path: msysBash,
			Args: []string{"--login", "-i"},
			Env: []string{
				"CHERE_INVOKING=1",
				"MSYS2_PATH_TYPE=inherit",
				"TERM=xterm-256color",
			},
		})
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("没有发现可用 shell")
	}
	return out, nil
}
