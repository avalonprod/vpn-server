package main

import (
	"context"
	"flag"
	"log"
	"os"

	"github.com/spaceszone/vpn-server/internal/app"
)

func main() {
	// doctor печатает состояние интеграции и выходит. Нужен там же, где
	// работает сервис: он видит то же окружение и ту же базу.
	doctor := flag.Bool("doctor", false, "print integration diagnostics and exit")
	flag.Parse()

	if *doctor {
		if err := app.Doctor(context.Background(), os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}

	if err := app.Run(); err != nil {
		log.Fatalf("app failed: %v", err)
	}
}
