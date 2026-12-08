//go:build !windows

// operator_interrupt_unix.go — Ctrl+C на Linux/pi5 не завершает сессию
// оператора. Раньше SIGINT убивал процесс, и оператор оказывался в шелле:
// сессия на брокере висела до TTL, архив не сохранялся. Теперь Ctrl+C
// закрывает ожидание и будит ввод, а выйти можно только словами exit/quit.

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// installOperatorCtrlC — перехват SIGINT. Обработчик живёт отдельной
// горутиной: сам по себе signal.Notify без чтения канала лишь «съедает»
// сигнал, но не даёт нам реакции.
func installOperatorCtrlC() {
	ch := make(chan os.Signal, 4)
	signal.Notify(ch, os.Interrupt)
	go func() {
		for range ch {
			operatorInterrupted()
		}
	}()
}

// installOperatorExit — закрытие окна/SSH (SIGHUP, SIGTERM) закрывает сессию
// на брокере, а не оставляет её висеть. Это не Ctrl+C: здесь выход настоящий.
func installOperatorExit(closeSession func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP, syscall.SIGTERM)
	go func() {
		<-ch
		closeSession()
		os.Exit(0)
	}()
}
