//go:build !windows

// secretinput_unix.go — ввод ключа без эха на Linux/Pi (stty -echo).
// На Windows-госте используется secretinput_windows.go.

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func readSecretInteractive() (string, error) {
	if !stdinIsTerminal() {
		return "", errNoTerminal
	}
	off := exec.Command("stty", "-echo")
	off.Stdin = os.Stdin
	if err := off.Run(); err != nil {
		return "", fmt.Errorf("stty -echo: %v; задайте FA_API_KEY", err)
	}
	defer func() {
		on := exec.Command("stty", "echo")
		on.Stdin = os.Stdin
		_ = on.Run()
	}()
	fmt.Print("Ключ API (не отображается, Enter — из конфига): ")
	s, err := readLineNoBuffer(os.Stdin)
	fmt.Println()
	return strings.TrimSpace(s), err
}
