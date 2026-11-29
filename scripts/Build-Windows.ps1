param(
    [string]$OutputDirectory = (Join-Path $PSScriptRoot '../dist')
)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
New-Item -ItemType Directory -Path $OutputDirectory -Force | Out-Null
$out = (Resolve-Path $OutputDirectory).Path
$version = (Get-Content -LiteralPath (Join-Path $repo 'VERSION') -Raw).Trim()
if ($version -notmatch '^v[0-9]+\.[0-9]+\.[0-9]+$') { throw "Недопустимая версия: $version" }
$stage = Join-Path ([System.IO.Path]::GetTempPath()) ("hostforge-package-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $stage | Out-Null
Push-Location $repo
try {
    $target = @(go env GOOS GOARCH)
    if ($LASTEXITCODE -ne 0 -or $target.Count -ne 2 -or $target[0] -ne 'windows' -or $target[1] -ne 'amd64') {
        throw 'Для сборки Windows x64 требуется целевая платформа windows/amd64'
    }
    $exe = Join-Path $stage 'hostforge.exe'
    go build -trimpath -ldflags="-s -w" -o $exe .
    if ($LASTEXITCODE -ne 0 -or -not (Test-Path -LiteralPath $exe -PathType Leaf)) {
        throw 'Не удалось собрать hostforge.exe'
    }
    if ((Get-Item -LiteralPath $exe).Length -lt 1024) { throw 'Исполняемый файл повреждён' }
    Copy-Item -LiteralPath 'web','docs' -Destination $stage -Recurse
    Copy-Item -LiteralPath 'START_WINDOWS.bat','README.md','LICENSE','LICENSE.ru.md','SECURITY.md','CONTRIBUTING.md','VERSION','CHANGELOG.md' -Destination $stage
    $archive = Join-Path $out "hostforge-$version-windows-x64.zip"
    Compress-Archive -Path (Join-Path $stage '*') -DestinationPath $archive -Force
    $hash = (Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash.ToLowerInvariant()
    "$hash  $(Split-Path $archive -Leaf)" | Set-Content -Encoding ascii (Join-Path $out 'SHA256SUMS.txt')
    Write-Host "Дистрибутив: $archive"
} finally {
    Pop-Location
    Remove-Item -LiteralPath $stage -Recurse -Force
}
