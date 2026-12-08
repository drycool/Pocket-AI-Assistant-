package main

// Регрессия полевого прогона 08.12.2026 (гостевой ПК, летучая раскладка
// флешки): fastagent.exe лежит в E:\admin-stick\ рядом с Data\, а код искал
// корень как Dir(Dir(exe)) = E:\ и читал конфиг из E:\Data\config.fast.json.
// Конфига там нет -> агент стартовал без провайдеров, весь полевой тест упал
// на «[ERROR] В конфиге нет провайдеров», хотя doctor показывал 11 OK.

import (
	"os"
	"path/filepath"
	"testing"
)

// kit — временный комплект: <dir>/Data/config.fast.json
func kit(t *testing.T, dir string) string {
	t.Helper()
	data := filepath.Join(dir, "Data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "config.fast.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestKitRootFlatLayout(t *testing.T) {
	// Плоская раскладка флешки: exe рядом с Data\.
	kitDir := kit(t, filepath.Join(t.TempDir(), "admin-stick"))
	if got := kitRootFrom(kitDir, ""); got != kitDir {
		t.Fatalf("плоская раскладка: корень %q, ожидался %q (это дефект 08.12.2026: "+
			"Dir(Dir(exe)) уводил на диск выше)", got, kitDir)
	}
}

func TestKitRootRepoLayout(t *testing.T) {
	// Раскладка репозитория: exe в <root>\FastAgent\.
	root := kit(t, filepath.Join(t.TempDir(), "admin-stick"))
	exeDir := filepath.Join(root, "FastAgent")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := kitRootFrom(exeDir, ""); got != root {
		t.Fatalf("репозиторий: корень %q, ожидался %q", got, root)
	}
}

func TestKitRootFromWorkingDir(t *testing.T) {
	// Ярлык/консоль: exe в стороне, рабочий каталог — корень комплекта.
	root := kit(t, filepath.Join(t.TempDir(), "admin-stick"))
	exeDir := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := kitRootFrom(exeDir, root); got != root {
		t.Fatalf("рабочий каталог: корень %q, ожидался %q", got, root)
	}
}

// Без признаков комплекта возвращается "": caller подставляет каталог exe.
func TestKitRootNone(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := kitRootFrom(empty, ""); got != "" {
		t.Fatalf("без признаков комплекта: %q, ожидалось пусто", got)
	}
}

// Пустой каталог Data, который агент создаёт себе сам, НЕ должен считаться
// признаком корня: иначе первый неудачный запуск навсегда закрепляет неверный
// корень (так E:\Data и появился на флешке).
func TestKitRootIgnoresSelfCreatedData(t *testing.T) {
	root := filepath.Join(t.TempDir(), "disk-root")
	for _, d := range []string{"Data/logs", "Data/reports", "Data/sessions-fast"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got := kitRootFrom(root, ""); got != "" {
		t.Fatalf("пустой Data принят за комплект: %q", got)
	}
}
