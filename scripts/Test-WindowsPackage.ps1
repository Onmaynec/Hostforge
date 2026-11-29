param(
    [Parameter(Mandatory)][string]$Archive
)

$ErrorActionPreference = 'Stop'
$archivePath = (Resolve-Path -LiteralPath $Archive).Path
$root = Join-Path ([System.IO.Path]::GetTempPath()) ("hostforge-smoke-" + [guid]::NewGuid().ToString('N'))
$package = Join-Path $root 'Проверка Hostforge'
$outside = Join-Path $root 'Другая папка'
$missing = Join-Path $root 'Без EXE'
$missingWeb = Join-Path $root 'Без интерфейса'
New-Item -ItemType Directory -Path $root | Out-Null
New-Item -ItemType Directory -Path $package,$outside,$missing,$missingWeb | Out-Null

function Start-Launcher([string]$Directory, [string]$Name) {
    $launcher = Join-Path $Directory 'START_WINDOWS.bat'
    $arguments = '/d /s /c ""{0}" --no-pause"' -f $launcher
    Start-Process -FilePath (Join-Path $env:SystemRoot 'System32\cmd.exe') -ArgumentList $arguments -WorkingDirectory $outside -RedirectStandardOutput (Join-Path $root "$Name.out") -RedirectStandardError (Join-Path $root "$Name.err") -PassThru -WindowStyle Hidden
}

function Stop-Launcher($Process) {
    if ($null -ne $Process -and -not $Process.HasExited) {
        & taskkill.exe /PID $Process.Id /T /F | Out-Null
        if (-not $Process.WaitForExit(10000)) { throw 'Не удалось завершить тестовый процесс' }
    }
}

function Test-LauncherError([string]$Directory, [string]$Name, [int]$Code) {
    Copy-Item -LiteralPath (Join-Path $package 'START_WINDOWS.bat') -Destination $Directory
    $p = Start-Launcher $Directory $Name
    try {
        if (-not $p.WaitForExit(10000)) { throw "BAT не завершился при ошибке: $Name" }
        if ($p.ExitCode -ne $Code) {
            Get-Content -LiteralPath (Join-Path $root "$Name.out") -Encoding utf8
            throw "Неверный код завершения: $($p.ExitCode), ожидался $Code"
        }
    } finally {
        Stop-Launcher $p
        $p.Dispose()
    }
}

$p = $null
try {
    Expand-Archive -LiteralPath $archivePath -DestinationPath $package
    foreach ($file in @('hostforge.exe','START_WINDOWS.bat','web/index.html','VERSION','README.md','LICENSE','LICENSE.ru.md','SECURITY.md','CONTRIBUTING.md','CHANGELOG.md','docs/ROADMAP.md')) {
        if (-not (Test-Path -LiteralPath (Join-Path $package $file) -PathType Leaf)) {
            throw "В дистрибутиве отсутствует $file"
        }
    }
    $sumFile = Join-Path (Split-Path $archivePath -Parent) 'SHA256SUMS.txt'
    if (-not (Test-Path -LiteralPath $sumFile -PathType Leaf)) { throw 'Файл контрольных сумм отсутствует' }
    $expected = (Get-Content -LiteralPath $sumFile -Raw).Trim().Split(' ', [System.StringSplitOptions]::RemoveEmptyEntries)[0]
    $actual = (Get-FileHash -LiteralPath $archivePath -Algorithm SHA256).Hash
    if ($expected -ne $actual) { throw 'Контрольная сумма архива не совпадает' }
    Test-LauncherError $missing 'missing-exe' 2
    Copy-Item -LiteralPath (Join-Path $package 'hostforge.exe') -Destination $missingWeb
    Test-LauncherError $missingWeb 'missing-web' 3
    $p = Start-Launcher $package 'launch'
    $ready = $false
    for ($i = 0; $i -lt 40; $i++) {
        if ($p.HasExited) { throw "BAT завершился до запуска панели: $($p.ExitCode)" }
        try {
            $response = Invoke-WebRequest -Uri 'http://127.0.0.1:8788/' -TimeoutSec 2 -UseBasicParsing
            if ($response.StatusCode -eq 200 -and $response.Content -match 'HOSTFORGE' -and $response.Content -notmatch 'TOKEN_PLACEHOLDER') {
                $ready = $true
                break
            }
        } catch {}
        Start-Sleep -Milliseconds 500
    }
    if (-not $ready) { throw 'Панель не ответила на HTTP-запрос' }
    if ($p.HasExited) { throw 'Процесс завершился после первого ответа' }
    if (-not (Test-Path -LiteralPath (Join-Path $package 'data') -PathType Container)) { throw 'Папка данных не создана рядом с EXE' }
    if (Test-Path -LiteralPath (Join-Path $outside 'data')) { throw 'Папка данных создана в неверном каталоге' }
    Write-Host 'Запуск распакованного ZIP через BAT, HTTP-панель, SHA-256 и диагностика отсутствующих файлов: успешно.'
} catch {
    foreach ($name in @('missing-exe','missing-web','launch')) {
        foreach ($suffix in @('out','err')) {
            $file = Join-Path $root "$name.$suffix"
            if (Test-Path -LiteralPath $file) { Get-Content -LiteralPath $file -Encoding utf8 }
        }
    }
    throw
} finally {
    Stop-Launcher $p
    if ($null -ne $p) { $p.Dispose() }
    Remove-Item -LiteralPath $root -Recurse -Force
}
