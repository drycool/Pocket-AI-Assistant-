// operator_interrupt.go — Ctrl+C в консоли ОПЕРАТОРА: не выход, а знак
// «перестань ждать».
//
// Живая жалоба владельца 08.12.2026: в терминале удалённого доступа нет
// копипаста, команды модели приходилось набирать руками, а Ctrl+C или
// Shift+Ctrl+C выбрасывали из программы в шелл. Для оператора это потеря
// сессии: гостя уже подключили, архив не сохранён, журнал не забран.
//
// Поэтому здесь две вещи. Первая — сигнал Ctrl+C не завершает процесс: он
// закрывает текущее ожидание ответа гостя (interruptHub) и кладёт в очередь
// ввода строку-маркер, чтобы проснулся и читающий цикл (lineSource.Interrupt).
// Вторая — платформенные обработчики (operator_interrupt_unix.go и
// operator_interrupt_windows.go): на Linux это os/signal, на Windows —
// SetConsoleCtrlHandler плюс режим выделения мышью, без которого в conhost
// выделить и скопировать текст нечем.
package main

import (
	"fmt"
	"strings"
	"sync"
)

// interruptHub — «нажали Ctrl+C» для всех, кто ждёт гостя. Канал заменяется
// сразу после срабатывания: следующее ожидание не должно быть уже отменено,
// иначе после одного Ctrl+C отваливались бы все команды подряд.
type interruptHub struct {
	mu sync.Mutex
	ch chan struct{}
}

func newInterruptHub() *interruptHub {
	return &interruptHub{ch: make(chan struct{})}
}

// Chan — канал текущего ожидания. nil-канал в select не срабатывает никогда,
// поэтому хаб может быть не создан (тесты, одиночная команда).
func (h *interruptHub) Chan() <-chan struct{} {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ch
}

// Fire — закрыть текущее ожидание и завести новое.
func (h *interruptHub) Fire() {
	if h == nil {
		return
	}
	h.mu.Lock()
	ch := h.ch
	h.ch = make(chan struct{})
	h.mu.Unlock()
	close(ch)
}

// opInput — единственный читатель stdin операторской сессии. Нужен обработчику
// сигнала: он будит заблокированное чтение маркером. nil — не операторская
// сессия (гость, тесты).
var opInput *lineSource

// opInterrupts — хаб ожиданий операторской сессии. nil — ожидания не
// отменяются сигналом.
var opInterrupts *interruptHub

// ctrlCChan — канал «нажат Ctrl+C» для текущего ожидания.
func ctrlCChan() <-chan struct{} {
	if opInterrupts == nil {
		return nil
	}
	return opInterrupts.Chan()
}

// ctrlCLine — строка из очереди ввода оказалась маркером Ctrl+C.
func ctrlCLine(line string) bool {
	return strings.TrimSpace(line) == interruptMarker
}

// printCtrlCHint — что видит оператор после Ctrl+C: сессия жива, выход есть.
func printCtrlCHint() {
	fmt.Println("[i] Ctrl+C принят: сессия не закрыта, команда на госте не отменяется. Выход — exit (в чате /exit).")
}

// operatorInterrupted — общая часть обработчиков Unix и Windows.
func operatorInterrupted() {
	if opInterrupts != nil {
		opInterrupts.Fire()
	}
	if opInput != nil {
		opInput.Interrupt()
	}
}
