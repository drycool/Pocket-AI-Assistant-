// hardware.go — здоровье ЖЕЛЕЗА, отдельно от состояния операционной системы.
//
// Зачем отдельно от сценариев и quick. Сценарии стандартной диагностики
// проверяют ОС: место на дисках, журналы, службы, автозагрузку, Defender. Это
// важно, но на вопрос «накопитель умирает?», из-за которого машина и тормозит,
// они не отвечают вовсе: SMART-статус, износ NAND, температура накопителя,
// некорректируемые ошибки чтения и аппаратные ошибки WHEA (память, CPU, PCIe)
// остаются в стороне. Без этой части «диагностика железа» — это чтение журналов.
//
// Формат вывода — key=value, как в quick: одну строку читает и модель, и
// оператор, и grep. Сырой вывод PowerShell не выкидывается: если полей не
// нашлось, он уходит в hw_raw, чтобы «пусто» не путать с «не удалось запустить».
package main

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// hardwareTimeout — Get-WinEvent по System за 14 дней на живой машине
	// занимает секунды; потолок нужен, чтобы зависший WMI не держал сессию.
	hardwareTimeout = 120 * time.Second
	// hardwareRawMax — сколько сырого вывода показать, если полей не нашлось.
	hardwareRawMax = 800
)

// hardwareCommand — ОДИН проход: каждый запуск powershell.exe на чужом ноутбуке
// стоит около секунды, поэтому все показания снимаются одним скриптом.
func hardwareCommand() string {
	if runtime.GOOS == "windows" {
		return hardwareWindows
	}
	return hardwareLinux
}

// hardwareWindows — показания железа. Только чтение: Get-*, wmic get.
// $ErrorActionPreference глушит «этого класса здесь нет» (виртуальные машины,
// старые редакции) — одна недоступная строка не должна убивать остальные.
const hardwareWindows = `$ErrorActionPreference='SilentlyContinue'
"host=$env:COMPUTERNAME"
$cs = Get-CimInstance Win32_ComputerSystem
"model=$($cs.Manufacturer) $($cs.Model)"
$cpu = Get-CimInstance Win32_Processor | Select-Object -First 1
"cpu=$($cpu.Name)"
"cpu_load=$($cpu.LoadPercentage)"
$os = Get-CimInstance Win32_OperatingSystem
"mem_total_mb=$([math]::Round($os.TotalVisibleMemorySize/1024))"
$mem = @(Get-CimInstance Win32_PhysicalMemory)
"mem_modules=$($mem.Count)"
"mem_layout=$((@($mem | ForEach-Object { [math]::Round($_.Capacity/1GB) }) -join '+') + 'G')"
"mem_speed=$((@($mem | ForEach-Object { $_.ConfiguredClockSpeed } | Sort-Object -Unique) -join ',') + 'MHz')"
$disks = @(Get-PhysicalDisk)
"disk_count=$($disks.Count)"
foreach ($d in $disks) { "disk=$($d.FriendlyName)|$($d.MediaType)|$($d.HealthStatus)|$($d.OperationalStatus)|$([math]::Round($d.Size/1GB))G" }
foreach ($r in @($disks | Get-StorageReliabilityCounter)) { "disk_counter=$($r.DeviceId)|$($r.Wear)|$($r.Temperature)|$($r.PowerOnHours)|$($r.ReadErrorsUncorrected)|$($r.WriteErrorsUncorrected)" }
foreach ($dd in Get-CimInstance Win32_DiskDrive) { "smart=$($dd.Model)|$($dd.Status)" }
$tz = @(Get-CimInstance -Namespace root/wmi -ClassName MSAcpi_ThermalZoneTemperature)
"thermal=$((@($tz | ForEach-Object { "$($_.InstanceName)=$([math]::Round(($_.CurrentTemperature/10)-273.15,1))" }) -join ';'))"
$bat = @(Get-CimInstance Win32_Battery)
"battery_count=$($bat.Count)"
if ($bat.Count -gt 0) {
  "battery_charge=$((@($bat | ForEach-Object { $_.EstimatedChargeRemaining }) -join ','))%"
  "battery_state=$((@($bat | ForEach-Object { $_.BatteryStatus }) -join ','))"
}
$bd = (Get-CimInstance -Namespace root/wmi -ClassName BatteryStaticData | Select-Object -First 1).DesignedCapacity
$bf = (Get-CimInstance -Namespace root/wmi -ClassName BatteryFullChargedCapacity | Select-Object -First 1).FullChargedCapacity
if ($bd -and $bf) { "battery_wear=$([math]::Round(100 - 100*$bf/$bd))" }
$whea = @(Get-WinEvent -FilterHashtable @{LogName='System';ProviderName='Microsoft-Windows-WHEA-Logger';StartTime=(Get-Date).AddDays(-14)} -MaxEvents 50)
"whea_events=$($whea.Count)"
if ($whea.Count -gt 0) { "whea_last=$($whea[0].Id)@$($whea[0].TimeCreated.ToString('yyyy-MM-dd'))" }
$io = @(Get-WinEvent -FilterHashtable @{LogName='System';ProviderName='disk';StartTime=(Get-Date).AddDays(-14)} -MaxEvents 200)
$ioBad = @($io | Where-Object { @(7,11,51,55,98,129,153) -contains $_.Id })
"io_events=$($io.Count)"
"io_errors=$($ioBad.Count)"
$pnp = @(Get-PnpDevice -Status Error)
"pnp_errors=$($pnp.Count)"
if ($pnp.Count -gt 0) { "pnp_names=$((@($pnp | Select-Object -First 3 | ForEach-Object { $_.FriendlyName }) -join ';'))" }
"minidumps=$(@(Get-ChildItem "$env:SystemRoot\Minidump" -Filter *.dmp).Count)"`

// hardwareLinux — тот же смысл для Linux-гостя (оффлайн-путь с флешки).
// SMART-атрибуты читаются smartctl, если он вообще есть: ставить его на чужую
// машину мы не имеем права, а честно сказать «нет smartctl» лучше, чем молчать.
const hardwareLinux = `export LC_ALL=C
echo "host=$(hostname 2>/dev/null)"
echo "os=$(uname -sr)"
c=$(awk -F': ' '/^model name/{print $2; exit}' /proc/cpuinfo)
[ -n "$c" ] || c=$(awk -F': ' '/^Hardware/{print $2; exit}' /proc/cpuinfo)
[ -n "$c" ] || c=$(awk -F': ' '/^Model/{print $2; exit}' /proc/cpuinfo)
echo "cpu=$c"
echo "load_1m=$(awk '{print $1}' /proc/loadavg)"
echo "mem_total_mb=$(awk '/MemTotal/{printf "%d", $2/1024}' /proc/meminfo)"
echo "disks=$(lsblk -dn -o NAME,SIZE,TYPE 2>/dev/null | grep -vE 'zram|loop' | tr '\n' ';')"
max=0
for z in /sys/class/thermal/thermal_zone*/temp; do
  [ -r "$z" ] || continue
  t=$(cat "$z" 2>/dev/null)
  [ -n "$t" ] && [ "$t" -gt "$max" ] 2>/dev/null && max=$t
done
[ "$max" -gt 0 ] 2>/dev/null && echo "thermal_max_c=$((max/1000))"
for b in /sys/class/power_supply/BAT*; do
  [ -d "$b" ] || continue
  f=$(cat "$b/energy_full" 2>/dev/null || cat "$b/charge_full" 2>/dev/null)
  d=$(cat "$b/energy_full_design" 2>/dev/null || cat "$b/charge_full_design" 2>/dev/null)
  if [ -n "$f" ] && [ -n "$d" ] && [ "$d" -gt 0 ] 2>/dev/null; then
    echo "battery_wear=$(( 100 - 100*f/d ))"
  fi
done
if command -v smartctl >/dev/null 2>&1; then
  echo "smart_tool=yes"
  for d in /dev/sd[a-z] /dev/nvme[0-9]n[0-9] /dev/mmcblk[0-9]; do
    [ -r "$d" ] || continue
    st=$(smartctl -H "$d" 2>/dev/null | awk -F': ' '/overall-health self-assessment test result|SMART overall-health/{print $2; exit}')
    [ -n "$st" ] && echo "smart=$(basename "$d")|$st"
  done
else
  echo "smart_tool=no"
fi`

// hwFinding — одно замечание по железу.
type hwFinding struct {
	level string // «важно», «средне», «справочно»
	text  string
}

// hwReport — разобранный результат: факты в исходном порядке и замечания.
type hwReport struct {
	facts    []string // строки key=value
	kv       map[string][]string
	findings []hwFinding
}

// runHardwareProbe — снять показания железа. Возвращает готовый текст для
// модели, код возврата команды и ошибку запуска.
func runHardwareProbe() (string, int, error) {
	out, rc, err := runCommand(hardwareCommand(), hardwareTimeout)
	if err != nil {
		return "", rc, err
	}
	return compactHardware(out, rc), rc, nil
}

// compactHardware превращает сырой вывод в отчёт: факты, замечания, итог.
// Отдельная функция, чтобы проверять его тестами без Windows.
func compactHardware(raw string, rc int) string {
	rep := parseHardware(raw)
	var b strings.Builder

	b.WriteString("=== ЖЕЛЕЗО (только чтение) ===\n")
	if len(rep.facts) == 0 {
		fmt.Fprintf(&b, "нет разобранных полей (код %d)\n", rc)
		if s := strings.TrimSpace(raw); s != "" {
			fmt.Fprintf(&b, "сырой вывод:\n%s\n", truncate(s, hardwareRawMax))
		} else {
			b.WriteString("вывод пуст — WMI не ответил\n")
		}
		return b.String()
	}
	for _, line := range rep.facts {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString("---\n")
	if len(rep.findings) == 0 {
		b.WriteString("ЗАМЕЧАНИЙ ПО ЖЕЛЕЗУ НЕТ\n")
		return b.String()
	}
	fmt.Fprintf(&b, "ЗАМЕЧАНИЯ (%d):\n", len(rep.findings))
	for _, f := range rep.findings {
		fmt.Fprintf(&b, "  [%s] %s\n", f.level, f.text)
	}
	hasImportant := false
	for _, f := range rep.findings {
		if f.level == "важно" {
			hasImportant = true
		}
	}
	if hasImportant {
		b.WriteString("ИТОГ: начните с «важно» — это ровно то, из-за чего машина может терять данные или выключаться.\n")
	} else {
		b.WriteString("ИТОГ: критичного нет; замечания выше — к сведению.\n")
	}
	return b.String()
}

// parseHardware — разбор key=value и вывод замечаний. Чистая функция: на вход
// строки, на выход факты и замечания — так её и проверяют тесты.
func parseHardware(raw string) hwReport {
	rep := hwReport{kv: map[string][]string{}}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		m := reQuickField.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		key, val := m[1], strings.TrimSpace(m[2])
		rep.facts = append(rep.facts, key+"="+val)
		rep.kv[key] = append(rep.kv[key], val)
	}
	rep.findings = hardwareFindings(rep.kv)
	return rep
}

// hardwareFindings — правила «что считать плохим железом». Порогов немного и
// они намеренно мягкие: задача не напугать клиента, а не пропустить отказ.
func hardwareFindings(kv map[string][]string) []hwFinding {
	var out []hwFinding
	add := func(level, text string) { out = append(out, hwFinding{level, text}) }

	// 1. HealthStatus накопителей (Get-PhysicalDisk): Healthy — норма,
	// остальное (Warning, Unhealthy, Unknown) — повод смотреть SMART.
	for _, v := range kv["disk"] {
		p := strings.Split(v, "|")
		if len(p) < 4 {
			continue
		}
		name, health, op := p[0], p[2], strings.ToLower(p[3])
		if health != "" && !strings.EqualFold(health, "Healthy") {
			add("важно", "накопитель "+name+": состояние "+health+" — диск может отказывать")
		} else if op != "" && !strings.HasPrefix(op, "ok") && !strings.HasPrefix(op, "healthy") {
			add("важно", "накопитель "+name+": рабочее состояние "+p[3]+" — проверить SMART и кабели")
		}
	}

	// 2. Reliability counters: износ NAND, температура, некорректируемые ошибки.
	for _, v := range kv["disk_counter"] {
		p := strings.Split(v, "|")
		if len(p) < 6 {
			continue
		}
		dev := p[0]
		if wear, ok := atoiSafe(p[1]); ok && wear >= 60 {
			lvl := "средне"
			if wear >= 80 {
				lvl = "важно"
			}
			add(lvl, "износ накопителя (device "+dev+"): "+strconv.Itoa(wear)+" % — осталось меньше половины ресурса")
		}
		if temp, ok := atoiSafe(p[2]); ok && temp >= 55 {
			add("средне", "температура накопителя (device "+dev+"): "+strconv.Itoa(temp)+" °C — проверить охлаждение")
		}
		if n, ok := atoiSafe(p[4]); ok && n > 0 {
			add("важно", "некорректируемых ошибок чтения (device "+dev+"): "+strconv.Itoa(n)+" — признак умирающего диска")
		}
		if n, ok := atoiSafe(p[5]); ok && n > 0 {
			add("важно", "некорректируемых ошибок записи (device "+dev+"): "+strconv.Itoa(n)+" — признак умирающего диска")
		}
	}

	// 3. SMART через Win32_DiskDrive.Status: Windows отдаёт «Pred Fail»,
	// когда сама прошивка диска предсказывает отказ. Это сигнал менять диск,
	// а не «почистить журналы».
	for _, v := range kv["smart"] {
		p := strings.SplitN(v, "|", 2)
		if len(p) < 2 {
			continue
		}
		model, st := p[0], strings.TrimSpace(p[1])
		if st == "" {
			continue
		}
		if !strings.EqualFold(st, "OK") {
			add("важно", "SMART: "+model+" сообщает «"+st+"» — диск предсказывает отказ")
		}
	}

	// 4. Температура ACPI (может отсутствовать на десктопах — это не ошибка).
	for _, v := range kv["thermal"] {
		for _, part := range strings.Split(v, ";") {
			i := strings.LastIndex(part, "=")
			if i <= 0 {
				continue
			}
			t, err := strconv.ParseFloat(strings.TrimSpace(part[i+1:]), 64)
			if err != nil {
				continue
			}
			if t >= 90 {
				add("важно", "температура "+strings.TrimSpace(part[:i])+": "+strconv.FormatFloat(t, 'f', 1, 64)+" °C — перегрев")
			} else if t >= 80 {
				add("средне", "температура "+strings.TrimSpace(part[:i])+": "+strconv.FormatFloat(t, 'f', 1, 64)+" °C — близко к пределу")
			}
		}
	}
	if t, ok := atoiSafe(first(kv["thermal_max_c"])); ok && t > 0 {
		if t >= 90 {
			add("важно", "температура: "+strconv.Itoa(t)+" °C — перегрев, проверить кулер и термопасту")
		} else if t >= 80 {
			add("средне", "температура: "+strconv.Itoa(t)+" °C — близко к пределу")
		}
	}

	// 5. Батарея: износ в процентах от заводской ёмкости.
	if wear, ok := atoiSafe(first(kv["battery_wear"])); ok && wear >= 60 {
		lvl := "средне"
		if wear >= 80 {
			lvl = "важно"
		}
		add(lvl, "батарея изношена на "+strconv.Itoa(wear)+" % — держит мало, замена по ресурсу")
	}

	// 6. Аппаратные ошибки. WHEA — это CPU/память/PCIe, а не софт; ошибки
	// ввода-вывода и дампы BSOD — отдельные признаки.
	if n, ok := atoiSafe(first(kv["whea_events"])); ok && n > 0 {
		last := first(kv["whea_last"])
		txt := "аппаратных ошибок (WHEA) за 14 дней: " + strconv.Itoa(n)
		if last != "" {
			txt += ", последняя " + last
		}
		add("средне", txt+" — смотреть память, CPU, PCIe")
	}
	if n, ok := atoiSafe(first(kv["io_errors"])); ok && n > 0 {
		add("средне", "ошибок ввода-вывода (журнал disk) за 14 дней: "+strconv.Itoa(n)+" — кабель, накопитель или контроллер")
	}
	if n, ok := atoiSafe(first(kv["pnp_errors"])); ok && n > 0 {
		names := first(kv["pnp_names"])
		txt := "устройств с ошибкой драйвера: " + strconv.Itoa(n)
		if names != "" {
			txt += " (" + names + ")"
		}
		add("средне", txt)
	}
	if n, ok := atoiSafe(first(kv["minidumps"])); ok && n > 0 {
		add("средне", "дампов синих экранов в Minidump: "+strconv.Itoa(n)+" — смотреть причину, а не только журнал")
	}
	if len(kv["disk_counter"]) == 0 && first(kv["disk_count"]) != "0" && first(kv["os"]) == "" {
		add("справочно", "износ и температура накопителей недоступны (старая Windows, виртуальная машина или нестандартный контроллер)")
	}
	if first(kv["smart_tool"]) == "no" && len(kv["smart"]) == 0 {
		add("справочно", "SMART не прочитан: smartctl в системе нет (ставить его на чужую машину мы не вправе)")
	}
	return out
}

// atoiSafe — «0» и мусор не считаем числом, чтобы не выдавать «0 % износа»
// за измеренное значение.
func atoiSafe(s string) (int, bool) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

// first — первое значение ключа (0, если ключа нет).
func first(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

// toolHardwareHealth — инструмент агента: здоровье железа.
func toolHardwareHealth(args map[string]any) (string, error) {
	_ = args
	out, _, err := runHardwareProbe()
	if err != nil {
		return "", err
	}
	return out, nil
}
