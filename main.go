package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/bwmarrin/discordgo"
	_ "github.com/mattn/go-sqlite3"
)

func main() {
	token := os.Getenv("DISCORD_TOKEN")
	if token == "" {
		log.Fatal("Error: DISCORD_BOT_TOKEN environment variable is not set")
	}
	db, err := sql.Open("sqlite3", "file:./gym.db?cache=shared&_journal_mode=WAL&_busy_timeout=5000&_synchronous=NORMAL")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	if err := initializeDb(db); err != nil {
		log.Fatal(err)
	}

	dg, err := discordgo.New("Bot " + token)
	if err != nil {
		log.Fatal(err)
	}

	bot := NewBot(dg, NewRepository(db))
	dg.AddHandler(bot.OnInteraction)

	if err := dg.Open(); err != nil {
		log.Fatal(err)
	}
	defer dg.Close()

	for _, cmd := range commands() {
		if _, err := dg.ApplicationCommandCreate(dg.State.User.ID, "", cmd); err != nil {
			log.Panicf("Cannot create '%v' command: %v", cmd.Name, err)
		}
	}

	fmt.Println("Gym Bot is active. Press CTRL+C to stop.")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	<-stop

	fmt.Println("Gym Bot shutting down.")
}

// minBulkWorkouts is a var because discordgo takes MinValue by pointer.
var minBulkWorkouts = 1.0

func commands() []*discordgo.ApplicationCommand {
	userOption := func(desc string) *discordgo.ApplicationCommandOption {
		return &discordgo.ApplicationCommandOption{
			Type:        discordgo.ApplicationCommandOptionUser,
			Name:        "user",
			Description: desc,
			Required:    false,
		}
	}
	requiredUserOption := func(desc string) *discordgo.ApplicationCommandOption {
		opt := userOption(desc)
		opt.Required = true
		return opt
	}

	return []*discordgo.ApplicationCommand{
		{
			Name:        "gym",
			Description: "Log a gym session",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "date",
					Description: "Backfill a past date (YYYY-MM-DD, default today)",
				},
				{
					Type:        discordgo.ApplicationCommandOptionInteger,
					Name:        "count",
					Description: fmt.Sprintf("Number of workouts to log (1-%d, default 1)", maxBulkWorkouts),
					MinValue:    &minBulkWorkouts,
					MaxValue:    maxBulkWorkouts,
				},
			},
		},
		{Name: "undo", Description: "Remove your last logged session"},
		{Name: "leaderboard", Description: "Show the top gym-goers"},
		{Name: "streaks", Description: "Show the top current streaks"},
		{Name: "help", Description: "Explain each command with examples"},
		{
			Name:        "stats",
			Description: "View gym statistics",
			Options:     []*discordgo.ApplicationCommandOption{userOption("User to view (optional)")},
		},
		{
			Name:        "insult",
			Description: "Get a gym-related insult",
			Options:     []*discordgo.ApplicationCommandOption{requiredUserOption("User to roast")},
		},
		{
			Name:        "compliment",
			Description: "Get a gym-related compliment",
			Options:     []*discordgo.ApplicationCommandOption{requiredUserOption("User to praise")},
		},
	}
}
