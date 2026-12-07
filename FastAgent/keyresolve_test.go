// keyresolve_test.go — этап 12: приоритет ключа и отсутствие утечки.
//
// Тесты фиксируют два обещания полевого режима:
//  1) env перебивает конфиг (и FA_API_KEY приоритетнее FASTAGENT_API_KEY);
//  2) ключ, введённый в консоли, не появляется ни в журнале действий, ни в
//     сессионном JSON — проверка подстрокой по настоящим файлам.

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testConfig() Config {
	return Config{Providers: []Provider{
		{
			Name:    "DeepSeek-Cloud",
			Type:    "openai",
			BaseURL: "https://api.deepseek.com/v1",
			APIKey:  "sk-изконфигаизконфига",
			Model:   "deepseek-flash",
		},
	}}
}

func TestEnvKeyOverridesConfig(t *testing.T) {
	cfg := testConfig()
	want := "sk-изокружения1234567890"
	src, err := resolveAPIKey(&cfg, func(k string) string {
		if k == envAPIKey {
			return want
		}
		return ""
	}, nil)
	if err != nil {
		t.Fatalf("resolveAPIKey: %v", err)
	}
	if src != envAPIKey {
		t.Fatalf("источник %q, ожидали %q", src, envAPIKey)
	}
	if got := cfg.Providers[0].APIKey; got != want {
		t.Fatalf("ключ %q, ожидали ключ из env", got)
	}
}

func TestEnvKeyPriorityFAOverAlt(t *testing.T) {
	cfg := testConfig()
	src, err := resolveAPIKey(&cfg, func(k string) string {
		switch k {
		case envAPIKey:
			return "sk-первыйприоритет0001"
		case envAPIKeyAlt:
			return "sk-второйприоритет0002"
		}
		return ""
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if src != envAPIKey {
		t.Fatalf("источник %q, ожидали %q", src, envAPIKey)
	}
}

// Внешний ключ уходит облачному провайдеру, а не локальной Ollama: иначе
// секрет попал бы в запрос к 192.168.11.111, где он не нужен.
func TestEnvKeyGoesToCloudNotLocal(t *testing.T) {
	cfg := Config{Providers: []Provider{
		{Name: "Local-Ollama", BaseURL: "http://192.168.11.111:11434/v1", APIKey: "ollama"},
		{Name: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", APIKey: ""},
	}}
	want := "sk-толькодляоблака12345"
	if _, err := resolveAPIKey(&cfg, func(k string) string {
		if k == envAPIKey {
			return want
		}
		return ""
	}, nil); err != nil {
		t.Fatal(err)
	}
	if cfg.Providers[0].APIKey != "ollama" {
		t.Fatalf("локальный провайдер получил чужой ключ: %q", cfg.Providers[0].APIKey)
	}
	if cfg.Providers[1].APIKey != want {
		t.Fatalf("облачный провайдер без ключа: %q", cfg.Providers[1].APIKey)
	}
}

func TestAskKeyPromptsEvenWithConfigKey(t *testing.T) {
	cfg := testConfig()
	cfg.AskKey = true
	want := "sk-сеансовыйключ1234567"
	src, err := resolveAPIKey(&cfg, func(string) string { return "" }, func() (string, error) {
		return want, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if src != keySourcePrompt {
		t.Fatalf("источник %q, ожидали %q", src, keySourcePrompt)
	}
	if cfg.Providers[0].APIKey != want {
		t.Fatalf("ключ %q, ожидали введённый", cfg.Providers[0].APIKey)
	}
}

func TestEmptyPromptKeepsConfigKey(t *testing.T) {
	cfg := testConfig()
	cfg.AskKey = true
	before := cfg.Providers[0].APIKey
	src, err := resolveAPIKey(&cfg, func(string) string { return "" }, func() (string, error) {
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if src != keySourceConfig {
		t.Fatalf("источник %q, ожидали config", src)
	}
	if cfg.Providers[0].APIKey != before {
		t.Fatal("пустой ввод не должен затирать ключ из конфига")
	}
}

// Главный тест требования ROADMAP: введённый в консоли ключ не попадает
// ни в журнал действий, ни в сессионный JSON.
func TestInteractiveKeyNotInJournalOrSession(t *testing.T) {
	dir := t.TempDir()
	oldLog, oldSessions := actionsLog, sessionsDir
	defer func() {
		actionsLog, sessionsDir = oldLog, oldSessions
	}()
	actionsLog = filepath.Join(dir, "actions.log")
	sessionsDir = dir

	key := "sk-СЕАНСОВЫЙключ1234567890abcdef"
	cfg := testConfig()
	cfg.Providers[0].APIKey = ""
	src, err := resolveAPIKey(&cfg, func(string) string { return "" }, func() (string, error) {
		return key, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if src != keySourcePrompt {
		t.Fatalf("источник %q, ожидали prompt", src)
	}
	if cfg.Providers[0].APIKey != key {
		t.Fatal("введённый ключ не применён к провайдеру")
	}

	// Ровно то, что делает сеанс: журнал команды и сохранение истории.
	logAction(L1Read, "probe", VReadOnly, true, 0, "ok")
	sessionFile := filepath.Join(sessionsDir, "session-test.json")
	saveSession(sessionFile, "session-test", []Message{{Role: "user", Content: "привет"}})

	for _, f := range []string{actionsLog, sessionFile} {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("чтение %s: %v", f, err)
		}
		if strings.Contains(string(data), key) {
			t.Fatalf("ключ утёк в %s", filepath.Base(f))
		}
	}
}

// Образец конфига (sk-ВСТАВЬТЕ_КЛЮЧ) не считается ключом: именно на нём
// полевой комплект и должен спрашивать ключ.
func TestPlaceholderIsNotRealKey(t *testing.T) {
	if isRealKey("sk-ВСТАВЬТЕ_КЛЮЧ") {
		t.Fatal("образец конфига принят за настоящий ключ")
	}
	if !isRealKey("sk-0123456789abcdef0123456789abcdef") {
		t.Fatal("настоящий ключ не распознан")
	}
}
