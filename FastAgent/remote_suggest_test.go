package main

import (
	"strings"
	"testing"
)

// Блок «человеку» не исполняется автоматически, но должен попасть в список
// команд по номерам: именно его оператор иначе набирал бы руками.
func TestExtractManualCommandsOnlyFromManualBlocks(t *testing.T) {
	answer := "Сначала посмотрим службы:\n\n```cmd\nsc query WSearch\n```\n\n" +
		"А это уже вручную, от администратора:\n\n```cmd-manual\n" +
		"bcdedit /enum all\n" +
		"# комментарий не нужен\n" +
		"bcdboot C:\\Windows /f UEFI\n```\n"
	got := extractManualCommands(answer)
	want := []string{"bcdedit /enum all", "bcdboot C:\\Windows /f UEFI"}
	if len(got) != len(want) {
		t.Fatalf("ожидали %d команд, получили %d: %v", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("команда %d: получили %q, ждали %q", i+1, got[i], want[i])
		}
	}
	// Обычный блок команд остаётся забота агента: в этот список он не входит.
	if cmd := extractManualCommands("```cmd\nwhoami\n```\n"); len(cmd) != 0 {
		t.Fatalf("обычный блок не должен считаться ручным: %v", cmd)
	}
}

func TestSuggestedFromAnswerKeepsOrderAndBothSources(t *testing.T) {
	answer := "```cmd\nipconfig /all\n```\n\n```cmd-manual\nroute print\n```\n"
	got := suggestedFromAnswer(answer)
	want := []string{"ipconfig /all", "route print"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("получили %v, ждали %v", got, want)
	}
}

func TestSuggestionListPickAndShow(t *testing.T) {
	var s suggestionList
	s.Set([]string{"  ipconfig /all ", "", "route print", "route print"})
	if s.Len() != 2 {
		t.Fatalf("после очистки должно остаться 2 команды, осталось %d", s.Len())
	}
	if _, ok := s.Pick(0); ok {
		t.Fatal("нумерация с 1: Pick(0) должен отказать")
	}
	if cmd, ok := s.Pick(2); !ok || cmd != "route print" {
		t.Fatalf("Pick(2) = %q, %v", cmd, ok)
	}
	if _, ok := s.Pick(3); ok {
		t.Fatal("Pick(3) за границей списка должен отказать")
	}

	out := captureStdout(t, func() { s.Show("run") })
	for _, want := range []string{"КОМАНДЫ ИЗ ОТВЕТА", "1) ipconfig /all", "2) route print", "run 1 … run 2"} {
		if !strings.Contains(out, want) {
			t.Fatalf("в списке нет %q:\n%s", want, out)
		}
	}
	// Пустой список молчит: нечего показывать.
	if out := captureStdout(t, func() { var empty suggestionList; empty.Show("run") }); out != "" {
		t.Fatalf("пустой список что-то напечатал: %q", out)
	}
}

func TestSuggestionRef(t *testing.T) {
	cases := []struct {
		line string
		n    int
		ok   bool
	}{
		{"run 2", 2, true},
		{"RUN #3", 3, true},
		{"r 1", 1, true},
		{"  run 5  ", 5, true},
		{"run ipconfig /all", 0, false},
		{"run 2 extra", 0, false},
		{"run 0", 0, false},
		{"run -1", 0, false},
		{"run", 0, false},
		{"runx 2", 0, false},
	}
	for _, c := range cases {
		n, ok := suggestionRef(c.line)
		if ok != c.ok || n != c.n {
			t.Fatalf("suggestionRef(%q) = %d, %v; ждали %d, %v", c.line, n, ok, c.n, c.ok)
		}
	}
}

func TestCtrlCLine(t *testing.T) {
	if !ctrlCLine(interruptMarker + "\n") {
		t.Fatal("маркер Ctrl+C не узнан")
	}
	for _, line := range []string{"exit", "", "run 1", " оператор> "} {
		if ctrlCLine(line) {
			t.Fatalf("обычная строка %q принята за Ctrl+C", line)
		}
	}
}
