//go:build !windows

// remote_close_unix.go — гостевой процесс на Linux: Ctrl+C, SIGTERM и
// закрытие терминала должны закрыть сессию, а не оставить её висеть на
// брокере до TTL. Раньше процесс просто умирал, и оператор ждал гостя,
// которого уже не было.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

// installCloseHandler — перехват сигналов завершения. onClose вызывается
// один раз; после него процесс выходит.
func installCloseHandler(onClose func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-ch
		fmt.Println("\n  Закрываю сессию…")
		onClose()
		os.Exit(0)
	}()
}
