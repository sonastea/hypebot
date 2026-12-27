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
		hb.userStore.Add(user.User{Guild_ID: e.GuildID, UID: e.UserID})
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

	hb.guildStore.Add(e.ID)
	log.Printf("Joined server `%s`:%s \n", e.Guild.Name, e.ID)
}

func (hb *HypeBot) listenOnLeaveServer(s *discordgo.Session, e *discordgo.GuildDelete) {
	if !e.Unavailable && hb.guilds.remove(e.ID) {
		hb.guildStore.Remove(e.ID)
		log.Printf("%s removed HypeBot. \n", e.ID)
	}
}
