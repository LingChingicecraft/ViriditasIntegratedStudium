// Package seam 是 F2 探针的“平台接缝”夹具：它只 import 平台无关的依赖，
// 用来让交叉编译真正走一遍 VIS 计划使用的依赖图（SDL3 绑定、purego、
// go-glyph、fsnotify、gopher-lua）。本包不得出现 Windows 专用 import。
package seam

import (
	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/go-gui-org/go-glyph"
	"github.com/fsnotify/fsnotify"
	"github.com/ebitengine/purego"
	lua "github.com/yuin/gopher-lua"
)

// Deps 返回依赖图的代表性符号名（只读、无副作用）。
func Deps() []string {
	var _ *sdl.Window
	var _ *glyph.TextSystem
	var _ *fsnotify.Watcher
	var _ *lua.LState
	var _ uintptr = 0
	_ = purego.RegisterFunc
	return []string{"go-sdl3", "go-glyph", "fsnotify", "gopher-lua", "purego"}
}

// Probe 返回一个平台无关的小计算，用于确认 seam 包真的被链接。
func Probe() int {
	return len(Deps())
}
