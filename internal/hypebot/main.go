package hypebot

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/bwmarrin/discordgo"
	"github.com/sonastea/hypebot/internal/datastore"
	"github.com/sonastea/hypebot/internal/datastore/guild"
	"github.com/sonastea/hypebot/internal/datastore/user"
	"github.com/sonastea/hypebot/internal/telemetry"
)

// Variables used for command line parameters
var (
	Token           string
	POToken         string
	ProxyURL        string
	DisablePOToken  bool
	BotID           string
	GuildID         string
	DisableCommands string
	RemoveCommands  bool
)

type HypeBot struct {
	pipeline         *telemetry.Pipeline
	metrics          *telemetry.Metrics
	stopUptime       context.CancelFunc // nil unless reporting to Uptime Kuma
	songMu           sync.Mutex
	downloadSem      chan struct{} // Limits concurrent downloads to prevent resource exhaustion
	disabledCommands map[string]bool

	s  *discordgo.Session
	db *sql.DB

	guilds *guilds // guilds the bot is in, with each guild's playback

	guildStore *guild.Store
	userStore  *user.Store
}

type (
	InteractionCreateHandler func(s *discordgo.Session, i *discordgo.InteractionCreate)
	Middleware               func(s *discordgo.Session, i *discordgo.InteractionCreate, next InteractionCreateHandler)
)

func setupEnv() {
	POToken = os.Getenv("POToken")
	ProxyURL = os.Getenv("PROXY_URL")
	DisableCommands = os.Getenv("DISABLED_COMMANDS")

	// cookies.txt is always required
	if _, err := os.Stat("cookies.txt"); errors.Is(err, fs.ErrNotExist) {
		panic("cookies.txt is required")
	}
}

func init() {
	flag.StringVar(&Token, "t", "", "Bot Token")
	flag.StringVar(&BotID, "bid", "994803132259381291", "User ID of bot")
	flag.StringVar(&GuildID, "g", "", "Guild in which bot is running")
	flag.BoolVar(&DisablePOToken, "disable_potoken", true, "Proof of origin token")
	flag.BoolVar(&RemoveCommands, "rmcmd", true, "Remove all commands after shutdowning or not")
}

func applyMiddlewares(handler InteractionCreateHandler, middlewares []Middleware) InteractionCreateHandler {
	for _, mw := range slices.Backward(middlewares) {
		next := handler
		handler = InteractionCreateHandler(func(s *discordgo.Session, i *discordgo.InteractionCreate) {
			mw(s, i, next)
		})
	}

	return handler
}

func downloadLimit() (int, error) {
	raw := os.Getenv("MAX_CONCURRENT_DOWNLOADS")
	if raw == "" {
		return 2, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 10 {
		return 0, errors.New("MAX_CONCURRENT_DOWNLOADS must be between 1 and 10")
	}
	return n, nil
}

func NewHypeBot(db *sql.DB) (hb *HypeBot, err error) {
	flag.Parse()
	setupEnv()
	limit, err := downloadLimit()
	if err != nil {
		return nil, err
	}

	// Create discordgo session using a bot token
	dg, err := discordgo.New("Bot " + Token)
	if err != nil {
		return nil, err
	}

	store, err := datastore.New(db)
	if err != nil {
		return nil, err
	}

	return &HypeBot{
		downloadSem:      make(chan struct{}, limit),
		disabledCommands: make(map[string]bool, len(commands)),
		s:                dg,
		db:               db,
		guilds:           newGuilds(),
		guildStore:       guild.NewGuildStore(store),
		userStore:        user.NewUserStore(store),
	}, nil
}

func (hb *HypeBot) respondCmdProcessing(s *discordgo.Session, i *discordgo.InteractionCreate, name string) error {
	return s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Flags:   discordgo.MessageFlagsEphemeral,
			Content: fmt.Sprintf("Processing %s command...", name),
		},
	})
}

func (hb *HypeBot) respondCmdDisabled(s *discordgo.Session, i *discordgo.InteractionCreate, name string) error {
	message := fmt.Sprintf("The `%s` command is currently disabled 🚫.", name)
	_, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{
		Content: &message,
	})
	if err != nil {
		s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
			Content: "Something went wrong ❌",
			Flags:   discordgo.MessageFlagsEphemeral,
		})
	}

	return err
}

func (hb *HypeBot) isCommandDisabled(name string) bool {
	return hb.disabledCommands[name]
}

func (hb *HypeBot) cmdCheckMiddleware(name string) Middleware {
	return func(s *discordgo.Session, i *discordgo.InteractionCreate, next InteractionCreateHandler) {
		hb.respondCmdProcessing(s, i, name)

		if hb.isCommandDisabled(name) {
			hb.respondCmdDisabled(s, i, name)
			return
		}

		next(s, i)
	}
}

func (hb *HypeBot) disableCommands() {
	disabledCommands := make(map[string]bool, len(commands))
	if DisableCommands != "" {
		for cmd := range strings.SplitSeq(DisableCommands, ",") {
			if cmd = strings.TrimSpace(cmd); cmd != "" {
				disabledCommands[cmd] = true
			}
		}
	}

	hb.disabledCommands = disabledCommands
}

func (hb *HypeBot) handleInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Interaction == nil || i.Type != discordgo.InteractionApplicationCommand {
		return
	}
	data, ok := i.Data.(discordgo.ApplicationCommandInteractionData)
	if !ok {
		return
	}
	var handler InteractionCreateHandler
	switch data.Name {
	case "clear":
		handler = hb.clearCommand
	case "set":
		handler = hb.setCommand
	default:
		return
	}
	if i.GuildID == "" || i.Member == nil || i.Member.User == nil || i.Member.User.ID == "" {
		s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseChannelMessageWithSource,
			Data: &discordgo.InteractionResponseData{
				Flags:   discordgo.MessageFlagsEphemeral,
				Content: "Use this command in a server.",
			},
		})
		return
	}
	applyMiddlewares(handler, []Middleware{hb.cmdCheckMiddleware(data.Name)})(s, i)
}

func (hb *HypeBot) handleCommands() {
	hb.disableCommands()
	hb.s.AddHandler(func(s *discordgo.Session, e *discordgo.InteractionCreate) {
		go hb.handleInteraction(s, e)
	})

	for i, v := range commands {
		if hb.disabledCommands[v.Name] {
			log.Printf("Command `%s` is disabled.", v.Name)
		}

		cmd, err := hb.s.ApplicationCommandCreate(hb.s.State.User.ID, GuildID, v)
		if err != nil {
			log.Panicf("Cannot create '%v' command: %v", v.Name, err)
		}
		registeredCommands[i] = cmd
	}
}

func (hb *HypeBot) initGuildStore() {
	// The gateway updates State concurrently; copy the IDs under its lock and
	// do the database work after releasing it.
	hb.s.State.RLock()
	ids := make(map[string]bool, len(hb.s.State.Guilds))
	for _, g := range hb.s.State.Guilds {
		ids[g.ID] = true
	}
	hb.s.State.RUnlock()

	hb.guilds.reconcile(ids)
	if err := hb.guildStore.Reconcile(ids); err != nil {
		hb.metrics.WriteError("reconcile")
		log.Printf("reconciling guild membership: %v", err)
	}
}

func (hb *HypeBot) setCustomStatus() {
	err := hb.s.UpdateCustomStatus(os.Getenv("CUSTOM_STATUS"))
	if err != nil {
		log.Println("Error setting custom status:", err)
	}
}

func (hb *HypeBot) Run() chan os.Signal {
	pipeline, err := telemetry.Start(hb.guildStore.Activity)
	if err != nil {
		log.Printf("metrics disabled: %v", err)
	} else if pipeline != nil {
		hb.pipeline = pipeline
		hb.metrics = pipeline.Metrics
		hb.guilds.metrics = hb.metrics
	}
	// Configure the session before Open starts its gateway goroutines, which
	// read these fields concurrently. Intents are also reused on reconnect.
	hb.s.StateEnabled = true
	// Informational Gateway logs include connection URLs and query strings.
	hb.s.LogLevel = discordgo.LogWarning
	hb.s.Identify.Intents = discordgo.MakeIntent(discordgo.IntentsGuilds | discordgo.IntentsGuildVoiceStates)
	// Apply membership events in gateway order; voice and command work runs separately.
	hb.s.SyncEvents = true
	hb.s.AddHandler(func(s *discordgo.Session, e *discordgo.Ready) {
		hb.metrics.Gateway("ready")
		if e.Guilds != nil && s.ShardCount <= 1 {
			hb.initGuildStore()
		}
	})
	hb.s.AddHandler(func(*discordgo.Session, *discordgo.Resumed) { hb.metrics.Gateway("resumed") })
	hb.s.AddHandler(func(*discordgo.Session, *discordgo.Disconnect) { hb.metrics.Gateway("disconnect") })
	hb.s.AddHandler(hb.listenOnJoinServer)
	hb.s.AddHandler(hb.listenOnLeaveServer)
	hb.s.AddHandler(func(s *discordgo.Session, e *discordgo.VoiceStateUpdate) {
		go hb.listenVoiceStateUpdate(s, e)
	})

	// Create websocket connection to discord with the discord session
	err = hb.s.Open()
	if err != nil {
		hb.pipeline.Stop()
		log.Println("Error opening connection:", err)
		return nil
	}

	hb.handleCommands()
	hb.setCustomStatus()

	if pusher, err := newUptimePusher(func() bool { return gatewayHealthy(hb.s) }); err != nil {
		log.Printf("uptime reporting disabled: %v", err)
	} else if pusher != nil {
		ctx, cancel := context.WithCancel(context.Background())
		hb.stopUptime = cancel
		go pusher.run(ctx)
	}

	log.Println("HypeBot is now running. Press CTRL-C to exit.")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	return stop
}

func (hb *HypeBot) Stop() error {
	if hb.stopUptime != nil {
		hb.stopUptime()
	}
	err := hb.s.Close()
	hb.pipeline.Stop()
	if err != nil {
		return err
	}

	if err := hb.db.Close(); err != nil {
		return err
	}

	if RemoveCommands {
		for _, v := range registeredCommands {
			err := hb.s.ApplicationCommandDelete(hb.s.State.User.ID, GuildID, v.ID)
			if err != nil {
				log.Panicf("Cannot delete '%v' command: %v", v.Name, err)
				return err
			}
		}
	}

	log.Println("HypeBot has gracefully shut down.")

	return nil
}
