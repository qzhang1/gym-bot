package main

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const testGuild = "g"

func newTestRepo(t *testing.T) (*Repository, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// each connection to :memory: is a separate database, so pin to one;
	// initializeDb raises the limit, so set it again afterwards
	db.SetMaxOpenConns(1)
	if err := initializeDb(db); err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	return NewRepository(db), db
}

func insertAt(t *testing.T, db *sql.DB, userID, username, ts string) {
	t.Helper()
	if _, err := db.Exec(
		"INSERT INTO workouts (user_id, username, guild_id, timestamp) VALUES (?, ?, ?, ?)",
		userID, username, testGuild, ts,
	); err != nil {
		t.Fatal(err)
	}
}

// daysAgo returns a UTC timestamp string n days before today at the given time.
func daysAgo(n int, hms string) string {
	return time.Now().UTC().AddDate(0, 0, -n).Format("2006-01-02") + " " + hms
}

func TestStreaks(t *testing.T) {
	cases := []struct {
		name        string
		timestamps  []string
		wantCurrent int
		wantLongest int
	}{
		{"no workouts", nil, 0, 0},
		{"today only", []string{daysAgo(0, "10:00:00")}, 1, 1},
		{"yesterday only keeps streak alive", []string{daysAgo(1, "10:00:00")}, 1, 1},
		{"two days ago breaks streak", []string{daysAgo(2, "10:00:00")}, 0, 1},
		{"consecutive across midnight", []string{daysAgo(0, "00:00:01"), daysAgo(1, "23:59:59"), daysAgo(2, "00:00:00")}, 3, 3},
		{"gap resets current", []string{daysAgo(0, "10:00:00"), daysAgo(2, "10:00:00"), daysAgo(3, "10:00:00")}, 1, 2},
		{"same-day duplicates count once", []string{daysAgo(0, "10:00:00"), daysAgo(0, "18:00:00"), daysAgo(1, "10:00:00")}, 2, 2},
		{"longest in the past", []string{daysAgo(10, "10:00:00"), daysAgo(11, "10:00:00"), daysAgo(12, "10:00:00"), daysAgo(13, "10:00:00"), daysAgo(0, "10:00:00")}, 1, 4},
		{"month boundary", []string{"2026-02-28 10:00:00", "2026-03-01 10:00:00", "2026-03-02 10:00:00"}, 0, 3},
		{"year boundary", []string{"2025-12-31 10:00:00", "2026-01-01 10:00:00"}, 0, 2},
		{"US DST change", []string{"2026-03-07 10:00:00", "2026-03-08 10:00:00", "2026-03-09 10:00:00"}, 0, 3},
		{"leap day", []string{"2028-02-28 10:00:00", "2028-02-29 10:00:00", "2028-03-01 10:00:00"}, 0, 3},
	}

	ctx := context.Background()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, db := newTestRepo(t)
			for _, ts := range c.timestamps {
				insertAt(t, db, "u", "bob", ts)
			}
			if got := r.calculateCurrentStreak(ctx, "u", testGuild); got != c.wantCurrent {
				t.Errorf("current streak = %d, want %d", got, c.wantCurrent)
			}
			if got := r.calculateLongestStreak(ctx, "u", testGuild); got != c.wantLongest {
				t.Errorf("longest streak = %d, want %d", got, c.wantLongest)
			}
		})
	}
}

func TestGetStreaksRenamedUser(t *testing.T) {
	r, db := newTestRepo(t)
	insertAt(t, db, "u", "bob", daysAgo(1, "10:00:00"))
	insertAt(t, db, "u", "bobby", daysAgo(0, "10:00:00"))

	streaks, err := r.GetStreaks(context.Background(), testGuild)
	if err != nil {
		t.Fatal(err)
	}
	if len(streaks) != 1 {
		t.Fatalf("got %d entries, want 1: %+v", len(streaks), streaks)
	}
	if streaks[0].Username != "bobby" {
		t.Errorf("username = %q, want latest name %q", streaks[0].Username, "bobby")
	}
	if streaks[0].CurrentStreak != 2 {
		t.Errorf("current streak = %d, want 2", streaks[0].CurrentStreak)
	}
}

func TestGetLeaderboardRenamedUser(t *testing.T) {
	r, db := newTestRepo(t)
	insertAt(t, db, "u", "bob", daysAgo(1, "10:00:00"))
	insertAt(t, db, "u", "bobby", daysAgo(0, "10:00:00"))

	entries, err := r.GetLeaderboard(context.Background(), testGuild)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Username != "bobby" || entries[0].Count != 2 {
		t.Errorf("got %+v, want one entry for bobby with 2 workouts", entries)
	}
}

func TestLogWorkoutBackfillAndUndo(t *testing.T) {
	r, db := newTestRepo(t)
	ctx := context.Background()

	if _, err := r.LogWorkout(ctx, "u", "bob", testGuild, nil, 1); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 2; n++ {
		d, _ := time.Parse("2006-01-02", time.Now().UTC().AddDate(0, 0, -n).Format("2006-01-02"))
		d = d.Add(12 * time.Hour)
		if _, err := r.LogWorkout(ctx, "u", "bob", testGuild, &d, 2); err != nil {
			t.Fatal(err)
		}
	}

	var total int
	db.QueryRow("SELECT COUNT(*) FROM workouts").Scan(&total)
	if total != 5 {
		t.Errorf("total workouts = %d, want 5", total)
	}
	if got := r.calculateCurrentStreak(ctx, "u", testGuild); got != 3 {
		t.Errorf("current streak = %d, want 3", got)
	}

	// undo removes the most recently logged row (a backfill), not today's workout
	if ok, err := r.UndoLastWorkout(ctx, "u", testGuild); err != nil || !ok {
		t.Fatalf("undo: ok=%v err=%v", ok, err)
	}
	var todayCount int
	db.QueryRow("SELECT COUNT(*) FROM workouts WHERE DATE(timestamp) = DATE('now')").Scan(&todayCount)
	if todayCount != 1 {
		t.Errorf("today's workouts after undo = %d, want 1", todayCount)
	}
}
