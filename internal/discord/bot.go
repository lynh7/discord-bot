package discord

import (
	"context"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/yourusername/homelab-discord-bot/internal/alertmanager"
	"github.com/yourusername/homelab-discord-bot/internal/k8s"
	"github.com/yourusername/homelab-discord-bot/internal/metrics"
)

// Config holds Discord-specific configuration.
type Config struct {
	Token     string
	GuildID   string
	ChannelID string
}

// Bot wraps discordgo and all data clients.
type Bot struct {
	session   *discordgo.Session
	cfg       Config
	k8s       *k8s.Client
	vm        *metrics.Client
	am        *alertmanager.Client
	commands  []*discordgo.ApplicationCommand
	handlers  map[string]func(*discordgo.Session, *discordgo.InteractionCreate)
}

// NewBot constructs the bot, wires handlers, but does not open the session.
func NewBot(cfg Config, k8sClient *k8s.Client, vmClient *metrics.Client, amClient *alertmanager.Client) (*Bot, error) {
	s, err := discordgo.New("Bot " + cfg.Token)
	if err != nil {
		return nil, err
	}

	b := &Bot{
		session: s,
		cfg:     cfg,
		k8s:     k8sClient,
		vm:      vmClient,
		am:      amClient,
	}
	b.registerHandlers()
	return b, nil
}

// Open connects to Discord, registers slash commands, and starts message listener.
func (b *Bot) Open() error {
	b.session.AddHandler(b.onInteraction)
	b.session.AddHandler(b.onMessage)

	if err := b.session.Open(); err != nil {
		return err
	}

	cmds := []*discordgo.ApplicationCommand{
		{Name: "status", Description: "Full cluster status report"},
		{Name: "nodes", Description: "Node health and resource usage"},
		{Name: "pods", Description: "Pod counts and failures"},
		{Name: "alerts", Description: "Active Alertmanager alerts"},
	}

	for _, cmd := range cmds {
		created, err := b.session.ApplicationCommandCreate(b.session.State.User.ID, b.cfg.GuildID, cmd)
		if err != nil {
			log.Printf("failed to create command %s: %v", cmd.Name, err)
			continue
		}
		b.commands = append(b.commands, created)
	}
	log.Printf("registered %d slash commands", len(b.commands))
	return nil
}

// Close deregisters commands and closes the session.
func (b *Bot) Close() {
	for _, cmd := range b.commands {
		if err := b.session.ApplicationCommandDelete(b.session.State.User.ID, b.cfg.GuildID, cmd.ID); err != nil {
			log.Printf("failed to delete command %s: %v", cmd.Name, err)
		}
	}
	b.session.Close()
}

func (b *Bot) registerHandlers() {
	b.handlers = map[string]func(*discordgo.Session, *discordgo.InteractionCreate){
		"status": b.handleStatus,
		"nodes":  b.handleNodes,
		"pods":   b.handlePods,
		"alerts": b.handleAlerts,
	}
}

// onInteraction routes slash commands.
func (b *Bot) onInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Type != discordgo.InteractionApplicationCommand {
		return
	}
	name := i.ApplicationCommandData().Name
	if h, ok := b.handlers[name]; ok {
		h(s, i)
	}
}

// onMessage handles text-based "message commands" like "status now".
func (b *Bot) onMessage(s *discordgo.Session, m *discordgo.MessageCreate) {
	if m.Author.ID == s.State.User.ID {
		return
	}
	lower := strings.ToLower(strings.TrimSpace(m.Content))
	switch lower {
	case "status now", "!status":
		embeds := b.buildFullStatusEmbeds()
		s.ChannelMessageSendEmbeds(m.ChannelID, embeds)
	case "!nodes":
		embeds := b.buildNodesEmbeds()
		s.ChannelMessageSendEmbeds(m.ChannelID, embeds)
	case "!pods":
		embeds := b.buildPodsEmbeds()
		s.ChannelMessageSendEmbeds(m.ChannelID, embeds)
	case "!alerts":
		embeds := b.buildAlertsEmbeds()
		s.ChannelMessageSendEmbeds(m.ChannelID, embeds)
	}
}

// SendReport sends the full status report to a specific channel (used by scheduler).
func (b *Bot) SendReport(channelID string) {
	embeds := b.buildFullStatusEmbeds()
	if _, err := b.session.ChannelMessageSendEmbeds(channelID, embeds); err != nil {
		log.Printf("failed to send scheduled report: %v", err)
	}
}

// ─── Slash command handlers ──────────────────────────────────────────────────

func (b *Bot) handleStatus(s *discordgo.Session, i *discordgo.InteractionCreate) {
	b.deferReply(s, i)
	embeds := b.buildFullStatusEmbeds()
	b.sendFollowup(s, i, embeds)
}

func (b *Bot) handleNodes(s *discordgo.Session, i *discordgo.InteractionCreate) {
	b.deferReply(s, i)
	embeds := b.buildNodesEmbeds()
	b.sendFollowup(s, i, embeds)
}

func (b *Bot) handlePods(s *discordgo.Session, i *discordgo.InteractionCreate) {
	b.deferReply(s, i)
	embeds := b.buildPodsEmbeds()
	b.sendFollowup(s, i, embeds)
}

func (b *Bot) handleAlerts(s *discordgo.Session, i *discordgo.InteractionCreate) {
	b.deferReply(s, i)
	embeds := b.buildAlertsEmbeds()
	b.sendFollowup(s, i, embeds)
}

// ─── Embed builders ──────────────────────────────────────────────────────────

func (b *Bot) buildFullStatusEmbeds() []*discordgo.MessageEmbed {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var embeds []*discordgo.MessageEmbed

	// 1. Cluster metrics embed
	m, err := b.vm.GetClusterMetrics(ctx)
	if err != nil {
		embeds = append(embeds, errorEmbed("Metrics unavailable", err))
	} else {
		embeds = append(embeds, b.metricsEmbed(m))
	}

	// 2. Nodes embed
	embeds = append(embeds, b.buildNodesEmbeds()...)

	// 3. Pods embed
	embeds = append(embeds, b.buildPodsEmbeds()...)

	// 4. Alerts embed
	embeds = append(embeds, b.buildAlertsEmbeds()...)

	return embeds
}

func (b *Bot) metricsEmbed(m *metrics.ClusterMetrics) *discordgo.MessageEmbed {
	fields := []*discordgo.MessageEmbedField{
		{Name: "🖥️ CPU", Value: progressBar(m.CPUUsagePct) + fmt.Sprintf(" %.1f%%", m.CPUUsagePct), Inline: false},
		{Name: "🧠 Memory", Value: progressBar(m.MemUsagePct) + fmt.Sprintf(" %.1f%%", m.MemUsagePct), Inline: false},
		{Name: "💾 Disk", Value: progressBar(m.DiskUsagePct) + fmt.Sprintf(" %.1f%%", m.DiskUsagePct), Inline: false},
	}

	// Node temperatures
	if len(m.NodeTemps) > 0 {
		var temps []string
		for node, t := range m.NodeTemps {
			icon := "🟢"
			if t > 80 {
				icon = "🔴"
			} else if t > 65 {
				icon = "🟡"
			}
			temps = append(temps, fmt.Sprintf("%s `%s`: %.0f°C", icon, shortName(node), t))
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "🌡️ Node Temps",
			Value: strings.Join(temps, "\n"),
		})
	}

	// Top 5 CPU
	if len(m.Top5CPU) > 0 {
		var lines []string
		for i, p := range m.Top5CPU {
			if i >= 5 {
				break
			}
			lines = append(lines, fmt.Sprintf("`%d.` `%s/%s` — %.3f cores", i+1, p.Namespace, shortName(p.Pod), p.Value))
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "🔥 Top CPU Consumers",
			Value: strings.Join(lines, "\n"),
		})
	}

	// Top 5 Memory
	if len(m.Top5Mem) > 0 {
		var lines []string
		for i, p := range m.Top5Mem {
			if i >= 5 {
				break
			}
			lines = append(lines, fmt.Sprintf("`%d.` `%s/%s` — %s", i+1, p.Namespace, shortName(p.Pod), humanBytes(p.Value)))
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "📦 Top Memory Consumers",
			Value: strings.Join(lines, "\n"),
		})
	}

	// Cert expiries
	if len(m.CertExpiries) > 0 {
		var lines []string
		for _, cert := range m.CertExpiries {
			icon := "✅"
			if cert.DaysLeft < 7 {
				icon = "🔴"
			} else if cert.DaysLeft < 30 {
				icon = "🟡"
			}
			lines = append(lines, fmt.Sprintf("%s `%s` — %.0f days", icon, cert.Name, cert.DaysLeft))
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "🔐 Certificate Expiry",
			Value: strings.Join(lines, "\n"),
		})
	}

	color := 0x00c853 // green
	if m.CPUUsagePct > 85 || m.MemUsagePct > 85 || m.DiskUsagePct > 85 {
		color = 0xff6d00 // orange
	}
	if m.CPUUsagePct > 95 || m.MemUsagePct > 95 || m.DiskUsagePct > 95 {
		color = 0xd50000 // red
	}

	return &discordgo.MessageEmbed{
		Title:     "📊 Cluster Metrics",
		Color:     color,
		Fields:    fields,
		Timestamp: time.Now().Format(time.RFC3339),
	}
}

func (b *Bot) buildNodesEmbeds() []*discordgo.MessageEmbed {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	nodes, err := b.k8s.GetNodes(ctx)
	if err != nil {
		return []*discordgo.MessageEmbed{errorEmbed("Nodes unavailable", err)}
	}

	var fields []*discordgo.MessageEmbedField
	readyCount := 0
	for _, n := range nodes {
		status := "🔴 NotReady"
		if n.Ready {
			status = "🟢 Ready"
			readyCount++
		}
		roles := strings.Join(n.Roles, ", ")
		if roles == "" {
			roles = "worker"
		}
		val := fmt.Sprintf("%s  |  %s  |  CPU: `%dm` Mem: `%s`",
			status, roles,
			n.CPUCores,
			humanBytes(float64(n.MemBytes)),
		)
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "🖥️ " + n.Name,
			Value: val,
		})
	}

	color := 0x00c853
	if readyCount < len(nodes) {
		color = 0xd50000
	}

	return []*discordgo.MessageEmbed{{
		Title:       fmt.Sprintf("🖥️ Nodes — %d/%d Ready", readyCount, len(nodes)),
		Color:       color,
		Fields:      fields,
		Timestamp:   time.Now().Format(time.RFC3339),
	}}
}

func (b *Bot) buildPodsEmbeds() []*discordgo.MessageEmbed {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	nsCounts, err := b.k8s.GetPodsByNamespace(ctx)
	var nsLines []string
	if err == nil {
		for ns, count := range nsCounts {
			nsLines = append(nsLines, fmt.Sprintf("`%s`: %d", ns, count))
		}
	}

	failed, _ := b.k8s.GetFailedPods(ctx)
	highRestart, _ := b.k8s.GetHighRestartPods(ctx, 5)

	fields := []*discordgo.MessageEmbedField{}

	if len(nsLines) > 0 {
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "📦 Pods by Namespace",
			Value: strings.Join(nsLines, "\n"),
		})
	}

	if len(failed) > 0 {
		var lines []string
		for _, p := range failed {
			lines = append(lines, fmt.Sprintf("🔴 `%s/%s` (%s)", p.Namespace, p.Name, p.Phase))
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "❌ Failed Pods",
			Value: strings.Join(lines, "\n"),
		})
	} else {
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "❌ Failed Pods",
			Value: "✅ None",
		})
	}

	if len(highRestart) > 0 {
		var lines []string
		for _, p := range highRestart {
			lines = append(lines, fmt.Sprintf("🔄 `%s/%s` — %d restarts", p.Namespace, p.Name, p.Restarts))
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "🔄 High Restart Count (last 24h)",
			Value: strings.Join(lines, "\n"),
		})
	} else {
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "🔄 High Restart Count",
			Value: "✅ None above threshold",
		})
	}

	// PV usage
	pvs, _ := b.k8s.GetPVs(ctx)
	if len(pvs) > 0 {
		var lines []string
		for _, pv := range pvs {
			icon := "🟢"
			if pv.Phase != "Bound" {
				icon = "🟡"
			}
			lines = append(lines, fmt.Sprintf("%s `%s` — %s [%s]", icon, pv.Name, pv.Capacity, pv.Phase))
		}
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  "💿 PersistentVolumes",
			Value: strings.Join(lines, "\n"),
		})
	}

	color := 0x00c853
	if len(failed) > 0 {
		color = 0xd50000
	}

	return []*discordgo.MessageEmbed{{
		Title:     "📦 Pod Status",
		Color:     color,
		Fields:    fields,
		Timestamp: time.Now().Format(time.RFC3339),
	}}
}

func (b *Bot) buildAlertsEmbeds() []*discordgo.MessageEmbed {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	alerts, err := b.am.GetFiringAlerts(ctx)
	if err != nil {
		return []*discordgo.MessageEmbed{errorEmbed("Alertmanager unavailable", err)}
	}

	if len(alerts) == 0 {
		return []*discordgo.MessageEmbed{{
			Title:       "🔔 Active Alerts",
			Description: "✅ No firing alerts",
			Color:       0x00c853,
			Timestamp:   time.Now().Format(time.RFC3339),
		}}
	}

	var fields []*discordgo.MessageEmbedField
	for _, a := range alerts {
		icon := severityIcon(a.Severity())
		summary := a.Summary()
		if summary == "" {
			summary = "No summary"
		}
		dur := time.Since(a.StartsAt).Round(time.Minute)
		fields = append(fields, &discordgo.MessageEmbedField{
			Name:  fmt.Sprintf("%s %s", icon, a.Name()),
			Value: fmt.Sprintf("*%s*\nSeverity: `%s`  |  Namespace: `%s`  |  Firing for: `%s`", summary, a.Severity(), a.Namespace(), dur),
		})
	}

	return []*discordgo.MessageEmbed{{
		Title:     fmt.Sprintf("🔔 Active Alerts (%d)", len(alerts)),
		Color:     0xd50000,
		Fields:    fields,
		Timestamp: time.Now().Format(time.RFC3339),
	}}
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

func (b *Bot) deferReply(s *discordgo.Session, i *discordgo.InteractionCreate) {
	s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
	})
}

func (b *Bot) sendFollowup(s *discordgo.Session, i *discordgo.InteractionCreate, embeds []*discordgo.MessageEmbed) {
	// Discord allows max 10 embeds per message; send in batches of 10
	for start := 0; start < len(embeds); start += 10 {
		end := start + 10
		if end > len(embeds) {
			end = len(embeds)
		}
		if start == 0 {
			s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{
				Embeds: &embeds[start:end],
			})
		} else {
			s.FollowupMessageCreate(i.Interaction, false, &discordgo.WebhookParams{
				Embeds: embeds[start:end],
			})
		}
	}
}

func errorEmbed(title string, err error) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{
		Title:       "⚠️ " + title,
		Description: fmt.Sprintf("```%v```", err),
		Color:       0xff6d00,
		Timestamp:   time.Now().Format(time.RFC3339),
	}
}

func progressBar(pct float64) string {
	filled := int(math.Round(pct / 10))
	if filled > 10 {
		filled = 10
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", 10-filled)
	return "`" + bar + "`"
}

func humanBytes(b float64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GiB", b/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.0f MiB", b/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.0f KiB", b/(1<<10))
	default:
		return fmt.Sprintf("%.0f B", b)
	}
}

func shortName(s string) string {
	// trim replica set suffix from pod names for readability
	parts := strings.Split(s, "-")
	if len(parts) > 3 {
		return strings.Join(parts[:len(parts)-2], "-")
	}
	return s
}

func severityIcon(s string) string {
	switch strings.ToLower(s) {
	case "critical":
		return "🚨"
	case "warning":
		return "⚠️"
	case "info":
		return "ℹ️"
	default:
		return "🔔"
	}
}
