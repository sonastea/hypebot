package main

import (
	"log"
	"os/signal"

	"github.com/sonastea/hypebot/internal/database"
	"github.com/sonastea/hypebot/internal/hypebot"
)

func main() {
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

	defer signal.Stop(botChan)

	<-botChan
	log.Println("Received stop signal, shutting down hypebot...")
	if err := b.Stop(); err != nil {
		log.Fatalf("Error while stopping hypebot: %v", err)
	}
}
