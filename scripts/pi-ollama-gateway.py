#!/usr/bin/env python3
"""
Ollama Gateway для Raspberry Pi (работает 24/7).

gpu2 (сервер с Ollama) спит между запросами, а шлюз на Pi стоит между ним и
клиентами:
  1. проверяет доступность gpu2 (GPU2_HOST:GPU2_PORT);
  2. если gpu2 выключен/спит - будит его по Wake-on-LAN (GPU2_MAC);
  3. ждёт поднятия (до WAKE_TIMEOUT_S, повторяя magic-пакет каждые WAKE_RESEND_S);
  4. прогревает модель (загружает в VRAM), чтобы первый запрос был быстрым;
  5. прозрачно ретранслирует трафик на gpu2.

Будит только под инференс. 28.11.2026: раньше gpu2 поднимался на ЛЮБОЕ
TCP-подключение — в том числе от `ollama --version`, проверки «порт открыт»
и HEAD /; за один день это случилось дважды. Теперь служебные запросы
(GET /, /api/version, /api/tags, /api/ps, /v1/models, /health*, /status,
/metrics, HEAD/OPTIONS, пустое TCP-соединение) ретранслируются без
пробуждения; если gpu2 спит, клиент сразу получает 503 с пояснением.
08.12.2026: к служебным добавлены балансовые ручки, которые каждые 5 с
дёргает плагин dsh-api-dashboard (/v1/dashboard/billing/*, /api/user/self):
они не инференс, а будили gpu2 из S3 по кругу.

Безопасность:
  - по умолчанию слушает только 127.0.0.1 (LISTEN_HOSTS). Раньше слушал
    0.0.0.0 и был доступен из всей LAN/Tailscale без токена; aegis считает
    такой bind опасным. Нужен сетевой доступ — перечислить адреса в LISTEN_HOSTS.
  - LAN (192.168.0.0/16, 10/8, 172.16/12) и Tailscale (100.64.0.0/10) —
    доверенные сети, работают без пароля.
  - Все остальные подключения (интернет через проброс порта) требуют
    заголовок "Authorization: Bearer <AUTH_TOKEN>". Проверка токена
    выполняется ДО пробуждения gpu2: внешние зонды не смогут включить сервер.

Переменные окружения (опционально, есть значения по умолчанию):
  LISTEN_HOSTS - адреса прослушивания через запятую (по умолчанию 127.0.0.1)
  LISTEN_PORT  - порт на Pi              (по умолчанию 11434)
  GPU2_HOST    - адрес сервера с Ollama  (по умолчанию 192.168.11.87)
  GPU2_PORT    - порт Ollama             (по умолчанию 11434)
  GPU2_MAC     - MAC gpu2 для Wake-on-LAN (по умолчанию 04:d9:f5:ae:f1:76)
  MODEL        - модель для прогрева     (по умолчанию qwen3:8b)
  WAKE_RETRIES - сколько раз ждать по 5с (по умолчанию 60 => до 5 минут)
  WAKE_TIMEOUT_S - общий предел ожидания подъёма gpu2, сек (по умолчанию 120)
  WAKE_RESEND_S  - повтор magic-пакета во время ожидания, сек (по умолчанию 10)
  FAIL_CACHE_S   - сколько секунд помнить «gpu2 не поднялся» и отвечать сразу
                   отказом, не пытаясь будить заново (по умолчанию 120)
  WOL_ENABLED  - отправлять ли magic-пакет (1/0, по умолчанию 1)
  PRELOAD      - прогревать модель после пробуждения (1/0, по умолчанию 1)
  AUTH_TOKEN   - токен для внешних подключений (пусто = не требовать)
"""
import ipaddress
import json
import logging
import os
import socket
import socketserver
import threading
import time
import urllib.request

GPU2_HOST = os.environ.get("GPU2_HOST", "192.168.11.87")
GPU2_PORT = int(os.environ.get("GPU2_PORT", "11434"))
GPU2_MAC = os.environ.get("GPU2_MAC", "04:d9:f5:ae:f1:76")
LISTEN_PORT = int(os.environ.get("LISTEN_PORT", "11434"))
# 28.11.2026: раньше слушали 0.0.0.0 — порт был доступен из всей LAN и Tailscale
# без токена (aegis справедливо считает такой bind опасным). Клиенты шлюза —
# своя же машина: hermes (127.0.0.1) и aegis relay (localhost). По умолчанию
# слушаем только localhost; адреса можно перечислить через запятую, если
# понадобится снова открыть доступ по сети:
#   LISTEN_HOSTS=127.0.0.1,100.124.79.91   (Tailscale pi5)
#   LISTEN_HOSTS=0.0.0.0                   (старое поведение)
LISTEN_HOSTS = [h.strip() for h in
                os.environ.get("LISTEN_HOSTS", "127.0.0.1").split(",") if h.strip()]
MODEL = os.environ.get("MODEL", "qwen3:8b")
WAKE_RETRIES = int(os.environ.get("WAKE_RETRIES", "60"))
# Общий предел ожидания. Раньше клиент мог висеть до 5 минут и не получал даже
# кода ошибки (проверено 02.11.2026 при мёртвом WoL). Теперь ожидание ограничено,
# а клиент получает 503 с причиной.
WAKE_TIMEOUT_S = float(os.environ.get("WAKE_TIMEOUT_S", "120"))
# 20.11.2026: единичные промахи WoL (пакет ушёл, машина не проснулась) —
# пока идёт ожидание, повторяем magic-пакет каждые WAKE_RESEND_S секунд.
WAKE_RESEND_S = float(os.environ.get("WAKE_RESEND_S", "10"))
FAIL_CACHE_S = float(os.environ.get("FAIL_CACHE_S", "120"))
# 02.11.2026: сетевая карта gpu2 не работает после замены материнской платы, машина
# видна только по Tailscale — WoL невозможен (широковещательный пакет в LAN будить
# нечего). WOL_ENABLED=0 отключает отправку пакетов, чтобы не создавать видимость
# работы и не мусорить в журнале.
WOL_ENABLED = os.environ.get("WOL_ENABLED", "1") == "1"
PRELOAD = os.environ.get("PRELOAD", "1") == "1"
AUTH_TOKEN = os.environ.get("AUTH_TOKEN", "")

LOG = logging.getLogger("ollama-gateway")

# Сериализуем пробуждение+прогрев: параллельные подключения не дублируют WoL.
WAKE_LOCK = threading.Lock()

# Предохранитель: время последней НЕУДАЧИ пробуждения. Пока он свежий, шлюз
# отвечает отказом сразу, а не заставляет каждого клиента ждать снова.
FAIL_AT = 0.0
FAIL_REASON = ""

# Доверенные подсети (работают без токена): LAN + Tailscale.
TRUSTED_NETS = [
    ipaddress.ip_network("192.168.0.0/16"),
    ipaddress.ip_network("10.0.0.0/8"),
    ipaddress.ip_network("172.16.0.0/12"),
    ipaddress.ip_network("100.64.0.0/10"),   # Tailscale
    ipaddress.ip_network("127.0.0.0/8"),
]


def is_trusted(ip_str):
    try:
        ip = ipaddress.ip_address(ip_str)
    except ValueError:
        return False
    return any(ip in net for net in TRUSTED_NETS)


def read_request_head(sock, max_bytes=16384, timeout=6.0):
    """Читает начало HTTP-запроса клиента (до конца заголовков)."""
    sock.settimeout(timeout)
    buf = b""
    while len(buf) < max_bytes:
        try:
            chunk = sock.recv(4096)
        except (socket.timeout, OSError):
            break
        if not chunk:
            break
        buf += chunk
        if b"\r\n\r\n" in buf or b"\n\n" in buf:
            break
    return buf


def auth_ok(head_bytes):
    """True, если в заголовках есть Authorization: Bearer <AUTH_TOKEN>."""
    text = head_bytes.decode("utf-8", "ignore")
    for line in text.splitlines():
        if line.lower().lstrip().startswith("authorization:"):
            value = line.split(":", 1)[1].strip()
            parts = value.split(None, 1)
            if len(parts) == 2 and parts[0].lower() == "bearer" and parts[1].strip() == AUTH_TOKEN:
                return True
            return False
    return False


# 28.11.2026: шлюз будил gpu2 на ЛЮБОЕ TCP-подключение, включая служебные
# пинги («Подключение от 127.0.0.1» от `ollama --version` подняло машину).
# Служебные запросы ретранслируем, но не будим: пробуждение — только под
# реальный инференс (/api/chat, /api/generate, /v1/chat/completions, ...).
KNOWN_METHODS = {"GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS"}
NO_WAKE_PATHS = {
    "/",              # health-пинг клиента
    "/api/version",   # `ollama --version`
    "/api/tags",      # список моделей
    "/api/ps",        # запущенные модели
    "/v1/models",     # список моделей в OpenAI-совместимом виде
    "/api/health",
    "/status",
    "/metrics",
    "/favicon.ico",
}

# 08.12.2026: плагин dsh-api-dashboard опрашивает «баланс» провайдера
# `ollama` (его baseURL — этот шлюз) каждые 5 с. Для плагина LAN-адрес — не
# официальный домен, поэтому провайдер считается релеем и плагин перебирает
# балансовые ручки: /v1/dashboard/billing/subscription, /api/user/self и т.п.
# Это не инференс, но шлюз считал их «запросом за инференсом» и будил gpu2 из
# S3 каждые ~5,4 мин (16 серий WoL за 3 часа, 319 опросов за 15 минут; машина
# спала 12–26 с из каждого цикла). Конечные сегменты, а не точные пути:
# baseURL провайдера уже оканчивается на /v1, поэтому настоящий путь приходит
# как /v1/v1/dashboard/billing/subscription.
NO_WAKE_SUFFIXES = (
    "/dashboard/billing/subscription",
    "/dashboard/billing/credit_grants",
    "/dashboard/billing/usage",
    "/api/user/self",
)


def request_target(head_bytes):
    """(метод, путь без query) из первой строки HTTP-запроса; ('', '') если пусто."""
    line = head_bytes.split(b"\r\n", 1)[0]
    try:
        text = line.decode("latin-1", "ignore").strip()
    except Exception:
        return "", ""
    parts = text.split()
    if len(parts) < 2:
        return "", ""
    method = parts[0].upper()
    if method not in KNOWN_METHODS:
        return "", ""        # не HTTP-запрос — будить нечего
    return method, parts[1].split("?", 1)[0]


def wake_needed(method, path):
    """True, если запрос — за инференсом: только такие имеют право будить gpu2."""
    if not method:
        return False          # пустое TCP-подключение / битая строка: не будим
    if method in ("HEAD", "OPTIONS"):
        return False          # заголовочные пробы
    if path in NO_WAKE_PATHS or path.startswith("/health"):
        return False
    if path.endswith(NO_WAKE_SUFFIXES):
        return False
    return True


def gpu2_up(timeout=2.0):
    try:
        with socket.create_connection((GPU2_HOST, GPU2_PORT), timeout=timeout):
            return True
    except OSError:
        return False


def wake_gpu2(resend=0):
    """Wake-on-LAN: 6x0xFF + 16 повторов MAC, широковещательный UDP :9.

    resend > 0 — это повтор при ожидании: такие отправки пишем в журнал одной
    строкой, чтобы не забивать его серией из двух одинаковых сообщений.
    """
    mac = bytes(int(x, 16) for x in GPU2_MAC.replace("-", ":").split(":"))
    packet = b"\xff" * 6 + mac * 16
    sent = 0
    for bcast in ("255.255.255.255", "192.168.11.255"):
        try:
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
                s.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
                s.sendto(packet, (bcast, 9))
            sent += 1
            if not resend:
                LOG.info("WoL-пакет отправлен на %s:9 (MAC %s)", bcast, GPU2_MAC)
        except OSError as e:
            LOG.warning("WoL на %s не удался: %s", bcast, e)
    if resend:
        LOG.info("WoL-пакетов отправлено всего %d (повтор по %s:9 на оба broadcast)",
                 resend * sent, "192.168.11.255")
    return sent


def wait_gpu2():
    """Пробуждение gpu2 и ожидание подъёма Ollama. True - если пришлось будить.

    Возвращает False и в случае «уже работал», и в случае «не поднялся»; отличие —
    по свежему FAIL_AT (см. `recent_failure`).
    """
    global FAIL_AT, FAIL_REASON
    if gpu2_up():
        FAIL_AT, FAIL_REASON = 0.0, ""
        return False
    if not WOL_ENABLED:
        FAIL_AT = time.monotonic()
        FAIL_REASON = (f"gpu2 ({GPU2_HOST}) недоступен, WoL выключен "
                       "(нет сетевой карты) — нужен ручной запуск машины")
        LOG.error("%s", FAIL_REASON)
        return False
    LOG.info("gpu2 (%s:%d) не отвечает - пробуждаю...", GPU2_HOST, GPU2_PORT)
    wake_gpu2()
    started = time.monotonic()
    last_wake = started
    wakes = 1
    attempt = 0
    while attempt < WAKE_RETRIES:
        attempt += 1
        time.sleep(5)
        elapsed = time.monotonic() - started
        if gpu2_up():
            LOG.info("gpu2 поднялся (попытка %d, %.0f с, WoL-пакетов %d)",
                     attempt, elapsed, wakes * 2)
            FAIL_AT, FAIL_REASON = 0.0, ""
            return True
        if time.monotonic() - last_wake >= WAKE_RESEND_S:
            wakes += 1
            wake_gpu2(resend=wakes)
            last_wake = time.monotonic()
        if elapsed >= WAKE_TIMEOUT_S:
            break
    FAIL_AT = time.monotonic()
    FAIL_REASON = (f"gpu2 ({GPU2_HOST}) не поднялся за "
                   f"{time.monotonic() - started:.0f} с после {wakes * 2} WoL-пакетов — "
                   f"проверьте питание, WoL в BIOS и MAC в GPU2_MAC")
    LOG.error("%s", FAIL_REASON)
    return False


def recent_failure():
    """Свежий отказ пробуждения (строкой) или None, если можно пробовать снова."""
    if not FAIL_AT:
        return None
    if time.monotonic() - FAIL_AT < FAIL_CACHE_S:
        return FAIL_REASON or "gpu2 недоступен"
    return None


def send_unavailable(handler, reason):
    """Ответить клиенту 503 с причиной вместо молчаливого закрытия сокета."""
    body = json.dumps({"error": "gpu2 недоступен", "reason": reason},
                      ensure_ascii=False).encode("utf-8")
    head = ("HTTP/1.1 503 Service Unavailable\r\n"
            "Content-Type: application/json; charset=utf-8\r\n"
            f"Content-Length: {len(body)}\r\n"
            "Retry-After: 120\r\n"
            "Connection: close\r\n\r\n").encode("utf-8")
    try:
        handler.request.sendall(head + body)
    except OSError:
        pass
    LOG.warning("отвечаю 503: %s", reason)


def preload_model():
    """Прогрев модели: POST /api/generate с одним полем model (30-90 c)."""
    try:
        req = urllib.request.Request(
            "http://%s:%d/api/generate" % (GPU2_HOST, GPU2_PORT),
            data=json.dumps({"model": MODEL}).encode("utf-8"),
            headers={"Content-Type": "application/json"},
        )
        with urllib.request.urlopen(req, timeout=240) as resp:
            resp.read()
        LOG.info("Модель %s прогрета (загружена в VRAM)", MODEL)
    except Exception as e:
        LOG.warning("Прогрев модели не удался: %s", e)


def pump(src, dst, tag):
    """Перекачка байтов в одну сторону."""
    try:
        while True:
            data = src.recv(65536)
            if not data:
                break
            dst.sendall(data)
    except OSError:
        pass
    finally:
        try:
            dst.shutdown(socket.SHUT_WR)
        except OSError:
            pass


class RelayHandler(socketserver.BaseRequestHandler):
    def handle(self):
        peer = self.client_address[0]
        LOG.info("Подключение от %s", peer)

        # --- Читаем заголовки ВСЕГДА: по ним решается, будить ли gpu2 ---
        head = read_request_head(self.request)
        # read_request_head ставил таймаут 6 с на клиентский сокет — снимаем,
        # иначе долгая генерация оборвётся по таймауту чтения.
        try:
            self.request.settimeout(None)
        except OSError:
            pass

        if not head:
            # TCP-пинг (проверка «порт открыт»): раньше поднимал gpu2.
            LOG.info("пустое подключение от %s — gpu2 не бужу", peer)
            body = b"gateway expects an HTTP request\n"
            try:
                self.request.sendall(
                    ("HTTP/1.1 400 Bad Request\r\n"
                     "Content-Type: text/plain; charset=utf-8\r\n"
                     "Content-Length: %d\r\n"
                     "Connection: close\r\n\r\n" % len(body)).encode("utf-8") + body)
            except OSError:
                pass
            self.request.close()
            return

        # --- Авторизация внешних подключений (интернет/проброс порта) ---
        if AUTH_TOKEN and not is_trusted(peer):
            if not auth_ok(head):
                LOG.warning("401: внешнее подключение %s без валидного токена", peer)
                try:
                    self.request.sendall(
                        b"HTTP/1.1 401 Unauthorized\r\nContent-Length: 0\r\n\r\n")
                except OSError:
                    pass
                self.request.close()
                return
            LOG.info("Авторизация внешнего подключения %s: OK", peer)

        method, path = request_target(head)
        target = "%s %s" % (method or "-", path or "-")

        # --- Пробуждение gpu2 и прогрев модели (только под инференс) ---
        if not wake_needed(method, path):
            if not gpu2_up():
                LOG.info("%s от %s — служебный запрос, gpu2 спит, не бужу", target, peer)
                send_unavailable(self, "gpu2 спит; шлюз будит его только под "
                                       "инференс-запросы (/api/chat, /v1/chat/completions)")
                return
            LOG.info("%s от %s — служебный запрос, gpu2 работает, ретранслирую",
                     target, peer)
        else:
            LOG.info("%s от %s — запрос за инференсом", target, peer)
            cached = recent_failure()
            if cached:
                # Только что уже пытались и не вышло: не держим клиента ещё две
                # минуты, отвечаем сразу.
                send_unavailable(self, cached)
                return
            with WAKE_LOCK:
                # Пока ждали очередь на пробуждение, попытка могла уже провалиться:
                # тогда второго WoL и второго двухминутного ожидания не делаем.
                cached = recent_failure()
                if cached:
                    send_unavailable(self, cached)
                    return
                woken = wait_gpu2()
                if not woken and not gpu2_up():
                    send_unavailable(self, recent_failure() or "gpu2 недоступен")
                    return
                if PRELOAD and woken:
                    preload_model()

        # --- Прозрачная ретрансляция ---
        try:
            up = socket.create_connection((GPU2_HOST, GPU2_PORT), timeout=10)
            # Генерация может длиться минуты: снимаем таймаут с upstream,
            # иначе pump закрывает соединение через 10 с (RemoteDisconnected
            # на долгих /api/chat; баг найден 21.10.2026).
            up.settimeout(None)
        except OSError as e:
            LOG.error("Не удалось подключиться к gpu2: %s", e)
            send_unavailable(self, f"не удалось подключиться к gpu2: {e}")
            return
        if head:
            try:
                up.sendall(head)
            except OSError:
                up.close()
                self.request.close()
                return
        t1 = threading.Thread(target=pump, args=(self.request, up, "c->s"), daemon=True)
        t2 = threading.Thread(target=pump, args=(up, self.request, "s->c"), daemon=True)
        t1.start()
        t2.start()
        t1.join()
        t2.join()
        up.close()
        LOG.info("Соединение с %s закрыто", peer)


class ThreadedServer(socketserver.ThreadingMixIn, socketserver.TCPServer):
    allow_reuse_address = True
    daemon_threads = True


def main():
    logging.basicConfig(
        level=logging.INFO,
        format="%(asctime)s %(levelname)s %(message)s",
    )
    LOG.info("Ollama Gateway: %s:%d -> %s:%d (MAC %s, модель %s, preload=%s, auth=%s)",
             ",".join(LISTEN_HOSTS), LISTEN_PORT, GPU2_HOST, GPU2_PORT,
             GPU2_MAC, MODEL, PRELOAD, "вкл" if AUTH_TOKEN else "выкл")
    servers = [ThreadedServer((host, LISTEN_PORT), RelayHandler)
               for host in LISTEN_HOSTS]
    for srv in servers[1:]:
        threading.Thread(target=srv.serve_forever, daemon=True).start()
    servers[0].serve_forever()


if __name__ == "__main__":
    main()
