# VIS 构建脚本：编译 cmd/vis 并把随包 SDL3.dll 复制到 bin/。
#
# 用法：
#   cd <仓库根>
#   powershell -ExecutionPolicy Bypass -File scripts\build.ps1
#   （装了 PowerShell 7 的话也可用 pwsh scripts\build.ps1）
#
# 约定：
#   - 只产出 bin\vis.exe 与 bin\SDL3.dll；bin\ 不入库（.gitignore）；
#   - CGO_ENABLED=0（宪法 C1）；不依赖 C 编译器；
#   - SDL3.dll 来自 vis-probes\third_party\SDL3（官方 3.4.18，已随探针验证）。
param(
    [switch]$NoDLL
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$env:CGO_ENABLED = '0'
$go = 'C:\Program Files\Go\bin\go.exe'
if (-not (Test-Path $go)) { $go = 'go' }

New-Item -ItemType Directory -Path (Join-Path $root 'bin') -Force | Out-Null

& $go build -trimpath -ldflags '-s -w' -o (Join-Path $root 'bin\vis.exe') ./cmd/vis
if ($LASTEXITCODE -ne 0) { throw "go build 失败（exit=$LASTEXITCODE）" }

if (-not $NoDLL) {
    $dll = Join-Path $root 'third_party\SDL3\SDL3.dll'
    if (-not (Test-Path $dll)) { throw "找不到 SDL3.dll: $dll" }
    Copy-Item $dll (Join-Path $root 'bin\SDL3.dll') -Force
}

Write-Host "构建完成: $root\bin\vis.exe"
