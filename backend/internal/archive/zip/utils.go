package zip

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"unicode/utf8"

	"github.com/KirCute/zip"
	"github.com/OpenListTeam/OpenList/v4/internal/archive/tool"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
	"golang.org/x/text/encoding/ianaindex"
	"golang.org/x/text/transform"
)

type WrapReader struct {
	*zip.Reader
	source io.ReaderAt
}

func (r *WrapReader) Files() []tool.SubFile {
	ret := make([]tool.SubFile, 0, len(r.Reader.File))
	for _, f := range r.Reader.File {
		ret = append(ret, &WrapFile{f: f})
	}
	return ret
}

type WrapFileInfo struct {
	fs.FileInfo
	efs bool
}

func (f *WrapFileInfo) Name() string {
	return decodeName(f.FileInfo.Name(), f.efs)
}

type WrapFile struct {
	f *zip.File
}

func (f *WrapFile) Name() string {
	return decodeName(f.f.Name, isEFS(f.f.Flags))
}

func (f *WrapFile) FileInfo() fs.FileInfo {
	return &WrapFileInfo{FileInfo: f.f.FileInfo(), efs: isEFS(f.f.Flags)}
}

func (f *WrapFile) Open() (io.ReadCloser, error) {
	return f.f.Open()
}

func (f *WrapFile) IsEncrypted() bool {
	return f.f.IsEncrypted()
}

func (f *WrapFile) SetPassword(password string) {
	f.f.SetPassword(password)
}

func (z *Zip) getReader(ss []*stream.SeekableStream) (*WrapReader, error) {
	multipart := len(ss) > 1 && z.traditionalSecondPartRegExp.MatchString(ss[1].GetName())
	if multipart {
		// Disk-split archives store their central directory in the final .zip part.
		ss = append(ss[1:], ss[0])
	}
	source, err := stream.NewMultiReaderAt(ss)
	if err != nil {
		return nil, err
	}
	var zr *zip.Reader
	if multipart {
		parts := make([]zip.SizeReaderAt, 0, len(ss))
		var offset int64
		for _, s := range ss {
			parts = append(parts, io.NewSectionReader(source, offset, s.GetSize()))
			offset += s.GetSize()
		}
		zr, err = zip.NewMultipartReader(parts)
	} else {
		zr, err = zip.NewReader(source, source.Size())
	}
	if err != nil {
		return nil, err
	}
	return &WrapReader{Reader: zr, source: source}, nil
}

// The ZIP reader checks WinZip AES passwords on Open. For traditional
// encryption it returns a reader even with the wrong password, so check the
// encryption header before opening the entry or returning a successful preview.
func (r *WrapReader) checkPassword(f *zip.File, password string) error {
	if password == "" {
		return errs.WrongArchivePassword
	}
	f.SetPassword(password)
	for extra := f.Extra; len(extra) >= 4; {
		tag, n := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		if n > len(extra)-4 {
			return zip.ErrFormat
		}
		if tag == 0x9901 {
			rc, err := f.Open()
			if err != nil {
				return filterPassword(err)
			}
			return rc.Close()
		}
		extra = extra[n+4:]
	}
	offset, err := f.DataOffset()
	if err != nil {
		return err
	}
	var header [12]byte
	if f.CompressedSize64 < uint64(len(header)) {
		return zip.ErrFormat
	}
	if _, err = r.source.ReadAt(header[:], offset); err != nil {
		return err
	}
	check := byte(f.CRC32 >> 24)
	if f.Flags&0x8 != 0 { // CRC follows the file data in a data descriptor.
		check = byte(f.ModifiedTime >> 8)
	}
	if zip.NewZipCrypto([]byte(password)).Decrypt(header[:])[11] != check {
		return errs.WrongArchivePassword
	}
	// Traditional ZIP only checks one byte of the password in the header.
	// For small entries also let the reader verify the length and CRC. Open
	// buffers the compressed entry, so never do this for a large preview.
	const maxCheckSize = 64 << 10
	if f.CompressedSize64 > maxCheckSize || f.UncompressedSize64 > maxCheckSize {
		return nil
	}
	rc, err := f.Open()
	if err != nil {
		return filterPassword(err)
	}
	size, err := io.Copy(io.Discard, io.LimitReader(rc, int64(f.UncompressedSize64)+1))
	closeErr := rc.Close()
	if err != nil || uint64(size) != f.UncompressedSize64 {
		return errs.WrongArchivePassword
	}
	return closeErr
}

func (r *WrapReader) verify(password string) error {
	for _, f := range r.File {
		if f.IsEncrypted() && !f.FileInfo().IsDir() {
			return r.checkPassword(f, password)
		}
	}
	return nil
}

func filterPassword(err error) error {
	if errors.Is(err, zip.ErrPassword) {
		return errs.WrongArchivePassword
	}
	return err
}

func decodeName(name string, efs bool) string {
	if efs {
		return name
	}
	if utf8.ValidString(name) {
		return name
	}
	enc, err := ianaindex.IANA.Encoding(setting.GetStr(conf.NonEFSZipEncoding))
	if err != nil {
		return name
	}
	i := bytes.NewReader([]byte(name))
	decoder := transform.NewReader(i, enc.NewDecoder())
	content, _ := io.ReadAll(decoder)
	return string(content)
}

func isEFS(flags uint16) bool {
	return (flags & 0x800) > 0
}
