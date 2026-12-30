package hypebot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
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
	// yt-dlp may leave partial files with other extensions, such as .webm.part.
	defer func() {
		leftovers, _ := filepath.Glob("songs/" + fileName + ".*")
		for _, path := range leftovers {
			removeFile(path)
		}
	}()
	defer removeFile(opusFileComp)
	filePath = fmt.Sprintf("./songs/%s.dca", fileNameComp)

	result, err = fetchAudio(url, opusFile, start_time, duration)
	if err != nil {
		return "", err
	}

	result = "encode"
	fmpg, err := exec.LookPath("ffmpeg")
	if err != nil {
		log.Printf("ffmpeg not found in $PATH: %v", err)
		return "", err
	}
	args := []string{
		"-i",
		opusFile,
		"-filter:a",
		"loudnorm",
		opusFileComp,
	}

	cmd := exec.Command(fmpg, args...)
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

	dcaFile, err := os.Create(filePath)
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

// downloadStarted is printed by yt-dlp once it has accepted a video, which
// separates problems with the video from failures while fetching its audio.
const downloadStarted = "download-started"

// fetchAudio checks the video and saves the requested clip as opusFile. One
// yt-dlp run does both, because solving YouTube's JavaScript challenge takes
// most of the time and every run has to solve it again. The result is the
// metrics label for the stage that was reached.
func fetchAudio(url, opusFile, start, duration string) (result string, err error) {
	ytdl, err := exec.LookPath("yt-dlp")
	if err != nil {
		log.Printf("{yt-dlp}-not_found: %v", err)
		return "validation", fmt.Errorf("There was an error processing your command :warning:")
	}

	var stdout, stderr bytes.Buffer
	cmd := exec.Command(ytdl, buildArgs(url, filepath.Base(opusFile), start, duration)...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if isYtdlpMaxDownloads(runErr) {
		runErr = nil
	}

	metadata, rest, _ := strings.Cut(stdout.String(), "\n")
	if runErr != nil && !strings.Contains(rest, downloadStarted) {
		log.Printf("{yt-dlp}-validation_error: %v", runErr)
		return "validation", fmt.Errorf("%s :warning:", parseYtdlpError(stderr.String()))
	}
	if err := checkVideo(metadata, start); err != nil {
		log.Printf("Video validation failed: %v", err)
		return "validation", err
	}

	if runErr != nil {
		log.Printf("{yt-dlp}-unhandled: %v", runErr)
		return "fetch", fmt.Errorf("There was an error processing your request ⚠️")
	}
	if info, err := os.Stat(opusFile); err != nil || info.Size() == 0 {
		log.Println("{yt-dlp}-no_data")
		return "fetch", fmt.Errorf("Unable to retrieve requested audio ⚠️")
	}
	return "fetch", nil
}

// maxVideoSeconds is the longest video a themesong can be clipped from.
const maxVideoSeconds = 600

// checkVideo rejects live videos, videos of maxVideoSeconds or more and clips
// starting past the end, given yt-dlp's "%(is_live)s|%(duration)s" output.
// yt-dlp prints NA for missing fields.
func checkVideo(metadata, start string) error {
	isLive, duration, _ := strings.Cut(strings.TrimSpace(metadata), "|")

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
	if from, err := strconv.ParseFloat(start, 64); err != nil || from < 0 || from >= seconds {
		return fmt.Errorf("Invalid start time ⚠️")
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

func buildArgs(url, opusFile, start_time, duration string) []string {
	args := []string{
		"--extract-audio",
		// Otherwise a failed download still exits 101 because of --max-downloads.
		"--abort-on-error",
		"--audio-format", "opus",
		"--max-downloads", "1",
		"--paths", "songs/",
		"--no-playlist",
		"--no-color",
		"--no-check-formats",
		"--quiet",
		// Some --print stages only simulate the download unless told otherwise.
		"--no-simulate",
		"--print", "pre_process:%(is_live)s|%(duration)s",
		// Without the "s" unit yt-dlp rounds a fractional start time.
		"--match-filters", fmt.Sprintf("!is_live & duration < %d & duration > %ss", maxVideoSeconds, start_time),
		"--print", "before_dl:" + downloadStarted,
		"--output", opusFile,
		"--downloader", "ffmpeg",
		"--downloader-args", fmt.Sprintf("ffmpeg:-ss %s -t %s -b:a 96k", start_time, duration),
	}

	if len(strings.TrimSpace(ProxyURL)) > 0 {
		args = append(args, "--proxy", ProxyURL)
	}

	args = append(args, "--cookies", "cookies.txt")

	if !DisablePOToken && len(strings.TrimSpace(POToken)) > 0 {
		args = append(args,
			"--extractor-args", fmt.Sprintf("youtube:player-client=web;po_token=web+%s", POToken),
		)
	}

	return append(args, "--", url)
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
