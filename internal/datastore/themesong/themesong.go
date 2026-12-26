package themesong

import (
	"database/sql"
	"errors"
	"log"
)

type Themesong struct {
	id       int
	Guild_ID string `json:"guild_id"`
	User_ID  string `json:"user_id"`
	Filepath string `json:"filepath"`
}

var (
	SONG_ADDED_SUCCESS   = "Added themesong ✅"
	SONG_ADDED_FAIL      = "Error adding themesong ⚠️"
	SONG_REMOVED_SUCCESS = "Removed themesong ❌"
	SONG_REMOVED_FAIL    = "Error removing themesong ⚠️"
	SONG_UPDATED_SUCCESS = "Updated themesong ✅"
	SONG_UPDATED_FAIL    = "Error updating themesong ⚠️"
)

type rowQuerier interface {
	QueryRow(string, ...any) *sql.Row
}

// Lookup uses the newest nonempty path in legacy databases with duplicates.
// A blank row still counts as an existing row for update and removal.
func Lookup(db rowQuerier, guildID, userID string) (string, error) {
	var path string
	err := db.QueryRow(`SELECT COALESCE(Filepath, '') FROM Themesong
		WHERE guild_id = ? AND user_id = ?
		ORDER BY Filepath <> '' DESC, id DESC LIMIT 1`, guildID, userID).Scan(&path)
	return path, err
}

// Change replaces a song, or clears it if path is empty. The caller may
// discard the previous file only after the transaction has committed.
func Change(db *sql.DB, guildID, userID, path string) (previous, message string, err error) {
	failure := SONG_ADDED_FAIL
	if path == "" {
		failure = SONG_REMOVED_FAIL
	}
	tx, err := db.Begin()
	if err != nil {
		return "", failure, err
	}
	defer tx.Rollback()

	previous, err = Lookup(tx, guildID, userID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if path == "" {
			return "", "You have not set a themesong with HypeBot.", nil
		}
		message = SONG_ADDED_SUCCESS
		_, err = tx.Exec("INSERT INTO Themesong (guild_id, user_id, Filepath) VALUES (?, ?, ?)", guildID, userID, path)
	case err != nil:
		return "", failure, err
	case path == "":
		message = SONG_REMOVED_SUCCESS
		_, err = tx.Exec("DELETE FROM Themesong WHERE guild_id = ? AND user_id = ?", guildID, userID)
	default:
		failure, message = SONG_UPDATED_FAIL, SONG_UPDATED_SUCCESS
		_, err = tx.Exec("UPDATE Themesong SET Filepath = ? WHERE guild_id = ? AND user_id = ?", path, guildID, userID)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return "", failure, err
	}
	log.Printf("%v for Guild:%v - User:%v", message, guildID, userID)
	return previous, message, nil
}
