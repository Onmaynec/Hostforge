@echo off
setlocal EnableExtensions DisableDelayedExpansion
chcp 65001 >nul
set "RC=0"
set "WAIT_FOR_KEY=1"
if /i "%~1"=="--no-pause" set "WAIT_FOR_KEY="
pushd "%~dp0" >nul 2>&1
if errorlevel 1 goto bad_directory
if not exist "hostforge.exe" goto missing_exe
if exist "hostforge.exe\" goto missing_exe
if not exist "web\index.html" goto missing_web
".\hostforge.exe"
set "RC=%errorlevel%"
if not "%RC%"=="0" echo Hostforge завершился с кодом %RC%.
goto leave

:missing_exe
echo Ошибка: рядом с START_WINDOWS.bat отсутствует hostforge.exe.
echo Скачайте готовый архив hostforge-v*-windows-x64.zip:
echo https://github.com/Onmaynec/Hostforge/releases/latest
echo Распакуйте архив полностью. Архив Source code не содержит EXE.
if exist "go.mod" echo Для сборки исходников при наличии Go: go build -o hostforge.exe .
set "RC=2"
goto leave

:missing_web
echo Ошибка: отсутствует web\index.html. Распакуйте весь архив в одну папку.
set "RC=3"
goto leave

:bad_directory
echo Ошибка: не удалось открыть папку запуска. Распакуйте архив на локальный диск.
set "RC=4"
goto finish

:leave
popd
:finish
if defined WAIT_FOR_KEY (
    echo.
    echo Нажмите любую клавишу, чтобы закрыть окно.
    pause >nul
)
exit /b %RC%
