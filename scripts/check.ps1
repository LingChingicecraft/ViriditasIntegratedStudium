# VIS 检查脚本：vet + 交叉编译握手（F2 的最小版）。
#
# 用法：
#   cd <仓库根>
#   powershell -ExecutionPolicy Bypass -File scripts\check.ps1
#   （装了 PowerShell 7 的话也可用 pwsh scripts\check.ps1）
#
# 检查项：
#   1. go vet ./...（当前平台）；
#   2. GOOS=linux/amd64、linux/arm64、darwin/amd64、darwin/arm64 的
#      CGO_ENABLED=0 构建（只产出到临时目录，不落仓库）；
#   3. 构建 cmd/vis 时依赖图里不得出现 Win32 专用包（非 Windows 目标）。
#
# 注：完整的 F2 探针（含冷缓存计时）仍在 vis-probes/p17_crossbuild，
# 这里只做“每次提交都能跑”的快速版本。
param(
    [string]$Go = 'C:\Program Files\Go\bin\go.exe'
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

if (-not (Test-Path $Go)) { $Go = 'go' }
$env:CGO_ENABLED = '0'

Write-Host '== go vet ./... =='
& $Go vet ./...
if ($LASTEXITCODE -ne 0) { throw "go vet 失败（exit=$LASTEXITCODE）" }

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

Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
Write-Host 'check 通过'
