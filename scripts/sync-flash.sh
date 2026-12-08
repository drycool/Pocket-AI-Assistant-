#!/usr/bin/env bash
# Синхронизация готового FieldKit на флешку admin-stick одной командой.
#
#   bash scripts/sync-flash.sh            найти смонтированную флешку и обновить
#   bash scripts/sync-flash.sh /media/dry/HBCD_PE_X64   явно указать точку монтирования
#
# Что делает: пересобирает комплект (make-fieldkit.sh если нужно), кладёт в корень
# флешки бинарники/сценарии/документы, обновляет bin/ (все лаунчеры, включая
# doctor.bat и check-ollama.bat), scripts/*.ps1 и копию FastAgent/ (запасной путь
# запуска), затем сверяет SHA256SUMS на флешке.
# Секрет и Data/config.fast.json на флешке не трогаются.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
M="${1:-}"

die() { echo "[ERROR] $*" >&2; exit 1; }

if [[ -z "$M" ]]; then
  # комплект может лежать в корне флешки или в подкаталоге (admin-stick/):
  # сначала проверяем корень точки монтирования, затем каталоги на уровень ниже.
  for c in /media/"$USER"/* /run/media/"$USER"/* /media/*; do
    [[ -d "$c/scenarios" && -d "$c/Data" ]] && { M="$c"; break; }
    for s in "$c"/*/; do
      [[ -d "$s/scenarios" && -d "$s/Data" ]] && { M="${s%/}"; break; }
    done
    [[ -n "$M" ]] && break
  done
fi
[[ -n "$M" ]] || die "флешка не найдена. Подключите её и повторите (или укажите путь)."
[[ -d "$M/Data" ]] || die "$M не похожа на флешку admin-stick (нет Data/)"

echo "[*] комплект: $ROOT/FieldKit → $M"
bash "$ROOT/scripts/make-fieldkit.sh" >/dev/null
K="$ROOT/FieldKit"

# --- корень флешки: бинарники, сценарии, документы, тесты ---
rsync -a --delete "$K/scenarios/" "$M/scenarios/"
rsync -a --delete "$K/tests/" "$M/tests/"
rsync -a --delete "$K/anydesk/" "$M/anydesk/"
rsync -a "$K"/fastagent.exe "$K"/fastagent-linux-* "$K"/config.fast.example.json \
         "$K"/*.md "$K"/RUN-*.txt "$K"/README-FIRST.txt "$K"/START.bat "$K"/SHA256SUMS.txt "$M/"
rsync -a "$K/scripts/field-test-fastagent.bat" "$M/scripts/"

# --- лаунчеры и их ps1-движки (этап 12: doctor, проверка Qwen4 через pi5) ---
bash "$ROOT/scripts/check-encoding.sh" "$ROOT/bin" "$ROOT/scripts/doctor.ps1" \
     "$ROOT/scripts/check-ollama.ps1" "$ROOT/scripts/field-test-fastagent.bat"
rsync -a --exclude='*.bak-*' "$ROOT/bin/" "$M/bin/"
rsync -a "$ROOT/scripts/doctor.ps1" "$ROOT/scripts/check-ollama.ps1" "$M/scripts/"

# --- переводы строк на самой флешке: vfat копирует байты как есть, проверяем
#     то, что реально увидит гостевая Windows (дефект 08.12.2026: LF в START.bat
#     превращал меню в поток «is not recognized…»). ---
bash "$ROOT/scripts/check-encoding.sh" "$M/START.bat" "$M/bin" "$M/scripts" \
  || die "на флешке файлы с неверными переводами строк — запустить: bash scripts/fix-eol.sh \"$M\""

# --- запасной путь: копия FastAgent/ ---
rsync -a "$ROOT/FastAgent/fastagent.exe" "$M/FastAgent/" 2>/dev/null || true
rsync -a "$ROOT/FastAgent/fastagent" "$ROOT/FastAgent/fastagent-linux-amd64" "$M/FastAgent/" 2>/dev/null || true
[[ -d "$ROOT/scenarios" ]] && rsync -a --delete "$ROOT/scenarios/" "$M/FastAgent/scenarios/"

sync

# --- сверка: каждая строка SHA256SUMS должна сойтись на флешке ---
echo "[*] проверка контрольных сумм на флешке"
bad=0
while read -r sum name; do
  [[ -f "$M/$name" ]] || { echo "  НЕТ: $name"; bad=$((bad+1)); continue; }
  got="$(sha256sum "$M/$name" | cut -d' ' -f1)"
  [[ "$got" == "$sum" ]] || { echo "  РАСХОЖДЕНИЕ: $name"; bad=$((bad+1)); }
done < "$K/SHA256SUMS.txt"
[[ "$bad" == 0 ]] || die "проверка не прошла: $bad проблем — флешку НЕ отключать, разобраться"

echo "[OK] флешка обновлена и сверена: $M"
echo "     снять безопасно: udisksctl unmount -b /dev/sdX1"
