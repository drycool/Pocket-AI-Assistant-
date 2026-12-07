//go:build windows

// secretinput_windows.go — ввод ключа без эха средствами консоли Windows.
// Внешних зависимостей нет: только kernel32 через syscall (как privileges).

package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32dll        = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32dll.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32dll.NewProc("SetConsoleMode")
)

const enableEchoInput = 0x0004

// readSecretInteractive — ввод ключа на сеанс: символы не отображаются.
// Если stdin не консоль (пайп, двойной щёлчок без терминала) — errNoTerminal.
func readSecretInteractive() (string, error) {
	if !stdinIsTerminal() {
		return "", errNoTerminal
	}
	h := syscall.Handle(os.Stdin.Fd())
	var mode uint32
	if r, _, _ := procGetConsoleMode.Call(uintptr(h), uintptr(unsafe.Pointer(&mode))); r == 0 {
		return "", fmt.Errorf("не удалось прочитать режим консоли; задайте FA_API_KEY")
	}
	if r, _, _ := procSetConsoleMode.Call(uintptr(h), uintptr(mode&^enableEchoInput)); r == 0 {
		return "", fmt.Errorf("не удалось отключить эхо консоли; задайте FA_API_KEY")
	}
	fmt.Print("Ключ API (не отображается, Enter — из конфига): ")
	s, err := readLineNoBuffer(os.Stdin)
	_, _, _ = procSetConsoleMode.Call(uintptr(h), uintptr(mode))
	fmt.Println()
	return strings.TrimSpace(s), err
}
