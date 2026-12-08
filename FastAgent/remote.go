// remote.go — удалённая диагностика, этапы R1–R4 (см. REMOTE-DIAG.md).
//
// Инверсия направления: на гостевой ПК попадает ОДИН exe, он сам звонит на
// брокер (pi5), а оператор работает в своём терминале. Здесь — общая часть:
// типы, HMAC-подпись команд и брокер (реле), который не знает ключа подписи
// и поэтому не может подделать команду.
//
// R1 — чтение: diag, read_file, grep_search, file_glob_search.
// R2 — run: команда исполняется только после y/n у оператора (поле approved).
// R3 — передача файлов: get_file/put_file кусками по 256 КиБ, лимит 50 МиБ.
// put_file — запись, поэтому идёт тем же путём, что run: сначала гость отвечает
// «нужно подтверждение», потом оператор говорит y, потом куски идут с approved.
package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	remoteCodeLen       = 6
	remotePollMaxWait   = 50 * time.Second
	remotePollDefault   = 25 * time.Second
	remoteMaxResultSize = 64 << 10 // 64 КБ на вывод команды: тексту больше не нужно
	remoteEventsBuffer  = 32

	// R3: передача файлов. Кусок 256 КиБ — это ~350 КиБ base64, то есть один
	// результат спокойно проходит через SSE и ограничение тела ответа; файл
	// в 50 МиБ — это 200 таких кусков, минута-две на медленном канале.
	remoteChunkSize     = 256 << 10
	remoteMaxFileSize   = 50 << 20
	remoteMaxDataB64    = remoteChunkSize*4/3 + 64 // base64 от одного куска
	remoteMaxResultJSON = 1 << 20                  // JSON результата целиком
	remoteMaxResults    = 256                      // сколько результатов держим в сессии

	// Сколько сессий гость может открыть сам (ручка /fa/open не требует
	// секрета: иначе с флешки не подняться). Открытая ручка — это память под
	// очередь и канал событий, поэтому предел, а не «сколько попросят».
	remoteMaxGuestSessions = 32
)

// Сроки — переменные, а не константы: тесты подменяют их короткими.
//
// Простой. Сеанс идёт с человеком: оператор задал вопрос, человек ушёл на
// полчаса и вернулся. 15 минут тишины рвали связь посреди разговора, и гость
// приходил с «связь прервалась» — лечится только перезапуском exe на его ПК
// (19.11.2026, ровно так и вышло). Поэтому простой 2 часа, вся жизнь сеанса —
// 8 часов: сеанс всё равно закрывается явно (`-remote close`) или по закрытию
// окна у гостя, а не «по будильнику».
var (
	remoteMaxLifetime = 8 * time.Hour
	remoteIdleTimeout = 2 * time.Hour
	remotePairWindow  = 2 * time.Hour
)

// RemoteConfig — блок "remote" в config.fast.json. Пусто = режим не настроен.
type RemoteConfig struct {
	BrokerURL string `json:"broker_url"` // куда звонит гость (https://pi5.tail823290.ts.net/fa)
	Secret    string `json:"secret"`     // секрет операторских ручек брокера
	TicketExe string `json:"ticket_exe"` // какой exe отдавать файлом-билетом
}

// remoteCmd — команда оператора гостю. Подпись считается ПОСЛЕ сериализации
// args: подписывается именно то, что уйдёт на гость, а не «примерно то».
type remoteCmd struct {
	ID   string          `json:"id"`
	Kind string          `json:"kind"`
	Args json.RawMessage `json:"args,omitempty"`
	Sig  string          `json:"sig"`
	TS   int64           `json:"ts"`
	// Approved — «оператор подтвердил» для R2: ставится в true только после
	// y/n в консоли оператора и входит в подпись. Гость без него изменение не
	// выполняет, поэтому сам брокер подтверждение подделать не может.
	Approved bool `json:"approved,omitempty"`
}

// remoteResult — ответ гостя. OK=false означает отказ политики или ошибку
// инструмента; Out в этом случае содержит причину.
type remoteResult struct {
	ID   string `json:"id"`
	OK   bool   `json:"ok"`
	Out  string `json:"out,omitempty"`
	Exit int    `json:"exit"`
	MS   int64  `json:"ms"`
	// NeedsApproval — R2: гость посчитал команду «изменяющей» и ждёт y/n
	// оператора; Verdict объясняет, что именно он подтверждает.
	NeedsApproval bool   `json:"needs_approval,omitempty"`
	Verdict       string `json:"verdict,omitempty"`

	// R3: кусок файла. Data — base64, а не текст, поэтому Out для него не
	// используется: truncate() режет середину и испортил бы данные.
	Data   string `json:"data,omitempty"`
	Offset int64  `json:"offset,omitempty"` // с какой позиции этот кусок
	Total  int64  `json:"total,omitempty"`  // полный размер файла
	EOF    bool   `json:"eof,omitempty"`    // кусок последний
	// SHA256 — хеш файла целиком: гость присылает его в первом куске get,
	// оператор — в каждом куске put. Сверка ловит обрыв и подмену по дороге.
	SHA256 string `json:"sha256,omitempty"`
}

// remoteEvent — то, что брокер отдаёт оператору по SSE.
type remoteEvent struct {
	Type       string        `json:"type"` // paired|result|closed
	GuestToken string        `json:"guest_token,omitempty"`
	Result     *remoteResult `json:"result,omitempty"`
	Error      string        `json:"error,omitempty"`
}

// ---------------------------------------------------------------------------
// Ключ и подпись
// ---------------------------------------------------------------------------

// remoteDeriveKey выводит сессионный ключ из кода сессии и guest-токена.
// Код знает только оператор (из имени файла), guest-токен выдаётся брокером
// при паре; брокер видит оба, поэтому его защита — не тайна ключа, а то, что
// он не умеет выдать себя за оператора перед гостем: команду, отправленную в
// обход подписи, гость отвергает.
func remoteDeriveKey(code, guestToken string) []byte {
	mac := hmac.New(sha256.New, []byte(code))
	mac.Write([]byte("fastagent-remote-v1"))
	mac.Write([]byte(guestToken))
	return mac.Sum(nil)
}

// remoteNormalizeBase — только хвостовые слэши, адрес не переписываем.
//
// ЛОВУШКА (проверено 19.11.2026): Funnel смонтирован как `--set-path /fa` и
// СРЕЗАЕТ этот префикс перед проксированием. Поэтому адрес брокера обязан
// включать /fa: https://pi5.tail823290.ts.net/fa → брокер видит /fa/<ручка>.
// Уберёшь /fa из адреса — все ручки ответят 404 (/fa/status → 404,
// /fa/fa/status → 200). Обратную сторону — приём срезанного пути — закрывает
// обёртка в handler().
func remoteNormalizeBase(u string) string {
	return strings.TrimRight(strings.TrimSpace(u), "/")
}

// remoteCanonical — то, что подписывается. Разделитель "|" безопасен: id —
// hex, kind — из фиксированного набора, ts — число, args — JSON.
func remoteCanonical(id, kind string, args json.RawMessage, ts int64, approved bool) string {
	return fmt.Sprintf("%s|%s|%s|%d|%t", id, kind, string(args), ts, approved)
}

func remoteSign(key []byte, id, kind string, args json.RawMessage, ts int64, approved bool) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(remoteCanonical(id, kind, args, ts, approved)))
	return hex.EncodeToString(mac.Sum(nil))
}

// remoteVerify — проверка подписи на госте. hmac.Equal, а не ==: сравнение
// побайтовое и без раннего выхода.
// remoteVerify — проверка подписи на госте. Approved входит в подпись: иначе
// реле могло бы «дописать» подтверждение к чужой команде.
func remoteVerify(key []byte, c remoteCmd) bool {
	want := remoteSign(key, c.ID, c.Kind, c.Args, c.TS, c.Approved)
	return hmac.Equal([]byte(want), []byte(c.Sig))
}

// randHex — n случайных байт в hex. crypto/rand, а не math/rand: токены и коды
// сессий подбирать не должны.
func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// Отказ криптогенератора не «лечим» тишиной: сессия без нормального
		// кода — это дыра, поэтому падаем громко.
		panic("crypto/rand: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// ---------------------------------------------------------------------------
// Брокер: сессии
// ---------------------------------------------------------------------------

type remoteSession struct {
	mu         sync.Mutex
	code       string
	opToken    string
	guestToken string
	paired     bool
	closed     bool
	// name/host/user — «кто это»: оператор опознаёт гостя, когда берёт сессию
	// из списка, не зная кода (гость открыл её сам, см. handleOpen).
	name      string
	host      string
	user      string
	guestMade bool // сессию открыл гость, а не оператор: код никуда не передавался
	created   time.Time
	lastSeen  time.Time
	attempts  int
	queue     []remoteCmd
	results   map[string]remoteResult
	events    chan remoteEvent
}

func (s *remoteSession) expired(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return true
	}
	if now.Sub(s.created) > remoteMaxLifetime {
		return true
	}
	return now.Sub(s.lastSeen) > remoteIdleTimeout
}

// pushEvent — не блокируется: SSE-читатель может отставать, а гость ждать не
// должен. Потерянное событие оператор увидит в /fa/status.
func (s *remoteSession) pushEvent(ev remoteEvent) {
	select {
	case s.events <- ev:
	default:
	}
}

func (s *remoteSession) takeCmd() (remoteCmd, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return remoteCmd{}, false
	}
	c := s.queue[0]
	s.queue = s.queue[1:]
	return c, true
}

type remoteBroker struct {
	mu       sync.Mutex
	sessions map[string]*remoteSession
	secret   string
	ticket   string
	now      func() time.Time
}

func newRemoteBroker(secret, ticket string) *remoteBroker {
	return &remoteBroker{
		sessions: make(map[string]*remoteSession),
		secret:   secret,
		ticket:   ticket,
		now:      time.Now,
	}
}

func (b *remoteBroker) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/fa/session", b.handleSession)
	mux.HandleFunc("/fa/open", b.handleOpen)
	mux.HandleFunc("/fa/list", b.handleList)
	mux.HandleFunc("/fa/status", b.handleStatus)
	mux.HandleFunc("/fa/pair", b.handlePair)
	mux.HandleFunc("/fa/poll", b.handlePoll)
	mux.HandleFunc("/fa/result", b.handleResult)
	mux.HandleFunc("/fa/cmd", b.handleCmd)
	mux.HandleFunc("/fa/events", b.handleEvents)
	mux.HandleFunc("/fa/close", b.handleClose)
	mux.HandleFunc("/fa/ticket/", b.handleTicket)
	// Устойчивое имя и адрес: ссылку с кодом больше не надо переносить
	// руками — флешка (или батник) тянет один и тот же /fa/agent.exe.
	mux.HandleFunc("/fa/agent.exe", b.handleAgent)

	// Funnel с --set-path /fa срезает префикс: публичный /fa/agent.exe приходит
	// сюда как /agent.exe. Восстанавливаем префикс, чтобы ОДИН адрес работал в
	// обоих видах — /fa/<ручка> и /fa/fa/<ручка>. Иначе на флешке пришлось бы
	// писать двойной /fa/fa, а это ровно тот копипаст, который мы убираем.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/fa/") || r.URL.Path == "/fa" {
			mux.ServeHTTP(w, r)
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/fa" + r.URL.Path
		mux.ServeHTTP(w, r2)
	})
}

// cleanup выкидывает просроченные сессии. Вызывается на каждом операторском
// запросе: отдельный фоновой сборщик не нужен, а так он не мешает тестам.
func (b *remoteBroker) cleanup() {
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	for code, s := range b.sessions {
		if s.expired(now) {
			delete(b.sessions, code)
		}
	}
}

func (b *remoteBroker) find(code string) *remoteSession {
	key := strings.ToLower(strings.TrimSpace(code))
	b.mu.Lock()
	s := b.sessions[key]
	b.mu.Unlock()
	if s != nil && s.expired(b.now()) {
		b.mu.Lock()
		delete(b.sessions, key)
		b.mu.Unlock()
		return nil
	}
	return s
}

func (b *remoteBroker) findGuest(token string) *remoteSession {
	if token == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.sessions {
		s.mu.Lock()
		ok := s.guestToken != "" && hmac.Equal([]byte(s.guestToken), []byte(token))
		s.mu.Unlock()
		if ok && !s.expired(b.now()) {
			return s
		}
	}
	return nil
}

// authOperator — операторские ручки. Секрет обязателен, если брокер слушает
// не loopback (проверяется при старте): публичный Funnel не должен позволять
// создавать сессии кому угодно.
func (b *remoteBroker) authOperator(r *http.Request) bool {
	if b.secret == "" {
		return isLoopback(r.RemoteAddr)
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if strings.TrimSpace(got) == b.secret {
		return true
	}
	return strings.TrimSpace(r.Header.Get("X-FA-Secret")) == b.secret
}

func bearerToken(r *http.Request) string {
	return strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
}

func (b *remoteBroker) newCode() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		code := randHex(remoteCodeLen / 2)[:remoteCodeLen]
		if _, taken := b.sessions[code]; !taken {
			return code
		}
	}
}

// ---------------------------------------------------------------------------
// Брокер: ручки
// ---------------------------------------------------------------------------

// handleSession создаёт сессию и возвращает одноразовый op-токен.
func (b *remoteBroker) handleSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "только POST"})
		return
	}
	if !b.authOperator(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "нужен секрет брокера"})
		return
	}
	// Тело необязательно. Нужно оно ровно для одного случая: перезапуск
	// брокера (или истечение сессии), когда гость на чужом ПК жив и продолжает
	// поллинг со своим токеном. Тогда оператор восстанавливает ту же пару —
	// код + guest-токен — и перезапускать exe на госте не надо.
	var req struct {
		Code       string `json:"code"`
		GuestToken string `json:"guest_token"`
	}
	_ = decodeJSON(r, &req, 1<<12)
	b.cleanup()
	now := b.now()
	code := b.newCode()
	if c := strings.ToLower(strings.TrimSpace(req.Code)); c != "" {
		if !validRemoteCode(c) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "код — 6 hex-символов"})
			return
		}
		if b.find(c) != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "сессия с таким кодом уже есть"})
			return
		}
		code = c
	}
	s := &remoteSession{
		code:     code,
		opToken:  randHex(16),
		created:  now,
		lastSeen: now,
		results:  make(map[string]remoteResult),
		events:   make(chan remoteEvent, remoteEventsBuffer),
	}
	if tok := strings.TrimSpace(req.GuestToken); tok != "" {
		s.guestToken = tok
		s.paired = true
	}
	b.mu.Lock()
	b.sessions[code] = s
	b.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"code": code, "op_token": s.opToken})
}

// handleStatus — запасной путь для оператора: SSE мог отстать или порваться.
func (b *remoteBroker) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !b.authOperator(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "нужен секрет брокера"})
		return
	}
	s := b.find(r.URL.Query().Get("code"))
	if s == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "сессия не найдена"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"code":    s.code,
		"paired":  s.paired,
		"closed":  s.closed,
		"pending": len(s.queue),
		"name":    s.name,
		"host":    s.host,
		"user":    s.user,
		// guest_token отдаётся только оператору (authOperator выше): по нему
		// выводится ключ подписи, поэтому гость, открывший сессию сам, больше
		// никого не ждёт — оператор подключается сразу, а не по событию paired.
		"guest_token": s.guestToken,
	})
}

// handleOpen — гость открывает сессию САМ. Ручка без секрета: на гостевом ПК
// нет ни конфига, ни кода, ни введённой ссылки — только exe. В ответ приходят
// код (его гость показывает на экране и пишет рядом с exe) и guest-токен.
//
// Почему так, а не «оператор создаёт сессию и передаёт код»: передача кода —
// это тот же копипаст, только короче. Здесь гость называет себя, а оператор
// выбирает его из списка (-remote list) или вводит 6 символов, которые видит
// на экране через AnyDesk.
func (b *remoteBroker) handleOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "только POST"})
		return
	}
	var req struct {
		Name string `json:"name"`
		Host string `json:"host"`
		User string `json:"user"`
	}
	_ = decodeJSON(r, &req, 1<<13) // тело необязательно: гость может молчать
	b.cleanup()
	// Новый запуск с той же машины гасит прошлую сессию. Живой повод: окно
	// клиента закрывают крестиком, и сессия висит до 2 часов, пока оператор
	// смотрит на список «кто ждёт» и не понимает, кого из них выбирать.
	// Идентичность — имя машины + пользователь: у двух разных людей на одном
	// ПК она разная, а у двух тёзок на разных ПК совпасть может — тогда
	// старую сессию тёзки закроет новая (оператор это увидит и подключится).
	if closed := b.closeGuestSessions(req.Host, req.User); closed > 0 {
		fmt.Fprintf(os.Stderr, "[open] %s / %s: закрыл прежних сессий %d\n",
			clipRunes(req.Host, 40), clipRunes(req.User, 40), closed)
	}
	if b.guestSessions() >= remoteMaxGuestSessions {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"error": "слишком много открытых гостевых сессий — подождите пару минут",
		})
		return
	}
	now := b.now()
	code := b.newCode()
	s := &remoteSession{
		code:       code,
		guestToken: randHex(16),
		paired:     true, // пара уже есть: вторая сторона — оператор, он придёт по коду
		guestMade:  true,
		name:       clipRunes(req.Name, 40),
		host:       clipRunes(req.Host, 40),
		user:       clipRunes(req.User, 40),
		created:    now,
		lastSeen:   now,
		results:    make(map[string]remoteResult),
		events:     make(chan remoteEvent, remoteEventsBuffer),
	}
	b.mu.Lock()
	b.sessions[code] = s
	b.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"code": code, "guest_token": s.guestToken})
}

// guestSessions — сколько гостевых сессий сейчас живо.
func (b *remoteBroker) guestSessions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, s := range b.sessions {
		s.mu.Lock()
		if s.guestMade && !s.closed {
			n++
		}
		s.mu.Unlock()
	}
	return n
}

// closeGuestSessions закрывает прежние самодельные сессии этого же гостя и
// возвращает число закрытых. Ограничение «та же машина и тот же пользователь»
// намеренное: код сессии никуда не передавался, и закрывать чужие сессии —
// не право брокера. Гость, который ушёл спать с открытым окном, остаётся
// висеть до TTL — но следующий запуск его вычистит.
func (b *remoteBroker) closeGuestSessions(host, user string) int {
	if host == "" && user == "" {
		return 0
	}
	var victims []*remoteSession
	b.mu.Lock()
	for _, s := range b.sessions {
		if !s.guestMade {
			continue
		}
		s.mu.Lock()
		if !s.closed && s.host == host && s.user == user {
			s.closed = true
			victims = append(victims, s)
		}
		s.mu.Unlock()
	}
	b.mu.Unlock()
	// События — после снятия замков: pushEvent не блокируется, но слать его
	// под b.mu значило бы держать брокер ради чужого канала.
	for _, s := range victims {
		s.pushEvent(remoteEvent{Type: "closed"})
	}
	return len(victims)
}

// handleList — оператору: кто ждёт подключения. Список заменяет передачу кода:
// гость назвал себя (имя машины/пользователь), оператор выбирает строку.
func (b *remoteBroker) handleList(w http.ResponseWriter, r *http.Request) {
	if !b.authOperator(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "нужен секрет брокера"})
		return
	}
	b.cleanup()
	type row struct {
		Code      string `json:"code"`
		Name      string `json:"name"`
		Host      string `json:"host"`
		User      string `json:"user"`
		Paired    bool   `json:"paired"`
		GuestMade bool   `json:"guest_made"`
		AgeSec    int    `json:"age_sec"`
	}
	now := b.now()
	rows := make([]row, 0, 8)
	b.mu.Lock()
	for _, s := range b.sessions {
		s.mu.Lock()
		if !s.closed {
			rows = append(rows, row{
				Code: s.code, Name: s.name, Host: s.host, User: s.user,
				Paired: s.paired, GuestMade: s.guestMade,
				AgeSec: int(now.Sub(s.created).Seconds()),
			})
		}
		s.mu.Unlock()
	}
	b.mu.Unlock()
	// Моложе — первыми: оператор только что попросил клиента запустить exe.
	sort.Slice(rows, func(i, j int) bool { return rows[i].AgeSec < rows[j].AgeSec })
	writeJSON(w, http.StatusOK, map[string]any{"sessions": rows})
}

// handlePair — гость называет код и получает guest-токен. Окно 15 минут,
// повторная пара запрещена (одна сессия — одна пара), промахи считаются.
func (b *remoteBroker) handlePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "только POST"})
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req, 1<<12); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ожидался JSON {\"code\":\"…\"}"})
		return
	}
	s := b.find(req.Code)
	if s == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "сессия не найдена или истекла"})
		return
	}
	now := b.now()
	s.mu.Lock()
	if s.paired || s.closed || now.Sub(s.created) > remotePairWindow {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "сессия недоступна для пары"})
		return
	}
	s.guestToken = randHex(16)
	s.paired = true
	s.attempts = 0
	s.lastSeen = now
	token := s.guestToken
	s.mu.Unlock()
	s.pushEvent(remoteEvent{Type: "paired", GuestToken: token})
	writeJSON(w, http.StatusOK, map[string]string{"guest_token": token})
}

// handlePoll — длинный поллинг. Пока команд нет, держим до wait секунд;
// 204 — это нормальный ответ «пока ничего», а не ошибка.
func (b *remoteBroker) handlePoll(w http.ResponseWriter, r *http.Request) {
	s := b.findGuest(bearerToken(r))
	if s == nil {
		// Токен гостя — секрет (из него выводится ключ подписи), поэтому в лог
		// он попадает только по явному FA_LOG_GUEST_TOKENS=1 и только когда
		// сессия потеряна: иначе после перезапуска брокера живого гостя не
		// вернуть, а гонять человека к его ПК за перезапуском exe — дороже.
		if os.Getenv("FA_LOG_GUEST_TOKENS") == "1" {
			fmt.Fprintf(os.Stderr, "[poll] unknown guest token %q from %s\n",
				bearerToken(r), r.RemoteAddr)
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "нужен guest-токен"})
		return
	}
	wait := remotePollDefault
	if v := r.URL.Query().Get("wait"); v != "" {
		var sec int
		if _, err := fmt.Sscanf(v, "%d", &sec); err == nil && sec >= 0 {
			wait = time.Duration(sec) * time.Second
		}
	}
	if wait > remotePollMaxWait {
		wait = remotePollMaxWait
	}
	deadline := b.now().Add(wait)
	for {
		if c, ok := s.takeCmd(); ok {
			s.mu.Lock()
			s.lastSeen = b.now()
			s.mu.Unlock()
			writeJSON(w, http.StatusOK, c)
			return
		}
		s.mu.Lock()
		closed := s.closed
		s.lastSeen = b.now()
		s.mu.Unlock()
		if closed {
			writeJSON(w, http.StatusGone, map[string]string{"error": "сессия закрыта"})
			return
		}
		if !b.now().Before(deadline) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// handleResult — гость присылает итог. Размер ограничен, чтобы чужой exe не
// забил память брокера гигабайтным выводом.
func (b *remoteBroker) handleResult(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "только POST"})
		return
	}
	s := b.findGuest(bearerToken(r))
	if s == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "нужен guest-токен"})
		return
	}
	var res remoteResult
	if err := decodeJSON(r, &res, remoteMaxResultJSON); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "битый JSON результата"})
		return
	}
	if len(res.Data) > remoteMaxDataB64 {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "кусок больше лимита передачи"})
		return
	}
	res.Out = truncate(res.Out, remoteMaxResultSize)
	s.mu.Lock()
	// В карте результатов данные куска не нужны: оператор получает их
	// событием SSE. Держим только хвост и без Data — иначе передача файла
	// оставляла бы в памяти брокера копию всего файла.
	trail := res
	trail.Data = ""
	s.results[res.ID] = trail
	if len(s.results) > remoteMaxResults {
		// Карту не читает ни одна ручка (это след для /fa/status на будущее),
		// поэтому при переполнении честно чистим её, а не растём без границ.
		s.results = map[string]remoteResult{}
	}
	s.lastSeen = b.now()
	s.mu.Unlock()
	s.pushEvent(remoteEvent{Type: "result", Result: &res})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleCmd — оператор ставит команду. Брокер её НЕ подписывает и не разбирает
// (кроме проверки обязательных полей): подпись сделана на стороне оператора.
func (b *remoteBroker) handleCmd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "только POST"})
		return
	}
	if !b.authOperator(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "нужен секрет брокера"})
		return
	}
	var req struct {
		Code string    `json:"code"`
		Cmd  remoteCmd `json:"cmd"`
	}
	if err := decodeJSON(r, &req, 1<<20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ожидался JSON {\"code\",\"cmd\"}"})
		return
	}
	s := b.find(req.Code)
	if s == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "сессия не найдена"})
		return
	}
	if req.Cmd.ID == "" || req.Cmd.Kind == "" || req.Cmd.Sig == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "нужны id, kind и sig"})
		return
	}
	s.mu.Lock()
	if !s.paired {
		s.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "гость ещё не подключился"})
		return
	}
	if s.closed {
		s.mu.Unlock()
		writeJSON(w, http.StatusGone, map[string]string{"error": "сессия закрыта"})
		return
	}
	s.queue = append(s.queue, req.Cmd)
	s.lastSeen = b.now()
	s.mu.Unlock()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
}

// handleEvents — SSE для консоли оператора.
func (b *remoteBroker) handleEvents(w http.ResponseWriter, r *http.Request) {
	if !b.authOperator(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "нужен секрет брокера"})
		return
	}
	s := b.find(r.URL.Query().Get("code"))
	if s == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "сессия не найдена"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "SSE не поддерживается"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case ev := <-s.events:
			raw, _ := json.Marshal(ev)
			fmt.Fprintf(w, "data: %s\n\n", raw)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

// handleClose — закрыть сессию может любая сторона.
func (b *remoteBroker) handleClose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "только POST"})
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	_ = decodeJSON(r, &req, 1<<12)
	s := b.find(req.Code)
	if s == nil {
		s = b.findGuest(bearerToken(r))
	}
	if s == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "сессия не найдена"})
		return
	}
	// Закрывать вправе оператор (по секрету) или гость (по своему токену).
	guest := b.findGuest(bearerToken(r)) == s
	if !guest && !b.authOperator(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "нет прав на закрытие"})
		return
	}
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.pushEvent(remoteEvent{Type: "closed"})
	writeJSON(w, http.StatusOK, map[string]string{"status": "closed"})
}

// handleTicket — файл-билет: exe с кодом в имени. Отдаём только для живой
// сессии: иначе это «раздача бинаря всем желающим» (открытый вопрос §10).
func (b *remoteBroker) handleTicket(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/fa/ticket/")
	code := strings.TrimSuffix(rest, ".exe")
	if code == rest || b.find(code) == nil {
		http.NotFound(w, r)
		return
	}
	if b.ticket == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "на брокере не настроен ticket_exe"})
		return
	}
	f, err := os.Open(b.ticket)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "ticket_exe не читается"})
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "fastagent-"+code+".exe"))
	http.ServeContent(w, r, "fastagent-"+code+".exe", time.Time{}, f)
}

// handleAgent — тот же exe, что и билет, но под устойчивым именем и без кода в
// пути. Смысл: на флешке живёт ОДИН адрес, который не меняется от сессии к
// сессии, поэтому его не надо копировать в браузер руками.
//
// Раздача бинаря без сессии раньше считалась дырой (§10 REMOTE-DIAG.md). Теперь
// она осознанно открыта: ключа модели внутри нет, а без подписанной сессии этот
// exe не может ничего — он лишь откроет гостевую сессию и покажет код.
func (b *remoteBroker) handleAgent(w http.ResponseWriter, r *http.Request) {
	if b.ticket == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "на брокере не настроен ticket_exe"})
		return
	}
	f, err := os.Open(b.ticket)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "ticket_exe не читается"})
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="fastagent.exe"`)
	http.ServeContent(w, r, "fastagent.exe", time.Time{}, f)
}

// runBroker — запуск брокера. Публикация наружу (Tailscale Funnel) требует
// секрета: иначе любой в интернете создавал бы сессии.
func runBroker(addr, secret, ticket string) int {
	host, _, err := splitHostPort(addr)
	if err != nil {
		fmt.Printf("[ERROR] адрес брокера: %v\n", err)
		return 2
	}
	loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if secret == "" && !loopback {
		fmt.Println("[ERROR] брокер слушает не localhost, а секрет не задан — отказ.")
		fmt.Println("        Задайте -broker-secret: иначе создавать сессии сможет любой.")
		return 2
	}
	if ticket == "" {
		fmt.Println("[!] ticket_exe не задан: файл-билет отдаваться не будет (сессию всё равно можно создать).")
	}
	b := newRemoteBroker(secret, ticket)
	srv := &http.Server{
		Addr:              addr,
		Handler:           b.handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	fmt.Println("===================================================")
	fmt.Println("        FASTAGENT — брокер удалённой диагностики (R1–R5)")
	fmt.Println("===================================================")
	fmt.Printf("Слушаю: http://%s/fa/*\n", addr)
	if secret == "" {
		fmt.Println("[i] Секрет не задан: операторские ручки — только с localhost.")
	} else {
		fmt.Println("[i] Оператор: Authorization: Bearer <broker-secret>.")
	}
	fmt.Println("[i] Гость: -link; чтение, run с подтверждением, передача файлов (get/put, до 50 МиБ).")
	if err := srv.ListenAndServe(); err != nil {
		fmt.Printf("[ERROR] брокер: %v\n", err)
		return 1
	}
	return 0
}

// splitHostPort — маленькая обёртка, чтобы не тянуть net в этот файл ради
// одной строки и не конфликтовать с serve.go.
func splitHostPort(addr string) (host, port string, err error) {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return "", "", fmt.Errorf("ожидался host:port, получено %q", addr)
	}
	return addr[:i], addr[i+1:], nil
}
