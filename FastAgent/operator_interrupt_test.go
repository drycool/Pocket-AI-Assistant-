package main

import (
	"io"
	"strings"
	"testing"
	"time"
)

// Fire закрывает текущее ожидание, но не «портит» следующее: после одного
// Ctrl+C команды не должны отваливаться одна за другой.
func TestInterruptHubFireReplacesChannel(t *testing.T) {
	h := newInterruptHub()
	first := h.Chan()
	h.Fire()
	select {
	case <-first:
	default:
		t.Fatal("Ctrl+C не закрыл текущее ожидание")
	}
	second := h.Chan()
	select {
	case <-second:
		t.Fatal("новое ожидание уже отменено — после одного Ctrl+C отвалилось бы всё")
	default:
	}
	if first == second {
		t.Fatal("канал ожиданий не заменён после Ctrl+C")
	}
}

// nil-хаб — это «сигналом не управляем»: канал не срабатывает вовсе.
func TestInterruptHubNilChannel(t *testing.T) {
	if ch := ctrlCChan(); ch != nil {
		// в тестах opInterrupts обычно nil, но другой тест мог его выставить
		select {
		case <-ch:
			t.Fatal("без хаба канал ожиданий сработал")
		default:
		}
	}
}

// Ctrl+C будит заблокированное чтение маркером, не закрывая очередь.
func TestLineSourceInterruptWakesReader(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	s := newLineSource(pr, false)

	s.Interrupt()
	line, err := s.ReadString('\n')
	if err != nil || !ctrlCLine(line) {
		t.Fatalf("после Interrupt ждали маркер, получили %q, %v", line, err)
	}

	if _, err := pw.Write([]byte("exit\n")); err != nil {
		t.Fatal(err)
	}
	line, err = s.ReadString('\n')
	if err != nil || line != "exit\n" {
		t.Fatalf("настоящий ввод после маркера потерян: %q, %v", line, err)
	}
}

// Маркер после конца ввода не должен ронять процесс паникой «send on closed
// channel»: Ctrl+C может прийти в тот же момент, когда stdin закрылся.
func TestLineSourceInterruptAfterEOF(t *testing.T) {
	pr, pw := io.Pipe()
	s := newLineSource(pr, false)
	_ = pw.Close()
	if _, err := s.ReadString('\n'); err != io.EOF {
		t.Fatalf("ждали EOF, получили %v", err)
	}
	s.Interrupt() // не должно паниковать
}

// Ожидание ответа гостя прерывается Ctrl+C, а не висит до таймаута.
func TestWaitResultCancelledByCtrlC(t *testing.T) {
	opInterrupts = newInterruptHub()
	defer func() { opInterrupts = nil }()

	events := make(chan remoteEvent)
	go func() {
		time.Sleep(10 * time.Millisecond)
		operatorInterrupted()
	}()
	start := time.Now()
	if _, ok := remoteWaitResult(events, "id", 5*time.Second); ok {
		t.Fatal("ожидание не прервано сигналом")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("Ctrl+C не разбудил ожидание: ждали %.1f с", time.Since(start).Seconds())
	}
}

// Ctrl+C на вопросе «выполнить?» — это ответ «нет», а не завершение процесса.
func TestConfirmCtrlCIsNo(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	s := newLineSource(pr, false)
	s.Interrupt()
	out := captureStdout(t, func() {
		if confirm(s, "Выполнить? (y/n): ", "y") {
			t.Fatal("Ctrl+C не должен считаться согласием")
		}
	})
	if !strings.Contains(out, "Ctrl+C принят") {
		t.Fatalf("после Ctrl+C в подтверждении нет подсказки:\n%s", out)
	}
}
