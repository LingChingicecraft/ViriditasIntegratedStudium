package platformwin

// MSVC 构建命令包装：把 vcvars64.bat 与真实命令放进同一个 cmd.exe 调用。
//
// 为什么需要这层：cl.exe/link.exe 依赖 vcvars 设置的 INCLUDE/LIB/LIBPATH
// 与 PATH；VIS 的干净环境块不继承用户环境，因此不能假设这些变量已存在。
// 直接构造这些变量容易漏掉 Windows SDK 版本目录，交给 vcvars 自己设置更可靠。
//
// 为什么用 `/c call <vcvars> && <exe> ...` 的参数形式而不是自己拼一整条
// 带引号的命令：os/exec 在 Windows 上会按 Windows 规则给每个参数加引号，
// 而 cmd.exe 不认识反斜杠转义。把 call/&&/命令拆成独立参数后，os/exec 的
// 引号规则正好符合 cmd 的期望，路径里的空格也能安全通过。
//
// 这里只做“拼参数”，不解析 vcvars 输出；构建输出仍由调用方捕获。
// 平台隔离：cmd.exe、/c 的调用方式、vcvars 的调用方式都在本包。

import (
	"fmt"
	"strings"
)

// MSVCCommand 返回包装后的 cmd.exe 可执行路径与参数。
//
// vcvars 是 vcvars64.bat 的绝对路径；exe/args 是原始命令。
// 返回：cmd.exe 与 ["/d","/c","call",vcvars,"&&",exe,args...]。
func MSVCCommand(vcvars, exe string, args []string) (string, []string, error) {
	if strings.TrimSpace(vcvars) == "" {
		return "", nil, fmt.Errorf("MSVC vcvars64.bat 路径为空")
	}
	if strings.TrimSpace(exe) == "" {
		return "", nil, fmt.Errorf("MSVC 构建命令为空")
	}
	cmdArgs := []string{"/d", "/c", "call", vcvars, "&&", exe}
	cmdArgs = append(cmdArgs, args...)
	return "cmd.exe", cmdArgs, nil
}
