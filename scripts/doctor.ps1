# doctor.ps1 - полевая проверка комплекта FastAgent перед запуском агента.
#
# Один запуск, 2-5 секунд, человекочитаемый отчёт «что сломано -> как починить».
# Проверяет: (1) скорость чтения флешки, (2) доступность провайдеров из конфига,
# (3) ограничения гостевой системы (файрвол/прокси/RestrictRun/AppLocker),
# (4) целостность комплекта по SHA256SUMS, (5) локаль и кодировку консоли,
# (6) переводы строк лаунчеров (CRLF) - на LF-батнике cmd.exe съезжает по смещению,
# (7) совпадает ли путь к Data\ у агента с корнем комплекта (-paths).
#
# Запускается из bin\doctor.bat. Код возврата: 0 - можно работать, 1 - есть
# критичное (агент, скорее всего, не заработает), 2 - не найден комплект.
# Совместимость: Windows PowerShell 2.0+ (Windows 7 SP1 и новее).

param(
    [string]$Root = ""
)

$ErrorActionPreference = "SilentlyContinue"

if (-not $Root) {
    $Root = Split-Path -Parent $PSScriptRoot
}
if (-not (Test-Path $Root)) {
    Write-Host "[ERROR] Каталог комплекта не найден: $Root" -ForegroundColor Red
    exit 2
}
$Root = (Resolve-Path $Root).Path

$script:fail = 0
$script:warn = 0
$script:ok = 0

function Write-Item {
    param([string]$Level, [string]$Title, [string]$Detail, [string]$Fix)
    switch ($Level) {
        "OK"   { $mark = "[OK]  "; $color = "Green";  $script:ok++ }
        "WARN" { $mark = "[!]   "; $color = "Yellow"; $script:warn++ }
        "FAIL" { $mark = "[FAIL]"; $color = "Red";    $script:fail++ }
    }
    Write-Host ("{0} {1}" -f $mark, $Title) -ForegroundColor $color
    if ($Detail) { Write-Host ("        " + $Detail) -ForegroundColor Gray }
    if ($Fix -and $Level -ne "OK") { Write-Host ("        -> " + $Fix) -ForegroundColor Cyan }
}

function Test-TcpPort {
    param([string]$HostName, [int]$Port, [int]$TimeoutMs = 3000)
    $client = New-Object System.Net.Sockets.TcpClient
    try {
        $iar = $client.BeginConnect($HostName, $Port, $null, $null)
        if (-not $iar.AsyncWaitHandle.WaitOne($TimeoutMs)) { return $false }
        $client.EndConnect($iar)
        return $true
    } catch {
        return $false
    } finally {
        $client.Close()
    }
}

Write-Host "==================================================="
Write-Host " DOCTOR - полевая проверка комплекта FastAgent"
Write-Host " Каталог: $Root"
Write-Host "==================================================="

# ---------------------------------------------------------------------------
# 1. Локаль и кодировка консоли
# ---------------------------------------------------------------------------
$cp = [Console]::OutputEncoding.CodePage
$culture = [System.Globalization.CultureInfo]::CurrentCulture.Name
$uiCulture = [System.Globalization.CultureInfo]::CurrentUICulture.Name
if ($cp -eq 65001) {
    Write-Item "OK" "Кодировка консоли: UTF-8 (CP65001), локаль $culture" "" ""
} else {
    Write-Item "WARN" "Кодировка консоли: CP$cp (не UTF-8), локаль $culture" `
        "START.bat и agent-fast.bat делают chcp 65001; если запускаете агент вручную - сделайте chcp 65001" `
        "Для кириллицы в свойствах консоли выберите шрифт Consolas или Lucida Console"
}
if ($uiCulture -ne $culture) {
    Write-Item "OK" "Язык системы: $uiCulture (интерфейс), формат: $culture" "" ""
}

# ---------------------------------------------------------------------------
# 2. Переводы строк лаунчеров: cmd.exe ищет метку goto по байтовому смещению,
#    считая конец строки за два байта; на LF-файле смещение съезжает с первой
#    метки, и вместо меню гость видит поток «is not recognized…» (дефект
#    08.12.2026). Смотрим байты, а не то, что показывает редактор.
# ---------------------------------------------------------------------------
$eolTargets = @("START.bat", "bin\doctor.bat", "bin\check-ollama.bat", "bin\agent-fast.bat",
                "bin\agent-remote.bat", "scripts\field-test-fastagent.bat")
$badEol = @()
foreach ($rel in $eolTargets) {
    $p = Join-Path $Root $rel
    if (-not (Test-Path $p)) { continue }
    $bytes = [System.IO.File]::ReadAllBytes($p)
    $lone = 0
    for ($i = 0; $i -lt $bytes.Length; $i++) {
        if ($bytes[$i] -eq 10 -and ($i -eq 0 -or $bytes[$i - 1] -ne 13)) { $lone++ }
    }
    if ($lone -gt 0) { $badEol += "$rel ($lone)" }
}
if ($badEol.Count -gt 0) {
    Write-Item "FAIL" "Переводы строк: LF вместо CRLF - $($badEol -join ', ')" `
        "На таком файле cmd.exe съезжает по смещению: меню не печатается, вместо него «'to' is not recognized…»" `
        "Пересобрать комплект на рабочей машине: bash scripts/fix-eol.sh && bash scripts/make-fieldkit.sh"
} else {
    Write-Item "OK" "Переводы строк: START.bat и лаунчеры в CRLF (cmd.exe читает без сдвига)" "" ""
}

# ---------------------------------------------------------------------------
# 2b. Находит ли САМ агент свой Data\. Проверяем не наличие файлов в комплекте,
#     а путь, который вычислит fastagent.exe (-paths). Дефект 08.12.2026:
#     доктор показывал 11 OK, а агент искал конфиг на уровень выше (для плоской
#     раскладки Dir(Dir(exe)) = корень диска) и полевой тест падал целиком на
#     «[ERROR] В конфиге нет провайдеров». Наличие файла и находка файла —
#     разные вещи; доктор обязан проверять второе.
# ---------------------------------------------------------------------------
$agentExe = Join-Path $Root "fastagent.exe"
if (-not (Test-Path $agentExe)) { $agentExe = Join-Path $Root "FastAgent\fastagent.exe" }
if (-not (Test-Path $agentExe)) {
    Write-Item "FAIL" "Агент не найден: fastagent.exe" `
        "Пути агента проверить нечем" `
        "Пересоберите комплект на рабочей машине: bash scripts/build-fast-agent.sh fast"
} else {
    $pathsOut = @(& $agentExe -paths 2>&1)
    $agentData = ""
    $cfgThere = ""
    foreach ($line in $pathsOut) {
        $s = ([string]$line).Trim()
        if ($s.StartsWith("data=")) { $agentData = $s.Substring(5) }
        if ($s.StartsWith("config_exists=")) { $cfgThere = $s.Substring(14) }
    }
    $wantData = (Join-Path $Root "Data")
    $normAgent = ""
    $normWant = ""
    if ($agentData) {
        try { $normAgent = [System.IO.Path]::GetFullPath($agentData).TrimEnd('\') } catch { $normAgent = "" }
        try { $normWant = [System.IO.Path]::GetFullPath($wantData).TrimEnd('\') } catch { $normWant = "" }
    }
    if (-not $agentData) {
        Write-Item "WARN" "Пути агента: -paths не ответил" `
            "Похоже, на флешке старый fastagent.exe без флага -paths" `
            "Пересоберите комплект: bash scripts/build-fast-agent.sh fast"
    } elseif ($normAgent -ne $normWant) {
        Write-Item "FAIL" "Агент ищет Data в другом месте: $agentData" `
            "Ожидалось: $wantData. Корень комплекта вычислен от неверного уровня каталогов (дефект 08.12.2026)" `
            "Пересоберите комплект: bash scripts/build-fast-agent.sh fast && bash scripts/sync-flash.sh"
    } elseif ($cfgThere -ne "yes") {
        Write-Item "FAIL" "Агент смотрит в $agentData, но config.fast.json там нет" `
            "Без конфига агент стартует без провайдеров" `
            "Скопируйте config.fast.example.json в Data\config.fast.json и вставьте ключ"
    } else {
        Write-Item "OK" "Пути агента: Data\ найден от exe ($agentData)" "" ""
    }
}

# ---------------------------------------------------------------------------
# 3. Скорость чтения флешки: читаем до 3 секунд крупные файлы комплекта
# ---------------------------------------------------------------------------
$exts = @(".exe", ".json", ".md", ".bat", ".ps1", ".txt")
$bigFiles = @()
foreach ($f in (Get-ChildItem -Path $Root -Recurse -ErrorAction SilentlyContinue)) {
    if ($f.PSIsContainer) { continue }
    if ($exts -contains $f.Extension.ToLower() -and $f.Length -ge 262144) { $bigFiles += $f }
}
$bigFiles = @($bigFiles | Sort-Object Length -Descending)
if ($bigFiles.Count -eq 0) {
    Write-Item "WARN" "Флешка: нечего читать для замера" "Запустите доктор из корня комплекта" ""
} else {
    $buffer = New-Object byte[] (1048576)
    $total = 0
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    foreach ($f in $bigFiles) {
        $fs = $null
        try {
            $fs = [System.IO.File]::Open($f.FullName, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::ReadWrite)
            while (($n = $fs.Read($buffer, 0, $buffer.Length)) -gt 0) {
                $total += $n
                if ($sw.Elapsed.TotalSeconds -ge 3) { break }
            }
        } catch {
            # один нечитаемый файл не отменяет замер
        } finally {
            if ($fs) { $fs.Close() }
        }
        if ($sw.Elapsed.TotalSeconds -ge 3) { break }
    }
    $sw.Stop()
    $sec = $sw.Elapsed.TotalSeconds
    if ($sec -lt 0.05) { $sec = 0.05 }
    $mb = $total / 1048576.0
    $mbs = [Math]::Round($mb / $sec, 1)
    if ($mbs -ge 8) {
        Write-Item "OK" "Флешка: $mbs МБ/с ($([Math]::Round($mb,1)) МБ за $([Math]::Round($sec,2)) с)" "" ""
    } elseif ($mbs -ge 3) {
        Write-Item "WARN" "Флешка: $mbs МБ/с - медленно" `
            "Агент заработает, но чтение сценариев и запись логов будут тормозить" `
            "USB 2.0/дешёвый носитель: для поля лучше USB 3.0"
    } else {
        Write-Item "FAIL" "Флешка: $mbs МБ/с - слишком медленно" `
            "Скопируйте комплект на USB 3.0 или на внутренний диск" ""
    }
}

# ---------------------------------------------------------------------------
# 4. Провайдеры из конфига: доступен ли хост (ключа не касаемся)
# ---------------------------------------------------------------------------
$cfgPath = Join-Path $Root "Data\config.fast.json"
if (-not (Test-Path $cfgPath)) { $cfgPath = Join-Path $Root "config.fast.json" }
if (-not (Test-Path $cfgPath)) {
    $example = Join-Path $Root "config.fast.example.json"
    if (Test-Path $example) {
        Write-Item "WARN" "Нет config.fast.json - используется образец" `
            "Провайдеры не проверены: конфиг пуст или лежит в Data\config.fast.json" `
            "Скопируйте config.fast.example.json в Data\config.fast.json"
    } else {
        Write-Item "FAIL" "Нет config.fast.json" `
            "Без конфига агент не знает провайдеров" `
            "Скопируйте config.fast.example.json в Data\config.fast.json и вставьте ключ или задайте FA_API_KEY"
    }
} elseif (-not (Get-Command ConvertFrom-Json -ErrorAction SilentlyContinue)) {
    Write-Item "WARN" "PowerShell без ConvertFrom-Json (PS 2.0)" `
        "Конфиг не разобран, провайдеры не проверены" `
        "Установите Windows Management Framework 3.0+ или проверьте связь вручную"
} else {
    $raw = [System.IO.File]::ReadAllText($cfgPath, [System.Text.Encoding]::UTF8)
    $cfg = $null
    try { $cfg = $raw | ConvertFrom-Json } catch { $cfg = $null }
    if (-not $cfg) {
        Write-Item "FAIL" "config.fast.json не разбирается как JSON" `
            "Ошибка синтаксиса: лишняя запятая, кавычки, BOM" `
            "Сверьте с config.fast.example.json"
    } elseif (-not $cfg.providers -or @($cfg.providers).Count -eq 0) {
        Write-Item "FAIL" "В конфиге нет провайдеров" "" `
            "Возьмите providers из config.fast.example.json"
    } else {
        $hostsOk = 0
        foreach ($p in @($cfg.providers)) {
            $url = [string]$p.base_url
            if (-not $url) { continue }
            $uri = $null
            try { $uri = New-Object System.Uri($url) } catch { $uri = $null }
            if (-not $uri) {
                Write-Item "WARN" "Провайдер $($p.name): некорректный base_url" "" "Проверьте адрес в конфиге"
                continue
            }
            $port = $uri.Port
            if ($uri.Scheme -eq "http" -and $uri.Port -eq 80) { $port = 80 }
            if (Test-TcpPort -HostName $uri.Host -Port $port -TimeoutMs 3000) {
                Write-Item "OK" "Провайдер $($p.name): $($uri.Host):$port доступен" "" ""
                $hostsOk++
            } else {
                Write-Item "FAIL" "Провайдер $($p.name): $($uri.Host):$port недоступен" `
                    "Сеть/прокси/файрвол или выключен шлюз gpu2 (WoL)" `
                    "Проверьте интернет и адрес; для локального gpu2 - проверьте, что Pi5 будит его"
            }
        }
        if ($hostsOk -eq 0 -and @($cfg.providers).Count -gt 0) {
            Write-Item "FAIL" "Ни один провайдер не доступен" "" "Без модели агент бесполезен: начните с сети"
        }
        if ($cfg.ask_key -eq $true) {
            Write-Item "OK" "ask_key=true: ключ будет спрошен в консоли (на диск не пишется)" "" ""
        }
    }
}

# ---------------------------------------------------------------------------
# 5. Ограничения гостевой системы
# ---------------------------------------------------------------------------
$fw = (& netsh advfirewall show allprofiles state 2>$null) -join "`n"
if (-not $fw) {
    Write-Item "WARN" "Файрвол: состояние не прочитано (нет прав?)" "" "Запустите доктор от имени пользователя, который работает в системе"
} elseif ($fw -match "Выкл|OFF") {
    Write-Item "WARN" "Файрвол Windows выключен" "Это не мешает агенту, но ослабляет машину" ""
} else {
    Write-Item "OK" "Файрвол Windows включён (исходящие по умолчанию разрешены)" "" ""
}

$ie = Get-ItemProperty "HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings" -ErrorAction SilentlyContinue
if ($ie -and $ie.ProxyEnable -eq 1) {
    Write-Item "WARN" "Включён системный прокси: $($ie.ProxyServer)" `
        "FastAgent ходит напрямую, прокси может блокировать api.deepseek.com" `
        "Отключите прокси или разрешите домен"
} else {
    Write-Item "OK" "Системный прокси не включён" "" ""
}

$explorerPol = Get-ItemProperty "HKLM:\Software\Microsoft\Windows\CurrentVersion\Policies\Explorer" -ErrorAction SilentlyContinue
if ($explorerPol -and $explorerPol.RestrictRun -eq 1) {
    Write-Item "FAIL" "RestrictRun=1: запуск разрешён только перечисленным программам" `
        "Политика запрещает запуск fastagent.exe с флешки" `
        "Запускайте с машины без этой политики либо добавьте fastagent.exe в список разрешённых"
} else {
    Write-Item "OK" "Запрета запуска программ (RestrictRun) нет" "" ""
}

$appid = Get-Service AppIDSvc -ErrorAction SilentlyContinue
if ($appid -and $appid.Status -eq "Running") {
    Write-Item "WARN" "Служба AppLocker (AppIDSvc) работает" `
        "Если запуск fastagent.exe блокируется - это она" `
        "Добавьте папку комплекта в разрешённые или снимите политику"
} else {
    Write-Item "OK" "AppLocker не активен" "" ""
}

# ---------------------------------------------------------------------------
# 6. Целостность комплекта по SHA256SUMS
# ---------------------------------------------------------------------------
$sumPath = Join-Path $Root "SHA256SUMS.txt"
if (-not (Test-Path $sumPath)) {
    Write-Item "WARN" "Нет SHA256SUMS.txt" `
        "Целостность не проверена: файлы могли побиться при копировании" `
        "Пересоберите комплект: bash scripts/make-fieldkit.sh"
} else {
    $checked = 0
    $bad = 0
    foreach ($line in [System.IO.File]::ReadAllLines($sumPath)) {
        $line = $line.Trim()
        if (-not $line) { continue }
        $parts = [regex]::Split($line, '\s+', 2)
        if ($parts.Count -lt 2) { continue }
        $want = $parts[0].ToLower()
        $name = $parts[1]
        $path = Join-Path $Root $name
        if (-not (Test-Path $path)) {
            Write-Item "WARN" "Нет файла из SHA256SUMS: $name" "" "Пересоберите комплект"
            continue
        }
        $certOut = & certutil.exe -hashfile $path SHA256 2>$null
        $got = ""
        foreach ($l in $certOut) {
            $flat = ($l -replace '\s', '').ToLower()
            if ($flat -match '^[0-9a-f]{64}$') { $got = $flat; break }
        }
        $checked++
        if ($got -ne $want) {
            $bad++
            Write-Item "FAIL" "SHA256 не совпал: $name" `
                "Файл повреждён или подменён при копировании" `
                "Перекопируйте комплект целиком (не отдельные файлы)"
        }
    }
    if ($bad -eq 0 -and $checked -gt 0) {
        Write-Item "OK" "Целостность: $checked файлов совпадают с SHA256SUMS" "" ""
    } elseif ($checked -eq 0) {
        Write-Item "WARN" "SHA256SUMS.txt пуст или в незнакомом формате" "" "Пересоберите комплект"
    }
}

# ---------------------------------------------------------------------------
# Итог
# ---------------------------------------------------------------------------
$ps = $PSVersionTable.PSVersion.ToString()
Write-Host "==================================================="
Write-Host " PowerShell $ps | OK: $($script:ok), WARN: $($script:warn), FAIL: $($script:fail)"
if ($script:fail -gt 0) {
    Write-Host " ИТОГ: есть критичное - сначала устраните строки [FAIL] с подсказками." -ForegroundColor Red
    exit 1
} elseif ($script:warn -gt 0) {
    Write-Host " ИТОГ: работать можно; посмотрите [!] - это советы, не блокеры." -ForegroundColor Yellow
    exit 0
} else {
    Write-Host " ИТОГ: всё в порядке - запускайте agent-fast.bat" -ForegroundColor Green
    exit 0
}
