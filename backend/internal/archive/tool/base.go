package tool

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
)

type MultipartExtension struct {
	PartFileFormat  *regexp.Regexp
	SecondPartIndex int
}

// PartNames checks the suffix of files with the same base name. Validate
// numbering before opening streams, without allocating up to a file's index.
func (m MultipartExtension) PartNames(base string, siblings []model.Obj) ([]string, error) {
	parts := make(map[int]string)
	for _, item := range siblings {
		suffix, ok := strings.CutPrefix(item.GetName(), base)
		if !ok || item.IsDir() {
			continue
		}
		match := m.PartFileFormat.FindStringSubmatch(suffix)
		if match == nil {
			continue
		}
		index, err := strconv.Atoi(match[1])
		if err != nil || index < m.SecondPartIndex {
			continue
		}
		if previous, exists := parts[index]; exists {
			return nil, fmt.Errorf("duplicate archive parts %q and %q", previous, item.GetName())
		}
		parts[index] = item.GetName()
	}
	names := make([]string, len(parts))
	for i := range names {
		index := i + m.SecondPartIndex
		name, ok := parts[index]
		if !ok {
			return nil, fmt.Errorf("missing archive part %d", index)
		}
		names[i] = name
	}
	return names, nil
}

type Tool interface {
	AcceptedExtensions() []string
	AcceptedMultipartExtensions() map[string]MultipartExtension
	GetMeta(ss []*stream.SeekableStream, args model.ArchiveArgs) (model.ArchiveMeta, error)
	List(ss []*stream.SeekableStream, args model.ArchiveInnerArgs) ([]model.Obj, error)
	Extract(ss []*stream.SeekableStream, args model.ArchiveInnerArgs) (io.ReadCloser, int64, error)
	Decompress(ss []*stream.SeekableStream, outputPath string, args model.ArchiveInnerArgs, up model.UpdateProgress) error
}
