package usage

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func at(s *Store, d string) {
	t, _ := time.Parse(day, d)
	s.now = func() time.Time { return t }
}

func TestAddFlushLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rxmcp")
	s := Open(dir)
	at(s, "2026-12-28")
	s.Add("rx_ticket", false)
	s.Add("rx_ticket", true)
	s.Client("claude-ai\n`x`")
	if d, _ := s.Load(); d.Days["2026-12-28"]["rx_ticket"] != (Count{2, 1}) {
		t.Errorf("до записи: %+v", d)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	at(s, "2026-12-29")
	s.Add("rx_ticket", false)
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	d := Open(dir).Snapshot()
	if d.UsedDays != 2 || d.LastDay != "2026-12-29" || d.Days["2026-12-28"]["rx_ticket"] != (Count{2, 1}) || d.Clients["claude-aix"] != "2026-12-28" {
		t.Errorf("%+v", d)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(s.Path()); st.Mode().Perm() != 0o600 {
			t.Errorf("права %v", st.Mode())
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 1 {
		t.Errorf("лишние файлы: %v", left)
	}
	// Старше Keep дней удаляется, счётчик дней остаётся.
	at(s, "2027-06-01")
	s.Add("rx_whoami", false)
	s.Flush()
	if d := s.Snapshot(); len(d.Days) != 1 || d.UsedDays != 3 {
		t.Errorf("%+v", d)
	}
}

// Несколько процессов пишут в один файл: вызовы не теряются, разовую отметку берёт один.
func TestManyProcesses(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	var mu sync.Mutex
	claimed := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := Open(dir) // свой Store, как у отдельного процесса
			for range 20 {
				s.Add("rx_ticket", false)
				if err := s.Flush(); err != nil {
					t.Error(err)
				}
			}
			if s.Claim(func(d *Data) bool {
				if d.Asked {
					return false
				}
				d.Asked = true
				return true
			}) {
				mu.Lock()
				claimed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	d := Open(dir).Snapshot()
	n := 0
	for _, tools := range d.Days {
		n += tools["rx_ticket"].Calls
	}
	if n != 160 || claimed != 1 {
		t.Errorf("вызовов %d из 160, отметку взяли %d", n, claimed)
	}
}

func TestLockBrokenFileAndReset(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	lock := s.Path() + ".lock"
	os.WriteFile(lock, nil, 0o600)
	if s.Claim(func(*Data) bool { return true }) {
		t.Error("под чужим замком отметка не ставится")
	}
	// Замок убитого процесса не мешает.
	old := time.Now().Add(-time.Minute)
	os.Chtimes(lock, old, old)
	if !s.Claim(func(d *Data) bool { d.Asked = true; d.Version = "v0.21.0"; return true }) {
		t.Error("старый замок должен сниматься")
	}
	s.Add("rx_ticket", false)
	s.Flush()
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if d := s.Snapshot(); len(d.Days) != 0 || d.UsedDays != 0 || !d.Asked || d.Version != "v0.21.0" {
		t.Errorf("после reset: %+v", d)
	}
	os.WriteFile(s.Path(), []byte("{битый"), 0o600)
	s.Add("rx_ticket", false)
	if err := s.Flush(); err != nil || s.Snapshot().UsedDays != 1 {
		t.Errorf("испорченный файл: %v %+v", err, s.Snapshot())
	}
}

func TestNilStoreAndLongClient(t *testing.T) {
	var s *Store
	s.Add("x", false)
	s.Client("x")
	if s.Flush() != nil || s.Claim(func(*Data) bool { return true }) || s.Snapshot().Asked {
		t.Error("nil должен ничего не делать")
	}
	o := Open(t.TempDir())
	o.Client(strings.Repeat("ж", 200))
	for n := range o.clients {
		if len([]rune(n)) != 60 {
			t.Errorf("длина %d", len([]rune(n)))
		}
	}
}
