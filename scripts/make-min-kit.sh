#!/usr/bin/env bash
# Минимальный комплект по пункту [8] для AnyDesk: ОДИН файл для клиента.
#
# Клиент получает fastagent-link.exe, запускает двойным щелчком и читает с
# экрана 6 символов. Всё остальное — на стороне оператора: модель, ключи,
# сценарии, память Jev, меню, брокер. На госте нет ни конфига, ни ключа.
#
#   bash scripts/make-min-kit.sh            пересобрать exe и собрать комплект
#   bash scripts/make-min-kit.sh --no-build взять уже собранный FastAgent/fastagent.exe
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$ROOT/dist/min-kit"
SRC="$ROOT/FastAgent/fastagent.exe"
NAME="fastagent-link.exe"

if [[ "${1:-}" != "--no-build" ]]; then
  bash "$ROOT/scripts/build-fast-agent.sh" fast
fi

if [[ ! -f "$SRC" ]]; then
  echo "[ERROR] нет $SRC — соберите: bash scripts/build-fast-agent.sh fast" >&2
  exit 1
fi
if [[ "$(head -c 2 "$SRC")" != "MZ" ]]; then
  echo "[ERROR] $SRC — не PE: клиенту нужен Windows-бинарник, а не Linux ELF" >&2
  exit 1
fi

mkdir -p "$OUT"
cp -f "$SRC" "$OUT/$NAME"
chmod 0644 "$OUT/$NAME"
( cd "$OUT" && sha256sum "$NAME" > SHA256SUMS )

size="$(stat -c%s "$OUT/$NAME")"
sum="$(cut -d' ' -f1 "$OUT/SHA256SUMS")"
echo
echo "[OK] минимальный комплект: $OUT/$NAME"
echo "     размер: $size Б · sha256: $sum"
echo
echo "Передача клиенту (AnyDesk):"
echo "  1) перетащите в окно клиента ОДИН файл $NAME;"
echo "  2) клиент дважды щёлкает его (SmartScreen: «Подробнее → Выполнить»);"
echo "  3) на экране клиента появляется «КОД ДЛЯ ОПЕРАТОРА: XXXXXX»."
echo
echo "Оператор (на pi5):"
echo "  ./remote.sh                  — сам найдёт ждущего гостя и войдёт;"
echo "  ./remote.sh attach <код>     — если ждущих несколько;"
echo "  в меню: 7 — чат с агентом (workspace — гостевой ПК), 2 — диагностика, 4 — отчёт."
echo
echo "[i] Живой Windows-прогон этого комплекта — за следующим гостем: сборка и тесты"
echo "    проверяют двоичный файл, но не SmartScreen и не поведение окна на чужой машине."
