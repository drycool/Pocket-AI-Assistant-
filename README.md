# Pocket AI Assistant (USB Portable Edition)

[![Release](https://img.shields.io/github/v/release/drycool/Pocket-AI-Assistant-)](https://github.com/drycool/Pocket-AI-Assistant-/releases/latest)

> **Скачать готовый `agent.exe` без компиляции:** [последний релиз](https://github.com/drycool/Pocket-AI-Assistant-/releases/latest/download/agent.exe)

Автономный портативный комплекс для выездных системных администраторов, сервисных инженеров и IT-специалистов. Предназначен для быстрой экспресс-диагностики, поиска неисправностей и устранения сбоев на гостевых ПК под управлением Windows прямо с USB-флешки.

В основе агента — высокопроизводительный бинарник на **Go** (без внешних зависимостей) с **мультипровайдерной LLM-архитектурой**: единой абстракцией `sendMessage` поверх OpenAI-совместимого `REST API` (`/v1/chat/completions`) и нативного клиента Gemini, с автоматическим fallback между провайдерами при лимитах (429/503) или недоступности сети. Метрики Windows собираются через PowerShell, итоговые инженерные отчеты генерируются в формате **Markdown**.

---

## Ключевые возможности

- **Полная портативность** — работает из любой директории и с любого USB-накопителя без установки и прав администратора (для базового диалога).
- **Компактность и автономность** — исполняемый файл `agent.exe` весит ~5,4 МБ (5 361 664 Б; компиляция с флагами оптимизации `-ldflags="-s -w"`).
- **Чистый Go (Native REST Client)** — без сторонних библиотек и тяжелых фреймворков. Используются только стандартные пакеты Go (`net/http`, `os/exec`, `encoding/json` и др.).
- **Мультипровайдерность и самовосстановление** — приоритетный список провайдеров в `Data/config.json`; единая функция `sendMessage` сама переключается на следующий источник при ошибке `429`/`503` (лимит) или сетевой недоступности. Поддержка DeepSeek, Groq, OpenRouter, Together AI, локальных Ollama/vLLM/llama.cpp и нативного Gemini.
- **Автоматическая экспресс-диагностика** — модуль `gatherDiagnostics()` за 1–2 секунды собирает сведения об ОС, CPU, RAM, дисках, сетевых интерфейсах/IP и проверяет Windows Event Log на критические ошибки (System Log, Level 1,2).
- **Атомарная запись сессий** — сохранение истории через схему `.tmp` + `os.Rename` для защиты JSON от повреждений при неожиданном извлечении флешки.
- **Корректный контекст LLM** — системные инструкции передаются отдельным объектом (`system_instruction` для Gemini, `messages[0].role=system` для OpenAI-совместимых) и не засоряют историю.
- **Генератор отчетов (`/report`)** — модель анализирует всю историю диагностики и формирует структурированный технический отчет в `Data/reports/REPORT_<SessionID>.md`.
- **Python-резерв** — альтернативный скрипт `agent.py` на случай отсутствия скомпилированного `agent.exe`.
- **FastAgent (ветка `feature/deepseek-fast-agent`)** — параллельный быстрый агент: облачный DeepSeek первым провайдером (стриминг, первый токен ~0.9 с), локальная Ollama как резерв, регулируемый уровень доступа **L0–L3** (чат → чтение → безопасные починки → полный доступ с двойным подтверждением опасных команд) и журнал выполненных команд. Плюс слой знаний `/rag` (Jev, без curl/jq), встроенный сервер `--serve`, декларативные инструменты `read_file`/`grep_search`/`file_glob_search`/`write_file` и MCP-клиент stdio; неинтерактивный режим `-ask`. Подробно — [FastAgent/README.md](FastAgent/README.md).

---

## Структура проекта

```
admin-stick/
├── Agent/
│   ├── main.go         # Исходный код Go-агента (REST API, сборщик, контроллер)
│   ├── agent.py        # Python-резерв (fallback при отсутствии agent.exe)
│   └── agent.exe       # Скомпилированный бинарник (GOOS=windows GOARCH=amd64)
├── FastAgent/          # Быстрый агент (ветка feature/deepseek-fast-agent)
│   ├── main.go         # поток, уровни L0–L3, политика, журнал, RAG, --serve
│   ├── tools.go        # декларативные инструменты (read_file/grep/glob/write_file)
│   ├── mcp.go          # MCP-клиент stdio (JSON-RPC 2.0), только L3
│   ├── *_test.go       # 98 юнит-проверок (политика, кодировки, инструменты, MCP…)
│   ├── fastagent.exe   # сборка windows/amd64 (в git НЕ хранится, *.exe в .gitignore)
│   ├── fastagent       # сборка linux/arm64 (для Pi5, тоже в .gitignore)
│   ├── README.md       # подробная документация FastAgent
│   └── FIELD-TEST.md   # чек-лист полевого теста и история прогонов
├── FieldKit/           # готовый комплект для тестирования (см. scripts/make-fieldkit.sh)
├── Data/               # Рабочая директория (создается автоматически)
│   ├── config.json     # Приоритетный список LLM-провайдеров (в .gitignore)
│   ├── config.example.json     # Образец для классического агента
│   ├── config.fast.example.json # Образец для FastAgent (без ключа)
│   ├── config.fast.json         # Рабочий конфиг FastAgent с ключом (в .gitignore!)
│   ├── firefox/        # Изолированный профиль Firefox (нулевой след)
│   ├── sessions/       # История диалогов и дампы сессий (*.json)
│   ├── sessions-fast/  # Сессии FastAgent
│   ├── logs/           # Дампы диагностики, журнал действий (actions_*.log), полевые прогоны
│   ├── reports/        # Итоговые Markdown-отчеты (REPORT_*.md)
│   └── downloads/      # Загрузки из браузера
├── tests/              # Входные файлы полевых сессий (field-L0.txt … field-L2-tools.txt)
├── Tools/
│   └── FirefoxPortable/  # Портативный браузер (firefox.exe)
├── bin/
│   ├── agent.bat       # Быстрый запуск агента из командной строки
│   └── ff-portable.bat # Запуск Firefox с изолированным профилем
├── scripts/
│   ├── build-fast-agent.sh      # сборка FastAgent (windows/amd64 + linux/arm64)
│   ├── make-fieldkit.sh         # сборка комплекта FieldKit/
│   ├── field-test-fastagent.bat # полевой тест: 8 сессий + самопроверки + -ask
│   └── install-firefox.bat      # Bootstrap установки Portable Firefox
├── run-firefox.bat     # Быстрый запуск браузера
├── run-agent.bat       # Быстрый запуск агента
├── START.bat           # Главный интерактивный пульт управления (Control Center)
├── RUN-FIELD-TEST.txt  # Пошаговая инструкция полевого теста FastAgent
├── .gitignore
├── LICENSE
└── ROADMAP.md          # История и этапы разработки
```

---

## Быстрый старт

### Требования

- **ОС:** Windows 7 / 8.1 / 10 / 11 / Server 2012+ (x64). FastAgent дополнительно собирается
  под Linux/arm64 (отладка и полевые прогоны на Raspberry Pi5) и Linux/amd64.
- **Сеть:** доступ к выбранному LLM-провайдеру (HTTPS / 443). Примеры эндпоинтов:
  - `Gemini` — `generativelanguage.googleapis.com`
  - `DeepSeek` — `api.deepseek.com`
  - `Groq` — `api.groq.com`
  - `OpenRouter` — `openrouter.ai`
  - `Local-Ollama` — любой хост в Tailscale/LAN (без внешнего интернета)
- **API-ключи:** чтобы включить fallback и дешёвые платные провайдеры, заполните список `providers` в `Data/config.json` (классический агент) или `Data/config.fast.json` (FastAgent).

### Приоритетный список провайдеров (`Data/config.json`)

Агент вызывает провайдеров по порядку списка — первый успешный ответ возвращается. При `429`/`503` (лимит) или отсутствии сети запрос автоматически уходит на следующий источник.

```json
{
  "providers": [
    { "name": "Gemini-Free",      "type": "gemini", "api_key": "AIzaSy...", "model": "gemini-2.5-flash" },
    { "name": "DeepSeek-Paid",    "type": "openai", "base_url": "https://api.deepseek.com/v1", "api_key": "sk-ds-...", "model": "deepseek-v4-flash" },
    { "name": "OpenRouter-Paid",  "type": "openai", "base_url": "https://openrouter.ai/api/v1", "api_key": "sk-or-...", "model": "anthropic/claude-3.5-haiku" },
    { "name": "Groq",             "type": "openai", "base_url": "https://api.groq.com/openai/v1", "api_key": "gsk_...", "model": "llama-3.3-70b-versatile" },
    { "name": "Local-Ollama-gpu2", "type": "openai", "base_url": "http://100.121.254.115:11434/v1", "api_key": "ollama", "model": "qwen3:8b" }
  ]
}
```

- `type`: `"gemini"` (нативный `generateContent`) или `"openai"` (стандарт `/v1/chat/completions` — DeepSeek, Groq, OpenRouter, Together AI, Ollama, vLLM, llama.cpp).
- Если `config.json` отсутствует, агент предложит ввести ключ и создаст одиночного провайдера `Gemini-Free`.
- Для локального Ollama достаточно передать `"api_key": "ollama"` — ключ не проверяется.

### Локальный режим (Ollama на сервере gpu2)

Ветка `feature/ollama-qwen3-8b-gpu2` настроена на чисто локальную работу: единственный провайдер — **Ollama на сервере `gpu2`** (Tailscale `100.121.254.115`), модель **`qwen3:8b`**. Облачные ключи не нужны, внешний интернет не требуется — нужен лишь доступ по Tailscale/LAN до `gpu2:11434`.

```json
{
  "providers": [
    { "name": "Local-Ollama-gpu2", "type": "openai", "base_url": "http://100.121.254.115:11434/v1", "api_key": "ollama", "model": "qwen3:8b" }
  ]
}
```

Проверить модель напрямую:

```bash
curl http://100.121.254.115:11434/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{"model":"qwen3:8b","messages":[{"role":"user","content":"Привет"}]}'
```

Список локальных моделей: `curl http://100.121.254.115:11434/api/tags`.

### Полевые испытания (USB → любой ПК)

**Что должно быть на флешке** (папка проекта как есть, не свежий `git clone`):

```
admin-stick/
├── START.bat              # запуск с флешки (любая буква диска)
├── bin\agent.bat          # лаунчер агента (exe → python fallback)
├── bin\check-ollama.bat   # проверка связи + автоподстройка конфига
├── Agent\agent.exe        # собранный бинарник (~5 МБ) — в git НЕ хранится!
├── Data\config.json       # создается/переключается автоматически
├── Data\config.pi.json          # шаблон: Raspberry Pi 192.168.11.111 (шлюз, LAN)
├── Data\config.pi-ts.json       # шаблон: Raspberry Pi 100.124.79.91 (шлюз, Tailscale)
├── Data\config.tailscale.json   # шаблон: Tailscale 100.121.254.115
├── Data\config.lan.json         # шаблон: LAN 192.168.11.87
├── scripts\check-ollama.ps1     # TCP-проверка порта Ollama (вызывается из .bat)
├── scripts\get-public-host.ps1  # резолвер публичного адреса из config.public.json
├── scripts\pi-ollama-gateway.py # шлюз для Pi (будит gpu2 по WoL + ретранслятор)
└── scripts\install-gateway.sh   # установка шлюза на Pi как systemd-сервиса
```

> ℹ️ Публичный адрес (сценарий C) больше **не зашит в `check-ollama.bat`**: он читается из `Data\config.public.json` через `scripts\get-public-host.ps1`. Сменился внешний IP — правим **один файл**. Можно указать и DDNS-имя (`http://dryzhyrook.duckdns.org:11434/v1`) — резолвер вернет имя, а `check-ollama.ps1` разрезолвит его через DNS.

> ⚠️ `Agent\agent.exe` и `Data\config.json` исключены из git (`*.exe`, `Data/config.json`). Копируйте папку целиком с собранным `agent.exe` (или пересоберите: `cd Agent && GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o agent.exe main.go`).

**Сценарий A — ПК в той же сети (дом/офис), Raspberry Pi работает 24/7** — рекомендуемый:

1. Один раз настройте Pi-шлюз: `sudo bash scripts/install-gateway.sh` (ставит systemd-сервис `ollama-gateway`, слушает `:11434`).
2. Pi принимает запрос, при необходимости **будит gpu2 по Wake-on-LAN** (MAC `04:d9:f5:ae:f1:76`), ждёт подъёма Ollama, **прогревает `qwen3:8b`** в VRAM и ретранслирует трафик на gpu2.
3. Флешка: `START.bat` → **[1]** → авто-проверка увидит Pi первым (`192.168.11.111`) и переключит конфиг на него. Агент отвечает, даже если gpu2 в этот момент был выключен (первый ответ — до ~5 мин на пробуждение).

**Сценарий B — любой ПК с интернетом (удалённо)**:

1. На таком ПК один раз установите [Tailscale](https://tailscale.com/download) (нужны права администратора) и войдите в свой аккаунт (`dryzhyrook`).
2. `START.bat` увидит Tailscale-адрес `100.121.254.115` (или Tailscale-адрес Pi `100.124.79.91`) и переключит конфиг на него.
3. Работает из любой точки мира (при отсутствии прямого соединения — через relay Tailscale).

**Сценарий C — удалённо БЕЗ Tailscale (проброс порта на роутере)**:

1. На домашнем роутере настройте проброс: **TCP 11434 → 192.168.11.111** (Pi). Внешний IP проверяется командой `curl -s https://ifconfig.me` и вписывается **только** в `Data\config.public.json` (`base_url`) — `check-ollama.bat` подхватит его сам.
2. Шлюз защищён токеном: для интернет-подключений требуется `Authorization: Bearer *** (агент шлёт его автоматически из `api_key`). LAN и Tailscale — доверенные сети, работают без токена. Токен лежит в `Data\config.public.json` (файл в .gitignore — секрет не попадает в git).
3. Проверка на флешке покажет `[*] Публичный <адрес>:11434 - адрес взят из Data\config.public.json`, затем `[OK]`.

> 🧰 **Обслуживание (сменился внешний IP или отвалился проброс)**: 1) на Pi: `curl -s https://ifconfig.me`; 2) обновить `base_url` в `Data\config.public.json`; 3) проверить, что на роутере правило проброса ведет на текущий LAN-адрес Pi (`TCP 11434 → 192.168.11.111`) и что `Data\config.public.json` не устарел; 4) проверить снаружи (пункт [5] на флешке или внешний сервис).

> ⚠️ Безопасность: не открывайте порт без токена! Без `AUTH_TOKEN` любой сможет гонять модели и будить gpu2. При смене токена обновите `Environment=AUTH_TOKEN` в сервисе на Pi (`sudo systemctl edit ollama-gateway` → `systemctl restart ollama-gateway`) и `api_key` в `Data\config.public.json`. Передача идёт по HTTP (не HTTPS) — токен виден в локальной сети, для домашнего использования приемлемо.

**Приоритет адресов в `check-ollama.bat`**: Raspberry Pi LAN (`192.168.11.111`) → Raspberry Pi Tailscale (`100.124.79.91`) → gpu2 Tailscale (`100.121.254.115`) → Публичный (адрес из `Data\config.public.json`) → gpu2 LAN (`192.168.11.87`). Pi-адреса всегда в приоритете: шлюз работает 24/7 и сам будит gpu2.

> 🧠 **Thinking-модели (`qwen3`, `ornith`)**: весь текст ответа может уйти в блок `reasoning`, и агент покажет пустоту. Поэтому в шаблонах локальных провайдеров стоит `"reasoning_effort": "none"` — Ollama 0.33+ тогда отвечает сразу (в тесте: 0.14 с вместо 1.06 с). Если поле убрать (или модель его не поддерживает), агент выведет `[reasoning] <текст размышлений>` вместо «Пустой ответ от модели».

**Проверка вручную**: пункт **[5]** в `START.bat` — покажет, какой адрес доступен, и переключит конфиг.

**Типичные нюансы на гостевом ПК**:

- Windows SmartScreen: «Подробнее → Выполнить в любом случае» (бинарник не подписан).
- Первый запрос к модели грузит её в VRAM 30–90 сек (таймаут агента 300 сек), дальше — быстро.
- LAN-адрес `192.168.11.87` (gpu2) и `192.168.11.111` (Pi) выдаются DHCP — закрепите оба резервированием на роутере, чтобы не «плыли».
- Для пробуждения gpu2 по WoL нужны: включённый Wake-on-LAN в BIOS/UEFI gpu2 и в настройках сетевой карты (Linux: `ethtool -s eth0 wol g`), питание gpu2 в режиме S5 (выключен, но под напряжением), Pi в той же LAN-сети.
- Если `gpu2` выключен и Pi-шлюз не установлен — агент покажет ошибку «все провайдеры недоступны».

### FastAgent: быстрый агент и комплект для тестирования

`FastAgent` — отдельный бинарник (ветка `feature/deepseek-fast-agent`): облачный DeepSeek
первым провайдером, локальная Ollama резервом, уровни доступа **L0–L3**, декларативные
инструменты и MCP-клиент. Подробно — [FastAgent/README.md](FastAgent/README.md).

**Запуск с флешки** — `START.bat`:

- **[6]** — чат с агентом: обычный или **по кейсу** (список `scenarios/*.json`, выбранный
  кейс грузит проверенные действия в системный промпт), живая работа (`/level`, `/diag`,
  `/report`, `/rag`, `/follow`, `/scenario`);
- **[7]** — полевой тест: 8 сессий (`field-L0.txt` … `field-L2-tools.txt`) + самопроверки
  `-policycheck`/`-selftest` + неинтерактивные `-ask`; всё складывается в один
  `Data/logs/field-test-<штамп>.txt` и печатается на экран;
- **[9]** — `doctor.bat`: полевая проверка комплекта (2–5 с) — скорость флешки, доступность
  провайдеров, запреты гостевой системы (RestrictRun, файрвол, прокси, AppLocker),
  целостность по `SHA256SUMS`, локаль/кодировка; отчёт «что сломано → как починить».

**Комплект для тестирования** — папка `FieldKit/` (собирается на Pi одной командой):

```bash
bash scripts/make-fieldkit.sh     # -> FieldKit/ с бинарниками, тестами и документацией
```

Внутри: `fastagent.exe` (windows/amd64), `fastagent-linux-arm64` (Pi5), образец конфига
`config.fast.example.json` **без ключа**, `README-FIRST.txt` (порядок действий), полный
README и `RUN-FIELD-TEST.txt`, тесты и прогонщик, `SHA256SUMS.txt`. Ключ DeepSeek не
копируется: на гостевом ПК конфиг уже лежит в `Data/config.fast.json` (он в `.gitignore`
и на флешке в рабочем виде). Для полевого режима «ключа на флешке нет» — `FA_API_KEY`
в окружении или `ask_key: true`: тогда ключ спрашивают в консоли и не записывают на диск
(см. [FastAgent/README.md](FastAgent/README.md)).

**Самопроверки на месте** (ничего не меняют, кроме журнала):

```bash
fastagent.exe -policycheck                 # вердикты политики: 26/26 OK
fastagent.exe -level 2 -selftest           # путь политика→подтверждение→журнал: 6/6 OK
fastagent.exe -level 1 -ask "Прочитай C:\Windows\win.ini инструментом read_file"
```

**Что прислать после теста**: `Data\logs\field-test-*.txt` (сводный), стенограммы
`field-L*-*.txt`, `field-ask-*.txt`, `field-policy-*.txt`, `field-selftest-*.txt` и
`actions_*.log`. Полный список ожиданий — [RUN-FIELD-TEST.txt](RUN-FIELD-TEST.txt).

Границы: в `--serve` инструменты и команды не выполняются (HTTP-режим только для диалога);
в `-ask` подтверждений нет, поэтому `write_file` и MCP там честно отклоняются.

### Запуск с флешки

1. Вставьте USB-накопитель в целевой ПК.
2. Запустите `START.bat` в корне флешки.
3. В меню выберите пункт **[1] Запустить Go-Агент**.
4. (По желанию) заполните `Data/config.json` списком провайдеров (см. выше).
5. Подтвердите автодиагностику при создании новой сессии.

---

## Интерактивные команды агента

| Команда | Описание |
|---------|----------|
| `/diag` | Повторный сбор системных метрик и отправка обновленного дампа модели |
| `/report` | Анализ всей сессии и формирование итогового отчета в `Data/reports/` |
| `exit` / `quit` | Сохранение истории сессии и корректное завершение работы |

Команды FastAgent (пункт **[6]** в `START.bat`):

| Команда | Описание |
|---------|----------|
| `/level N` | Сменить уровень L0–L3; повышение требует ввода `yes` |
| `/diag` | Снимок системы (L1+) и передача его модели |
| `/report` | Итоговый Markdown-отчёт в `Data/reports/REPORT_FAST_*.md` |
| `/rag ВОПРОС` | Слой знаний Jev (быстрый путь); `/rag graph ВОПРОС` — медленный граф LightRAG |
| `/follow on\|off` | Авто-продолжение после вывода команды |
| `/clear` | Очистить контекст |
| `exit` | Сохранить сессию в `Data/sessions-fast/` и выйти |

---

## Сборка из исходников

Компиляция классического агента под Windows (например, из-под Linux/macOS или другой машины разработки):

```bash
cd Agent
GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o agent.exe main.go
```

При успешной сборке размер `agent.exe` составит ~5,4 МБ (5 361 664 Б).

FastAgent (windows/amd64 + linux/arm64 для Pi5) и комплект для теста:

```bash
bash scripts/build-fast-agent.sh fast   # FastAgent/fastagent.exe + /tmp/fastagent-linux
bash scripts/make-fieldkit.sh           # FieldKit/ с бинарниками, тестами, документацией
cd FastAgent && go test ./...           # 105 проверок; go vet ./... — отдельно
```

Требования к сборке FastAgent: Go ≥ 1.21 (на Pi5 — go1.22.5 linux/arm64).
Кросс-компиляция из `FastAgent/` вручную:

```bash
cd FastAgent
GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o fastagent.exe .
GOOS=linux   GOARCH=arm64 go build -o fastagent .
```

---

## Пример отчета (`/report`)

Файл `Data/reports/REPORT_<SessionID>.md`:

```markdown
# Отчет о диагностике и ремонте ПК
**Сессия:** 2026-08-11_15-04_Work-PC
**Дата:** 2026-08-11 15:10

## 1. Первичные симптомы и обращение
Клиент обратился с жалобой на медленную работу системы и падение сетевого соединения.

## 2. Результаты автодиагностики и выявленные проблемы
- **CPU:** Intel Core i5-10400 @ 2.90GHz
- **RAM:** доступно 1.2 GB из 16 GB (высокое потребление)
- **Event Log:** ошибки EventID 10016 (DistributedCOM) и сбои службы DNS Client

## 3. Выполненные действия и команды
1. Сброс сетевого стека: `netsh winsock reset`
2. Очистка кэша DNS: `ipconfig /flushdns`
3. Оптимизация автозагрузки через PowerShell

## 4. Итоговый статус и рекомендации
Сетевое соединение стабильно. Рекомендовано увеличить свободное место на диске C: и провести Chkdsk.
```

---

## Безопасность и конфиденциальность

В репозиторий включен `.gitignore`, предотвращающий случайную публикацию персональных данных и API-ключей:

```gitignore
# Конфигурации и ключи (рабочие, с ключами)
Data/config.json
Data/config.public.json
Data/config.fast.json

# Данные сессий, снимки, журналы действий, отчёты
Data/sessions/*.json
Data/sessions-fast/*.json
Data/logs/*.txt
Data/logs/actions_*.log
Data/logs/field-*.txt
Data/reports/*.md

# Исполняемые файлы и артефакты Python
*.exe
FastAgent/fastagent
*.pyc
__pycache__/
```

> **Ключи.** `Data/config.fast.json` с API-ключом DeepSeek в git не попадает. Образец без
> ключа — `Data/config.fast.example.json`. В `FieldKit/` ключи тоже не копируются.
>
> **Бинарники.** `agent.exe` и `fastagent.exe`/`fastagent` исключены из версионного
> контроля: соберите локально (раздел «Сборка») или возьмите готовые из `FieldKit/`.

---

## Лицензия

Проект распространяется под лицензией [MIT](LICENSE). Вы можете свободно использовать, модифицировать и распространять этот инструмент в коммерческих и личных целях.
