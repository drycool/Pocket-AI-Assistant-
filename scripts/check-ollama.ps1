param([string]$HostIP = "192.168.11.111", [int]$Port = 11434)

# Проверка TCP-доступности порта модели (по умолчанию 11434 — шлюз Pi,
# 8081 — Qwen4-35B напрямую на gpu2).
# Возвращает exit 0 - порт открыт, exit 1 - недоступен.
# ASCII-only: без проблем с кодировками на любой Windows.

$c = New-Object Net.Sockets.TcpClient
try {
    $iar = $c.BeginConnect($HostIP, $Port, $null, $null)
    if ($iar.AsyncWaitHandle.WaitOne(2500)) {
        $c.EndConnect($iar)
        $c.Close()
        exit 0
    }
    $c.Close()
    exit 1
} catch {
    $c.Close()
    exit 1
}
