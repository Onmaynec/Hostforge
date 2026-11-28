@echo off
chcp 65001 >nul
cd /d "%~dp0"
hostforge.exe
echo.
echo Нажмите любую клавишу, чтобы закрыть окно.
pause >nul
