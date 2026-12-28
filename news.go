package main

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/drxinfra/rxmcp/internal/auth"
	"github.com/drxinfra/rxmcp/internal/changelog"
	"github.com/drxinfra/rxmcp/internal/config"
	"github.com/drxinfra/rxmcp/internal/update"
	"github.com/drxinfra/rxmcp/internal/usage"
)

//go:embed CHANGELOG.md
var changelogText string

const (
	feedbackTelegram = "https://t.me/drxinfra_bot"
	feedbackMail     = "support@drxinfra.ru"
	feedbackForm     = "https://github.com/drxinfra/rxmcp/issues/new"
	statsDays        = 30
)

// news что изменилось между версиями, для помощника.
func news(from, to string) string {
	log, err := changelog.Parse(changelogText)
	if err != nil {
		return ""
	}
	return log.News(from, to)
}

// changelogCmd: rxmcp changelog [версия | all | --since версия]
func changelogCmd(args []string) error {
	log, err := changelog.Parse(changelogText)
	if err != nil {
		return err
	}
	switch {
	case len(args) == 0:
		// Для человека: своя версия и две до неё, остальное по просьбе.
		n := min(3, len(log))
		fmt.Println(log[:n].Text())
		fmt.Printf("\nЕщё выпусков: %d. Показать: rxmcp changelog all или rxmcp changelog 0.18\n", len(log)-n)
		return nil
	case len(args) == 1 && args[0] == "all":
		fmt.Println(log.Text())
		return nil
	case len(args) == 2 && args[0] == "--since":
		from := "v" + strings.TrimPrefix(args[1], "v")
		if !update.Release(from) {
			return fmt.Errorf("changelog --since: %q не похоже на версию, нужно 0.20.0", args[1])
		}
		if l := log.Between(from, log[0].Version); len(l) > 0 {
			fmt.Println(l.Text())
		}
		return nil
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		l := log.Find(args[0])
		if len(l) == 0 {
			return fmt.Errorf("changelog: выпуска %q нет; все: rxmcp changelog all", args[0])
		}
		fmt.Println(l.Text())
		return nil
	}
	return errors.New("changelog: rxmcp changelog [версия | all | --since версия]")
}

// printNews печатает, что нового, силами только что поставленной версии: текущая о ней не знает.
func printNews(exe, from string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "changelog", "--since", from).Output()
	if err == nil && len(strings.TrimSpace(string(out))) > 0 {
		fmt.Printf("\nЧто нового:\n\n%s\n", strings.TrimSpace(string(out)))
	}
}

// openUsage открывает счётчики перед запуском сервера и отмечает версию, если это первый
// запуск. Каталог, где раньше работала rxmcp до 0.21, получает отметку 0.20.0: тогда
// помощник один раз скажет, что изменилось.
func openUsage(dir string) *usage.Store {
	st := usage.Open(dir)
	if update.Release(version) && st.Snapshot().Version == "" {
		first := version
		if update.Upgraded(dir) {
			first = "v0.20.0"
		}
		st.Claim(func(d *usage.Data) bool {
			if d.Version != "" {
				return false
			}
			d.Version = first
			return true
		})
	}
	return st
}

// statsCmd: rxmcp stats [reset]
func statsCmd(args []string) error {
	st := usage.Open(auth.Dir())
	if len(args) == 1 && args[0] == "reset" {
		if err := st.Reset(); err != nil {
			return err
		}
		fmt.Println("Счётчики стёрты:", st.Path())
		return nil
	}
	if len(args) > 0 {
		return errors.New("stats: rxmcp stats [reset]")
	}
	d, err := st.Load()
	if err != nil {
		return err
	}
	if cfg, err := config.FromEnv(); err == nil && !cfg.Stats {
		fmt.Println("Подсчёт выключен (RXMCP_STATS=0). Включить: rxmcp config unset RXMCP_STATS")
	}
	table := statsTable(d, time.Now())
	if table == "" {
		fmt.Printf("За %d дней вызовов нет.\n", statsDays)
	} else {
		fmt.Printf("Вызовы инструментов за %d дней\n\n%s\n", statsDays, table)
	}
	fmt.Printf("\nСчётчики лежат только здесь: %s\nСтереть: rxmcp stats reset. Не считать: rxmcp config set RXMCP_STATS=0\n", st.Path())
	return nil
}

// statsTable таблица «инструмент, вызовы, ошибки» за последние statsDays дней; пусто, если вызовов нет.
func statsTable(d usage.Data, now time.Time) string {
	old := now.AddDate(0, 0, -statsDays).Format("2006-01-02")
	sum, total, days, width := map[string]usage.Count{}, usage.Count{}, 0, len("всего")
	for day, tools := range d.Days {
		if day <= old {
			continue
		}
		days++
		for t, c := range tools {
			o := sum[t]
			sum[t] = usage.Count{Calls: o.Calls + c.Calls, Errors: o.Errors + c.Errors}
			total.Calls += c.Calls
			total.Errors += c.Errors
			width = max(width, len(t))
		}
	}
	if total.Calls == 0 {
		return ""
	}
	names := make([]string, 0, len(sum))
	for t := range sum {
		names = append(names, t)
	}
	sort.Slice(names, func(i, j int) bool {
		if a, b := sum[names[i]].Calls, sum[names[j]].Calls; a != b {
			return a > b
		}
		return names[i] < names[j]
	})
	var b strings.Builder
	row := func(name string, c usage.Count) {
		fmt.Fprintf(&b, "%-*s %7d", width, name, c.Calls)
		if c.Errors > 0 {
			fmt.Fprintf(&b, "   ошибок %d (%d %%)", c.Errors, (c.Errors*100+c.Calls/2)/c.Calls)
		}
		b.WriteByte('\n')
	}
	for _, t := range names {
		row(t, sum[t])
	}
	row("всего", total)
	fmt.Fprintf(&b, "дней с вызовами: %d", days)
	return b.String()
}

// feedback текст отзыва по частям: у формы GitHub свои поля, в Telegram и письме он одним куском.
type feedback struct {
	Usage, Missing string
	Env            string // версия rxmcp, ОС, ИИ-клиент
	Stats          string // таблица rxmcp stats, если человек её приложил
}

func (f feedback) text() string {
	s := "Для чего использую: " + f.Usage + "\nЧего не хватает: " + f.Missing + "\n\n" + f.Env
	if f.Stats != "" {
		s += "\n\nСчётчики rxmcp stats:\n" + f.Stats
	}
	return s
}

func (f feedback) formURL() string {
	q := url.Values{"template": {"usage.yml"}}
	for k, v := range map[string]string{"usage": f.Usage, "missing": f.Missing, "client": f.Env, "stats": f.Stats} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return feedbackForm + "?" + q.Encode()
}

func (f feedback) mailURL() string {
	// В mailto пробел это %20: плюс почтовые программы показывают плюсом.
	q := url.Values{"subject": {"Отзыв о rxmcp"}, "body": {f.text()}}
	return "mailto:" + feedbackMail + "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
}

// feedbackEnv строка о версии и клиентах. Адреса RX, логина и имени компьютера в ней нет.
func feedbackEnv(d usage.Data) string {
	s := fmt.Sprintf("rxmcp %s, %s/%s", version, runtime.GOOS, runtime.GOARCH)
	names := make([]string, 0, len(d.Clients))
	for n := range d.Clients {
		names = append(names, n)
	}
	if len(names) > 0 {
		sort.Strings(names)
		s += ", ИИ-клиент: " + strings.Join(names, ", ")
	}
	return s
}

// feedbackCmd собирает отзыв, показывает его целиком и открывает то, что выбрал человек.
// Сама команда ничего не отправляет.
func feedbackCmd(args []string) error {
	withStats := false
	for _, a := range args {
		if a != "--stats" {
			return fmt.Errorf("feedback: неизвестный аргумент %q (есть --stats: приложить счётчики)", a)
		}
		withStats = true
	}
	st := usage.Open(auth.Dir())
	d, err := st.Load()
	if err != nil {
		return err
	}
	f := feedback{Env: feedbackEnv(d)}
	table := statsTable(d, time.Now())
	in, tty := bufio.NewReader(os.Stdin), isTTY()
	if tty {
		fmt.Println("Отзыв автору rxmcp. Названия компаний, адреса и фамилии не пишите. Enter пропускает вопрос.")
		f.Usage = ask(in, "Для чего используете", "")
		f.Missing = ask(in, "Чего не хватает или что мешает", "")
		if table != "" && !withStats {
			fmt.Printf("\n%s\n", table)
			withStats = yes(in, "Приложить эти счётчики", false)
		}
	}
	if withStats {
		f.Stats = table
	}
	fmt.Printf("\nВот весь текст, пока он никуда не отправлен:\n\n%s\n\n", f.text())
	if !tty {
		fmt.Printf("Telegram: %s\nФорма на GitHub (видно всем): %s\nПочта: %s\n", feedbackTelegram, f.formURL(), feedbackMail)
		return nil
	}
	// Человек уже здесь, напоминать о команде не нужно.
	st.Claim(func(d *usage.Data) bool { d.Asked = true; return true })
	fmt.Println("Куда отправить: 1 Telegram, 2 форма на GitHub (видно всем), 3 письмо. Enter — никуда.")
	switch ask(in, "Номер", "") {
	case "1":
		if err := copyText(f.text()); err == nil {
			fmt.Println("Текст в буфере обмена, вставьте его в чат:", feedbackTelegram)
		} else {
			fmt.Println("Скопируйте текст выше и вставьте в чат:", feedbackTelegram)
		}
		auth.OpenBrowser(feedbackTelegram)
	case "2":
		fmt.Println("Открываю форму с заполненными полями. Отправит её кнопка Create на странице.")
		auth.OpenBrowser(f.formURL())
	case "3":
		fmt.Println("Открываю письмо на", feedbackMail)
		auth.OpenBrowser(f.mailURL())
	default:
		fmt.Println("Хорошо, ничего не отправлено.")
	}
	return nil
}

// copyText кладёт текст в буфер обмена.
func copyText(s string) error {
	var try [][]string
	data := s
	switch {
	case runtime.GOOS == "darwin":
		try = [][]string{{"pbcopy"}}
	case runtime.GOOS == "windows" || wsl():
		// clip.exe понимает кириллицу только в UTF-16 с меткой порядка байт.
		b := []byte{0xFF, 0xFE}
		for _, u := range utf16.Encode([]rune(s)) {
			b = append(b, byte(u), byte(u>>8))
		}
		data = string(b)
		try = [][]string{{"clip.exe"}, {"/mnt/c/Windows/System32/clip.exe"}}
	default:
		try = [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "-b", "-i"}}
	}
	for _, c := range try {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stdin = strings.NewReader(data)
		// Без UTF-8 в окружении pbcopy принимает кириллицу за MacRoman.
		cmd.Env = append(os.Environ(), "LC_CTYPE=UTF-8")
		return cmd.Run()
	}
	return errors.New("нет команды для записи в буфер обмена")
}
