#!/usr/bin/env bash
# check-encoding.sh — страж кодировки и переводов строк комплекта.
#
#   bash scripts/check-encoding.sh FieldKit bin scripts
#
# Зачем: bat/ps1 пишутся генераторами и ручными правками, и одна неверная
# escape-последовательность (\f, \v, \b) оставляет в файле управляющий символ.
# cmd.exe такой файл «как бы» читает, но путь в кавычках молча превращается в
# другой (дефект 2b63d4b: "FastAgent\fastagent.exe" → 0x0C), и лаунчер ищет
# несуществующий файл. Ошибка видна только на гостевой Windows, поэтому проверка
# стоит в сборке комплекта и в синхронизации флешки.
#
# Второй класс дефектов (08.12.2026) — переводы строк и BOM. cmd.exe ищет метку
# `goto` по байтовому смещению, считая конец строки за два байта (CRLF); на файле
# с LF-переводами строк смещение съезжает после первой метки, и вместо строк
# батника выполняются их обрывки («'to' is not recognized…», «'BAT" goto
# CHECK_RUN' is not recognized…»). Меню Control Center при этом не появляется.
# Поэтому здесь же закреплены правила:
#   *.bat, *.cmd — CRLF, без BOM (внутри `chcp 65001`, файл в UTF-8)
#   *.ps1        — CRLF, с BOM (иначе PowerShell 5.1 читает UTF-8 как ANSI)
#   *.sh         — LF, без BOM
# Исправить автоматически: bash scripts/fix-eol.sh <каталог|файл>.
#
# Разрешены только \t (09), \n (0A), \r (0D). Бинарники не проверяются.
# Выход 0 — чисто; 1 — найдена проблема (печатает файл, что именно, строка).
set -euo pipefail

[[ $# -gt 0 ]] || { echo "Использование: $0 <каталог> [...]" >&2; exit 1; }

python3 - "$@" <<'PY'
import os, re, sys

EXTS = (".bat", ".cmd", ".ps1", ".txt", ".md", ".json", ".sh")
ALLOWED = (9, 10, 13)
BOM = b"\xef\xbb\xbf"
SKIP_DIRS = {".git", "__pycache__", "node_modules", ".venv"}

bad, total = [], 0


def targets(t):
    if os.path.isfile(t):
        return [t]
    out = []
    for root, dirs, files in os.walk(t):
        dirs[:] = [d for d in dirs if d not in SKIP_DIRS]
        out += [os.path.join(root, f) for f in files]
    return out


for target in sys.argv[1:]:
    for p in targets(target):
        low = p.lower()
        if not low.endswith(EXTS):
            continue
        total += 1
        data = open(p, "rb").read()

        # 1. управляющие символы (\f, \v, \b и прочее, что ломает путь в кавычках)
        for i, ch in enumerate(data):
            if ch < 32 and ch not in ALLOWED:
                bad.append(f"{p}: 0x{ch:02x} в строке {data[:i].count(10) + 1}")
                break

        # 2. BOM
        has_bom = data.startswith(BOM)
        if low.endswith((".bat", ".cmd")) and has_bom:
            bad.append(f"{p}: BOM в начале .bat/.cmd — cmd.exe не выполнит первую строку")
        if low.endswith(".ps1") and not has_bom:
            bad.append(f"{p}: нет BOM у .ps1 — PowerShell 5.1 прочтёт русский текст как ANSI")
        if low.endswith(".sh") and has_bom:
            bad.append(f"{p}: BOM у .sh — bash не выполнит первую строку")

        # 3. переводы строк
        crlf = data.count(b"\r\n")
        cr = data.count(b"\r")
        lf = data.count(b"\n")
        if low.endswith((".bat", ".cmd", ".ps1")):
            if lf != crlf or cr != crlf:
                ext = low[low.rindex("."):]
                line, kind = 1, "LF"
                for i in range(len(data)):
                    if data[i] == 10 and (i == 0 or data[i - 1] != 13):
                        line, kind = data[:i].count(10) + 1, "LF"
                        break
                    if data[i] == 13 and (i + 1 >= len(data) or data[i + 1] != 10):
                        line, kind = data[:i].count(10) + 1, "CR без LF"
                        break
                bad.append(f"{p}: LF-переводы строк в {ext} (CRLF {crlf}, LF {lf}, CR {cr}),"
                           f" первая проблема — {kind}, строка {line}; с неё cmd.exe съедет на байт."
                           f" Исправить: bash scripts/fix-eol.sh")
        elif low.endswith(".sh") and cr:
            bad.append(f"{p}: CR в .sh ({cr}) — скрипт не запустится под bash")

        # 4. путь «каталогом выше» без завершающего "\" (дефект 08.12.2026).
        #    set "USB_DRIVE=%~dp0.." + "%USB_DRIVE%fastagent.exe" даёт
        #    "...\bin\..fastagent.exe" — это ИМЯ файла из точек, а не файл в
        #    родительском каталоге. Так молча падал пункт [8] меню:
        #    «Не найден fastagent.exe ни в корне флешки…». Переменная, равная
        #    "...\..", законна, только если её используют как "%VAR%\имя".
        if low.endswith((".bat", ".cmd")):
            text = data.decode("utf-8", "replace")
            for m in re.finditer(r'(?im)^[ \t]*set[ \t]+"([A-Za-z_][A-Za-z0-9_]*)=([^"\r\n]*)"', text):
                name, value = m.group(1), m.group(2).strip()
                if not value.endswith(".."):
                    continue
                for use in re.finditer(r"%(" + re.escape(name) + r")%([^\s])", text):
                    if use.group(2) not in '\\"/%&':
                        line = text[:use.start()].count("\n") + 1
                        bad.append(f"{p}: строка {line}: {name}={value} без завершающего «\\», "
                                   f"а используется как «%{name}%{use.group(2)}…» — склеится в "
                                   f"«..{use.group(2)}…». Добавьте «\\» в конец значения "
                                   f"(или напишите «%{name}%\\…» при использовании)")
                        break

for msg in bad:
    print(f"[ERROR] {msg}")
if bad:
    print("[ERROR] кодировка/переводы строк: найдено проблем — исправить перед сборкой/синхронизацией.")
    sys.exit(1)
print(f"[+] кодировка: {total} текстовых файл(ов) — управляющих символов, BOM и переводов строк в норме")
PY
