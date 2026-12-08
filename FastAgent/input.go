package main

import (
	"bufio"
	"io"
	"strings"
	"sync"
	"time"
)

// lineReader — всё, что диалогу нужно от источника строк: реплика оператора и
// подтверждение «y/n» читаются одинаково. Реализации: *bufio.Reader (обычное
// чтение) и *lineSource (очередь stdin со склейкой пачки).
type lineReader interface {
	ReadString(delim byte) (string, error)
}

// Границы одной реплики-вставки. Полный `bcdedit /enum all` или `dir /a` дают
// сотню строк — целиком модели это не нужно, а лишние килобайты в истории
// стоят токенов на каждой следующей реплике.
const (
	turnQuiet    = 250 * time.Millisecond // тишина после строки = конец пачки
	turnMaxLines = 200
	turnMaxBytes = 12000
)

// lineSource — единственный читатель stdin на сеанс.
//
// Зачем не читать *bufio.Reader напрямую: вставка многострочного вывода в
// консоль отдаётся по строке на каждое чтение, и цикл чата вызывал модель на
// каждую строку. На прогоне 19.11.2026 (GIGA, 17:08–17:22) одна вставка `dir`
// дала 40 одинаковых ответов «Это не реплика «Вывод команды … (код N)» —
// команда не выполнялась», а оператор остановил сеанс. Очередь и склейка пачки
// делают из вставки одну реплику; подтверждения по-прежнему берут строки по
// одной, иначе «yes» из вставки закрыло бы вопрос, которого оператор не видел.
//
// batch=false — неконсольный ввод (файл/пайп): там уже нет «паузы», и все
// строки приходят разом. Склейка в таком режиме съедала ответы «y/n»: полевой
// прогон 08.12.2026 (GIGA, 10:49) отдал сценарий целиком одной репликой, и
// подтверждение читало уже пустой stdin — ipconfig /flushdns не выполнился ни
// разу, хотя сценарий «L2-yes» существует именно для этой проверки.
type lineSource struct {
	lines chan string
	batch bool

	// mu/closed — очередь может закрыться (конец ввода), а Ctrl+C прийти в
	// тот же момент. Отправка маркера и закрытие идут под одним замком,
	// иначе был бы панический «send on closed channel».
	mu     sync.Mutex
	closed bool
}

// interruptMarker — синтетическая строка, которую Ctrl+C кладёт в очередь
// ввода. Читающий цикл просыпается, печатает подсказку и продолжает работу;
// процесс при этом не умирает (см. operator_interrupt*.go).
const interruptMarker = "\x00ctrl-c"

// Interrupt — разбудить читателя после Ctrl+C. Маркер встаёт в ту же очередь,
// что и настоящий ввод, поэтому порядок не теряется: сначала дочитается
// начатая пачка, потом приходит маркер.
func (s *lineSource) Interrupt() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	select {
	case s.lines <- interruptMarker + "\n":
	default:
	}
}

// closeLines — закрыть очередь ровно один раз и не дать Interrupt писать в
// закрытый канал.
func (s *lineSource) closeLines() {
	s.mu.Lock()
	s.closed = true
	close(s.lines)
	s.mu.Unlock()
}

// newLineSource: batch=true — консоль (склейка вставки), false — файл/пайп
// (строго по строке). Решение принимает вызывающий: у него есть os.Stdin.
func newLineSource(r io.Reader, batch bool) *lineSource {
	s := &lineSource{lines: make(chan string, 256), batch: batch}
	go func() {
		br := bufio.NewReader(r)
		defer s.closeLines()
		for {
			line, err := br.ReadString('\n')
			if line != "" {
				s.lines <- line
			}
			if err != nil {
				return
			}
		}
	}()
	return s
}

// ReadString отдаёт ровно одну строку — для подтверждений «y/n» и «yes».
func (s *lineSource) ReadString(delim byte) (string, error) {
	line, ok := <-s.lines
	if !ok {
		return "", io.EOF
	}
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	return line, nil
}

// ReadTurn собирает реплику оператора: первая строка плюс всё, что пришло
// следом без паузы длиннее quiet. Строки склеиваются через "\n". В
// неконсольном режиме (batch=false) реплика — всегда ровно одна строка.
func (s *lineSource) ReadTurn(quiet time.Duration) (string, error) {
	first, err := s.ReadString('\n')
	if err != nil {
		return "", err
	}
	// Неконсольный ввод: одна строка — одна реплика. В сценарии полевого теста
	// строки идут подряд (запрос, «y», «exit»), и склеивать их нельзя.
	if !s.batch || quiet <= 0 {
		return strings.TrimSpace(first), nil
	}
	parts := []string{strings.TrimRight(first, "\r\n")}
	size := len(first)
	for len(parts) < turnMaxLines && size < turnMaxBytes {
		timer := time.NewTimer(quiet)
		select {
		case line, ok := <-s.lines:
			timer.Stop()
			if !ok {
				return strings.TrimSpace(strings.Join(parts, "\n")), nil
			}
			parts = append(parts, strings.TrimRight(line, "\r\n"))
			size += len(line)
		case <-timer.C:
			return strings.TrimSpace(strings.Join(parts, "\n")), nil
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n")), nil
}
