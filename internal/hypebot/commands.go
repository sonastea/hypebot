package hypebot

import (
	"fmt"
	"log"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

var (
	commands = []*discordgo.ApplicationCommand{
		{
			Name:        "clear",
			Description: "Clear your currently set themesong.",
		},
		{
			Name:        "set",
			Description: "Set a themesong given a youtube link and start time in seconds.",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "song-url",
					Description: "YouTube URL of the song you want to use.",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "start-time",
					Description: "Timestamp to begin song in 9m45s format.",
					Required:    true,
				},
				{
					Type:        discordgo.ApplicationCommandOptionString,
					Name:        "duration",
					Description: "How long to play your hype song from start time in seconds. (Default: 3, Max: 15)",
					Required:    true,
				},
			},
		},
	}

	registeredCommands = make([]*discordgo.ApplicationCommand, len(commands))
)

func (hb *HypeBot) clearCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	editReply(s, i, hb.removeThemesong(i.GuildID, i.Member.User.ID))
}

// editReply replaces the deferred "Processing..." response with msg, falling
// back to an ephemeral follow-up if the edit fails.
func editReply(s *discordgo.Session, i *discordgo.InteractionCreate, msg string) {
	_, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{
		Content: &msg,
	})
	if err != nil {
		log.Printf("failed to edit interaction response: %v", err)
		s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
			Content: "Something went wrong",
			Flags:   discordgo.MessageFlagsEphemeral,
		})
	}
}

func (hb *HypeBot) setCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	opts := i.ApplicationCommandData().Options

	url, start, duration, err := sanitizeSetCommand(opts)
	log.Printf("%s:%s set %s • [%s, %s, %s] \n", i.Member.User.Username, i.Member.User.ID, i.GuildID, url, start, duration)
	if err != nil {
		editReply(s, i, err.Error())
		return
	}

	filePath, err := hb.downloadVideo(url, start, duration)
	if err != nil {
		editReply(s, i, err.Error())
		return
	}

	editReply(s, i, hb.setThemesong(filePath, i.GuildID, i.Member.User.ID))
}

var videoID = regexp.MustCompile(`^[a-zA-Z0-9_-]{11}$`)

func youtubeURL(raw string) (string, bool) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return "", false
	}
	path := strings.TrimSuffix(u.Path, "/")
	switch strings.ToLower(u.Host) {
	case "youtu.be", "www.youtu.be":
		id := strings.TrimPrefix(path, "/")
		return "https://youtu.be/" + id, videoID.MatchString(id)
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		var id string
		if path == "/watch" {
			id = u.Query().Get("v")
		} else {
			kind, value, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
			switch kind {
			case "embed", "shorts", "live", "v":
				id = value
			}
		}
		return "https://www.youtube.com/watch?v=" + id, videoID.MatchString(id)
	}
	return "", false
}

func sanitizeSetCommand(args []*discordgo.ApplicationCommandInteractionDataOption) (string, string, string, error) {
	if len(args) != 3 {
		return "", "", "", fmt.Errorf("expected song URL, start time and duration")
	}
	values := make(map[string]string, 3)
	for _, arg := range args {
		if arg == nil || arg.Type != discordgo.ApplicationCommandOptionString {
			return "", "", "", fmt.Errorf("invalid /set option")
		}
		value, ok := arg.Value.(string)
		if _, duplicate := values[arg.Name]; !ok || duplicate {
			return "", "", "", fmt.Errorf("invalid /set option")
		}
		values[arg.Name] = value
	}
	link, ok := youtubeURL(values["song-url"])
	if !ok {
		return "", "", "", fmt.Errorf("`%s` is not a valid url.", values["song-url"])
	}
	start, err := time.ParseDuration(values["start-time"])
	if err != nil || start < 0 {
		return "", "", "", fmt.Errorf("start time must be a non-negative timestamp, e.g. 1m30s")
	}
	dur, err := strconv.ParseFloat(values["duration"], 64)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid duration")
	}
	if !(dur > 0 && dur <= 15) {
		return "", "", "", fmt.Errorf("duration can't be less than or equal to **`0`** or greater than **`15`**.")
	}
	return link, strconv.FormatFloat(start.Seconds(), 'f', -1, 64), strconv.FormatFloat(dur, 'f', -1, 64), nil
}
