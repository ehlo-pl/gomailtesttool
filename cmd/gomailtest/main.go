package main

import (
	"log"
	"os"

	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
)

func main() {
	if err := Execute(); err != nil {
		if !quiet.Enabled() {
			log.Println(err)
		}
		os.Exit(1)
	}
}
