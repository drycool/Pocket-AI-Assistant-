package main

import (
	"strings"
	"testing"
)

// Пример реального вывода набора показаний: две планки памяти, SSD и HDD,
// один диск предсказывает отказ, у SSD износ 72 %, в журналах WHEA и ошибки
// ввода-вывода, батарея изношена на 85 %, ACPI-зона 92 °C.
const hwSampleBad = `host=GIGA
model=LENOVO 20QF
cpu=Intel(R) Core(TM) i5-8265U CPU @ 1.60GHz
cpu_load=37
mem_total_mb=8072
mem_modules=2
mem_layout=4+4G
mem_speed=2400MHz
disk_count=2
disk=Samsung SSD 860|SSD|Healthy|OK|465G
disk=Crucial BX500|SSD|Warning|Warning|447G
disk_counter=0|72|61|18422|3|1
smart=Samsung SSD 860|OK
smart=Crucial BX500|Pred Fail
thermal=Thermal Zone 0=92.4
battery_count=1
battery_charge=88%
battery_state=2
battery_wear=85
whea_events=4
whea_last=18@2026-12-01
io_events=12
io_errors=3
pnp_errors=2
pnp_names=Сетевой адаптер;Bluetooth
minidumps=1`

func TestHardwareFindingsBad(t *testing.T) {
	rep := parseHardware(hwSampleBad)
	if got, want := len(rep.kv["disk"]), 2; got != want {
		t.Fatalf("дисков разобрано %d, ожидалось %d", got, want)
	}
	if first(rep.kv["host"]) != "GIGA" {
		t.Fatalf("host не разобран: %q", first(rep.kv["host"]))
	}
	if got := len(rep.findings); got < 6 {
		t.Fatalf("замечаний %d — ожидалось не меньше 6:\n%s", got, dumpFindings(rep.findings))
	}
	want := []string{
		"накопитель Crucial BX500",       // Warning
		"износ накопителя",               // wear 72
		"некорректируемых ошибок чтения", // readunc 3
		"SMART: Crucial BX500",           // Pred Fail
		"температура Thermal Zone 0",     // 92.4 °C
		"аппаратных ошибок (WHEA)",       // whea 4
		"ошибок ввода-вывода",            // io 3
		"устройств с ошибкой драйвера",   // pnp 2
		"батарея изношена",               // 85 %
		"дампов синих экранов",           // minidumps 1
	}
	for _, w := range want {
		if !strings.Contains(dumpFindings(rep.findings), w) {
			t.Errorf("нет замечания %q в:\n%s", w, dumpFindings(rep.findings))
		}
	}
	if got := lvlOf(rep.findings, "SMART: Crucial BX500"); got != "важно" {
		t.Errorf("SMART Pred Fail должен быть «важно», получено %q", got)
	}
	if got := lvlOf(rep.findings, "износ накопителя"); got != "средне" {
		t.Errorf("износ 72 %% должен быть «средне», получено %q", got)
	}
}

func TestHardwareFindingsClean(t *testing.T) {
	clean := `host=PC
model=Dell
cpu=Intel
mem_total_mb=16384
disk_count=1
disk=NVMe KINGSTON|SSD|Healthy|OK|477G
disk_counter=0|4|38|1200|0|0
smart=NVMe KINGSTON|OK
thermal=
battery_count=0
whea_events=0
io_events=0
io_errors=0
pnp_errors=0
minidumps=0`
	out := compactHardware(clean, 0)
	if !strings.Contains(out, "ЗАМЕЧАНИЙ ПО ЖЕЛЕЗУ НЕТ") {
		t.Fatalf("чистая машина должна давать «замечаний нет»:\n%s", out)
	}
	if !strings.Contains(out, "host=PC") || !strings.Contains(out, "disk=NVMe KINGSTON") {
		t.Fatalf("в отчёте нет фактов:\n%s", out)
	}
}

func TestHardwareNoFields(t *testing.T) {
	out := compactHardware("Access is denied.\r\nAt line:1 char:1\r\n", 5)
	if !strings.Contains(out, "нет разобранных полей (код 5)") {
		t.Fatalf("должно быть честное «полей нет», а не пустой отчёт:\n%s", out)
	}
	if !strings.Contains(out, "Access is denied") {
		t.Fatalf("сырой вывод должен сохраняться:\n%s", out)
	}
}

func TestHardwareAtoiSafe(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"72", 72, true},
		{"85%", 85, true},
		{"", 0, false},
		{"null", 0, false},
		{"-", 0, false},
	}
	for _, c := range cases {
		got, ok := atoiSafe(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("atoiSafe(%q) = %d,%v; ожидалось %d,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestHardwareOldWindowsNoCounters(t *testing.T) {
	// Старая Windows/виртуалка: ReliabilityCounter нет — это не проблема,
	// но и молчать нельзя: в отчёте должно быть видно, что данных не было.
	raw := `host=VM
disk_count=1
disk=Virtual Disk|Unspecified|Healthy|OK|60G
smart=Virtual Disk|OK
whea_events=0
io_errors=0
pnp_errors=0
minidumps=0`
	rep := parseHardware(raw)
	if got := lvlOf(rep.findings, "износ и температура"); got != "справочно" {
		t.Fatalf("отсутствие счётчиков должно быть справочно, получено %q:\n%s",
			got, dumpFindings(rep.findings))
	}
}

func dumpFindings(fs []hwFinding) string {
	var b strings.Builder
	for _, f := range fs {
		b.WriteString("[" + f.level + "] " + f.text + "\n")
	}
	return b.String()
}

func lvlOf(fs []hwFinding, substr string) string {
	for _, f := range fs {
		if strings.Contains(f.text, substr) {
			return f.level
		}
	}
	return ""
}
