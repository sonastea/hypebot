package hypebot

import (
	"log"

	"github.com/bwmarrin/discordgo"
	"github.com/sonastea/hypebot/internal/datastore/user"
)

func (hb *HypeBot) listenVoiceStateUpdate(s *discordgo.Session, e *discordgo.VoiceStateUpdate) {
	if e.VoiceState == nil || e.BeforeUpdate != nil || e.ChannelID == "" || e.UserID == BotID {
		return
	}
	if e.Member != nil && e.Member.User != nil && e.Member.User.Bot {
		return
	}
	if !hb.userStore.Find(e.GuildID, e.UserID) {
		if err := hb.userStore.Add(user.User{Guild_ID: e.GuildID, UID: e.UserID}); err != nil {
			hb.metrics.WriteError("user")
			log.Println(err)
		}
	}
	if path, ok := hb.userStore.GetThemesong(e.GuildID, e.UserID); ok {
		hb.playOrQueue(e.GuildID, e.ChannelID, track{path: path, userID: e.UserID}, func() (voicePlayer, error) {
			return hb.joinVoice(e.GuildID, e.ChannelID)
		})
	}
}

func (hb *HypeBot) listenOnJoinServer(s *discordgo.Session, e *discordgo.GuildCreate) {
	// GuildCreate is also sent for every guild on (re)connect.
	if !hb.guilds.add(e.ID) {
		return
	}

	if err := hb.guildStore.Add(e.ID); err != nil {
		hb.metrics.WriteError("membership")
		log.Println(err)
	}
	log.Println("Joined server")
}

func (hb *HypeBot) listenOnLeaveServer(s *discordgo.Session, e *discordgo.GuildDelete) {
	if !e.Unavailable && hb.guilds.remove(e.ID) {
		if err := hb.guildStore.Remove(e.ID); err != nil {
			hb.metrics.WriteError("membership")
			log.Println(err)
		}
		log.Println("Server removed HypeBot")
	}
}
