//go:build windows

// remote_close_windows.go — закрытие окна клиента закрывает и сессию.
//
// Go на Windows превращает Ctrl+C в os.Interrupt, но крестик окна
// (CTRL_CLOSE_EVENT) и выключение сеанса процесс убивают сразу, без сигнала:
// сессия оставалась висеть на брокере, пока оператор не поймёт, что ждёт
// пустоту. Поэтому ставим свой обработчик консольных событий: он успевает
// отправить брокеру /fa/close, а уже потом система завершает процесс.
package main

import (
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
)

// kernel32!SetConsoleCtrlHandler — одна функция, поэтому syscall.NewLazyDLL,
// а не зависимость на golang.org/x/sys (go.mod проекта пустой).
var (
	consoleCtrlCallback uintptr // держим ссылку: GC не должен съесть callback
	consoleCtrlOnce     sync.Once
)

func installCloseHandler(onClose func()) {
	cb := syscall.NewCallback(func(ctrl uintptr) uintptr {
		switch ctrl {
		case 0, 1, 2, 5, 6: // CTRL_C, CTRL_BREAK, CTRL_CLOSE, CTRL_LOGOFF, CTRL_SHUTDOWN
			consoleCtrlOnce.Do(func() {
				done := make(chan struct{})
				go func() {
					onClose()
					close(done)
				}()
				// Windows даёт обработчику около 5 секунд на CTRL_CLOSE.
				select {
				case <-done:
				case <-time.After(3 * time.Second):
				}
			})
			// Ctrl+C мы «съели» (вернули 1), значит выйти обязаны сами.
			// Для закрытия окна Windows завершит процесс и без нас.
			fmt.Println()
			os.Exit(0)
			return 1
		}
		return 0
	})
	consoleCtrlCallback = cb
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("SetConsoleCtrlHandler")
	// Второй аргумент TRUE: добавить обработчик, а не заменить.
	_, _, _ = proc.Call(cb, 1)
}
