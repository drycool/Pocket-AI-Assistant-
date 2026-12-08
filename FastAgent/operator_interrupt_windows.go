//go:build windows

// operator_interrupt_windows.go — Ctrl+C в Windows-консоли оператора.
//
// В conhost без режима выделения мышью (QuickEdit) текст не выделить и не
// скопировать, а Ctrl+C по умолчанию завершает программу — оператора
// выбрасывает в шелл. Поэтому:
//   - ставим SetConsoleCtrlHandler: Ctrl+C и Ctrl+Break съедаются (возврат 1)
//     и превращаются в «перестань ждать», процесс живёт дальше;
//   - включаем QuickEdit: выделение мышью, Enter или правый клик — копировать,
//     правый клик — вставить. Это и есть копипаст, которого «нет»;
//   - закрытие окна (CTRL_CLOSE), выход из сеанса и выключение по-прежнему
//     закрывают сессию на брокере — здесь выход настоящий.

package main

import (
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Callback-функции обязаны жить в глобальных переменных: сборщик мусора не
// должен унести Go-функцию, адрес которой остался в Windows.
var (
	opCtrlCallback uintptr
	opExitCallback uintptr
	opCtrlOnce     sync.Once
	opExitOnce     sync.Once
)

// installOperatorCtrlC — Ctrl+C/Ctrl+Break не завершают процесс, а режим
// выделения мышью делает возможным копипаст.
func installOperatorCtrlC() {
	enableConsoleQuickEdit()
	opCtrlOnce.Do(func() {
		cb := syscall.NewCallback(func(ctrl uintptr) uintptr {
			switch ctrl {
			case 0, 1: // CTRL_C_EVENT, CTRL_BREAK_EVENT
				operatorInterrupted()
				return 1 // сигнал съеден: выйти обязаны только по exit
			}
			return 0
		})
		opCtrlCallback = cb
		kernel32 := syscall.NewLazyDLL("kernel32.dll")
		// Второй аргумент TRUE: добавить обработчик, а не заменить чужие.
		_, _, _ = kernel32.NewProc("SetConsoleCtrlHandler").Call(cb, 1)
	})
}

// installOperatorExit — закрытие окна и завершение сеанса закрывают сессию на
// брокере. Windows даёт обработчику CTRL_CLOSE около пяти секунд, поэтому
// ждём ответ брокера не дольше трёх.
func installOperatorExit(closeSession func()) {
	opExitOnce.Do(func() {
		cb := syscall.NewCallback(func(ctrl uintptr) uintptr {
			switch ctrl {
			case 2, 5, 6: // CTRL_CLOSE_EVENT, CTRL_LOGOFF_EVENT, CTRL_SHUTDOWN_EVENT
				done := make(chan struct{})
				go func() {
					closeSession()
					close(done)
				}()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
				}
			}
			return 0
		})
		opExitCallback = cb
		kernel32 := syscall.NewLazyDLL("kernel32.dll")
		_, _, _ = kernel32.NewProc("SetConsoleCtrlHandler").Call(cb, 1)
	})
}

// enableConsoleQuickEdit — включить «выделение мышью» (QuickEdit) в текущем
// окне. ENABLE_EXTENDED_FLAGS обязателен вместе с QuickEdit: без него
// Windows игнорирует флаг. Если stdin — не консоль (пайп, файл), вызов тихо
// ничего не делает.
func enableConsoleQuickEdit() {
	const (
		enableQuickEdit  = 0x0040
		enableInsertMode = 0x0020
		enableExtended   = 0x0080
	)
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getMode := kernel32.NewProc("GetConsoleMode")
	setMode := kernel32.NewProc("SetConsoleMode")
	h := os.Stdin.Fd()
	var mode uint32
	if r, _, _ := getMode.Call(h, uintptr(unsafe.Pointer(&mode))); r == 0 {
		return
	}
	mode |= enableQuickEdit | enableInsertMode | enableExtended
	_, _, _ = setMode.Call(h, uintptr(mode))
}
