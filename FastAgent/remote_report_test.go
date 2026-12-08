// remote_report_test.go — /report и /why: два разных адресата.
//
// Решение владельца 08.12.2026: толкование модели («что означает вывод») —
// оператору в его терминал по запросу why; /report — клиенту, двумя
// разделами («общий итог» и «по пунктам работы»). Тесты держат границу:
// отчёт не содержит команд, путей и видов шагов, а промпт why прямо говорит,
// что клиент этого не увидит.
package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseRemoteCommandWhy(t *testing.T) {
	for _, tc := range []struct {
		line string
		want string
	}{
		{"why", ""},
		{"why почему диск переполнен", "почему диск переполнен"},
		{"explain что за ошибка 740", "что за ошибка 740"},
		{"объясни странный код возврата", "странный код возврата"},
		{"толкование", ""},
	} {
		kind, args, quit, err := parseRemoteCommand(tc.line)
		if err != nil || quit || kind != "why" {
			t.Fatalf("%q: kind=%q quit=%v err=%v", tc.line, kind, quit, err)
		}
		var a struct {
			Question string `json:"question"`
		}
		if jerr := json.Unmarshal(args, &a); jerr != nil {
			t.Fatalf("%q: %v", tc.line, jerr)
		}
		if a.Question != tc.want {
			t.Fatalf("%q: вопрос %q, ждали %q", tc.line, a.Question, tc.want)
		}
	}
}

func TestBuildExplainPrompt(t *testing.T) {
	got := buildExplainPrompt(explainInput{
		Host: "GIGA",
		Line: "run ipconfig /all",
		Kind: "run",
		Res:  &remoteResult{OK: false, Exit: 1, Out: "ошибка прав"},
		Prev: []string{"fa> quick — ок"},
	})
	for _, want := range []string{
		"только для оператора",
		"GIGA",
		"fa> run ipconfig /all",
		"ОТКАЗ/ОШИБКА",
		"код возврата 1",
		"ошибка прав",
		"fa> quick — ок",
		"Вопрос оператора: что это значит",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("в промпте why нет %q:\n%s", want, got)
		}
	}
}

// Отчёт оператора с готовой структурой не переписываем.
func TestClientReportKeepsStructuredNote(t *testing.T) {
	a := newSessionArchive("abc123", "http://127.0.0.1:8866")
	a.Add("quick", "quick", remoteResult{OK: true})
	note := "ОБЩИЙ ИТОГ\nВсё хорошо.\n\nПО ПУНКТАМ РАБОТЫ\n1. Проверка — ок."
	if got := a.ClientReportWithNote(note); got != note {
		t.Fatalf("структурированный отчёт переписан:\n%s", got)
	}
}

// Заметка оператора становится «общим итогом», пункты — из шагов.
func TestClientReportWithNoteUsesSections(t *testing.T) {
	a := newSessionArchive("abc123", "http://127.0.0.1:8866")
	a.GuestHost = "PC1"
	a.Add("quick", "quick", remoteResult{OK: true})
	got := a.ClientReportWithNote("Компьютер проверен, всё хорошо")
	if !strings.Contains(got, "ОБЩИЙ ИТОГ\nКомпьютер проверен, всё хорошо.\n") {
		t.Errorf("заметка не стала общим итогом:\n%s", got)
	}
	if !strings.Contains(got, "ПО ПУНКТАМ РАБОТЫ\n1. Быстрый осмотр компьютера — выполнено.") {
		t.Errorf("пункты работы не собраны:\n%s", got)
	}
}

// Одинаковые шаги группируются: клиенту не нужны двадцать строк «команда».
func TestClientItemsGrouping(t *testing.T) {
	a := newSessionArchive("abc123", "http://127.0.0.1:8866")
	a.Add("run a", "run", remoteResult{OK: true})
	a.Add("run b", "run", remoteResult{OK: true})
	a.Add("run c", "run", remoteResult{OK: false, Exit: 1})
	a.Add("quick", "quick", remoteResult{OK: true})
	items := a.clientItems()
	if len(items) != 2 {
		t.Fatalf("пунктов %d, ждали 2: %v", len(items), items)
	}
	for _, want := range []string{
		"Выполнение команд проверки — 3 шага, 1 не выполнено (защита отклонила).",
		"Быстрый осмотр компьютера — выполнено.",
	} {
		found := false
		for _, it := range items {
			if it == want {
				found = true
			}
		}
		if !found {
			t.Errorf("нет пункта %q: %v", want, items)
		}
	}
}

// Промпт клиентского отчёта требует оба раздела и не пускает код/команды.
func TestRemoteReportUserPrompt(t *testing.T) {
	got := remoteReportUserPrompt("обратить внимание на диск")
	for _, want := range []string{"ОБЩИЙ ИТОГ", "ПО ПУНКТАМ РАБОТЫ", "Без блоков кода", "обратить внимание на диск"} {
		if !strings.Contains(got, want) {
			t.Errorf("в промпте отчёта нет %q:\n%s", want, got)
		}
	}
}
