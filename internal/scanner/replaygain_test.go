package scanner

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// txxx builds a UTF-8 TXXX frame.
func txxx(desc, val string) testFrame {
	return testFrame{id: "TXXX", data: []byte("\x03" + desc + "\x00" + val)}
}

// utf16TXXX builds a TXXX frame in UTF-16 with a BOM, as some taggers write.
func utf16TXXX(desc, val string) testFrame {
	enc := func(s string) []byte {
		b := []byte{0xFF, 0xFE}
		for _, r := range s {
			b = binary.LittleEndian.AppendUint16(b, uint16(r))
		}
		return b
	}
	data := append([]byte{1}, enc(desc)...)
	data = append(data, 0, 0)
	return testFrame{id: "TXXX", data: append(data, enc(val)...)}
}

func rgOf(t *testing.T, major byte, frames ...testFrame) replayGain {
	t.Helper()
	tags, ok, err := readID3v2(bytes.NewReader(buildFrames(major, frames...)))
	if err != nil || !ok {
		t.Fatalf("readID3v2: ok=%v err=%v", ok, err)
	}
	return tags.rg
}

func eq(t *testing.T, name string, got *float64, want any) {
	t.Helper()
	switch w := want.(type) {
	case nil:
		if got != nil {
			t.Errorf("%s = %v, want absent", name, *got)
		}
	case float64:
		if got == nil || *got != w {
			t.Errorf("%s = %v, want %v", name, got, w)
		}
	}
}

func TestReplayGainAllFrames(t *testing.T) {
	for _, major := range []byte{3, 4} {
		rg := rgOf(t, major,
			txxx("REPLAYGAIN_TRACK_GAIN", "-6.54 dB"),
			txxx("REPLAYGAIN_TRACK_PEAK", "0.987654"),
			art(8192), // values after artwork are still found
			txxx("REPLAYGAIN_ALBUM_GAIN", "-7.10 dB"),
			txxx("REPLAYGAIN_ALBUM_PEAK", "1.012"),
		)
		eq(t, "trackGain", rg.trackGain, -6.54)
		eq(t, "trackPeak", rg.trackPeak, 0.987654)
		eq(t, "albumGain", rg.albumGain, -7.10)
		eq(t, "albumPeak", rg.albumPeak, 1.012)
	}
}

func TestReplayGainDescriptionCaseAndEncoding(t *testing.T) {
	rg := rgOf(t, 3,
		txxx("replaygain_track_gain", "+2.5 db"),
		utf16TXXX("ReplayGain_Album_Gain", "-1 dB"),
	)
	eq(t, "trackGain", rg.trackGain, 2.5)
	eq(t, "albumGain", rg.albumGain, -1.0)
}

func TestReplayGainMissing(t *testing.T) {
	rg := rgOf(t, 3, txxx("MusicBrainz Album Id", "abc"), testFrame{id: "TIT2", data: []byte("\x03T")})
	eq(t, "trackGain", rg.trackGain, nil)
	eq(t, "trackPeak", rg.trackPeak, nil)
	eq(t, "albumGain", rg.albumGain, nil)
	eq(t, "albumPeak", rg.albumPeak, nil)
}

func TestReplayGainMalformedFrames(t *testing.T) {
	rg := rgOf(t, 3,
		testFrame{id: "TXXX", data: []byte{3}},                               // no description
		testFrame{id: "TXXX", data: []byte("\x03REPLAYGAIN_TRACK_GAIN")},     // no terminator
		testFrame{id: "TXXX", data: []byte("\x03REPLAYGAIN_ALBUM_GAIN\x00")}, // empty value
	)
	eq(t, "trackGain", rg.trackGain, nil)
	eq(t, "albumGain", rg.albumGain, nil)
}

func TestReplayGainV22(t *testing.T) {
	// v2.2 frame headers are 3-byte ID + 3-byte size.
	data := []byte("\x03REPLAYGAIN_TRACK_GAIN\x00-3 dB")
	body := append([]byte("TXX"), byte(len(data)>>16), byte(len(data)>>8), byte(len(data)))
	body = append(body, data...)
	tag := append([]byte{'I', 'D', '3', 2, 0, 0, 0, 0, 0, byte(len(body))}, body...)
	tags, ok, err := readID3v2(bytes.NewReader(tag))
	if err != nil || !ok {
		t.Fatalf("readID3v2: ok=%v err=%v", ok, err)
	}
	eq(t, "trackGain", tags.rg.trackGain, -3.0)
}

func TestParseGain(t *testing.T) {
	for in, want := range map[string]any{
		"-6.54 dB":  -6.54,
		"-6.54dB":   -6.54,
		"-6.54":     -6.54,
		" +1.2 DB ": 1.2,
		"0 dB":      0.0,
		"":          nil,
		"dB":        nil,
		"loud":      nil,
		"-6,54 dB":  nil,
		"NaN dB":    nil,
		"Inf":       nil,
	} {
		eq(t, "parseGain("+in+")", parseGain(in), want)
	}
}

func TestParsePeak(t *testing.T) {
	for in, want := range map[string]any{
		"0.987654": 0.987654,
		"1.5":      1.5,
		"0":        0.0,
		"-0.5":     nil,
		"":         nil,
		"x":        nil,
		"+Inf":     nil,
	} {
		eq(t, "parsePeak("+in+")", parsePeak(in), want)
	}
}

// rgColumns reads the stored ReplayGain of the only song.
func rgColumns(t *testing.T, conn *sqlite.Conn) (vals [4]*float64) {
	t.Helper()
	err := sqlitex.ExecuteTransient(conn,
		`SELECT rg_track_gain, rg_track_peak, rg_album_gain, rg_album_peak FROM song`,
		&sqlitex.ExecOptions{ResultFunc: func(stmt *sqlite.Stmt) error {
			for i := range vals {
				if stmt.ColumnType(i) != sqlite.TypeNull {
					v := stmt.ColumnFloat(i)
					vals[i] = &v
				}
			}
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return vals
}

func TestRescanPicksUpReplayGain(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "track.mp3")
	writes := 0
	write := func(frames ...testFrame) {
		t.Helper()
		frames = append(frames, testFrame{id: "TIT2", data: []byte("\x03Song")})
		if err := os.WriteFile(path, buildFrames(4, frames...), 0o644); err != nil {
			t.Fatal(err)
		}
		// Guarantee the rescan sees a changed mtime.
		writes++
		bump := time.Now().Add(time.Duration(writes) * time.Second)
		if err := os.Chtimes(path, bump, bump); err != nil {
			t.Fatal(err)
		}
	}
	sc, database := setupScanner(t, dir)
	stored := func() [4]*float64 {
		t.Helper()
		if err := sc.Run(); err != nil {
			t.Fatalf("Run: %v", err)
		}
		conn, put, err := database.ReadConn()
		if err != nil {
			t.Fatal(err)
		}
		defer put()
		return rgColumns(t, conn)
	}

	write()
	for _, v := range stored() {
		eq(t, "untagged column", v, nil)
	}

	write(
		txxx("REPLAYGAIN_TRACK_GAIN", "-6.54 dB"),
		txxx("REPLAYGAIN_TRACK_PEAK", "0.987654"),
		txxx("REPLAYGAIN_ALBUM_GAIN", "-7.1 dB"),
	)
	got := stored()
	eq(t, "trackGain", got[0], -6.54)
	eq(t, "trackPeak", got[1], 0.987654)
	eq(t, "albumGain", got[2], -7.1)
	eq(t, "albumPeak", got[3], nil)

	// Removing the tags clears the stored values.
	write()
	for _, v := range stored() {
		eq(t, "cleared column", v, nil)
	}
}
