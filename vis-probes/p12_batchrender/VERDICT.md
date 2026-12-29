# VIS 探针 D1 · 最小批渲染探针 — VERDICT

**日期**：2026-12-28
**机器**：Windows x64（win-amd64，10.0.26300 / 26H2），Go 1.27.5，CGO_ENABLED=0
**绑定**：`github.com/Zyko0/go-sdl3 v0.1.4`；GL 3.3 core 经 `SDL_GL_GetProcAddress` + purego 自绑
**文本中间件**：`github.com/go-gui-org/go-glyph v1.31.0`
**SDL3**：`third_party/SDL3/SDL3.dll`（3.4.18）

## 探针问题（设计文档 §6.5 D1）

一个 atlas 纹理 + 一个 batch 画 1000 glyph quad。

## 判决线（设计文档）

网格读回反解包围盒，坐标逐像素对得上（矩阵列主序陷阱预置检查）。

## 状态：**PASS**

## 实现

- SDL3 + OpenGL 3.3 core 窗口 800×600，purego 运行时绑定 GL；
- 自写最小 batch：VAO/VBO，顶点 pos(2)+uv(2)+color(4)，同一 atlas 纹理的 quad
  合成一个 draw call（`glDrawArrays`）；
- 实现 go-glyph 的 `DrawBackend` + `RectTextureUpdater` + `TransformedFillBackend`，
  go-glyph 的 atlas 纹理就是唯一 atlas 纹理；
- 1000 glyph = 25 行 × 40 个 `M`（Consolas 16，CellWidth = ASCII advance）；
- **矩阵列主序陷阱预置检查**：`orthoColumnMajor` 的平移项写在 data[12]/data[13]；
  同时构造“写错行”（data[3]/data[7]）的矩阵，确认它会把平移静默丢掉；
- 读回（glReadPixels）反解：
  - 1000 glyph 文本的 bbox 与 go-glyph `InkBounds`（平移 (20,20)）比对；
  - 实心标记 (100,120,40,30) 逐像素精确 bbox；
  - 10×10 网格（origin 20,20、间距 10、点 3×3）bbox 反解 origin/spacing。

## 实测结果（2026-12-28 15:10:59）

```
GL_VERSION: 3.3.0 Core Profile Context 25.10.32.04.251216
帧缓冲: 800x600

--- 0. 矩阵列主序陷阱预置检查 ---
  正确矩阵: (100,120) -> NDC (-0.75000, 0.60000)
  错误矩阵（平移写 data[3]/data[7]）: (100,120) -> (0.01190, -0.01905)（平移丢失，符合陷阱预期）
列主序检查: true

--- 1. 1000 glyph quad / 1 atlas / 1 batch ---
布局: glyphs=1000 lines=25 width=351.88 height=468.36
atlas page[0]: texID=2 size=1024x1024 dirty=false
GL 纹理回读(texID=2): nonzeroAlpha=286 maxAlpha=255 px(1,1)=(255,255,255,0)
绘制: quads=1000 drawCalls=1 textures=2 uploads=1 rectUploads=1 uploadBytes=4084 glErr=0
读回像素: maxSum=255 n>30=480000 n>60=66275 n>100=51400
1000 glyph 读回 bbox(窗口坐标): {minX:20 minY:21 maxX:371 maxY:481 ok:true}
go-glyph InkBounds: {X:0.3828125 Y:1.671875 Width:351.10938 Height:459.83594} ok=true
期望 InkBounds(窗口坐标): (20,21)-(370,479)  match(±3px)=true

--- 2. 实心标记 bbox 逐像素反解 ---
实心标记 (100,120,40,30) 读回: {minX:100 minY:120 maxX:139 maxY:149 ok:true}  exact=true

--- 3. 10x10 网格 bbox 反解 ---
网格读回 bbox={minX:20 minY:20 maxX:112 maxY:112 ok:true}
  → 反解 origin=(20,20) spacing=(10.000,10.000)（期望 (20,20)/(10,10)）

=== 判定 ===
矩阵列主序陷阱检查: true
1000 glyph / 1 atlas / 1 batch: true（textQuads=1000 textDrawCalls=1 textures=2）
atlas 上传（GL 纹理回读）: true
实心标记逐像素反解: true
10x10 网格反解: true
1000 glyph 文本 InkBounds 匹配(±3px): true
PASS
```

## 结论

1. **一个 atlas 纹理 + 一个 batch 画 1000 glyph quad：成立**。
   `textQuads=1000`、`textDrawCalls=1`；唯一额外的纹理是 1×1 白色纹理
   （用于实心标记/网格，不参与 glyph batch）。
2. **坐标逐像素对得上**：
   - 1000 glyph 文本的读回 bbox 与 `InkBounds + (20,20)` 在 ±3px 内一致；
   - 实心标记 (100,120,40,30) 的读回 bbox 恰好是 (100,120)-(139,149)；
   - 10×10 网格读回反解 origin=(20,20)、spacing=(10,10)，与设计值精确一致。
3. **矩阵列主序陷阱**：正确矩阵的平移项在 data[12]/data[13]；
   把平移写进 data[3]/data[7]（第 2 行）会把 (100,120) 变成 (0.0119,-0.0191)，
   平移静默丢失——预置检查有效，且本探针的渲染路径没有踩这个坑。
4. **atlas 上传的关键坑（本次实测）**：go-glyph 的 `RectTextureUpdater` 语义是
   `data` 为**整页**缓冲、按 `srcStride` 行跨度取子矩形；若像初版那样直接
   `glPixelStorei(GL_UNPACK_ROW_LENGTH, srcStride/4)` + `glTexSubImage2D` 传整页指针，
   本机 GL 3.3 core 下纹理回读全 0（字形画不出来）。改成“先把子矩形 compact 成
   连续缓冲，再 glTexSubImage2D（UNPACK_ROW_LENGTH=0）”后正常（nonzeroAlpha=286）。
   这是 VIS 自写 GL backend 时必须记住的实现细节。

## 边界与未验证

- 只测 800×600 窗口、Consolas 16、1000 个 `M`；未测 CJK/其他字体/其他字号；
- 未测多 atlas 页切换、未测批内多纹理（本探针单纹理 batch）；
- 未测 blend/裁剪/旋转路径（`TransformedFillBackend` 只实现未测）；
- 未测真实 D3D 后端；未测 vsync/帧时间（D2/B2 覆盖）；
- 未测 1000 quad 以上的批量与顶点缓冲扩容策略。

## 运行命令

```
cd vis-probes
set CGO_ENABLED=0
go build -trimpath -ldflags "-s -w" -o bin\p12_batchrender.exe .\p12_batchrender
copy third_party\SDL3\SDL3.dll bin\SDL3.dll
cd bin
.\p12_batchrender.exe
```

输出写入 `bin\d1_batchrender.txt`；汇总写入 exe 同目录 `d1_summary.txt`；
读回截图写入 `bin\d1_frame.png`。

## 实现备注

- 正交矩阵：`m[0]=2/w, m[5]=-2/h, m[12]=-1, m[13]=1, m[15]=1`（列主序）；
- 顶点序：每个 quad 两个三角形 (x0,y0)(x1,y0)(x1,y1) + (x0,y0)(x1,y1)(x0,y1)，
  绕圈顺序（H9 的扇形序教训）；
- 读回：`glReadPixels` 的 y 从底行起，bbox 转成窗口坐标时用 `fbH-1-gy`；
- go-glyph 的 `InkBounds` 是相对 layout 原点的墨迹盒，窗口坐标 = `(x,y)+InkBounds`。
