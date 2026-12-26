package user

import (
	"database/sql"
	"errors"
	"log"
	"time"

	"github.com/sonastea/hypebot/internal/datastore"
)

type User struct {
	id        int
	UID       string     `json:"uid"`
	Guild_ID  string     `json:"guild_id"`
	CreatedAt *time.Time `json:"createdAt,omitempty"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

type UserStore interface {
	Find(guild_id string, user_id string) bool
	Add(user User)
	GetThemesong(guild_id string, user_id string) (filePath string, ok bool)
	GetTotalServed() (uint64, bool)
}

type Store struct {
	datastore.BaseStore
}

var _ UserStore = &Store{}

func NewUserStore(store datastore.BaseStore) *Store {
	return &Store{BaseStore: store}
}

func (us *Store) Find(guild_id string, user_id string) bool {
	err := us.DB().QueryRow("SELECT UID from User WHERE guild_id = ? AND UID = ?;",
		guild_id, user_id).Scan(&user_id)
	return err == nil
}

func (us *Store) Add(user User) {
	// Existing databases have no unique constraint on (guild_id, UID).
	_, err := us.DB().Exec(`INSERT INTO User (guild_id, UID)
		SELECT ?1, ?2 WHERE NOT EXISTS (SELECT 1 FROM User WHERE guild_id = ?1 AND UID = ?2)`,
		user.Guild_ID, user.UID)
	if err != nil {
		log.Println(err)
	}
}

func (us *Store) GetThemesong(guild_id string, user_id string) (filePath string, ok bool) {
	err := us.DB().QueryRow("SELECT Filepath from Themesong Where Themesong.guild_id = ? AND Themesong.user_id = ?;",
		guild_id, user_id).Scan(&filePath)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Println(err)
		}
		return "", false
	}

	return filePath, true
}

func (us *Store) GetTotalServed() (uint64, bool) {
	var totalUsers uint64

	err := us.DB().QueryRow("SELECT COUNT(*) FROM (SELECT DISTINCT guild_id, UID FROM User)").Scan(&totalUsers)
	switch {
	case err != nil:
		log.Println(err)
		return 0, false
	default:
		return totalUsers, true
	}
}
