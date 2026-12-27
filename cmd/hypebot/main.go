package main

import (
	"log"
	"os"
	"os/signal"

	"github.com/sonastea/hypebot/internal/database"
	"github.com/sonastea/hypebot/internal/hypebot"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--migrate-only" {
		if err := database.Upgrade(database.Path()); err != nil {
			log.Fatal(err)
		}
		log.Print("Database migration and integrity checks complete")
		return
	}
	const ready = "/tmp/hypebot-ready"
	healthcheck := os.Getenv("HYPEBOT_HEALTHCHECK") == "1"
	if healthcheck {
		if err := os.Remove(ready); err != nil && !os.IsNotExist(err) {
			log.Fatal(err)
		}
	}
	db, err := database.GetDBConn()
	if err != nil {
		log.Fatalln(err)
	}

	b, err := hypebot.NewHypeBot(db)
	if err != nil {
		log.Fatalln(err)
	}

	botChan := b.Run()
	if botChan == nil {
		log.Fatal()
	}
	if healthcheck {
		if err := os.WriteFile(ready, nil, 0600); err != nil {
			log.Fatal(err)
		}
		defer os.Remove(ready)
	}

	defer signal.Stop(botChan)

	<-botChan
	log.Println("Received stop signal, shutting down hypebot...")
	if err := b.Stop(); err != nil {
		log.Fatalf("Error while stopping hypebot: %v", err)
	}
}
