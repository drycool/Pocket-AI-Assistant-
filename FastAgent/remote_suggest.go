// remote_suggest.go — команды из ответа модели, которые агент НЕ выполнил
// сам: их запускают номером, а не перепечатывают.
//
// Зачем: в терминале удалённого доступа оператор часто не может скопировать
// строку из ответа (нет выделения мышью, Ctrl+C выбрасывает из программы), а
// набирать `powershell -NoProfile -Command "Get-Service | …"` руками — это
// минуты и опечатки. Модель уже сказала, что делать; оператор должен иметь
// возможность сказать «выполни вторую» — `run 2` в консоли, `/run 2` в чате.
//
// Исполнение не становится самовольным: команда по-прежнему уходит на гость
// через подписанный канал и проходит политику гостя; изменение — только после
// y/n оператора (см. remoteSubmit).
package main

import (
	"fmt"
	"strconv"
	"strings"
)

// suggestionList — последний список предложенных команд, нумерация с 1.
type suggestionList struct {
	cmds []string
}

// Set — заменить список. Пустые и повторяющиеся строки отбрасываются: иначе
// «run 2» мог бы второй раз запустить уже выполненное.
func (s *suggestionList) Set(cmds []string) {
	s.cmds = nil
	seen := make(map[string]bool, len(cmds))
	for _, c := range cmds {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		s.cmds = append(s.cmds, c)
	}
}

// Len — сколько команд в списке.
func (s *suggestionList) Len() int { return len(s.cmds) }

// Pick — команда по номеру из списка. n — то, что оператор набрал (с 1).
func (s *suggestionList) Pick(n int) (string, bool) {
	if n < 1 || n > len(s.cmds) {
		return "", false
	}
	return s.cmds[n-1], true
}

// Show — напечатать список и рычаг запуска. how: "run" в консоли, "/run" в
// чате. Если команд нет — молчим: нечего показывать.
func (s *suggestionList) Show(how string) {
	if len(s.cmds) == 0 {
		return
	}
	fmt.Println("\n── КОМАНДЫ ИЗ ОТВЕТА (номер вместо набора) ──")
	for i, c := range s.cmds {
		fmt.Printf("  %d) %s\n", i+1, c)
	}
	if len(s.cmds) == 1 {
		fmt.Printf("  выполнить: %s 1\n", how)
		return
	}
	fmt.Printf("  выполнить: %s 1 … %s %d\n", how, how, len(s.cmds))
}

// extractManualCommands — команды из блоков «человеку» (```cmd-manual и
// синонимы). extractCommands такие блоки вырезает и НЕ исполняет: модель
// сказала, что это делает человек. Здесь мы их тоже не исполняем — только
// нумеруем, чтобы оператор мог запустить нужную, не набирая её.
func extractManualCommands(answer string) []string {
	var cmds []string
	for _, block := range reManualBlock.FindAllString(answer, -1) {
		for i, line := range strings.Split(block, "\n") {
			if i == 0 { // строка с открывающей меткой ```cmd-manual
				continue
			}
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "```") {
				continue
			}
			if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "rem ") || strings.HasPrefix(line, "::") {
				continue
			}
			cmds = append(cmds, line)
		}
	}
	return cmds
}

// suggestedFromAnswer — всё, что можно запустить номером: обычные блоки
// команд (```cmd/```bash) плюс блоки «человеку».
func suggestedFromAnswer(answer string) []string {
	return append(extractCommands(answer), extractManualCommands(answer)...)
}

// suggestionRef — «run 2» / «run #2» → номер команды из последнего ответа.
// Разбирается только эта форма: «run 2» без сохранённого списка остаётся
// командой «2», как и было.
func suggestionRef(line string) (int, bool) {
	f := strings.Fields(strings.TrimSpace(line))
	if len(f) != 2 {
		return 0, false
	}
	switch strings.ToLower(f[0]) {
	case "run", "r":
	default:
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(f[1], "#"))
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}
