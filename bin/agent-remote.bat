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

rem Корень комплекта = bin\.. . Завершающий "\" обязателен: без него
rem "%USB_DRIVE%fastagent.exe" склеивается в "...\bin\..fastagent.exe"
rem (имя файла из точек, а не «каталогом выше») — файла нет, и пункт [8]
rem меню падал «Не найден fastagent.exe». Дефект 08.12.2026; тот же класс,
rem что и раскладка корня в agent-fast.bat (0aa7ba6).
set "USB_DRIVE=%~dp0..\"
rem Три раскладки, в которых bat оказывается на гостевом ПК:
rem   1) комплект в корне носителя:  <корень>\fastagent.exe
rem   2) репозиторий / флешка:       <корень>\FastAgent\fastagent.exe
rem   3) гость положил exe рядом с этим bat (см. шапку выше)
set "EXE=%USB_DRIVE%fastagent.exe"
if not exist "%EXE%" set "EXE=%USB_DRIVE%FastAgent\fastagent.exe"
if not exist "%EXE%" set "EXE=%~dp0fastagent.exe"
if not exist "%EXE%" (
    echo [ERROR] Не найден fastagent.exe. Искал:
    echo         %USB_DRIVE%fastagent.exe
    echo         %USB_DRIVE%FastAgent\fastagent.exe
    echo         %~dp0fastagent.exe
    echo         Положите fastagent.exe в корень комплекта, в FastAgent\ или рядом с этим bat.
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
