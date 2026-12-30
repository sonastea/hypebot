package hypebot

import (
	"cmp"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/robrotheram/dca"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeYtdlp stands in for the yt-dlp binary. Its output is controlled by
// FAKE_YTDLP_* environment variables, and it records one line per invocation.
const fakeYtdlp = `#!/bin/sh
echo "$*" >> "$FAKE_YTDLP_LOG"
out=""; prev=""
for arg; do
	[ "$prev" = "--output" ] && out="$arg"
	prev="$arg"
done
case "$FAKE_YTDLP_FILE" in
audio) ffmpeg -nostdin -loglevel error -f lavfi -i "sine=frequency=440:duration=1" -c:a libopus "songs/$out" || exit 1 ;;
# A failed download may have already created its output.
empty) touch "songs/$out" ;;
partial) echo partial > "songs/$out"; echo partial > "songs/${out%.opus}.webm.part" ;;
esac
printf '%s' "$FAKE_YTDLP_STDOUT"
printf '%s' "$FAKE_YTDLP_STDERR" >&2
exit "${FAKE_YTDLP_EXIT:-0}"
`

const testVideoURL = "https://youtu.be/dQw4w9WgXcQ"

// useFakeYtdlp puts the fake yt-dlp first on PATH, runs the test in an empty
// working directory, and returns a function listing the recorded invocations.
func useFakeYtdlp(t *testing.T) (calls func() []string) {
	t.Helper()
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "yt-dlp"), []byte(fakeYtdlp), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	logPath := filepath.Join(bin, "calls.log")
	t.Setenv("FAKE_YTDLP_LOG", logPath)
	t.Chdir(t.TempDir())

	return func() []string {
		data, err := os.ReadFile(logPath)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		require.NoError(t, err)
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
}

func newDownloadBot() *HypeBot {
	return &HypeBot{downloadSem: make(chan struct{}, 1)}
}

func TestCheckVideo(t *testing.T) {
	const (
		live    = "Unable to process a live video :warning:"
		long    = "Video must not exceed 10 minutes :warning:"
		unknown = "Unable to determine the video's length :warning:"
		start   = "Invalid start time ⚠️"
	)
	for _, tt := range []struct{ name, metadata, start, wantErr string }{
		{"ordinary video", "False|212", "0", ""},
		{"live status not reported", "NA|212", "0", ""},
		{"just under the length limit", "False|599.5", "0", ""},
		{"start just before the end", "False|91", "90.999", ""},
		{"live stream", "True|NA", "0", live},
		{"live stream with a length", "True|60", "0", live},
		{"at the length limit", "False|600", "0", long},
		{"long video", "False|3600", "0", long},
		{"unknown length", "NA|NA", "0", unknown},
		{"no metadata printed", "", "0", unknown},
		{"start past the end", "False|60", "61", start},
		{"start exactly at the end", "False|60.5", "60.5", start},
		{"start is not a number", "False|60", "abc", start},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := checkVideo(tt.metadata, tt.start)
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tt.wantErr)
			}
		})
	}
}

func TestDownloadVideoFailures(t *testing.T) {
	const accepted = "False|60\n" + downloadStarted + "\n"
	for _, tt := range []struct {
		name, stdout, stderr, exit, file, start string
		result, wantErr                         string
	}{
		{
			name: "unavailable video reports the yt-dlp error", exit: "1",
			stderr: "WARNING: retrying\nERROR: [youtube] dQw4w9WgXcQ: Private video\n",
			result: "validation", wantErr: "Private video :warning:",
		},
		{
			name: "error after the metadata but before the download", exit: "1", stdout: "False|60\n",
			stderr: "ERROR: [youtube] dQw4w9WgXcQ: Requested format is not available\n",
			result: "validation", wantErr: "Requested format is not available :warning:",
		},
		// Filtered videos are skipped with a successful exit.
		{name: "live stream", stdout: "True|NA\n", result: "validation", wantErr: "Unable to process a live video :warning:"},
		{name: "long video", stdout: "False|600\n", result: "validation", wantErr: "Video must not exceed 10 minutes :warning:"},
		{name: "start past the end", stdout: "False|60\n", start: "61", result: "validation", wantErr: "Invalid start time ⚠️"},
		{name: "no output at all", result: "validation", wantErr: "Unable to determine the video's length :warning:"},
		{
			name: "start past the end and the download fails", stdout: accepted, exit: "1", file: "partial", start: "60.5",
			result: "validation", wantErr: "Invalid start time ⚠️",
		},
		{
			name: "download fails", stdout: accepted, exit: "1", file: "partial",
			stderr: "ERROR: unable to download video data\n",
			result: "fetch", wantErr: "There was an error processing your request ⚠️",
		},
		{name: "no audio file", stdout: accepted, exit: "101", result: "fetch", wantErr: "Unable to retrieve requested audio ⚠️"},
		{name: "empty audio file", stdout: accepted, exit: "101", file: "empty", result: "fetch", wantErr: "Unable to retrieve requested audio ⚠️"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := useFakeYtdlp(t)
			t.Setenv("FAKE_YTDLP_STDOUT", tt.stdout)
			t.Setenv("FAKE_YTDLP_STDERR", tt.stderr)
			t.Setenv("FAKE_YTDLP_EXIT", tt.exit)
			t.Setenv("FAKE_YTDLP_FILE", tt.file)

			hb := newDownloadBot()
			scrape := instrument(t, hb)
			path, err := hb.downloadVideo(testVideoURL, cmp.Or(tt.start, "0"), "5")
			assert.EqualError(t, err, tt.wantErr)
			assert.Empty(t, path)
			assert.Len(t, calls(), 1)
			assert.Contains(t, scrape(), `hypebot_downloads_total{result="`+tt.result+`"} 1`)
			entries, err := os.ReadDir("songs")
			require.NoError(t, err)
			assert.Empty(t, entries, "a failed download leaves no audio behind")
		})
	}

	t.Run("yt-dlp is not installed", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("PATH", t.TempDir())
		_, err := newDownloadBot().downloadVideo(testVideoURL, "0", "5")
		assert.EqualError(t, err, "There was an error processing your command :warning:")
	})
}

func TestDownloadVideoCreatesPlayableSong(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatalf("ffmpeg is required to encode songs in CI: %v", err)
		}
		t.Skip("ffmpeg is required to encode songs")
	}
	calls := useFakeYtdlp(t)
	t.Setenv("FAKE_YTDLP_FILE", "audio")
	t.Setenv("FAKE_YTDLP_STDOUT", "False|120\n"+downloadStarted+"\n")
	t.Setenv("FAKE_YTDLP_EXIT", "101")

	hb := newDownloadBot()
	scrape := instrument(t, hb)
	path, err := hb.downloadVideo(testVideoURL, "0", "1")
	require.NoError(t, err)
	require.Contains(t, scrape(), `hypebot_downloads_total{result="ok"} 1`)
	require.Len(t, calls(), 1, "every extra yt-dlp run solves the challenge again")
	assert.Contains(t, calls()[0], "--print pre_process:%(is_live)s|%(duration)s ")
	assert.Contains(t, calls()[0], "--print before_dl:"+downloadStarted+" ")
	assert.True(t, strings.HasSuffix(calls()[0], " -- "+testVideoURL))
	assert.Regexp(t, `^\./songs/[0-9a-f-]{36}\.dca$`, path)

	entries, err := os.ReadDir("songs")
	require.NoError(t, err)
	require.Len(t, entries, 1, "intermediate files are removed")
	assert.Equal(t, filepath.Base(path), entries[0].Name())

	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	decoder := dca.NewDecoder(f)
	frames := 0
	for {
		_, err := decoder.OpusFrame()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		frames++
	}
	assert.Greater(t, frames, 10, "a one-second clip yields many 20ms opus frames")
}
