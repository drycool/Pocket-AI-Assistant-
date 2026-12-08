// remote_explain.go — толкование вывода модели для ОПЕРАТОРА (не для клиента).
//
// Разделение задано владельцем на живой сессии 08.12.2026: `/report` — это
// текст для КЛИЕНТА (два раздела: общий итог и по пунктам работы), а
// объяснение «что означает этот вывод» — рабочая реплика оператору в ЕГО
// терминале. Раньше, чтобы получить толкование модели, приходилось делать
// /report, и тот же текст уходил в окно клиента. Теперь это разные вещи:
// why объясняет здесь и никуда не отправляется, report уходит клиенту.
package main

import (
	"fmt"
	"strings"
	"time"
)

const (
	// explainOutputMax — сколько вывода последнего шага видит модель. Больше
	// не нужно: толкование опирается на суть, а не на килобайты лога.
	explainOutputMax = 8 << 10
	// explainPrevMax — сколько предыдущих шагов идёт контекстом (без вывода).
	explainPrevMax = 3
)

// explainableKind — шаги, которые имеет смысл объяснять оператору. Служебные
// записи (отчёт, смена уровня, забор журнала, сохранение архива) — нет: это
// не результаты диагностики.
func explainableKind(kind string) bool {
	switch kind {
	case "report", "level", "journal", "save", "why":
		return false
	}
	return true
}

// lastExplainableIndex — индекс последнего шага с выводом, или -1.
func lastExplainableIndex(a *sessionArchive) int {
	if a == nil {
		return -1
	}
	for i := len(a.Entries) - 1; i >= 0; i-- {
		e := a.Entries[i]
		if e.Res != nil && explainableKind(e.Kind) {
			return i
		}
	}
	return -1
}

// explainInput — всё, что видит модель при толковании одного шага.
type explainInput struct {
	Host     string
	Line     string
	Kind     string
	Res      *remoteResult
	Prev     []string // предыдущие шаги одной строкой: «fa> … — ок»
	Question string
}

// explainSystemPrompt — роль модели. Отдельно от systemPrompt() локального
// агента: там политика уровней ЭТОЙ машины, а здесь — разбор чужого вывода.
func explainSystemPrompt() string {
	return "Ты — инженер выездной диагностики Windows/Linux. Оператор только что выполнил " +
		"команду на удалённом компьютере клиента и просит толкование вывода. " +
		"Пиши по-русски, кратко и технически точно. Не выдумывай фактов, которых нет в выводе; " +
		"если данных мало — так и скажи и укажи, что проверить. Это рабочая реплика для оператора, " +
		"а не отчёт для клиента: не оформляй её как сообщение клиенту и не смягчай формулировки. " +
		"Не выводи секреты и не предлагай опасных команд без необходимости."
}

// buildExplainPrompt — данные шага для модели. Тест проверяет, что в промпт
// попадают команда, код возврата и предупреждение «клиент этого не увидит».
func buildExplainPrompt(in explainInput) string {
	var b strings.Builder
	b.WriteString("Толкование последнего шага удалённой сессии. Это сообщение только для оператора: клиент его не увидит.\n")
	if in.Host != "" {
		fmt.Fprintf(&b, "Гость: %s.\n", in.Host)
	}
	fmt.Fprintf(&b, "Шаг оператора: fa> %s\n", in.Line)
	if in.Res != nil {
		state := "выполнено"
		if !in.Res.OK {
			state = "ОТКАЗ/ОШИБКА"
		}
		fmt.Fprintf(&b, "Итог: %s, код возврата %d, %.2f с.\n", state, in.Res.Exit, float64(in.Res.MS)/1000)
	}
	out := ""
	if in.Res != nil {
		out = strings.TrimRight(in.Res.Out, "\n")
	}
	if strings.TrimSpace(out) == "" {
		b.WriteString("Вывод: пустой (команда ничего не напечатала).\n")
	} else {
		fmt.Fprintf(&b, "Вывод:\n%s\n", truncate(out, explainOutputMax))
	}
	if len(in.Prev) > 0 {
		b.WriteString("\nПредыдущие шаги (контекст, без вывода):\n")
		for _, p := range in.Prev {
			fmt.Fprintf(&b, "- %s\n", p)
		}
	}
	if q := strings.TrimSpace(in.Question); q != "" {
		fmt.Fprintf(&b, "\nВопрос оператора: %s\n", q)
	} else {
		b.WriteString("\nВопрос оператора: что это значит и что делать дальше?\n")
	}
	b.WriteString("\nОтветь: что означает вывод; что в порядке и что нет; вероятная причина; следующий шаг. " +
		"Кратко. Если предлагаешь команду для следующего шага — дай её отдельным блоком ```cmd " +
		"(Windows) или ```bash (Linux), по одной в строке, чтобы оператор мог запустить её номером. " +
		"Без команды — просто словами, без блоков.")
	return b.String()
}

// lastExplainText — последнее толкование словами модели. Из него консоль и
// чат достают предложенные команды и нумеруют их (run N), чтобы не набирать
// руками. Отдельная переменная, потому что runExplain печатает по мере
// стриминга и возвращать текст из середины цикла неудобно.
var lastExplainText string

// runExplain — спросить модель и напечатать толкование в ТЕРМИНАЛ ОПЕРАТОРА.
// Никакой отправки гостю здесь нет и быть не должно. Возвращает текст:
// вызывающий берёт из него команды для `run N` (см. remote_suggest.go).
func runExplain(cfg Config, in explainInput) string {
	lastExplainText = ""
	fmt.Println()
	fmt.Println("── ТОЛКОВАНИЕ ВЫВОДА (только для оператора; клиенту не отправляется) ──")
	fmt.Printf("Шаг: %s\n", in.Line)
	fmt.Print("\nAI > ")
	start := time.Now()
	printed := false
	text, _, provider, ttft, err := sendMessage(cfg, []Message{
		{Role: "system", Content: explainSystemPrompt()},
		{Role: "user", Content: buildExplainPrompt(in)},
	}, nil, func(piece string) {
		printed = true
		fmt.Print(piece)
	})
	// Не-стриминговый провайдер отдаёт готовый текст без callback: без этого
	// оператор видел бы «AI >» и пустоту.
	if err == nil && !printed && strings.TrimSpace(text) != "" {
		fmt.Print(strings.TrimSpace(text))
	}
	fmt.Println()
	if err != nil {
		fmt.Printf("[!] толкование не получено: %v\n", err)
		return ""
	}
	lastExplainText = text
	fmt.Printf("[i] только для оператора: %s, ttft %.2f с, всего %.2f с. Клиенту не отправлено.\n",
		provider.Name, ttft.Seconds(), time.Since(start).Seconds())
	return text
}

// explainLastStep — why в консоли оператора: разобрать последний шаг архива.
func explainLastStep(cfg Config, arch *sessionArchive, question string) string {
	// Прошлое толкование сбрасываем сразу: иначе после «толковать нечего»
	// оператор увидел бы список команд от предыдущего why.
	lastExplainText = ""
	idx := lastExplainableIndex(arch)
	if idx < 0 {
		fmt.Println("[i] Пока нет шага с выводом — толковать нечего. Сначала quick, diag или run.")
		return ""
	}
	e := arch.Entries[idx]
	in := explainInput{
		Host:     firstNonEmpty(arch.GuestHost, ""),
		Line:     e.Line,
		Kind:     e.Kind,
		Res:      e.Res,
		Question: question,
	}
	for i := idx - 1; i >= 0 && len(in.Prev) < explainPrevMax; i-- {
		p := arch.Entries[i]
		if p.Res == nil || !explainableKind(p.Kind) {
			continue
		}
		state := "ок"
		if !p.Res.OK {
			state = "отказ"
		}
		in.Prev = append([]string{fmt.Sprintf("%s — %s", p.Line, state)}, in.Prev...)
	}
	return runExplain(cfg, in)
}

// remoteChatWhy — /why в удалённом чате: тот же разбор, но шаг известен из
// только что выполненной команды, а не из архива (чат шаги в архив не пишет).
func (st *opState) remoteChatWhy(step *guestStep, host, question string) {
	if step == nil {
		fmt.Println("[i] В этом сеансе ещё не было выполненных команд — толковать нечего.")
		return
	}
	runExplain(st.cfg, explainInput{
		Host:     host,
		Line:     "run " + step.cmd,
		Kind:     "run",
		Res:      &step.res,
		Question: question,
	})
}
