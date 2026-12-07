// keyresolve.go — этап 12: ключ модели в поле, «только на сеанс».
//
// На флешке ключ — это риск: потерял носитель — потерял ключ. Поэтому ключ
// можно задать, не записывая на диск: сначала окружение
// (FA_API_KEY / FASTAGENT_API_KEY), затем интерактивный ввод в консоли
// (ask_key=true или пустой/образцовый ключ в конфиге), и только потом файл.
//
// Введённое значение живёт только в памяти процесса: не пишется ни в
// config.fast.json, ни в журнал действий (actions_*.log), ни в сессионный JSON.

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	envAPIKey       = "FA_API_KEY"
	envAPIKeyAlt    = "FASTAGENT_API_KEY"
	keyPlaceholder  = "ВСТАВЬТЕ"
	keySourceConfig = "config"
	keySourcePrompt = "prompt"
)

// errNoTerminal — stdin не терминал: спрашивать некого, ключ надо задать
// окружением или конфигом. Отдельная ошибка, чтобы вызывающий мог отличить
// «спросить нельзя» от «спросили и не получили».
var errNoTerminal = errors.New(
	"нет терминала: задайте FA_API_KEY (или FASTAGENT_API_KEY) либо api_key в Data/config.fast.json")

// keyTargetIndex — к кому относится внешний ключ. Логика простая и
// предсказуемая: первый провайдер с настоящим ключом (обычно облачный
// DeepSeek); если таких нет — первый нелокальный; если все локальные —
// первый в списке. Локальная Ollama в роли «первого» не перехватывает ключ.
func keyTargetIndex(providers []Provider) int {
	if len(providers) == 0 {
		return -1
	}
	for i, p := range providers {
		if isRealKey(p.APIKey) {
			return i
		}
	}
	for i, p := range providers {
		if !isLocalProvider(p) {
			return i
		}
	}
	return 0
}

// isRealKey — в конфиге настоящий ключ, а не пусто/образец/ollama.
func isRealKey(v string) bool {
	v = strings.TrimSpace(v)
	if len(v) < 12 {
		return false
	}
	if strings.Contains(strings.ToUpper(v), keyPlaceholder) {
		return false
	}
	return !strings.EqualFold(v, "ollama")
}

// isLocalProvider — провайдер на этой машине/в локальной сети: ключ ему не
// нужен, и внешний ключ ему отдавать нельзя.
func isLocalProvider(p Provider) bool {
	b := strings.ToLower(p.BaseURL)
	for _, local := range []string{
		"localhost", "127.0.0.1", "0.0.0.0", "192.168.", "10.", "100.", "gpu2", "11434",
	} {
		if strings.Contains(b, local) {
			return true
		}
	}
	return false
}

// envKey — ключ из окружения с приоритетом FA_API_KEY перед FASTAGENT_API_KEY.
func envKey(getenv func(string) string) (value, name string) {
	if getenv == nil {
		return "", ""
	}
	if v := strings.TrimSpace(getenv(envAPIKey)); v != "" {
		return v, envAPIKey
	}
	if v := strings.TrimSpace(getenv(envAPIKeyAlt)); v != "" {
		return v, envAPIKeyAlt
	}
	return "", ""
}

// resolveAPIKey — единая точка выбора ключа. Возвращает источник
// (config|prompt|FA_API_KEY|FASTAGENT_API_KEY|none), чтобы вызывающий мог
// сказать оператору, откуда ключ, не печатая значение.
//
// readSecret == nil допустим (тесты/неинтерактив): тогда вопрос пропускается.
func resolveAPIKey(cfg *Config, getenv func(string) string, readSecret func() (string, error)) (string, error) {
	if cfg == nil || len(cfg.Providers) == 0 {
		return "none", nil
	}
	idx := keyTargetIndex(cfg.Providers)
	if v, name := envKey(getenv); v != "" {
		cfg.Providers[idx].APIKey = v
		return name, nil
	}
	haveConfigKey := isRealKey(cfg.Providers[idx].APIKey)
	if !cfg.AskKey && haveConfigKey {
		return keySourceConfig, nil
	}
	if readSecret == nil {
		if haveConfigKey {
			return keySourceConfig, nil
		}
		return "", errNoTerminal
	}
	v, err := readSecret()
	if errors.Is(err, errNoTerminal) {
		if haveConfigKey {
			return keySourceConfig, nil
		}
		return "", err
	}
	if err != nil {
		return "", err
	}
	v = strings.TrimSpace(v)
	if v == "" {
		if haveConfigKey {
			return keySourceConfig, nil
		}
		return "", fmt.Errorf("ключ не введён, а в конфиге его нет — работа с моделью невозможна")
	}
	cfg.Providers[idx].APIKey = v
	return keySourcePrompt, nil
}

// readLineNoBuffer читает одну строку по байту, не забирая лишнего у stdin:
// после этого REPL создаёт свой читатель, и буферизованный «хвост» потерялся
// бы вместе с первой репликой оператора.
func readLineNoBuffer(r io.Reader) (string, error) {
	var b [1]byte
	var sb strings.Builder
	for {
		n, err := r.Read(b[:])
		if n > 0 {
			switch b[0] {
			case '\n':
				return sb.String(), nil
			case '\r':
				// CRLF: CR пропускаем, перевод строки отдельный байт.
			default:
				sb.WriteByte(b[0])
			}
		}
		if err != nil {
			if err == io.EOF {
				return sb.String(), nil
			}
			return sb.String(), err
		}
	}
}

// stdinIsTerminal — есть ли у stdin консоль (отдельно от «это файл/пайп»).
func stdinIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
