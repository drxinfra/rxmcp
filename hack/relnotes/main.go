// relnotes достаёт из CHANGELOG.md описание выпуска для GitHub и файл security.txt для зеркала.
//
//	go run ./hack/relnotes v0.21.0      текст выпуска; нет записи — ошибка, и релиз не публикуется
//	go run ./hack/relnotes -security    последний выпуск, который закрывает уязвимость
package main

import (
	"fmt"
	"os"

	"github.com/drxinfra/rxmcp/internal/changelog"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "relnotes:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("нужен один аргумент: версия или -security")
	}
	b, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		return err
	}
	log, err := changelog.Parse(string(b))
	if err != nil {
		return err
	}
	if args[0] == "-security" {
		fmt.Println(log.LastSecurity())
		return nil
	}
	for _, e := range log {
		if e.Version != args[0] {
			continue
		}
		if e.Security {
			fmt.Print("**Выпуск закрывает уязвимость, обновитесь сразу.**\n\n")
		}
		fmt.Println(e.Summary)
		if e.Body != "" {
			fmt.Printf("\n%s\n", e.Body)
		}
		fmt.Printf("\nОбновить: `rxmcp update`, затем перезапустить ИИ-клиент. Все выпуски: https://github.com/drxinfra/rxmcp/blob/main/CHANGELOG.md\n")
		return nil
	}
	return fmt.Errorf("в CHANGELOG.md нет записи о %s", args[0])
}
