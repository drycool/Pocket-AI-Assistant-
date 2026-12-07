#!/usr/bin/env bash
# check-ps1.sh — синтаксическая проверка PowerShell-скриптов пакета relief.
#
# Зачем: PowerShell на хосте (pi5) нет, поэтому ошибка вида
#   Log ("$Name: значение")   # → «Variable reference is not valid. ':' ...»
# обнаруживается только на машине клиента, уже во время запуска. Парсер
# запускается в контейнере mcr.microsoft.com/powershell, разбор не зависит
# от того, где скрипт будет исполняться.
#
#   ./scripts/check-ps1.sh
#
# Выход 0 — все .ps1 разбираются; 1 — есть ошибки разбора (печатаются с номерами строк).
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
shopt -s nullglob
files=("$ROOT"/relief/*.ps1)
shopt -u nullglob

if [[ ${#files[@]} -eq 0 ]]; then
    echo "[ERROR] в $ROOT/relief нет .ps1" >&2
    exit 1
fi

docker run --rm -v "$ROOT/relief":/w:ro mcr.microsoft.com/powershell:latest pwsh -NoProfile -Command '
$bad = 0
foreach ($f in Get-ChildItem /w/*.ps1 | Sort-Object Name) {
    $err = $null
    [void][System.Management.Automation.Language.Parser]::ParseFile($f.FullName, [ref]$null, [ref]$err)
    if ($err) {
        $bad++
        $err | ForEach-Object { "{0} СТРОКА {1}: {2}" -f $f.Name, $_.Extent.StartLineNumber, $_.Message }
    } else {
        "{0}: OK" -f $f.Name
    }
}
if ($bad -gt 0) { "ошибок разбора: $bad"; exit 1 } else { "все скрипты разбираются" }
'
rc=$?
exit $rc
