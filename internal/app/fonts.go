// UI 字体加载：系统字体优先，缺字体报错而不是静默画空。
//
// 为什么用系统字体而不是把字体打进单文件夹：
//   - 当前机器（Windows）有 Segoe UI / Microsoft YaHei / Consolas；
//   - C2 允许读取系统字体（只读），不写任何外部位置；
//   - 打包字体会增加仓库体积和许可证问题，P1 先不引入。
//
// 为什么需要 CJK 字体：UI 文案是中文（文件树、构建输出、问题等），
// go-glyph 的 script fallback 需要注册 CJK 字体；只注册 Segoe UI 会出现
// tofu/缺字。msyh.ttc（Microsoft YaHei）和 simhei.ttf 是 Windows 自带字体。
//
// 为什么缺少字体要报错：壳层所有内容都是文字标签；没有字体等于黑窗，
// 让启动失败比让用户猜“为什么什么都没有”更明确。字体路径不在仓库里，
// 所以这不是 C3 单文件夹的运行时依赖：只在 Windows 系统字体中读取。
//
// 候选字体说明：
//   - segoeui/segoeuib：Windows 默认 Sans，UI 主字体（FontName "Sans 13"）；
//   - msyh/simhei：CJK fallback（界面中文标签）；
//   - consola/consolab：等宽字体，编辑器/终端预留（FontName "Consolas 13"）；
//   - CascadiaMono：本机也安装了，作为后续可选的等宽主题字体；当前不强制。
//
// 为什么按文件存在性跳过而不是一次性要求全部：
//   - 不同 Windows 版本的系统字体集合略有差异（例如某些精简版没有 Cascadia）；
//   - 只要主字体 + 至少一个 CJK fallback 存在，UI 就能工作；
//   - 但“一个字体都没有”必须失败，因为壳层所有标签都依赖文字。
//
// 失败行为：
//   - AddFontFile 失败被忽略/记录 lastErr，继续尝试其他字体；
//   - 最终 added==0 返回错误；app.Run 把它作为启动失败并写日志；
//   - 字体数量不写入日志，避免每次启动产生噪音（需要时看错误）。
//
// 为什么不在运行时下载/打包字体：
//   - C2 不写系统；打包字体涉及许可证和仓库体积；
//   - P1 目标机器是 Windows，系统字体天然存在；
//   - 未来单文件夹离线分发再讨论内置开源字体（如 Noto/Inter）。
//
// 平台：
//   - 非 Windows 的候选路径写为 /usr/share/fonts；仅为交叉编译后的潜在运行
//     保留一个入口；当前 P1 运营平台是 Windows（设计文档 §3）。
package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/text"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/text/goglyph"
)

// uiFontCandidates 是 UI 需要的字体文件（按顺序尝试）。
//
// 顺序：先注册主字体，再注册 CJK fallback 和等宽字体。go-glyph 对每个
// family/size 选择主字体，缺字时用已注册的 fallback。重复注册/缺失文件
// 被跳过；只要至少注册了一个主字体就继续（CJK 缺失会在文字上显形）。
func uiFontCandidates() []string {
	dir := `C:\Windows\Fonts`
	if runtime.GOOS != "windows" {
		dir = "/usr/share/fonts"
	}
	return []string{
		filepath.Join(dir, "segoeui.ttf"),
		filepath.Join(dir, "segoeuib.ttf"),
		filepath.Join(dir, "msyh.ttc"),
		filepath.Join(dir, "simhei.ttf"),
		filepath.Join(dir, "consola.ttf"),
		filepath.Join(dir, "consolab.ttf"),
		filepath.Join(dir, "CascadiaMono.ttf"),
	}
}

// loadUIFonts 注册系统字体；返回成功注册的数量。
//
// 先把所有存在的文件注册进去，避免“只注册了主字体导致中文缺字”；如果
// 一个都没有，返回错误（无法渲染 UI）。字体文件的存在/权限错误被静默跳过，
// 但最终数量为 0 时给出明确错误。
func loadUIFonts(tx *goglyph.System) (int, error) {
	if tx == nil {
		return 0, fmt.Errorf("文本系统为 nil")
	}
	added := 0
	var lastErr error
	for _, p := range uiFontCandidates() {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := tx.AddFontFile(p); err != nil {
			lastErr = err
			continue
		}
		added++
	}
	if added == 0 {
		if lastErr != nil {
			return 0, fmt.Errorf("没有可注册的 UI 字体（最后错误: %w）", lastErr)
		}
		return 0, fmt.Errorf("没有找到 UI 系统字体（Windows 期望 C:\\Windows\\Fonts）")
	}
	return added, nil
}

// 编译期确认 *goglyph.System 满足 text.System；避免接口漂移。
var _ text.System = (*goglyph.System)(nil)
