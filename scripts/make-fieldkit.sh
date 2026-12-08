#!/usr/bin/env bash
# Сборка комплекта FieldKit/ на флешке: бинарники, образец конфига, документация,
# тесты и контрольные суммы. Ключи НЕ копируются — только config.fast.example.json.
#
# Использование:
#   bash scripts/make-fieldkit.sh
#
# Комплект пересобирается поверх FieldKit/ (существующие файлы заменяются).
# Бинарники должны быть собраны заранее:
#   bash scripts/build-fast-agent.sh fast
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
FA="$ROOT/FastAgent"
KIT="$ROOT/FieldKit"
STAMP="$(date +%Y-%m-%d_%H-%M)"

if [[ ! -f "$FA/fastagent.exe" ]]; then
  echo "[ERROR] Нет $FA/fastagent.exe — сначала: bash scripts/build-fast-agent.sh fast" >&2
  exit 1
fi
if [[ ! -f "$FA/fastagent" ]]; then
  echo "[!] Нет $FA/fastagent (linux/arm64) — комплект будет только для Windows." >&2
fi

echo "[*] Комплект: $KIT (сборка $STAMP)"
mkdir -p "$KIT/tests" "$KIT/scripts"

# --- переводы строк и BOM: Windows-файлы обязаны быть CRLF (дефект 08.12.2026) ---
# START.bat и лаунчеры, перезаписанные на Linux, получали LF; cmd.exe на LF-файле
# съезжает по смещению после первой метки goto и выполняет обрывки строк
# («'to' is not recognized…»). Нормализация идёт до копирования, чтобы контрольные
# суммы считались уже с CRLF-версий; fix-eol идемпотентен.
shopt -s nullglob
bash "$ROOT/scripts/fix-eol.sh" "$ROOT"/*.bat "$ROOT/bin" "$ROOT/scripts"
shopt -u nullglob

# --- бинарники ---
cp -f "$FA/fastagent.exe" "$KIT/fastagent.exe"
[[ -f "$FA/fastagent" ]] && cp -f "$FA/fastagent" "$KIT/fastagent-linux-arm64"
[[ -f "$FA/fastagent-linux-amd64" ]] && cp -f "$FA/fastagent-linux-amd64" "$KIT/fastagent-linux-amd64"
echo "[+] fastagent.exe + fastagent-linux-arm64 + fastagent-linux-amd64"

# --- минимальный комплект для AnyDesk (пункт [8], см. MIN-KIT.md) ---
# Тот же бинарник под именем, которое само включает режим гостя: клиенту уходит
# ОДИН файл, оператору — только он и нужен для сессии «только удалённо».
mkdir -p "$KIT/anydesk"
cp -f "$FA/fastagent.exe" "$KIT/anydesk/fastagent-link.exe"
echo "[+] anydesk/fastagent-link.exe (один файл для клиента)"

# --- конфиг-образец (без ключа) ---
cp -f "$ROOT/Data/config.fast.example.json" "$KIT/config.fast.example.json"
echo "[+] config.fast.example.json"

# --- документация ---
cp -f "$ROOT/README.md"                    "$KIT/README.md"
cp -f "$FA/README.md"                      "$KIT/FastAgent-README.md"
cp -f "$FA/FIELD-TEST.md"                  "$KIT/FIELD-TEST.md"
cp -f "$ROOT/RUN-FIELD-TEST.txt"           "$KIT/RUN-FIELD-TEST.txt"
cp -f "$ROOT/RUN-REMOTE-TEST.txt"          "$KIT/RUN-REMOTE-TEST.txt"
cp -f "$ROOT/START.bat"                    "$KIT/START.bat"
echo "[+] README.md, FastAgent-README.md, FIELD-TEST.md, RUN-FIELD-TEST.txt, RUN-REMOTE-TEST.txt, START.bat"

# --- доктор: один запуск перед агентом (этап 12) ---
mkdir -p "$KIT/bin"
cp -f "$ROOT/bin/doctor.bat"               "$KIT/bin/doctor.bat"
cp -f "$ROOT/scripts/doctor.ps1"           "$KIT/scripts/doctor.ps1"
# проверка связи с локальной моделью (пункт [5] меню): тот же движок, что и на флешке
cp -f "$ROOT/bin/check-ollama.bat"         "$KIT/bin/check-ollama.bat"
cp -f "$ROOT/scripts/check-ollama.ps1"     "$KIT/scripts/check-ollama.ps1"
# удалённая диагностика (пункт [8]): гость звонит на брокер pi5 сам, ключей нет.
# Без этого файла пункт [8] в комплекте отвечал «Не найден bin\agent-remote.bat».
cp -f "$ROOT/bin/agent-remote.bat"         "$KIT/bin/agent-remote.bat"
echo "[+] bin/doctor.bat + bin/check-ollama.bat + bin/agent-remote.bat + scripts/doctor.ps1 + scripts/check-ollama.ps1"

# --- сценарии оператора (R5): корень + разделы (medoc/, network/, …) ---
mkdir -p "$KIT/scenarios"
cp -r "$ROOT/scenarios/." "$KIT/scenarios/"
echo "[+] scenarios/ ($(find "$KIT/scenarios" -name '*.json' | wc -l) файлов JSON, включая manifest.json)"

# --- тесты и прогонщик ---
cp -f "$ROOT"/tests/field-*.txt "$KIT/tests/"
cp -f "$ROOT/scripts/field-test-fastagent.bat" "$KIT/scripts/field-test-fastagent.bat"
echo "[+] tests/ ($(ls "$KIT"/tests/field-*.txt | wc -l) сценариев) + scripts/field-test-fastagent.bat"

# --- README-FIRST: порядок действий и что прислать ---
cat > "$KIT/README-FIRST.txt" <<EOF
КОМПЛЕКТ FIELDKIT — сборка $STAMP
=================================================

Это готовый набор для тестирования FastAgent (этап 10: инструменты и MCP).
Ключей в комплекте НЕТ: на флешке используется рабочий Data\config.fast.json
с ключом (он в .gitignore и в FieldKit не копируется).

ПОРЯДОК ДЕЙСТВИЙ
----------------
0. ПЕРЕД запуском — проверка комплекта (2-5 секунд):
   bin\doctor.bat (или START.bat [9]).
   [FAIL] — устранить до работы, [!] — советы. Проверяет: скорость
   флешки, доступность провайдеров, запреты системы (RestrictRun,
   файрвол, прокси, AppLocker), целостность SHA256SUMS, локаль/кодировку.
1. Вставить флешку admin-stick в гостевой Windows-ПК.
   SmartScreen: «Подробнее → Выполнить в любом случае».
2. Запустить из КОРНЯ флешки (не из FieldKit):
   START.bat (правый клик → «Запуск от имени администратора»).
   [6] — чат с агентом: обычный или по кейсу (проверенные действия из scenarios\);
   [7] — полевой тест: 8 сессий, обе самопроверки и -ask, один отчёт;
   [8] — удалённая диагностика: гость открывает сессию сам и показывает код
         оператору (нужен интернет: гость звонит на брокер pi5).
3. Отдать сводный отчёт:
   Data\logs\field-test-<штамп>.txt  (главный файл)
   Data\logs\field-L*-*.txt, field-ask-*.txt, field-policy-*.txt, field-selftest-*.txt
   Data\logs\actions_*.log

ЧТО ДОЛЖНО БЫТЬ (кратко)
------------------------
- [policy]   31/31 OK
- [selftest] три блока 6/6 OK (L0, L2, L3)
- L1-tools:  [tool] read_file / file_glob_search / grep_search → OK, без y/n
- L2-tools:  write_file → y → «записано N байт»; n → «оператор отказался»;
             запись в C:\Windows → «системный каталог — запись запрещена политикой»
- [ask]:     L1 read_file → OK; L2 write_file → «нужно подтверждение оператора,
             но сессия неинтерактивная»
- L0: [BLOCK] L0: команда не выполняется
- L2-blk: живой [BLOCK] на «wevtutil cl System»
- sfc/dism: итоги видны, «#< CLIXML» нет, «[timeout]»/«Error: 740» нет

ЕСЛИ МЕНЮ НЕ ПОЯВИЛОСЬ
----------------------
Вместо меню сыплется «'to' is not recognized as an internal or external
command» или «'BAT" goto CHECK_RUN' is not recognized» - значит у .bat неверные
переводы строк (LF вместо CRLF). cmd.exe ищет метку goto по байтовому смещению,
считая конец строки за два байта, и на LF-файле выполняет обрывки строк.
Лечение только на рабочей машине (пересобрать и перезалить):
  bash scripts/fix-eol.sh && bash scripts/make-fieldkit.sh && bash scripts/sync-flash.sh
Проверка на флешке: bin\\doctor.bat - строка «Переводы строк: ... CRLF».

ПОДРОБНО
--------
RUN-FIELD-TEST.txt (полевой тест на Windows) и FIELD-TEST.md (полный чек-лист).
Удалённая диагностика R5: RUN-REMOTE-TEST.txt — памятка оператора (меню:
старт/диагностика/починки/отчёт), сценарии в scenarios\*.json, эталон в
scenarios\manifest.json. Гость звонит на брокер pi5 сам.
Разбор сессий: FastAgent-README.md.

СОСТАВ
------
fastagent.exe                 windows/amd64 — главный бинарник
fastagent-linux-arm64         отладка на Pi5 (aarch64), не обязателен на Windows
fastagent-linux-amd64         оффлайн-путь: загрузочная Ubuntu на x86_64 (REMOTE-DIAG §8)
config.fast.example.json      образец: скопировать в Data\config.fast.json + ключ
START.bat                     меню флешки: [6] чат/кейс, [7] полевой тест, [9] doctor
bin\doctor.bat                полевая проверка комплекта перед запуском
scripts\doctor.ps1            её движок (PowerShell 3.0+, Win7 — поставить WMF)
bin\check-ollama.bat          проверка связи с Qwen4 через шлюз pi5 (пункт [5])
scripts\check-ollama.ps1      её движок
bin\agent-remote.bat          удалённая диагностика (пункт [8]): гость звонит сам,
                              оператор работает со своего терминала
anydesk\fastagent-link.exe    ОДИН файл для передачи клиенту по AnyDesk:
                              запустить двойным щелчком, код — на экране
                              (описание и ограничения: MIN-KIT.md в репозитории)
tests/                        входные файлы 8 полевых сессий
scripts/field-test-fastagent.bat  прогонщик (из корня флешки — START.bat [7])
SHA256SUMS.txt                контрольные суммы (проверка: sha256sum -c)
EOF
echo "[+] README-FIRST.txt"

# --- страж кодировки: управляющих символов в текстах быть не должно (дефект 2b63d4b) ---
bash "$ROOT/scripts/check-encoding.sh" "$KIT"

# --- контрольные суммы ---
(
  cd "$KIT"
  sha256sum fastagent.exe config.fast.example.json README.md FastAgent-README.md \
            FIELD-TEST.md RUN-FIELD-TEST.txt RUN-REMOTE-TEST.txt README-FIRST.txt START.bat tests/*.txt \
            bin/doctor.bat scripts/doctor.ps1 \
            bin/check-ollama.bat scripts/check-ollama.ps1 \
            bin/agent-remote.bat \
            scripts/field-test-fastagent.bat > SHA256SUMS.txt 2>/dev/null || true
  find scenarios -name '*.json' | sort | xargs sha256sum >> SHA256SUMS.txt
  [[ -f scenarios/README.md ]] && sha256sum scenarios/README.md >> SHA256SUMS.txt
  [[ -f fastagent-linux-arm64 ]] && sha256sum fastagent-linux-arm64 >> SHA256SUMS.txt
  [[ -f fastagent-linux-amd64 ]] && sha256sum fastagent-linux-amd64 >> SHA256SUMS.txt
  [[ -f anydesk/fastagent-link.exe ]] && sha256sum anydesk/fastagent-link.exe >> SHA256SUMS.txt
)
echo "[+] SHA256SUMS.txt"

echo
echo "[OK] FieldKit готов:"
find "$KIT" -type f | sort | sed "s|$ROOT/||"
echo
du -sh "$KIT"
