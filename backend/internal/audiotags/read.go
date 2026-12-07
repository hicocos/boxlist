package audiotags

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	internalnet "github.com/OpenListTeam/OpenList/v4/internal/net"
	"github.com/OpenListTeam/OpenList/v4/pkg/http_range"
	"github.com/dhowden/tag"
)

type Metadata struct {
	Title  string `json:"title,omitempty"`
	Artist string `json:"artist,omitempty"`
	Album  string `json:"album,omitempty"`
}

func Supported(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".m4a", ".m4b", ".m4p", ".mp3", ".flac":
		return true
	}
	return false
}

const blockSize = 64 << 10

var errReadLimit = errors.New("audio metadata read limit reached")

// Read only the blocks visited by the tag parser. M4A can seek over the
// audio payload to tags at the end of the file.
func Read(ctx context.Context, link *model.Link, size int64) (Metadata, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	reader := io.NewSectionReader(&rangeReader{
		ctx: ctx, link: link, size: size, blocks: make(map[int64][]byte),
	}, 0, size)
	var signature [11]byte
	if _, err := reader.ReadAt(signature[:], 0); err != nil {
		return Metadata{}, err
	}

	var tags tag.Metadata
	var err error
	switch {
	case string(signature[:4]) == "fLaC":
		return readFLAC(reader)
	case string(signature[4:8]) == "ftyp":
		tags, err = tag.ReadAtoms(reader)
	case string(signature[:3]) == "ID3":
		tags, err = tag.ReadID3v2Tags(reader)
	case size >= 128:
		tags, err = tag.ReadID3v1Tags(reader)
	default:
		return Metadata{}, nil
	}
	if errors.Is(err, tag.ErrNotID3v1) || errors.Is(err, tag.ErrNoTagsFound) {
		return Metadata{}, nil
	}
	if err != nil {
		return Metadata{}, err
	}
	return Metadata{Title: clean(tags.Title()), Artist: clean(tags.Artist()), Album: clean(tags.Album())}, nil
}

func clean(raw string) string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')
	})
	var text strings.Builder
	count := 0
	for i, field := range fields {
		if i != 0 && count < 512 {
			text.WriteByte(' ')
			count++
		}
		for _, r := range field {
			if count == 512 {
				return strings.TrimSpace(text.String()) + "…"
			}
			text.WriteRune(r)
			count++
		}
	}
	return text.String()
}

// FLAC text is stored in Vorbis comments. Skip the other metadata blocks,
// including embedded pictures, whose payloads are unrelated to text tags.
func readFLAC(r io.ReadSeeker) (Metadata, error) {
	if _, err := r.Seek(4, io.SeekStart); err != nil {
		return Metadata{}, err
	}
	for {
		var header [4]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return Metadata{}, err
		}
		length := int64(header[1])<<16 | int64(header[2])<<8 | int64(header[3])
		if header[0]&0x7f == 4 {
			if length > 1<<20 {
				return Metadata{}, errReadLimit
			}
			payload := make([]byte, length)
			if _, err := io.ReadFull(r, payload); err != nil {
				return Metadata{}, err
			}
			return readComments(payload)
		}
		if header[0]&0x80 != 0 {
			return Metadata{}, nil
		}
		if _, err := r.Seek(length, io.SeekCurrent); err != nil {
			return Metadata{}, err
		}
	}
}

func readComments(payload []byte) (Metadata, error) {
	readLength := func() (int, bool) {
		if len(payload) < 4 {
			return 0, false
		}
		length := binary.LittleEndian.Uint32(payload)
		payload = payload[4:]
		return int(length), uint64(length) <= uint64(len(payload))
	}
	vendor, ok := readLength()
	if !ok {
		return Metadata{}, io.ErrUnexpectedEOF
	}
	payload = payload[vendor:]
	count, ok := readLength()
	if !ok || count > len(payload)/4 {
		return Metadata{}, io.ErrUnexpectedEOF
	}
	var result Metadata
	for range count {
		length, ok := readLength()
		if !ok {
			return Metadata{}, io.ErrUnexpectedEOF
		}
		key, value, _ := bytes.Cut(payload[:length], []byte("="))
		switch strings.ToLower(string(key)) {
		case "title":
			result.Title = clean(string(value))
		case "artist":
			result.Artist = clean(string(value))
		case "album":
			result.Album = clean(string(value))
		}
		payload = payload[length:]
	}
	return result, nil
}

type rangeReader struct {
	ctx    context.Context
	link   *model.Link
	size   int64
	blocks map[int64][]byte
	reads  int
}

func (r *rangeReader) ReadAt(p []byte, offset int64) (int, error) {
	r.reads++
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.reads > 8192 {
		return 0, errReadLimit
	}
	copied := 0
	for len(p) > 0 && offset < r.size {
		start := offset / blockSize * blockSize
		block, exists := r.blocks[start]
		if !exists {
			if len(r.blocks) >= 16 {
				return copied, errReadLimit
			}
			var err error
			block, err = r.readBlock(start)
			if err != nil {
				return copied, err
			}
			r.blocks[start] = block
		}
		n := copy(p, block[offset-start:])
		copied += n
		offset += int64(n)
		p = p[n:]
	}
	if len(p) != 0 {
		return copied, io.EOF
	}
	return copied, nil
}

func (r *rangeReader) readBlock(start int64) ([]byte, error) {
	length := min(int64(blockSize), r.size-start)
	rangeSpec := http_range.Range{Start: start, Length: length}
	var body io.ReadCloser
	if r.link.RangeReader != nil {
		var err error
		body, err = r.link.RangeReader.RangeRead(r.ctx, rangeSpec)
		if err != nil {
			return nil, err
		}
	} else {
		req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.link.URL, nil)
		if err != nil {
			return nil, err
		}
		req.Header = http_range.ApplyRangeToHttpHeader(rangeSpec, r.link.Header.Clone())
		req.Header.Set("Accept-Encoding", "identity")
		response, err := internalnet.HttpClient().Do(req)
		if err != nil {
			return nil, err
		}
		first, last, rangeErr := http_range.ParseContentRange(response.Header.Get("Content-Range"))
		if !(response.StatusCode == http.StatusPartialContent && rangeErr == nil && first == start && last == start+length-1) &&
			!(response.StatusCode == http.StatusOK && start == 0) {
			response.Body.Close()
			return nil, errors.New("audio file range unavailable")
		}
		body = response.Body
	}
	defer body.Close()
	block := make([]byte, length)
	_, err := io.ReadFull(body, block)
	return block, err
}
