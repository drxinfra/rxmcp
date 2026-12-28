// Package usage хранит на компьютере пользователя то, что нужно команде `rxmcp stats`:
// сколько раз вызван инструмент и сколько раз он ответил ошибкой. Имён, параметров, тем
// и текстов здесь нет, и отсюда ничего никуда не отправляется.
//
// Рядом лежат две отметки для разовых сообщений: какая версия запускалась в прошлый раз
// и показана ли просьба об отзыве.
package usage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// Keep сколько дней хранить счётчики.
	Keep = 92
	// AskAfter через сколько дней работы один раз спросить отзыв.
	AskAfter = 10

	day        = "2006-01-02"
	maxClients = 10
	flushEvery = 5 * time.Second
	staleLock  = 10 * time.Second
)

// Count вызовы инструмента за день.
type Count struct {
	Calls  int `json:"calls"`
	Errors int `json:"errors,omitempty"`
}

// Data содержимое usage.json.
type Data struct {
	Version  string                      `json:"version,omitempty"`   // версия, о которой пользователь уже знает
	UsedDays int                         `json:"used_days,omitempty"` // в скольких днях был хотя бы один вызов
	LastDay  string                      `json:"last_day,omitempty"`
	Asked    bool                        `json:"asked,omitempty"`   // просьба об отзыве показана
	Clients  map[string]string           `json:"clients,omitempty"` // ИИ-клиент → последний день
	Days     map[string]map[string]Count `json:"days,omitempty"`    // день → инструмент → счётчик
}

// Store счётчики в каталоге настроек. Одним файлом пользуются несколько процессов
// (Claude Desktop, Cursor и по одному на окно), поэтому запись идёт под файлом-замком:
// прочитать, прибавить своё, заменить целиком. nil допустим: ничего не считает.
type Store struct {
	path string
	now  func() time.Time

	mu      sync.Mutex
	pending map[string]map[string]Count
	clients map[string]string
	timer   *time.Timer
	snap    Data // что было в файле при последнем чтении
}

// Open открывает счётчики в каталоге dir. Файла может ещё не быть.
func Open(dir string) *Store {
	s := &Store{path: filepath.Join(dir, "usage.json"), now: time.Now}
	s.snap, _ = s.read()
	return s
}

// Path где лежит файл.
func (s *Store) Path() string { return s.path }

// Load содержимое файла вместе с тем, что ещё не записано.
func (s *Store) Load() (Data, error) {
	d, err := s.read()
	if err != nil {
		return d, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.merge(&d)
	return d, nil
}

// Snapshot то же, но без чтения диска: содержимое на момент последней записи.
func (s *Store) Snapshot() Data {
	if s == nil {
		return Data{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap
}

// Add учитывает вызов инструмента. На диск попадает через несколько секунд одной записью,
// ответ инструмента её не ждёт.
func (s *Store) Add(tool string, failed bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.now().Format(day)
	if s.pending == nil {
		s.pending = map[string]map[string]Count{}
	}
	if s.pending[d] == nil {
		s.pending[d] = map[string]Count{}
	}
	c := s.pending[d][tool]
	c.Calls++
	if failed {
		c.Errors++
	}
	s.pending[d][tool] = c
	if s.timer == nil {
		s.timer = time.AfterFunc(flushEvery, func() { _ = s.Flush() })
	}
}

// Client запоминает название ИИ-клиента: в отзыве оно полезнее всего.
func (s *Store) Client(name string) {
	if s == nil {
		return
	}
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '`' {
			return -1
		}
		return r
	}, name))
	if r := []rune(name); len(r) > 60 {
		name = string(r[:60])
	}
	if name == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clients == nil {
		s.clients = map[string]string{}
	}
	s.clients[name] = s.now().Format(day)
}

// Flush дописывает накопленное в файл. Не вышло — счётчики остаются в памяти до следующего раза.
func (s *Store) Flush() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if len(s.pending) == 0 {
		return nil
	}
	return s.update(2*time.Second, func(*Data) bool { return true })
}

// Claim меняет отметку в файле, если fn согласна (вернула true), и сообщает, вышло ли.
// Замок общий на все процессы, поэтому разовое сообщение покажет только один из них.
func (s *Store) Claim(fn func(*Data) bool) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	agreed := false
	err := s.update(300*time.Millisecond, func(d *Data) bool {
		agreed = fn(d)
		return agreed
	})
	return agreed && err == nil
}

// Reset стирает счётчики. Отметки разовых сообщений остаются: спрашивать второй раз незачем.
func (s *Store) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending, s.clients = nil, nil
	return s.update(2*time.Second, func(d *Data) bool {
		d.Days, d.Clients, d.UsedDays, d.LastDay = nil, nil, 0, ""
		return true
	})
}

// update читает файл под замком, вливает накопленное и записывает. Вызывать под s.mu.
func (s *Store) update(wait time.Duration, fn func(*Data) bool) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	unlock, err := s.lock(wait)
	if err != nil {
		return err
	}
	defer unlock()
	d, err := s.read()
	if err != nil {
		return err
	}
	s.merge(&d)
	if !fn(&d) {
		return nil
	}
	if err := s.write(d); err != nil {
		return err
	}
	s.pending, s.clients, s.snap = nil, nil, d
	return nil
}

func (s *Store) merge(d *Data) {
	if d.Days == nil && len(s.pending) > 0 {
		d.Days = map[string]map[string]Count{}
	}
	for dd, tools := range s.pending {
		if d.Days[dd] == nil {
			d.Days[dd] = map[string]Count{}
		}
		if dd > d.LastDay {
			d.LastDay = dd
			d.UsedDays++
		}
		for t, c := range tools {
			o := d.Days[dd][t]
			d.Days[dd][t] = Count{Calls: o.Calls + c.Calls, Errors: o.Errors + c.Errors}
		}
	}
	old := s.now().AddDate(0, 0, -Keep).Format(day)
	for dd := range d.Days {
		if dd <= old {
			delete(d.Days, dd)
		}
	}
	for n, dd := range s.clients {
		if d.Clients == nil {
			d.Clients = map[string]string{}
		}
		d.Clients[n] = dd
	}
	for len(d.Clients) > maxClients {
		oldest := ""
		for n, dd := range d.Clients {
			if oldest == "" || dd < d.Clients[oldest] {
				oldest = n
			}
		}
		delete(d.Clients, oldest)
	}
}

// read содержимое файла. Нет файла или он испорчен — пусто: счётчики не повод мешать работе.
func (s *Store) read() (Data, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return Data{}, nil
	}
	if err != nil {
		return Data{}, err
	}
	var d Data
	if json.Unmarshal(b, &d) != nil {
		return Data{}, nil
	}
	return d, nil
}

func (s *Store) write(d Data) error {
	b, err := json.MarshalIndent(d, "", " ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), "usage-*.tmp") // права 0600
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// lock берёт файл-замок. Замок старше staleLock остался от убитого процесса: запись занимает
// миллисекунды. Худшее, что случится при ошибке в этой оценке, это потерянный счётчик.
func (s *Store) lock(wait time.Duration) (func(), error) {
	p := s.path + ".lock"
	end := time.Now().Add(wait)
	for {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return func() { _ = os.Remove(p) }, nil
		}
		if time.Now().After(end) {
			return nil, err
		}
		if st, e := os.Stat(p); e == nil && time.Since(st.ModTime()) > staleLock {
			_ = os.Remove(p)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
