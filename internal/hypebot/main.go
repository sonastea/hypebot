package hypebot

import (
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/bwmarrin/discordgo"
	"github.com/sonastea/hypebot/internal/datastore"
	"github.com/sonastea/hypebot/internal/datastore/guild"
	"github.com/sonastea/hypebot/internal/datastore/user"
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

func NewHypeBot(db *sql.DB) (hb *HypeBot, err error) {
	flag.Parse()
	setupEnv()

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
		downloadSem:      make(chan struct{}, 10), // Max 10 concurrent downloads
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
	hb.s.AddHandler(hb.handleInteraction)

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
	ids := make([]string, 0, len(hb.s.State.Guilds))
	for _, g := range hb.s.State.Guilds {
		ids = append(ids, g.ID)
	}
	hb.s.State.RUnlock()

	for _, id := range ids {
		hb.guildStore.Add(id)
		hb.guilds.add(id)
	}
}

func (hb *HypeBot) setCustomStatus() {
	err := hb.s.UpdateCustomStatus(os.Getenv("CUSTOM_STATUS"))
	if err != nil {
		log.Println("Error setting custom status:", err)
	}
}

func (hb *HypeBot) Run() chan os.Signal {
	// Configure the session before Open starts its gateway goroutines, which
	// read these fields concurrently. Intents are also reused on reconnect.
	hb.s.StateEnabled = true
	hb.s.LogLevel = discordgo.LogInformational
	hb.s.Identify.Intents = discordgo.MakeIntent(discordgo.IntentsGuilds | discordgo.IntentsGuildVoiceStates)

	// Create websocket connection to discord with the discord session
	err := hb.s.Open()
	if err != nil {
		log.Println("Error opening connection:", err)
		return nil
	}

	hb.initGuildStore()
	hb.handleCommands()
	hb.setCustomStatus()

	hb.s.AddHandler(hb.listenVoiceStateUpdate)
	hb.s.AddHandler(hb.listenOnJoinServer)
	hb.s.AddHandler(hb.listenOnLeaveServer)

	log.Printf("%v #%v is now running. Press CTRL-C to exit.\n", hb.s.State.User.Username, hb.s.State.User.Discriminator)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	return stop
}

func (hb *HypeBot) Stop() error {
	if err := hb.s.Close(); err != nil {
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

	log.Printf("%v #%v has gracefully shut down. \n", hb.s.State.User.Username, hb.s.State.User.Discriminator)

	return nil
}
