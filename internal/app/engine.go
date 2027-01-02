// engine 是 P1 的运行时核心：它把“呼吸循环”“动态拖拽”“快照重画”接在一起。
//
// 为什么单独一个文件：主循环有两个入口——主循环本身，以及 SDL 事件观察者
// （模态拖拽期间事件泵被扣留，只有观察者还能跑）。两个入口必须共用同一个
// 帧函数、同一个重入守卫、同一个帧节拍，所以状态集中在这个 struct 里，
// 而不是散在闭包里。
//
// 帧函数的三条纪律（设计文档 §5.5，A2b 探针实证）：
//  1. 等待（WaitEventTimeout）与事件泵在帧外，帧函数里不睡；
//  2. 帧函数可以被第二个入口（事件观察者）调用，所以必须有重入守卫；
//  3. 拖拽补帧要守“帧到点”，不睡也不提前，避免拖拽期间每来一个暴露就画一次。
//
// 快照（render.Snapshot）解决的是“非拖拽暴露”：窗口被遮挡后重新露出时，
// 事件观察者来不及走完整主循环，就把上一帧 1:1 画回去（清信箱黑 + 锚左上）。
//
// P1 壳层接线（2027-01-02）：
//   - frame 在清屏之后、快照之前调用 shell.Draw，快照因此包含 UI；
//   - noteEvent 把普通事件流传给 shell（键/鼠标），状态变化就置 dirty；
//   - watchEvent 不处理输入，避免与主循环重复触发快捷键；
//   - rd/tx/shell 任一为 nil 时退回旧的纯色清屏骨架（探针/降级）。
//
// 输入处理边界：
//   - 模态拖拽期间主循环被扣留，watchEvent 只补帧，不处理点击/快捷键；
//   - 非拖拽暴露时 watchEvent 只重放快照；输入仍由主循环 noteEvent 处理；
//   - 同一事件不会在两个入口都改 Shell 状态，避免双触发。
//
// 壳层与拖拽的快照关系：
//   - 拖拽期间 watchEvent 补帧走 frame，frame 仍会画 Shell，所以拖拽时 UI 不闪；
//   - 非拖拽暴露时 redrawLastFrame 只重放快照（含 UI），不重新布局；
//   - 如果 Shell 状态变化但窗口被遮挡，dirty 会等主循环恢复后统一重画。
package app

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/render"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/render/gl"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/text"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/ui"
	"github.com/Zyko0/go-sdl3/sdl"
)

// 目标帧率：动态拖拽补帧的上限。
//
// 为什么是 60：本机显示器是 60 Hz（B2 实测），拖拽期间再快也看不出差别，
// 而每次 Swap 约 5ms（C++ 日记实测），不设上限会把主线程全花在 Swap 上。
const targetFPS = 60

// frameInterval 是两帧之间的最小间隔（60 Hz ≈ 16.67ms）。
const frameInterval = time.Second / targetFPS

// framePacer 是帧节拍：记录“下一帧什么时候到点”。
//
// 用“上一帧结束时间 + 间隔”而不是固定 epoch，是为了保证两帧之间
// 至少隔一个间隔；A2b 探针用的是 epoch 记账，落后时会立刻补跑，
// 这里选择更保守的“不追帧”，避免拖拽时连续 Swap 卡住主线程。
type framePacer struct {
	next time.Time
}

// due 报告 now 是否已经到点。零值（还没画过）视为到点。
func (p *framePacer) due(now time.Time) bool {
	return !now.Before(p.next)
}

// mark 在画完一帧后推进下一帧的到点时间。
func (p *framePacer) mark(now time.Time) {
	p.next = now.Add(frameInterval)
}

// engine 持有窗口、快照、帧节拍与三个原子状态位。
//
// 为什么状态位用 atomic：事件观察者和消息钩子理论上可能从不同线程进入
// （A2b 实测本机都是主线程，但 SDL 不保证）；用原子读写避免数据竞争，
// 代价是每帧多几次原子操作，相对 Swap 的 5ms 可以忽略。
type engine struct {
	win  *sdl.Window
	snap *render.Snapshot
	pace framePacer

	// rd/tx/shell 是 P1 壳层的渲染上下文。
	// nil 时 frame 退回“纯色清屏”的旧骨架（便于探针/测试单独跑 engine）。
	rd    *render.Renderer
	tx    text.System
	shell *ui.Shell

	// frames 是“真正画出来的完整帧数”，只用于标题里的帧号。
	// 非拖拽的重画（快照回放）不算完整帧，不递增它。
	frames int

	// inFrame 是重入守卫：主循环与事件观察者共用。
	// 事件观察者可能在主循环的帧函数里被触发（例如 Swap 期间产生事件），
	// 没有守卫会递归进入帧函数。
	inFrame bool

	// sizemove 由 platform_win 的消息钩子设置：WM_ENTERSIZEMOVE → true，
	// WM_EXITSIZEMOVE → false。
	sizemove atomic.Bool
	// dirty 表示主循环需要画一帧（暴露/尺寸变化/拖拽结束）。
	dirty atomic.Bool
	// quit 由事件观察者或主循环设置，通知退出。
	quit atomic.Bool

	// dragColor 是拖拽期间冻结的清屏色；dragColorValid 表示它是否已设置。
	//
	// 为什么拖拽期间要冻结：清屏色是“尺寸 → 颜色”的调试显示，拖拽时尺寸
	// 每帧都在变，颜色跟着每帧变，肉眼就是闪烁（用户 2026-12-30 反馈）。
	// 冻结后拖拽全程同一颜色，松手后下一帧才按最终尺寸更新颜色——
	// “颜色随 resize 变化”的验证目的保留，拖拽过程的闪烁消失。
	dragColor      [4]float32
	dragColorValid bool
}

// newEngine 创建运行时核心。快照此时还没有 GL 对象（首次 Capture 才建）。
//
// rd/tx/shell 由 app.Run 在 GL context 建好后创建；传 nil 表示只跑旧的
// 纯色清屏路径（探针/降级）。shell 内容不属于快照 GL 资源，生命周期由
// app 的 defer 管，engine.close 只删快照。
func newEngine(win *sdl.Window, rd *render.Renderer, tx text.System, shell *ui.Shell) *engine {
	return &engine{win: win, snap: render.NewSnapshot(), rd: rd, tx: tx, shell: shell}
}

// close 释放快照持有的 GL 对象。必须在 GL context 销毁之前调用。
func (e *engine) close() {
	e.snap.Delete()
}

// frame 画一帧完整画面：清屏 + 快照 + Swap + 标题。
//
// 两个入口（主循环、事件观察者）都调用它，所以这里有重入守卫：
// 如果已经在帧内，直接返回 nil（不报错，避免观察者因为重入而中断事件处理）。
//
// 顺序：先渲染到默认帧缓冲，再 Capture（Swap 之后后台缓冲内容未定义），
// 最后 Swap。标题在 Swap 之后更新，帧号才代表“这一帧真的交付了”。
func (e *engine) frame() error {
	if e.inFrame {
		return nil
	}
	e.inFrame = true
	defer func() { e.inFrame = false }()

	// 用像素尺寸：DPI 缩放下逻辑尺寸与像素尺寸不同（A6 坐标链）。
	w, h, err := e.win.SizeInPixels()
	if err != nil {
		return fmt.Errorf("SizeInPixels: %w", err)
	}
	if w <= 0 || h <= 0 {
		// 最小化时像素尺寸为 0：跳过本帧，不算帧号。
		return nil
	}

	gl.Viewport(0, 0, w, h)
	c := e.currentColor(w, h)
	gl.ClearColor(c[0], c[1], c[2], c[3])
	gl.Clear(gl.ColorBufferBit)

	// 壳层画在清屏之后、快照之前：快照要包含整个可见画面。
	// Shell.Draw 自己负责 Begin（视口/混合/投影）、text.Commit 与 renderer.Flush。
	// 三个指针任一为 nil 时保留旧的纯色骨架（探针/降级）。
	if e.shell != nil && e.rd != nil && e.tx != nil {
		e.shell.Draw(e.rd, e.tx, w, h)
	}

	// 快照必须在 Swap 之前：Swap 后默认帧缓冲的内容是未定义的。
	if err := e.snap.Capture(w, h); err != nil {
		return fmt.Errorf("快照: %w", err)
	}

	if err := sdl.GL_SwapWindow(e.win); err != nil {
		return fmt.Errorf("GL_SwapWindow: %w", err)
	}

	e.frames++
	e.pace.mark(time.Now())
	// 标题设置失败不致命：画面已经交付，只是少一个观测点。
	_ = e.win.SetTitle(statusTitle(w, h, e.frames))
	return nil
}

// redrawLastFrame 把快照 1:1 画回默认帧缓冲并呈现（非拖拽暴露用）。
//
// 不递增帧号：这不是新的一帧，只是把上一帧重新交付给合成器。
// 不调 frame()：frame 会清屏成新颜色，那会改变画面内容，而这里要的是
// “原样把旧帧画回去”。
func (e *engine) redrawLastFrame() {
	if !e.snap.Valid() {
		return
	}
	w, h, err := e.win.SizeInPixels()
	if err != nil || w <= 0 || h <= 0 {
		return
	}
	e.snap.Redraw(w, h)
	// 画了不 Swap 等于没做（A2b 的核心结论）。
	_ = sdl.GL_SwapWindow(e.win)
}

// tickFrame 是拖拽期间的补帧入口，由事件观察者调用。
//
// 三条门控缺一不可（设计文档 §5.5）：
//   - 在拖拽中：非拖拽不走这里（走 redrawLastFrame）；
//   - 不在帧内：重入守卫，避免观察者在 Swap 期间再次进入；
//   - 帧到点：不睡也不提前，拖拽期间每来一个暴露就画一次会把主线程拖死。
func (e *engine) tickFrame() {
	if !e.sizemove.Load() || e.inFrame {
		return
	}
	if !e.pace.due(time.Now()) {
		return
	}
	// 补帧失败不向外传播：观察者不能因为一帧失败而中断事件分发；
	// 错误会在下一次主循环帧或退出时体现（窗口已失效等）。
	_ = e.frame()
}

// onSizeMove 是消息钩子的回调：进入/退出模态拖拽。
//
// 进入时只置位；退出时额外把 dirty 置真，让主循环在拖拽结束后
// 画一帧完整画面，把拖拽期间的黑边/信箱黑替换成正常内容。
//
// 颜色冻结（dragColor）也在这里处理：进入拖拽时记下当前尺寸的颜色，
// 拖拽期间一直用它；退出时清除，下一帧按最终尺寸重新计算。
// 这样“拖拽中闪烁”消失，而“静止时颜色随尺寸变化”的观测手段不变。
func (e *engine) onSizeMove(entering bool) {
	e.sizemove.Store(entering)
	if entering {
		// 记下进入拖拽那一刻的颜色。如果窗口尺寸此时读不到（最小化等），
		// 就不冻结，让 frame 按当前尺寸算。
		if w, h, err := e.win.SizeInPixels(); err == nil && w > 0 && h > 0 {
			e.dragColor = clearColor(w, h)
			e.dragColorValid = true
		}
	} else {
		e.dragColorValid = false
		e.dirty.Store(true)
	}
}

// currentColor 返回当前应使用的清屏色：拖拽中冻结，其余按尺寸计算。
//
// 冻结只在拖拽期间生效；静止时每次 frame 都按当前尺寸算，所以
// “resize 后颜色变化”的观测手段完整保留。
func (e *engine) currentColor(w, h int32) [4]float32 {
	if e.sizemove.Load() && e.dragColorValid {
		return e.dragColor
	}
	return clearColor(w, h)
}

// watchEvent 是 SDL 事件观察者（SDL_AddEventWatch）。
//
// 观察者在事件进入队列时被调用，模态拖拽期间主循环的事件泵被扣留，
// 只有它还能跑。它必须：
//   - 只在主线程渲染（SDL 的 GL context 绑定在主线程）；
//   - 认 EXPOSED(data1 != 0)、MOVED、RESIZED、PIXEL_SIZE_CHANGED
//     （只认 EXPOSED 会有黑窗期，A2b 的 C++ 侧实测）；
//   - 拖拽中 → tickFrame；非拖拽 → 有快照就 redrawLastFrame；
//   - 返回 true 表示不吞事件（观察者不消费事件）。
func (e *engine) watchEvent(ev *sdl.Event) bool {
	if ev == nil {
		return true
	}
	// 非主线程不能碰 GL context；A2b 实测本机回调都在主线程，
	// 但这里显式判断，避免其他平台把回调放到别的线程。
	if !sdl.IsMainThread() {
		return true
	}
	switch ev.Type {
	case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
		e.quit.Store(true)
		return true
	}

	// 判断这是不是需要“立即补画面”的窗口事件。
	trigger := false
	switch ev.Type {
	case sdl.EVENT_WINDOW_EXPOSED:
		// data1 == 1 才是 live-resize（拖拽造成的暴露）；
		// data1 == 0 是普通暴露，交给主循环处理。
		trigger = ev.WindowEvent().Data1 != 0
	case sdl.EVENT_WINDOW_MOVED,
		sdl.EVENT_WINDOW_RESIZED,
		sdl.EVENT_WINDOW_PIXEL_SIZE_CHANGED:
		trigger = true
	}
	if !trigger || e.win == nil {
		return true
	}

	if e.sizemove.Load() {
		// 拖拽中：由观察者补跑完整帧（主循环被事件泵扣留，跑不到）。
		e.tickFrame()
		return true
	}

	// 非拖拽：有快照才把上一帧画回去，避免新露出的区域是黑边。
	e.redrawLastFrame()
	return true
}

// noteEvent 是主循环对事件的记账：决定是否要画一帧。
//
// 与 watchEvent 的分工：观察者负责“拖拽期间/非拖拽暴露”的即时补画面；
// 主循环负责普通事件流（空闲时阻塞等待，脏了才画）。
func (e *engine) noteEvent(ev *sdl.Event) {
	// 壳层只处理普通事件流（键/鼠标）；拖拽期间的模态事件泵由 SDL 扣留，
	// 主循环收不到，但这正是“拖拽时只补帧”的既有约束。
	// HandleEvent 返回 true 表示状态（抽屉/焦点/命令面板）变化，需要重绘。
	if e.shell != nil {
		if w, h, err := e.win.SizeInPixels(); err == nil && e.shell.HandleEvent(ev, w, h) {
			e.dirty.Store(true)
		}
	}
	switch ev.Type {
	case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
		e.quit.Store(true)
	case sdl.EVENT_WINDOW_EXPOSED, sdl.EVENT_WINDOW_MOVED,
		sdl.EVENT_WINDOW_RESIZED, sdl.EVENT_WINDOW_PIXEL_SIZE_CHANGED:
		e.dirty.Store(true)
	}
}

// loop 是呼吸循环 + 动态拖拽的主循环。
//
// 空闲时 SDL_WaitEventTimeout 阻塞等待（待机 CPU ≈ 0%，B2 实测）；
// 只有 dirty 才画。拖拽期间主循环通常被扣留，帧由事件观察者补；
// 如果主循环还能跑，它和观察者共用 framePacer：谁先到点谁画，
// 另一个因为 inFrame/未到点而跳过，不会同一格画两次。
//
// smokeSecs > 0 时每轮检查截止时间，到点退出（冒烟测试用）。
func (e *engine) loop(smokeSecs int) error {
	e.dirty.Store(true) // 首帧必画
	var ev sdl.Event
	var deadline time.Time
	if smokeSecs > 0 {
		deadline = time.Now().Add(time.Duration(smokeSecs) * time.Second)
	}
	for {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return nil
		}
		if e.quit.Load() {
			return nil
		}
		// 阻塞等事件；超时返回 false 也要往下走，给 deadline 一个检查点。
		if sdl.WaitEventTimeout(&ev, 500) {
			e.noteEvent(&ev)
		}
		if !e.dirty.Load() {
			continue
		}
		// 拖拽中由观察者按帧到点补帧；主循环这里也守同一道门，
		// 否则同一格会画两次（inFrame 只防重入，不防先后）。
		if e.sizemove.Load() && !e.pace.due(time.Now()) {
			continue
		}
		if err := e.frame(); err != nil {
			return err
		}
		e.dirty.Store(false)
	}
}
