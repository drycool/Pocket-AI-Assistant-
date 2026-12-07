@echo off
rem ============================================================
rem  doctor.bat - полевая проверка комплекта ДО запуска агента.
rem
rem  Один запуск, 2-5 секунд: скорость флешки, доступность
rem  провайдеров, ограничения гостевой системы, целостность по
rem  SHA256SUMS, локаль и кодировка консоли.
rem
rem  Запуск: doctor.bat   (из bin\ репозитория или FieldKit\bin\)
rem  Код возврата: 0 - можно работать, 1 - есть критичное, 2 - нет скрипта.
rem ============================================================
setlocal
chcp 65001 >nul 2>&1

set "ROOT=%~dp0.."
set "PS1=%ROOT%\scripts\doctor.ps1"
if not exist "%PS1%" set "PS1=%~dp0scripts\doctor.ps1"
if not exist "%PS1%" (
    echo [ERROR] doctor.ps1 не найден: ожидался scripts\doctor.ps1
    echo         Запускайте doctor.bat из каталога bin\ комплекта.
    exit /b 2
)

where powershell.exe >nul 2>&1
if errorlevel 1 (
    echo [!] powershell.exe не найден - доктор работает на PowerShell.
    echo     Windows 7: установите Windows Management Framework 3.0 или новее.
    exit /b 1
)

powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%PS1%" -Root "%ROOT%"
set "RC=%ERRORLEVEL%"

rem Если политика запрещает запуск скриптов, PowerShell вернёт ошибку
rem ExecutionPolicy до выполнения doctor.ps1 - подскажем обход.
if "%RC%"=="1" (
    echo.
    echo [i] Если выше было сообщение о ExecutionPolicy - запустите вручную:
    echo     powershell -NoProfile -ExecutionPolicy Bypass -File "%PS1%"
)
exit /b %RC%
