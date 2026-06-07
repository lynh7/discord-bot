package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/yourusername/homelab-discord-bot/internal/alertmanager"
	"github.com/yourusername/homelab-discord-bot/internal/discord"
	"github.com/yourusername/homelab-discord-bot/internal/k8s"
	"github.com/yourusername/homelab-discord-bot/internal/metrics"
	"github.com/yourusername/homelab-discord-bot/internal/report"
)

func main() {
	cfg := loadConfig()

	// Initialise clients
	k8sClient, err := k8s.NewClient(cfg.KubeconfigPath)
	if err != nil {
		log.Fatalf("k8s client: %v", err)
	}

	vmClient := metrics.NewVictoriaMetricsClient(cfg.VMAddress)
	amClient := alertmanager.NewClient(cfg.AlertmanagerAddress)

	// Discord bot
	bot, err := discord.NewBot(discord.Config{
		Token:     cfg.DiscordToken,
		GuildID:   cfg.DiscordGuildID,
		ChannelID: cfg.DiscordChannelID,
	}, k8sClient, vmClient, amClient)
	if err != nil {
		log.Fatalf("discord bot: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Daily scheduled report
	scheduler := report.NewScheduler(cfg.ReportSchedule, bot, cfg.DiscordChannelID)
	scheduler.Start(ctx)

	if err := bot.Open(); err != nil {
		log.Fatalf("open discord session: %v", err)
	}
	defer bot.Close()

	log.Println("Bot is running. Press CTRL+C to exit.")
	sc := make(chan os.Signal, 1)
	signal.Notify(sc, syscall.SIGINT, syscall.SIGTERM)
	<-sc
}

type config struct {
	DiscordToken        string
	DiscordGuildID      string
	DiscordChannelID    string
	KubeconfigPath      string
	VMAddress           string
	AlertmanagerAddress string
	ReportSchedule      string // cron expression, e.g. "0 8 * * *"
}

func loadConfig() config {
	return config{
		DiscordToken:        mustEnv("DISCORD_TOKEN"),
		DiscordGuildID:      os.Getenv("DISCORD_GUILD_ID"),
		DiscordChannelID:    mustEnv("DISCORD_CHANNEL_ID"),
		KubeconfigPath:      os.Getenv("KUBECONFIG"),           // empty = in-cluster
		VMAddress:           mustEnv("VICTORIA_METRICS_ADDRESS"), // e.g. http://vm-single:8428
		AlertmanagerAddress: mustEnv("ALERTMANAGER_ADDRESS"),
		ReportSchedule:      getEnvOr("REPORT_SCHEDULE", "0 8 * * *"),
	}
}

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		log.Fatalf("required env var %s is not set", key)
	}
	return v
}

func getEnvOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
