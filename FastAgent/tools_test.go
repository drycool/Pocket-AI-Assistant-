package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// --- glob ---

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		rel, pattern string
		want         bool
	}{
		{"a.log", "*.log", true},
		{"a.txt", "*.log", false},
		{"sub/a.log", "*.log", false},
		{"sub/a.log", "**/*.log", true},
		{"a.log", "**/*.log", true},
		{"deep/x/y/a.log", "**/*.log", true},
		{"Data/config.json", "Data/*.json", true},
		{"Other/config.json", "Data/*.json", false},
		{"a/b/c.txt", "a/**/c.txt", true},
		{"a/c.txt", "a/**/c.txt", true},
		{"README.md", "**/*.log", false},
	}
	for _, c := range cases {
		if got := globMatch(c.rel, c.pattern); got != c.want {
			t.Errorf("globMatch(%q, %q) = %v, ожидалось %v", c.rel, c.pattern, got, c.want)
		}
	}
}

// --- read_file ---

func TestReadFileOffsetLimit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(p, []byte("line1\nline2\nline3\nline4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := toolReadFile(map[string]any{"path": p, "offset": 2, "limit": 2})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "2: line2") || !strings.Contains(out, "3: line3") {
		t.Fatalf("нет нужных строк: %q", out)
	}
	if strings.Contains(out, "1: line1") || strings.Contains(out, "4: line4") {
		t.Fatalf("offset/limit не сработали: %q", out)
	}
}

func TestReadFileBinaryRefused(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bin.dat")
	if err := os.WriteFile(p, []byte{'a', 0, 'b'}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := toolReadFile(map[string]any{"path": p}); err == nil {
		t.Fatal("бинарный файл должен быть отвергнут")
	}
}

func TestReadFileSecretRefused(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(p, []byte("PRIVATE KEY"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := toolReadFile(map[string]any{"path": p}); err == nil {
		t.Fatal("секретный файл должен быть отвергнут")
	}
}

func TestReadFileMissing(t *testing.T) {
	if _, err := toolReadFile(map[string]any{"path": filepath.Join(t.TempDir(), "nope.txt")}); err == nil {
		t.Fatal("отсутствующий файл должен давать ошибку")
	}
}

// --- grep / glob ---

func TestGrepSearchFindsAndFilters(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.log"), []byte("ERROR one\nINFO ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "b.log"), []byte("ERROR two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "c.txt"), []byte("ERROR three\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := toolGrepSearch(map[string]any{"pattern": "ERROR", "path": dir, "glob": "*.log"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "ERROR") != 2 {
		t.Fatalf("ожидалось 2 совпадения, получено: %q", out)
	}
	if strings.Contains(out, "three") {
		t.Fatalf("glob не отфильтровал .txt: %q", out)
	}
	if _, err := toolGrepSearch(map[string]any{"pattern": "[", "path": dir}); err == nil {
		t.Fatal("невалидная регулярка должна давать ошибку")
	}
}

func TestGrepSearchNoHits(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644)
	out, err := toolGrepSearch(map[string]any{"pattern": "zzz", "path": dir})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "совпадений нет") {
		t.Fatalf("ожидалось честное «нет»: %q", out)
	}
}

func TestFileGlobSearch(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.log"), nil, 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "sub", "b.log"), nil, 0o644)
	_ = os.WriteFile(filepath.Join(dir, "c.txt"), nil, 0o644)

	out, err := toolFileGlobSearch(map[string]any{"pattern": "**/*.log", "path": dir})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.log") || !strings.Contains(out, "sub/b.log") {
		t.Fatalf("не хватает найденных файлов: %q", out)
	}
	if strings.Contains(out, "c.txt") {
		t.Fatalf("txt не должен попадать: %q", out)
	}
}

// --- write_file ---

func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "out.txt")
	out, err := toolWriteFile(map[string]any{"path": p, "content": "hello\n"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "записано") {
		t.Fatalf("ответ: %q", out)
	}
	raw, _ := os.ReadFile(p)
	if string(raw) != "hello\n" {
		t.Fatalf("содержимое: %q", raw)
	}
	if _, err := os.Stat(p + ".tmp-fastagent"); !os.IsNotExist(err) {
		t.Fatal("временный файл не должен оставаться")
	}
}

func TestWriteFileMissingDir(t *testing.T) {
	p := filepath.Join(t.TempDir(), "no-such-dir", "x.txt")
	if _, err := toolWriteFile(map[string]any{"path": p, "content": "x"}); err == nil {
		t.Fatal("запись в несуществующий каталог должна быть отвергнута")
	}
}

func TestProtectedWritePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		if !isProtectedWritePath(`C:\Windows\System32\x.dll`) {
			t.Fatal("C:\\Windows должен быть защищён")
		}
		return
	}
	for _, p := range []string{"/etc/passwd", "/usr/bin/x", "/boot/vmlinuz", "/"} {
		if !isProtectedWritePath(p) {
			t.Errorf("%s должен быть защищён", p)
		}
	}
	for _, p := range []string{"/tmp/x", "/home/u/x", "/var/log/x"} {
		if isProtectedWritePath(p) {
			t.Errorf("%s не должен быть защищён", p)
		}
	}
}

func TestFullAccessLiftsSystemWriteProtection(t *testing.T) {
	sysPath := "/etc/passwd"
	rootPath := "/"
	if runtime.GOOS == "windows" {
		sysPath = `C:\Windows\System32\x.dll`
		rootPath = `C:\`
	}
	if !isProtectedWritePath(sysPath) {
		t.Fatalf("%s должен быть защищён по умолчанию", sysPath)
	}
	fullAccessEnabled = true
	defer func() { fullAccessEnabled = false }()
	if isProtectedWritePath(sysPath) {
		t.Fatalf("full_access должен снимать защиту %s", sysPath)
	}
	if !isProtectedWritePath(rootPath) {
		t.Fatal("корень диска остаётся закрытым и при full_access")
	}
}

// --- конверт и политика ---

func TestParseToolEnvelope(t *testing.T) {
	text := "Пояснение модели.\n```tool\n{\"name\":\"read_file\",\"arguments\":{\"path\":\"C:\\\\Windows\\\\win.ini\"}}\n```"
	call, ok := parseToolEnvelope(text)
	if !ok {
		t.Fatal("конверт не распознан")
	}
	if call.Function.Name != "read_file" || !strings.Contains(call.Function.Arguments, "win.ini") {
		t.Fatalf("вызов: %#v", call)
	}

	if _, ok := parseToolEnvelope("```json\n{\"name\":\"evil_tool\",\"arguments\":{}}\n```"); ok {
		t.Fatal("неизвестный инструмент не должен исполняться")
	}
	if _, ok := parseToolEnvelope("```json\n{\"обычный\":\"пример\"}\n```"); ok {
		t.Fatal("обычный JSON не должен считаться вызовом")
	}
}

func TestClassifyToolLevels(t *testing.T) {
	cases := []struct {
		name string
		lvl  int
		want Verdict
	}{
		{"read_file", 0, VForbidden},
		{"read_file", 1, VReadOnly},
		{"quick_probe", 1, VReadOnly},
		{"quick_probe", 0, VForbidden},
		{"hardware_health", 1, VReadOnly},
		{"hardware_health", 0, VForbidden},
		{"grep_search", 1, VReadOnly},
		{"write_file", 0, VForbidden},
		{"write_file", 1, VNotAllowed},
		{"write_file", 2, VNeedsYes},
		{"write_file", 3, VNeedsYes},
		{"unknown", 3, VNotAllowed},
	}
	for _, c := range cases {
		if got := classifyTool(c.name, c.lvl); got != c.want {
			t.Errorf("classifyTool(%q, %d) = %v, ожидалось %v", c.name, c.lvl, got, c.want)
		}
	}
}

func TestToolDefsFilteredByLevel(t *testing.T) {
	if defs := toolDefsForLevel(0); len(defs) != 0 {
		t.Fatalf("на L0 инструментов быть не должно: %d", len(defs))
	}
	// Состав проверяем по именам, а не по числу: иначе каждый новый
	// read-инструмент ломает тест, и правка теста скрывает настоящую поломку.
	names := func(defs []ToolDef) map[string]bool {
		m := map[string]bool{}
		for _, d := range defs {
			m[d.Function.Name] = true
		}
		return m
	}
	l1 := names(toolDefsForLevel(1))
	for _, want := range []string{"read_file", "grep_search", "file_glob_search", "quick_probe", "hardware_health"} {
		if !l1[want] {
			t.Errorf("на L1 нет инструмента %q: %v", want, l1)
		}
	}
	if l1["write_file"] {
		t.Error("на L1 write_file показываться не должен")
	}
	l2 := names(toolDefsForLevel(2))
	if !l2["write_file"] {
		t.Errorf("на L2 нет write_file: %v", l2)
	}
}

func TestRunToolRefusesWriteAtL1(t *testing.T) {
	old := currentLevel
	defer func() { currentLevel = old }()
	currentLevel = L1Read
	res := runTool(ToolCall{Function: ToolFunction{
		Name: "write_file", Arguments: `{"path":"/tmp/x","content":"y"}`,
	}}, nil)
	if res.OK || !strings.Contains(res.Note, "уровня") {
		t.Fatalf("write_file на L1 должен быть отвергнут: %#v", res)
	}
}

// --- buildMessages: целостность tool-пары ---

func TestBuildMessagesKeepsToolPairs(t *testing.T) {
	cfg := defaultConfig()
	cfg.HistoryLimit = 3
	history := []Message{
		{Role: "user", Content: "q"},
		{Role: "assistant", Content: "", ToolCalls: []ToolCall{{ID: "c1"}}},
		{Role: "tool", Content: "result", ToolCallID: "c1"},
		{Role: "assistant", Content: "answer"},
	}
	msgs := buildMessages(cfg, history)
	if len(msgs) > 1 && msgs[1].Role == "tool" {
		t.Fatalf("обрезка оставила role=tool без вызова: %#v", msgs)
	}
}

// --- chatStream: нативные tool_calls ---

func toolCallResponse(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"","tool_calls":[`+
		`{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"x\"}"}}]},`+
		`"finish_reason":"tool_calls"}]}`)
}

func TestChatStreamNonStreamToolCalls(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		toolCallResponse(w)
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.Stream = false
	p := Provider{Name: "stub", BaseURL: up.URL, APIKey: "k", Model: "m"}
	text, calls, _, err := chatStream(p, []Message{{Role: "user", Content: "hi"}}, cfg,
		[]ToolDef{{Type: "function"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if text != "" {
		t.Fatalf("текст должен быть пуст: %q", text)
	}
	if len(calls) != 1 || calls[0].Function.Name != "read_file" || calls[0].ID != "c1" {
		t.Fatalf("вызовы: %#v", calls)
	}
}

func TestChatStreamSSEToolCalls(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, piece := range []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"x\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		} {
			_, _ = io.WriteString(w, "data: "+piece+"\n\n")
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer up.Close()
	cfg := defaultConfig() // Stream = true
	p := Provider{Name: "stub", BaseURL: up.URL, APIKey: "k", Model: "m"}
	_, calls, _, err := chatStream(p, []Message{{Role: "user", Content: "hi"}}, cfg,
		[]ToolDef{{Type: "function"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("ожидался 1 вызов: %#v", calls)
	}
	if calls[0].Function.Arguments != `{"path":"x"}` {
		t.Fatalf("аргументы собраны неверно: %q", calls[0].Function.Arguments)
	}
}

var _ = json.Valid // json нужен в тестах выше через импорт пакета

// --- fallback без tools API ---

func TestSendMessageRetriesWithoutTools(t *testing.T) {
	var sawTools bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), `"tools"`) {
			sawTools = true
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"this model does not support tools"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer up.Close()
	cfg := defaultConfig()
	cfg.Stream = false
	cfg.Providers = []Provider{{Name: "stub", BaseURL: up.URL, APIKey: "k", Model: "m"}}
	text, calls, _, _, err := sendMessage(cfg, []Message{{Role: "user", Content: "hi"}},
		[]ToolDef{{Type: "function"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !sawTools {
		t.Fatal("первый запрос должен был уйти с tools")
	}
	if text != "ok" || len(calls) != 0 {
		t.Fatalf("ответ: %q, вызовы: %#v", text, calls)
	}
}

// --- runAgentTurn: полный цикл ---

func TestRunAgentTurnExecutesTool(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(p, []byte("содержимое-маркер\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{"path": p})

	step := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step++
		if step == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"","tool_calls":[`+
				`{"id":"c1","type":"function","function":{"name":"read_file","arguments":`+jsonString(string(args))+`}}]},`+
				`"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"готово"},"finish_reason":"stop"}]}`)
	}))
	defer up.Close()

	old := currentLevel
	currentLevel = L1Read
	defer func() { currentLevel = old }()

	cfg := defaultConfig()
	cfg.Stream = false
	cfg.Providers = []Provider{{Name: "stub", BaseURL: up.URL, APIKey: "k", Model: "m"}}

	history := []Message{{Role: "user", Content: "прочитай note.txt"}}
	history, answer, _, _, err := runAgentTurn(cfg, history, turnOptions{maxSteps: 3})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "готово" {
		t.Fatalf("финальный ответ: %q", answer)
	}
	foundTool := false
	for _, m := range history {
		if m.Role == "tool" && strings.Contains(m.Content, "содержимое-маркер") {
			foundTool = true
		}
	}
	if !foundTool {
		t.Fatalf("в истории нет результата read_file: %#v", history)
	}
}

// jsonString — строка как JSON-значение (для вложения в ответ сервера).
func jsonString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// Сценарий L1-tools полевого теста: «найди в файле win.ini строки со словом
// Device». До правки grep_search отвечал «path должен быть каталогом», то есть
// инструмент отказывался от прямого вопроса (прогон 08.12.2026).
func TestGrepSearchПоОдномуФайлу(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "win.ini")
	if err := os.WriteFile(p, []byte("; for 16-bit app support\n[fonts]\nDevice=HP\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := toolGrepSearch(map[string]any{"pattern": "Device", "path": p})
	if err != nil {
		t.Fatalf("поиск по файлу отвергнут: %v", err)
	}
	if !strings.Contains(out, "Device=HP") {
		t.Fatalf("совпадение не найдено: %q", out)
	}
	if !strings.HasPrefix(out, "win.ini:3:") {
		t.Fatalf("в ответе ждали имя файла и строку, получили: %q", out)
	}
}

// Маска с путём: "C:\Windows\*.ini" и "/etc/*.conf". Раньше путь из pattern
// терялся, поиск шёл от рабочего каталога — и «файлов не найдено» было ложью.
func TestFileGlobSearchПутьВМакске(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.conf"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := toolFileGlobSearch(map[string]any{"pattern": filepath.ToSlash(dir) + "/*.conf"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.conf") {
		t.Fatalf("файл не найден: %q", out)
	}
	if strings.Contains(out, "b.txt") {
		t.Fatalf("маска не отфильтровала .txt: %q", out)
	}

	if _, mask := splitAbsGlobPattern("**/*.ini"); mask != "**/*.ini" {
		t.Fatalf("маску без пути трогать нельзя: %q", mask)
	}
}

// Хук исполнения: удалённый чат подменяет не модель и не историю, а только
// место, где вызов инструмента выполняется. Здесь проверяем ровно это:
// локальный файл не читается, результат приходит из переданной функции.
func TestRunAgentTurnUsesExecHook(t *testing.T) {
	step := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step++
		if step == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"","tool_calls":[`+
				`{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"/no/such/file\"}"}}]},`+
				`"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"готово"},"finish_reason":"stop"}]}`)
	}))
	defer up.Close()

	old := currentLevel
	currentLevel = L1Read
	defer func() { currentLevel = old }()

	cfg := defaultConfig()
	cfg.Stream = false
	cfg.Providers = []Provider{{Name: "stub", BaseURL: up.URL, APIKey: "k", Model: "m"}}

	hookCalls := 0
	hook := func(call ToolCall) toolResult {
		hookCalls++
		if call.Function.Name != "read_file" {
			t.Fatalf("хук получил %q", call.Function.Name)
		}
		return toolResult{ID: call.ID, Name: call.Function.Name, OK: true, Out: "гостевой-маркер"}
	}
	history := []Message{{Role: "user", Content: "прочитай"}}
	history, _, _, _, err := runAgentTurn(cfg, history, turnOptions{maxSteps: 2, exec: hook, tools: remoteChatTools()})
	if err != nil {
		t.Fatal(err)
	}
	if hookCalls != 1 {
		t.Fatalf("хук вызван %d раз, ждали 1", hookCalls)
	}
	found := false
	for _, m := range history {
		if m.Role == "tool" && strings.Contains(m.Content, "гостевой-маркер") {
			found = true
		}
	}
	if !found {
		t.Fatalf("результат хука не попал в историю: %#v", history)
	}
}
