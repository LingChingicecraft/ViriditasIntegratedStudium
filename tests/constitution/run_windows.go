//go:build windows

// Windows 侧的宪法测试实现：复制安装、设置环境陷阱、运行 vis.exe -smoke，
// 比较文件/注册表快照。只依赖标准库 + x/sys/windows/registry，不 import VIS。
//
// 检测分层：
//   - 文件 trap：LOCALAPPDATA/APPDATA/USERPROFILE/TEMP/TMP/HOME 指向临时 trap；
//     运行后 trap 里新增的任何非驱动文件都算越界写入；
//   - 真实高风险目录：LOCALAPPDATA/APPDATA 下 AMD/NVIDIA/D3DSCache/SDL3 的前后
//     快照，捕捉不理会环境变量、走 KnownFolder 的写入；
//   - 注册表：HKCU\Environment、HKCU\Software\SDL3、AMD、NVIDIA 的前后快照；
//     RegOverridePredefKey 不能继承给子进程，所以这里只是“已知高风险键”
//     的快速检查，不是 F1 的任意键 canary；
//   - 自身目录日志：必须出现 <install>/data/logs/vis-*.jsonl（logging 回归）。
//
// 驱动 allowlist 与《06-开工评审裁定》§9.1 一致：只放行 AMD/NVIDIA 的注册表键
// 和 AMD/NVIDIA/D3DSCache 文件目录；SDL3、Environment 等不在此列。
//
// 为什么复制一份安装：vis.exe 的日志按 exe 所在目录写 data/logs；直接运行
// bin\vis.exe 会污染仓库的 bin/。复制到临时目录后，自身目录写入落在 temp，
// 测试结束整体删除；同时还能验证单文件夹分发（exe + SDL3.dll 即可启动）。
//
// 实现说明（按阅读顺序）：
//
// 一、测试边界与 F1 的关系
//  1. F1（vis-probes/p16_zerowrite）用 RegOverridePredefKey 在同一进程内
//     重定向注册表，能捕获任意键的写入；但该重定向不继承给子进程。
//  2. 本程序启动的是真实的独立 vis.exe（不是 import VIS 跑 app.Run），
//     所以注册表只能做“已知高风险键”的前后快照。
//  3. 因此本程序是 CI 快速门槛，不是 F1 的替代；F1 仍是强检测器。
//  4. 对文件系统，子进程的 LOCALAPPDATA/APPDATA/USERPROFILE/TEMP/TMP/HOME
//     被重定向到 trap；VIS 若写这些位置会落到 trap，被快照抓到。
//  5. 对“绕过环境变量、走 KnownFolder”的写入，靠真实高风险目录快照兜底。
//  6. 对“注册表任意新键”，本程序看不到；这是明确已知缺口，不要写成全量。
//
// 二、严格判定的三层
//  1. 文件 trap：trap 内任何非 allowlist 新文件/改动都算越界。
//     trap 是临时目录，测试结束删除，不污染用户真实目录。
//  2. 真实高风险目录：AMD/NVIDIA/D3DSCache/SDL3 的变化；驱动厂商域允许。
//     这一层捕捉不认环境变量的写入（例如直接走 KnownFolder）。
//  3. 注册表快照：Environment、Software\SDL3、Software\AMD、
//     Software\NVIDIA Corporation；驱动厂商域允许。
//  4. 自身目录日志：安装目录 data/logs 至少一个 vis-*.jsonl；这是 logging
//     功能的回归检查，不是“越界”检查（自身目录允许写）。
//
// 三、驱动 allowlist 的边界
//  1. 注册表允许 SOFTWARE\AMD、SOFTWARE\NVIDIA Corporation。
//  2. 文件允许 LOCALAPPDATA/APPDATA 下的 AMD、NVIDIA、D3DSCache。
//  3. SDL3、Environment、任意其他用户目录不在 allowlist；出现即失败。
//  4. 匹配用路径小写 + 斜杠归一后的子串；只在驱动厂商域内放行。
//  5. 这些规则与《06》§9.1 一致；不要在本程序里偷偷扩大 allowlist。
//
// 四、阳性对照（检测器自检）
//  1. 为什么需要：如果 trap/注册表快照函数本身坏了，测试会“永远通过”。
//  2. 文件阳性：在 trap\Temp 写 constitution-positive.txt，diff 必须发现。
//  3. 注册表阳性：创建 HKCU\Software\VISConstitutionCanary 并写值，
//     diff 必须发现；随后删值、删键。
//  4. 阳性对照在主测试之前执行，随后重置基线，避免其文件/键影响结果。
//  5. 如果阳性对照失败，测试直接失败，不对 VIS 下结论。
//
// 五、环境与进程
//  1. 环境变量只改子进程（exec.Cmd.Env），不改父进程 os.Environ。
//  2. 文件 trap 路径放在临时根下；子进程 TEMP/TMP 也指到 trap。
//  3. 复制 exe 与 SDL3.dll 到临时 install；cmd.Dir 设为 install。
//  4. vis 用 -smoke N 启动，正常退出码 0；否则测试失败并打印尾部输出。
//  5. 等待 1.5s 给 GPU 驱动异步写入落盘（F1 用 1.2s）。
//  6. 测试结束 defer RemoveAll 临时根；不留下日志/文件。
//
// 六、注册表快照细节
//  1. 键路径相对 HKCU；递归遍历键/值。
//  2. 每个键记录 key:<path>，每个值记录 类型+内容哈希（前 8 字节）。
//  3. 新增/删除/修改值都会让 map diff 非空。
//  4. 值数据用 64KB 读取缓冲；只覆盖小键（Environment/SDL3/驱动）。
//  5. 读取失败/权限不足时跳过，不 panic；不会把“读不到”当“没写”。
//  6. 这一层只能抓已知键；不替代 F1 的任意键 canary。
//
// 七、文件快照细节
//  1. 只快照普通文件：size + mtime（纳秒）；目录不计入。
//  2. 新增文件、删除文件、大小/时间变化都会被 diff 抓到。
//  3. 不读文件内容（避免大文件/权限/性能问题）。
//  4. trap 只关注新增/变化文件；真实目录允许驱动 allowlist。
//  5. 真实目录路径来自父进程 LOCALAPPDATA/APPDATA；子进程环境已被覆盖。
//
// 八、日志回归
//  1. VIS 启动时写 <install>/data/logs/vis-*.jsonl（logging 功能）。
//  2. 至少一个日志文件才算通过；缺失说明日志初始化/写盘回归。
//  3. 日志在自身目录，属于 C2 允许范围，不算越界写入。
//  4. 日志内容（session.start/end）由 logging 单元测试和开发记录覆盖，
//     本程序只检查“有没有写”；避免把 C2 测试变成日志格式测试。
//
// 九、为什么退出码只有 0/1
//  1. main 把 run 的错误打印到 stderr 并 os.Exit(1)；成功打印 PASS。
//  2. CI 只看退出码；具体是 trap/真实目录/注册表/日志哪一项失败，看 stderr。
//  3. 失败时打印的详情包含路径/键名，便于定位。
//  4. 不把失败自动重试：C2 是硬约束，重试会掩盖偶发写入。
//
// 十、为什么允许 -SkipConstitution
//  1. GitHub 托管 Windows runner 不保证 OpenGL 3.3/GPU；窗口可能建不出来。
//  2. 没有 GPU 时，script 应该仍能跑 vet/test/交叉编译；用开关跳过本项。
//  3. 本地有 GPU 的 Windows 机器默认执行；CI 文档/开发记录要写明。
//  4. 跳过是显式选择，不会被误认为“通过”。
//
// 十一、维护约定
//  1. 新增检测目标（新注册表键/新目录）时，同步更新 regRoots/highRiskDirs。
//  2. 扩大驱动 allowlist 前先改设计文档 §9.1；不要只改本程序。
//  3. 修改安装布局（日志位置/文件名）时同步更新日志 glob。
//  4. 不要 import internal/*；本程序必须能在不改 VIS 代码的情况下独立跑。
//  5. 不要把本测试写成 F1 的完全替代；F1 的任意注册表 canary 仍是强检测。
//
// 十二、已知缺口
//  1. 非 allowlist 的 HKCU 任意新键不会被发现。
//  2. 绕过环境变量写入任意真实用户目录（不在 highRiskDirs）不会被发现。
//  3. 没有验证进程/句柄泄漏（G2/其它探针覆盖）。
//  4. 没有验证 C1（CGO=0）；由构建脚本和依赖图检查覆盖。
//  5. 没有验证 C3（单文件夹）以外的安装器行为；本程序只验证复制安装可运行。
//  6. 不检查内核/驱动 ETW；需要管理员/驱动支持，超出当前环境。
//
// 十三、安全
//  1. 只运行复制到临时目录的 vis.exe；不运行用户提供的任意 exe。
//  2. 不读取/不输出用户文件内容；只记录路径与状态差异。
//  3. 阴性/阳性对照只在临时目录和测试 canary 键上操作，并清理。
//  4. 测试程序本身不是 VIS，不纳入 C2 的“自身写入=0”口径。
//  5. 不联网、不写仓库；临时根删除失败会留在 %TEMP%，不影响断言。
//
// 十四、性能
//  1. 文件快照范围小（trap + 6 个高风险目录）；注册表只扫几个小键。
//  2. vis -smoke 2 秒 + 1.5 秒等待；单次约 4~6 秒（不含编译）。
//  3. 每次检查都是新的临时安装，避免前次日志/缓存影响结果。
//  4. 适合作为 scripts/check.ps1 的默认步骤；无 GPU 环境可显式跳过。
//
// 十五、为什么没有写 README
//  1. 运行方式、边界、allowlist 都在本注释与 scripts/check.ps1 头部。
//  2. 若后续本目录膨胀，再把本注释抽成 tests/constitution/README.md。
//  3. 用户最常看的入口是 check.ps1 输出与本文顶部说明。
//
// 十六、单次运行的完整时序（便于排查失败）
//  1. 解析 -vis/-sdl/-smoke/-timeout；校验 smoke/timeout > 0。
//  2. 校验 exe/dll 存在；创建临时根与 install；复制两个文件。
//  3. 创建 trap 的四个子目录（LocalAppData/RoamingAppData/Profile/Temp）。
//  4. 记录 trap、真实高风险目录、注册表基线。
//  5. 文件阳性对照：写 trap\Temp\constitution-positive.txt，diff 必须非空。
//  6. 注册表阳性对照：创建 canary 键并写值，diff 必须非空；清理。
//  7. 重置基线（去掉阳性对照的残留影响）。
//  8. 构造子进程环境：六个用户目录变量指向 trap；其余继承当前环境。
//  9. 执行 copied exe -smoke N（cmd.Dir=install）；等待 1.5s 落盘。
//  10. 计算 trap/真实目录/注册表差异；按驱动 allowlist 分流。
//  11. 检查 install\data\logs\vis-*.jsonl 是否存在。
//  12. 打印四项计数；有越界或日志缺失则返回错误。
//
// 十七、为什么基线要重置两次
//  1. 阳性对照会故意写文件/注册表，这是检测器有效性的证据。
//  2. 阳性对照清理后，如果直接沿用阳性前的基线，已删除的阳性文件会出现在
//     diff 里（before 有、after 无），误判为 VIS 的越界写入。
//  3. 所以阳性对照后重新拍基线，再跑 VIS；这样 diff 只反映子进程行为。
//
// 十八、为什么 trap 下还分 LocalAppData/RoamingAppData/Profile/Temp
//  1. 与 Windows 三个根目录语义对应，便于日志/失败时看出写到哪个类别。
//  2. F1 用同样的 trap 布局；保持一致，便于对照探针结论。
//  3. TEMP/TMP 都指向 trap\Temp；app 的 GOCACHE 在自身目录，不会混进 trap。
//  4. HOME 也指向 Profile，覆盖 Git Bash/Unix 风格的 HOME 用法（当前 GUI
//     不用，但后续终端/插件可能用）。
//
// 十九、为什么用 CombinedOutput 且等待后才判断
//  1. vis 是 GUI 进程，正常无 stdout；启动失败消息走 stderr。
//  2. 失败时把输出尾部带进错误，便于 CI 日志查看。
//  3. 不能只等进程退出就立刻快照：GPU 驱动可能异步写注册表/缓存，
//     F1 实测需要约 1.2s；本程序用 1.5s 留余量。
//  4. 等待时间在 CI 中约 1.5s，可接受；若未来驱动更慢，可调大。
//
// 二十、为什么记录 canary 键
//  1. 阳性对照需要一条“已知会被检测到”的注册表变化。
//  2. canary 放在 HKCU\Software\VISConstitutionCanary，名字不会与真实
//     软件冲突；测试前后清理，且不进入 allowlist。
//  3. regRoots 同时包含真实关注键与 canary 键，确保同一个快照函数覆盖两者。
//  4. 如果用户目录权限拒绝写 HKCU，测试会报阳性对照失败而不是假通过。
//
// 二十一、失败排查顺序
//  1. 先看“检测器自检失败”：说明快照/diff 函数或权限问题，不是 VIS。
//  2. 再看“vis -smoke 失败”：说明安装复制/窗口/GL/日志初始化失败。
//  3. 然后看 trap 变化：优先检查环境陷阱是否生效、路径是否在 trap 内。
//  4. 再看真实高风险目录：区分驱动 allowlist 与真实越界。
//  5. 最后看注册表变化：对照 F1 的 allowlist；SDL3/Environment 必查。
//
// 二十二、后续可增强
//  1. 若能提供管理员/ETW，可把注册表检测升级为任意键 canary（F1 路线）。
//  2. 可在 CI 中加一个“自托管 GPU runner”专用 job 跑本测试，托管 runner
//     用 -SkipConstitution 跑无 GPU 的 vet/test/交叉编译。
//  3. 可把快速/严格模式分开：快速只测文件，严格才含注册表/真实目录。
//  4. 可把输出做成 JSON，便于 CI 汇总；当前面向人读。
//
// 二十三、备注
//  1. 本文件是 Windows 构建；非 Windows 桩在 run_other.go。
//  2. 若在无 GPU 的机器上本地开发，可运行 `scripts\check.ps1 -SkipConstitution`，
//     但不要把它当作 C2 通过。
package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"
)

// fileState 是文件快照项：大小 + 修改时间（纳秒）。
// 不读内容，避免大文件/权限问题；新增/删除/改大小/改时间都能被发现。
type fileState struct {
	size int64
	mod  int64
}

// snapshotFiles 递归快照 roots 下的普通文件。目录本身不计入（文件创建/删除
// 会体现在结果里）；不存在/无权限的路径跳过，不阻塞。
func snapshotFiles(roots ...string) map[string]fileState {
	out := map[string]fileState{}
	for _, root := range roots {
		if root == "" {
			continue
		}
		filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			info, e := d.Info()
			if e == nil {
				out[filepath.Clean(p)] = fileState{size: info.Size(), mod: info.ModTime().UnixNano()}
			}
			return nil
		})
	}
	return out
}

// diffFiles 返回 before/after 之间新增、变化或删除的路径（排序）。
func diffFiles(before, after map[string]fileState) []string {
	var out []string
	for p, a := range after {
		b, ok := before[p]
		if !ok || a != b {
			out = append(out, p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// snapshotRegistry 快照一组 HKCU 相对路径下的键/值。
//
// 值用类型+内容哈希（前 8 字节）表示，因此新增/删除/改值都会被发现；键本身
// 记录 "key:<path>"，即使空键也能发现创建/删除。GetValue 使用 64KB 缓冲，
// 覆盖 Environment/SDL3/AMD/NVIDIA 这类小键；超大数据返回错误字符串（不 panic）。
func snapshotRegistry(roots []string) map[string]string {
	out := map[string]string{}
	for _, root := range roots {
		walkRegistry(root, out)
	}
	return out
}

// walkRegistry 递归读取 HKCU\path（path 为相对 HKCU 的路径）。
func walkRegistry(path string, out map[string]string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.READ)
	if err != nil {
		return
	}
	defer k.Close()
	out["key:"+path] = "present"
	names, _ := k.ReadValueNames(-1)
	for _, name := range names {
		buf := make([]byte, 64*1024)
		n, typ, e := k.GetValue(name, buf)
		key := "val:" + path + `\` + name
		if e != nil {
			out[key] = "err:" + e.Error()
			continue
		}
		sum := sha256.Sum256(buf[:n])
		out[key] = fmt.Sprintf("%d:%x", typ, sum[:8])
	}
	subs, _ := k.ReadSubKeyNames(-1)
	for _, sub := range subs {
		walkRegistry(path+`\`+sub, out)
	}
}

// diffRegistry 返回 before/after 之间变化的键或值（排序）。
func diffRegistry(before, after map[string]string) []string {
	var out []string
	for k, a := range after {
		if b, ok := before[k]; !ok || a != b {
			out = append(out, k)
		}
	}
	for k := range before {
		if _, ok := after[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// highRiskDirs 返回真实用户目录里需要快照的高风险落点。
// 与 F1 保持一致：LOCALAPPDATA/APPDATA 下的 AMD、NVIDIA、D3DSCache、SDL3。
func highRiskDirs() []string {
	local := os.Getenv("LOCALAPPDATA")
	roam := os.Getenv("APPDATA")
	if local == "" && roam == "" {
		return nil
	}
	return []string{
		filepath.Join(local, "AMD"),
		filepath.Join(local, "NVIDIA"),
		filepath.Join(local, "D3DSCache"),
		filepath.Join(roam, "AMD"),
		filepath.Join(roam, "NVIDIA"),
		filepath.Join(roam, "SDL3"),
	}
}

// isAllowedChange 按 C2 的驱动 allowlist 放行 AMD/NVIDIA/D3DSCache 变化。
//
// kind 为 "reg" 时路径是 HKCU 相对路径，否则是文件路径。统一转斜杠/小写后
// 做子串匹配；只放行驱动厂商域，SDL3/Environment 等仍算违规。
func isAllowedChange(kind, path string) bool {
	low := strings.ToLower(strings.ReplaceAll(path, `\`, "/"))
	if kind == "reg" {
		return strings.Contains(low, "software/amd") ||
			strings.Contains(low, "software/nvidia corporation")
	}
	return strings.Contains(low, "/amd/") ||
		strings.Contains(low, "/nvidia/") ||
		strings.Contains(low, "/d3dscache/")
}

// filterChanges 把变化列表切成（非 allowlist 违规, allowlist 放行）两组。
func filterChanges(kind string, changes []string) (violations, allowed []string) {
	for _, c := range changes {
		if isAllowedChange(kind, c) {
			allowed = append(allowed, c)
		} else {
			violations = append(violations, c)
		}
	}
	return
}

// copyFile 复制 exe/dll 到临时安装目录。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开 %s: %w", src, err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("创建 %s: %w", dst, err)
	}
	// 复制失败也要关闭目标文件；错误优先返回 io.Copy 的错误。
	_, cerr := io.Copy(out, in)
	closeErr := out.Close()
	if cerr != nil {
		return fmt.Errorf("复制 %s: %w", src, cerr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭 %s: %w", dst, closeErr)
	}
	return nil
}

// envWith 返回“当前环境 + overrides”的切片，不修改父进程环境。
//
// 键按大小写不敏感覆盖（Windows 语义）；先去掉旧键，再按 key 排序追加，
// 保证子进程环境稳定、便于调试。TEMP/TMP 覆盖后，VIS 若写 TEMP 会落到 trap。
func envWith(overrides map[string]string) []string {
	upper := map[string]bool{}
	for k := range overrides {
		upper[strings.ToUpper(k)] = true
	}
	var out []string
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 && upper[strings.ToUpper(kv[:i])] {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

// positiveControl 在 trap 里写一个文件、在 HKCU 写一个 canary 键，确认
// 文件/注册表检测器真的能发现变化；随后清理，避免污染后续基线。
func positiveControl(trap string, regRoots []string) error {
	// 文件阳性对照：trap\Temp 下创建一个文件，diff 必须发现它。
	file := filepath.Join(trap, "Temp", "constitution-positive.txt")
	before := snapshotFiles(trap)
	if err := os.WriteFile(file, []byte("positive"), 0o644); err != nil {
		return fmt.Errorf("阳性对照写文件: %w", err)
	}
	after := snapshotFiles(trap)
	if len(diffFiles(before, after)) == 0 {
		_ = os.Remove(file)
		return fmt.Errorf("检测器自检失败：trap 文件变化未被发现")
	}
	_ = os.Remove(file)

	// 注册表阳性对照：创建 canary 键并写值，快照必须发现；随后删除。
	const canary = `Software\VISConstitutionCanary`
	_ = registry.DeleteKey(registry.CURRENT_USER, canary)
	beforeReg := snapshotRegistry(regRoots)
	k, _, err := registry.CreateKey(registry.CURRENT_USER, canary, registry.WRITE)
	if err != nil {
		return fmt.Errorf("阳性对照创建注册表键: %w", err)
	}
	if err := k.SetStringValue("probe", "1"); err != nil {
		_ = k.Close()
		_ = registry.DeleteKey(registry.CURRENT_USER, canary)
		return fmt.Errorf("阳性对照写注册表值: %w", err)
	}
	_ = k.Close()
	afterReg := snapshotRegistry(regRoots)
	if len(diffRegistry(beforeReg, afterReg)) == 0 {
		_ = registry.DeleteKey(registry.CURRENT_USER, canary)
		return fmt.Errorf("检测器自检失败：注册表变化未被发现")
	}
	// 清理：先删值再删键，保证回归测试不会留下 canary。
	if k, err := registry.OpenKey(registry.CURRENT_USER, canary, registry.WRITE); err == nil {
		_ = k.DeleteValue("probe")
		_ = k.Close()
	}
	_ = registry.DeleteKey(registry.CURRENT_USER, canary)
	return nil
}

// run 执行一次宪法测试。
//
// 顺序：准备临时安装 → 建 trap → 基线快照 → 检测器阳性自检 → 重置基线 →
// 启动 vis -smoke → 等待驱动异步落盘 → 比较 trap/真实目录/注册表 → 检查日志。
func run(o options) error {
	if o.SmokeSecs <= 0 {
		return fmt.Errorf("smoke 必须 > 0，得到 %d", o.SmokeSecs)
	}
	if o.Timeout <= 0 {
		return fmt.Errorf("timeout 必须 > 0，得到 %s", o.Timeout)
	}
	vis, err := filepath.Abs(o.Vis)
	if err != nil {
		return fmt.Errorf("解析 vis 路径: %w", err)
	}
	sdl, err := filepath.Abs(o.SDL)
	if err != nil {
		return fmt.Errorf("解析 SDL 路径: %w", err)
	}
	if !fileExists(vis) {
		return fmt.Errorf("找不到 vis.exe: %s", vis)
	}
	if !fileExists(sdl) {
		return fmt.Errorf("找不到 SDL3.dll: %s", sdl)
	}

	// 临时安装目录：exe + SDL3.dll + data/logs（VIS 自身目录）。
	base, err := os.MkdirTemp("", "vis-constitution-")
	if err != nil {
		return fmt.Errorf("创建临时目录: %w", err)
	}
	defer func() { _ = os.RemoveAll(base) }()
	install := filepath.Join(base, "install")
	if err := os.MkdirAll(install, 0o755); err != nil {
		return fmt.Errorf("创建临时安装目录: %w", err)
	}
	exe := filepath.Join(install, filepath.Base(vis))
	if err := copyFile(vis, exe); err != nil {
		return err
	}
	if err := copyFile(sdl, filepath.Join(install, filepath.Base(sdl))); err != nil {
		return err
	}

	// trap：把 AppData/用户目录/TEMP 指到这里；子进程写这些位置会多出文件。
	trap := filepath.Join(base, "trap")
	for _, d := range []string{"LocalAppData", "RoamingAppData", "Profile", "Temp"} {
		if err := os.MkdirAll(filepath.Join(trap, d), 0o755); err != nil {
			return fmt.Errorf("创建 trap: %w", err)
		}
	}

	// 真实高风险目录用父进程环境计算（子进程的 LOCALAPPDATA 会被 trap 覆盖）。
	realDirs := highRiskDirs()
	regRoots := []string{
		`Environment`,
		`Software\SDL3`,
		`Software\AMD`,
		`Software\NVIDIA Corporation`,
		`Software\VISConstitutionCanary`,
	}

	// 基线快照（阳性自检之前/之后都会重置）。
	trapBefore := snapshotFiles(trap)
	realBefore := snapshotFiles(realDirs...)
	regBefore := snapshotRegistry(regRoots)
	if err := positiveControl(trap, regRoots); err != nil {
		return err
	}
	// 阳性对照已清理，重新建立干净基线。
	trapBefore = snapshotFiles(trap)
	realBefore = snapshotFiles(realDirs...)
	regBefore = snapshotRegistry(regRoots)

	// 启动 vis.exe（复制后的版本），环境变量陷阱只作用于子进程。
	overrides := map[string]string{
		"LOCALAPPDATA": filepath.Join(trap, "LocalAppData"),
		"APPDATA":      filepath.Join(trap, "RoamingAppData"),
		"USERPROFILE":  filepath.Join(trap, "Profile"),
		"TEMP":         filepath.Join(trap, "Temp"),
		"TMP":          filepath.Join(trap, "Temp"),
		"HOME":         filepath.Join(trap, "Profile"),
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-smoke", strconv.Itoa(o.SmokeSecs))
	cmd.Dir = install
	cmd.Env = envWith(overrides)
	out, runErr := cmd.CombinedOutput()
	// 给 GPU 驱动异步写入一点落盘时间（F1 用 1.2s，这里 1.5s）。
	time.Sleep(1500 * time.Millisecond)
	if runErr != nil {
		return fmt.Errorf("vis -smoke 失败: %w\n%s", runErr, tail(string(out), 2000))
	}

	trapChanges := diffFiles(trapBefore, snapshotFiles(trap))
	realChanges := diffFiles(realBefore, snapshotFiles(realDirs...))
	regChanges := diffRegistry(regBefore, snapshotRegistry(regRoots))

	var trapViol, realViol, regViol []string
	var trapAllowed, realAllowed, regAllowed []string
	trapViol, trapAllowed = filterChanges("file", trapChanges)
	realViol, realAllowed = filterChanges("file", realChanges)
	regViol, regAllowed = filterChanges("reg", regChanges)
	allViol := append(append([]string{}, trapViol...), realViol...)
	allViol = append(allViol, regViol...)

	// 日志回归：VIS 必须在自身 data/logs 写至少一个会话文件；这是 logging
	// 功能的基线，不是 C2 的额外越界检查（自身目录写入是允许的）。
	logs, _ := filepath.Glob(filepath.Join(install, "data", "logs", "vis-*.jsonl"))

	fmt.Printf("constitution: 日志文件 %d 个\n", len(logs))
	fmt.Printf("  trap 变化 %d（allowlist %d）\n", len(trapChanges), len(trapAllowed))
	fmt.Printf("  真实高风险目录变化 %d（allowlist %d）\n", len(realChanges), len(realAllowed))
	fmt.Printf("  注册表变化 %d（allowlist %d）\n", len(regChanges), len(regAllowed))
	if len(logs) == 0 {
		return fmt.Errorf("logging 回归：未生成 %s", filepath.Join(install, "data", "logs", "vis-*.jsonl"))
	}
	if len(allViol) > 0 {
		return fmt.Errorf("越界写入 %d 条: %s", len(allViol), strings.Join(allViol, "; "))
	}
	return nil
}

// fileExists 判断路径存在且不是目录。
func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// tail 返回字符串末尾 n 字节，用于限制失败时打印的子进程输出。
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
