package main

import (
	"log"

	"github.com/spaceszone/vpn-server/internal/app"
)

func main() {
	if err := app.Run(); err != nil {
		log.Fatalf("app failed: %v", err)
	}
}
