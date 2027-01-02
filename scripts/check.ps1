# VIS 检查脚本：vet + 单元测试 + 交叉编译握手 + 宪法测试（C2）。
#
# 用法：
#   cd <仓库根>
#   powershell -ExecutionPolicy Bypass -File scripts\check.ps1
#   （装了 PowerShell 7 的话也可用 pwsh scripts\check.ps1）
#
# 检查项：
#   1. go vet ./...（当前平台）；
#   2. go test ./...（单元测试；含 internal/logging 等）；
#   3. GOOS=linux/amd64、linux/arm64、darwin/amd64、darwin/arm64 的
#      CGO_ENABLED=0 构建（只产出到临时目录，不落仓库）；
#   4. 构建 cmd/vis 时依赖图里不得出现 Win32 专用包（非 Windows 目标）；
#   5. 宪法测试（tests/constitution）：把 bin\vis.exe + SDL3.dll 复制到临时
#      安装目录，运行 -smoke，断言没有向 trap/真实高风险目录/已知注册表键
#      越界写入，并确认自身 data/logs 有日志。
#      GPU 驱动 AMD/NVIDIA/D3DSCache 的写入按 allowlist 放行。
#
# -SkipConstitution：跳过第 5 项。用于没有 OpenGL 3.3/GPU 的托管 CI；
# 本地有 GPU 的 Windows 机器应保持默认（执行宪法测试）。
#
# 注：完整的 F2 探针（含冷缓存计时）仍在 vis-probes/p17_crossbuild，
# 这里只做“每次提交都能跑”的快速版本。
param(
    [string]$Go = 'C:\Program Files\Go\bin\go.exe',
    [switch]$SkipConstitution
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

if (-not (Test-Path $Go)) { $Go = 'go' }
$env:CGO_ENABLED = '0'

Write-Host '== go vet ./... =='
& $Go vet ./...
if ($LASTEXITCODE -ne 0) { throw "go vet 失败（exit=$LASTEXITCODE）" }

Write-Host '== go test ./... =='
& $Go test ./...
if ($LASTEXITCODE -ne 0) { throw "go test 失败（exit=$LASTEXITCODE）" }

$tmp = Join-Path $env:TEMP ("vis-check-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp -Force | Out-Null

$targets = @(
    @{ OS = 'linux';  Arch = 'amd64' },
    @{ OS = 'linux';  Arch = 'arm64' },
    @{ OS = 'darwin'; Arch = 'amd64' },
    @{ OS = 'darwin'; Arch = 'arm64' }
)

foreach ($t in $targets) {
    $env:GOOS = $t.OS
    $env:GOARCH = $t.Arch
    $out = Join-Path $tmp ("vis-" + $t.OS + "-" + $t.Arch)
    & $Go build -o $out ./cmd/vis
    if ($LASTEXITCODE -ne 0) { throw "交叉编译失败: $($t.OS)/$($t.Arch)" }
    Write-Host ("  " + $t.OS + "/" + $t.Arch + " OK")
}

$env:GOOS = ''
$env:GOARCH = ''

Write-Host '== 依赖图检查（非 Windows 目标） =='
foreach ($t in $targets) {
    $env:GOOS = $t.OS
    $env:GOARCH = $t.Arch
    $deps = & $Go list -deps ./cmd/vis
    if ($LASTEXITCODE -ne 0) { throw "go list 失败: $($t.OS)/$($t.Arch)" }
    $leaks = $deps | Where-Object { $_ -match 'golang.org/x/sys/windows|win32|syscall/js' }
    if ($leaks) {
        Write-Host ("  LEAK " + $t.OS + "/" + $t.Arch + ": " + ($leaks -join ', '))
        throw "依赖图存在 Win32/JS 泄漏"
    }
    Write-Host ("  " + $t.OS + "/" + $t.Arch + " 依赖 " + $deps.Count + " 个，泄漏 0")
}

$env:GOOS = ''
$env:GOARCH = ''

if (-not $SkipConstitution -and $env:OS -eq 'Windows_NT') {
    Write-Host '== 宪法测试（tests/constitution） =='
    $binDir = Join-Path $root 'bin'
    New-Item -ItemType Directory -Path $binDir -Force | Out-Null
    $vis = Join-Path $binDir 'vis.exe'
    $dll = Join-Path $binDir 'SDL3.dll'
    & $Go build -trimpath -ldflags '-s -w' -o $vis ./cmd/vis
    if ($LASTEXITCODE -ne 0) { throw "构建 bin\\vis.exe 失败（exit=$LASTEXITCODE）" }
    $srcDLL = Join-Path $root 'third_party\SDL3\SDL3.dll'
    if (Test-Path $srcDLL) {
        # 本机可能正开着 bin\vis.exe（会锁住 bin\SDL3.dll）；内容相同就不必覆盖。
        # 只在缺失或内容不同时复制，避免把“正在运行的旧窗口”变成 CI 失败。
        $needCopy = $true
        if (Test-Path $dll) {
            $srcHash = (Get-FileHash $srcDLL -Algorithm SHA256).Hash
            $dstHash = (Get-FileHash $dll -Algorithm SHA256).Hash
            if ($srcHash -eq $dstHash) { $needCopy = $false }
        }
        if ($needCopy) { Copy-Item $srcDLL $dll -Force }
    }
    if (-not (Test-Path $dll)) { throw "找不到 SDL3.dll: $dll" }
    & $Go run ./tests/constitution -vis $vis -sdl $dll
    if ($LASTEXITCODE -ne 0) { throw "宪法测试失败（exit=$LASTEXITCODE）" }
} elseif ($SkipConstitution) {
    Write-Host '== 宪法测试：已跳过（-SkipConstitution） =='
} else {
    Write-Host '== 宪法测试：跳过（非 Windows 平台） =='
}

Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
Write-Host 'check 通过'
