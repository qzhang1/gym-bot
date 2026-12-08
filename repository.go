package main

import (
	"context"
	"database/sql"
	"log"
	"time"
)

type WorkoutStats struct {
	Total         int
	ThisYear      int
	ThisMonth     int
	ThisWeek      int
	CurrentStreak int
	LongestStreak int
	LastWorkout   sql.NullString
}

type WorkoutLogResult struct {
	YearTotal int
	WeekCount int
}

type LeaderboardEntry struct {
	Username    string
	Count       int
	LastWorkout sql.NullString
}

type UserWorkoutContext struct {
	DaysSinceLast int
	ThisWeek      int
}

type StreakInfo struct {
	Username      string
	CurrentStreak int
	LongestStreak int
}

// sqliteTimeLayout matches SQLite's CURRENT_TIMESTAMP format.
const sqliteTimeLayout = "2006-01-02 15:04:05"

type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

// LogWorkout inserts count workouts. A nil timestamp means "now".
func (r *Repository) LogWorkout(ctx context.Context, userID, username, guildID string, timestamp *time.Time, count int) (*WorkoutLogResult, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	ts := time.Now().UTC()
	if timestamp != nil {
		ts = timestamp.UTC()
	}
	tsStr := ts.Format(sqliteTimeLayout)

	for n := 0; n < count; n++ {
		err = executeWithRetry(ctx, func() error {
			_, err := tx.ExecContext(ctx,
				"INSERT INTO workouts (user_id, username, guild_id, timestamp) VALUES (?, ?, ?, ?)",
				userID, username, guildID, tsStr,
			)
			return err
		}, 3)
		if err != nil {
			return nil, err
		}
	}

	var yearTotal int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM workouts
		WHERE user_id = ? AND guild_id = ?
		  AND strftime('%Y', timestamp) = strftime('%Y', 'now')
	`, userID, guildID).Scan(&yearTotal); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	weekCount, _ := r.CountWorkoutsWeek(ctx, userID, guildID)
	return &WorkoutLogResult{YearTotal: yearTotal, WeekCount: weekCount}, nil
}

func (r *Repository) UndoLastWorkout(ctx context.Context, userID, guildID string) (bool, error) {
	result, err := r.db.ExecContext(ctx, `
		DELETE FROM workouts
		WHERE id = (
			SELECT id FROM workouts
			WHERE user_id = ? AND guild_id = ?
			ORDER BY id DESC LIMIT 1
		)
	`, userID, guildID)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected > 0, nil
}

func (r *Repository) CountWorkoutsWeek(ctx context.Context, userID, guildID string) (int, error) {
	var count int
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM workouts
		WHERE user_id = ? AND guild_id = ?
		  AND strftime('%W-%Y', timestamp) = strftime('%W-%Y', 'now')
	`, userID, guildID).Scan(&count)
	return count, err
}

func (r *Repository) GetUserWorkoutContext(ctx context.Context, userID, guildID string) (UserWorkoutContext, error) {
	var uwc UserWorkoutContext
	err := r.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(CAST(julianday('now') - julianday(MAX(timestamp)) AS INT), -1),
			COALESCE(SUM(CASE WHEN strftime('%W-%Y', timestamp) = strftime('%W-%Y', 'now') THEN 1 ELSE 0 END), 0)
		FROM workouts WHERE user_id = ? AND guild_id = ?
	`, userID, guildID).Scan(&uwc.DaysSinceLast, &uwc.ThisWeek)
	return uwc, err
}

func (r *Repository) GetStats(ctx context.Context, userID, guildID string) (*WorkoutStats, error) {
	stats := &WorkoutStats{}
	err := r.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			SUM(CASE WHEN strftime('%Y', timestamp) = strftime('%Y', 'now') THEN 1 ELSE 0 END),
			SUM(CASE WHEN strftime('%Y-%m', timestamp) = strftime('%Y-%m', 'now') THEN 1 ELSE 0 END),
			SUM(CASE WHEN strftime('%W-%Y', timestamp) = strftime('%W-%Y', 'now') THEN 1 ELSE 0 END),
			MAX(timestamp)
		FROM workouts WHERE user_id = ? AND guild_id = ?
	`, userID, guildID).Scan(
		&stats.Total, &stats.ThisYear, &stats.ThisMonth, &stats.ThisWeek, &stats.LastWorkout,
	)
	if err != nil {
		return nil, err
	}
	stats.CurrentStreak = r.calculateCurrentStreak(ctx, userID, guildID)
	stats.LongestStreak = r.calculateLongestStreak(ctx, userID, guildID)
	return stats, nil
}

func (r *Repository) GetLeaderboard(ctx context.Context, guildID string) ([]LeaderboardEntry, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT username, COUNT(*) as total, MAX(timestamp)
		FROM workouts
		WHERE guild_id = ?
		  AND strftime('%Y', timestamp) = strftime('%Y', 'now')
		GROUP BY user_id
		ORDER BY total DESC
		LIMIT 10
	`, guildID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []LeaderboardEntry
	for rows.Next() {
		var e LeaderboardEntry
		if err := rows.Scan(&e.Username, &e.Count, &e.LastWorkout); err != nil {
			log.Printf("scan leaderboard row: %v", err)
			continue
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func (r *Repository) GetStreaks(ctx context.Context, guildID string) ([]StreakInfo, error) {
	// One row per user; SQLite takes the bare username column from the
	// MAX(id) row, i.e. the most recently logged name.
	rows, err := r.db.QueryContext(ctx,
		`SELECT user_id, username, MAX(id) FROM workouts WHERE guild_id = ? GROUP BY user_id`, guildID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type userInfo struct{ id, name string }
	var users []userInfo
	for rows.Next() {
		var u userInfo
		var maxID int64
		if err := rows.Scan(&u.id, &u.name, &maxID); err != nil {
			continue
		}
		users = append(users, u)
	}

	streaks := make([]StreakInfo, 0, len(users))
	for _, u := range users {
		streaks = append(streaks, StreakInfo{
			Username:      u.name,
			CurrentStreak: r.calculateCurrentStreak(ctx, u.id, guildID),
			LongestStreak: r.calculateLongestStreak(ctx, u.id, guildID),
		})
	}
	return streaks, nil
}

func (r *Repository) calculateCurrentStreak(ctx context.Context, userID, guildID string) int {
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT DATE(timestamp) FROM workouts
		WHERE user_id = ? AND guild_id = ?
		ORDER BY DATE(timestamp) DESC
	`, userID, guildID)
	if err != nil {
		return 0
	}
	defer rows.Close()

	dates := scanDates(rows)
	if len(dates) == 0 {
		return 0
	}

	today := time.Now().Truncate(24 * time.Hour)
	yesterday := today.AddDate(0, 0, -1)
	if !dates[0].Equal(today) && !dates[0].Equal(yesterday) {
		return 0
	}

	streak := 1
	for i := 1; i < len(dates); i++ {
		if int(dates[i-1].Sub(dates[i]).Hours()/24) == 1 {
			streak++
		} else {
			break
		}
	}
	return streak
}

func (r *Repository) calculateLongestStreak(ctx context.Context, userID, guildID string) int {
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT DATE(timestamp) FROM workouts
		WHERE user_id = ? AND guild_id = ?
		ORDER BY DATE(timestamp) ASC
	`, userID, guildID)
	if err != nil {
		return 0
	}
	defer rows.Close()

	dates := scanDates(rows)
	if len(dates) == 0 {
		return 0
	}

	max, cur := 1, 1
	for i := 1; i < len(dates); i++ {
		if int(dates[i].Sub(dates[i-1]).Hours()/24) == 1 {
			cur++
			if cur > max {
				max = cur
			}
		} else {
			cur = 1
		}
	}
	return max
}

func scanDates(rows *sql.Rows) []time.Time {
	var dates []time.Time
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			continue
		}
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			continue
		}
		dates = append(dates, t)
	}
	return dates
}

func executeWithRetry(ctx context.Context, fn func() error, maxRetries int) error {
	var err error
	for i := 0; i < maxRetries; i++ {
		err = fn()
		if err == nil {
			return nil
		}
		if err.Error() == "database is locked" || err.Error() == "database table is locked" {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(i+1) * 50 * time.Millisecond):
				continue
			}
		}
		return err
	}
	return err
}

func initializeDb(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS workouts (
		id       INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id  TEXT NOT NULL,
		username TEXT NOT NULL,
		guild_id TEXT NOT NULL DEFAULT '',
		timestamp DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		return err
	}

	// migrate existing installs that lack guild_id
	db.Exec(`ALTER TABLE workouts ADD COLUMN guild_id TEXT NOT NULL DEFAULT ''`)

	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_user_guild ON workouts(user_id, guild_id)`,
		`CREATE INDEX IF NOT EXISTS idx_guild ON workouts(guild_id)`,
		`PRAGMA synchronous = NORMAL`,
		`PRAGMA cache_size = -64000`,
		`PRAGMA temp_store = MEMORY`,
		`PRAGMA mmap_size = 268435456`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			log.Printf("Warning: %s: %v", stmt, err)
		}
	}

	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(5 * time.Minute)
	return nil
}
