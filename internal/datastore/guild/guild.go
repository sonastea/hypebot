package guild

import (
	"database/sql"
	"errors"
	"log"

	"github.com/sonastea/hypebot/internal/datastore"
)

type Guild struct {
	id        int
	UID       string `json:"uid"`
	Active    int8   `json:"active"`
	CreatedAt string `json:"createdAt,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type GuildStore interface {
	Add(guild_id string)
	Find(guild_id string) (bool, error)
	Get(guild_id string) *Guild
	Remove(guild_id string)
	GetTotalServed() (uint64, bool)
}

type Store struct {
	datastore.BaseStore
}

var _ GuildStore = &Store{}

func NewGuildStore(store datastore.BaseStore) *Store {
	return &Store{BaseStore: store}
}

const activate = `INSERT INTO Guild (UID) VALUES (?)
		ON CONFLICT(UID) DO UPDATE SET active = 1, UpdatedAt = CURRENT_TIMESTAMP WHERE active = 0`

func (gs *Store) Add(guild_id string) {
	_, err := gs.DB().Exec(activate, guild_id)
	if err != nil {
		log.Println(err)
	}
}

// Reconcile consumes the complete single-shard READY snapshot, including outages.
func (gs *Store) Reconcile(ids map[string]bool) error {
	tx, err := gs.DB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT UID FROM Guild WHERE Active = 1")
	if err != nil {
		return err
	}
	defer rows.Close()
	var missing []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		if !ids[id] {
			missing = append(missing, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range missing {
		if _, err := tx.Exec(deactivate, id); err != nil {
			return err
		}
	}
	for id := range ids {
		if _, err := tx.Exec(activate, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (gs *Store) Find(guild_id string) (bool, error) {
	var found bool
	err := gs.DB().QueryRow("SELECT EXISTS(SELECT 1 FROM Guild WHERE UID = ?)", guild_id).Scan(&found)
	return found, err
}

func (gs *Store) Get(guild_id string) *Guild {
	g := &Guild{}
	err := gs.DB().QueryRow("SELECT UID, Active, CreatedAt, UpdatedAt from Guild Where Guild.UID = ?;", guild_id).
		Scan(&g.UID, &g.Active, &g.CreatedAt, &g.UpdatedAt)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Println(err)
		}
		return nil
	}
	return g
}

const deactivate = `UPDATE Guild SET Active = 0, UpdatedAt = CURRENT_TIMESTAMP WHERE UID = ? AND Active = 1`

func (gs *Store) Remove(guild_id string) {
	_, err := gs.DB().Exec(deactivate, guild_id)
	if err != nil {
		log.Println(err)
	}
}

func (gs *Store) GetTotalServed() (uint64, bool) {
	var totalServers uint64

	err := gs.DB().QueryRow("SELECT COUNT(*) FROM Guild;").Scan(&totalServers)
	switch {
	case err != nil:
		log.Println(err)
		return 0, false
	default:
		return totalServers, true
	}
}
