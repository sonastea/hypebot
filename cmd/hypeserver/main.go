package main

import (
	"log"
	"time"

	"github.com/sonastea/hypebot/internal/database"
	"github.com/sonastea/hypebot/internal/datastore"
	"github.com/sonastea/hypebot/internal/datastore/guild"
	"github.com/sonastea/hypebot/internal/datastore/user"
	"github.com/sonastea/hypebot/internal/hypeserver"
)

func main() {
	db, err := database.OpenReader(database.Path())
	if err != nil {
		log.Fatalln(err)
	}

	defer db.Close()
	// Compose can start the reader before the bot has created the database.
	deadline := time.Now().Add(30 * time.Second)
	for {
		var ready int
		err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM DailyGuildStats)").Scan(&ready)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			log.Fatalf("waiting for HypeBot migrations: %v", err)
		}
		time.Sleep(time.Second)
	}
	store, err := datastore.New(db)
	if err != nil {
		log.Fatalln(err)
	}

	gs := guild.NewGuildStore(store)
	us := user.NewUserStore(store)

	hs, err := hypeserver.NewHypeServer(gs, us)
	if err != nil {
		log.Fatalln(err)
	}

	srvChan := hs.Run()

	<-srvChan
	if err := hs.Stop(srvChan); err != nil {
		log.Fatalln(err)
	}
}
