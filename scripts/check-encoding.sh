#!/usr/bin/env bash
# check-encoding.sh — страж кодировки комплекта.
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
# Разрешены только \t (09), \n (0A), \r (0D). Бинарники не проверяются.
# Выход 0 — чисто; 1 — найден управляющий символ (печатает файл, байт, строку).
set -euo pipefail

[[ $# -gt 0 ]] || { echo "Использование: $0 <каталог> [...]" >&2; exit 1; }

python3 - "$@" <<'PY'
import os, sys

EXTS = (".bat", ".ps1", ".txt", ".md", ".json", ".sh")
ALLOWED = (9, 10, 13)

bad, total = [], 0
for target in sys.argv[1:]:
    paths = [target] if os.path.isfile(target) else []
    if not paths:
        for root, _dirs, files in os.walk(target):
            paths += [os.path.join(root, f) for f in files]
    for p in paths:
        if not p.lower().endswith(EXTS):
            continue
        total += 1
        data = open(p, "rb").read()
        for i, ch in enumerate(data):
            if ch < 32 and ch not in ALLOWED:
                line = data[:i].count(b"\n") + 1
                bad.append(f"{p}: 0x{ch:02x} в строке {line}")
                break

for msg in bad:
    print(f"[ERROR] {msg}")
if bad:
    print("[ERROR] управляющие символы в текстовых файлах — исправить байт перед сборкой/синхронизацией.")
    sys.exit(1)
print(f"[+] кодировка: {total} текстовых файл(ов), управляющих символов нет")
PY
