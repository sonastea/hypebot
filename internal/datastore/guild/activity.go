package guild

import (
	"context"
	"time"
)

type Outcome int

const (
	Played Outcome = iota
	Failed
	Dropped
)

// Record uses a single UTC instant and transaction even across midnight.
func (gs *Store) Record(id, user string, outcome Outcome, at time.Time) error {
	tx, err := gs.DB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at = at.UTC()
	_, err = tx.Exec(`INSERT INTO DailyGuildStats (GuildID,Day,Plays,Failures,Dropped)
		VALUES (?,?,?,?,?) ON CONFLICT(Day,GuildID) DO UPDATE SET
		Plays=Plays+excluded.Plays, Failures=Failures+excluded.Failures, Dropped=Dropped+excluded.Dropped`,
		id, at.Format(time.DateOnly), outcome == Played, outcome == Failed, outcome == Dropped)
	if err != nil {
		return err
	}
	if outcome == Played {
		when := at.Format(time.DateTime)
		if _, err = tx.Exec(`UPDATE Guild SET PlayCount=PlayCount+1, LastPlayedAt=max(coalesce(LastPlayedAt,''),?) WHERE UID=?`, when, id); err != nil {
			return err
		}
		// Old databases can have multiple rows for the same membership.
		if _, err = tx.Exec(`UPDATE User SET PlayCount=PlayCount+1, LastPlayedAt=max(coalesce(LastPlayedAt,''),?)
			WHERE id=(SELECT min(id) FROM User WHERE guild_id=? AND UID=?)`, when, id, user); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type Activity struct {
	Servers struct {
		Total      int `json:"total"`
		Installed  int `json:"installed"`
		Removed    int `json:"removed"`
		Configured int `json:"configured"`
		Day        int `json:"active_24h"`
		Week       int `json:"active_7d"`
		Month      int `json:"active_30d"`
	} `json:"servers"`
	Users struct {
		Recorded   int `json:"recorded"`
		Unique     int `json:"unique"`
		Configured int `json:"configured"`
	} `json:"users"`
	Songs struct {
		Configured int `json:"configured"`
		Today      int `json:"plays_today"`
		Total      int `json:"plays_total"`
		Failures   int `json:"failures_total"`
		Dropped    int `json:"dropped_total"`
	} `json:"songs"`
}

func (gs *Store) Activity(ctx context.Context) (Activity, error) {
	var a Activity
	s, u, p := &a.Servers, &a.Users, &a.Songs
	err := gs.DB().QueryRowContext(ctx, `
		WITH configured AS (
			SELECT DISTINCT t.guild_id,t.user_id FROM Themesong t
			JOIN Guild g ON g.UID=t.guild_id WHERE g.Active=1 AND t.Filepath<>''
		)
		SELECT count(*), count(*) FILTER(WHERE Active=1), count(*) FILTER(WHERE Active=0),
			(SELECT count(DISTINCT guild_id) FROM configured),
			count(*) FILTER(WHERE Active=1 AND LastPlayedAt>=datetime('now','-1 day')),
			count(*) FILTER(WHERE Active=1 AND LastPlayedAt>=datetime('now','-7 days')),
			count(*) FILTER(WHERE Active=1 AND LastPlayedAt>=datetime('now','-30 days')),
			(SELECT count(*) FROM (SELECT DISTINCT guild_id,UID FROM User)),
			(SELECT count(DISTINCT UID) FROM User),
			(SELECT count(DISTINCT user_id) FROM configured),
			(SELECT count(*) FROM configured),
			(SELECT coalesce(sum(Plays),0) FROM DailyGuildStats WHERE Day=date('now')),
			(SELECT coalesce(sum(Plays),0) FROM DailyGuildStats),
			(SELECT coalesce(sum(Failures),0) FROM DailyGuildStats),
			(SELECT coalesce(sum(Dropped),0) FROM DailyGuildStats)
		FROM Guild`).Scan(&s.Total, &s.Installed, &s.Removed, &s.Configured, &s.Day, &s.Week, &s.Month,
		&u.Recorded, &u.Unique, &u.Configured, &p.Configured, &p.Today, &p.Total, &p.Failures, &p.Dropped)
	return a, err
}
