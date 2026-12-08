package scanner

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"testing"
)

type testFrame struct {
	id    string
	flags byte // second flag byte
	data  []byte
}

// buildFrames builds a tag with frames in the given order.
func buildFrames(major byte, frames ...testFrame) []byte {
	syncsafe := func(n int) []byte {
		return []byte{byte(n >> 21 & 0x7F), byte(n >> 14 & 0x7F), byte(n >> 7 & 0x7F), byte(n & 0x7F)}
	}
	var body bytes.Buffer
	for _, f := range frames {
		size := binary.BigEndian.AppendUint32(nil, uint32(len(f.data)))
		if major == 4 {
			size = syncsafe(len(f.data))
		}
		body.WriteString(f.id)
		body.Write(size)
		body.Write([]byte{0, f.flags})
		body.Write(f.data)
	}
	hdr := append([]byte{'I', 'D', '3', major, 0, 0}, syncsafe(body.Len())...)
	return append(hdr, body.Bytes()...)
}

func uslt(text string) testFrame {
	return testFrame{id: "USLT", data: append([]byte("\x03eng\x00"), text...)}
}

func sylt(ms uint32, text string) testFrame {
	data := append([]byte("\x03eng\x02\x01\x00"), text...)
	return testFrame{id: "SYLT", data: binary.BigEndian.AppendUint32(append(data, 0), ms)}
}

func art(size int) testFrame { return testFrame{id: "APIC", data: bytes.Repeat([]byte{1}, size)} }

func lyricsOf(t *testing.T, frames ...testFrame) []LyricFrame {
	t.Helper()
	got, err := ReadID3v2Lyrics(bytes.NewReader(buildFrames(3, frames...)))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestLyricsAfterLargeArt(t *testing.T) {
	got := lyricsOf(t, art(2<<20), sylt(1000, "hello"))
	if len(got) != 1 || got[0].Lines[0].Value != "hello" {
		t.Fatalf("got %+v", got)
	}
}

func TestTimestampedUSLTIsSynced(t *testing.T) {
	got := lyricsOf(t, uslt("[ar:someone]\r\n[00:10.00][01:10.5] chorus\r\n[00:20.250]verse\r\n[00:30]"))
	want := []LyricFrame{{Lang: "eng", Synced: true, Lines: []LyricLine{
		{10_000, "chorus"}, {20_250, "verse"}, {30_000, ""}, {70_500, "chorus"},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestPlainUSLTStaysUnsynced(t *testing.T) {
	got := lyricsOf(t, uslt("[Chorus]\nla la"))
	if len(got) != 1 || got[0].Synced || len(got[0].Lines) != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestSYLTWinsOverTimestampedUSLT(t *testing.T) {
	got := lyricsOf(t, uslt("[00:01.00]from uslt"), sylt(1000, "from sylt"))
	if len(got) != 1 || got[0].Lines[0].Value != "from sylt" {
		t.Fatalf("got %+v", got)
	}
}

func TestPlainUSLTKeptBesideSYLT(t *testing.T) {
	if got := lyricsOf(t, uslt("plain"), sylt(1000, "timed")); len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestLatin1TextIsDecoded(t *testing.T) {
	data := buildFrames(3,
		testFrame{id: "TPE1", data: []byte("\x00Bj\xf6rk")},
		testFrame{id: "TIT2", data: []byte("\x00J\xc3\xb3ga")}, // UTF-8 mislabelled as Latin-1
	)
	tags, _, _ := readID3v2(bytes.NewReader(data))
	if tags.artist != "Björk" || tags.title != "Jóga" {
		t.Fatalf("artist = %q, title = %q", tags.artist, tags.title)
	}
}

func TestV24FrameFlags(t *testing.T) {
	// Data length indicator (0x01) plus per-frame unsynchronisation (0x02).
	data := buildFrames(4, testFrame{id: "TIT2", flags: 0x03, data: []byte("\x00\x00\x00\x03\x00\xff\x00A")})
	tags, _, _ := readID3v2(bytes.NewReader(data))
	if tags.title != "ÿA" {
		t.Fatalf("title = %q", tags.title)
	}
}

type failingReader struct{ err error }

func (f failingReader) ReadAt([]byte, int64) (int, error) { return 0, f.err }

func TestReadErrorsPropagate(t *testing.T) {
	want := errors.New("stale file handle")
	if _, _, err := readID3v2(failingReader{want}); !errors.Is(err, want) {
		t.Errorf("readID3v2 err = %v", err)
	}
	if _, err := ReadID3v2Lyrics(failingReader{want}); !errors.Is(err, want) {
		t.Errorf("ReadID3v2Lyrics err = %v", err)
	}
}

func TestTruncatedTagKeepsEarlierFrames(t *testing.T) {
	data := buildFrames(3, testFrame{id: "TIT2", data: []byte("\x03ok")}, art(9000))
	tags, ok, _ := readID3v2(bytes.NewReader(data[:40]))
	if !ok || tags.title != "ok" {
		t.Fatalf("ok = %v, title = %q", ok, tags.title)
	}
}
