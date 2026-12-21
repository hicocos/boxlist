package zip

import (
	"io"
	"regexp"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/archive/tool"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
)

type Zip struct {
	traditionalSecondPartRegExp *regexp.Regexp
}

func (z *Zip) AcceptedExtensions() []string {
	return []string{".livp"}
}

func (z *Zip) AcceptedMultipartExtensions() map[string]tool.MultipartExtension {
	return map[string]tool.MultipartExtension{
		".zip":     {PartFileFormat: regexp.MustCompile(`(?i)^\.z(\d+)$`), SecondPartIndex: 1},
		".zip.001": {PartFileFormat: regexp.MustCompile(`(?i)^\.zip\.(\d+)$`), SecondPartIndex: 2},
	}
}

func (z *Zip) GetMeta(ss []*stream.SeekableStream, args model.ArchiveArgs) (model.ArchiveMeta, error) {
	zipReader, err := z.getReader(ss)
	if err != nil {
		return nil, err
	}
	if err := zipReader.verify(args.Password); err != nil {
		return nil, err
	}
	efs := true
	if len(zipReader.File) > 0 {
		efs = isEFS(zipReader.File[0].Flags)
	}
	encrypted, tree := tool.GenerateMetaTreeFromFolderTraversal(zipReader)
	return &model.ArchiveMetaInfo{
		Comment:   decodeName(zipReader.Comment, efs),
		Encrypted: encrypted,
		Tree:      tree,
	}, nil
}

func (z *Zip) List(ss []*stream.SeekableStream, args model.ArchiveInnerArgs) ([]model.Obj, error) {
	zipReader, err := z.getReader(ss)
	if err != nil {
		return nil, err
	}
	if err := zipReader.verify(args.Password); err != nil {
		return nil, err
	}
	// A ZIP may omit directory entries entirely. List each immediate child
	// once, including implicit folders and explicitly empty directories.
	prefix := strings.Trim(args.InnerPath, "/")
	if prefix != "" {
		prefix += "/"
	}
	found := prefix == ""
	seen := make(map[string]bool)
	ret := make([]model.Obj, 0)
	for _, file := range zipReader.File {
		efs := isEFS(file.Flags)
		name, ok := strings.CutPrefix(decodeName(file.Name, efs), prefix)
		if !ok {
			continue
		}
		found = true
		child, _, folder := strings.Cut(name, "/")
		if child == "" || seen[child] {
			continue
		}
		seen[child] = true
		if folder {
			ret = append(ret, &model.Object{Name: child, Modified: file.ModTime(), IsFolder: true})
		} else {
			ret = append(ret, tool.MakeModelObj(&WrapFileInfo{FileInfo: file.FileInfo(), efs: efs}))
		}
	}
	if !found {
		return nil, errs.ObjectNotFound
	}
	return ret, nil
}

func (z *Zip) Extract(ss []*stream.SeekableStream, args model.ArchiveInnerArgs) (io.ReadCloser, int64, error) {
	zipReader, err := z.getReader(ss)
	if err != nil {
		return nil, 0, err
	}
	innerPath := strings.TrimPrefix(args.InnerPath, "/")
	for _, file := range zipReader.File {
		if decodeName(file.Name, isEFS(file.Flags)) == innerPath {
			if file.IsEncrypted() {
				if err := zipReader.checkPassword(file, args.Password); err != nil {
					return nil, 0, err
				}
			}
			r, e := file.Open()
			if e != nil {
				return nil, 0, filterPassword(e)
			}
			return r, file.FileInfo().Size(), nil
		}
	}
	return nil, 0, errs.ObjectNotFound
}

func (z *Zip) Decompress(ss []*stream.SeekableStream, outputPath string, args model.ArchiveInnerArgs, up model.UpdateProgress) error {
	zipReader, err := z.getReader(ss)
	if err != nil {
		return err
	}
	if err := zipReader.verify(args.Password); err != nil {
		return err
	}
	return tool.DecompressFromFolderTraversal(zipReader, outputPath, args, up)
}

var _ tool.Tool = (*Zip)(nil)

func init() {
	tool.RegisterTool(&Zip{
		traditionalSecondPartRegExp: regexp.MustCompile(`(?i)^.*\.z0*1$`),
	})
}
