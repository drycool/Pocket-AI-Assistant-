#!/usr/bin/env bash
# ============================================================
#  Установка Ollama Gateway как systemd-сервиса на Raspberry Pi
#  Запуск (один раз, с флешки или с Pi):
#      sudo bash scripts/install-gateway.sh
#  Сервис: ollama-gateway.service — автозапуск при загрузке Pi,
#          перезапуск при сбое.
#
#  Шлюз слушает 127.0.0.1:11434 и Tailscale-адрес pi5 (с 07.12.2026):
#  локальные клиенты — hermes и aegis relay; по Tailscale ходит флешка
#  admin-stick, чтобы шлюз сам будил gpu2 по WoL (напрямую gpu2:8081 работает
#  только когда машина уже проснулась). LAN/публичный адрес НЕ включается:
#  NAT с интернета попадал бы на 192.168.11.111:11434.
#      LISTEN_HOSTS=127.0.0.1,100.124.79.91 sudo bash scripts/install-gateway.sh   # боевой
#      LISTEN_HOSTS=127.0.0.1               sudo bash scripts/install-gateway.sh   # только Pi
#
#  Защита внешнего доступа (проброс порта): задайте токен ДО запуска:
#      AUTH_TOKEN=мой-секрет sudo bash scripts/install-gateway.sh
#  LAN и Tailscale работают без токена (доверенные сети).
# ============================================================
set -euo pipefail

SERVICE="ollama-gateway"
SRC="$(cd "$(dirname "$0")" && pwd)/pi-ollama-gateway.py"
DEST="/usr/local/bin/pi-ollama-gateway.py"

# Адреса прослушивания: боевой набор — localhost + Tailscale pi5.
LISTEN_HOSTS="${LISTEN_HOSTS:-127.0.0.1,100.124.79.91}"

# Боевые параметры gpu2 (проверено по systemctl cat на pi5 07.12.2026).
GPU2_HOST="${GPU2_HOST:-192.168.11.87}"
GPU2_PORT="${GPU2_PORT:-8081}"          # Qwen4-35B: qwen4.service на gpu2, окно 262144
GPU2_MAC="${GPU2_MAC:-50:3d:d1:37:43:3a}"   # MAC сменился после замены матплаты
MODEL="${MODEL:-qwen4-35b-a3b-ud-q4_k_xl}"
PRELOAD="${PRELOAD:-0}"

if [ "$(id -u)" -ne 0 ]; then
    echo "[ERROR] Запустите с sudo: sudo bash scripts/install-gateway.sh"
    exit 1
fi

cp "$SRC" "$DEST"
chmod +x "$DEST"

cat > "/etc/systemd/system/${SERVICE}.service" <<EOF
[Unit]
Description=Ollama Gateway (wake gpu2 via WoL + relay to Ollama)
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/bin/env python3 ${DEST}
Restart=always
RestartSec=5
Environment=GPU2_HOST=${GPU2_HOST}
Environment=GPU2_PORT=${GPU2_PORT}
Environment=GPU2_MAC=${GPU2_MAC}
Environment=MODEL=${MODEL}
Environment=PRELOAD=${PRELOAD}
Environment=WAKE_RETRIES=60
Environment=AUTH_TOKEN=${AUTH_TOKEN:-}

[Install]
WantedBy=multi-user.target
EOF

# Ограниченное ожидание вместо «висеть 5 минут» + повтор WoL во время ожидания.
mkdir -p "/etc/systemd/system/${SERVICE}.service.d"
cat > "/etc/systemd/system/${SERVICE}.service.d/wake.conf" <<'EOF'
[Service]
Environment=WAKE_TIMEOUT_S=90
Environment=WAKE_RESEND_S=10
Environment=FAIL_CACHE_S=120
Environment=WOL_ENABLED=1
EOF

# Адреса прослушивания (по умолчанию localhost).
cat > "/etc/systemd/system/${SERVICE}.service.d/listen.conf" <<EOF
[Service]
Environment=LISTEN_HOSTS=${LISTEN_HOSTS}
EOF

systemctl daemon-reload
systemctl enable --now "${SERVICE}"
sleep 2
systemctl --no-pager --full status "${SERVICE}" || true

echo ""
echo "[OK] Ollama Gateway установлен и запущен:"
echo "     http://127.0.0.1:11434/v1  (локально; клиенты — hermes, aegis relay)"
if [ "${LISTEN_HOSTS}" != "127.0.0.1" ]; then
    echo "     LISTEN_HOSTS=${LISTEN_HOSTS}  (сетевой доступ включён)"
else
    echo "     сетевой доступ выключен; включить: LISTEN_HOSTS=... повторить установку"
fi
if [ -n "${AUTH_TOKEN:-}" ]; then
    echo "     Внешний доступ: токен включен (AUTH_TOKEN задан)"
else
    echo "     Внешний доступ: БЕЗ токена! Для проброса порта задайте AUTH_TOKEN."
fi
echo ""
echo "     Проверка: curl http://127.0.0.1:11434/v1/models"
echo "     Логи:     journalctl -u ${SERVICE} -f"
