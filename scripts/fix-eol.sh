#!/usr/bin/env bash
# fix-eol.sh — привести переводы строк и BOM к тому, что ждёт гостевая Windows.
#
#   bash scripts/fix-eol.sh <каталог|файл> [...]
#
# Зачем (дефект 08.12.2026): START.bat, bin/doctor.bat, bin/check-ollama.bat,
# bin/agent-fast.bat и scripts/*.ps1 были перезаписаны на Linux и получили
# LF-переводы строк. cmd.exe ищет метку `goto` по смещению в байтах, считая
# конец строки за два байта (CRLF). На LF-файле смещение «съезжает» после
# первой же метки, и вместо строк батника выполняются их обрывки:
#   'to' is not recognized as an internal or external command,
#   'BAT" goto CHECK_RUN' is not recognized ...
# Меню Control Center при этом не печатается, а гость видит поток ошибок.
# Второй дефект — .ps1 без BOM: Windows PowerShell 5.1 читает такой файл как
# ANSI (cp1251), и русский текст в отчёте доктора превращается в мусор.
#
# Правила (их же проверяет check-encoding.sh):
#   *.bat, *.cmd  — CRLF, UTF-8 без BOM (внутри `chcp 65001`)
#   *.ps1         — CRLF, UTF-8 с BOM
#   *.sh          — LF, без BOM
# Остальные файлы не трогаются. Скрипт идемпотентен: повторный запуск ничего
# не меняет и печатает «исправлено: 0».
set -euo pipefail

[[ $# -gt 0 ]] || { echo "Использование: $0 <каталог|файл> [...]" >&2; exit 1; }

python3 - "$@" <<'PY'
import os, sys

BOM = b"\xef\xbb\xbf"
SKIP_DIRS = {".git", "__pycache__", "node_modules", ".venv"}
CRLF_EXT = (".bat", ".cmd")
PS1_EXT = (".ps1",)
SH_EXT = (".sh",)

changed, seen = [], 0


def targets(t):
    if os.path.isfile(t):
        return [t]
    out = []
    for root, dirs, files in os.walk(t):
        dirs[:] = [d for d in dirs if d not in SKIP_DIRS]
        out += [os.path.join(root, f) for f in files]
    return out


for t in sys.argv[1:]:
    for p in targets(t):
        low = p.lower()
        if low.endswith(CRLF_EXT):
            want_crlf, want_bom = True, False
        elif low.endswith(PS1_EXT):
            want_crlf, want_bom = True, True
        elif low.endswith(SH_EXT):
            want_crlf, want_bom = False, False
        else:
            continue
        data = open(p, "rb").read()
        seen += 1
        new = data[3:] if data.startswith(BOM) else data
        new = new.replace(b"\r\n", b"\n").replace(b"\r", b"\n")
        new = new.replace(b"\n", b"\r\n") if want_crlf else new
        if want_bom:
            new = BOM + new
        if new != data:
            open(p, "wb").write(new)
            why = []
            if (data.startswith(BOM) != want_bom):
                why.append("BOM " + ("+" if want_bom else "-"))
            if (b"\r\n" in data) != want_crlf or data.count(b"\r") != (data.count(b"\r\n") if want_crlf else 0):
                why.append("CRLF" if want_crlf else "LF")
            changed.append(f"{p}  ({', '.join(why) or 'переводы строк'})")

for p in changed:
    print(f"[~] исправлено: {p}")
print(f"[+] переводы строк: проверено {seen} файл(ов), исправлено {len(changed)}")
PY
