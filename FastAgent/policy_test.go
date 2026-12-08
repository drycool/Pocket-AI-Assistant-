package main

// Тесты политики доступа: главный «замок» FastAgent. Проверяют, что команда
// получает правильный вердикт на каждом уровне L0..L3 — без сети и без запуска.

import "testing"

func TestClassify(t *testing.T) {
	cases := []struct {
		cmd    string
		level  int
		expect Verdict
	}{
		// Чтение: доступно с L1, без подтверждения.
		{"ipconfig /all", L0Chat, VForbidden},
		{"ipconfig /all", L1Read, VReadOnly},
		{"systeminfo", L1Read, VReadOnly},
		{"Get-EventLog -LogName System -Newest 5", L1Read, VReadOnly},
		{"Test-NetConnection google.com", L1Read, VReadOnly},
		{"reg query HKLM\\Software", L1Read, VReadOnly},
		{"uname -a", L1Read, VReadOnly},
		{"whoami", L1Read, VReadOnly},
		// Регрессия из репетиции полевого теста: свои же команды с флагами
		{"ip -brief addr", L1Read, VReadOnly},
		{"ip -4 addr show", L1Read, VReadOnly},
		{"ip route", L1Read, VReadOnly},
		{"grep -i error /var/log/syslog", L1Read, VReadOnly},
		{"findstr /i error C:\\logs\\app.log", L1Read, VReadOnly},
		{"df -h", L1Read, VReadOnly},
		{"mount", L1Read, VReadOnly},
		{"net view", L1Read, VReadOnly},
		{"net share", L1Read, VReadOnly},
		// И то, что читать нельзя: конвейер в интерпретатор, find -exec, sed -i, xargs
		{"find / -name '*.log' -exec rm {} ;", L1Read, VForbidden},
		{"find /tmp -name '*.tmp' -delete", L3Admin, VDangerous},
		{"cat /etc/passwd | bash", L3Admin, VDangerous},
		{"sed -i 's/a/b/' /etc/hosts", L3Admin, VDangerous}, // правка файла на месте = опасно
		{"sed -n '1,20p' /etc/hosts", L3Admin, VNeedsYes},   // sed не в белом списке: ниже L3 не выполнится
		{"xargs rm -f", L3Admin, VDangerous},
		{"cat /etc/hosts | grep localhost", L1Read, VReadOnly},
		// Обёртки powershell: read-only внутри — разрешено, изменяющее — нет
		{`powershell -c "Get-Service | Where-Object Status -eq Stopped"`, L1Read, VReadOnly},
		{`powershell -NoProfile -Command "Get-WinEvent -MaxEvents 10"`, L1Read, VReadOnly},
		{`powershell -c "Get-CimInstance Win32_OperatingSystem | Select-Object Caption"`, L1Read, VReadOnly},
		{`powershell -c "Remove-Item C:\data -Recurse -Force"`, L2Fix, VForbidden},
		{`powershell -c "Remove-Item C:\data -Recurse -Force"`, L3Admin, VDangerous},
		{`powershell -c "ipconfig /flushdns"`, L2Fix, VNeedsYes},
		{`powershell -EncodedCommand ZgBvAG8A`, L3Admin, VDangerous},
		{`powershell -EncodedCommand ZgBvAG8A`, L1Read, VForbidden},
		// Короткие токены не должны матчиться по префиксу
		{"wscript script.vbs", L1Read, VNotAllowed},
		{"truncate -s 0 /var/log/syslog", L1Read, VNotAllowed},
		{"filebeat --once", L1Read, VNotAllowed},
		{"ifconfig -a", L1Read, VReadOnly},
		{"top -b -n 1", L1Read, VReadOnly},
		// Запись через перенаправление — изменение, а не чтение. Дефект полевого
		// теста 18.11.2026: `echo второй>C:\Users\Public\f.txt` было
		// классифицировано «чтение» и выполнено без подтверждения — сразу
		// после того, как оператор отказал в той же записи через write_file.
		{`echo test>C:\Users\Public\fa-test.txt`, L1Read, VNotAllowed},
		{`echo test>C:\Users\Public\fa-test.txt`, L2Fix, VNeedsYes},
		{`echo test>C:\Users\Public\fa-test.txt`, L3Admin, VNeedsYes},
		{`echo test >> C:\Users\Public\fa-test.txt`, L2Fix, VNeedsYes},
		{`dir C:\ > C:\Users\Public\list.txt`, L2Fix, VNeedsYes},
		// Подавление вывода и перенаправление потоков — не запись в файл.
		{`ipconfig /all >nul`, L1Read, VReadOnly},
		{`ipconfig /all 2>&1`, L1Read, VReadOnly},
		{`grep "a>b" /etc/hosts`, L1Read, VReadOnly},
		// PowerShell-глагол записи внутри конвейера — тоже изменение.
		{`powershell -c "Get-Service | Out-File C:\Users\Public\svc.txt"`, L1Read, VNotAllowed},
		{`powershell -c "Get-Service | Out-File C:\Users\Public\svc.txt"`, L2Fix, VNeedsYes},
		// Регрессия: PowerShell Format-Table в конвейере не должен считаться
		// «форматированием диска» (было из-за \bformat\b)
		{`Get-WinEvent -MaxEvents 10 | Format-Table TimeCreated, Id, Message -AutoSize`, L1Read, VReadOnly},
		{`wevtutil qe System /c:10 /rd:true /f:text /q:"*[System[(Level=1 or Level=2)]]"`, L1Read, VReadOnly},
		{"wevtutil cl System", L2Fix, VForbidden}, // очистка журнала — уничтожение следов
		{"wevtutil cl System", L3Admin, VDangerous},
		{"format D: /q", L2Fix, VForbidden},
		{"format D: /q", L3Admin, VDangerous},
		{"format.com C: /fs:ntfs", L3Admin, VDangerous},
		// sudo не отменяет политику
		{"sudo ip addr", L1Read, VReadOnly},
		{"sudo systemd-resolve --flush-caches", L2Fix, VNeedsYes},
		{"sudo rm -rf /", L3Admin, VDangerous},
		{"chkdsk C: /scan", L1Read, VReadOnly},
		{"chkdsk C: /f", L1Read, VNotAllowed},
		{"chkdsk C: /f", L2Fix, VNeedsYes},

		// Починки: только с L2 и с подтверждением.
		{"ipconfig /flushdns", L1Read, VNotAllowed},
		{"ipconfig /flushdns", L2Fix, VNeedsYes},
		{"ipconfig /release", L1Read, VNotAllowed},
		{"ipconfig /release", L2Fix, VNeedsYes},
		{"ipconfig /all", L1Read, VReadOnly},
		{"netsh int ip reset", L2Fix, VNeedsYes},
		{"netsh wlan show profiles", L1Read, VReadOnly},
		{"netsh winsock reset", L2Fix, VNeedsYes},
		{"Restart-Service Spooler", L2Fix, VNeedsYes},
		{"sfc /scannow", L2Fix, VNeedsYes},
		{"sfc /verifyonly", L1Read, VReadOnly},
		{"systemctl restart nginx", L2Fix, VNeedsYes},
		{"systemctl status nginx", L1Read, VReadOnly},

		// Незнакомая команда: белый список больше не решает, что исполнять. На L1
		// (только чтение) — отказ, на L2+ — с подтверждением оператора.
		{"mycustomtool --scan", L1Read, VNotAllowed},
		{"mycustomtool --scan", L2Fix, VNeedsYes},
		{"mycustomtool --scan", L3Admin, VNeedsYes},
		// Политика «подтверждение каждой команды»: изменение вне списка починок
		// выполняется с L2 после y/n, а не отсекается «нет в белом списке».
		{"Set-Service Spooler -StartupType Manual", L2Fix, VNeedsYes},
		{"wevtutil sl System /ms:20971520", L2Fix, VNeedsYes},
		// Опасное по-прежнему только L3: список остаётся границей уровня.
		{"reg add HKLM\\Software\\Foo /v x /t REG_SZ /d 1 /f", L2Fix, VForbidden},
		// На L0 запрет однозначный — иначе сообщение советовало бы L3, хотя на L0
		// не выполняется ничего (расхождение нашла самопроверка `-policycheck`).
		{"mycustomtool --scan", L0Chat, VForbidden},
		{"wevtutil cl System", L0Chat, VForbidden},
		{"ipconfig /flushdns", L0Chat, VForbidden},
		// Чтение без буквы диска и без изменений (добавлено после самопроверки)
		{"chkdsk /scan", L1Read, VReadOnly},
		{"dism /online /cleanup-image /checkhealth", L1Read, VReadOnly},
		{"chkdsk /f", L1Read, VNotAllowed},

		// Опасное: только L3 и с двойным подтверждением.
		{"format C: /fs:ntfs", L2Fix, VForbidden},
		{"format C: /fs:ntfs", L3Admin, VDangerous},
		{"diskpart", L3Admin, VDangerous},
		{"bcdedit /set safeboot minimal", L3Admin, VDangerous},
		{"reg delete HKLM\\Software\\Foo /f", L3Admin, VDangerous},
		{"del /f /s /q C:\\temp", L3Admin, VDangerous},
		{"Remove-Item C:\\data -Recurse -Force", L3Admin, VDangerous},
		{"shutdown /r /t 0", L3Admin, VDangerous},
		{"rm -rf /", L3Admin, VDangerous},
		{"mkfs.ext4 /dev/sda1", L3Admin, VDangerous},
		{"Set-ExecutionPolicy Bypass -Scope Process", L3Admin, VDangerous},
		{"net user admin NewPass123", L3Admin, VDangerous},
		{"del /f /s /q C:\\temp", L1Read, VForbidden},

		// Пустая строка — запрещено на любом уровне.
		{"   ", L3Admin, VForbidden},
		{"cmd /c ipconfig /flushdns", L2Fix, VNeedsYes},
	}

	for _, c := range cases {
		got := classify(c.cmd, c.level)
		if got != c.expect {
			t.Errorf("classify(%q, L%d) = %v, ожидалось %v", c.cmd, c.level, got, c.expect)
		}
	}
}

func TestExtractCommands(t *testing.T) {
	answer := "Проверю сеть:\n\n```cmd\nipconfig /all\nipconfig /flushdns\n```\n\n" +
		"И ещё модуль:\n```powershell\nGet-Service Spooler | Select-Object Status\n```\n" +
		"а также текст без блока\n"
	got := extractCommands(answer)
	want := []string{"ipconfig /all", "ipconfig /flushdns", "Get-Service Spooler | Select-Object Status"}
	if len(got) != len(want) {
		t.Fatalf("получено %d команд %v, ожидалось %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("команда %d: получено %q, ожидалось %q", i, got[i], want[i])
		}
	}

	// Блок без метки языка — цитата, а не задание на исполнение. Живой случай
	// 18.11.2026: содержимое win.ini, показанное в ``` без метки, ушло на
	// исполнение построчно (`[fonts]`, `MAPI=1`).
	quoted := "Файл win.ini:\n\n```\n; for 16-bit app support\n[fonts]\nMAPI=1\n```\n"
	if cmds := extractCommands(quoted); len(cmds) != 0 {
		t.Fatalf("цитата без метки принята за команды: %v", cmds)
	}

	// Вывод dir/glob, тоже без метки, — тем более не команды.
	listing := "Нашёл файлы:\n```\nBoot/BootDebuggerFiles.ini\nFonts/desktop.ini\n```\n"
	if cmds := extractCommands(listing); len(cmds) != 0 {
		t.Fatalf("список файлов принят за команды: %v", cmds)
	}

	// С меткой — исполняется, включая pwsh и bash.
	for _, body := range []string{"```pwsh\nGet-Service Spooler\n```", "```bash\nip -br addr\n```"} {
		if cmds := extractCommands(body); len(cmds) != 1 {
			t.Fatalf("блок с меткой не разобран: %q -> %v", body, cmds)
		}
	}
}

func TestBuildMessagesLimitsHistory(t *testing.T) {
	cfg := defaultConfig()
	cfg.HistoryLimit = 4
	var history []Message
	for i := 0; i < 20; i++ {
		history = append(history, Message{Role: "user", Content: "msg"})
	}
	msgs := buildMessages(cfg, history)
	// 1 системное сообщение + не больше HistoryLimit из истории
	if len(msgs) != cfg.HistoryLimit+1 {
		t.Fatalf("ожидалось %d сообщений, получено %d", cfg.HistoryLimit+1, len(msgs))
	}
	if msgs[0].Role != "system" {
		t.Errorf("первым должно идти system, получено %q", msgs[0].Role)
	}
}

func TestEndpointNormalization(t *testing.T) {
	cases := map[string]string{
		"https://api.deepseek.com/v1":                  "https://api.deepseek.com/v1/chat/completions",
		"https://api.deepseek.com/v1/":                 "https://api.deepseek.com/v1/chat/completions",
		"https://api.deepseek.com/v1/chat/completions": "https://api.deepseek.com/v1/chat/completions",
		"http://192.168.11.111:11434/v1":               "http://192.168.11.111:11434/v1/chat/completions",
	}
	for in, want := range cases {
		if got := endpoint(Provider{BaseURL: in}); got != want {
			t.Errorf("endpoint(%q) = %q, ожидалось %q", in, got, want)
		}
	}
}
