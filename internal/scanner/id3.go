package scanner

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// id3Tags holds the text metadata extracted from an ID3v2 tag.
type id3Tags struct {
	title       string
	artist      string
	albumArtist string
	album       string
	genre       string
	year        int
	track       int
	disc        int
	rg          replayGain
	lyrics      string // one of the lyrics constants
	tagSize     int64 // total tag size including header (offset where audio begins)
}

// replayGain holds the ReplayGain values of a track. A nil field was absent
// or unparseable.
type replayGain struct {
	trackGain, trackPeak, albumGain, albumPeak *float64
}

const (
	// id3ChunkSize is the unit of reading. The first chunk holds every text
	// frame of a typical tag, so scanning usually costs one read per file.
	id3ChunkSize = 4096 + 10
	// maxFrameSize is the largest frame payload worth loading.
	maxFrameSize = 512 * 1024
)

// LyricLine represents a single line in a lyrics frame.
type LyricLine struct {
	Start int // milliseconds; -1 for unsynced
	Value string
}

// LyricFrame represents a parsed USLT or SYLT frame.
type LyricFrame struct {
	Lang   string
	Synced bool
	Lines  []LyricLine
}

// What a file has by way of lyrics, as stored in song.lyrics.
const (
	lyricsSynced       = "synced"
	lyricsPlain        = "plain"
	lyricsInstrumental = "instrumental"
	lyricsNone         = "none"
)

// instrumentalMark is the whole text of a lyrics frame that says a track has no words.
const instrumentalMark = "[instrumental]"

// lyricsState sums up the lyrics of a file.
func lyricsState(frames []LyricFrame) string {
	state := lyricsNone
	for _, f := range frames {
		if f.Synced {
			return lyricsSynced
		}
		var words []string
		for _, l := range f.Lines {
			if text := strings.TrimSpace(l.Value); text != "" {
				words = append(words, text)
			}
		}
		switch {
		case len(words) == 0 || state == lyricsPlain:
		case len(words) == 1 && strings.EqualFold(words[0], instrumentalMark):
			state = lyricsInstrumental
		default:
			state = lyricsPlain
		}
	}
	return state
}

// id3Window serves positioned reads from the last chunk fetched.
type id3Window struct {
	r   io.ReaderAt
	buf []byte
	off int64
}

// at returns n bytes at off, or nil if the file ends first. The slice is only
// valid until the next call.
func (w *id3Window) at(off int64, n int) ([]byte, error) {
	if off < w.off || off+int64(n) > w.off+int64(len(w.buf)) {
		buf := make([]byte, max(n, id3ChunkSize))
		read, err := w.r.ReadAt(buf, off)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		w.buf, w.off = buf[:read], off
	}
	start := int(off - w.off)
	if start+n > len(w.buf) {
		return nil, nil
	}
	return w.buf[start : start+n], nil
}

func syncsafe(b []byte) int64 {
	return int64(b[0])<<21 | int64(b[1])<<14 | int64(b[2])<<7 | int64(b[3])
}

// walkID3v2 visits every wanted frame of the ID3v2 tag at the start of r,
// wherever it sits in the tag. Other frames, such as artwork, are skipped
// without being read. tagSize includes the header; ok is false if there is no
// tag. A truncated or malformed tag ends the walk without an error.
func walkID3v2(r io.ReaderAt, want func(id string) bool, visit func(id string, data []byte)) (tagSize int64, ok bool, err error) {
	w := &id3Window{r: r}
	hdr, err := w.at(0, 10)
	if err != nil || hdr == nil || string(hdr[:3]) != "ID3" {
		return 0, false, err
	}
	major, flags := hdr[3], hdr[5]
	if major < 2 || major > 4 {
		return 0, false, nil
	}
	end := 10 + syncsafe(hdr[6:10])
	pos := int64(10)

	// Skip the extended header. Its v2.4 size includes itself, v2.3 does not.
	if flags&0x40 != 0 && major >= 3 {
		ext, err := w.at(pos, 4)
		if err != nil || ext == nil {
			return end, true, err
		}
		if major == 4 {
			pos += syncsafe(ext)
		} else {
			pos += 4 + int64(binary.BigEndian.Uint32(ext))
		}
	}

	idLen, hdrLen := 4, 10
	if major == 2 {
		idLen, hdrLen = 3, 6
	}

	for pos+int64(hdrLen) <= end {
		h, err := w.at(pos, hdrLen)
		if err != nil || h == nil || h[0] == 0 { // zero byte: padding
			return end, true, err
		}
		id := string(h[:idLen])
		var size int64
		var frameFlags byte
		switch major {
		case 2:
			size = int64(h[3])<<16 | int64(h[4])<<8 | int64(h[5])
		case 3:
			size, frameFlags = int64(binary.BigEndian.Uint32(h[4:8])), h[9]
		case 4:
			size, frameFlags = syncsafe(h[4:8]), h[9]
		}
		pos += int64(hdrLen)
		if pos+size > end {
			break
		}
		if size > 0 && size <= maxFrameSize && want(id) {
			data, err := w.at(pos, int(size))
			if err != nil || data == nil {
				return end, true, err
			}
			if data, ok := frameData(major, frameFlags, data); ok {
				visit(id, data)
			}
		}
		pos += size
	}
	return end, true, nil
}

// frameData undoes per-frame encoding. Compressed and encrypted frames are
// reported as unreadable.
func frameData(major, flags byte, data []byte) ([]byte, bool) {
	var unreadable, grouped, lengthPrefixed, unsynchronised byte
	switch major {
	case 3:
		unreadable, grouped = 0xC0, 0x20
	case 4:
		unreadable, grouped, lengthPrefixed, unsynchronised = 0x0C, 0x40, 0x01, 0x02
	}
	if flags&unreadable != 0 {
		return nil, false
	}
	skip := 0
	if flags&grouped != 0 {
		skip++
	}
	if flags&lengthPrefixed != 0 {
		skip += 4
	}
	if skip > len(data) {
		return nil, false
	}
	data = data[skip:]
	if flags&unsynchronised != 0 {
		data = bytes.ReplaceAll(data, []byte{0xFF, 0x00}, []byte{0xFF})
	}
	return data, true
}

func isLyricsFrame(id string) bool {
	return id == "USLT" || id == "ULT" || id == "SYLT" || id == "SLT"
}

func parseLyricsFrame(id string, data []byte) (LyricFrame, bool) {
	if id == "SYLT" || id == "SLT" {
		return parseSYLT(data)
	}
	return parseUSLT(data)
}

// ReadID3v2Lyrics reads lyrics from SYLT and USLT frames. USLT text carrying
// LRC timestamps is returned as synced, unless a SYLT frame already provides
// synced lyrics.
func ReadID3v2Lyrics(r io.ReaderAt) ([]LyricFrame, error) {
	var sylt, uslt []LyricFrame
	_, _, err := walkID3v2(r, isLyricsFrame, func(id string, data []byte) {
		f, ok := parseLyricsFrame(id, data)
		switch {
		case !ok:
		case id == "SYLT" || id == "SLT":
			sylt = append(sylt, f)
		default:
			uslt = append(uslt, f)
		}
	})
	if len(sylt) > 0 {
		uslt = slices.DeleteFunc(uslt, func(f LyricFrame) bool { return f.Synced })
	}
	return append(sylt, uslt...), err
}

var lrcTag = regexp.MustCompile(`^\s*\[(\d+):(\d+(?:\.\d+)?)\]`)

// parseLRC returns the timestamped lines of LRC text in time order. A line may
// carry several timestamps, one per time it is sung. Untimed lines are dropped.
func parseLRC(text string) []LyricLine {
	var lines []LyricLine
	for rest := range strings.SplitSeq(text, "\n") {
		var starts []int
		for m := lrcTag.FindStringSubmatch(rest); m != nil; m = lrcTag.FindStringSubmatch(rest) {
			mins, minErr := strconv.Atoi(m[1])
			secs, secErr := strconv.ParseFloat(m[2], 64)
			if minErr == nil && secErr == nil {
				starts = append(starts, mins*60_000+int(math.Round(secs*1000)))
			}
			rest = rest[len(m[0]):]
		}
		for _, start := range starts {
			lines = append(lines, LyricLine{Start: start, Value: strings.TrimSpace(rest)})
		}
	}
	slices.SortStableFunc(lines, func(a, b LyricLine) int { return cmp.Compare(a.Start, b.Start) })
	return lines
}

// parseUSLT parses an unsynced lyrics frame (USLT/ULT).
// Format: encoding(1) + lang(3) + null-terminated descriptor + lyrics text
func parseUSLT(data []byte) (LyricFrame, bool) {
	if len(data) < 5 { // encoding + lang(3) + at least 1 byte
		return LyricFrame{}, false
	}
	encoding := data[0]
	lang := string(data[1:4])
	rest := data[4:]

	// Skip null-terminated content descriptor
	rest = skipNullTerminated(rest, encoding)

	text := decodeByEncoding(rest, encoding)
	text = trimNull(text)

	if text == "" {
		return LyricFrame{}, false
	}

	if lines := parseLRC(text); len(lines) > 0 {
		return LyricFrame{Lang: lang, Synced: true, Lines: lines}, true
	}
	lines := splitLyricLines(text)

	return LyricFrame{
		Lang:   lang,
		Synced: false,
		Lines:  lines,
	}, true
}

// parseSYLT parses a synced lyrics frame (SYLT/SLT).
// Format: encoding(1) + lang(3) + timestampFormat(1) + contentType(1) +
// null-terminated descriptor + then repeating [text\0 timestamp(4)]
func parseSYLT(data []byte) (LyricFrame, bool) {
	if len(data) < 7 { // encoding + lang(3) + tsFormat(1) + contentType(1) + at least 1
		return LyricFrame{}, false
	}
	encoding := data[0]
	lang := string(data[1:4])
	tsFormat := data[4] // 1=mpeg frames, 2=milliseconds
	// contentType at data[5]: 0=other, 1=lyrics, etc. — we accept any
	_ = data[5]
	rest := data[6:]

	// Skip null-terminated content descriptor
	rest = skipNullTerminated(rest, encoding)

	var lines []LyricLine
	for len(rest) > 0 {
		// Find null terminator for the text segment
		text, remainder, ok := readNullTerminated(rest, encoding)
		if !ok {
			break
		}

		if len(remainder) < 4 {
			break
		}
		ts := int(binary.BigEndian.Uint32(remainder[:4]))
		remainder = remainder[4:]

		// Convert MPEG frames to milliseconds if needed (assume ~26ms per frame for MPEG1 Layer3)
		ms := ts
		if tsFormat == 1 {
			ms = ts * 26
		}

		// The spec marks a new line with a leading newline.
		lines = append(lines, LyricLine{Start: ms, Value: strings.Trim(text, "\x00\r\n")})
		rest = remainder
	}

	if len(lines) == 0 {
		return LyricFrame{}, false
	}

	return LyricFrame{
		Lang:   lang,
		Synced: true,
		Lines:  lines,
	}, true
}

// skipNullTerminated advances past a null-terminated string for the given encoding.
func skipNullTerminated(data []byte, encoding byte) []byte {
	if encoding == 1 || encoding == 2 {
		// UTF-16: look for double-null (0x00 0x00) on even boundary
		for i := 0; i+1 < len(data); i += 2 {
			if data[i] == 0 && data[i+1] == 0 {
				return data[i+2:]
			}
		}
		return nil
	}
	// ISO-8859-1 or UTF-8: look for single null
	for i, b := range data {
		if b == 0 {
			return data[i+1:]
		}
	}
	return nil
}

// readNullTerminated reads a null-terminated string and returns the decoded text,
// the remaining data after the null terminator, and whether a terminator was found.
func readNullTerminated(data []byte, encoding byte) (string, []byte, bool) {
	if encoding == 1 || encoding == 2 {
		for i := 0; i+1 < len(data); i += 2 {
			if data[i] == 0 && data[i+1] == 0 {
				text := decodeByEncoding(data[:i], encoding)
				return text, data[i+2:], true
			}
		}
		return "", nil, false
	}
	for i, b := range data {
		if b == 0 {
			return decodeByEncoding(data[:i], encoding), data[i+1:], true
		}
	}
	return "", nil, false
}

// decodeByEncoding decodes bytes using the ID3v2 text encoding byte.
func decodeByEncoding(data []byte, encoding byte) string {
	switch encoding {
	case 0: // ISO-8859-1
		return decodeLatin1(data)
	case 3: // UTF-8
		return string(data)
	case 1: // UTF-16 with BOM
		return decodeUTF16(data)
	case 2: // UTF-16BE
		return decodeUTF16BE(data)
	}
	return string(data)
}

// splitLyricLines splits unsynced lyrics text into individual lines.
func splitLyricLines(text string) []LyricLine {
	raw := strings.Split(text, "\n")
	lines := make([]LyricLine, 0, len(raw))
	for _, l := range raw {
		l = strings.TrimRight(l, "\r")
		lines = append(lines, LyricLine{Start: -1, Value: l})
	}
	return lines
}

// readID3v2 reads the text metadata of an ID3v2 tag, and whether it has lyrics.
// ok is false if there is no tag.
func readID3v2(r io.ReaderAt) (tags id3Tags, ok bool, err error) {
	var major byte = 3
	var lyrics []LyricFrame
	tags.tagSize, ok, err = walkID3v2(r,
		func(id string) bool {
			if len(id) == 3 {
				major = 2
			}
			return wantTextFrame(id, major) || isLyricsFrame(id)
		},
		func(id string, data []byte) {
			if isLyricsFrame(id) {
				if f, ok := parseLyricsFrame(id, data); ok {
					lyrics = append(lyrics, f)
				}
				return
			}
			if id == "TXXX" || id == "TXX" {
				applyUserText(&tags.rg, data)
				return
			}
			applyTag(&tags, id, decodeTextFrame(data), major)
		})
	tags.lyrics = lyricsState(lyrics)
	return tags, ok, err
}

// applyUserText records a TXXX frame (encoding, null-terminated description,
// value) if it carries a ReplayGain value.
func applyUserText(rg *replayGain, data []byte) {
	if len(data) < 2 {
		return
	}
	desc, rest, ok := readNullTerminated(data[1:], data[0])
	if !ok {
		return
	}
	val := trimNull(decodeByEncoding(rest, data[0]))
	switch strings.ToUpper(strings.TrimSpace(desc)) {
	case "REPLAYGAIN_TRACK_GAIN":
		rg.trackGain = parseGain(val)
	case "REPLAYGAIN_TRACK_PEAK":
		rg.trackPeak = parsePeak(val)
	case "REPLAYGAIN_ALBUM_GAIN":
		rg.albumGain = parseGain(val)
	case "REPLAYGAIN_ALBUM_PEAK":
		rg.albumPeak = parsePeak(val)
	}
}

// parseGain parses a gain such as "-6.54 dB"; the unit is optional.
func parseGain(s string) *float64 {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && strings.EqualFold(s[len(s)-2:], "dB") {
		s = strings.TrimSpace(s[:len(s)-2])
	}
	return parseFinite(s)
}

// parsePeak parses a linear peak amplitude, which cannot be negative.
func parsePeak(s string) *float64 {
	v := parseFinite(strings.TrimSpace(s))
	if v == nil || *v < 0 {
		return nil
	}
	return v
}

func parseFinite(s string) *float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// wantTextFrame returns true for frame IDs we need to extract.
func wantTextFrame(id string, major byte) bool {
	switch id {
	// v2.3/v2.4 frame IDs
	case "TIT2", "TPE1", "TPE2", "TALB", "TCON", "TRCK", "TPOS", "TDRC", "TYER", "TXXX":
		return true
	// v2.2 frame IDs
	case "TT2", "TP1", "TP2", "TAL", "TCO", "TRK", "TPA", "TYE", "TXX":
		return major == 2
	}
	return false
}

// applyTag sets the appropriate field on tags based on frame ID.
func applyTag(tags *id3Tags, id, val string, major byte) {
	if val == "" {
		return
	}
	switch id {
	case "TIT2", "TT2":
		tags.title = val
	case "TPE1", "TP1":
		tags.artist = val
	case "TPE2", "TP2":
		tags.albumArtist = val
	case "TALB", "TAL":
		tags.album = val
	case "TCON", "TCO":
		tags.genre = cleanGenre(val)
	case "TRCK", "TRK":
		tags.track = parseTrackDisc(val)
	case "TPOS", "TPA":
		tags.disc = parseTrackDisc(val)
	case "TDRC", "TYER", "TYE":
		if len(val) >= 4 {
			tags.year, _ = strconv.Atoi(val[:4])
		}
	}
}

// decodeTextFrame decodes an ID3v2 text frame payload.
// First byte is encoding: 0=ISO-8859-1, 1=UTF-16 BOM, 2=UTF-16BE, 3=UTF-8.
func decodeTextFrame(data []byte) string {
	if len(data) < 2 {
		return ""
	}
	encoding := data[0]
	payload := data[1:]

	switch encoding {
	case 0: // ISO-8859-1
		return trimNull(decodeLatin1(payload))
	case 3: // UTF-8
		return trimNull(string(payload))
	case 1: // UTF-16 with BOM
		return trimNull(decodeUTF16(payload))
	case 2: // UTF-16BE
		return trimNull(decodeUTF16BE(payload))
	}
	return trimNull(string(payload))
}

// decodeLatin1 converts ISO-8859-1 to UTF-8. Many taggers write UTF-8 and
// label it Latin-1, so bytes that are already valid UTF-8 are kept.
func decodeLatin1(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	runes := make([]rune, len(data))
	for i, b := range data {
		runes[i] = rune(b)
	}
	return string(runes)
}

func decodeUTF16(data []byte) string {
	if len(data) < 2 {
		return ""
	}
	bigEndian := true
	if data[0] == 0xFF && data[1] == 0xFE {
		bigEndian = false
		data = data[2:]
	} else if data[0] == 0xFE && data[1] == 0xFF {
		data = data[2:]
	}
	if bigEndian {
		return decodeUTF16BE(data)
	}
	return decodeUTF16LE(data)
}

func decodeUTF16BE(data []byte) string {
	if len(data)%2 != 0 {
		data = data[:len(data)-1]
	}
	u16 := make([]uint16, len(data)/2)
	for i := range u16 {
		u16[i] = binary.BigEndian.Uint16(data[i*2:])
	}
	return string(utf16.Decode(u16))
}

func decodeUTF16LE(data []byte) string {
	if len(data)%2 != 0 {
		data = data[:len(data)-1]
	}
	u16 := make([]uint16, len(data)/2)
	for i := range u16 {
		u16[i] = binary.LittleEndian.Uint16(data[i*2:])
	}
	return string(utf16.Decode(u16))
}

func trimNull(s string) string {
	return strings.TrimRight(s, "\x00")
}

// parseTrackDisc extracts the number from "N" or "N/M" format.
func parseTrackDisc(s string) int {
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

// cleanGenre strips ID3v1 numeric genre references like "(17)" or "(17)Rock".
func cleanGenre(s string) string {
	if len(s) == 0 || s[0] != '(' {
		return s
	}
	if idx := strings.IndexByte(s, ')'); idx >= 0 {
		after := s[idx+1:]
		if after != "" {
			return after
		}
		return s[1:idx]
	}
	return s
}
