// remote_agent.go — чат с агентом в удалённой сессии: рабочее пространство —
// ГОСТЕВОЙ компьютер.
//
// Режим появился из живой потребности: автоматическая диагностика по сценарию
// отвечает на «что проверить», а оператору нужен разговор «покажи hosts, найди
// config.ini, почему не открывается шара». Локальный чат [6] этого не умеет в
// удалённой сессии: его инструменты читают диск pi5, а не машину клиента.
//
// Здесь наоборот: голова (модель, ключ, история, Jev) остаётся на pi5, а руки
// (read_file, grep_search, file_glob_search, quick_probe, hardware_health и
// команды из ответа модели) исполняются на госте через тот же подписанный
// канал, что и меню. Запись в чужую машину из чата не предлагается: для неё
// есть пункт 3 (починки), где подтверждение обязательно и по одной команде.
package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// remoteChatContext — добавка к системному промпту на время удалённого чата.
// Живёт глобально, потому что systemPrompt() зовётся из глубины цикла модели.
var remoteChatContext string

// remoteChatTools — что модель видит в удалённом чате. Только чтение и
// быстрые проверки: ни write_file, ни MCP (чужие инструменты на госте не
// настроены), ни run как инструмент — команды модель предлагает текстом, и
// их исполняет оператор подтверждением.
func remoteChatTools() []ToolDef {
	allow := map[string]bool{
		"read_file":        true,
		"grep_search":      true,
		"file_glob_search": true,
		"quick_probe":      true,
		"hardware_health":  true,
	}
	var defs []ToolDef
	for _, t := range toolDefsForLevel(L3Admin) {
		if allow[t.Function.Name] {
			defs = append(defs, t)
		}
	}
	return defs
}

func isRemoteChatTool(name string) bool {
	for _, t := range remoteChatTools() {
		if t.Function.Name == name {
			return true
		}
	}
	return false
}

// remoteQuickField — значение поля из вывода быстрых проверок (`host=…`).
func remoteQuickField(out, key string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, key+"=") {
			return strings.TrimSpace(strings.TrimPrefix(line, key+"="))
		}
	}
	return ""
}

// remoteChatHelp — что можно набрать в чате, кроме вопроса.
func remoteChatHelp() {
	fmt.Println()
	fmt.Println("Команды чата (всё остальное — вопрос агенту):")
	fmt.Println("  /report [заметка]  отчёт КЛИЕНТУ: «общий итог» + «по пунктам работы»")
	fmt.Println("  /why [вопрос]      толкование последнего вывода — ТОЛЬКО в вашем терминале")
	fmt.Println("  /run N             выполнить команду N из последнего ответа (не набирать руками)")
	fmt.Println("  /clear             очистить историю, гостевая сессия остаётся")
	fmt.Println("  /help              эта справка")
	fmt.Println("  /exit, /menu       назад в меню (сессия не закрывается)")
	fmt.Println()
	fmt.Println("Ctrl+C НЕ закрывает чат и не отменяет команду на госте: он прерывает")
	fmt.Println("ожидание ответа. Выход — /exit. Команды с номерами запускаются как /run 1.")
	fmt.Println("Инструменты агента выполняются НА ГОСТЕ: read_file, grep_search,")
	fmt.Println("file_glob_search, quick_probe, hardware_health. Команды из ответа модели")
	fmt.Println("(блок cmd) тоже уходят на гостя — изменения только после вашего y/n.")
}

// guestStep — последняя команда, выполненная на госте в этом чате: /why
// толкует именно её. В архив чат шаги не пишет, поэтому храним здесь.
type guestStep struct {
	cmd string
	res remoteResult
}

// opAgent — пункт 7 меню оператора: чат с агентом, workspace — гость.
func opAgent(st *opState) int {
	fmt.Println()
	fmt.Println("── АГЕНТ: чат с удалённым рабочим пространством " + strings.Repeat("─", 12))
	fmt.Println("  Модель и ключ — на этом компьютере; файлы и команды — на госте.")
	if st.guestGone() {
		fmt.Println("[!] Сессия уже закрыта — чат недоступен. Вернитесь в меню или подключитесь заново.")
		return 1
	}

	// Паспорт гостя: кто он и какая ОС. Без ОС модель будет предлагать
	// PowerShell на Linux и bash на Windows — это дороже любого промпта.
	host, user := st.guestHostUser()
	osName, workspace := "", ""
	if res, ok := remoteSubmit(st.reader, st.base, st.secret, st.code, st.key, "quick", nil, st.events); ok && res.OK {
		osName = remoteQuickField(res.Out, "os")
		host = firstNonEmpty(remoteQuickField(res.Out, "host"), host)
		if osName == "" {
			// Старый гость мог не печатать os=: образец вывода всё равно
			// полезен оператору, а модель получит «ОС неизвестна».
			fmt.Println("\n── паспорт гостя ──")
			fmt.Println(strings.TrimRight(truncate(res.Out, 600), "\n"))
		}
	}
	if osName != "" {
		fmt.Printf("  Гость: %s · ОС: %s\n", firstNonEmpty(host, st.code), osName)
	}
	// Рабочий каталог гостя: относительные пути инструментов разрешаются
	// именно от него, поэтому показываем его, а не «C:\» наугад.
	cmdDir := "pwd"
	if strings.Contains(strings.ToLower(osName), "windows") {
		cmdDir = "cd"
	}
	raw, _ := json.Marshal(map[string]any{"command": cmdDir})
	if res, ok := remoteSubmit(st.reader, st.base, st.secret, st.code, st.key, "run", raw, st.events); ok && res.OK {
		workspace = firstLine(res.Out)
	}
	if workspace != "" {
		fmt.Printf("  Workspace: %s\n", workspace)
	}

	toolsEnabled = true
	remoteChatContext = remoteChatPrompt(host, user, osName, workspace)
	defer func() { remoteChatContext = "" }()

	chatID := time.Now().Format("2006-01-02_15-04-05") + "_remote_" + st.code
	save := func(history []Message) {
		if len(history) > 0 {
			saveSession(filepath.Join(sessionsDir, chatID+".json"), chatID, history)
		}
	}

	var history []Message
	var lastStep *guestStep
	// sugg — команды из последнего ответа, которые агент не выполнил сам
	// (блоки «человеку»): их запускают номером /run N.
	var sugg suggestionList
	// runCmd — выполнить команду на госте и дописать вывод в историю. false —
	// сессия кончилась, чат надо завершить.
	runCmd := func(cmd string) bool {
		var step *guestStep
		var ok bool
		history, step, ok = st.runGuestCommand(cmd, history)
		if !ok {
			save(history)
			if st.guestGone() {
				fmt.Println("[i] сессия закрыта — чат завершён.")
			} else {
				fmt.Println("[!] гость не ответил — возвращаюсь в меню.")
			}
			return false
		}
		lastStep = step
		return true
	}
	remoteChatHelp()
	for {
		fmt.Print("\nоператор> ")
		line, err := st.reader.ReadString('\n')
		if err != nil {
			save(history)
			return 0
		}
		if ctrlCLine(line) {
			printCtrlCHint()
			continue
		}
		text := strings.TrimSpace(line)
		if text == "" {
			continue
		}
		low := strings.ToLower(text)

		if low == "/help" || low == "?" {
			remoteChatHelp()
			continue
		}
		if low == "/exit" || low == "/menu" || low == "назад" {
			save(history)
			fmt.Println("[i] назад в меню; сессия остаётся открытой.")
			return 0
		}
		if low == "/clear" {
			history = nil
			fmt.Println("[i] история чата очищена; гостевая сессия та же.")
			continue
		}
		if strings.HasPrefix(low, "/run") {
			rest := strings.TrimSpace(text[len("/run"):])
			n, nerr := strconv.Atoi(strings.TrimPrefix(rest, "#"))
			if nerr != nil || n < 1 {
				fmt.Println("[i] /run N — выполнить команду N из последнего ответа; список печатается после ответа модели.")
				continue
			}
			cmd, found := sugg.Pick(n)
			if !found {
				fmt.Printf("[i] в списке нет команды %d (их %d).\n", n, sugg.Len())
				continue
			}
			if !runCmd(cmd) {
				return 0
			}
			save(history)
			continue
		}
		if strings.HasPrefix(low, "/report") {
			note := strings.TrimSpace(text[len("/report"):])
			history = st.remoteChatReport(history, note)
			save(history)
			continue
		}
		if strings.HasPrefix(low, "/why") || strings.HasPrefix(low, "/explain") {
			q := ""
			if i := strings.IndexAny(text, " \t"); i >= 0 {
				q = strings.TrimSpace(text[i:])
			}
			st.remoteChatWhy(lastStep, host, q)
			sugg.Set(suggestedFromAnswer(lastExplainText))
			sugg.Show("/run")
			continue
		}

		base := len(history)
		history = append(history, Message{Role: "user", Content: text})
		var answer string
		var provider Provider
		var ttft time.Duration
		history, answer, provider, ttft, err = runAgentTurn(st.cfg, history, turnOptions{
			reader: st.reader,
			exec:   st.runRemoteTool,
			tools:  remoteChatTools(),
		})
		if err != nil {
			fmt.Printf("\n[ERROR] %v\n", err)
			history = history[:base]
			continue
		}
		if st.remoteClosed {
			fmt.Println("\n[i] Гость закрыл сессию — возвращаюсь в меню.")
			save(history)
			return 0
		}
		fmt.Printf("\n[v] %s | ttft %.2f с | ответ %d симв. | workspace: %s\n",
			provider.Name, ttft.Seconds(), len([]rune(answer)), firstNonEmpty(workspace, host, st.code))

		// Команды из ответа выполняются на госте, а не здесь. Чтение пройдёт
		// без вопросов по политике гостя; изменение спросит y/n здесь.
		for _, cmd := range extractCommands(answer) {
			if !runCmd(cmd) {
				return 0
			}
		}
		// Блоки «человеку» (cmd-manual) не исполняются сами: показываем их
		// номерами, чтобы оператор запустил нужную как /run N, не набирая.
		sugg.Set(extractManualCommands(answer))
		sugg.Show("/run")
		save(history)
	}
}

// runGuestCommand — одна команда на гость: печать результата, запись вывода в
// историю и обновление последнего шага для /why. ok=false — сессия кончилась
// (гость закрыл её или не ответил), чат должен завершиться.
func (st *opState) runGuestCommand(cmd string, history []Message) ([]Message, *guestStep, bool) {
	fmt.Printf("\n[run] на госте: %s\n", cmd)
	raw, _ := json.Marshal(map[string]any{"command": cmd})
	res, ok := remoteSubmit(st.reader, st.base, st.secret, st.code, st.key, "run", raw, st.events)
	if !ok {
		return history, nil, false
	}
	remotePrintResult(res)
	history = append(history, Message{Role: "user", Content: fmt.Sprintf(
		"Вывод команды `%s` на госте (код %d, %.2f с):\n%s",
		cmd, res.Exit, float64(res.MS)/1000, truncate(res.Out, 4000))})
	return history, &guestStep{cmd: cmd, res: res}, true
}

// guestHostUser — кто гость, по данным брокера (без команд на нём).
func (st *opState) guestHostUser() (host, user string) {
	if status, err := remoteSessionStatus(st.base, st.secret, st.code); err == nil {
		return status.Host, status.User
	}
	return "", ""
}

// guestGone — правда ли, что сессии больше нет. Спрашиваем брокер только при
// отказе: по одному неудачному ответу гадать нельзя (гость может быть занят
// длинной командой, а брокер — отвечать по своим таймаутам).
func (st *opState) guestGone() bool {
	status, err := remoteSessionStatus(st.base, st.secret, st.code)
	return err != nil || status.Closed
}

// runRemoteTool — исполнение вызова инструмента модели НА ГОСТЕ. Возвращает
// тот же toolResult, что и локальный runTool: цикл модели не должен знать,
// где физически лежит файл.
func (st *opState) runRemoteTool(call ToolCall) toolResult {
	name := strings.TrimSpace(call.Function.Name)
	res := toolResult{ID: call.ID, Name: name}
	args, err := parseToolArgs(call.Function.Arguments)
	if err != nil {
		res.Note = err.Error()
		return res
	}
	if !isRemoteChatTool(name) {
		res.Note = fmt.Sprintf("инструмент %q в удалённом чате недоступен", name)
		return res
	}
	raw, _ := json.Marshal(args)
	fmt.Printf("\n[tool] %s %s  (на госте)\n", name, shortToolArgs(call.Function.Arguments))
	start := time.Now()
	r, ok := remoteSubmit(st.reader, st.base, st.secret, st.code, st.key, name, raw, st.events)
	res.Dur = time.Since(start)
	if !ok {
		if st.guestGone() {
			st.remoteClosed = true
			res.Note = "гость закрыл сессию"
		} else {
			res.Note = "гость не ответил (таймаут или занят)"
		}
		return res
	}
	if !r.OK {
		res.Note = firstNonEmpty(strings.TrimSpace(r.Out), "гость отказал в выполнении")
		return res
	}
	res.OK = true
	res.Out = truncate(r.Out, toolMaxReadBytes)
	fmt.Printf("      -> OK, %d симв., %.2f с\n", len([]rune(res.Out)), res.Dur.Seconds())
	return res
}

// remoteReportUserPrompt — требование к тексту для КЛИЕНТА: два раздела,
// без кода и команд. Отдельной функцией, чтобы формулировка проверялась
// тестом, а не жила только в голове.
func remoteReportUserPrompt(note string) string {
	p := "Сформируй отчёт для клиента на русском, простым языком, РОВНО двумя разделами с такими заголовками:\n" +
		"ОБЩИЙ ИТОГ\n" +
		"<2–4 предложения: что проверяли, чем кончилось, что делать дальше>\n\n" +
		"ПО ПУНКТАМ РАБОТЫ\n" +
		"1. <что делали> — <что нашли>\n" +
		"2. ...\n" +
		"Пункты — по фактическим шагам этой сессии (выводы команд уже есть в истории), не выдумывай. " +
		"Без блоков кода, без команд, без путей и без технического жаргона: это читает клиент. " +
		"Не упоминай модель, уровни доступа и защиту."
	if note != "" {
		p += " Учти заметку оператора: " + note
	}
	return p
}

// remoteChatReport — /report: модель пишет текст для клиента, гость печатает
// его в СВОЁМ окне (то же, что `report` в старой консоли). В историю чата
// отчёт не подмешивается как вопрос — только как реплика ассистента.
// Толкование для оператора — отдельно (/why), в отчёт оно не попадает.
func (st *opState) remoteChatReport(history []Message, note string) []Message {
	prompt := remoteReportUserPrompt(note)
	hist := append(append([]Message(nil), history...), Message{Role: "user", Content: prompt})
	fmt.Println("\n── ОТЧЁТ КЛИЕНТУ (уходит в его окно) ──")
	text, _, provider, ttft, err := streamAnswer(st.cfg, hist, nil)
	if err != nil {
		fmt.Printf("\n[ERROR] отчёт не сформирован: %v\n", err)
		return history
	}
	raw, _ := json.Marshal(map[string]any{"text": text})
	res, ok := remoteSubmit(st.reader, st.base, st.secret, st.code, st.key, "report", raw, st.events)
	if !ok {
		if st.guestGone() {
			st.remoteClosed = true
		}
		fmt.Println("[!] сессия закрыта — отчёт не отправлен.")
		return history
	}
	if !res.OK {
		fmt.Printf("[!] отчёт не дошёл до окна клиента: %s\n", strings.TrimSpace(res.Out))
		return history
	}
	fmt.Printf("\n[OK] отчёт выведен в окно клиента (%s, ttft %.2f с).\n", provider.Name, ttft.Seconds())
	return append(history,
		Message{Role: "assistant", Content: text},
		Message{Role: "user", Content: "Отчёт выведен в окно клиента."})
}

// remoteChatPrompt — то, что модель обязана знать про удалённую сессию.
func remoteChatPrompt(host, user, osName, workspace string) string {
	var b strings.Builder
	b.WriteString("СЕССИЯ УДАЛЁННАЯ. Ты работаешь с компьютером клиента")
	if host != "" {
		fmt.Fprintf(&b, " (%s", host)
		if user != "" {
			fmt.Fprintf(&b, ", пользователь %s", user)
		}
		b.WriteString(")")
	}
	b.WriteString(", а не с тем, на котором идёт чат. ")
	if osName != "" {
		fmt.Fprintf(&b, "Операционная система гостя: %s. ", osName)
	}
	if workspace != "" {
		fmt.Fprintf(&b, "Текущий каталог гостя: %s. ", workspace)
	}
	b.WriteString("Инструменты read_file, grep_search, file_glob_search, quick_probe и hardware_health " +
		"выполняются НА ГОСТЕ, поэтому пути указывай гостевые (для Windows — с буквой диска), " +
		"а относительные разрешаются от каталога гостя. Не выдумывай содержимое файлов и вывод " +
		"команд: если инструмент вернул ошибку — скажи, что данных нет. " +
		"Команды для гостя давай одним блоком ```cmd … ``` (Windows) или ```bash … ``` (Linux), " +
		"по одной в строке; их выполнит оператор после подтверждения. " +
		"Не читай и не проси секреты (ключи, пароли, .ssh, config с токенами).")
	return b.String()
}
