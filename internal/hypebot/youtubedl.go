package hypebot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/uuid"
	"github.com/robrotheram/dca"
	"github.com/sonastea/hypebot/internal/datastore/themesong"
)

const (
	SEND_TIMEOUT        = 5 * time.Second
	POST_PLAYBACK_DELAY = 1500 * time.Millisecond
)

type VideoMetaData struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	OriginalURL string  `json:"original_url"`
	UploadDate  string  `json:"upload_date"`
	Duration    float64 `json:"duration"`
}

// Each download has a fresh UUID. On failure discard only that new file.
func (hb *HypeBot) setThemesong(path, guildID, userID string) string {
	hb.songMu.Lock()
	previous, message, err := themesong.Change(hb.db, guildID, userID, path)
	hb.songMu.Unlock()
	if err != nil {
		hb.metrics.WriteError("themesong")
		log.Printf("changing themesong: %v", err)
		removeFile(path)
	} else if previous != path {
		removeFile(previous)
	}
	return message
}

func removeFile(path string) {
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("failed to delete %s: %v", path, err)
	}
}

func (hb *HypeBot) removeThemesong(guildID, userID string) string {
	return hb.setThemesong("", guildID, userID)
}

type discordPlayer struct {
	hb *HypeBot
	vc *discordgo.VoiceConnection
}

func (hb *HypeBot) joinVoice(guildID, channelID string) (voicePlayer, error) {
	ctx, cancel := context.WithTimeout(context.Background(), voiceTimeout)
	defer cancel()
	vc, err := hb.s.ChannelVoiceJoin(ctx, guildID, channelID, false, false)
	if vc == nil {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("no voice connection for guild %s", guildID)
	}
	return discordPlayer{hb, vc}, err
}

func (p discordPlayer) play(path string) error {
	if err := p.hb.playTrack(p.vc, path); err != nil {
		return err
	}
	time.Sleep(POST_PLAYBACK_DELAY)
	return nil
}

func (p discordPlayer) disconnect() error {
	return leaveVoice(p.vc)
}

func (hb *HypeBot) downloadVideo(url, start_time, duration string) (file_path string, err error) {
	// Hold one slot through validation, download and encoding.
	hb.metrics.Waiting(1)
	hb.downloadSem <- struct{}{}
	hb.metrics.DownloadStarted()
	started := time.Now()
	result := "validation"
	defer func() {
		hb.metrics.DownloadFinished(result, started)
		<-hb.downloadSem
	}()

	var filePath string

	valid, err := hb.validateUrl(url)
	if !valid {
		log.Println("Video validation failed")
		return "", err
	}

	result = "fetch"
	ytdl, err := exec.LookPath("yt-dlp")
	if err != nil {
		log.Printf("It seems like yt-dlp was not found: %v", err)
		return "", err
	}
	dir, err := os.Getwd()
	if err != nil {
		log.Printf("It seems like the directory was not found: %v", err)
		return "", err
	}

	// Create songs directory if it doesn't exist
	songsDir := dir + "/songs/"
	if err := os.MkdirAll(songsDir, os.ModePerm); err != nil {
		return "", err
	}
	fileName := uuid.New().String()
	fileNameComp := uuid.New().String()
	opusFile := songsDir + fileName + ".opus"
	opusFileComp := songsDir + fileNameComp + ".opus"
	defer removeFile(opusFile)
	defer removeFile(opusFileComp)
	filePath = fmt.Sprintf("./songs/%s.dca", fileName)

	args := buildArgs(url, fileName+".opus", start_time, duration)
	cmd := exec.Command(ytdl, args...)
	data, err := cmd.Output()
	if err != nil && !isYtdlpMaxDownloads(err) {
		log.Printf("{yt-dlp}-unhandled: %v", err)
		return "", fmt.Errorf("There was an error processing your request ⚠️")
	}

	if len(data) < 1 {
		log.Println("{yt-dlp}-no_data")
		return "", fmt.Errorf("Unable to retrieve requested audio ⚠️")
	}

	videoMetaData := VideoMetaData{}
	err = json.Unmarshal(data, &videoMetaData)
	if err != nil {
		return "", err
	}

	// Check for valid start time
	if !videoMetaData.validStart(start_time) {
		result = "validation"
		return "", fmt.Errorf("Invalid start time ⚠️")
	}

	result = "encode"
	fmpg, err := exec.LookPath("ffmpeg")
	if err != nil {
		log.Printf("ffmpeg not found in $PATH: %v", err)
		return "", err
	}
	args = []string{
		"-i",
		opusFile,
		"-filter:a",
		"loudnorm",
		opusFileComp,
	}

	cmd = exec.Command(fmpg, args...)
	err = cmd.Run()
	if err != nil {
		log.Printf("error while running ffmpeg: %v", err)
		return "", err
	}

	// Convert opus to dca so we can send to discord voice
	log.Println("Converting audio to DCA")
	encodeSession, err := dca.EncodeFile(opusFileComp, dca.StdEncodeOptions)
	if err != nil {
		return "", err
	}
	defer encodeSession.Cleanup()

	dcaFile, err := os.Create(songsDir + fileName + ".dca")
	if err != nil {
		log.Printf("failed to create dca file: %v", err)
		return "", err
	}

	_, copyErr := io.Copy(dcaFile, encodeSession)
	if err := errors.Join(copyErr, dcaFile.Close(), encodeSession.Error()); err != nil {
		removeFile(filePath)
		return "", err
	}

	log.Println("Created theme song")

	result = "ok"
	return filePath, nil
}

func (m VideoMetaData) validStart(start string) bool {
	seconds, err := strconv.ParseFloat(start, 64)
	return err == nil && seconds >= 0 && seconds < m.Duration
}

func validationArgs(url string) []string {
	args := []string{
		"--extract-audio",
		"--ignore-errors",
		"--no-playlist",
		"--no-check-formats",
		"--print", "%(is_live)s|%(duration)s",
		"--simulate",
	}

	return append(appendCommonYtdlpArgs(args), "--", url)
}

func (hb *HypeBot) validateUrl(url string) (bool, error) {
	ytdl, err := exec.LookPath("yt-dlp")
	if err != nil {
		log.Printf("{yt-dlp}-not_found: %v", err)
		return false, fmt.Errorf("There was an error processing your command :warning:")
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(ytdl, validationArgs(url)...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err = cmd.Run(); err != nil && !isYtdlpMaxDownloads(err) {
		dlerr := parseYtdlpError(stderr.String())
		log.Printf("{yt-dlp}-validation_error: %v", err)
		return false, fmt.Errorf("%s :warning:", dlerr)
	}

	if err := checkVideoLimits(stdout.String()); err != nil {
		return false, err
	}

	return true, nil
}

// maxVideoSeconds is the longest video a themesong can be clipped from.
const maxVideoSeconds = 600

// checkVideoLimits rejects live videos and videos of maxVideoSeconds or more,
// given yt-dlp's "%(is_live)s|%(duration)s" output. yt-dlp prints NA for
// missing fields.
func checkVideoLimits(output string) error {
	line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
	isLive, duration, _ := strings.Cut(strings.TrimSpace(line), "|")

	if isLive == "True" {
		return fmt.Errorf("Unable to process a live video :warning:")
	}

	seconds, err := strconv.ParseFloat(duration, 64)
	if err != nil {
		log.Println("{yt-dlp}-unknown_duration")
		return fmt.Errorf("Unable to determine the video's length :warning:")
	}
	if seconds >= maxVideoSeconds {
		return fmt.Errorf("Video must not exceed 10 minutes :warning:")
	}

	return nil
}

// isYtdlpMaxDownloads reports whether yt-dlp exited with code 101, which it
// uses when --max-downloads stops it after a successful download.
func isYtdlpMaxDownloads(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == 101
}

func parseYtdlpError(stderr string) string {
	for line := range strings.SplitSeq(stderr, "\n") {
		if strings.HasPrefix(line, "ERROR:") {
			parts := strings.SplitN(line, ": ", 3)
			if len(parts) >= 3 {
				return parts[2]
			}
			return strings.TrimPrefix(line, "ERROR: ")
		}
	}
	return "Unable to process video"
}

// appendCommonYtdlpArgs adds proxy, cookies, and POToken args used by both
// buildArgs and validateUrl.
func appendCommonYtdlpArgs(args []string) []string {
	if len(strings.TrimSpace(ProxyURL)) > 0 {
		args = append(args, "--proxy", ProxyURL)
	}

	args = append(args, "--cookies", "cookies.txt")

	if !DisablePOToken && len(strings.TrimSpace(POToken)) > 0 {
		args = append(args,
			"--extractor-args", fmt.Sprintf("youtube:player-client=web;po_token=web+%s", POToken),
		)
	}

	return args
}

func buildArgs(url, opusFile, start_time, duration string) []string {
	args := []string{
		"-v",
		"--extract-audio",
		"--ignore-errors",
		"--audio-format", "opus",
		"--max-downloads", "1",
		"--paths", "songs/",
		"--no-playlist",
		"--no-color",
		"--no-check-formats",
		"--print-json",
		"--quiet",
		"--output", opusFile,
		"--downloader", "ffmpeg",
		"--downloader-args", fmt.Sprintf("ffmpeg:-ss %s -t %s -b:a 96k", start_time, duration),
	}

	return append(appendCommonYtdlpArgs(args), "--", url)
}

func (hb *HypeBot) playTrack(vc *discordgo.VoiceConnection, trackPath string) error {
	file, err := os.Open(trackPath)
	if err != nil {
		return fmt.Errorf("failed to open track %s: %w", trackPath, err)
	}
	defer file.Close()

	if err := vc.Speaking(true); err != nil {
		return fmt.Errorf("failed to set speaking state: %w", err)
	}
	defer vc.Speaking(false)

	return hb.streamAudio(vc, dca.NewDecoder(file))
}

func (hb *HypeBot) streamAudio(vc *discordgo.VoiceConnection, decoder *dca.Decoder) error {
	for {
		frame, err := decoder.OpusFrame()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("decode error: %w", err)
		}

		sent, err := sendFrame(vc, frame)
		if err != nil {
			return err
		}
		if !sent {
			return errors.New("voice send timed out")
		}
	}
}

var errVoiceClosed = errors.New("voice connection closed")

// sendFrame sends one opus frame, reporting false if it timed out.
//
// discordgo closes OpusSend shortly after a connection dies (for example when
// the bot is disconnected from the channel), and a send on a closed channel
// panics. Checking Dead first avoids that in practice; the recover covers the
// remaining window, since the channel is closed by discordgo's goroutine.
func sendFrame(vc *discordgo.VoiceConnection, frame []byte) (sent bool, err error) {
	select {
	case <-vc.DeadChannel():
		return false, errVoiceClosed
	default:
	}

	defer func() {
		if recover() != nil {
			sent, err = false, errVoiceClosed
		}
	}()

	select {
	case vc.OpusSend <- frame:
		return true, nil
	case <-vc.DeadChannel():
		return false, errVoiceClosed
	case <-time.After(SEND_TIMEOUT):
		return false, nil
	}
}
