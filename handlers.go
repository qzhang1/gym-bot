package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/bwmarrin/discordgo"
)

// maxBulkWorkouts caps the /gym count option.
const maxBulkWorkouts = 20

type Bot struct {
	session *discordgo.Session
	repo    *Repository
}

func NewBot(session *discordgo.Session, repo *Repository) *Bot {
	return &Bot{session: session, repo: repo}
}

func (b *Bot) OnInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) {
	switch i.ApplicationCommandData().Name {
	case "gym":
		b.handleGymLog(s, i)
	case "undo":
		b.handleUndo(s, i)
	case "leaderboard":
		b.handleLeaderboard(s, i)
	case "insult":
		b.handleAIResponse(s, i, GenerateInsult)
	case "compliment":
		b.handleAIResponse(s, i, GenerateCompliment)
	case "stats":
		b.handleStats(s, i)
	case "streaks":
		b.handleStreaks(s, i)
	case "help":
		b.handleHelp(s, i)
	}
}

func (b *Bot) handleGymLog(s *discordgo.Session, i *discordgo.InteractionCreate) {
	user := i.Member.User

	var date *time.Time
	count := 1
	for _, opt := range i.ApplicationCommandData().Options {
		switch opt.Name {
		case "date":
			d, err := time.Parse("2006-01-02", opt.StringValue())
			if err != nil {
				respond(s, i, "❌ Invalid date. Use ISO format, e.g. `2026-12-01`.")
				return
			}
			if d.After(time.Now()) {
				respond(s, i, "❌ Can't log workouts in the future.")
				return
			}
			// noon UTC keeps the workout on the given calendar day
			d = d.Add(12 * time.Hour)
			date = &d
		case "count":
			count = int(opt.IntValue())
		}
	}
	if count < 1 || count > maxBulkWorkouts {
		respond(s, i, fmt.Sprintf("❌ Count must be between 1 and %d.", maxBulkWorkouts))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result, err := b.repo.LogWorkout(ctx, user.ID, user.Username, i.GuildID, date, count)
	if err != nil {
		respond(s, i, "❌ Failed to log workout.")
		log.Printf("log workout for %s: %v", user.Username, err)
		return
	}

	what := "workout logged"
	if count > 1 {
		what = fmt.Sprintf("%d workouts logged", count)
	}
	if date != nil {
		what += " for " + date.Format("2006-01-02")
	}

	respond(s, i, fmt.Sprintf(
		"🏋️ **%s**, %s! You've gone **%d** times in %d. 💪 **%d** workouts this week!",
		user.Username, what, result.YearTotal, time.Now().Year(), result.WeekCount,
	))
}

func (b *Bot) handleUndo(s *discordgo.Session, i *discordgo.InteractionCreate) {
	user := i.Member.User
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	removed, err := b.repo.UndoLastWorkout(ctx, user.ID, i.GuildID)
	if err != nil {
		respond(s, i, "❌ Failed to undo workout.")
		log.Printf("undo workout for %s: %v", user.Username, err)
		return
	}
	if !removed {
		respond(s, i, "No workouts to undo.")
		return
	}
	respond(s, i, fmt.Sprintf("↩️ **%s**, last workout removed.", user.Username))
}

func (b *Bot) handleAIResponse(s *discordgo.Session, i *discordgo.InteractionCreate, generate func(string, int, int) string) {
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
	}); err != nil {
		log.Printf("defer response: %v", err)
		return
	}

	options := i.ApplicationCommandData().Options
	var targetUser *discordgo.User
	if len(options) > 0 && options[0].Name == "user" {
		targetUser = options[0].UserValue(s)
	} else {
		targetUser = i.Member.User
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	uwc, err := b.repo.GetUserWorkoutContext(ctx, targetUser.ID, i.GuildID)
	if err != nil {
		msg := "❌ Could not retrieve workout data."
		s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &msg})
		log.Printf("get workout context for %s: %v", targetUser.Username, err)
		return
	}

	msg := generate(targetUser.Username, uwc.ThisWeek, uwc.DaysSinceLast)
	s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &msg})
}

func (b *Bot) handleLeaderboard(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	entries, err := b.repo.GetLeaderboard(ctx, i.GuildID)
	if err != nil {
		respond(s, i, "❌ Could not retrieve leaderboard.")
		log.Printf("get leaderboard: %v", err)
		return
	}

	medals := []string{"🥇", "🥈", "🥉"}
	text := ""
	for idx, e := range entries {
		emoji := ""
		if idx < len(medals) {
			emoji = medals[idx]
		}
		text += fmt.Sprintf("%s **%s** — %d sessions · last: %s\n", emoji, e.Username, e.Count, formatLastWorkout(e.LastWorkout))
	}
	if text == "" {
		text = "No workouts logged yet. Be the first!"
	}

	s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{{
				Title:       fmt.Sprintf("🏆 %d Gym Leaderboard", time.Now().Year()),
				Description: text,
				Color:       0x00ff00,
			}},
		},
	})
}

func (b *Bot) handleStats(s *discordgo.Session, i *discordgo.InteractionCreate) {
	options := i.ApplicationCommandData().Options
	var targetUser *discordgo.User
	if len(options) > 0 && options[0].Name == "user" {
		targetUser = options[0].UserValue(s)
	} else {
		targetUser = i.Member.User
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	stats, err := b.repo.GetStats(ctx, targetUser.ID, i.GuildID)
	if err != nil {
		respond(s, i, "❌ Could not retrieve stats.")
		log.Printf("get stats for %s: %v", targetUser.Username, err)
		return
	}

	lastWorkoutStr := formatLastWorkout(stats.LastWorkout)

	s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{{
				Title: fmt.Sprintf("📊 Gym Stats for %s", targetUser.Username),
				Color: 0x3498db,
				Fields: []*discordgo.MessageEmbedField{
					{Name: "🔥 Current Streak", Value: fmt.Sprintf("%d days", stats.CurrentStreak), Inline: true},
					{Name: "🏆 Longest Streak", Value: fmt.Sprintf("%d days", stats.LongestStreak), Inline: true},
					{Name: "⏱️ Last Workout", Value: lastWorkoutStr, Inline: true},
					{Name: "📅 This Week", Value: fmt.Sprintf("%d workouts", stats.ThisWeek), Inline: true},
					{Name: "📆 This Month", Value: fmt.Sprintf("%d workouts", stats.ThisMonth), Inline: true},
					{Name: "📈 This Year", Value: fmt.Sprintf("%d workouts", stats.ThisYear), Inline: true},
					{Name: "💪 All Time", Value: fmt.Sprintf("%d workouts", stats.Total), Inline: false},
				},
				Timestamp: time.Now().Format(time.RFC3339),
			}},
		},
	})
}

func (b *Bot) handleStreaks(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	streaks, err := b.repo.GetStreaks(ctx, i.GuildID)
	if err != nil || len(streaks) == 0 {
		respond(s, i, "No workouts logged yet!")
		return
	}

	sort.Slice(streaks, func(x, y int) bool {
		return streaks[x].CurrentStreak > streaks[y].CurrentStreak
	})

	medals := []string{"🥇", "🥈", "🥉"}
	currentText := ""
	for idx, streak := range streaks {
		if idx >= 10 || streak.CurrentStreak == 0 {
			break
		}
		emoji := ""
		if idx < len(medals) {
			emoji = medals[idx]
		}
		currentText += fmt.Sprintf("%s **%s** — %d days\n", emoji, streak.Username, streak.CurrentStreak)
	}
	if currentText == "" {
		currentText = "No active streaks. Hit the gym!"
	}

	sort.Slice(streaks, func(x, y int) bool {
		return streaks[x].LongestStreak > streaks[y].LongestStreak
	})

	longestText := ""
	for idx, streak := range streaks {
		if idx >= 5 {
			break
		}
		longestText += fmt.Sprintf("**%s** — %d days\n", streak.Username, streak.LongestStreak)
	}

	s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Embeds: []*discordgo.MessageEmbed{{
				Title: "🔥 Gym Streaks",
				Color: 0xff6b6b,
				Fields: []*discordgo.MessageEmbedField{
					{Name: "Current Streaks", Value: currentText, Inline: false},
					{Name: "All-Time Longest Streaks", Value: longestText, Inline: false},
				},
				Timestamp: time.Now().Format(time.RFC3339),
			}},
		},
	})
}

// formatLastWorkout renders a SQLite timestamp as a relative day string.
func formatLastWorkout(ts sql.NullString) string {
	if !ts.Valid {
		return "Never"
	}
	t, err := time.Parse(sqliteTimeLayout, ts.String)
	if err != nil {
		return "Never"
	}
	switch days := int(time.Since(t).Hours() / 24); days {
	case 0:
		return "Today"
	case 1:
		return "Yesterday"
	default:
		return fmt.Sprintf("%d days ago", days)
	}
}

func (b *Bot) handleHelp(s *discordgo.Session, i *discordgo.InteractionCreate) {
	fields := []*discordgo.MessageEmbedField{
		{
			Name: "🏋️ /gym [date] [count]",
			Value: fmt.Sprintf("Log a workout. Optionally backfill a past date (YYYY-MM-DD) "+
				"or log several at once (1-%d).\n"+
				"`/gym`\n`/gym date:2026-11-03`\n`/gym count:2`\n`/gym date:2026-11-03 count:3`", maxBulkWorkouts),
		},
		{
			Name:  "↩️ /undo",
			Value: "Remove the workout you logged most recently.\n`/undo`",
		},
		{
			Name:  "🏆 /leaderboard",
			Value: "Top 10 by workouts this year, with when each person last trained.\n`/leaderboard`",
		},
		{
			Name:  "🔥 /streaks",
			Value: "Top current streaks (consecutive days trained) and all-time longest streaks.\n`/streaks`",
		},
		{
			Name:  "📊 /stats [user]",
			Value: "Workout totals, streaks and last workout for you or someone else.\n`/stats`\n`/stats user:@alice`",
		},
		{
			Name:  "😈 /insult <user>",
			Value: "AI-generated roast based on their recent gym activity.\n`/insult user:@bob`",
		},
		{
			Name:  "🌟 /compliment <user>",
			Value: "AI-generated praise based on their recent gym activity.\n`/compliment user:@alice`",
		},
		{
			Name:  "❓ /help",
			Value: "Show this message.",
		},
	}

	s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Flags: discordgo.MessageFlagsEphemeral,
			Embeds: []*discordgo.MessageEmbed{{
				Title:       "💪 Gym Bot Commands",
				Description: "`[ ]` = optional, `< >` = required",
				Color:       0x9b59b6,
				Fields:      fields,
			}},
		},
	})
}

func respond(s *discordgo.Session, i *discordgo.InteractionCreate, msg string) {
	s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: msg},
	})
}
