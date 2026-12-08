@echo off
chcp 65001 >nul
setlocal

rem ============================================================
rem  FastAgent - удалённая диагностика (запуск на ГОСТЕВОМ ПК)
rem
rem  Гость открывает сессию САМ и показывает код на экране.
rem  Ни ссылки, ни переименования файла переносить не надо:
rem  достаточно этого bat и fastagent.exe рядом с ним.
rem
rem  Оператор (pi5):
rem     fastagent -remote list      выбрать ждущего гостя из списка
rem     fastagent -remote <код>     подключиться по коду с экрана
rem ============================================================

set "USB_DRIVE=%~dp0.."
set "EXE=%USB_DRIVE%fastagent.exe"
if not exist "%EXE%" set "EXE=%USB_DRIVE%FastAgent\fastagent.exe"
if not exist "%EXE%" (
    echo [ERROR] Не найден fastagent.exe ни в корне флешки, ни в FastAgent\fastagent.exe
    pause
    exit /b 1
)

echo ---------------------------------------------------
echo [*] Удалённая диагностика.
echo     Сейчас откроется сессия, на экране появится
echo     КОД из 6 символов - продиктуйте его оператору,
echo     и он подключится к этому компьютеру.
echo     Это окно не закрывайте до конца сеанса.
echo ---------------------------------------------------
echo.

"%EXE%" -link

echo.
echo [OK] Сеанс завершён. Окно можно закрыть.
pause
exit /b 0
