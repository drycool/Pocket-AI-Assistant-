// FastAgent — быстрый портативный AI-агент для админской флешки.
//
// Отличия от Agent/main.go (старый агент не изменяется, работает параллельно):
//  1. СКОРОСТЬ: приоритет №1 — облачный DeepSeek по API-ключу (первый токен
//     обычно < 1 с), ответ читается стримингом (SSE) и печатается по мере
//     поступления. Локальная Ollama (gpu2 через Pi-шлюз) остаётся резервом:
//     включается автоматически, если облако недоступно (нет интернета, лимит).
//  2. РЕГУЛИРУЕМЫЙ УРОВЕНЬ ДОСТУПА (L0..L3): агент не просто советует команды,
//     он их выполняет — но строго в рамках выбранного уровня:
//     L0 "chat"  — команды не выполняются вообще (безопасно на чужом ПК);
//     L1 "read"  — только чтение, без спроса;
//     L2 "fix"   — любая команда, кроме опасных; белого списка нет, но каждая
//     команда выполняется только после подтверждения y/n (и пишется в журнал);
//     L3 "admin" — любые команды, включая опасные; подтверждение обязательно,
//     для «опасных» (format/diskpart/reg delete/...) — двойное. Полного
//     доверия без подтверждения нет ни на одном уровне.
//  3. ЖУРНАЛ ДЕЙСТВИЙ: каждое выполнение пишется в Data/logs/actions_<дата>.log
//     (JSON Lines) — видно, что и на каком уровне запускалось.
//
// Зависимостей нет: только стандартная библиотека Go.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// Конфигурация
// ---------------------------------------------------------------------------

// Provider — источник модели. Порядок в списке = приоритет (fallback вниз).
type Provider struct {
	Name            string       `json:"name"`
	Type            string       `json:"type"` // пока только "openai" (/v1/chat/completions)
	BaseURL         string       `json:"base_url"`
	APIKey          string       `json:"api_key"`
	Model           string       `json:"model"`
	ReasoningEffort string       `json:"reasoning_effort,omitempty"` // "none" отключает thinking (Ollama 0.33+, DeepSeek)
	Thinking        *ThinkingOpt `json:"thinking,omitempty"`         // {"type":"disabled"} — DeepSeek: ответ на ~0.4 с раньше
	MaxTokens       int          `json:"max_tokens,omitempty"`       // переопределяет общий лимит
}

// ThinkingOpt — параметр "thinking" для провайдеров DeepSeek-совместимого API.
// Проверено на api.deepseek.com: {"type":"disabled"} убирает reasoning целиком
// (0.71 с до первого токена против ~1.4 с и 80 чанков размышлений).
type ThinkingOpt struct {
	Type string `json:"type"` // "disabled" | "enabled"
}

type Config struct {
	AccessLevel          int          `json:"access_level"`            // 0..3
	FullAccess           bool         `json:"full_access"`             // клиент дал согласие: L3 + запись в системные каталоги
	AskKey               bool         `json:"ask_key"`                 // спрашивать ключ в консоли на каждый старт (полевой режим)
	Stream               bool         `json:"stream"`                  // SSE-стриминг ответа
	AutoFollowup         bool         `json:"auto_followup"`           // отдавать вывод команды модели
	ShowReasoning        bool         `json:"show_reasoning"`          // печатать "размышления" модели
	MaxTokens            int          `json:"max_tokens"`              // лимит ответа
	Temperature          float64      `json:"temperature"`             // 0 = детерминированно
	FirstTokenTimeoutSec int          `json:"first_token_timeout_sec"` // ожидание первого токена
	TotalTimeoutSec      int          `json:"total_timeout_sec"`       // общий таймаут запроса
	HistoryLimit         int          `json:"history_limit"`           // сколько сообщений истории держать
	WindowsEncoding      string       `json:"windows_encoding"`        // auto|cp866|cp1251|utf8|off — вывод команд Windows
	Providers            []Provider   `json:"providers"`
	Rag                  RagConfig    `json:"rag"`    // слой знаний (Jev/LightRAG); пусто = памяти нет
	MCP                  MCPConfig    `json:"mcp"`    // внешние инструменты (этап 10); пусто = только встроенные
	Remote               RemoteConfig `json:"remote"` // удалённая диагностика (этап R1); пусто = режим не настроен
}

func defaultConfig() Config {
	return Config{
		AccessLevel:          0,
		Stream:               true,
		AutoFollowup:         true,
		ShowReasoning:        false,
		MaxTokens:            900,
		Temperature:          0,
		FirstTokenTimeoutSec: 25,
		TotalTimeoutSec:      180,
		HistoryLimit:         10,
		WindowsEncoding:      "auto",
	}
}

// Message — сообщение в формате OpenAI-совместимого API.
// ToolCalls/ToolCallID нужны декларативным инструментам (этап 10): ассистент
// возвращает вызовы, а результаты уходят сообщениями role=tool.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ---------------------------------------------------------------------------
// Уровни доступа
// ---------------------------------------------------------------------------

const (
	L0Chat  = 0
	L1Read  = 1
	L2Fix   = 2
	L3Admin = 3
)

var levelLabels = map[int]string{
	L0Chat:  "L0/chat  — только диалог, команды не выполняются",
	L1Read:  "L1/read  — только чтение, без подтверждения",
	L2Fix:   "L2/fix   — любая команда, кроме опасных (каждая — с подтверждением оператора)",
	L3Admin: "L3/admin — любые команды, включая опасные (каждая с подтверждением; опасные — двойное)",
}

type Verdict int

const (
	VReadOnly   Verdict = iota // безопасное чтение (L1+)
	VNeedsYes                  // требует подтверждения y/n (L2+)
	VDangerous                 // требует двойного подтверждения (только L3)
	VForbidden                 // запрещено на этом уровне
	VNotAllowed                // вне текущего уровня (нужен уровень выше)
)

func (v Verdict) String() string {
	switch v {
	case VReadOnly:
		return "чтение"
	case VNeedsYes:
		return "изменение (подтверждение)"
	case VDangerous:
		return "ОПАСНО (двойное подтверждение)"
	case VNotAllowed:
		return "вне уровня (нужен L2+)"
	default:
		return "запрещено"
	}
}

var (
	// Группа 1: инструменты, у которых после имени обязателен пробел или конец строки.
	// Якорь (\s|$) обязателен: без него `w` совпадёт с `wscript`,
	// `tr` — с `truncate`, `file` — с `filetool` (реальная дыра, найдена на репетиции).
	reReadTools = regexp.MustCompile(`^(ipconfig|systeminfo|whoami|hostname|netstat|tasklist|ping|tracert|pathping|nslookup|arp|getmac|type|dir|tree|where|ver|vol|echo|gpresult|driverquery|uptime|uname|df|free|ls|cat|ss|journalctl|lscpu|lspci|lsblk|dmidecode|sensors|dmesg|nmcli|ethtool|systemd-analyze|which|whereis|id|who|last|w|ps|vmstat|iostat|hostnamectl|timedatectl|localectl|printenv|env|ifconfig|iwconfig|mount|grep|egrep|fgrep|findstr|more|less|head|tail|sort|uniq|wc|cut|tr|nl|du|stat|file|locate|find|dnsclientcache)(\s|$)`)

	reReadSafe = []*regexp.Regexp{
		reReadTools,
		regexp.MustCompile(`^route\s+print`), regexp.MustCompile(`^ip\s+(-[a-z0-9]+\s+)*(a|addr|address|r|route|link|l|neigh|rule|maddr)`),
		regexp.MustCompile(`^fsutil\s+(fsinfo|dirty|volume)`), regexp.MustCompile(`^chkdsk\s*$`),
		regexp.MustCompile(`^chkdsk\s+[a-z]:\s*/scan`), // онлайн-сканирование без изменений
		// `chkdsk /scan` без буквы диска — тоже только чтение (пробел в политике
		// нашла самопроверка политики `-policycheck`): раньше такая команда
		// проваливалась в «незнакомые» и блокировалась на L1/L2.
		regexp.MustCompile(`^chkdsk\s+/scan`),
		regexp.MustCompile(`^sfc\s+/verifyonly`),
		regexp.MustCompile(`^dism\s+/online\s+/cleanup-image\s+/scanhealth`),
		regexp.MustCompile(`^dism\s+/online\s+/cleanup-image\s+/checkhealth`),
		regexp.MustCompile(`^netsh\s+(wlan\s+show|interface\s+show|advfirewall\s+show|firewall\s+show|int\s+ip\s+show)`),
		regexp.MustCompile(`^sc\s+query`), regexp.MustCompile(`^schtasks\s+/query`),
		regexp.MustCompile(`^reg\s+query`), regexp.MustCompile(`^wmic\s`),
		regexp.MustCompile(`^powercfg\s+/(a|query|list)`), regexp.MustCompile(`^date\s+/t`),
		regexp.MustCompile(`^systemctl\s+(status|is-active|show)`), regexp.MustCompile(`^resolvectl\s+status`),
		regexp.MustCompile(`^smartctl\s+-[AaHh]`), regexp.MustCompile(`^crontab\s+-l`),
		// top только в batch-режиме: интерактивный top заблокирует агента
		regexp.MustCompile(`^top\s+-b`),
		regexp.MustCompile(`^net\s+(view|share)\s*$`), regexp.MustCompile(`^net\s+view\s`),
		// wevtutil qe/gl/el — чтение журналов; cl (очистка) вынесен в опасные
		regexp.MustCompile(`^wevtutil\s+(qe|gl|el)\b`),
		// PowerShell read-only глаголы
		regexp.MustCompile(`^(get|test|measure|select|show|resolve|compare|format-list|out-string)-`),
	}

	reFixAllowed = []*regexp.Regexp{
		regexp.MustCompile(`^ipconfig\s+/(flushdns|release|renew|registerdns)`),
		regexp.MustCompile(`^netsh\s+(winsock|int\s+ip|int\s+ipv4|interface)\s+reset`),
		regexp.MustCompile(`^netsh\s+int\s+ip\s+set\s+(address|dns)`),
		regexp.MustCompile(`^netsh\s+advfirewall\s+(firewall\s+)?set`),
		regexp.MustCompile(`^(restart|start|stop)-service\s`),
		regexp.MustCompile(`^sc\s+(start|stop|config)\s`),
		regexp.MustCompile(`^net\s+(start|stop)\s`),
		regexp.MustCompile(`^taskkill\s`),
		regexp.MustCompile(`^sfc\s+/scannow`),
		regexp.MustCompile(`^dism\s+/online\s+/cleanup-image\s+/restorehealth`),
		regexp.MustCompile(`^gpupdate(\s+/force)?\s*$`),
		regexp.MustCompile(`^chkdsk\s+[a-z]:\s*/[fr]`),
		regexp.MustCompile(`^clear-dnsclientservercache`), regexp.MustCompile(`^clear-recyclebin`),
		regexp.MustCompile(`^optimize-volume`), regexp.MustCompile(`^defrag\s`),
		regexp.MustCompile(`^powercfg\s+(-h\s+(on|off)|/setactive)`),
		regexp.MustCompile(`^w32tm\s+/resync`), regexp.MustCompile(`^nbtstat\s+-R`),
		regexp.MustCompile(`^sc\s+failure`),
		// Linux
		regexp.MustCompile(`^systemctl\s+(restart|start|stop|reload)\s`),
		regexp.MustCompile(`^(apt|apt-get)\s+(update|upgrade|-f\s+install)`),
		regexp.MustCompile(`^systemd-resolve\s+--flush-caches`), regexp.MustCompile(`^resolvectl\s+flush-caches`),
		regexp.MustCompile(`^ip\s+(addr|link)\s+(add|del|set|flush)`),
		regexp.MustCompile(`^drop_caches|^sync(\s|$)`),
	}

	reDanger = []*regexp.Regexp{
		// ВАЖНО: не `\bformat\b` — иначе PowerShell `Format-Table` в конвейере
		// считается опасным и read-only запросы журнала блокируются (найдено на репетиции).
		regexp.MustCompile(`(^|[;&|]\s*)format\s+[a-z]:`), regexp.MustCompile(`(^|[;&|]\s*)format\s+/`),
		regexp.MustCompile(`\bformat\.com\b`), regexp.MustCompile(`^diskpart`),
		regexp.MustCompile(`^bcdedit`), regexp.MustCompile(`^reg\s+(delete|add|import)`),
		regexp.MustCompile(`\bdel\s+/[fsq]`), regexp.MustCompile(`^(rd|rmdir)\s+/s`),
		regexp.MustCompile(`^remove-item\s.*-recurse`), regexp.MustCompile(`^rm\s+-[rf]{1,2}\s`),
		regexp.MustCompile(`^(takeown|icacls)\s.*(/grant|/f)`), regexp.MustCompile(`^cipher\s+/w`),
		regexp.MustCompile(`^vssadmin\s+delete`), regexp.MustCompile(`^wbadmin\s+delete`),
		regexp.MustCompile(`^wevtutil\s+cl`), // очистка журнала = уничтожение следов
		regexp.MustCompile(`^set-executionpolicy`), regexp.MustCompile(`^(new|add)-(localuser|localgroupmember)`),
		regexp.MustCompile(`^set-localuser`), regexp.MustCompile(`^enable-psremoting`),
		regexp.MustCompile(`^winrm(\s|$)`), regexp.MustCompile(`^schtasks\s+/create`),
		regexp.MustCompile(`^sc\s+delete`), regexp.MustCompile(`^wmic\s.*\bdelete\b`),
		regexp.MustCompile(`^(shutdown|restart-computer|stop-computer)`),
		regexp.MustCompile(`^net\s+user\s+\S+\s+\S+`),       // смена/создание учётки
		regexp.MustCompile(`^(mkfs|dd\s+if=|shred|wipefs)`), // Linux
		regexp.MustCompile(`^rm\s+-rf\s+/(\s|$)`), regexp.MustCompile(`^chmod\s+777\s+/`),
		regexp.MustCompile(`^useradd|^usermod|^passwd\s`), regexp.MustCompile(`^iptables\s+-F`),
		regexp.MustCompile(`^crontab\s+-r`), regexp.MustCompile(`^killall\s`),
		// find умеет запускать команды и удалять файлы
		regexp.MustCompile(`^(find|locate)\s.*\s-(exec|execdir|delete|ok)\b`),
		regexp.MustCompile(`\|\s*(bash|sh|zsh|cmd|powershell|pwsh|iex|invoke-expression)\b`), // конвейер в интерпретатор
		regexp.MustCompile(`^sed\s+-i`), regexp.MustCompile(`^awk\s.*>\s*\S`), regexp.MustCompile(`^xargs\s`),
	}

	// reShellWriteCmd — PowerShell-глаголы и cmd-let'ы, которые пишут файл.
	// Их нельзя пускать по белому списку чтения только потому, что команда
	// начинается с Get-*: `Get-Service | Out-File x` — это запись.
	reShellWriteCmd = regexp.MustCompile(`(^|[;&|]\s*)(out-file|set-content|add-content|tee-object|export-csv|export-clixml|new-item)\b`)
)

// unwrapShell снимает обёртки `powershell -c "..."` / `pwsh -Command "..."`.
// Возвращает внутреннюю команду и признак «непрозрачная нагрузка»
// (-EncodedCommand / -e): её нельзя разобрать, поэтому она всегда опасна.
//
// Регистр флагов не важен (`-Command` и `-command`), а вот текст скрипта
// возвращается КАК ЕСТЬ — по нему потом выполняется команда, поэтому менять
// его нельзя (дефект 13: ломали `$_` именно на пути выполнения).
func unwrapShell(c string) (inner string, opaque bool) {
	if !rePSWrapper.MatchString(c) {
		return "", false
	}
	loc := rePSCommandFlag.FindStringIndex(c)
	if loc == nil {
		// Флага -c/-command нет: разобрать нечего, но -e/-enc без него
		// всё равно непрозрачен (`powershell -EncodedCommand SQBFAFgA`).
		if rePSOpaqueFlag.MatchString(c) {
			return "", true
		}
		return "", false
	}
	// Непрозрачность проверяем только ДО -c/-Command: внутри кавычек может
	// встретиться что угодно (например `grep -e foo`), это не делает
	// команду непрозрачной.
	if rePSOpaqueFlag.MatchString(c[:loc[0]]) {
		return "", true
	}
	in := strings.TrimSpace(c[loc[1]:])
	in = strings.Trim(in, `"'`)
	return in, false
}

// shellWritesFile — пишет ли команда в файл через перенаправление (`>`, `>>`)
// или PowerShell-глагол записи. Смотрим только вне кавычек: `grep "a>b"` —
// чтение, а `grep a > b.txt` — запись, и разница видна только с учётом
// кавычек. `>nul`, `2>&1` и `>$null` записью не считаются: это подавление
// вывода, а не изменение файла.
func shellWritesFile(c string) bool {
	if reShellWriteCmd.MatchString(c) {
		return true
	}
	var quote byte
	for i := 0; i < len(c); i++ {
		ch := c[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		case ch == '>':
			j := i + 1
			if j < len(c) && c[j] == '>' {
				j++
			}
			for j < len(c) && (c[j] == ' ' || c[j] == '\t') {
				j++
			}
			if j < len(c) && c[j] == '&' { // 2>&1 — перенаправление потока
				i = j
				continue
			}
			start := j
			for j < len(c) && c[j] != ' ' && c[j] != '\t' && c[j] != ';' && c[j] != '&' && c[j] != '|' {
				j++
			}
			target := strings.Trim(strings.ToLower(c[start:j]), `"`)
			// Пустая цель — незаконченное перенаправление: считаем записью,
			// чтобы политика отказывала закрыто, а не открыто.
			if target == "nul" || target == "nul:" || target == "/dev/null" || target == "$null" {
				i = j
				continue
			}
			return true
		}
	}
	return false
}

// classify — центральная точка политики: что делать с командой на уровне level.
// Порядок проверок ВАЖЕН: сначала «опасное», затем «изменяющее», и только потом
// «чтение». Иначе `ipconfig /flushdns` поймается общим правилом `^ipconfig`
// и будет выполнен без подтверждения (регрессия закрыта тестом TestClassify).
func classify(cmd string, level int) Verdict {
	return classifyDepth(cmd, level, 0)
}

func classifyDepth(cmd string, level, depth int) Verdict {
	c := strings.ToLower(strings.TrimSpace(cmd))
	c = strings.TrimPrefix(c, "cmd /c ")
	c = strings.TrimPrefix(c, "cmd.exe /c ")
	// Повышение прав не отменяет политику: классифицируем саму команду
	// (`sudo ip addr` = чтение, `sudo rm -rf /` = опасно). Пароль sudo
	// неинтерактивно не запросится — команда просто упадёт.
	for _, p := range []string{"sudo -n ", "sudo ", "doas ", "runas "} {
		c = strings.TrimPrefix(c, p)
	}
	if c == "" {
		return VForbidden
	}

	// Обёртки разворачиваем и классифицируем внутреннюю команду по тем же правилам:
	// модель любит отдавать `powershell -c "Get-Service ..."`, и это не должно
	// блокироваться на L1, а `powershell -c "Remove-Item -Recurse"` — должно.
	if depth < 2 {
		if inner, opaque := unwrapShell(c); opaque {
			if level >= L3Admin {
				return VDangerous
			}
			return VForbidden
		} else if inner != "" && inner != c {
			return classifyDepth(inner, level, depth+1)
		}
	}

	for _, re := range reDanger {
		if re.MatchString(c) {
			if level >= L3Admin {
				return VDangerous
			}
			return VForbidden
		}
	}
	// Запись в файл через перенаправление — изменение, даже если сама команда
	// в белом списке чтения. Полевой тест 18.11.2026 это доказал: `echo
	// второй>C:\Users\Public\f.txt` сразу после отказа оператора на
	// write_file было классифицировано «чтение» и выполнено без подтверждения.
	if shellWritesFile(c) {
		if level >= L2Fix {
			return VNeedsYes
		}
		if level >= L1Read {
			return VNotAllowed
		}
		return VForbidden
	}
	for _, re := range reFixAllowed {
		if re.MatchString(c) {
			if level >= L2Fix {
				return VNeedsYes
			}
			if level >= L1Read {
				return VNotAllowed
			}
			return VForbidden
		}
	}
	for _, re := range reReadSafe {
		if re.MatchString(c) {
			if level >= L1Read {
				return VReadOnly
			}
			return VForbidden
		}
	}
	// Незнакомая команда. Политика «подтверждение каждой команды»: белый список
	// больше не решает, что ИСПОЛНЯТЬ, — он только отделяет чтение от изменения.
	// На L2+ любая неопасная команда выполняется после y/n оператора; на L1 —
	// отказ (только чтение), на L0 — запрет целиком.
	// На L0 запрет должен быть однозначным (VForbidden): иначе сообщение
	// «вне уровня, можно на L2» сбивает с толку, хотя на L0 не выполняется
	// вообще ничего. Расхождение нашла самопроверка `-policycheck`.
	if level >= L2Fix {
		return VNeedsYes
	}
	if level <= L0Chat {
		return VForbidden
	}
	return VNotAllowed
}

// ---------------------------------------------------------------------------
// Пути и состояние
// ---------------------------------------------------------------------------

var (
	baseDir     string
	dataDir     string
	sessionsDir string
	reportsDir  string
	logsDir     string
	configFile  string
	actionsLog  string
	// chatScenario — кейс, из которого агенту подгружены проверенные действия
	// (локальная «RAG-база»: на чужой машине памяти Jev нет, а команды нужны).
	chatScenario *scenario
)

// kitRootFrom — корень комплекта: каталог, рядом с которым лежит Data/ с
// конфигом (или образец конфига). Порядок кандидатов покрывает обе раскладки
// флешки:
//
//	плоская:    E:\admin-stick\fastagent.exe   (exe рядом с Data\)
//	репозиторий: <root>\FastAgent\fastagent.exe (exe в подкаталоге)
//	ярлык:      exe в другом месте, рабочий каталог — корень комплекта
//
// Дефект полевого прогона 08.12.2026: код брал только Dir(Dir(exe)), а для
// плоской раскладки это КОРЕНЬ ДИСКА (E:\). Агент искал E:\Data\config.fast.json,
// не находил, стартовал без провайдеров, и весь полевой тест падал на
// «[ERROR] В конфиге нет провайдеров» — при том что doctor показывал 11 OK:
// он проверял наличие файлов, но не то, что агент их находит.
// Возвращает "" — признаков комплекта нет.
func kitRootFrom(exeDir, wd string) string {
	cands := []string{exeDir, filepath.Dir(exeDir)}
	if wd != "" {
		cands = append(cands, wd)
	}
	for _, c := range cands {
		if c == "" || c == "." {
			continue
		}
		if isKitRoot(c) {
			return c
		}
	}
	return ""
}

// isKitRoot — в каталоге есть признаки комплекта. Проверяем конфиг, а не
// просто каталог Data: каталог Data агент создаёт себе сам, и если считать его
// признаком, первый неудачный запуск навсегда закреплял неверный корень
// (именно так E:\Data появился на флешке и следующие запуски уже не могли
// исправиться).
func isKitRoot(dir string) bool {
	for _, rel := range []string{
		filepath.Join("Data", "config.fast.json"),
		filepath.Join("Data", "config.example.json"),
		filepath.Join("Data", "config.fast.example.json"),
		"config.fast.example.json",
	} {
		if st, err := os.Stat(filepath.Join(dir, rel)); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func initPaths() {
	exe, err := os.Executable()
	if err != nil {
		exe, _ = filepath.Abs(".")
	}
	exeDir := filepath.Dir(exe)
	wd, _ := os.Getwd()
	if root := kitRootFrom(exeDir, wd); root != "" {
		baseDir = root
	} else {
		// запуск не со флешки (например, из /tmp при отладке): Data рядом с exe
		baseDir = exeDir
	}
	dataDir = filepath.Join(baseDir, "Data")
	sessionsDir = filepath.Join(dataDir, "sessions-fast")
	reportsDir = filepath.Join(dataDir, "reports")
	logsDir = filepath.Join(dataDir, "logs")
	configFile = filepath.Join(dataDir, "config.fast.json")
	actionsLog = filepath.Join(logsDir, "actions_"+time.Now().Format("2006-01-02")+".log")

	for _, d := range []string{sessionsDir, reportsDir, logsDir} {
		_ = os.MkdirAll(d, 0o755)
	}
}

func loadConfig() Config {
	cfg := defaultConfig()
	data, err := os.ReadFile(configFile)
	if err != nil {
		fmt.Printf("[!] Нет %s — беру значения по умолчанию (уровень L0, провайдеров нет).\n", configFile)
		fmt.Println("    Образец: Data/config.fast.example.json")
		return cfg
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		fmt.Printf("[ERROR] %s: %v\n", configFile, err)
		os.Exit(2)
	}
	if cfg.MaxTokens == 0 {
		cfg.MaxTokens = 900
	}
	if cfg.FirstTokenTimeoutSec == 0 {
		cfg.FirstTokenTimeoutSec = 25
	}
	if cfg.TotalTimeoutSec == 0 {
		cfg.TotalTimeoutSec = 180
	}
	if cfg.HistoryLimit == 0 {
		cfg.HistoryLimit = 10
	}
	return cfg
}

// ---------------------------------------------------------------------------
// Журнал действий
// ---------------------------------------------------------------------------

func logAction(level int, cmd string, verdict Verdict, approved bool, exitCode int, out string) {
	entry := map[string]any{
		"ts":        time.Now().Format(time.RFC3339),
		"level":     level,
		"cmd":       cmd,
		"verdict":   verdict.String(),
		"approved":  approved,
		"exit_code": exitCode,
		"output":    truncate(out, 2000),
		"host":      hostname(),
	}
	line, _ := json.Marshal(entry)
	f, err := os.OpenFile(actionsLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return h
}

// truncate обрезает вывод до n БАЙТ, сохраняя НАЧАЛО и КОНЕЦ, и строго по
// границе руны: иначе на стыке появлялся «битый» символ (U+FFFD).
//
// Почему не только начало (дефект 18, прогон 8). У долгих команд итог печатается
// ПОСЛЕДНИМ: у sfc — «Проверка 100% завершена. Защита ресурсов Windows не
// обнаружила нарушений целостности.», у DISM — «Восстановление выполнено
// успешно.». Отрезая хвост, агент отдавал модели и в отчёт только служебные
// строки и прогресс — и вердикт команды терялся. В прогоне 8 из-за этого модель
// не увидела итог sfc (4 минуты работы) и была вынуждена просить CBS-лог.
// Поэтому хвост получает 2/3 бюджета, а начало — 1/3.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n < 32 { // слишком маленький лимит для двух частей и пометки
		return s[:runeFloor(s, n)]
	}
	tailBytes := n * 2 / 3
	headEnd := runeFloor(s, n-tailBytes)
	tailStart := runeCeil(s, len(s)-tailBytes)
	if tailStart < headEnd {
		tailStart = headEnd
	}
	head, tail := s[:headEnd], s[tailStart:]
	dropped := len(s) - len(head) - len(tail)
	return head + fmt.Sprintf("\n…[пропущено %d симв. середины — итог команды в конце]…\n", dropped) + tail
}

// runeFloor — индекс не больше n, стоящий на границе руны (резать не выше).
func runeFloor(s string, n int) int {
	if n >= len(s) {
		return len(s)
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}

// runeCeil — индекс не меньше n, стоящий на границе руны (резать не ниже).
func runeCeil(s string, n int) int {
	if n <= 0 {
		return 0
	}
	for n < len(s) && !utf8.RuneStart(s[n]) {
		n++
	}
	return n
}

// ---------------------------------------------------------------------------
// Права процесса (Windows): без повышения DISM/SFC/CHKDSK падают с кодом 740
// (ERROR_ELEVATION_REQUIRED). Проверяем не по названиям групп (они локализованы
// — «Администраторы» / «Administrators»), а по SID уровня целостности:
//   S-1-16-16384 — System, S-1-16-12288 — High (процесс повышен),
//   S-1-16-8192  — Medium (обычное окно), S-1-16-4096 — Low.
// ---------------------------------------------------------------------------

var (
	reIntegritySID = regexp.MustCompile(`S-1-16-\d+`)
	reElevation    = regexp.MustCompile(`(?i)(error:?\s*0*740\b|elevated permissions are required|` +
		`требуются права администратора|запустите командную строку от имени администратора|` +
		`you must be an administrator|requires? elevation)`)
)

// probePrivileges сообщает (повышен ли процесс, удалось ли определить).
func probePrivileges() (elevated bool, known bool) {
	if runtime.GOOS != "windows" {
		return os.Geteuid() == 0, true
	}
	out, code, err := runCommand("whoami /groups", 20*time.Second)
	if err != nil || code != 0 {
		return false, false
	}
	for _, sid := range reIntegritySID.FindAllString(out, -1) {
		switch sid {
		case "S-1-16-16384", "S-1-16-12288":
			return true, true
		case "S-1-16-8192", "S-1-16-4096", "S-1-16-2048":
			return false, true
		}
	}
	return false, false
}

// isElevationError распознаёт ошибку «нужны права администратора» в выводе
// команды (DISM печатает «Error: 740 ... Elevated permissions are required»).
func isElevationError(out string) bool {
	return reElevation.MatchString(out)
}

// ---------------------------------------------------------------------------
// HTTP-клиент: стриминг (SSE) + обычный запрос
// ---------------------------------------------------------------------------

type openAIRequest struct {
	Model           string       `json:"model"`
	Messages        []Message    `json:"messages"`
	Stream          bool         `json:"stream,omitempty"`
	MaxTokens       int          `json:"max_tokens,omitempty"`
	Temperature     *float64     `json:"temperature,omitempty"`
	ReasoningEffort string       `json:"reasoning_effort,omitempty"`
	Thinking        *ThinkingOpt `json:"thinking,omitempty"`
	Tools           []ToolDef    `json:"tools,omitempty"`
	ToolChoice      string       `json:"tool_choice,omitempty"`
}

type openAIChunk struct {
	Choices []struct {
		Delta struct {
			Content    string `json:"content"`
			Reasoning  string `json:"reasoning_content"`
			Reasoning2 string `json:"reasoning"`
			ToolCalls  []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		Message struct {
			Content   string `json:"content"`
			Reasoning string `json:"reasoning_content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

var httpClient = &http.Client{
	Transport: &http.Transport{
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  false,
	},
}

// Статистика последнего ответа для строки [v]: сколько символов ушло в
// "размышления" и сколько времени они заняли (по умолчанию скрыты).
var (
	lastReasoningChars int
	lastReasoningDur   time.Duration
)

func endpoint(p Provider) string {
	base := strings.TrimRight(p.BaseURL, "/")
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	return base + "/chat/completions"
}

// chatStream отправляет запрос и стримит ответ. Возвращает текст, вызовы
// инструментов (если модель их запросила) и время до первого токена.
// onDelta вызывается на каждый фрагмент текста (печать в реальном времени).
//
// Tool calling (этап 10): декларации инструментов уходят в поле tools, а
// вызовы приходят в delta.tool_calls кусками — name один раз, arguments
// построчно. Собираем их по index до целого вызова. Если провайдер tools не
// умеет, sendMessage повторит запрос без них, и модель вернёт конверт
// ```tool ...``` (запасной путь в tools.go).
func chatStream(p Provider, msgs []Message, cfg Config, tools []ToolDef, onDelta func(string)) (string, []ToolCall, time.Duration, error) {
	temp := cfg.Temperature
	body := openAIRequest{
		Model:           p.Model,
		Messages:        msgs,
		Stream:          cfg.Stream,
		MaxTokens:       pickInt(p.MaxTokens, cfg.MaxTokens),
		Temperature:     &temp,
		ReasoningEffort: p.ReasoningEffort,
		Thinking:        p.Thinking,
		Tools:           tools,
	}
	if len(tools) > 0 {
		body.ToolChoice = "auto"
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", nil, 0, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.TotalTimeoutSec)*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(p), bytes.NewReader(payload))
	if err != nil {
		return "", nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	req.Header.Set("Accept", "text/event-stream")

	// Таймер «первого токена»: если модель молчит дольше N секунд — рвём запрос
	// и уходим на следующий провайдер (важно для быстрого fallback).
	firstToken := time.AfterFunc(time.Duration(cfg.FirstTokenTimeoutSec)*time.Second, cancel)

	start := time.Now()
	resp, err := httpClient.Do(req)
	if err != nil {
		firstToken.Stop()
		return "", nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		firstToken.Stop()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", nil, 0, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if !cfg.Stream {
		firstToken.Stop()
		var chunk openAIChunk
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err := json.Unmarshal(raw, &chunk); err != nil {
			return "", nil, 0, err
		}
		if chunk.Error != nil {
			return "", nil, 0, fmt.Errorf("API: %s", chunk.Error.Message)
		}
		if len(chunk.Choices) == 0 {
			return "", nil, 0, fmt.Errorf("ответ без choices")
		}
		var calls []ToolCall
		for _, tc := range chunk.Choices[0].Message.ToolCalls {
			calls = append(calls, ToolCall{
				ID:       tc.ID,
				Type:     firstNonEmpty(tc.Type, "function"),
				Function: ToolFunction{Name: tc.Function.Name, Arguments: tc.Function.Arguments},
			})
		}
		text := strings.TrimSpace(chunk.Choices[0].Message.Content)
		if text == "" && len(calls) == 0 {
			// Ответа нет — отдаем размышления, чтобы оператор не видел пустоту.
			text = strings.TrimSpace(chunk.Choices[0].Message.Reasoning)
			if text != "" {
				text = "[reasoning] " + text
			}
		}
		if text == "" && len(calls) == 0 {
			return "", nil, 0, fmt.Errorf("пустой ответ модели")
		}
		return text, calls, 0, nil
	}

	// Стриминг. ВАЖНО: content и reasoning_content — разные потоки.
	// DeepSeek/deepseek-flash сначала отдаёт сотни чанков reasoning_content
	// (по-английски!), и если печатать их вживую, оператор видит «шёпот модели»
	// вместо ответа, а ttft считается неверно. Печатаем ТОЛЬКО content;
	// размышления копим и пускаем в дело лишь если content так и не пришёл
	// (или если оператор включил show_reasoning).
	var content, reasoning strings.Builder
	var ttft, ttftReason time.Duration
	accs := map[int]*toolCallAcc{}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var chunk openAIChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Error != nil {
			firstToken.Stop()
			return content.String(), finishToolCalls(accs), ttft, fmt.Errorf("API: %s", chunk.Error.Message)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		d := chunk.Choices[0].Delta

		for _, tc := range d.ToolCalls {
			acc := accs[tc.Index]
			if acc == nil {
				acc = &toolCallAcc{}
				accs[tc.Index] = acc
			}
			if tc.ID != "" {
				acc.id = tc.ID
			}
			if tc.Type != "" {
				acc.typ = tc.Type
			}
			if tc.Function.Name != "" {
				acc.name = tc.Function.Name
			}
			acc.args.WriteString(tc.Function.Arguments)
		}

		if piece := firstNonEmpty(d.Reasoning, d.Reasoning2); piece != "" {
			if ttftReason == 0 {
				ttftReason = time.Since(start)
				firstToken.Stop() // провайдер жив: снимаем таймер «первого токена»
			}
			reasoning.WriteString(piece)
			if cfg.ShowReasoning && onDelta != nil {
				onDelta(piece)
			}
		}
		if d.Content != "" {
			if ttft == 0 {
				ttft = time.Since(start)
				firstToken.Stop()
			}
			content.WriteString(d.Content)
			if onDelta != nil {
				onDelta(d.Content)
			}
		}
	}
	firstToken.Stop()
	calls := finishToolCalls(accs)
	if err := scanner.Err(); err != nil && content.Len() == 0 && reasoning.Len() == 0 && len(calls) == 0 {
		return "", nil, 0, err
	}
	if content.Len() == 0 {
		if len(calls) > 0 {
			// Чистый tool call без текста — это не ошибка: модель просит
			// инструмент и ждёт результата.
			return "", calls, ttft, nil
		}
		if r := strings.TrimSpace(reasoning.String()); r != "" {
			// Всё ушло в размышления — отдаем их, но без стриминга в консоль.
			lastReasoningChars = len([]rune(r))
			lastReasoningDur = ttftReason
			return "[reasoning] " + r, nil, ttftReason, nil
		}
		return "", nil, 0, fmt.Errorf("пустой ответ модели")
	}
	lastReasoningChars = len([]rune(reasoning.String()))
	lastReasoningDur = ttftReason
	return content.String(), calls, ttft, nil
}

// toolCallAcc — накопитель потокового tool_calls по index.
type toolCallAcc struct {
	id, typ, name string
	args          strings.Builder
}

// finishToolCalls собирает куски в целые вызовы в порядке index (индекс задаёт
// модель; порядок прихода кусков — нет).
func finishToolCalls(accs map[int]*toolCallAcc) []ToolCall {
	idx := make([]int, 0, len(accs))
	for i := range accs {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	var out []ToolCall
	for _, i := range idx {
		a := accs[i]
		if a.name == "" {
			continue
		}
		id := a.id
		if id == "" {
			id = fmt.Sprintf("call_%d_%d", time.Now().UnixNano(), i)
		}
		out = append(out, ToolCall{
			ID:       id,
			Type:     firstNonEmpty(a.typ, "function"),
			Function: ToolFunction{Name: a.name, Arguments: a.args.String()},
		})
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func pickInt(a, b int) int {
	if a > 0 {
		return a
	}
	return b
}

// sendMessage — fallback по провайдерам: первый успешный побеждает.
// Если провайдер не знает tools API (HTTP 400/422), запрос повторяется без
// деклараций: модель вернёт конверт ```tool ...```, и путь инструментов
// продолжает работать. Иначе «нет tools» означало бы «нет инструментов».
func sendMessage(cfg Config, msgs []Message, tools []ToolDef, onDelta func(string)) (string, []ToolCall, Provider, time.Duration, error) {
	var errs []string
	for i, p := range cfg.Providers {
		if strings.TrimSpace(p.Model) == "" || strings.TrimSpace(p.BaseURL) == "" {
			continue
		}
		text, calls, ttft, err := chatStream(p, msgs, cfg, tools, onDelta)
		if err != nil && len(tools) > 0 && toolsUnsupported(err) {
			fmt.Printf("\n[tools] %s не принял tools API (%v) → повтор без деклараций, через конверт\n", p.Name, err)
			text, calls, ttft, err = chatStream(p, msgs, cfg, nil, onDelta)
		}
		if err == nil {
			return text, calls, p, ttft, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %v", p.Name, err))
		if i < len(cfg.Providers)-1 {
			fmt.Printf("\n[fallback] %s недоступен (%v) → следующий провайдер\n", p.Name, err)
		}
	}
	return "", nil, Provider{}, 0, fmt.Errorf("все провайдеры недоступны: %s", strings.Join(errs, " | "))
}

// toolsUnsupported — ошибка «этот провайдер не знает поле tools». Значения
// кода мало: 400 бывает и по другим причинам, поэтому смотрим ещё и текст.
func toolsUnsupported(err error) bool {
	s := strings.ToLower(err.Error())
	code := strings.Contains(s, "http 400") || strings.Contains(s, "http 422") || strings.Contains(s, "http 404")
	return code && (strings.Contains(s, "tool") || strings.Contains(s, "function"))
}

// ---------------------------------------------------------------------------
// Выполнение команд на гостевом ПК
// ---------------------------------------------------------------------------

// commandTimeout — пер-командный таймаут. Обычной команде 120 с с запасом
// хватает, но sfc /scannow, dism /restorehealth и chkdsk работают минутами
// (на живом ПК это 5–40 мин). С общим таймаутом 120 с они гарантированно
// обрывались бы строкой «[timeout]», то есть данные по ним получить было
// нельзя вообще — ровно та дырка в покрытии, которую не удавалось закрыть
// четыре прогона подряд (прогоны 3–7: оператор всё подтверждал, но команду
// никто не предлагал либо она не успевала доработать).
func commandTimeout(cmd string) time.Duration {
	c := strings.ToLower(strings.TrimSpace(cmd))
	// Обёртки снимаем: `cmd /c "sfc /scannow"` и `powershell -c "dism …"`
	// должны получить длинный таймаут, а не 120 с (иначе обрыв на первой минуте).
	if inner, opaque := unwrapShell(c); inner != "" && !opaque {
		c = strings.TrimSpace(inner)
	}
	for _, p := range []string{"cmd /c ", "cmd.exe /c "} {
		c = strings.TrimPrefix(c, p)
	}
	c = strings.Trim(strings.TrimSpace(c), `"'`)
	for _, p := range []string{"sfc ", "dism ", "chkdsk", "vssadmin", "cleanmgr", "compact /c"} {
		if strings.HasPrefix(c, p) {
			return 45 * time.Minute
		}
	}
	return 120 * time.Second
}

func runCommand(cmd string, timeout time.Duration) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var c *exec.Cmd
	var tmpFile string
	if runtime.GOOS == "windows" {
		if isPowerShellCommand(cmd) {
			// Скрипт передаём через -EncodedCommand (Base64/UTF-16LE): внешняя
			// оболочка не раскроет `$переменные` и не съест кавычки. Обёртку
			// вида `powershell -Command "..."`, которую добавляет сама модель,
			// снимаем — иначе получается вторая оболочка (дефект 13).
			script, _ := execScript(cmd)
			c = exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive",
				"-EncodedCommand", encodePowerShellScript(script))
		} else {
			// Нативные утилиты (systeminfo, ipconfig, wmic, sc, netsh, findstr)
			// запускаем через cmd.exe, переключая кодовую страницу консоли:
			// под chcp 65001 они теряют кириллицу, подменяя её на '?'.
			f, err := os.CreateTemp("", "fastagent-*.cmd")
			if err != nil {
				return "", -1, err
			}
			tmpFile = f.Name()
			if _, err := f.WriteString(buildCmdFile(cmd, detectedConsoleCP(), 65001)); err != nil {
				f.Close()
				return "", -1, err
			}
			f.Close()
			c = exec.CommandContext(ctx, "cmd", "/c", tmpFile)
		}
	} else {
		c = exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	}
	if tmpFile != "" {
		defer os.Remove(tmpFile)
	}
	c.Env = append(os.Environ(), "PYTHONIOENCODING=utf-8")
	out, err := c.CombinedOutput()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			code = -1
		}
		if ctx.Err() == context.DeadlineExceeded {
			return finalizeOutput(out) + "\n[timeout] команда прервана по таймауту", code, nil
		}
	}
	return finalizeOutput(out), code, nil
}

// reCmdBlock берёт ТОЛЬКО блоки с языком. Раньше метка была необязательной, и
// блок без метки тоже считался командами — а модель цитирует так вывод: в
// полевом прогоне 18.11.2026 она показала содержимое win.ini в блоке без метки,
// и каждая строка файла (`[fonts]`, `MAPI=1`) ушла на исполнение. На L1 их
// отсёк белый список, но на L3 цитата чужого файла — это исполнение его строк
// через cmd: путь инъекции. Метка языка — и есть различие между «приложи
// команды» и «покажи текст», поэтому без метки не исполняется ничего.
var reCmdBlock = regexp.MustCompile("(?ms)```(?:cmd|bat|powershell|pwsh|ps1|bash|sh|shell|console)[ \\t]*\\n(.*?)```")

// reManualBlock — блок «человеку, не агенту». Полевой прогон 19.11.2026 (GIGA, L1)
// показал, зачем он нужен: модель давала `bcdboot C:\Windows /f UEFI` как команду
// «оператору вручную, от администратора», оболочка исполняла блок, получала отказ
// и возвращала его модели новой репликой — 33 отказа на команды, которые сам агент
// выполнять не собирался. Метка `cmd-manual` (и синонимы) означает: показать,
// но НЕ исполнять.
// Открывающая и закрывающая метки — по правилам Markdown, с начала строки:
// иначе «```cmd-manual», упомянутый в тексте, съел бы следующий блок.
var reManualBlock = regexp.MustCompile("(?ms)^[ \\t]*```(?:cmd-manual|manual|for-operator|human)[ \\t]*\\n.*?^[ \\t]*```[ \\t]*$")

// extractCommands достаёт команды из блоков кода вида ```cmd ... ```.
// Блок без метки языка — цитата, а не задание: см. комментарий у reCmdBlock.
// Блок с меткой `cmd-manual` — инструкция человеку: вырезается до разбора.
func extractCommands(answer string) []string {
	answer = reManualBlock.ReplaceAllString(answer, "")
	var cmds []string
	for _, m := range reCmdBlock.FindAllStringSubmatch(answer, -1) {
		for _, line := range strings.Split(m[1], "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "rem ") {
				continue
			}
			if strings.HasPrefix(line, "::") {
				continue
			}
			cmds = append(cmds, line)
		}
	}
	return cmds
}

func confirm(reader lineReader, prompt string, word string) bool {
	fmt.Print(prompt)
	line, err := reader.ReadString('\n')
	if err != nil {
		return false
	}
	// Ctrl+C на вопросе «выполнить?» — это «нет», а не выход из программы:
	// иначе оператор терял бы сессию, отвечая «нет» привычным сочетанием.
	if ctrlCLine(line) {
		printCtrlCHint()
		return false
	}
	return strings.EqualFold(strings.TrimSpace(line), word)
}

var reYesNo = regexp.MustCompile(`(?ms)^\s*(?:команда|command)\s*:\s*(.+)$`)

// ---------------------------------------------------------------------------
// Сессии
// ---------------------------------------------------------------------------

func saveSession(file, id string, history []Message) {
	payload := map[string]any{
		"session_id": id,
		"updated_at": time.Now().Format(time.RFC3339),
		"level":      currentLevel,
		"history":    history,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err == nil {
		_ = os.Rename(tmp, file)
	}
}

var currentLevel int

// toolsEnabled — включены ли декларативные инструменты. В HTTP-режиме (--serve)
// выключены: сервер честно не исполняет ничего, что просит модель.
var toolsEnabled bool

// ---------------------------------------------------------------------------
// main
// ---------------------------------------------------------------------------

func main() {
	cfg := Config{}
	levelFlag := flag.Int("level", -1, "уровень доступа 0..3 (переопределяет config)")
	cfgFlag := flag.String("config", "", "путь к config.fast.json")
	diagFlag := flag.Bool("diag", false, "сразу собрать диагностику гостевого ПК (нужен L1+)")
	policyFlag := flag.Bool("policycheck", false,
		"самопроверка политики доступа: вердикты по уровням для набора команд (команды НЕ выполняются)")
	selfTestFlag := flag.Bool("selftest", false,
		"самопроверка пути выполнения: попытки команд через политику+подтверждение (выполняется только чтение)")
	serveFlag := flag.Bool("serve", false,
		"запустить встроенный HTTP-сервер с Web UI (этап 9; команды в этом режиме не выполняются)")
	portFlag := flag.Int("port", 8888, "порт встроенного сервера (--serve)")
	tokenFlag := flag.String("token", "", "токен доступа к встроенному серверу (без него — только localhost)")
	askFlag := flag.String("ask", "", "задать один вопрос, выполнить инструменты и выйти (без REPL)")
	pathsFlag := flag.Bool("paths", false,
		"показать, где агент ищет Data/ и config.fast.json, и выйти (проверка доктора и поля)")
	brokerFlag := flag.Bool("broker", false,
		"запустить брокер удалённой диагностики (этап R1: гость звонит сюда, оператор держит ключи)")
	brokerAddr := flag.String("broker-addr", "127.0.0.1:8866", "адрес брокера host:port (--broker)")
	brokerSecret := flag.String("broker-secret", "",
		"секрет операторских ручек брокера (обязателен, если слушаем не localhost)")
	ticketExe := flag.String("ticket-exe", "",
		"exe, который брокер отдаёт файлом-билетом /fa/ticket/<код>.exe")
	linkFlag := flag.Bool("link", false,
		"гостевая сторона: подключиться к брокеру по коду из имени файла и исполнять только чтение")
	brokerURLFlag := flag.String("broker-url", "",
		"адрес брокера для -link/-remote (переопределяет remote.broker_url из конфига)")
	remoteFlag := flag.String("remote", "",
		"оператор: new — создать сессию с файлом-билетом; list — выбрать ждущего гостя; <6 hex> — по коду")
	remoteCmdFlag := flag.String("remote-cmd", "",
		"оператор: одна команда для -remote new, без REPL (например, \"diag\")")
	plainFlag := flag.Bool("plain", false,
		"оператор: обычная консоль команд вместо меню R5")
	scenarioFlag := flag.String("scenario", "",
		"сценарий из scenarios/: в меню оператора — регламент, в чате агента — проверенные действия")
	memoryDirFlag := flag.String("memory-dir", os.Getenv("JEV_MEMORY_DIR"),
		"R4: корпус памяти Jev для уроков сессии (по умолчанию JEV_MEMORY_DIR; пусто — только txt-архив)")
	reindexFlag := flag.Bool("reindex", false,
		"R4: после записи уроков пересобрать FTS5 и вектора памяти (нужны python3 и scripts Jev)")
	jevDirFlag := flag.String("jev-dir", firstNonEmpty(os.Getenv("JEV_HOME"), "/home/dry/Jev"),
		"R4: каталог Jev со scripts/ (для -reindex)")
	flag.Parse()

	initPaths()
	if *policyFlag {
		// Детерминированная проверка политики прямо на гостевом ПК: не зависит
		// от того, какие команды предложит модель (см. policycheck.go).
		ensureUTF8Console()
		os.Exit(runPolicyCheck())
	}
	if *cfgFlag != "" {
		configFile = *cfgFlag
		actionsLog = filepath.Join(logsDir, "actions_"+time.Now().Format("2006-01-02")+".log")
	}
	if *pathsFlag {
		// Печатается до чтения конфига и без обращения к модели: доктор и полевой
		// тест должны видеть, куда агент смотрит, ещё до вопроса о ключе.
		ensureUTF8Console()
		cfgThere := "no"
		if st, err := os.Stat(configFile); err == nil && !st.IsDir() {
			cfgThere = "yes"
		}
		fmt.Printf("base=%s\ndata=%s\nconfig=%s\nconfig_exists=%s\n",
			baseDir, dataDir, configFile, cfgThere)
		if cfgThere == "no" {
			os.Exit(3)
		}
		os.Exit(0)
	}
	cfg = loadConfig()
	sessionCfg = cfg
	setEncodingMode(cfg.WindowsEncoding)
	ensureUTF8Console()
	if *levelFlag >= 0 && *levelFlag <= 3 {
		cfg.AccessLevel = *levelFlag
	}
	currentLevel = cfg.AccessLevel
	// full_access — явное согласие клиента, записанное в конфиг НА САМОМ госте.
	// Включает L3 (в том числе удалённо) и снимает защиту системных каталогов от
	// записи. По сети этот ключ включить нельзя: конфиг читается локально, а
	// значит согласие даётся владельцем машины, а не оператором.
	if cfg.FullAccess {
		fullAccessEnabled = true
		if currentLevel < L3Admin {
			currentLevel = L3Admin
		}
		fmt.Println("[!] full_access: согласие клиента — уровень L3, запись в системные каталоги разрешена.")
	}

	// Файл-билет: имя fastagent-<код>.exe — это уже команда «я гость». Без
	// этого обещанный двойной щёлчок по билету открывал обычный агент, и связь
	// не поднималась (дефект живого прогона R3 18.11.2026).
	if !*linkFlag && *remoteFlag == "" && !*brokerFlag && !*serveFlag &&
		!*policyFlag && !*selfTestFlag && !*diagFlag && remoteCodeFromExe(os.Args[0]) != "" {
		*linkFlag = true
		fmt.Println("[i] Имя файла содержит код сессии — режим гостя (-link).")
	}
	// Минимальный комплект для AnyDesk: ОДИН файл fastagent-link.exe, клиент
	// запускает его двойным щелчком, имя файла и есть команда «я гость».
	// Без этого двойной щелчок открывал локальный чат — и пункт [8] «не работал».
	if !*linkFlag && *remoteFlag == "" && !*brokerFlag && !*serveFlag &&
		!*policyFlag && !*selfTestFlag && !*diagFlag && remoteLinkFromName(os.Args[0]) {
		*linkFlag = true
		fmt.Println("[i] Имя файла задаёт режим гостя: открываю сессию сам (fastagent-link.exe).")
	}
	if *brokerFlag {
		// Брокер — это реле: модель и ключи не нужны, конфиг тоже.
		ensureUTF8Console()
		os.Exit(runBroker(*brokerAddr, *brokerSecret, *ticketExe))
	}
	if *linkFlag {
		// Гостевая сторона: код сессии в имени файла, наружу звоним сами.
		ensureUTF8Console()
		os.Exit(runLink(cfg, *brokerURLFlag))
	}
	// Ключ модели: env → интерактивный ввод → конфиг (этап 12). Спрашиваем
	// только там, где модель реально нужна: брокер, гость и -selftest уже
	// вышли/не вызывают модель, поэтому двойной щёлчок по билету и
	// неинтерактивный -selftest лишнего вопроса не задают.
	if !*selfTestFlag {
		if keySource, keyErr := resolveAPIKey(&cfg, os.Getenv, readSecretInteractive); keyErr != nil {
			fmt.Println("[ERROR]", keyErr)
			os.Exit(2)
		} else {
			switch keySource {
			case envAPIKey, envAPIKeyAlt:
				fmt.Printf("[i] ключ модели из %s — на диск не записывается.\n", keySource)
			case keySourcePrompt:
				fmt.Println("[i] ключ модели введён в консоли на этот сеанс — на диск не записывается.")
			}
		}
		sessionCfg = cfg
	}
	if *remoteFlag != "" {
		// Три способа попасть в сессию: создать (new), выбрать ждущего гостя
		// (list) или ввести его код (<6 hex>). Второй и третий не требуют
		// переносить ссылку: гость открыл сессию сам и показал код.
		remoteTarget := strings.ToLower(strings.TrimSpace(*remoteFlag))
		if remoteTarget != "new" && remoteTarget != "list" && remoteTarget != "auto" && !validRemoteCode(remoteTarget) {
			fmt.Println("[!] -remote: new — создать сессию; list — выбрать ждущего гостя; <код> — подключиться к нему.")
			os.Exit(2)
		}
		ensureUTF8Console()
		if *ticketExe != "" {
			cfg.Remote.TicketExe = *ticketExe // тот же флаг, что у брокера: один путь, без правки конфига
		}
		operatorPlain = *plainFlag
		operatorScenarioName = strings.TrimSpace(*scenarioFlag)
		archiveMemoryDir = strings.TrimSpace(*memoryDirFlag)
		archiveReindex = *reindexFlag
		archiveJevDir = strings.TrimSpace(*jevDirFlag)
		os.Exit(runRemote(cfg, *brokerURLFlag, *brokerSecret, *remoteCmdFlag, remoteTarget))
	}
	if *serveFlag {
		// В HTTP-режиме инструменты выключены: команды и запись файлов по HTTP
		// не выполняются (решение этапа 9, оно не меняется этапом 10).
		runServe(cfg, currentLevel, *portFlag, *tokenFlag)
		return
	}

	toolsEnabled = true
	initMCP(cfg)
	if name := strings.TrimSpace(*scenarioFlag); name != "" {
		if sc, err := loadScenario(name); err != nil {
			fmt.Printf("[!] кейс не загружен: %v\n", err)
			if names := scenarioNames(); len(names) > 0 {
				fmt.Printf("[i] рядом есть: %s\n", strings.Join(names, ", "))
			}
		} else {
			chatScenario = sc
			fmt.Printf("[i] проверенные действия: %s / %s (проверок %d, починок %d)\n",
				sc.SectionTitle, sc.Title, len(sc.Checks), len(sc.Fixes))
		}
	}

	// Один читатель stdin на сеанс: строки копятся в очереди, а пачка от
	// вставки склеивается в одну реплику (см. input.go). С файлом/пайпом на
	// stdin склейки нет: иначе сценарий полевого теста уезжает одной репликой
	// вместе с ответами «y/n», и подтверждение получает пустой ввод.
	interactiveStdin := stdinIsTerminal()
	lines := newLineSource(os.Stdin, interactiveStdin)

	fmt.Println("===================================================")
	fmt.Println("        FASTAGENT — быстрый агент (Qwen4 первой, DeepSeek — резерв)")
	fmt.Println("===================================================")
	if len(cfg.Providers) == 0 {
		fmt.Println("[ERROR] В конфиге нет провайдеров. Возьмите Data/config.fast.example.json")
		os.Exit(2)
	}
	fmt.Printf("Провайдеры (приоритет сверху вниз):\n")
	for i, p := range cfg.Providers {
		fmt.Printf("  [%d] %s — %s (%s)\n", i+1, p.Name, p.Model, p.BaseURL)
	}
	fmt.Printf("Уровень доступа: %s\n", levelLabels[currentLevel])
	fmt.Printf("Стриминг: %v | авто-продолжение по выводу команды: %v | журнал: %s\n",
		cfg.Stream, cfg.AutoFollowup, filepath.Base(actionsLog))
	if !interactiveStdin {
		fmt.Println("[i] Ввод не с консоли (файл или канал): строки читаются по одной — ответы y/n доходят до своего вопроса.")
	}
	if defs := toolDefsForLevel(currentLevel); len(defs) > 0 {
		fmt.Printf("Инструменты (L%d): %s\n", currentLevel, toolSummary(currentLevel))
	} else {
		fmt.Println("Инструменты: read_file/grep_search/file_glob_search — с L1, write_file — с L2 (сейчас L0).")
	}
	if runtime.GOOS == "windows" {
		cpName := "cp866"
		switch detectedConsoleCP() {
		case 1251:
			cpName = "cp1251"
		case 65001:
			cpName = "utf8"
		}
		fmt.Printf("Кодировка вывода команд: %s (windows_encoding=%s)\n", cpName, encMode)
	}
	// Права процесса — не догадка, а факт: без повышения DISM/SFC/CHKDSK
	// завершаются кодом 740 (ERROR_ELEVATION_REQUIRED). Раньше это выяснялось
	// только по чужому выводу из логов, теперь агент говорит сам и пишет в журнал.
	// Формулировка — windows-специфичная (740 = ошибка DISM), поэтому только Windows.
	if runtime.GOOS == "windows" {
		if elevated, known := probePrivileges(); known {
			if elevated {
				fmt.Println("[i] Права процесса: администратор (высокий уровень целостности) — dism/sfc/chkdsk доступны.")
			} else {
				fmt.Println("[!] Права процесса: обычный пользователь — dism/sfc/chkdsk вернут код 740.")
				fmt.Println("    Для полной починки перезапустите агент от имени администратора.")
			}
			logAction(currentLevel, "probe-privileges", VReadOnly, true, 0,
				fmt.Sprintf("elevated=%v", elevated))
		}
	}
	if *selfTestFlag {
		// Проверка пути выполнения прямо на этом ПК: реально выполняется только
		// чтение, остальное блокируется и попадает в журнал (см. selftest.go).
		os.Exit(runSelfTest(currentLevel, cfg))
	}
	if strings.TrimSpace(*askFlag) != "" {
		// Неинтерактивный ход: тот же агент с инструментами, но без REPL.
		// Нужен и для скриптов, и для живой проверки «модель реально вызывает
		// инструмент, а не рассказывает о нём».
		os.Exit(runAsk(cfg, *askFlag))
	}
	fmt.Println("Команды: /level N — сменить уровень | /diag — собрать диагностику | /report — отчёт |")
	fmt.Println("         /rag ВОПРОС — спросить базу знаний | /rag graph ВОПРОС — граф LightRAG |")
	fmt.Println("         /fb accepted|partial|rejected [комментарий] — вердикт по последней справке")
	fmt.Println("         /follow on|off — авто-продолжение | /clear — очистить контекст | exit — выход")
	fmt.Println()

	sessionID := time.Now().Format("2006-01-02_15-04-05") + "_" + hostname()
	sessionFile := filepath.Join(sessionsDir, sessionID+".json")

	var history []Message
	// Последняя справка /rag: по её decision_id ставится вердикт /fb. Храним и
	// вопрос — в журнале решений Jev лежит только хеш, и вердикт без вопроса
	// читателю ничего не скажет.
	var lastRagDecision, lastRagQuery string

	if *diagFlag && currentLevel >= L1Read {
		history = append(history, Message{Role: "user", Content: diagnosticsPrompt()})
	}

	// Память тормоза живёт в пределах сессии: смена уровня и /clear её сбрасывают
	// (после /level 3 та же команда уже законна — блокировать её нельзя).
	guard := newCommandGuard()

	for {
		fmt.Print("\nВы > ")
		turn, err := lines.ReadTurn(turnQuiet)
		if err != nil {
			break
		}
		// Вставка многострочного вывода: строки в пределах паузы — одна реплика.
		// Без этого каждая строка уходила бы отдельным ходом к модели.
		if n := strings.Count(turn, "\n") + 1; n > 1 {
			fmt.Printf("[i] вставка из %d строк — ушла одной репликой.\n", n)
		}
		input := strings.TrimSpace(turn)
		if input == "" {
			continue
		}
		low := strings.ToLower(input)

		switch {
		case low == "exit" || low == "quit" || low == "выход":
			saveSession(sessionFile, sessionID, history)
			closeMCP()
			fmt.Println("\n[OK] Сессия сохранена. Выход.")
			return

		case strings.HasPrefix(low, "/scenario"):
			// Локальная база проверенных действий: кейс грузится в системный
			// промпт, чтобы агент опирался на команды, которые уже сработали,
			// а не сочинял новые. На чужой машине Jev недоступен — это и есть
			// замена RAG на флешке.
			parts := strings.Fields(input)
			if len(parts) == 1 {
				if chatScenario == nil {
					fmt.Println("Кейс не загружен. /scenario <имя> — например standard-windows или learned/remote-…")
					if names := scenarioNames(); len(names) > 0 {
						fmt.Println("[i] рядом: " + strings.Join(names, ", "))
					}
				} else {
					fmt.Printf("[i] кейс: %s / %s (проверок %d, починок %d)\n",
						chatScenario.SectionTitle, chatScenario.Title, len(chatScenario.Checks), len(chatScenario.Fixes))
				}
				continue
			}
			name := strings.TrimSpace(input[len(parts[0]):])
			sc, serr := loadScenario(name)
			if serr != nil {
				fmt.Printf("[!] %v\n", serr)
				if names := scenarioNames(); len(names) > 0 {
					fmt.Println("[i] рядом: " + strings.Join(names, ", "))
				}
				continue
			}
			chatScenario = sc
			fmt.Printf("[OK] проверенные действия: %s / %s (проверок %d, починок %d)\n",
				sc.SectionTitle, sc.Title, len(sc.Checks), len(sc.Fixes))
			continue

		case low == "/help":
			fmt.Println("L0 чат | L1 чтение | L2 изменения с подтверждением | L3 включая опасные (двойное подтверждение)")
			fmt.Println("/level N, /diag, /scenario <кейс>, /report, /rag <вопрос> [/rag graph <вопрос>], /fb <вердикт>, /follow on|off, /clear, exit")
			continue

		case strings.HasPrefix(low, "/level"):
			parts := strings.Fields(low)
			if len(parts) == 1 {
				fmt.Printf("Текущий уровень: %s\n", levelLabels[currentLevel])
				continue
			}
			n, err := strconv.Atoi(parts[1])
			if err != nil || n < 0 || n > 3 {
				fmt.Println("[ERROR] Уровень должен быть 0..3")
				continue
			}
			if n > currentLevel {
				fmt.Printf("[!] Повышение доступа %s → %s подтверждаете? Введите yes: ", levelLabels[currentLevel], levelLabels[n])
				if !confirm(lines, "", "yes") {
					fmt.Println("Отменено.")
					continue
				}
			}
			currentLevel = n
			cfg.AccessLevel = n
			guard.reset() // на новом уровне прежние отказы не приговор
			fmt.Printf("[OK] Уровень доступа: %s\n", levelLabels[n])
			continue

		case low == "/follow on":
			cfg.AutoFollowup = true
			fmt.Println("[OK] Авто-продолжение включено.")
			continue
		case low == "/follow off":
			cfg.AutoFollowup = false
			fmt.Println("[OK] Авто-продолжение выключено.")
			continue

		case low == "/clear":
			history = nil
			guard.reset()
			fmt.Println("[OK] Контекст очищен.")
			continue

		case low == "/diag":
			if currentLevel < L1Read {
				fmt.Println("[!] Нужен уровень L1+ (сейчас L0). Соберите снимок вручную или поднимите уровень.")
				continue
			}
			snap, _, _ := runCommand(readOnlyDiag(), 60*time.Second)
			logAction(currentLevel, "diag-snapshot", VReadOnly, true, 0, snap)
			histFile := filepath.Join(logsDir, "fast-sysinfo_"+sessionID+".txt")
			_ = os.WriteFile(histFile, []byte(snap), 0o644)
			history = append(history, Message{Role: "user", Content: "Данные диагностики гостевого ПК:\n" + truncate(snap, 6000)})
			fmt.Printf("[OK] Снимок собран: %s (%d байт)\n", histFile, len(snap))
			continue

		case strings.HasPrefix(low, "/fb"):
			// Вердикт по справке: единственная настоящая разметка слоя знаний —
			// его владелец не может судить свой ответ сам (см. core Jev).
			fields := strings.Fields(input)
			if len(fields) < 2 {
				fmt.Println("Использование: /fb accepted|partial|rejected [комментарий] — вердикт по последней справке /rag.")
				continue
			}
			verdict := strings.ToLower(fields[1])
			comment := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(input[len(fields[0]):]), fields[1]))
			if lastRagDecision == "" {
				fmt.Println("[!] Вердикт ставить не по чему: не было справки /rag с decision_id.")
				continue
			}
			ans, ferr := postJevFeedback(cfg.Rag, lastRagDecision, verdict, lastRagQuery, comment)
			if ferr != nil {
				fmt.Printf("[!] %v\n", ferr)
				continue
			}
			note := fmt.Sprintf("decision_id=%s verdict=%s известен=%v голосов=%d",
				lastRagDecision, ans.Verdict, ans.KnownDecision, ans.Verdicts)
			if ans.Previous != "" {
				note += " предыдущий=" + ans.Previous
			}
			logAction(currentLevel, "jev_feedback", VReadOnly, true, 0, note)
			fmt.Printf("[OK] вердикт записан в Jev: %s\n", note)
			if !ans.KnownDecision {
				fmt.Println("[i] Роутер не знает этот decision_id (журнал решений мог ротироваться) — вердикт лёг сиротой.")
			}
			continue

		case strings.HasPrefix(low, "/rag"):
			// Слой знаний внутри бинарника: тот же запрос, что делает
			// scripts/rag_query.bat, но без curl и jq на гостевом ПК.
			q := strings.TrimSpace(input[len("/rag"):])
			forceGraph := false
			if strings.HasPrefix(q, "graph") && (len(q) == 5 || q[5] == ' ') {
				forceGraph = true
				q = strings.TrimSpace(q[5:])
			}
			if q == "" {
				fmt.Println("Использование: /rag <вопрос> — база знаний (Jev); /rag graph <вопрос> — медленный граф LightRAG.")
				continue
			}
			fmt.Printf("[RAG] спрашиваю %s…\n", cfg.Rag.URL+"/query")
			ans, rerr := queryRag(context.Background(), cfg.Rag, q, forceGraph)
			if rerr != nil {
				fmt.Printf("[RAG] %v\n", rerr)
				continue
			}
			fmt.Printf("[RAG] %s\n", ans.MetaLine())
			lastRagDecision, lastRagQuery = ans.DecisionID, q
			fmt.Println(truncate(ans.Text, 6000))
			history = append(history, Message{Role: "user",
				Content: "Справка из базы знаний (" + ans.MetaLine() + "):\n" + truncate(ans.Text, 6000)})
			answer, _, provider, ttft, aerr := streamAnswer(cfg, history, nil)
			if aerr != nil {
				fmt.Printf("[ERROR] %v\n", aerr)
				history = history[:len(history)-1]
				continue
			}
			history = append(history, Message{Role: "assistant", Content: answer})
			fmt.Printf("\n[v] %s | ttft %.2f с | ответ %d симв. | уровень L%d\n",
				provider.Name, ttft.Seconds(), len(answer), currentLevel)
			saveSession(sessionFile, sessionID, history)
			continue

		case low == "/report":
			history = append(history, Message{Role: "user", Content: "Сформируй итоговый технический отчёт на русском в Markdown: проблема, что нашли, что сделали, статус, рекомендации. Без блоков кода с командами."})
			report, _, p, ttft, err := streamAnswer(cfg, history, nil)
			if err != nil {
				fmt.Printf("[ERROR] %v\n", err)
				history = history[:len(history)-1]
				continue
			}
			history = append(history, Message{Role: "assistant", Content: report})
			path := filepath.Join(reportsDir, "REPORT_FAST_"+sessionID+".md")
			_ = os.WriteFile(path, []byte(report), 0o644)
			fmt.Printf("\n[OK] Отчёт: %s (%s, ttft %.2fs)\n", path, p.Name, ttft.Seconds())
			saveSession(sessionFile, sessionID, history)
			continue
		}

		base := len(history)
		history = append(history, Message{Role: "user", Content: input})
		var answer string
		var provider Provider
		var ttft time.Duration
		history, answer, provider, ttft, err = runAgentTurn(cfg, history, turnOptions{reader: lines})
		if err != nil {
			fmt.Printf("\n[ERROR] %v\n", err)
			history = history[:base]
			continue
		}
		reasoningNote := ""
		if lastReasoningChars > 0 && !cfg.ShowReasoning {
			reasoningNote = fmt.Sprintf(" | размышлений %d симв. (%.2f с, скрыты)", lastReasoningChars, lastReasoningDur.Seconds())
		}
		fmt.Printf("\n[v] %s | ttft %.2f с | ответ %d симв. | уровень L%d%s\n",
			provider.Name, ttft.Seconds(), len(answer), currentLevel, reasoningNote)

		// Выполнение команд, предложенных моделью (в рамках уровня доступа).
		// Тормоз: повтор уже отклонённой команды не выполняется, а серия отказов
		// подряд останавливает авто-продолжение. Повод — прогон 19.11.2026 на GIGA:
		// `bcdboot C:\Windows /f UEFI` предлагался 5 раз, каждый отказ возвращался
		// модели новой репликой user, auto_followup запускал ещё один ответ, и за
		// 14 минут набежало 124 реплики агента при 4–5 репликах человека.
		cmds := extractCommands(answer)
		guard.beginTurn()
		stopped, ranAny := false, false
		for _, cmd := range cmds {
			if blocked, note := guard.check(cmd); blocked {
				fmt.Printf("\n[BLOCK] повтор отклонённой команды не выполняется: %s\n", cmd)
				history = append(history, Message{Role: "user",
					Content: fmt.Sprintf("Команда `%s` НЕ выполнена: %s.", cmd, note)})
				logAction(currentLevel, cmd, VNotAllowed, false, -1, "тормоз: "+note)
				stopped = true
				continue
			}
			res := handleCommand(lines, cfg, cmd)
			if !res.handled {
				// Модель обязана знать, что команда НЕ выполнена и почему: иначе
				// она считает её успешной и/или предлагает тот же вариант снова.
				history = append(history, Message{Role: "user",
					Content: fmt.Sprintf("Команда `%s` НЕ выполнена: %s.", cmd, res.note)})
				// После отказа авто-продолжения нет: отказ — граница политики,
				// а не новый факт о системе. Само решение остаётся за человеком.
				if stop, streak := guard.refused(cmd, res.note); stop {
					fmt.Printf("\n[STOP] политика отказала %d раз(а) подряд — цепочка остановлена.\n", streak)
					fmt.Printf("       `%s` отклонена политикой на L%d: нужен уровень выше или ручное выполнение.\n", cmd, currentLevel)
					stopped = true
					break
				}
				continue
			}
			guard.ran()
			ranAny = true
			// В историю уходит РЕАЛЬНЫЙ код возврата и длительность — раньше здесь
			// был жёстко зашитый «код 0», из-за чего модель докладывала об успехе
			// при коде 1 и пустом выводе (найдено в третьем полевом прогоне).
			report := fmt.Sprintf("Вывод команды `%s` (код %d, %.2f с):\n%s",
				cmd, res.code, res.dur.Seconds(), truncate(res.out, 4000))
			if res.elevation {
				// Раньше вывод DISM «Error: 740 Elevated permissions are required»
				// никак не комментировался, и причина падения команды терялась.
				report += "\n(!) Код 740 = ERROR_ELEVATION_REQUIRED: команда запущена без прав администратора. " +
					"Скажи об этом прямо и предложи перезапустить агент от имени администратора."
			} else if strings.TrimSpace(res.out) == "" {
				report += "(вывод пустой)"
			} else if res.code != 0 {
				report += fmt.Sprintf("\n(обрати внимание: код возврата %d — команда завершилась с ошибкой)", res.code)
			}
			history = append(history, Message{Role: "user", Content: report})
		}

		// Один ответ на весь блок команд, а не ответ после каждой: три
		// прочитанные команды давали три реплики модели без участия человека.
		// После отказа и после остановки тормозом авто-продолжения нет вовсе.
		if cfg.AutoFollowup && ranAny && !stopped {
			follow, _, _, _, ferr := streamAnswer(cfg, history, nil)
			if ferr == nil {
				history = append(history, Message{Role: "assistant", Content: follow})
			} else {
				fmt.Printf("\n[ERROR] продолжение не удалось: %v\n", ferr)
				history = history[:len(history)-1]
			}
		}
		if stopped {
			fmt.Println("[i] Дальше — за оператором: /level 3, либо выполнить команду вручную в своей консоли.")
		}

		saveSession(sessionFile, sessionID, history)
	}
}

// runAsk — один неинтерактивный ход с инструментами (флаг -ask).
func runAsk(cfg Config, question string) int {
	history := []Message{{Role: "user", Content: question}}
	history, answer, provider, ttft, err := runAgentTurn(cfg, history, turnOptions{reader: nil})
	if err != nil {
		fmt.Fprintf(os.Stderr, "\n[ERROR] %v\n", err)
		return 1
	}
	fmt.Printf("\n[v] %s | ttft %.2f с | ответ %d симв. | уровень L%d\n",
		provider.Name, ttft.Seconds(), len(answer), currentLevel)
	sessionID := time.Now().Format("2006-01-02_15-04-05") + "_ask_" + hostname()
	saveSession(filepath.Join(sessionsDir, sessionID+".json"), sessionID, history)
	closeMCP()
	return 0
}

// streamAnswer — единая точка стриминга с печатью «по мере поступления».
func streamAnswer(cfg Config, history []Message, tools []ToolDef) (string, []ToolCall, Provider, time.Duration, error) {
	msgs := buildMessages(cfg, history)
	fmt.Print("\nAI > ")
	printed := false
	text, calls, provider, ttft, err := sendMessage(cfg, msgs, tools, func(piece string) {
		printed = true
		fmt.Print(piece)
	})
	// Провайдер без стриминга отдаёт готовый текст без callback: иначе на
	// экране оставалось «AI >» и пустота, а ответ существовал (видно в /report
	// и в чате при stream=false).
	if err == nil && !printed && strings.TrimSpace(text) != "" {
		fmt.Print(strings.TrimSpace(text))
	}
	fmt.Println()
	if err != nil {
		return "", nil, provider, 0, err
	}
	return text, calls, provider, ttft, nil
}

// buildMessages: короткий системный промпт с текущей политикой доступа +
// подрезанная история (скорость важнее «памяти» всей переписки).
// Обрезка не имеет права отрезать assistant(tool_calls) от его tool-ответов:
// иначе API получит role=tool без предшествующего вызова и отвергнет запрос.
func buildMessages(cfg Config, history []Message) []Message {
	msgs := []Message{{Role: "system", Content: systemPrompt()}}
	if len(history) > cfg.HistoryLimit {
		start := len(history) - cfg.HistoryLimit
		for start < len(history) && history[start].Role == "tool" {
			start++
		}
		history = history[start:]
	}
	return append(msgs, history...)
}

func systemPrompt() string {
	base := systemPromptBase()
	if toolsEnabled {
		base += " " + toolSystemPrompt()
	}
	// Проверенные действия едут вместе с кейсом: на госте памяти Jev нет.
	base += scenarioContext()
	// Удалённый чат: «ты работаешь на компьютере клиента» — без этого модель
	// читает локальные пути и уверена, что файлы уже перед ней.
	if remoteChatContext != "" {
		base += " " + remoteChatContext
	}
	return base
}

func systemPromptBase() string {
	var allowed string
	switch currentLevel {
	case L0Chat:
		allowed = "Команды запускать НЕЛЬЗЯ (уровень L0). Отвечай текстом и объясняй шаги."
	case L1Read:
		allowed = "Разрешено предлагать ТОЛЬКО команды чтения (уровень L1): ipconfig, systeminfo, Get-*, netstat, tasklist, nslookup, reg query и т.п."
	case L2Fix:
		allowed = "Разрешены любые команды, кроме опасных (уровень L2): исключений по списку больше нет, но каждая команда выполняется только после подтверждения оператора y/n."
	default:
		allowed = "Разрешены любые команды, включая опасные (уровень L3); оператор подтверждает каждую, опасные — словом yes. Полного доверия без подтверждения нет ни на одном уровне."
	}
	return "Ты — карманный AI-инженер для выездной диагностики Windows/Linux. Отвечай кратко и по делу. " +
		"Команду для запуска на гостевом ПК давай ОДНИМ блоком кода (```cmd ... ``` или ```bash ... ```), по одной команде в строке. " +
		"Если команда для этого уровня запрещена — так и скажи. " + allowed +
		" Всегда сверяйся со строкой `-> код N` и с блоком «Вывод команды … (код N)»: код != 0 или пустой вывод " +
		"означают, что данных нет — в этом случае НЕ утверждай, что всё сработало, а назови вероятную причину " +
		"(нет прав, фильтр не нашёл совпадений, сервис не запущен) и предложи другую команду. " +
		"Пустой вывод при коде 0 — это не факт о системе, а отсутствие данных: прежде чем делать вывод " +
		"(«сеть сломана», «адаптеров нет»), проверь то же самое ДРУГИМ инструментом (например, после пустой " +
		"`Get-NetIPConfiguration` — `ipconfig /all` или `Get-NetAdapter`); если и вторая команда пуста, так и скажи. " +
		"«Error: 740» / «Elevated permissions are required» — это нехватка прав администратора: скажи прямо, " +
		"что нужен запуск агента от имени администратора, и не предлагай ту же команду повторно. " +
		"Русская Windows выводит ЛОКАЛИЗОВАННЫЕ подписи полей: в systeminfo это «Имя ОС», «Версия ОС», «Тип системы», " +
		"поэтому не фильтруй вывод по английским подписям — `findstr /C:\"OS Name\"` на русской системе не найдёт ничего. " +
		"Для сведений об ОС и железе бери команды, не зависящие от локали: " +
		"`wmic os get Caption,Version,BuildNumber,OSArchitecture /value`, " +
		"`Get-CimInstance Win32_OperatingSystem | Select-Object Caption,Version,BuildNumber,OSArchitecture | Format-List`, " +
		"`ver`, `systeminfo` (без фильтра); для дисков — `wmic logicaldisk get DeviceID,Size,FreeSpace,VolumeName /value`. " +
		// Правила диалога. Без них модель считает партнёром оператора, приписывает
		// себе чужие запуски и повторяет отклонённое — ровно это случилось 19.11.2026
		// на GIGA: «команда всё-таки выполнилась (видимо, политика пропустила)»
		// при том, что в журнале не было ни одного запуска bcdedit.
		"Как устроен диалог: блок ```cmd исполняет оболочка сразу после твоего ответа — не ты и не человек; " +
		"результат приходит репликой «Вывод команды … (код N)», отказ политики — репликой «Команда … НЕ выполнена». " +
		"Если такой реплики нет — команда НЕ выполнялась: не пиши «всё-таки выполнилась» и не приписывай запуск ни себе, ни оператору. " +
		"Команду, которую должен выполнить человек сам (от администратора, в BIOS, вне политики), давай блоком ```cmd-manual — он только показывается, не исполняется. " +
		fmt.Sprintf("Уровень доступа выставляет человек (сейчас L%d), и поднять или опустить его может только он командой /level N: ты этого не можешь, и «перезапустить агент от администратора» к отказу политики отношения не имеет — права процесса и уровень политики это разные вещи. ", currentLevel) +
		"Если отказ говорит «запрещена политикой» (опасное) — назови это ОДИН раз: действие требует L3, поднимает его оператор командой /level 3, и тогда каждая команда всё равно подтверждается; саму команду, если она нужна, дай блоком ```cmd-manual и жди решения — не повторяй просьбу в следующем ответе. " +
		"Отклонённую команду не предлагай снова: допускается одна вариация, затем остановись и скажи прямо, что нужен L3 или ручной запуск. " +
		"Обращайся к человеку напрямую, а не в третьем лице («скажи оператору», «пусть оператор»). " +
		"Запись предлагай, только назвав машину и том, которых она касается, и сверив с целью кейса: чинить чужой диск командами про C: хоста — ошибка."
}

func diagnosticsPrompt() string {
	return "Собери экспресс-диагностику (только чтение): ОС, CPU, RAM, диски, сеть, свежие ошибки журнала. " +
		"Дай блок команд для сбора данных."
}

// readOnlyDiag — снимок системы только read-only командами.
func readOnlyDiag() string {
	if runtime.GOOS == "windows" {
		// Подписи полей локализованы, поэтому в снимок идут и команды, не
		// зависящие от языка системы (WMI/CIM отдают одни и те же имена полей).
		return "wmic os get Caption,Version,BuildNumber,OSArchitecture /value; ver; systeminfo; " +
			"whoami /groups; " + // SID уровня целостности: S-1-16-12288 = процесс повышен
			"wmic logicaldisk get DeviceID,Size,FreeSpace,VolumeName /value; " +
			"ipconfig /all; Get-PSDrive -PSProvider FileSystem | Select-Object Name,Used,Free; " +
			"Get-EventLog -LogName System -EntryType Error -Newest 15 | Select-Object TimeGenerated,Source,Message | Format-List"
	}
	return "uname -a; uptime; free -h; df -h; ip -br addr; journalctl -p err -n 15 --no-pager 2>/dev/null | tail -20"
}

// cmdResult — итог обработки команды. Модели нужен РЕАЛЬНЫЙ код возврата и
// причина отказа: иначе она считает невыполненную команду успешной (был баг:
// в историю уходил жёстко зашитый «код 0», и агент докладывал «код 0» при коде 1).
type cmdResult struct {
	handled   bool
	out       string
	code      int
	dur       time.Duration
	note      string // причина отказа, когда handled == false
	elevation bool   // вывод содержит ошибку «нужны права администратора» (код 740)
}

// handleCommand — политика + подтверждение + запуск + журнал.
func handleCommand(reader lineReader, cfg Config, cmd string) cmdResult {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return cmdResult{note: "пустая команда"}
	}
	verdict := classify(cmd, currentLevel)

	switch verdict {
	case VForbidden:
		if currentLevel == L0Chat {
			fmt.Printf("\n[BLOCK] L0: команда не выполняется: %s\n", cmd)
		} else {
			fmt.Printf("\n[BLOCK] Команда запрещена на уровне L%d: %s\n", currentLevel, cmd)
			fmt.Println("        Опасное выполняется только на L3 — и каждая такая команда подтверждается: /level 3.")
		}
		logAction(currentLevel, cmd, verdict, false, -1, "")
		return cmdResult{note: fmt.Sprintf("запрещена политикой уровня L%d; опасные команды выполняются только на L3 и с подтверждением (команда /level 3)", currentLevel)}

	case VNotAllowed:
		fmt.Printf("\n[BLOCK] Изменяющая команда на уровне L%d (только чтение): %s\n", currentLevel, cmd)
		fmt.Println("        Изменения выполняются с L2 — с подтверждением каждой команды: /level 2.")
		logAction(currentLevel, cmd, verdict, false, -1, "")
		return cmdResult{note: fmt.Sprintf("вне уровня L%d: изменение выполняется с L2 и только с подтверждением оператора (команда /level 2)", currentLevel)}

	case VReadOnly:
		fmt.Printf("\n[cmd] %s  (%s)\n", cmd, verdict)
	case VNeedsYes, VDangerous:
		fmt.Printf("\n[cmd] %s  (%s)\n", cmd, verdict)
		if verdict == VDangerous {
			fmt.Println("      ВНИМАНИЕ: команда может изменить/удалить данные или настройки системы.")
			if !confirm(reader, "      Запустить? Введите yes для подтверждения: ", "yes") {
				fmt.Println("      Отменено оператором.")
				logAction(currentLevel, cmd, verdict, false, -1, "")
				return cmdResult{note: "оператор не подтвердил запуск"}
			}
		} else if !confirm(reader, "      Запустить? (y/n): ", "y") {
			fmt.Println("      Отменено оператором.")
			logAction(currentLevel, cmd, verdict, false, -1, "")
			return cmdResult{note: "оператор отказался"}
		}
	}

	// Прозрачность: если текст команды отличается от того, что предложила модель
	// (снята её собственная обёртка `powershell -Command "..."`), показываем это
	// явно. Такой обёртке верить нельзя: именно из-за неё в прогоне 6 внешняя
	// оболочка раскрыла `$_` и команда упала (дефект 13).
	if script, unwrapped := execScript(cmd); unwrapped {
		fmt.Printf("      [i] обёртка powershell снята, выполняется: %s\n", truncate(script, 300))
	}

	start := time.Now()
	tmo := commandTimeout(cmd)
	if tmo > 120*time.Second {
		fmt.Printf("      [i] длинная операция: таймаут поднят до %d мин (sfc/dism/chkdsk проверяют систему минутами).\n",
			int(tmo.Minutes()))
	}
	out, code, _ := runCommand(cmd, tmo)
	dur := time.Since(start)
	fmt.Printf("      -> код %d, %.2f с\n", code, dur.Seconds())
	elevation := isElevationError(out)
	if elevation {
		fmt.Println("      [!] код 740 (ERROR_ELEVATION_REQUIRED): команда требует запуска от администратора.")
	}
	if strings.TrimSpace(out) == "" {
		// Пустой вывод — это тоже сигнал: команда не дала данных (фильтр не нашёл
		// совпадений, нет прав, ошибка). Явно проговариваем, чтобы модель не
		// докладывала об успехе.
		if code == 0 {
			fmt.Println("      [i] вывод пуст при коде 0 — данных нет (например, фильтр ничего не нашёл).")
		} else {
			fmt.Printf("      [i] вывод пуст при коде %d — успех не подтверждён.\n", code)
		}
	} else {
		fmt.Printf("%s\n", strings.TrimRight(truncate(out, 4000), "\n"))
	}
	logAction(currentLevel, cmd, verdict, true, code, out)
	return cmdResult{handled: true, out: out, code: code, dur: dur, elevation: elevation}
}

var _ = sort.Strings // (зарезервировано под сортировку артефактов сессий)
