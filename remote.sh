#!/usr/bin/env bash
# Удалённая сессия одним движением: брокер + меню оператора.
#
#   ./remote.sh            брокер (если не запущен) + меню оператора
#   ./remote.sh status     что запущено, где секрет, последний файл-билет
#   ./remote.sh stop       остановить брокер
#   ./remote.sh log        хвост журнала брокера
#   ./remote.sh secret     показать секрет (он же хранится в Data/remote-secret.txt)
#   ./remote.sh ticket [куда]  путь к свежему файлу-билету; с каталогом — скопировать туда
#   ./remote.sh clean [N]  оставить N свежих билетов (по умолчанию 3), старые удалить
#
# Секрет создаётся один раз и лежит в Data/remote-secret.txt (chmod 600);
# передавать его руками не нужно. Пути считаются от каталога этого файла,
# поэтому запускать можно из любого каталога.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PORT="${FASTAGENT_PORT:-8866}"
# BIND: 127.0.0.1 — только этот хост; 0.0.0.0 — доступ по локальной сети
# (гость в Data/config.fast.json указывает http://<ip-pi5>:<порт>/fa).
BIND="${FASTAGENT_BIND:-127.0.0.1}"
URL="http://127.0.0.1:${PORT}"
DATA="$ROOT/Data"
LOGS="$DATA/logs"
SECRET_FILE="$DATA/remote-secret.txt"
PID_FILE="$DATA/remote-broker.pid"
BROKER_LOG="$LOGS/broker.log"
TICKETS="$HOME/.cache/fastagent"

mkdir -p "$LOGS" "$TICKETS"

die() { echo "[ERROR] $*" >&2; exit 1; }

# Локальный бинарник: на нём работают брокер и меню оператора (Linux/arm64).
find_exe() {
  local c
  for c in "$ROOT/FastAgent/fastagent" "$ROOT/FastAgent/fastagent-linux-arm64"; do
    [[ -f "$c" ]] || continue
    if [[ ! -x "$c" ]]; then chmod +x "$c" 2>/dev/null || true; fi
    [[ -x "$c" ]] && { echo "$c"; return 0; }
  done
  return 1
}

# Бинарник ДЛЯ КЛИЕНТА — только Windows PE (первые два байта "MZ").
# Если клиенту ушёл ELF под именем .exe, Windows отвечает «невозможно
# запустить это приложение на вашем ПК» (0xc0000033) — это и случилось.
is_pe() { [[ -f "$1" ]] && [[ "$(head -c 2 "$1")" == "MZ" ]]; }

win_exe() {
  local c
  for c in "$ROOT/FastAgent/fastagent.exe" "$ROOT/fastagent.exe" "$ROOT/FieldKit/fastagent.exe"; do
    is_pe "$c" && { echo "$c"; return 0; }
  done
  return 1
}

port_busy() { ss -ltn 2>/dev/null | awk -v p=":${PORT}$" '$4 ~ p { found=1 } END { exit !found }'; }

# PID процесса, который держит порт (своими средствами, без пароля).
port_pid() {
  ss -ltnp 2>/dev/null | awk -v p=":${PORT} " '$0 ~ p { if (match($0, /pid=[0-9]+/)) { s=substr($0, RSTART+4, RLENGTH-4); print s; exit } }'
}

secret() {
  if [[ -s "$SECRET_FILE" ]]; then
    cat "$SECRET_FILE"
    return
  fi
  umask 077
  head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24 > "$SECRET_FILE"
  echo "[+] секрет создан: $SECRET_FILE (chmod 600)" >&2
  cat "$SECRET_FILE"
}

exe() { find_exe || die "нет FastAgent/fastagent — соберите: bash scripts/build-fast-agent.sh fast"; }
ticket_exe() { win_exe || die "нет Windows-бинарника fastagent.exe для клиента (FastAgent/fastagent.exe) — соберите: bash scripts/build-fast-agent.sh fast"; }

broker_running() { port_busy && [[ -f "$PID_FILE" ]] && kill -0 "$(cat "$PID_FILE")" 2>/dev/null; }

start_broker() {
  local e s t pid
  e="$(exe)"; s="$(secret)"; t="$(ticket_exe)"

  if port_busy; then
    pid="$(port_pid || true)"
    if [[ -n "$pid" && -r "/proc/$pid/cmdline" ]] && ! tr '\0' ' ' < "/proc/$pid/cmdline" | grep -q -- "-broker-secret ${s} "; then
      echo "[!] на порту ${PORT} висит чужой брокер (другой секрет) — перезапускаю" >&2
      kill "$pid" 2>/dev/null || true
      for _ in $(seq 20); do port_busy || break; sleep 0.1; done
    else
      echo "[=] брокер уже слушает (PID ${pid:-?}); BIND=${BIND} PORT=${PORT}"
      return 0
    fi
  fi

  echo "[*] запускаю брокер: ${BIND}:${PORT}, журнал $BROKER_LOG"
  setsid nohup "$e" -broker -broker-addr "${BIND}:${PORT}" \
      -broker-secret "$s" -ticket-exe "$t" >>"$BROKER_LOG" 2>&1 &
  pid=$!
  echo "$pid" > "$PID_FILE"

  local i
  for i in $(seq 50); do
    port_busy && { echo "[OK] брокер поднялся (PID $pid, ${BIND}:${PORT})";
      if [[ "$BIND" != "127.0.0.1" ]]; then
        local ip
        ip="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src"){print $(i+1); exit}}')"
        [[ -n "$ip" ]] && echo "[i] по локальной сети: http://$ip:${PORT}/fa — этот адрес гостю в remote.broker_url"
      fi
      return 0; }
    kill -0 "$pid" 2>/dev/null || break
    sleep 0.1
  done
  echo "[ERROR] брокер не поднялся за 5 с. Журнал:" >&2
  tail -20 "$BROKER_LOG" >&2 || true
  exit 1
}

cmd_status() {
  local pid
  echo "каталог:  $ROOT"
  echo "бинарник: $(find_exe || echo 'НЕТ')"
  echo "клиенту:  $(win_exe || echo 'НЕТ fastagent.exe (PE)')"
  echo "секрет:   $SECRET_FILE$([[ -s "$SECRET_FILE" ]] && echo ' (есть)' || echo ' (будет создан)')"
  echo "билеты:   $TICKETS"
  if port_busy; then
    pid="$(port_pid || true)"
    echo "брокер:   слушает ${BIND}:${PORT} (PID ${pid:-?}), журнал $BROKER_LOG"
  else
    echo "брокер:   не запущен (поднимется при ./remote.sh)"
  fi
  local last
  last="$(ls -t "$TICKETS"/fastagent-*.exe 2>/dev/null | head -1 || true)"
  if [[ -n "$last" ]]; then
    if is_pe "$last"; then
      echo "последний файл-билет: $last (Windows PE — годится клиенту)"
    else
      echo "последний файл-билет: $last"
      echo "[!] это НЕ Windows-программа (не PE) — клиент скажет «невозможно запустить». Нужен новый билет: remote clean && remote"
    fi
  fi
  return 0
}

cmd_stop() {
  local pid
  pid="$(cat "$PID_FILE" 2>/dev/null || true)"
  if [[ -z "$pid" ]] || ! kill -0 "$pid" 2>/dev/null; then
    pid="$(port_pid || true)"
  fi
  if [[ -z "$pid" ]]; then
    echo "[=] брокер не запущен"
    rm -f "$PID_FILE"
    return 0
  fi
  echo "[*] останавливаю брокер (PID $pid)"
  kill "$pid" 2>/dev/null || true
  for _ in $(seq 30); do kill -0 "$pid" 2>/dev/null || break; sleep 0.1; done
  kill -9 "$pid" 2>/dev/null || true
  rm -f "$PID_FILE"
  echo "[OK] остановлен"
}

newest_ticket() { ls -t "$TICKETS"/fastagent-*.exe 2>/dev/null | head -1; }

cmd_ticket() {
  local t dest="${1:-}"
  t="$(newest_ticket || true)"
  if [[ -z "$t" ]]; then
    echo "[!] файлов-билетов ещё нет: они появляются, когда оператор создаёт сессию" >&2
    echo "    запустите: remote   (или $ROOT/remote.sh)" >&2
    exit 1
  fi
  echo "$t"
  if ! is_pe "$t"; then
    echo "[!] этот билет — не Windows-программа (не PE): клиент покажет «невозможно запустить»." >&2
    echo "    создайте свежий: remote   (файл-билет теперь берётся из fastagent.exe)" >&2
  fi
  [[ -n "$dest" ]] || return 0
  [[ -d "$dest" ]] || die "нет каталога: $dest"
  cp -f "$t" "$dest/" || die "не удалось скопировать в $dest"
  echo "[OK] скопирован: $dest/$(basename "$t")"
}

cmd_clean() {
  local keep="${1:-3}" n i
  [[ "$keep" =~ ^[0-9]+$ ]] || die "сколько оставить? число: remote clean 3"
  mapfile -t all < <(ls -t "$TICKETS"/fastagent-*.exe 2>/dev/null)
  n="${#all[@]}"
  if (( n <= keep )); then
    echo "[=] билетов $n — удалять нечего (оставляю $keep)"
    return 0
  fi
  for (( i = keep; i < n; i++ )); do
    rm -f -- "${all[$i]}" && echo "[-] ${all[$i]}"
  done
  echo "[OK] оставлено $keep из $n"
}

cmd_new() {
  local e s t
  e="$(exe)"; s="$(secret)"; t="$(ticket_exe)"
  start_broker >/dev/null
  echo "[i] секрет: $SECRET_FILE — руками не нужен"
  echo "[i] приглашение клиенту: «Сохраните файл и запустите двойным щелчком, окно не закрывайте»."
  echo "[i] файл-билет появится в $TICKETS — его и отправляйте в AnyDesk."
  echo "[i] Если клиент сам открыл сессию ([8]) и показал 6 символов — набирать"
  echo "    их здесь некуда: Ctrl+C, затем  remote   (он зайдёт к ждущему гостю)"
  echo
  exec "$e" -remote new -broker-url "$URL" -broker-secret "$s" \
      -ticket-exe "$t" -memory-dir "${MEMORY_DIR:-$HOME/memory}" "$@"
}

# guests_waiting — сколько сессий открыл САМ гость (пункт [8] на его машине:
# он показывает 6 символов, а не принимает файл-билет).
guests_waiting() {
  local s out n
  command -v curl >/dev/null 2>&1 || { echo 0; return; }
  s="$(secret)"
  out="$(curl -s -m 5 -H "Authorization: Bearer $s" "$URL/fa/list" 2>/dev/null || true)"
  n="$(printf '%s' "$out" | grep -o '"guest_made":true' | wc -l | tr -d ' ')"
  echo "${n:-0}"
}

# cmd_default — `remote` без аргументов. Раньше он всегда создавал НОВУЮ
# сессию и ждал пару; если клиент открыл сессию сам, код с его экрана в этот
# режим набрать было некуда — «набираю код, ничего не происходит». Теперь
# команда сначала смотрит, ждёт ли кто-то, и заходит к нему; новую сессию
# создаёт, только если ждущих нет. Старый сценарий с файлом-билетом не задет.
cmd_default() {
  local n
  start_broker >/dev/null
  n="$(guests_waiting)"
  if [[ "${n:-0}" -gt 0 ]]; then
    echo "[i] ждут подключения: $n — вхожу в ждущую сессию, новая не создаётся"
    echo "[i] это не тот гость? Ctrl+C, затем: remote attach <код>"
    if cmd_attach list; then return 0; fi
    echo "[i] войти не удалось — создаю новую сессию с файлом-билетом"
  fi
  cmd_new
}


# cmd_attach — войти в сессию, которую открыл сам гость (пункт [8] на его
# машине): list — выбрать из списка ждущих, <код> — по коду с его экрана.
# Отдельная команда, потому что `new` создаёт НОВУЮ сессию и код с экрана
# гостя к ней не подходит: пара не склеится, и это выглядит как «не работает».
# guest_sessions — только те сессии, где гость УЖЕ есть (он открыл её сам,
# пункт [8]). Сессии, созданные оператором через `new`, в этом списке не
# нужны: в них гостя нет, входить туда некуда.
guest_sessions() {
  local s json
  s="$(secret)"
  json="$(curl -s -m 5 -H "Authorization: Bearer $s" "$URL/fa/list" 2>/dev/null || true)"
  printf '%s' "$json" | python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(1)
for x in d.get("sessions") or []:
    if not x.get("guest_made"):
        continue
    who = x.get("name") or x.get("host") or "гость"
    print("%s|%s|%s" % (x.get("code", ""), who, int(x.get("age_sec") or 0)))
' 2>/dev/null || true
}

human_age() {
  local n="${1:-0}"
  if (( n < 60 )); then echo "${n} с"; else echo "$(( n / 60 )) мин"; fi
}

cmd_attach() {
  local e s t target="${1:-list}" lines n i choice
  target="$(printf '%s' "$target" | tr 'A-Z' 'a-z')"
  e="$(exe)"; s="$(secret)"; t="$(ticket_exe)"
  start_broker >/dev/null
  if [[ "$target" == "list" || "$target" == "auto" ]]; then
    lines="$(guest_sessions)"
    n="$(printf '%s\n' "$lines" | grep -c . || true)"
    if [[ "${n:-0}" -eq 0 ]]; then
      echo "[!] Никто из гостей не ждёт подключения."
      echo "    Пусть клиент нажмёт [8] (или запустит fastagent.exe -link) и назовёт 6 символов."
      return 1
    fi
    if [[ "$n" -eq 1 ]]; then
      target="$(printf '%s' "$lines" | cut -d'|' -f1)"
      echo "[i] Ждёт одна сессия — беру ${target}."
    else
      echo "Ждут подключения:"
      i=0
      while IFS='|' read -r code who age; do
        [[ -n "$code" ]] || continue
        i=$(( i + 1 ))
        printf "  %d) %-32s код %s  ждёт %s\n" "$i" "$who" "$code" "$(human_age "$age")"
      done <<< "$lines"
      printf "Номер сессии (Enter — отмена): "
      read -r choice || true
      if [[ -z "${choice:-}" ]] || ! [[ "$choice" =~ ^[0-9]+$ ]] || (( choice < 1 || choice > i )); then
        echo "[!] отмена"
        return 1
      fi
      target="$(printf '%s' "$lines" | sed -n "${choice}p" | cut -d'|' -f1)"
    fi
  elif [[ ! "$target" =~ ^[0-9a-f]{6}$ ]]; then
    die "attach: нужен «list» или код из 6 hex-символов с экрана гостя, а не «$1»"
  fi
  exec "$e" -remote "$target" -broker-url "$URL" -broker-secret "$s" \
      -ticket-exe "$t" -memory-dir "${MEMORY_DIR:-$HOME/memory}"
}

usage() {
  cat <<'EOF'
Удалённая диагностика одной командой.

  ./remote.sh            брокер (если не запущен) + вход в ждущую сессию;
                         если никто не ждёт — создаёт новую и кладёт файл-билет
  ./remote.sh list       войти в сессию, открытую самим гостем (выбор из списка)
  ./remote.sh attach <код>   то же по 6 символам с экрана гостя (напр. a079de)
  ./remote.sh status     что запущено, где секрет, последний файл-билет
  ./remote.sh stop       остановить брокер
  ./remote.sh log [N]    хвост журнала брокера (по умолчанию 40 строк)
  ./remote.sh secret     показать секрет
  ./remote.sh ticket [куда]  путь к свежему файлу-билету; с каталогом — копия туда
  ./remote.sh clean [N]  оставить N свежих билетов (по умолчанию 3)
  ./remote.sh help       эта справка

Секрет создаётся один раз: Data/remote-secret.txt (chmod 600).
Порт по умолчанию 8866, меняется переменной FASTAGENT_PORT.
Меню оператора после подключения гостя: 2 — диагностика, 6 — кейс (МЕДОК и др.).
Живая диагностика, где шаги выбирает голова, а не регламент: scripts/diag.sh (см. DIAG-PROTOCOL.md).
EOF
}

case "${1:-}" in
  ""|default|start) cmd_default ;;
  new)      shift || true; cmd_new "$@" ;;
  list)     cmd_attach list ;;
  attach)   shift || true; cmd_attach "${1:-list}" ;;
  status)   cmd_status ;;
  stop)     cmd_stop ;;
  log)      tail -n "${2:-40}" "$BROKER_LOG" ;;
  secret)   secret; echo ;;
  ticket|copy) shift || true; cmd_ticket "${1:-}" ;;
  clean)    shift || true; cmd_clean "${1:-3}" ;;
  -h|--help|help) usage ;;
  *) die "неизвестная команда: $1 (см. ./remote.sh help)" ;;
esac
